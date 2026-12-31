package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/huangchengsir/pipewright/internal/target"
)

// serverDTO 是服务器对外响应体(冻结契约;camelCase;无明文/无私钥/无口令)。
type serverDTO struct {
	MetricsAuthorizationState string   `json:"metricsAuthorizationState,omitempty"`
	ID                        string   `json:"id"`
	Name                      string   `json:"name"`
	Type                      string   `json:"type"`
	Host                      string   `json:"host"`
	Port                      int      `json:"port"`
	User                      string   `json:"user"`
	AppUser                   string   `json:"appUser"`
	ShowInStackAPI            bool     `json:"showInStackApi"`
	Hosts                     []string `json:"hosts"`
	Managers                  string   `json:"managers"`
	CredentialID              string   `json:"credentialId"`
	CredentialName            string   `json:"credentialName"`
	CreatedAt                 string   `json:"createdAt"`
	UpdatedAt                 string   `json:"updatedAt"`
}

// toServerDTO 把领域 Server 转为契约 DTO。
func toServerDTO(s *target.Server) serverDTO {
	return serverDTO{
		ID:             s.ID,
		Name:           s.Name,
		Type:           s.Type,
		Host:           s.Host,
		Port:           s.Port,
		User:           s.User,
		AppUser:        s.AppUser,
		ShowInStackAPI: s.ShowInStackAPI,
		Hosts:          append([]string{}, s.Hosts...),
		Managers:       s.Managers,
		CredentialID:   s.CredentialID,
		CredentialName: s.CredentialName,
		CreatedAt:      s.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:      s.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func serverView(ctx context.Context, svc target.Service, server *target.Server) (serverDTO, error) {
	out := toServerDTO(server)
	if states, ok := svc.(target.MetricsAutomationService); ok {
		state, e := states.MetricsAuthorizationState(ctx, server.ID)
		if e != nil {
			return out, e
		}
		out.MetricsAuthorizationState = state
	}
	return out, nil
}

// serverTestDTO 是测试连接响应体(冻结契约)。error 失败时为人读串、成功时为 null。
type serverTestDTO struct {
	OK        bool    `json:"ok"`
	LatencyMs int64   `json:"latencyMs"`
	Output    string  `json:"output"`
	Error     *string `json:"error"`
}

// serverProbeDTO is the login-free TCP SYN availability probe response.
type serverProbeDTO struct {
	OK        bool    `json:"ok"`
	LatencyMs int64   `json:"latencyMs"`
	Error     *string `json:"error"`
}

// writeServerError 把领域错误映射为契约错误码/状态码;绝不回显明文/私钥/口令/栈。
func writeServerError(w http.ResponseWriter, err error) {
	if writeAuthorizationError(w, err) {
		return
	}
	switch {
	case errors.Is(err, target.ErrVaultUnconfigured):
		writeError(w, http.StatusServiceUnavailable, "vault_unconfigured", "保险库未配置 master key,无法取 SSH 凭据")
	case errors.Is(err, target.ErrNotFound):
		writeError(w, http.StatusNotFound, "server_not_found", "服务器不存在")
	case errors.Is(err, target.ErrCredentialNotFound):
		writeError(w, http.StatusUnprocessableEntity, "credential_error", "引用的 SSH 凭据不存在")
	case errors.Is(err, target.ErrEmptyName):
		writeError(w, http.StatusBadRequest, "invalid_server", "服务器名称不能为空")
	case errors.Is(err, target.ErrEmptyHost):
		writeError(w, http.StatusBadRequest, "invalid_server", "主机地址不能为空")
	case errors.Is(err, target.ErrEmptyUser):
		writeError(w, http.StatusBadRequest, "invalid_server", "登录用户不能为空")
	case errors.Is(err, target.ErrEmptyCredentialID):
		writeError(w, http.StatusBadRequest, "invalid_server", "请选择 SSH 凭据")
	case errors.Is(err, target.ErrInvalidPort):
		writeError(w, http.StatusBadRequest, "invalid_server", "端口必须在 1..65535 之间")
	case errors.Is(err, target.ErrInvalidType):
		writeError(w, http.StatusBadRequest, "invalid_server", "服务器类型必须是 vm、container 或 stack 之一")
	case errors.Is(err, target.ErrInvalidAppUser):
		writeError(w, http.StatusBadRequest, "invalid_server", "应用用户格式非法")
	case errors.Is(err, target.ErrInvalidHosts):
		writeError(w, http.StatusBadRequest, "invalid_server", "主机列表格式非法(使用;分隔多个主机/IP,且单个主机不能包含空白)")
	case errors.Is(err, target.ErrInvalidPrimaryHost):
		writeError(w, http.StatusBadRequest, "invalid_server", "请选择主操作节点")
	default:
		// 内部错误:不泄漏细节。
		writeError(w, http.StatusInternalServerError, "internal", "服务器内部错误")
	}
}

func firstBoolPtr(vals ...*bool) *bool {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

// parseServerHostsRequest 解析 create/update 请求中的 hosts 字段,兼容 JSON 字符串数组与
// 用 ';' 分隔的字符串;nil/缺省表示未提供(更新时不修改)。
func parseServerHostsRequest(raw json.RawMessage) ([]string, bool, error) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	if strings.TrimSpace(string(raw)) == "null" {
		return nil, true, nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		if list == nil {
			list = []string{}
		}
		return list, true, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return splitServerHostsText(s), true, nil
	}
	return nil, false, errors.New("invalid hosts")
}

func splitServerHostsText(s string) []string {
	parts := strings.Split(s, ";")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// makeListServersHandler 返回 GET /api/servers handler → { items: [...] }。
func makeListServersHandler(svc target.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		servers, err := svc.List(r.Context())
		if err != nil {
			writeServerError(w, err)
			return
		}
		out := make([]serverDTO, 0, len(servers))
		for _, s := range servers {
			view, e := serverView(r.Context(), svc, s)
			if e != nil {
				writeServerError(w, e)
				return
			}
			out = append(out, view)
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": out})
	}
}

// makeGetServerHandler 返回 GET /api/servers/{id} handler。
func makeGetServerHandler(svc target.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		s, err := svc.Get(r.Context(), chi.URLParam(r, "id"))
		if err != nil {
			writeServerError(w, err)
			return
		}
		view, e := serverView(r.Context(), svc, s)
		if e != nil {
			writeServerError(w, e)
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// makeCreateServerHandler 返回 POST /api/servers handler。
func makeCreateServerHandler(svc target.Service, cache *stackAPICache) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		var req struct {
			Name                  string          `json:"name"`
			Type                  string          `json:"type"`
			Host                  string          `json:"host"`
			Hosts                 json.RawMessage `json:"hosts"`
			PrimaryHost           string          `json:"primaryHost"`
			Port                  int             `json:"port"`
			User                  string          `json:"user"`
			CredentialID          string          `json:"credentialId"`
			AppUser               string          `json:"appUser"`
			ShowInStackAPI        *bool           `json:"showInStackApi"`
			StackApiDefault       *bool           `json:"stackApiDefault"`
			DefaultShowInStackApi *bool           `json:"defaultShowInStackApi"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		hosts, hostsProvided, hostsErr := parseServerHostsRequest(req.Hosts)
		if hostsErr != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "主机列表格式错误")
			return
		}
		rawHost := strings.TrimSpace(req.Host)
		if primary := strings.TrimSpace(req.PrimaryHost); primary != "" {
			if !hostsProvided && strings.Contains(rawHost, ";") {
				hosts = splitServerHostsText(rawHost)
				hostsProvided = true
			}
			rawHost = primary
		} else if !hostsProvided && strings.Contains(rawHost, ";") {
			hosts = splitServerHostsText(rawHost)
			hostsProvided = true
		}
		if !hostsProvided {
			hosts = nil
		}
		showInStackAPI := false
		if p := firstBoolPtr(req.ShowInStackAPI, req.StackApiDefault, req.DefaultShowInStackApi); p != nil {
			showInStackAPI = *p
		}
		s, err := svc.Create(r.Context(), target.CreateInput{
			Name:           req.Name,
			Host:           rawHost,
			Hosts:          hosts,
			Port:           req.Port,
			User:           req.User,
			CredentialID:   req.CredentialID,
			Type:           req.Type,
			AppUser:        req.AppUser,
			ShowInStackAPI: showInStackAPI,
		})
		if err != nil {
			writeServerError(w, err)
			return
		}
		if s.Type == target.ServerTypeStack {
			s.Managers = syncStackNodesForServer(r.Context(), svc, s, cache)
		}
		view, e := serverView(r.Context(), svc, s)
		if e != nil {
			writeServerError(w, e)
			return
		}
		writeJSON(w, http.StatusCreated, view)
	}
}

// makeUpdateServerHandler 返回 PUT /api/servers/{id} handler。
func makeUpdateServerHandler(svc target.Service, cache *stackAPICache) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		var req struct {
			Name                  *string         `json:"name"`
			Type                  *string         `json:"type"`
			Host                  *string         `json:"host"`
			Hosts                 json.RawMessage `json:"hosts"`
			PrimaryHost           string          `json:"primaryHost"`
			Port                  *int            `json:"port"`
			User                  *string         `json:"user"`
			CredentialID          *string         `json:"credentialId"`
			AppUser               *string         `json:"appUser"`
			ShowInStackAPI        *bool           `json:"showInStackApi"`
			StackApiDefault       *bool           `json:"stackApiDefault"`
			DefaultShowInStackApi *bool           `json:"defaultShowInStackApi"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		hosts, hostsProvided, hostsErr := parseServerHostsRequest(req.Hosts)
		if hostsErr != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "主机列表格式错误")
			return
		}
		host := req.Host
		rawHost := ""
		if host != nil {
			rawHost = strings.TrimSpace(*host)
			trimmed := rawHost
			host = &trimmed
		}
		if primary := strings.TrimSpace(req.PrimaryHost); primary != "" {
			if !hostsProvided && strings.Contains(rawHost, ";") {
				hosts = splitServerHostsText(rawHost)
				hostsProvided = true
			}
			host = &primary
		} else if !hostsProvided && strings.Contains(rawHost, ";") {
			hosts = splitServerHostsText(rawHost)
			hostsProvided = true
		}
		var updateHosts []string
		if hostsProvided {
			if hosts == nil {
				hosts = []string{}
			}
			updateHosts = hosts
		}
		s, err := svc.Update(r.Context(), id, target.UpdateInput{
			Name:           req.Name,
			Host:           host,
			Hosts:          updateHosts,
			Port:           req.Port,
			User:           req.User,
			CredentialID:   req.CredentialID,
			Type:           req.Type,
			AppUser:        req.AppUser,
			ShowInStackAPI: firstBoolPtr(req.ShowInStackAPI, req.StackApiDefault, req.DefaultShowInStackApi),
		})
		if err != nil {
			writeServerError(w, err)
			return
		}
		if s.Type == target.ServerTypeStack {
			s.Managers = syncStackNodesForServer(r.Context(), svc, s, cache)
		} else if cache != nil {
			_ = cache.deleteServer(r.Context(), s.ID)
		}
		view, e := serverView(r.Context(), svc, s)
		if e != nil {
			writeServerError(w, e)
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// makeDeleteServerHandler 返回 DELETE /api/servers/{id} handler。
func makeDeleteServerHandler(svc target.Service, cache *stackAPICache) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		if err := svc.Delete(r.Context(), id); err != nil {
			writeServerError(w, err)
			return
		}
		if cache != nil {
			_ = cache.deleteServer(r.Context(), id)
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// makeTestServerHandler 返回 POST /api/servers/{id}/test handler。
// 经 SSH 实连跑只读探测命令;失败映射为 200 + ok=false + 人读 error(绝不含凭据明文)。
// 仅服务器/凭据不存在、保险库未配置等定位类错误才走 writeServerError(404/422/503)。
func makeTestServerHandler(svc target.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		res, err := svc.Test(r.Context(), chi.URLParam(r, "id"))
		if err != nil {
			writeServerError(w, err)
			return
		}
		var errStr *string
		if res.Err != "" {
			s := res.Err
			errStr = &s
		}
		writeJSON(w, http.StatusOK, serverTestDTO{
			OK:        res.OK,
			LatencyMs: res.LatencyMs,
			Output:    res.Output,
			Error:     errStr,
		})
	}
}

// makeProbeServerHandler 返回 GET /api/servers/{id}/probe handler。
// 只做 TCP SYN 半开端口探测(类似 nmap -sS),不取凭据、不登录 SSH、不执行命令。
// 仅有 server.inspect 权限即可探测;同一目标有冷却/并发限流,避免半开连接堆积。
func makeProbeServerHandler(svc target.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		res, err := svc.Probe(r.Context(), chi.URLParam(r, "id"))
		if err != nil {
			writeServerError(w, err)
			return
		}
		var errStr *string
		if res.Err != "" {
			s := res.Err
			errStr = &s
		}
		writeJSON(w, http.StatusOK, serverProbeDTO{
			OK:        res.OK,
			LatencyMs: res.LatencyMs,
			Error:     errStr,
		})
	}
}
