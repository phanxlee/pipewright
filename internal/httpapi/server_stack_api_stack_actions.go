package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/huangchengsir/pipewright/internal/audit"
	"github.com/huangchengsir/pipewright/internal/target"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"
)

// Stack-API 页面「服务部署」TAB 的 stack 级动作:
//   - 若该服务器下存在同名「Stack 服务」定义:Start/Stop/Restart 使用配置的部署脚本
//     (deploy.sh -> bash /home/<appUser>/bin/deploy.sh start|stop;
//     start.sh/stop.sh -> bash /home/<appUser>/bin/start.sh|stop.sh), 执行前 cd 到 stack 目录。
//     Restart = Stop + Start。
//   - 否则沿用原有行为:Start 经 SSH 以应用用户身份执行 /home/<appUser>/stack/<stack path>/start.sh;
//     Stop 通过 Docker Engine API 对 stack 下每个 service 执行 ServiceRemove;Restart = Stop + Start。
//
// 每次成功动作后都会从 Docker Engine API 重新获取 service/task 并更新 sqlite 缓存。

var (
	reStackAPIAppUser      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)
	reStackAPIPathSegment  = regexp.MustCompile(`^[A-Za-z0-9_\p{L}][A-Za-z0-9_.\p{L}\p{N}]*$`)
	stackAPIStackActionOps = map[string]bool{"start": true, "stop": true, "restart": true}
)

type stackAPIStackActionRequest struct {
	Action    string `json:"action"` // start|stop|restart
	StackName string `json:"stackName"`
}

type stackAPIStackActionDTO struct {
	ServerID  string `json:"serverId"`
	StackName string `json:"stackName"`
	Action    string `json:"action"`
	OK        bool   `json:"ok"`
	Output    string `json:"output"`
	Error     string `json:"error"`
}

func validateStackAPIStackAction(req stackAPIStackActionRequest) (int, string) {
	if !stackAPIStackActionOps[req.Action] {
		return http.StatusBadRequest, "非法动作(start/stop/restart)"
	}
	if stack := strings.TrimSpace(req.StackName); stack == "" || stack != req.StackName ||
		len(stack) > 128 || !reStackActionName.MatchString(stack) {
		return http.StatusBadRequest, "stack 名称非法"
	}
	return 0, ""
}

// stackAPIStartScriptPath 生成 /home/<appUser>/stack/<stack path>/start.sh。
func stackAPIStartScriptPath(appUser, stackName string) (string, error) {
	if !reStackAPIAppUser.MatchString(appUser) {
		return "", errors.New("未配置应用用户或应用用户格式非法,请先编辑服务器补充应用用户")
	}
	if stackName == "" || len(stackName) > 128 || !reStackActionName.MatchString(stackName) {
		return "", errors.New("stack 名称非法")
	}
	parts := strings.Split(strings.ReplaceAll(stackName, "-", "/"), "/")
	for _, part := range parts {
		if part == "" || len(part) > 128 || !reStackAPIPathSegment.MatchString(part) {
			return "", errors.New("stack 路径非法")
		}
	}
	return "/home/" + appUser + "/stack/" + strings.Join(parts, "/") + "/start.sh", nil
}

func stackAPIShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// stackAPIAsAppUser 与 deploy.dockerStackAsUser 相同的 sudo 切换规则:
// 当前 SSH 登录用户与应用用户不同时,使用 sudo -n -i -u <appUser> -- argv 执行。
func stackAPIAsAppUser(srv *target.Server, appUser string, argv []string) []string {
	if srv == nil || srv.User == "" || srv.User == appUser {
		return argv
	}
	return append([]string{"sudo", "-n", "-i", "-u", appUser, "--"}, argv...)
}

func stackAPIMatchStackService(service swarm.Service, stackName string) bool {
	if service.Spec.Labels != nil && service.Spec.Labels["com.docker.stack.namespace"] == stackName {
		return true
	}
	return strings.HasPrefix(service.Spec.Name, stackName+"_")
}

func refreshStackAPIServicesCache(ctx context.Context, srv *target.Server, cache *stackAPICache) {
	if cache == nil {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stackAPIListTimeout)
	defer cancel()
	fresh := collectServerStackAPIServices(rctx, srv)
	if fresh.Reachable && fresh.Error == "" {
		saveStackAPIServicesFresh(rctx, cache, srv.ID, srv.Host, &fresh)
	}
}

