package deploy

// docker_stack.go 实现流水线「部署Docker STACK服务」节点:
//   1. 取检查镜像节点传递的 image 产物,解析 <repo>:<tag>;
//   2. 经 SSH 读取目标机上的 Docker Stack YAML(默认 ~/stack/<app_path>/compose.yaml),
//      将引用该仓库的 image 更新为本次 <repo>:<tag>,再写回原路径;
//   3. 以部署用户名执行 `docker stack deploy -c <yaml> <stack>`;
//   4. 可选执行任务配置的切换命令(多行,set -e 逐行执行,工作目录为 YAML 所在目录)。

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/huangchengsir/pipewright/internal/run"
	"github.com/huangchengsir/pipewright/internal/target"
	"gopkg.in/yaml.v3"
)

const (
	// DockerStackModeKey 在部署配置中标记「部署Docker STACK服务」模式。
	DockerStackModeKey = "deployDockerStackMode"

	dockerStackMaxFileBytes = 512 << 10
	dockerStackDefaultPath  = "~/stack/<app_path>/compose.yaml"
)

var (
	dockerStackUsernamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	dockerStackPathSegment     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
)

// DockerStackEnabled 报告本次部署是否走 Docker Stack 模式。
func DockerStackEnabled(cfg map[string]string) bool {
	return cfg != nil && cfg[DockerStackModeKey] == "true"
}

func dockerStackConfigValue(cfg map[string]string, keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(cfg[key]); v != "" {
			return v
		}
	}
	return ""
}

// dockerStackImageName 取检查镜像节点传递的镜像名。新产物带 imageName 元数据;
// 旧产物/测试产物退化为从 digestRepository(或 reference)去掉仓库地址后推导。
func dockerStackImageName(a run.Artifact) string {
	if v, ok := a.Metadata["imageName"].(string); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	repository := ""
	if v, ok := a.Metadata["digestRepository"].(string); ok {
		repository = strings.TrimSpace(v)
	}
	if repository == "" {
		repository = dockerStackRepository(a.Reference)
	}
	if repository == "" {
		return strings.TrimSpace(a.Name)
	}
	// 去掉镜像仓库主机(含点/端口或 localhost),保留镜像名(可能含命名空间)。
	if i := strings.Index(repository, "/"); i > 0 {
		first := repository[:i]
		if strings.ContainsAny(first, ".:") || strings.EqualFold(first, "localhost") {
			repository = repository[i+1:]
		}
	}
	return repository
}

func dockerStackAppPath(imageName, username string) (string, error) {
	imageName = strings.Trim(strings.TrimSpace(imageName), "/")
	if imageName == "" {
		return "", errors.New("检查镜像产物缺少可用镜像名")
	}
	appPath := imageName
	prefix := username + "/"
	switch {
	case strings.HasPrefix(appPath, prefix):
		appPath = strings.TrimPrefix(appPath, prefix)
	case strings.Contains(appPath, "/"+prefix):
		if i := strings.Index(appPath, "/"+prefix); i >= 0 {
			appPath = appPath[i+1+len(prefix):]
		}
	}
	appPath = strings.Trim(appPath, "/")
	if appPath == "" {
		return "", errors.New("无法从镜像名推导 <app_path>")
	}
	for _, segment := range strings.Split(appPath, "/") {
		if segment == "" || segment == "." || segment == ".." || len(segment) > 128 || !dockerStackPathSegment.MatchString(segment) {
			return "", errors.New("镜像名推导出的 <app_path> 非法")
		}
	}
	return appPath, nil
}

// dockerStackRepository 去掉 tag / digest,返回仓库名。
func dockerStackRepository(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if repo, _, ok := strings.Cut(ref, "@"); ok {
		return repo
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		return ref[:i]
	}
	return ref
}

func dockerStackRepoVariants(ref string) map[string]bool {
	out := map[string]bool{}
	add := func(v string) {
		v = strings.TrimSpace(v)
		v = strings.TrimPrefix(v, "docker.io/")
		v = strings.TrimPrefix(v, "index.docker.io/")
		if v != "" {
			out[v] = true
		}
	}
	add(ref)
	if i := strings.Index(ref, "/"); i > 0 {
		first := ref[:i]
		if strings.ContainsAny(first, ".:") || strings.EqualFold(first, "localhost") {
			add(ref[i+1:])
		}
	}
	return out
}

