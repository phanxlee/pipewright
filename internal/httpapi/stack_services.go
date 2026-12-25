package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/huangchengsir/pipewright/internal/audit"
	"github.com/huangchengsir/pipewright/internal/target"
	"github.com/moby/moby/client"
)

var (
	reStackServiceName      = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	stackServiceDeployModes = map[string]bool{"deploy.sh": true, "start.sh/stop.sh": true}
	stackServiceActionOps   = map[string]bool{"push": true, "validate": true, "deploy": true}
	reStackServiceJinjaVar  = regexp.MustCompile(`\{\{-?\s*svc_replicas\s*-?\}\}`)
)

type stackServiceRecord struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Template      string `json:"template"`
	ServerID      string `json:"serverId"`
	ScriptPackage string `json:"scriptPackage"`
	DeployScript  string `json:"deployScript"`
	Replicas      string `json:"replicas"`
	CreatedAt     string `json:"createdAt"`
	UpdatedAt     string `json:"updatedAt"`
}

type stackServiceInput struct {
	Name          string `json:"name"`
	Template      string `json:"template"`
	ServerID      string `json:"serverId"`
	ScriptPackage string `json:"scriptPackage"`
	DeployScript  string `json:"deployScript"`
	Replicas      string `json:"replicas"`
}

type stackServiceStore struct {
	db *sql.DB
}

func newStackServiceStore(db *sql.DB) *stackServiceStore {
	if db == nil {
		return nil
	}
	return &stackServiceStore{db: db}
}