// prepareStoppedStackCache 在执行 ServiceRemove 前把目标 stack 的 service/task 缓存标记为
// Stopped 并写入 sqlite;这样 Service DELETE 后 API 已无该 stack 时页面仍可显示并由 Restart 恢复。
func prepareStoppedStackCache(ctx context.Context, srv *target.Server, cache *stackAPICache, stackName string) {
	if cache == nil {
		return
	}
	base, ok, err := cache.loadServices(ctx, srv.ID)
	if err != nil || !ok || len(stackAPIMarkStoppedServices(base.Services, stackName)) == 0 {
		snap := collectServerStackAPIServices(ctx, srv)
		if snap.Reachable && snap.Error == "" && len(stackAPIMarkStoppedServices(snap.Services, stackName)) > 0 {
			base = snap
			ok = true
		}
	}
	if !ok {
		return
	}
	base.Services = stackAPIMarkStoppedServices(base.Services, stackName)
	if base.CollectedAt == "" {
		base.CollectedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_ = cache.saveServices(ctx, srv.ID, srv.Host, base)
}

func makeStackAPIStackActionHandler(svc target.Service, cache *stackAPICache, store *stackServiceStore, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		var req stackAPIStackActionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		if status, msg := validateStackAPIStackAction(req); status != 0 {
			writeError(w, status, "invalid_stack", msg)
			return
		}
		srv, err := svc.Get(r.Context(), id)
		if err != nil {
			writeServerError(w, err)
			return
		}

		out := stackAPIStackActionDTO{ServerID: id, StackName: req.StackName, Action: req.Action}
		auditOp := func(ok bool) {
			recordAudit(r.Context(), aud, audit.Entry{
				Actor:      auditActor,
				Action:     audit.ActionStackOp,
				TargetType: audit.TargetServer,
				TargetID:   id,
				Detail: map[string]any{
					"service":   "",
					"action":    req.Action,
					"ok":        ok,
					"stackName": req.StackName,
					"transport": "stack-api",
				},
				IP: clientIP(r),
			})
		}
		fail := func(msg string) {
			out.OK = false
			out.Error = truncateLog(msg, 1024)
			auditOp(false)
			writeJSON(w, http.StatusOK, out)
		}
		execFailure := func(err error) {
			if errors.Is(err, target.ErrNotFound) {
				writeServerError(w, err)
				return
			}
			if errors.Is(err, target.ErrCredentialNotFound) || errors.Is(err, target.ErrVaultUnconfigured) {
				auditOp(false)
				writeServerError(w, err)
				return
			}
			fail(humanServiceError(err))
		}

		cctx, cancel := context.WithTimeout(r.Context(), stackAPIActionTimeout)
		defer cancel()

		rec, hasConfig, err := lookupStackServiceForServerStack(r.Context(), store, id, req.StackName)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "读取 Stack服务配置失败")
			return
		}
		var scriptRec *stackServiceRecord
		var scriptDir string
		var scriptBinDir string
		if hasConfig {
			dir, _, err := stackServicePaths(srv, rec)
			if err != nil {
				fail(err.Error())
				return
			}
			scriptRec = &rec
			scriptDir = dir
			scriptBinDir = stackServiceBinDir(srv)
		}
		runScriptCommand := func(op string) (string, bool) {
			command, err := stackServiceScriptCommand(*scriptRec, scriptBinDir, op)
			if err != nil {
				fail(err.Error())
				return "", false
			}
			ok, stdout, errText, err := runStackServiceScriptOp(cctx, svc, srv, scriptDir, command)
			if err != nil {
				execFailure(err)
				return "", false
			}
			if !ok {
				fail(errText)
				return "", false
			}
			return stdout, true
		}

		runStop := func() (string, bool) {
			if scriptRec != nil {
				prepareStoppedStackCache(cctx, srv, cache, req.StackName)
				return runScriptCommand("stop")
			}
			cli, err := stackAPIClientFactory(stackAPIHostPort(srv.Host))
			if err != nil {
				fail(stackAPIErrorText(err))
				return "", false
			}
			defer func() { _ = cli.Close() }()
			prepareStoppedStackCache(cctx, srv, cache, req.StackName)
			res, err := cli.ServiceList(cctx, client.ServiceListOptions{})
			if err != nil {
				fail(stackAPIErrorText(err))
				return "", false
			}
			removed := []string{}
			for _, service := range res.Items {
				if !stackAPIMatchStackService(service, req.StackName) {
					continue
				}
				if _, err := cli.ServiceRemove(cctx, service.ID, client.ServiceRemoveOptions{}); err != nil {
					fail(stackAPIErrorText(err))
					return "", false
				}
				removed = append(removed, service.Spec.Name)
			}
			return strings.Join(removed, ", "), true
		}

		// 服务部署 TAB 的启动/重新部署采用与「部署服务」一致的流程:
		// 先按标签配置替换 env.sh 中的 TAG, 再删除同名 Stack, 最后执行共享启停脚本。
		runConfiguredStart := func() (string, bool) {
			command, err := stackServiceScriptCommand(*scriptRec, scriptBinDir, "start")
			if err != nil {
				fail(err.Error())
				return "", false
			}
			deployTags, tagErr := resolveStackServiceDeployTags(cctx, store, *scriptRec)
			if tagErr != nil {
				fail(tagErr.Error())
				return "", false
			}
			startup := buildStackServiceDeployScript(scriptDir, command, deployTags)
			removedServices, removeErr := removeExistingStackViaEngine(cctx, srv, req.StackName)
			if removeErr != nil {
				fail(removeErr.Error())
				return "", false
			}
			runAs := strings.Join(stackAPIAsAppUser(srv, srv.AppUser, []string{"sh", "-s"}), " ")
			pipeCmd := "printf '%s' " + stackAPIShellQuote(startup) + " | " + runAs
			ok, stdout, errText, err := stackActionCmdResult(cctx, svc, id, []string{"sh", "-c", pipeCmd})
			if err != nil {
				execFailure(err)
				return "", false
			}
			if !ok {
				fail(errText)
				return "", false
			}
			if len(removedServices) > 0 {
				stdout = "已删除已存在的 Stack 服务: " + strings.Join(removedServices, ", ") + "\n" + stdout
			}
			return stdout, true
		}

		runStart := func() (string, bool) {
			if scriptRec != nil {
				return runConfiguredStart()
			}
			script, err := stackAPIStartScriptPath(srv.AppUser, req.StackName)
			if err != nil {
				fail(err.Error())
				return "", false
			}
			// 与流水线「部署Docker STACK服务」一致:通过 sudo -n -i -u <appUser> -- sh -s
			// 以应用用户登录环境执行 stdin 脚本;脚本先 cd 到 start.sh 所在目录再执行它。
			dir := script
			if i := strings.LastIndex(script, "/"); i >= 0 {
				dir = script[:i]
			}
			startup := "cd " + dir + " || exit 1\nset -e\n" + script + "\n"
			runAs := strings.Join(stackAPIAsAppUser(srv, srv.AppUser, []string{"sh", "-s"}), " ")
			pipeCmd := "printf '%s' " + stackAPIShellQuote(startup) + " | " + runAs
			ok, stdout, errText, err := stackActionCmdResult(cctx, svc, id, []string{"sh", "-c", pipeCmd})
			if err != nil {
				execFailure(err)
				return "", false
			}
			if !ok {
				fail(errText)
				return "", false
			}
			return stdout, true
		}

		outputs := []string{}
		switch req.Action {
		case "start":
			stdout, ok := runStart()
			if !ok {
				return
			}
			if stdout != "" {
				outputs = append(outputs, stdout)
			}
		case "stop":
			stdout, ok := runStop()
			if !ok {
				return
			}
			if stdout != "" {
				outputs = append(outputs, stdout)
			}
		case "restart":
			stopOut, ok := runStop()
			if !ok {
				return
			}
			if stopOut != "" {
				outputs = append(outputs, stopOut)
			}
			startOut, ok := runStart()
			if !ok {
				return
			}
			if startOut != "" {
				outputs = append(outputs, startOut)
			}
		}
		refreshStackAPIServicesCache(cctx, srv, cache)
		out.OK = true
		out.Output = truncateLog(strings.Join(outputs, "\n"), 4096)
		auditOp(true)
		writeJSON(w, http.StatusOK, out)
	}
}