func dockerStackMappingValue(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

// updateDockerStackYAML 将 services 下匹配目标仓库(或唯一 image)的 image 更新为 <repo>:<tag>。
func updateDockerStackYAML(src []byte, repository, imageName, imageRef string) ([]byte, bool, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return nil, false, errors.New("Docker Stack YAML 解析失败")
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, false, errors.New("Docker Stack YAML 缺少 services 配置")
	}
	services := dockerStackMappingValue(doc.Content[0], "services")
	if services == nil || services.Kind != yaml.MappingNode {
		return nil, false, errors.New("Docker Stack YAML 缺少 services 配置")
	}
	candidates := dockerStackRepoVariants(repository)
	for v := range dockerStackRepoVariants(imageName) {
		candidates[v] = true
	}
	var matched, named, all []*yaml.Node
	serviceName := path.Base(strings.Trim(strings.TrimSpace(imageName), "/"))
	for i := 0; i+1 < len(services.Content); i += 2 {
		key := services.Content[i].Value
		service := services.Content[i+1]
		image := dockerStackMappingValue(service, "image")
		if image == nil || image.Kind != yaml.ScalarNode || strings.TrimSpace(image.Value) == "" {
			continue
		}
		all = append(all, image)
		existing := dockerStackRepoVariants(dockerStackRepository(image.Value))
		hit := false
		for candidate := range candidates {
			if existing[candidate] {
				hit = true
				break
			}
		}
		if hit {
			matched = append(matched, image)
		} else if serviceName != "" && serviceName != "." && key == serviceName {
			named = append(named, image)
		}
	}
	if len(matched) == 0 {
		switch {
		case len(named) > 0:
			matched = named
		case len(all) == 1:
			matched = all
		case len(all) == 0:
			return nil, false, errors.New("Docker Stack YAML 中没有可更新的 image")
		default:
			return nil, false, errors.New("Docker Stack YAML 中没有匹配当前镜像仓库的 service")
		}
	}
	changed := false
	for _, node := range matched {
		if node.Value != imageRef {
			node.Value = imageRef
			node.Tag = "!!str"
			changed = true
		}
	}
	if !changed {
		return src, false, nil
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, false, errors.New("Docker Stack YAML 序列化失败")
	}
	if err := enc.Close(); err != nil {
		return nil, false, errors.New("Docker Stack YAML 序列化失败")
	}
	return buf.Bytes(), true, nil
}

func dockerStackName(appPath string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(appPath) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	name := strings.Trim(b.String(), "-_")
	if len(name) > 63 {
		name = strings.TrimRight(name[:63], "-_")
	}
	if name == "" || !((name[0] >= 'a' && name[0] <= 'z') || (name[0] >= '0' && name[0] <= '9')) {
		name = "app-" + name
		name = strings.TrimRight(name, "-_")
		if len(name) > 63 {
			name = name[:63]
		}
	}
	if name == "" || name == "app-" {
		return "app"
	}
	return name
}

func (s *service) dockerStackRemoteHome(ctx context.Context, srv *target.Server, username string) string {
	cmd := dockerStackAsUser(srv, username, []string{"sh", "-c", `printf %s "${HOME:-}"`})
	out, err := s.exec(ctx, srv.ID, cmd)
	if err == nil && out != nil && out.ExitCode == 0 {
		home := strings.TrimSpace(out.Stdout)
		if len(home) <= 1024 && strings.HasPrefix(home, "/") && !strings.ContainsAny(home, "\r\n\x00") {
			home = strings.TrimRight(home, "/")
			if home == "" {
				return "/"
			}
			return home
		}
	}
	if username != "" {
		return "/home/" + username
	}
	if srv != nil && srv.User != "" && srv.User != "root" {
		return "/home/" + srv.User
	}
	return "/root"
}

func (s *service) resolveDockerStackYAMLPath(ctx context.Context, srv *target.Server, template, username, appPath string) (string, error) {
	if template == "" {
		template = dockerStackDefaultPath
	}
	if len(template) > 1024 || strings.ContainsAny(template, "\r\n\x00") {
		return "", errors.New("Docker Stack YAML 路径无效")
	}
	replaced := strings.NewReplacer(
		"<username>", username,
		"<app_path>", appPath,
		"{{username}}", username,
		"{{app_path}}", appPath,
		"${username}", username,
		"${app_path}", appPath,
	).Replace(template)
	for _, segment := range strings.Split(replaced, "/") {
		if segment == ".." {
			return "", errors.New("Docker Stack YAML 路径不能包含 ..")
		}
	}
	var expanded string
	switch {
	case replaced == "~":
		expanded = s.dockerStackRemoteHome(ctx, srv, username)
	case strings.HasPrefix(replaced, "~/"):
		expanded = s.dockerStackRemoteHome(ctx, srv, username) + replaced[1:]
	case strings.HasPrefix(replaced, "/"):
		expanded = replaced
	default:
		return "", errors.New("Docker Stack YAML 路径必须是绝对路径或以 ~/ 开头")
	}
	clean := path.Clean(expanded)
	if clean == "/" || !strings.HasPrefix(clean, "/") || strings.HasSuffix(clean, "/") {
		return "", errors.New("Docker Stack YAML 路径无效")
	}
	return clean, nil
}

func dockerStackShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func dockerStackAsUser(srv *target.Server, username string, argv []string) []string {
	if srv == nil || srv.User == "" || srv.User == username {
		return argv
	}
	// -i 让目标用户获得登录环境(尤其是 $HOME),默认路径与 compose.yaml 定位依赖它。
	return append([]string{"sudo", "-n", "-i", "-u", username, "--"}, argv...)
}