func (s *stackServiceStore) list(ctx context.Context) ([]stackServiceRecord, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, template, server_id, script_package, deploy_script, replicas, created_at, updated_at
		 FROM stack_services ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []stackServiceRecord{}
	for rows.Next() {
		var rec stackServiceRecord
		if err := rows.Scan(&rec.ID, &rec.Name, &rec.Template, &rec.ServerID, &rec.ScriptPackage, &rec.DeployScript, &rec.Replicas, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *stackServiceStore) get(ctx context.Context, id string) (stackServiceRecord, error) {
	var rec stackServiceRecord
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, template, server_id, script_package, deploy_script, replicas, created_at, updated_at
		 FROM stack_services WHERE id=?`, id).
		Scan(&rec.ID, &rec.Name, &rec.Template, &rec.ServerID, &rec.ScriptPackage, &rec.DeployScript, &rec.Replicas, &rec.CreatedAt, &rec.UpdatedAt)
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
	var rec stackServiceRecord
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, template, server_id, script_package, deploy_script, replicas, created_at, updated_at
		 FROM stack_services WHERE server_id=? AND name=? ORDER BY updated_at DESC, id DESC LIMIT 1`, serverID, stackName).
		Scan(&rec.ID, &rec.Name, &rec.Template, &rec.ServerID, &rec.ScriptPackage, &rec.DeployScript, &rec.Replicas, &rec.CreatedAt, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return stackServiceRecord{}, false, nil
	}
	if err != nil {
		return stackServiceRecord{}, false, err
	}
	return rec, true, nil
}

func (s *stackServiceStore) create(ctx context.Context, in stackServiceInput) (stackServiceRecord, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	rec := stackServiceRecord{
		ID:            uuid.NewString(),
		Name:          in.Name,
		Template:      in.Template,
		ServerID:      in.ServerID,
		ScriptPackage: in.ScriptPackage,
		DeployScript:  in.DeployScript,
		Replicas:      in.Replicas,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO stack_services (id, name, template, server_id, script_package, deploy_script, replicas, created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.Name, rec.Template, rec.ServerID, rec.ScriptPackage, rec.DeployScript, rec.Replicas, rec.CreatedAt, rec.UpdatedAt)
	if err != nil {
		return rec, err
	}
	return rec, nil
}

func (s *stackServiceStore) update(ctx context.Context, id string, in stackServiceInput) (stackServiceRecord, error) {
	rec, err := s.get(ctx, id)
	if err != nil {
		return rec, err
	}
	rec.Name = in.Name
	rec.Template = in.Template
	rec.ServerID = in.ServerID
	rec.ScriptPackage = in.ScriptPackage
	rec.DeployScript = in.DeployScript
	rec.Replicas = in.Replicas
	rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_, err = s.db.ExecContext(ctx,
		`UPDATE stack_services SET name=?, template=?, server_id=?, script_package=?, deploy_script=?, replicas=?, updated_at=? WHERE id=?`,
		rec.Name, rec.Template, rec.ServerID, rec.ScriptPackage, rec.DeployScript, rec.Replicas, rec.UpdatedAt, id)
	if err != nil {
		return rec, err
	}
	return rec, nil
}

func (s *stackServiceStore) delete(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM stack_services WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func validateStackServiceInput(in stackServiceInput) (stackServiceInput, string) {
	in.Name = strings.TrimSpace(in.Name)
	in.ServerID = strings.TrimSpace(in.ServerID)
	in.ScriptPackage = strings.TrimSpace(in.ScriptPackage)
	in.DeployScript = strings.TrimSpace(in.DeployScript)
	in.Replicas = strings.TrimSpace(in.Replicas)
	if in.Replicas == "" {
		in.Replicas = "1"
	}
	// 模板统一以 LF 换行保存(去除 CRLF/CR),避免 Windows 编辑产生 \r\n。
	in.Template = strings.ReplaceAll(strings.ReplaceAll(in.Template, "\r\n", "\n"), "\r", "\n")
	if in.Name == "" || len(in.Name) > 128 || in.Name == "." || in.Name == ".." || !reStackServiceName.MatchString(in.Name) {
		return in, "Stack 名称非法(仅支持字母/数字/下划线/连字符/点,且不能以点/连字符开头)"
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
	if in.ScriptPackage == "" || len(in.ScriptPackage) > 255 || strings.ContainsAny(in.ScriptPackage, "/\\\r\n\x00") || in.ScriptPackage == "." || in.ScriptPackage == ".." {
		return in, "脚本包文件名非法"
	}
	if !stackServiceDeployModes[in.DeployScript] {
		return in, "部署脚本只能选择 deploy.sh 或 start.sh/stop.sh"
	}
	if in.Replicas != "" {
		if len(in.Replicas) > 4 || !regexp.MustCompile(`^\d+$`).MatchString(in.Replicas) {
			return in, "副本数必须为 1-4 位数字"
		}
	}
	return in, ""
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
		in := stackServiceInput{Name: req.Name, Template: req.Template, ServerID: req.ServerID, ScriptPackage: req.ScriptPackage, DeployScript: req.DeployScript, Replicas: req.Replicas}
		in, msg := validateStackServiceInput(in)
		if msg != "" {
			writeError(w, http.StatusBadRequest, "invalid_stack_service", msg)
			return
		}
		if status, msg := validateStackServiceTarget(r.Context(), svc, in.ServerID); status != 0 {
			writeError(w, status, "invalid_stack_service", msg)
			return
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
		in := stackServiceInput{Name: req.Name, Template: req.Template, ServerID: req.ServerID, ScriptPackage: req.ScriptPackage, DeployScript: req.DeployScript, Replicas: req.Replicas}
		in, msg := validateStackServiceInput(in)
		if msg != "" {
			writeError(w, http.StatusBadRequest, "invalid_stack_service", msg)
			return
		}
		if status, msg := validateStackServiceTarget(r.Context(), svc, in.ServerID); status != 0 {
			writeError(w, status, "invalid_stack_service", msg)
			return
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

func stackServiceStartCommand(rec stackServiceRecord, dir string) (string, error) {
	switch rec.DeployScript {
	case "deploy.sh":
		return dir + "/deploy.sh start", nil
	case "start.sh/stop.sh":
		return dir + "/start.sh", nil
	default:
		return "", errors.New("部署脚本配置非法")
	}
}

// stackServiceScriptCommand 生成 Stack-API 动作在 Stack 部署目录中执行的脚本命令。
func stackServiceScriptCommand(deployScript, op string) (string, error) {
	switch deployScript {
	case "deploy.sh":
		switch op {
		case "start":
			return "bash deploy.sh start", nil
		case "stop":
			return "bash deploy.sh stop", nil
		}
	case "start.sh/stop.sh":
		switch op {
		case "start":
			return "bash start.sh", nil
		case "stop":
			return "bash stop.sh", nil
		}
	}
	return "", errors.New("部署脚本配置非法")
}

// lookupStackServiceForServerStack 读取匹配某服务器某 Stack 的定义;无定义视为未配置。
func lookupStackServiceForServerStack(ctx context.Context, store *stackServiceStore, serverID, stackName string) (stackServiceRecord, bool, error) {
	return store.findByServerStack(ctx, serverID, stackName)
}

// runStackServiceScriptOp 以应用用户身份在部署目录执行配置脚本(start/stop),
// 与 Stack 部署流水线一致通过 sudo -n -i -u <appUser> -- sh -s 传入脚本。
func runStackServiceScriptOp(ctx context.Context, svc target.Service, srv *target.Server, dir, command string) (bool, string, string, error) {
	startup := "cd " + dir + " || exit 1\nset -e\n" + command + "\n"
	runAs := strings.Join(stackAPIAsAppUser(srv, srv.AppUser, []string{"sh", "-s"}), " ")
	pipeCmd := "printf '%s' " + stackAPIShellQuote(startup) + " | " + runAs
	return stackActionCmdResult(ctx, svc, srv.ID, []string{"sh", "-c", pipeCmd})
}

func makeStackServiceDefActionHandler(store *stackServiceStore, svc target.Service, aud audit.Recorder) http.HandlerFunc {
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
		cctx, cancel := context.WithTimeout(r.Context(), stackAPIActionTimeout)
		defer cancel()

		switch req.Action {
		case "push":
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
			if err := actSvc.Upload(cctx, srv.ID, strings.NewReader(content), composePath); err != nil {
				execFailure(err)
				return
			}
			out.OK = true
			out.Output = truncateLog("已生成 "+composePath, 4096)
		case "validate":
			res, err := actSvc.Exec(cctx, srv.ID, []string{"test", "-f", composePath})
			if err != nil {
				execFailure(err)
				return
			}
			if res == nil || res.ExitCode != 0 {
				fail("文件不存在: " + composePath)
				return
			}
			out.OK = true
			out.Output = truncateLog("文件存在: "+composePath, 4096)
		case "deploy":
			command, err := stackServiceStartCommand(rec, dir)
			if err != nil {
				fail(err.Error())
				return
			}
			startup := "cd " + dir + " || exit 1\nset -e\n" + command + "\n"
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
			out.OK = true
			out.Output = stdout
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
