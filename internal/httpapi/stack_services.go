package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/huangchengsir/pipewright/internal/tenantdb"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/huangchengsir/pipewright/internal/audit"
	"github.com/huangchengsir/pipewright/internal/store"
	"github.com/huangchengsir/pipewright/internal/target"
	"github.com/huangchengsir/pipewright/internal/vault"
	"github.com/moby/moby/client"
)

var (
	reStackServiceName        = regexp.MustCompile(`^[A-Za-z0-9_\p{L}][A-Za-z0-9_.\-\p{L}\p{N}]{0,127}$`)
	reStackServiceScriptPath  = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*$`)
	stackServiceDeployModes   = map[string]bool{"deploy.sh": true, "start.sh/stop.sh": true}
	stackServiceTemplateModes = map[string]bool{"input": true, "read": true}
	stackServiceActionOps     = map[string]bool{"push": true, "validate": true, "deploy": true}
	reStackServiceJinjaVar    = regexp.MustCompile(`\{\{-?\s*svc_replicas\s*-?\}\}`)
	reStackServiceManualTag   = regexp.MustCompile(`^[A-Za-z][0-9]{8}-[0-9]{2}$`)
	reStackServiceTagAppID    = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
	reStackServiceRuntimeTag  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	reStackServiceTagVar      = regexp.MustCompile(`^TAG[0-9]+$`)
	reStackServiceTemplateTag = regexp.MustCompile(`\$\{TAG([0-9]+)\}`)
)

type stackServiceTagBinding struct {
	Name     string `json:"name"`
	Value    string `json:"value,omitempty"`
	AppID    string `json:"appId,omitempty"`
	AppLabel string `json:"appLabel,omitempty"`
}

func stackServiceTemplateTagVars(template string) []string {
	matches := reStackServiceTemplateTag.FindAllStringSubmatch(template, -1)
	out := make([]string, 0, len(matches))
	seen := map[string]bool{}
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		name := "TAG" + match[1]
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

func validStackServiceManualTag(value string) bool {
	if !reStackServiceManualTag.MatchString(value) {
		return false
	}
	_, err := time.Parse("20060102", value[1:9])
	return err == nil
}

type stackServiceRecord struct {
	ID             string                   `json:"id"`
	Name           string                   `json:"name"`
	Purpose        string                   `json:"purpose"`
	Template       string                   `json:"template"`
	ServerID       string                   `json:"serverId"`
	ScriptPackage  string                   `json:"scriptPackage"`
	DeployScript   string                   `json:"deployScript"`
	Replicas       string                   `json:"replicas"`
	DeployRepoID   string                   `json:"deployRepoId"`
	TemplateMode   string                   `json:"templateMode"`
	TemplatePath   string                   `json:"templatePath"`
	TemplateCommit string                   `json:"templateCommit"`
	ScriptPaths    []string                 `json:"scriptPaths"`
	EnvScriptPaths []string                 `json:"envScriptPaths"`
	TagMode        string                   `json:"tagMode"`
	TagValue       string                   `json:"tagValue"`
	TagAppID       string                   `json:"tagAppId"`
	TagAppLabel    string                   `json:"tagAppLabel"`
	MultiTag       bool                     `json:"multiTag"`
	TagBindings    []stackServiceTagBinding `json:"tagBindings"`
	CreatedAt      string                   `json:"createdAt"`
	UpdatedAt      string                   `json:"updatedAt"`
}

type stackServiceInput struct {
	Name           string                   `json:"name"`
	Purpose        string                   `json:"purpose"`
	Template       string                   `json:"template"`
	ServerID       string                   `json:"serverId"`
	ScriptPackage  string                   `json:"scriptPackage"`
	DeployScript   string                   `json:"deployScript"`
	Replicas       string                   `json:"replicas"`
	DeployRepoID   string                   `json:"deployRepoId"`
	TemplateMode   string                   `json:"templateMode"`
	TemplatePath   string                   `json:"templatePath"`
	TemplateCommit string                   `json:"templateCommit"`
	ScriptPaths    []string                 `json:"scriptPaths"`
	EnvScriptPaths []string                 `json:"envScriptPaths"`
	TagMode        string                   `json:"tagMode"`
	TagValue       string                   `json:"tagValue"`
	TagAppID       string                   `json:"tagAppId"`
	TagAppLabel    string                   `json:"tagAppLabel"`
	MultiTag       bool                     `json:"multiTag"`
	TagBindings    []stackServiceTagBinding `json:"tagBindings"`
}

type scanner interface {
	Scan(dest ...any) error
}

func isForeignKeyErr(err error) bool { return store.IsForeignKeyErr(err) }

type stackServiceStore struct {
	db *sql.DB
}

func newStackServiceStore(db *sql.DB) *stackServiceStore {
	if db == nil {
		return nil
	}
	return &stackServiceStore{db: db}
}

const stackServiceSelectColumns = `id, name, purpose, template, server_id, script_package, deploy_script, replicas,
	deploy_repo_id, template_mode, template_path, template_commit, script_paths, env_script_paths,
	tag_mode, tag_value, tag_app_id, tag_app_label, multi_tag, tag_bindings, created_at, updated_at`

func scanStackService(sc scanner) (stackServiceRecord, error) {
	var rec stackServiceRecord
	var scriptPathsRaw, envScriptPathsRaw, tagBindingsRaw string
	var multiTag int
	err := sc.Scan(&rec.ID, &rec.Name, &rec.Purpose, &rec.Template, &rec.ServerID, &rec.ScriptPackage, &rec.DeployScript, &rec.Replicas,
		&rec.DeployRepoID, &rec.TemplateMode, &rec.TemplatePath, &rec.TemplateCommit, &scriptPathsRaw, &envScriptPathsRaw,
		&rec.TagMode, &rec.TagValue, &rec.TagAppID, &rec.TagAppLabel, &multiTag, &tagBindingsRaw, &rec.CreatedAt, &rec.UpdatedAt)
	if err != nil {
		return rec, err
	}
	rec.MultiTag = multiTag != 0
	if strings.TrimSpace(scriptPathsRaw) != "" {
		_ = json.Unmarshal([]byte(scriptPathsRaw), &rec.ScriptPaths)
	}
	if strings.TrimSpace(envScriptPathsRaw) != "" {
		_ = json.Unmarshal([]byte(envScriptPathsRaw), &rec.EnvScriptPaths)
	}
	if strings.TrimSpace(tagBindingsRaw) != "" {
		_ = json.Unmarshal([]byte(tagBindingsRaw), &rec.TagBindings)
	}
	if rec.ScriptPaths == nil {
		rec.ScriptPaths = []string{}
	}
	if rec.EnvScriptPaths == nil {
		rec.EnvScriptPaths = []string{}
	}
	if rec.TagBindings == nil {
		rec.TagBindings = []stackServiceTagBinding{}
	}
	return rec, nil
}

func marshalStackServiceTagBindings(bindings []stackServiceTagBinding) string {
	if len(bindings) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(bindings)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func marshalStackServiceScriptPaths(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	raw, err := json.Marshal(paths)
	if err != nil {
		return ""
	}
	return string(raw)
}

func (s *stackServiceStore) list(ctx context.Context) ([]stackServiceRecord, error) {
	rows, err := s.conn(ctx).QueryContext(ctx,
		`SELECT `+stackServiceSelectColumns+`
		 FROM stack_services ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []stackServiceRecord{}
	for rows.Next() {
		rec, err := scanStackService(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *stackServiceStore) get(ctx context.Context, id string) (stackServiceRecord, error) {
	row := s.conn(ctx).QueryRowContext(ctx,
		`SELECT `+stackServiceSelectColumns+`
		 FROM stack_services WHERE id=?`, id)
	rec, err := scanStackService(row)
	if errors.Is(err, sql.ErrNoRows) {
		return rec, sql.ErrNoRows
	}
	return rec, err
}

// findByServerStack 按目标服务器 + Stack 名称解析 Stack服务定义(Stack-API 动作读取
// 配置的部署脚本)。同一服务器同名记录存在多条时取最近更新的一条。
func (s *stackServiceStore) findByServerStack(ctx context.Context, serverID, stackName string) (stackServiceRecord, bool, error) {
	if s == nil {
		return stackServiceRecord{}, false, nil
	}
	row := s.conn(ctx).QueryRowContext(ctx,
		`SELECT `+stackServiceSelectColumns+`
		 FROM stack_services WHERE server_id=? AND name=? ORDER BY updated_at DESC, id DESC LIMIT 1`, serverID, stackName)
	rec, err := scanStackService(row)
	if errors.Is(err, sql.ErrNoRows) {
		return stackServiceRecord{}, false, nil
	}
	if err != nil {
		return stackServiceRecord{}, false, err
	}
	return rec, true, nil
}

func (s *stackServiceStore) deploymentRepoExists(ctx context.Context, id string) (bool, error) {
	if s == nil || strings.TrimSpace(id) == "" {
		return true, nil
	}
	var one int
	err := s.conn(ctx).QueryRowContext(ctx, `SELECT 1 FROM deployment_repositories WHERE id=?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *stackServiceStore) create(ctx context.Context, in stackServiceInput) (stackServiceRecord, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	rec := stackServiceRecord{
		ID:             uuid.NewString(),
		Name:           in.Name,
		Purpose:        in.Purpose,
		Template:       in.Template,
		ServerID:       in.ServerID,
		ScriptPackage:  in.ScriptPackage,
		DeployScript:   in.DeployScript,
		Replicas:       in.Replicas,
		DeployRepoID:   in.DeployRepoID,
		TemplateMode:   in.TemplateMode,
		TemplatePath:   in.TemplatePath,
		TemplateCommit: in.TemplateCommit,
		ScriptPaths:    append([]string(nil), in.ScriptPaths...),
		EnvScriptPaths: append([]string(nil), in.EnvScriptPaths...),
		TagMode:        in.TagMode,
		TagValue:       in.TagValue,
		TagAppID:       in.TagAppID,
		TagAppLabel:    in.TagAppLabel,
		MultiTag:       in.MultiTag,
		TagBindings:    append([]stackServiceTagBinding(nil), in.TagBindings...),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if rec.ScriptPaths == nil {
		rec.ScriptPaths = []string{}
	}
	if rec.EnvScriptPaths == nil {
		rec.EnvScriptPaths = []string{}
	}
	if rec.TagBindings == nil {
		rec.TagBindings = []stackServiceTagBinding{}
	}
	_, err := s.conn(ctx).ExecContext(ctx,
		`INSERT INTO stack_services (id, name, purpose, template, server_id, script_package, deploy_script, replicas,
		 deploy_repo_id, template_mode, template_path, template_commit, script_paths, env_script_paths,
		 tag_mode, tag_value, tag_app_id, tag_app_label, multi_tag, tag_bindings, created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.Name, rec.Purpose, rec.Template, rec.ServerID, rec.ScriptPackage, rec.DeployScript, rec.Replicas,
		rec.DeployRepoID, rec.TemplateMode, rec.TemplatePath, rec.TemplateCommit,
		marshalStackServiceScriptPaths(rec.ScriptPaths), marshalStackServiceScriptPaths(rec.EnvScriptPaths),
		rec.TagMode, rec.TagValue, rec.TagAppID, rec.TagAppLabel, boolToInt(rec.MultiTag), marshalStackServiceTagBindings(rec.TagBindings), rec.CreatedAt, rec.UpdatedAt)
	if err != nil {
		return rec, err
	}
	return rec, nil
}

func (s *stackServiceStore) copyToServer(ctx context.Context, sourceServerID, targetServerID string, ids []string) ([]stackServiceRecord, []string, error) {
	created := []stackServiceRecord{}
	skipped := []string{}
	if len(ids) == 0 {
		return created, skipped, nil
	}
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			selected[trimmed] = true
		}
	}
	if len(selected) == 0 {
		return created, skipped, nil
	}
	rows, err := s.conn(ctx).QueryContext(ctx,
		`SELECT `+stackServiceSelectColumns+` FROM stack_services WHERE server_id=? ORDER BY name, id`, sourceServerID)
	if err != nil {
		return nil, nil, err
	}
	sources := []stackServiceRecord{}
	for rows.Next() {
		rec, scanErr := scanStackService(rows)
		if scanErr != nil {
			_ = rows.Close()
			return nil, nil, scanErr
		}
		if selected[rec.ID] {
			sources = append(sources, rec)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, nil, err
	}
	_ = rows.Close()

	targetNames := map[string]bool{}
	nameRows, err := s.conn(ctx).QueryContext(ctx, `SELECT name FROM stack_services WHERE server_id=?`, targetServerID)
	if err != nil {
		return nil, nil, err
	}
	for nameRows.Next() {
		var name string
		if scanErr := nameRows.Scan(&name); scanErr != nil {
			_ = nameRows.Close()
			return nil, nil, scanErr
		}
		targetNames[name] = true
	}
	if err := nameRows.Err(); err != nil {
		_ = nameRows.Close()
		return nil, nil, err
	}
	_ = nameRows.Close()

	for _, rec := range sources {
		if targetNames[rec.Name] {
			skipped = append(skipped, rec.Name)
			continue
		}
		copied, createErr := s.create(ctx, stackServiceInput{
			Name:           rec.Name,
			Purpose:        rec.Purpose,
			Template:       rec.Template,
			ServerID:       targetServerID,
			ScriptPackage:  rec.ScriptPackage,
			DeployScript:   rec.DeployScript,
			Replicas:       rec.Replicas,
			DeployRepoID:   rec.DeployRepoID,
			TemplateMode:   rec.TemplateMode,
			TemplatePath:   rec.TemplatePath,
			TemplateCommit: rec.TemplateCommit,
			ScriptPaths:    append([]string(nil), rec.ScriptPaths...),
			EnvScriptPaths: append([]string(nil), rec.EnvScriptPaths...),
			TagMode:        rec.TagMode,
			TagValue:       rec.TagValue,
			TagAppID:       rec.TagAppID,
			TagAppLabel:    rec.TagAppLabel,
			MultiTag:       rec.MultiTag,
			TagBindings:    append([]stackServiceTagBinding(nil), rec.TagBindings...),
		})
		if createErr != nil {
			return created, skipped, createErr
		}
		targetNames[rec.Name] = true
		created = append(created, copied)
	}
	return created, skipped, nil
}

func (s *stackServiceStore) update(ctx context.Context, id string, in stackServiceInput) (stackServiceRecord, error) {
	rec, err := s.get(ctx, id)
	if err != nil {
		return rec, err
	}
	rec.Name = in.Name
	rec.Purpose = in.Purpose
	rec.Template = in.Template
	rec.ServerID = in.ServerID
	rec.ScriptPackage = in.ScriptPackage
	rec.DeployScript = in.DeployScript
	rec.Replicas = in.Replicas
	rec.DeployRepoID = in.DeployRepoID
	rec.TemplateMode = in.TemplateMode
	rec.TemplatePath = in.TemplatePath
	rec.TemplateCommit = in.TemplateCommit
	rec.ScriptPaths = append([]string(nil), in.ScriptPaths...)
	if rec.ScriptPaths == nil {
		rec.ScriptPaths = []string{}
	}
	rec.EnvScriptPaths = append([]string(nil), in.EnvScriptPaths...)
	if rec.EnvScriptPaths == nil {
		rec.EnvScriptPaths = []string{}
	}
	rec.TagMode = in.TagMode
	rec.TagValue = in.TagValue
	rec.TagAppID = in.TagAppID
	rec.TagAppLabel = in.TagAppLabel
	rec.MultiTag = in.MultiTag
	rec.TagBindings = append([]stackServiceTagBinding(nil), in.TagBindings...)
	if rec.TagBindings == nil {
		rec.TagBindings = []stackServiceTagBinding{}
	}
	rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_, err = s.conn(ctx).ExecContext(ctx,
		`UPDATE stack_services SET name=?, purpose=?, template=?, server_id=?, script_package=?, deploy_script=?, replicas=?,
		 deploy_repo_id=?, template_mode=?, template_path=?, template_commit=?, script_paths=?, env_script_paths=?,
		 tag_mode=?, tag_value=?, tag_app_id=?, tag_app_label=?, multi_tag=?, tag_bindings=?, updated_at=? WHERE id=?`,
		rec.Name, rec.Purpose, rec.Template, rec.ServerID, rec.ScriptPackage, rec.DeployScript, rec.Replicas,
		rec.DeployRepoID, rec.TemplateMode, rec.TemplatePath, rec.TemplateCommit,
		marshalStackServiceScriptPaths(rec.ScriptPaths), marshalStackServiceScriptPaths(rec.EnvScriptPaths),
		rec.TagMode, rec.TagValue, rec.TagAppID, rec.TagAppLabel, boolToInt(rec.MultiTag), marshalStackServiceTagBindings(rec.TagBindings), rec.UpdatedAt, id)
	if err != nil {
		return rec, err
	}
	return s.get(ctx, id)
}

func (s *stackServiceStore) delete(ctx context.Context, id string) error {
	res, err := s.conn(ctx).ExecContext(ctx, `DELETE FROM stack_services WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func normalizeStackServiceScriptPaths(raw []string) ([]string, string) {
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, item := range raw {
		p := strings.TrimSpace(item)
		if p == "" {
			continue
		}
		if len(p) > 255 || p == "." || p == ".." || strings.Contains(p, "..") || !reStackServiceScriptPath.MatchString(p) {
			return nil, "脚本路径非法"
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, ""
}

func validateStackServiceInput(in stackServiceInput) (stackServiceInput, string) {
	in.Name = strings.TrimSpace(in.Name)
	in.Purpose = strings.TrimSpace(in.Purpose)
	in.ServerID = strings.TrimSpace(in.ServerID)
	in.ScriptPackage = strings.TrimSpace(in.ScriptPackage)
	in.DeployScript = strings.TrimSpace(in.DeployScript)
	in.Replicas = strings.TrimSpace(in.Replicas)
	in.DeployRepoID = strings.TrimSpace(in.DeployRepoID)
	in.TemplateMode = strings.TrimSpace(in.TemplateMode)
	in.TemplatePath = strings.TrimSpace(in.TemplatePath)
	in.TemplateCommit = strings.TrimSpace(in.TemplateCommit)
	in.TagMode = strings.TrimSpace(in.TagMode)
	in.TagValue = strings.TrimSpace(in.TagValue)
	in.TagAppID = strings.TrimSpace(in.TagAppID)
	in.TagAppLabel = strings.TrimSpace(in.TagAppLabel)
	if in.Replicas == "" {
		in.Replicas = "1"
	}
	if in.TemplateMode == "" {
		in.TemplateMode = "input"
	}
	// 模板统一以 LF 换行保存(去除 CRLF/CR),避免 Windows 编辑产生 \r\n。
	in.Template = strings.ReplaceAll(strings.ReplaceAll(in.Template, "\r\n", "\n"), "\r", "\n")
	if in.Name == "" || len(in.Name) > 128 || in.Name == "." || in.Name == ".." || !reStackServiceName.MatchString(in.Name) {
		return in, "Stack 名称非法(仅支持字母/数字/下划线/连字符/点,且不能以点/连字符开头)"
	}
	if len(in.Purpose) > 255 || strings.ContainsAny(in.Purpose, "\r\n\x00") {
		return in, "Stack 用途非法(最多 255 字符且不能包含换行)"
	}
	if strings.TrimSpace(in.Template) == "" {
		return in, "请输入 Stack 服务模板"
	}
	if len(in.Template) > 512<<10 {
		return in, "Stack 服务模板过大(最多 512KB)"
	}
	if in.ServerID == "" || len(in.ServerID) > 128 {
		return in, "请选择目标服务器"
	}
	if len(in.DeployRepoID) > 64 {
		return in, "部署仓库 ID 非法"
	}
	if !stackServiceTemplateModes[in.TemplateMode] {
		return in, "模板来源只能选择输入模板或读取模板"
	}
	if in.TemplateMode == "input" {
		in.TemplatePath = ""
		in.TemplateCommit = ""
	} else {
		if len(in.TemplatePath) > 512 || (in.TemplatePath != "" && !reStackServiceScriptPath.MatchString(in.TemplatePath)) {
			return in, "模板文件路径非法"
		}
		if len(in.TemplateCommit) > 64 {
			return in, "模板 commit hash 非法"
		}
	}
	if !stackServiceDeployModes[in.DeployScript] {
		return in, "部署脚本只能选择 deploy.sh 或 start.sh/stop.sh"
	}
	paths, pathMsg := normalizeStackServiceScriptPaths(in.ScriptPaths)
	if pathMsg != "" {
		return in, pathMsg
	}
	in.ScriptPaths = paths
	envPaths, envPathMsg := normalizeStackServiceScriptPaths(in.EnvScriptPaths)
	if envPathMsg != "" {
		return in, envPathMsg
	}
	in.EnvScriptPaths = envPaths
	envNames := map[string]bool{}
	for _, p := range envPaths {
		base := path.Base(p)
		if envNames[base] {
			return in, "环境脚本不能包含同名文件: " + base
		}
		envNames[base] = true
	}
	if len(paths) == 0 {
		// 脚本包为可选配置；仅当仍填写旧 scriptPackage 字段时校验其文件名格式。
		if in.ScriptPackage != "" && (len(in.ScriptPackage) > 255 || strings.ContainsAny(in.ScriptPackage, "/\\\r\n\x00") || in.ScriptPackage == "." || in.ScriptPackage == "..") {
			return in, "脚本包文件名非法"
		}
	} else {
		switch in.DeployScript {
		case "deploy.sh":
			if len(paths) != 1 || path.Base(paths[0]) != "deploy.sh" {
				return in, "部署脚本为 deploy.sh 时必须且只能选择一个 deploy.sh"
			}
		case "start.sh/stop.sh":
			startCount, stopCount := 0, 0
			for _, p := range paths {
				switch path.Base(p) {
				case "start.sh":
					startCount++
				case "stop.sh":
					stopCount++
				default:
					return in, "部署脚本为 start.sh/stop.sh 时只能选择 start.sh 和 stop.sh"
				}
			}
			if startCount != 1 || stopCount != 1 {
				return in, "部署脚本为 start.sh/stop.sh 时必须且只能选择一个 start.sh 和一个 stop.sh"
			}
		}
		if in.ScriptPackage == "" {
			in.ScriptPackage = paths[0]
		}
	}
	if in.Replicas != "" {
		if len(in.Replicas) > 4 || !regexp.MustCompile(`^\d+$`).MatchString(in.Replicas) {
			return in, "副本数必须为 1-4 位数字"
		}
	}
	if in.MultiTag {
		vars := stackServiceTemplateTagVars(in.Template)
		expected := make(map[string]bool, len(vars))
		for _, name := range vars {
			expected[name] = true
		}
		if len(in.TagBindings) > 100 {
			return in, "多服务独立版本标签数量过多"
		}
		seen := map[string]bool{}
		if len(in.TagBindings) != len(vars) {
			return in, "模板中的标签变量与标签配置数量不一致"
		}
		for i := range in.TagBindings {
			b := &in.TagBindings[i]
			b.Name = strings.TrimSpace(b.Name)
			b.Value = strings.TrimSpace(b.Value)
			b.AppID = strings.TrimSpace(b.AppID)
			b.AppLabel = strings.TrimSpace(b.AppLabel)
			if !reStackServiceTagVar.MatchString(b.Name) || !expected[b.Name] || seen[b.Name] {
				return in, "模板中的标签变量与标签配置不一致: " + b.Name
			}
			seen[b.Name] = true
			switch in.TagMode {
			case "manual":
				if b.Value == "" {
					return in, "请输入标签 " + b.Name
				}
				if !validStackServiceManualTag(b.Value) {
					return in, "标签 " + b.Name + " 格式非法，应为 <char>YYYYMMDD-NN（一位字母+年月日+两位数字）"
				}
				b.AppID = ""
				b.AppLabel = ""
			case "pipeline":
				if b.AppID == "" || !reStackServiceTagAppID.MatchString(b.AppID) {
					return in, "请选择 " + b.Name + " 对应的应用"
				}
				if len(b.AppLabel) > 255 || strings.ContainsAny(b.AppLabel, "\r\n\x00") {
					return in, "所选应用名称非法"
				}
				b.Value = ""
			default:
				return in, "标签方式非法"
			}
		}
		for _, name := range vars {
			if !seen[name] {
				return in, "模板中的标签变量与标签配置不一致: " + name
			}
		}
		in.TagValue = ""
		in.TagAppID = ""
		in.TagAppLabel = ""
	} else {
		in.TagBindings = []stackServiceTagBinding{}
		switch in.TagMode {
		case "":
			// 兼容旧数据/旧 API 调用:未配置标签方式时不改动 env.sh 的 TAG。
			in.TagValue = ""
			in.TagAppID = ""
			in.TagAppLabel = ""
		case "manual":
			if in.TagValue == "" {
				return in, "请输入标签"
			}
			if !validStackServiceManualTag(in.TagValue) {
				return in, "标签格式非法，应为 <char>YYYYMMDD-NN（一位字母+年月日+两位数字）"
			}
			in.TagAppID = ""
			in.TagAppLabel = ""
		case "pipeline":
			if in.TagAppID == "" || !reStackServiceTagAppID.MatchString(in.TagAppID) {
				return in, "请选择从项目-应用配置的流水线获取的应用"
			}
			if len(in.TagAppLabel) > 255 || strings.ContainsAny(in.TagAppLabel, "\r\n\x00") {
				return in, "所选应用名称非法"
			}
			in.TagValue = ""
		default:
			return in, "标签方式非法"
		}
	}
	return in, ""
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

type stackServiceTagApplicationDTO struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func (s *stackServiceStore) tagApplications(ctx context.Context, appUser string) ([]stackServiceTagApplicationDTO, error) {
	out := []stackServiceTagApplicationDTO{}
	appUser = strings.TrimSpace(appUser)
	if s == nil || appUser == "" {
		return out, nil
	}
	rows, err := s.conn(ctx).QueryContext(ctx, `SELECT id, app_name, project_name FROM (
		SELECT p.id AS id, p.name AS app_name, bp.name AS project_name
		FROM workspace_business_projects bp
		JOIN workspace_products wp ON wp.business_project_id = bp.id
		JOIN workspace_applications wa ON wa.product_id = wp.id
		JOIN projects p ON p.id = wa.application_id
		WHERE bp.name = ?
		UNION
		SELECT p.id AS id, p.name AS app_name, bp.name AS project_name
		FROM workspace_business_projects bp
		JOIN workspace_applications wa ON wa.business_project_id = bp.id AND wa.product_id IS NULL
		JOIN projects p ON p.id = wa.application_id
		WHERE bp.name = ?
	) app_options ORDER BY project_name, app_name, id`, appUser, appUser)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, appName, projectName string
		if err := rows.Scan(&id, &appName, &projectName); err != nil {
			return nil, err
		}
		out = append(out, stackServiceTagApplicationDTO{ID: id, Label: projectName + "-" + appName})
	}
	return out, rows.Err()
}

func makeStackServiceTagApplicationsHandler(store *stackServiceStore, svc target.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "Stack服务存储未初始化")
			return
		}
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		serverID := strings.TrimSpace(r.URL.Query().Get("serverId"))
		if serverID == "" || len(serverID) > 128 {
			writeError(w, http.StatusBadRequest, "invalid_server", "请选择目标服务器")
			return
		}
		srv, err := svc.Get(r.Context(), serverID)
		if err != nil {
			if errors.Is(err, target.ErrNotFound) {
				writeError(w, http.StatusBadRequest, "invalid_server", "目标服务器不存在")
				return
			}
			writeServerError(w, err)
			return
		}
		items, err := store.tagApplications(r.Context(), srv.AppUser)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "读取项目目录应用失败")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func resolveStackServiceTagApp(ctx context.Context, store *stackServiceStore, svc target.Service, in stackServiceInput) (stackServiceInput, int, string) {
	if in.TagMode != "pipeline" {
		return in, 0, ""
	}
	srv, err := svc.Get(ctx, in.ServerID)
	if err != nil {
		if errors.Is(err, target.ErrNotFound) {
			return in, http.StatusBadRequest, "目标服务器不存在"
		}
		return in, http.StatusInternalServerError, "目标服务器不可用"
	}
	items, err := store.tagApplications(ctx, srv.AppUser)
	if err != nil {
		return in, http.StatusInternalServerError, "读取项目目录应用失败"
	}
	byID := make(map[string]string, len(items))
	for _, item := range items {
		byID[item.ID] = item.Label
	}
	if in.MultiTag {
		for i := range in.TagBindings {
			label, ok := byID[in.TagBindings[i].AppID]
			if !ok {
				return in, http.StatusBadRequest, "所选应用不在项目目录中与目标服务器应用用户匹配的项目下"
			}
			in.TagBindings[i].AppLabel = label
		}
		return in, 0, ""
	}
	if label, ok := byID[in.TagAppID]; ok {
		in.TagAppLabel = label
		return in, 0, ""
	}
	return in, http.StatusBadRequest, "所选应用不在项目目录中与目标服务器应用用户匹配的项目下"
}

func validateStackServiceDeploymentRepo(ctx context.Context, store *stackServiceStore, deployRepoID string) (int, string) {
	if strings.TrimSpace(deployRepoID) == "" {
		return 0, ""
	}
	ok, err := store.deploymentRepoExists(ctx, deployRepoID)
	if err != nil {
		return http.StatusInternalServerError, "读取部署仓库失败"
	}
	if !ok {
		return http.StatusBadRequest, "部署仓库不存在,请重新选择部署文件来源"
	}
	return 0, ""
}

func stackServiceWriteError(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "stack_service_not_found", "Stack服务不存在")
		return
	}
	writeError(w, http.StatusInternalServerError, "internal", "Stack服务存储失败")
}

func makeListStackServicesHandler(store *stackServiceStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "Stack服务存储未初始化")
			return
		}
		items, err := store.list(r.Context())
		if err != nil {
			stackServiceWriteError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func makeCreateStackServiceHandler(store *stackServiceStore, svc target.Service, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "Stack服务存储未初始化")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req stackServiceInput
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		in := stackServiceInput{
			Name: req.Name, Purpose: req.Purpose, Template: req.Template, ServerID: req.ServerID, ScriptPackage: req.ScriptPackage,
			DeployScript: req.DeployScript, Replicas: req.Replicas, DeployRepoID: req.DeployRepoID,
			TemplateMode: req.TemplateMode, TemplatePath: req.TemplatePath, TemplateCommit: req.TemplateCommit,
			ScriptPaths: req.ScriptPaths, EnvScriptPaths: req.EnvScriptPaths,
			TagMode: req.TagMode, TagValue: req.TagValue, TagAppID: req.TagAppID, TagAppLabel: req.TagAppLabel,
			MultiTag: req.MultiTag, TagBindings: req.TagBindings,
		}
		in, msg := validateStackServiceInput(in)
		if msg != "" {
			writeError(w, http.StatusBadRequest, "invalid_stack_service", msg)
			return
		}
		if status, msg := validateStackServiceDeploymentRepo(r.Context(), store, in.DeployRepoID); status != 0 {
			writeError(w, status, "invalid_stack_service", msg)
			return
		}
		if status, msg := validateStackServiceTarget(r.Context(), svc, in.ServerID); status != 0 {
			writeError(w, status, "invalid_stack_service", msg)
			return
		}
		if next, status, msg := resolveStackServiceTagApp(r.Context(), store, svc, in); status != 0 {
			writeError(w, status, "invalid_stack_service", msg)
			return
		} else {
			in = next
		}
		rec, err := store.create(r.Context(), in)
		if err != nil {
			stackServiceWriteError(w, err)
			return
		}
		recordAudit(r.Context(), aud, audit.Entry{
			Actor: auditActor, Action: "stack_service.create", TargetType: "stack_service", TargetID: rec.ID,
			Detail: map[string]any{"name": rec.Name, "serverId": rec.ServerID}, IP: clientIP(r),
		})
		writeJSON(w, http.StatusCreated, rec)
	}
}

func makeUpdateStackServiceHandler(store *stackServiceStore, svc target.Service, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "Stack服务存储未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req stackServiceInput
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		in := stackServiceInput{
			Name: req.Name, Purpose: req.Purpose, Template: req.Template, ServerID: req.ServerID, ScriptPackage: req.ScriptPackage,
			DeployScript: req.DeployScript, Replicas: req.Replicas, DeployRepoID: req.DeployRepoID,
			TemplateMode: req.TemplateMode, TemplatePath: req.TemplatePath, TemplateCommit: req.TemplateCommit,
			ScriptPaths: req.ScriptPaths, EnvScriptPaths: req.EnvScriptPaths,
			TagMode: req.TagMode, TagValue: req.TagValue, TagAppID: req.TagAppID, TagAppLabel: req.TagAppLabel,
			MultiTag: req.MultiTag, TagBindings: req.TagBindings,
		}
		in, msg := validateStackServiceInput(in)
		if msg != "" {
			writeError(w, http.StatusBadRequest, "invalid_stack_service", msg)
			return
		}
		if status, msg := validateStackServiceDeploymentRepo(r.Context(), store, in.DeployRepoID); status != 0 {
			writeError(w, status, "invalid_stack_service", msg)
			return
		}
		if status, msg := validateStackServiceTarget(r.Context(), svc, in.ServerID); status != 0 {
			writeError(w, status, "invalid_stack_service", msg)
			return
		}
		if next, status, msg := resolveStackServiceTagApp(r.Context(), store, svc, in); status != 0 {
			writeError(w, status, "invalid_stack_service", msg)
			return
		} else {
			in = next
		}
		rec, err := store.update(r.Context(), id, in)
		if err != nil {
			stackServiceWriteError(w, err)
			return
		}
		recordAudit(r.Context(), aud, audit.Entry{
			Actor: auditActor, Action: "stack_service.update", TargetType: "stack_service", TargetID: rec.ID,
			Detail: map[string]any{"name": rec.Name, "serverId": rec.ServerID}, IP: clientIP(r),
		})
		writeJSON(w, http.StatusOK, rec)
	}
}

type stackServiceCopyRequest struct {
	SourceServerID string   `json:"sourceServerId"`
	TargetServerID string   `json:"targetServerId"`
	IDs            []string `json:"ids"`
}

type stackServiceCopyDTO struct {
	Items   []stackServiceRecord `json:"items"`
	Created int                  `json:"created"`
	Skipped []string             `json:"skipped"`
}

func makeCopyStackServicesHandler(store *stackServiceStore, svc target.Service, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "Stack服务存储未初始化")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req stackServiceCopyRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		req.SourceServerID = strings.TrimSpace(req.SourceServerID)
		req.TargetServerID = strings.TrimSpace(req.TargetServerID)
		if req.SourceServerID == "" {
			writeError(w, http.StatusBadRequest, "invalid_stack_service", "请选择源服务器")
			return
		}
		if req.TargetServerID == "" {
			writeError(w, http.StatusBadRequest, "invalid_stack_service", "请选择目的服务器")
			return
		}
		if req.SourceServerID == req.TargetServerID {
			writeError(w, http.StatusBadRequest, "invalid_stack_service", "目的服务器不能与源服务器相同")
			return
		}
		if len(req.IDs) == 0 {
			writeError(w, http.StatusBadRequest, "invalid_stack_service", "请选择要复制的服务")
			return
		}
		if len(req.IDs) > 500 {
			writeError(w, http.StatusBadRequest, "invalid_stack_service", "一次最多复制 500 个服务")
			return
		}
		if status, msg := validateStackServiceTarget(r.Context(), svc, req.TargetServerID); status != 0 {
			writeError(w, status, "invalid_stack_service", msg)
			return
		}
		created, skipped, err := store.copyToServer(r.Context(), req.SourceServerID, req.TargetServerID, req.IDs)
		if err != nil {
			stackServiceWriteError(w, err)
			return
		}
		for _, rec := range created {
			recordAudit(r.Context(), aud, audit.Entry{
				Actor: auditActor, Action: "stack_service.create", TargetType: "stack_service", TargetID: rec.ID,
				Detail: map[string]any{"name": rec.Name, "serverId": rec.ServerID, "copiedFromServerId": req.SourceServerID}, IP: clientIP(r),
			})
		}
		writeJSON(w, http.StatusOK, stackServiceCopyDTO{Items: created, Created: len(created), Skipped: skipped})
	}
}

func makeDeleteStackServiceHandler(store *stackServiceStore, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "Stack服务存储未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		rec, _ := store.get(r.Context(), id)
		if err := store.delete(r.Context(), id); err != nil {
			stackServiceWriteError(w, err)
			return
		}
		recordAudit(r.Context(), aud, audit.Entry{
			Actor: auditActor, Action: "stack_service.delete", TargetType: "stack_service", TargetID: id,
			Detail: map[string]any{"name": rec.Name, "serverId": rec.ServerID}, IP: clientIP(r),
		})
		w.WriteHeader(http.StatusNoContent)
	}
}

func validateStackServiceTarget(ctx context.Context, svc target.Service, serverID string) (int, string) {
	if svc == nil {
		return http.StatusServiceUnavailable, "服务器服务未初始化"
	}
	srv, err := svc.Get(ctx, serverID)
	if err != nil {
		if errors.Is(err, target.ErrNotFound) {
			return http.StatusBadRequest, "目标服务器不存在"
		}
		return http.StatusBadRequest, "目标服务器不可用"
	}
	if srv.Type != target.ServerTypeStack {
		return http.StatusBadRequest, "目标服务器必须是 Docker Stack部署节点"
	}
	return 0, ""
}

type stackServiceDefActionRequest struct {
	Action string `json:"action"` // push|validate|deploy
}

type stackServiceDefActionDTO struct {
	OK     bool   `json:"ok"`
	Output string `json:"output"`
	Error  string `json:"error"`
}

func stackServicePaths(srv *target.Server, rec stackServiceRecord) (string, string, error) {
	if srv == nil || !reStackAPIAppUser.MatchString(srv.AppUser) {
		return "", "", errors.New("目标服务器未配置应用用户或应用用户格式非法,请先编辑服务器补充应用用户")
	}
	if rec.Name == "" || rec.Name == "." || rec.Name == ".." || !reStackServiceName.MatchString(rec.Name) {
		return "", "", errors.New("Stack 名称非法")
	}
	// 与 Stack-API 的 stack path 规则一致: '-' 替换为 '/'(如 comm-app -> comm/app)。
	parts := strings.Split(strings.ReplaceAll(rec.Name, "-", "/"), "/")
	for _, part := range parts {
		if part == "" || len(part) > 128 || part == "." || part == ".." || !reStackAPIPathSegment.MatchString(part) {
			return "", "", errors.New("Stack 名称无法转换为合法路径")
		}
	}
	dir := "/home/" + srv.AppUser + "/stack/" + strings.Join(parts, "/")
	return dir, dir + "/compose.yaml", nil
}

// stackServiceBinDir 返回应用用户共享启停脚本目录 /home/<appUser>/bin。
func stackServiceBinDir(srv *target.Server) string {
	if srv == nil {
		return ""
	}
	return "/home/" + srv.AppUser + "/bin"
}

// stackServicePushHosts 返回当前 Stack 服务器下发的全部节点(主操作节点优先,其余节点按登记顺序去重)。
func stackServicePushHosts(srv *target.Server) []string {
	if srv == nil {
		return nil
	}
	out := make([]string, 0, 1+len(srv.Hosts))
	seen := make(map[string]bool, 1+len(srv.Hosts))
	add := func(host string) {
		host = strings.TrimSpace(host)
		if host == "" || seen[host] {
			return
		}
		seen[host] = true
		out = append(out, host)
	}
	add(srv.Host)
	for _, host := range srv.Hosts {
		add(host)
	}
	return out
}

func stackServiceScriptRelPath(rec stackServiceRecord, basename string) string {
	for _, p := range rec.ScriptPaths {
		if path.Base(p) == basename {
			return basename
		}
	}
	return basename
}

func stackServiceStartCommand(rec stackServiceRecord, binDir string) (string, error) {
	switch rec.DeployScript {
	case "deploy.sh":
		return "bash " + binDir + "/" + stackServiceScriptRelPath(rec, "deploy.sh") + " start", nil
	case "start.sh/stop.sh":
		return "bash " + binDir + "/" + stackServiceScriptRelPath(rec, "start.sh"), nil
	default:
		return "", errors.New("部署脚本配置非法")
	}
}

// listExistingStackServiceNamesViaEngine 通过 Docker Engine API 查询指定 Stack 当前已有的服务名称。
func listExistingStackServiceNamesViaEngine(ctx context.Context, srv *target.Server, stackName string) ([]string, error) {
	cli, err := stackAPIClientFactory(stackAPIHostPort(srv.Host))
	if err != nil {
		return nil, errors.New("连接 Docker Engine API 失败: " + stackAPIErrorText(err))
	}
	defer func() { _ = cli.Close() }()
	res, err := cli.ServiceList(ctx, client.ServiceListOptions{})
	if err != nil {
		return nil, errors.New("查询已存在的 Stack 失败: " + stackAPIErrorText(err))
	}
	names := []string{}
	for _, service := range res.Items {
		if stackAPIMatchStackService(service, stackName) {
			names = append(names, service.Spec.Name)
		}
	}
	sort.Strings(names)
	return names, nil
}

type stackServiceDeployPreviewDTO struct {
	StackName      string             `json:"stackName"`
	Services       []string           `json:"services"`
	ServiceDetails []dockerServiceDTO `json:"serviceDetails"`
	Error          string             `json:"error,omitempty"`
}

func makeStackServiceDeployPreviewHandler(store *stackServiceStore, svc target.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "Stack服务存储未初始化")
			return
		}
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		rec, err := store.get(r.Context(), chi.URLParam(r, "id"))
		if err != nil {
			stackServiceWriteError(w, err)
			return
		}
		actSvc := target.ForContainerAction(svc, "container.operate")
		srv, err := actSvc.Get(r.Context(), rec.ServerID)
		if err != nil {
			writeServerError(w, err)
			return
		}
		out := stackServiceDeployPreviewDTO{StackName: rec.Name, Services: []string{}, ServiceDetails: []dockerServiceDTO{}}
		fail := func(msg string) {
			out.Error = truncateLog(msg, 1024)
			writeJSON(w, http.StatusOK, out)
		}
		if srv.Type != target.ServerTypeStack {
			fail("目标服务器必须是 Docker Stack部署节点")
			return
		}
		cctx, cancel := context.WithTimeout(r.Context(), stackAPIActionTimeout)
		defer cancel()
		snap := collectServerStackAPIServices(cctx, srv)
		if snap.Error != "" {
			fail(snap.Error)
			return
		}
		names := make([]string, 0)
		details := make([]dockerServiceDTO, 0)
		for _, item := range snap.Services {
			if item.StackName != rec.Name && !strings.HasPrefix(item.Name, rec.Name+"_") {
				continue
			}
			names = append(names, item.Name)
			details = append(details, item)
		}
		sort.Strings(names)
		out.Services = names
		out.ServiceDetails = details
		writeJSON(w, http.StatusOK, out)
	}
}

// removeExistingStackViaEngine 在部署前通过 Docker Engine API 查询同名 Stack 的服务并删除；
// 返回删除的 service 名称列表(无同名 Stack 时为空)。确保后续 deploy.sh start 从干净状态创建。
func removeExistingStackViaEngine(ctx context.Context, srv *target.Server, stackName string) ([]string, error) {
	cli, err := stackAPIClientFactory(stackAPIHostPort(srv.Host))
	if err != nil {
		return nil, errors.New("连接 Docker Engine API 失败: " + stackAPIErrorText(err))
	}
	defer func() { _ = cli.Close() }()
	res, err := cli.ServiceList(ctx, client.ServiceListOptions{})
	if err != nil {
		return nil, errors.New("查询已存在的 Stack 失败: " + stackAPIErrorText(err))
	}
	removed := []string{}
	for _, service := range res.Items {
		if !stackAPIMatchStackService(service, stackName) {
			continue
		}
		if _, err := cli.ServiceRemove(ctx, service.ID, client.ServiceRemoveOptions{}); err != nil {
			return removed, errors.New("删除已存在的 Stack 失败: " + stackAPIErrorText(err))
		}
		removed = append(removed, service.Spec.Name)
	}
	return removed, nil
}

// latestCheckImageTag 取某应用项目最后一次运行中「检查镜像」产物携带的 TAG。
func (s *stackServiceStore) latestCheckImageTag(ctx context.Context, projectID string) (string, error) {
	if s == nil || strings.TrimSpace(projectID) == "" {
		return "", errors.New("未选择项目-应用")
	}
	var runID string
	err := s.conn(ctx).QueryRowContext(ctx,
		`SELECT id FROM pipeline_runs WHERE project_id=? ORDER BY created_at DESC, id DESC`+store.Limit(store.DialectOf(s.db), "1"),
		projectID,
	).Scan(&runID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("所选应用没有流水线运行记录")
	}
	if err != nil {
		return "", errors.New("读取流水线运行记录失败")
	}
	rows, err := s.conn(ctx).QueryContext(ctx,
		`SELECT metadata_json FROM run_artifacts WHERE run_id=? ORDER BY created_at ASC, id ASC`, runID)
	if err != nil {
		return "", errors.New("读取流水线运行产物失败")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return "", errors.New("读取流水线运行产物失败")
		}
		var meta map[string]any
		if strings.TrimSpace(raw) == "" || json.Unmarshal([]byte(raw), &meta) != nil {
			continue
		}
		checked, _ := meta["registryChecked"].(bool)
		if !checked {
			continue
		}
		if tag, _ := meta["tag"].(string); strings.TrimSpace(tag) != "" {
			return strings.TrimSpace(tag), nil
		}
	}
	if err := rows.Err(); err != nil {
		return "", errors.New("读取流水线运行产物失败")
	}
	return "", errors.New("最后一次运行未找到检查镜像步骤传递的 TAG")
}

type stackServiceTagUpdate struct {
	Name  string
	Value string
}

func resolveStackServiceDeployTags(ctx context.Context, store *stackServiceStore, rec stackServiceRecord) ([]stackServiceTagUpdate, error) {
	mode := strings.TrimSpace(rec.TagMode)
	if rec.MultiTag {
		if len(rec.TagBindings) == 0 {
			if mode == "" {
				return nil, nil
			}
			return nil, nil
		}
		cache := map[string]string{}
		updates := make([]stackServiceTagUpdate, 0, len(rec.TagBindings))
		for _, binding := range rec.TagBindings {
			name := strings.TrimSpace(binding.Name)
			if !reStackServiceTagVar.MatchString(name) {
				return nil, errors.New("标签变量名非法: " + name)
			}
			var tag string
			switch mode {
			case "manual":
				tag = strings.TrimSpace(binding.Value)
				if !validStackServiceManualTag(tag) {
					return nil, errors.New("标签 " + name + " 格式非法，应为 <char>YYYYMMDD-NN（一位字母+年月日+两位数字）")
				}
			case "pipeline":
				appID := strings.TrimSpace(binding.AppID)
				if cached, ok := cache[appID]; ok {
					tag = cached
				} else {
					resolved, err := store.latestCheckImageTag(ctx, appID)
					if err != nil {
						return nil, fmt.Errorf("%s: %w", name, err)
					}
					if !reStackServiceRuntimeTag.MatchString(resolved) {
						return nil, errors.New("标签 " + name + " 的流水线检查镜像 TAG 非法")
					}
					cache[appID] = resolved
					tag = resolved
				}
			default:
				return nil, errors.New("标签方式非法")
			}
			updates = append(updates, stackServiceTagUpdate{Name: name, Value: tag})
		}
		return updates, nil
	}
	switch mode {
	case "":
		return nil, nil
	case "manual":
		tag := strings.TrimSpace(rec.TagValue)
		if !validStackServiceManualTag(tag) {
			return nil, errors.New("标签格式非法，应为 <char>YYYYMMDD-NN（一位字母+年月日+两位数字）")
		}
		return []stackServiceTagUpdate{{Name: "TAG", Value: tag}}, nil
	case "pipeline":
		tag, err := store.latestCheckImageTag(ctx, rec.TagAppID)
		if err != nil {
			return nil, err
		}
		if !reStackServiceRuntimeTag.MatchString(tag) {
			return nil, errors.New("流水线检查镜像传递的 TAG 非法")
		}
		return []stackServiceTagUpdate{{Name: "TAG", Value: tag}}, nil
	default:
		return nil, errors.New("标签方式非法")
	}
}

// writeStackServiceTagReplacements 在当前 Stack 部署目录中按标签配置替换 env.sh 的 TAG 值。
func writeStackServiceTagReplacements(b *strings.Builder, tags []stackServiceTagUpdate) {
	if len(tags) == 0 {
		return
	}
	b.WriteString("if [ ! -f env.sh ]; then echo 'env.sh 不存在' >&2; exit 1; fi\n")
	for _, item := range tags {
		b.WriteString("awk -v name=")
		b.WriteString(stackAPIShellQuote(item.Name))
		b.WriteString(" -v tag=")
		b.WriteString(stackAPIShellQuote(item.Value))
		b.WriteString(` '
  $0 ~ ("^[[:space:]]*(export[[:space:]]+)?" name "=") {
    i = index($0, "=")
    $0 = substr($0, 1, i) tag
    found = 1
  }
  { print }
  END { if (!found) exit 1 }
' env.sh > env.sh.tmp || { rm -f env.sh.tmp; echo 'env.sh 中未找到对应的标签变量行: `)
		b.WriteString(item.Name)
		b.WriteString("' >&2; exit 1; }\n")
		b.WriteString("cat env.sh.tmp > env.sh\nrm -f env.sh.tmp\n")
	}
}

// buildStackServiceDeployScript 生成部署动作脚本:需要时先替换 env.sh 中对应标签变量的值,再执行部署命令。
func buildStackServiceDeployScript(dir, command string, tags []stackServiceTagUpdate) string {
	var b strings.Builder
	b.WriteString("cd ")
	b.WriteString(dir)
	b.WriteString(" || exit 1\nset -e\n")
	writeStackServiceTagReplacements(&b, tags)
	b.WriteString(command)
	b.WriteString("\n")
	return b.String()
}

// stackServiceScriptCommand 生成 Stack-API 动作在 Stack 部署目录中执行的共享脚本命令。
func stackServiceScriptCommand(rec stackServiceRecord, binDir, op string) (string, error) {
	switch rec.DeployScript {
	case "deploy.sh":
		script := binDir + "/" + stackServiceScriptRelPath(rec, "deploy.sh")
		switch op {
		case "start":
			return "bash " + script + " start", nil
		case "stop":
			return "bash " + script + " stop", nil
		}
	case "start.sh/stop.sh":
		switch op {
		case "start":
			return "bash " + binDir + "/" + stackServiceScriptRelPath(rec, "start.sh"), nil
		case "stop":
			return "bash " + binDir + "/" + stackServiceScriptRelPath(rec, "stop.sh"), nil
		}
	}
	return "", errors.New("部署脚本配置非法")
}

// lookupStackServiceForServerStack 读取匹配某服务器某 Stack 的定义;无定义视为未配置。
func lookupStackServiceForServerStack(ctx context.Context, store *stackServiceStore, serverID, stackName string) (stackServiceRecord, bool, error) {
	return store.findByServerStack(ctx, serverID, stackName)
}

// runStackServiceScriptOp 以应用用户身份在部署目录执行共享启停脚本(start/stop),
// 与 Stack 部署流水线一致通过 sudo -n -i -u <appUser> -- sh -s 传入脚本。
func runStackServiceScriptOp(ctx context.Context, svc target.Service, srv *target.Server, dir, command string) (bool, string, string, error) {
	startup := "cd " + dir + " || exit 1\nset -e\n" + command + "\n"
	runAs := strings.Join(stackAPIAsAppUser(srv, srv.AppUser, []string{"sh", "-s"}), " ")
	pipeCmd := "printf '%s' " + stackAPIShellQuote(startup) + " | " + runAs
	return stackActionCmdResult(ctx, svc, srv.ID, []string{"sh", "-c", pipeCmd})
}

const stackAPIHomeMissingMarker = "__PIPEWRIGHT_HOME_MISSING__"

type stackPushFile struct {
	name    string
	content string
}

func stackServicePathChain(home, dir string) []string {
	rel := strings.TrimPrefix(dir, home)
	if rel == dir || !strings.HasPrefix(rel, "/") {
		return []string{dir}
	}
	parts := strings.Split(strings.Trim(rel, "/"), "/")
	chain := make([]string, 0, len(parts))
	prefix := home
	for _, part := range parts {
		if part == "" {
			continue
		}
		prefix += "/" + part
		chain = append(chain, prefix)
	}
	if len(chain) == 0 {
		return []string{dir}
	}
	return chain
}

func buildStackServicePushScript(srv *target.Server, dir, binDir string, files, binFiles []stackPushFile, scriptNames, binScriptNames []string, tags []stackServiceTagUpdate) string {
	home := "/home/" + srv.AppUser
	var b strings.Builder
	b.WriteString("set -e\n")
	b.WriteString("if [ ! -d " + home + " ]; then\n")
	b.WriteString("  printf '%s\\n' " + stackAPIHomeMissingMarker + "\n")
	b.WriteString("  exit 42\n")
	b.WriteString("fi\n")
	b.WriteString("if [ ! -d " + binDir + " ]; then\n")
	b.WriteString("  mkdir -p " + binDir + "\n")
	b.WriteString("  chown " + srv.AppUser + ":" + srv.AppUser + " " + binDir + "\n")
	b.WriteString("fi\n")
	b.WriteString("if [ ! -d " + dir + " ]; then\n")
	b.WriteString("  mkdir -p " + dir + "\n")
	b.WriteString("  chown " + srv.AppUser + ":" + srv.AppUser + " " + strings.Join(stackServicePathChain(home, dir), " ") + "\n")
	b.WriteString("fi\n")
	b.WriteString("cd " + dir + "\n")
	fileNames := make([]string, 0, len(files))
	for _, file := range files {
		fileNames = append(fileNames, file.name)
		b.WriteString("printf '%s' " + stackAPIShellQuote(file.content) + " > " + file.name + "\n")
	}
	if len(fileNames) > 0 {
		b.WriteString("chown " + srv.AppUser + ":" + srv.AppUser + " " + strings.Join(fileNames, " "))
		if len(scriptNames) > 0 {
			b.WriteString(" && chmod 755 " + strings.Join(scriptNames, " "))
		}
		b.WriteString("\n")
	}
	if len(binFiles) > 0 {
		b.WriteString("cd " + binDir + "\n")
		binFileNames := make([]string, 0, len(binFiles))
		for _, file := range binFiles {
			binFileNames = append(binFileNames, file.name)
			b.WriteString("printf '%s' " + stackAPIShellQuote(file.content) + " > " + file.name + "\n")
		}
		b.WriteString("chown " + srv.AppUser + ":" + srv.AppUser + " " + strings.Join(binFileNames, " "))
		if len(binScriptNames) > 0 {
			b.WriteString(" && chmod 755 " + strings.Join(binScriptNames, " "))
		}
		b.WriteString("\n")
	}
	if len(tags) > 0 {
		b.WriteString("cd " + dir + "\n")
		writeStackServiceTagReplacements(&b, tags)
	}
	return b.String()
}

func makeStackServiceDefActionHandler(store *stackServiceStore, svc target.Service, deployRepos *deploymentRepoStore, v vault.Vault, reader SourceReader, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "Stack服务存储未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		var req stackServiceDefActionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		if !stackServiceActionOps[req.Action] {
			writeError(w, http.StatusBadRequest, "invalid_stack_service_action", "非法动作(push/validate/deploy)")
			return
		}
		rec, err := store.get(r.Context(), id)
		if err != nil {
			stackServiceWriteError(w, err)
			return
		}
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		actSvc := target.ForContainerAction(svc, "container.operate")
		srv, err := actSvc.Get(r.Context(), rec.ServerID)
		if err != nil {
			writeServerError(w, err)
			return
		}
		out := stackServiceDefActionDTO{}
		auditOp := func(ok bool) {
			recordAudit(r.Context(), aud, audit.Entry{
				Actor: auditActor, Action: "stack_service.action", TargetType: "stack_service", TargetID: rec.ID,
				Detail: map[string]any{"name": rec.Name, "serverId": rec.ServerID, "action": req.Action, "ok": ok},
				IP:     clientIP(r),
			})
		}
		fail := func(msg string) {
			out.OK = false
			out.Error = truncateLog(msg, 1024)
			auditOp(false)
			writeJSON(w, http.StatusOK, out)
		}
		execFailure := func(err error) {
			if errors.Is(err, target.ErrNotFound) || errors.Is(err, target.ErrCredentialNotFound) || errors.Is(err, target.ErrVaultUnconfigured) {
				auditOp(false)
				writeServerError(w, err)
				return
			}
			fail(humanServiceError(err))
		}
		if srv.Type != target.ServerTypeStack {
			fail("目标服务器必须是 Docker Stack部署节点")
			return
		}
		dir, composePath, err := stackServicePaths(srv, rec)
		if err != nil {
			fail(err.Error())
			return
		}
		binDir := stackServiceBinDir(srv)
		cctx, cancel := context.WithTimeout(r.Context(), stackAPIActionTimeout)
		defer cancel()

		switch req.Action {
		case "push":
			execStdin, supportsStdin := actSvc.(target.StdinExecutor)
			hostExec, supportsHostStdin := actSvc.(target.HostStdinExecutor)
			if !supportsStdin && !supportsHostStdin {
				fail("当前服务器连接不支持批量下发")
				return
			}
			// 兼容历史记录:旧数据 replicas 为空时按默认副本数 1 渲染,避免输出为空。
			replicas := rec.Replicas
			if strings.TrimSpace(replicas) == "" {
				replicas = "1"
			}
			// 按 Jinja2 变量方式渲染 {{ svc_replicas }}(兼容空白/trim 标记),再替换 <username>。
			content := reStackServiceJinjaVar.ReplaceAllString(rec.Template, replicas)
			content = strings.ReplaceAll(content, "<username>", srv.AppUser)
			content = strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n")
			if !strings.HasSuffix(content, "\n") {
				content += "\n"
			}
			files := []stackPushFile{{name: "compose.yaml", content: content}}
			scriptNames := []string{}
			binFiles := []stackPushFile{}
			binScriptNames := []string{}
			if strings.TrimSpace(rec.DeployRepoID) != "" && (len(rec.ScriptPaths) > 0 || len(rec.EnvScriptPaths) > 0) {
				selectedScripts := make([]string, 0, len(rec.ScriptPaths)+len(rec.EnvScriptPaths))
				selectedScripts = append(selectedScripts, rec.ScriptPaths...)
				selectedScripts = append(selectedScripts, rec.EnvScriptPaths...)
				binPathSet := make(map[string]bool, len(rec.ScriptPaths))
				for _, rel := range rec.ScriptPaths {
					binPathSet[rel] = true
				}
				blobs, fetchErr := readDeploymentRepoFilesContent(cctx, deployRepos, v, reader, rec.DeployRepoID, selectedScripts)
				if fetchErr != nil {
					var readErr *deploymentRepoFileReadError
					switch {
					case errors.As(fetchErr, &readErr):
						if errors.Is(readErr.Err, errSourcePathNotFound) {
							fail("部署仓库中找不到脚本文件: " + readErr.Path)
						} else {
							fail("读取部署仓库脚本失败: " + readErr.Path)
						}
					case errors.Is(fetchErr, sql.ErrNoRows):
						fail("部署仓库不存在,请重新选择部署文件来源")
					default:
						fail("读取部署仓库脚本失败")
					}
					return
				}
				seenNames := map[string]bool{}
				for _, relPath := range selectedScripts {
					fileName := path.Base(relPath)
					if fileName == "" || fileName == "." || fileName == "/" || seenNames[fileName] {
						continue
					}
					cleanPath, valid := cleanRelPath(relPath)
					if !valid || cleanPath == "" {
						fail("脚本路径非法: " + relPath)
						return
					}
					blob, exists := blobs[cleanPath]
					if !exists {
						fail("部署仓库中找不到脚本文件: " + relPath)
						return
					}
					if blob.Binary {
						fail("脚本文件不是文本文件: " + relPath)
						return
					}
					seenNames[fileName] = true
					if binPathSet[relPath] {
						binFiles = append(binFiles, stackPushFile{name: fileName, content: blob.Content})
						binScriptNames = append(binScriptNames, fileName)
					} else {
						files = append(files, stackPushFile{name: fileName, content: blob.Content})
						scriptNames = append(scriptNames, fileName)
					}
				}
			}
			deployTags, tagErr := resolveStackServiceDeployTags(cctx, store, rec)
			if tagErr != nil {
				fail(tagErr.Error())
				return
			}
			// 一次 SSH 连接内完成主目录检查、bin/stack 目录创建/权限链修正、全部文件写入和 chown/chmod。
			scriptText := buildStackServicePushScript(srv, dir, binDir, files, binFiles, scriptNames, binScriptNames, deployTags)
			pushHosts := stackServicePushHosts(srv)
			failures := make([]string, 0)
			for _, host := range pushHosts {
				var res *target.ExecResult
				var runErr error
				switch {
				case supportsStdin && (host == srv.Host || !supportsHostStdin):
					res, runErr = execStdin.ExecStdin(cctx, srv.ID, []string{"sh", "-s"}, strings.NewReader(scriptText))
				case supportsHostStdin:
					res, runErr = hostExec.ExecStdinHost(cctx, srv.ID, host, []string{"sh", "-s"}, strings.NewReader(scriptText))
				default:
					runErr = errors.New("当前服务器连接不支持批量下发")
				}
				prefix := ""
				if len(pushHosts) > 1 {
					prefix = "节点 " + host + " "
				}
				if runErr != nil {
					if len(pushHosts) == 1 {
						execFailure(runErr)
						return
					}
					failures = append(failures, prefix+humanServiceError(runErr))
					continue
				}
				if res == nil {
					if len(pushHosts) == 1 {
						fail("下发文件失败: 空响应")
						return
					}
					failures = append(failures, prefix+"下发文件失败: 空响应")
					continue
				}
				if res.ExitCode != 0 {
					combined := res.Stdout + "\n" + res.Stderr
					homeDir := "/home/" + srv.AppUser
					msg := ""
					if strings.Contains(combined, stackAPIHomeMissingMarker) {
						serverName := srv.Name
						if strings.TrimSpace(serverName) == "" {
							serverName = srv.Host
						}
						msg = fmt.Sprintf("目标服务器 %s ， 应用用户 %s 的主目录 %s 不存在", serverName, srv.AppUser, homeDir)
					} else {
						detail := strings.TrimSpace(res.Stderr)
						if detail == "" {
							detail = strings.TrimSpace(res.Stdout)
						}
						if detail != "" {
							msg = "下发文件失败:" + detail
						} else {
							msg = "下发文件失败"
						}
					}
					if len(pushHosts) == 1 {
						fail(msg)
						return
					}
					failures = append(failures, prefix+msg)
					continue
				}
			}
			if len(failures) > 0 {
				fail("部分节点下发失败:" + strings.Join(failures, "; "))
				return
			}
			uploaded := make([]string, 0, len(files)+len(binFiles))
			for _, file := range files {
				uploaded = append(uploaded, dir+"/"+file.name)
			}
			for _, file := range binFiles {
				uploaded = append(uploaded, binDir+"/"+file.name)
			}
			out.OK = true
			output := "已生成 " + strings.Join(uploaded, ", ")
			if len(pushHosts) > 1 {
				output += "（节点: " + strings.Join(pushHosts, ", ") + "）"
			}
			out.Output = truncateLog(output, 4096)
		case "validate":
			requiredFiles := []string{composePath}
			seenFiles := map[string]bool{composePath: true}
			addFile := func(file string) {
				if file == "" || seenFiles[file] {
					return
				}
				seenFiles[file] = true
				requiredFiles = append(requiredFiles, file)
			}
			if len(rec.ScriptPaths) > 0 {
				for _, rel := range rec.ScriptPaths {
					addFile(binDir + "/" + path.Base(rel))
				}
			} else {
				switch rec.DeployScript {
				case "deploy.sh":
					addFile(binDir + "/deploy.sh")
				case "start.sh/stop.sh":
					addFile(binDir + "/start.sh")
					addFile(binDir + "/stop.sh")
				}
			}
			if len(rec.EnvScriptPaths) > 0 {
				for _, rel := range rec.EnvScriptPaths {
					addFile(dir + "/" + path.Base(rel))
				}
			} else {
				addFile(dir + "/env.sh")
			}
			missingFiles := []string{}
			for _, file := range requiredFiles {
				res, err := actSvc.Exec(cctx, srv.ID, []string{"test", "-f", file})
				if err != nil {
					execFailure(err)
					return
				}
				if res == nil || res.ExitCode != 0 {
					missingFiles = append(missingFiles, file)
				}
			}
			if len(missingFiles) > 0 {
				fail("文件不存在: " + strings.Join(missingFiles, ", "))
				return
			}
			out.OK = true
			out.Output = truncateLog("文件存在: "+strings.Join(requiredFiles, ", "), 4096)
		case "deploy":
			command, err := stackServiceStartCommand(rec, binDir)
			if err != nil {
				fail(err.Error())
				return
			}
			deployTags, tagErr := resolveStackServiceDeployTags(cctx, store, rec)
			if tagErr != nil {
				fail(tagErr.Error())
				return
			}
			startup := buildStackServiceDeployScript(dir, command, deployTags)
			removedServices, removeErr := removeExistingStackViaEngine(cctx, srv, rec.Name)
			if removeErr != nil {
				fail(removeErr.Error())
				return
			}
			runAs := strings.Join(stackAPIAsAppUser(srv, srv.AppUser, []string{"sh", "-s"}), " ")
			pipeCmd := "printf '%s' " + stackAPIShellQuote(startup) + " | " + runAs
			ok, stdout, errText, err := stackActionCmdResult(cctx, actSvc, srv.ID, []string{"sh", "-c", pipeCmd})
			if err != nil {
				execFailure(err)
				return
			}
			if !ok {
				fail(errText)
				return
			}
			if len(removedServices) > 0 {
				stdout = "已删除已存在的 Stack 服务: " + strings.Join(removedServices, ", ") + "\n" + stdout
			}
			out.OK = true
			out.Output = truncateLog(stdout, 4096)
		}
		auditOp(true)
		writeJSON(w, http.StatusOK, out)
	}
}

type stackNodeLabelRequest struct {
	Action    string   `json:"action"` // add|remove
	StackName string   `json:"stackName"`
	NodeIDs   []string `json:"nodeIds"`
}

type stackNodeLabelDTO struct {
	OK      bool   `json:"ok"`
	Updated int    `json:"updated"`
	Error   string `json:"error"`
}

func makeStackAPINodeLabelsHandler(svc target.Service, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req stackNodeLabelRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		if req.Action != "add" && req.Action != "remove" {
			writeError(w, http.StatusBadRequest, "invalid_node_label_action", "非法动作(add/remove)")
			return
		}
		if stack := strings.TrimSpace(req.StackName); stack == "" || stack != req.StackName || len(stack) > 128 || !reStackActionName.MatchString(stack) {
			writeError(w, http.StatusBadRequest, "invalid_stack_service", "Stack 名称非法")
			return
		}
		if len(req.NodeIDs) == 0 || len(req.NodeIDs) > 1000 {
			writeError(w, http.StatusBadRequest, "invalid_node_ids", "请选择要操作的节点")
			return
		}
		nodeIDs := make([]string, 0, len(req.NodeIDs))
		seen := map[string]bool{}
		for _, raw := range req.NodeIDs {
			nid := strings.TrimSpace(raw)
			if nid == "" || nid != raw || len(nid) > 128 || !reStackActionName.MatchString(nid) {
				writeError(w, http.StatusBadRequest, "invalid_node_ids", "节点 ID 非法")
				return
			}
			if !seen[nid] {
				seen[nid] = true
				nodeIDs = append(nodeIDs, nid)
			}
		}
		srv, err := svc.Get(r.Context(), id)
		if err != nil {
			writeServerError(w, err)
			return
		}
		if srv.Type != target.ServerTypeStack {
			writeError(w, http.StatusBadRequest, "invalid_server", "仅 Docker Stack部署节点支持节点标签操作")
			return
		}
		out := stackNodeLabelDTO{}
		fail := func(msg string) {
			out.OK = false
			out.Error = truncateLog(msg, 1024)
			recordAudit(r.Context(), aud, audit.Entry{
				Actor: auditActor, Action: "stack_service.node_label", TargetType: audit.TargetServer, TargetID: id,
				Detail: map[string]any{"stackName": req.StackName, "action": req.Action, "nodeIds": nodeIDs, "ok": false}, IP: clientIP(r),
			})
			writeJSON(w, http.StatusOK, out)
		}
		cli, err := stackAPIClientFactory(stackAPIHostPort(srv.Host))
		if err != nil {
			fail(stackAPIErrorText(err))
			return
		}
		defer func() { _ = cli.Close() }()
		cctx, cancel := context.WithTimeout(r.Context(), stackAPIActionTimeout)
		defer cancel()
		updated := 0
		for _, nid := range nodeIDs {
			inspect, err := cli.NodeInspect(cctx, nid, client.NodeInspectOptions{})
			if err != nil {
				fail(stackAPIErrorText(err))
				return
			}
			node := inspect.Node
			current, hasLabel := node.Spec.Labels["stack"]
			if req.Action == "add" && hasLabel && current == req.StackName {
				continue // 已设为当前 stack 的部署目标:不重复 label-add
			}
			if req.Action == "remove" && (!hasLabel || current != req.StackName) {
				continue // 没有当前 stack 标签:不执行 label-rm
			}
			spec := node.Spec
			labels := make(map[string]string, len(spec.Labels)+1)
			for k, v := range spec.Labels {
				if k == "stack" {
					continue
				}
				labels[k] = v
			}
			if req.Action == "add" {
				labels["stack"] = req.StackName
			}
			spec.Labels = labels
			if _, err := cli.NodeUpdate(cctx, node.ID, client.NodeUpdateOptions{
				Version: node.Version,
				Spec:    spec,
			}); err != nil {
				fail(stackAPIErrorText(err))
				return
			}
			updated++
		}
		out.OK = true
		out.Updated = updated
		recordAudit(r.Context(), aud, audit.Entry{
			Actor: auditActor, Action: "stack_service.node_label", TargetType: audit.TargetServer, TargetID: id,
			Detail: map[string]any{"stackName": req.StackName, "action": req.Action, "nodeIds": nodeIDs, "ok": true}, IP: clientIP(r),
		})
		writeJSON(w, http.StatusOK, out)
	}
}

// conn resolves the caller's per-tenant database for the current request,
// falling back to the master connection when ctx carries no tenant store
// (background jobs and legacy single-administrator sessions).
func (s *stackServiceStore) conn(ctx context.Context) *sql.DB {
	return tenantdb.Select(ctx, s.db)
}