func (s *service) deployDockerStackOne(ctx context.Context, srv *target.Server, a run.Artifact, cfg map[string]string, hc *HealthCheck, started time.Time) TargetResult {
	res := TargetResult{ServerID: srv.ID, ServerName: srv.Name, StartedAt: started}
	fail := func(msg string) TargetResult { return finishFailed(res, msg) }
	if a.Type != run.ArtifactImage {
		return fail("部署Docker STACK仅支持容器镜像产物")
	}
	ref, err := tagImageDeploymentReference(a)
	if err != nil {
		return fail("镜像仓库或标签缺失或无效")
	}
	repository := dockerStackRepository(ref)
	username := dockerStackConfigValue(cfg, "deployUsername", "deployUser", "deployUserName", "username")
	if !dockerStackUsernamePattern.MatchString(username) {
		return fail("部署用户名缺失或无效")
	}
	imageName := dockerStackImageName(a)
	appPath, err := dockerStackAppPath(imageName, username)
	if err != nil {
		return fail(err.Error())
	}
	yamlTemplate := dockerStackConfigValue(cfg, "stackYamlPath", "stackFilePath", "composePath", "stackPath", "dockerStackPath", "yamlPath", "deployPath", "releaseBase")
	yamlPath, err := s.resolveDockerStackYAMLPath(ctx, srv, yamlTemplate, username, appPath)
	if err != nil {
		return fail(err.Error())
	}

	out, err := s.exec(ctx, srv.ID, []string{"cat", yamlPath})
	if err != nil {
		return fail("读取 Docker Stack YAML 失败:" + humanExecError(err))
	}
	if out == nil || out.ExitCode != 0 || strings.TrimSpace(out.Stdout) == "" {
		return fail("读取 Docker Stack YAML 失败:" + yamlPath)
	}
	if len(out.Stdout) > dockerStackMaxFileBytes {
		return fail("Docker Stack YAML 文件过大")
	}
	original := []byte(out.Stdout)
	updated, changed, err := updateDockerStackYAML(original, repository, imageName, ref)
	if err != nil {
		return fail(err.Error())
	}
	if changed {
		if err := s.targets.Upload(ctx, srv.ID, bytes.NewReader(updated), yamlPath); err != nil {
			return fail("写入 Docker Stack YAML 失败:" + humanExecError(err))
		}
	}

	stackName := dockerStackName(appPath)
	if rc := strings.TrimSpace(cfg["restartCommand"]); rc != "" {
		// 配置了切换脚本时,不再执行默认的 docker stack deploy;在 compose 文件所在目录执行脚本。
		// sudo -i 会把参数重新拼接给登录 shell,多行/引号脚本不能直接作为 sudo 参数传递;
		// 因此由登录用户在本地 shell 中把脚本通过 stdin 管道交给目标用户的 sh -s,
		// 不落临时文件,也避免引号/换行被 sudo -i 破坏。
		script := "cd " + dockerStackShellQuote(path.Dir(yamlPath)) + " || exit 1\nset -e\n" + rc + "\n"
		pipeCmd := "printf '%s' " + dockerStackShellQuote(script) + " | " + strings.Join(dockerStackAsUser(srv, username, []string{"sh", "-s"}), " ")
		out, err = s.exec(ctx, srv.ID, []string{"sh", "-c", pipeCmd})
		if err != nil {
			return fail("切换命令执行失败:" + humanExecError(err))
		}
		if out == nil || out.ExitCode != 0 {
			code := 0
			if out != nil {
				code = out.ExitCode
			}
			return fail(fmt.Sprintf("切换命令执行失败(退出码 %d)", code))
		}
	} else {
		// 未配置切换脚本时,使用 docker stack deploy 部署更新后的 compose 文件。
		deployArgv := dockerStackAsUser(srv, username, []string{"docker", "stack", "deploy", "-c", yamlPath, stackName})
		out, err = s.exec(ctx, srv.ID, deployArgv)
		if err != nil {
			return fail("docker stack deploy 失败:" + humanExecError(err))
		}
		if out == nil || out.ExitCode != 0 {
			msg := "docker stack deploy 失败"
			if out != nil {
				detail := strings.TrimSpace(out.Stderr)
				if detail == "" {
					detail = strings.TrimSpace(out.Stdout)
				}
				if detail != "" {
					msg += ":" + truncate(detail)
				}
			}
			return fail(msg)
		}
	}
	if hc.enabled() {
		if err := s.runHealthCheck(ctx, srv.ID, hc); err != nil {
			return fail("健康检查失败:" + err.Error())
		}
	}
	finish := time.Now().UTC()
	res.Status = run.TargetSuccess
	res.Message = fmt.Sprintf("Docker Stack %s 部署完成 → %s", stackName, ref)
	res.FinishedAt = &finish
	return res
}
