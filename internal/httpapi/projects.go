package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/huangchengsir/pipewright/internal/audit"
	"github.com/huangchengsir/pipewright/internal/consolelog"
	"github.com/huangchengsir/pipewright/internal/gitauth"
	"github.com/huangchengsir/pipewright/internal/project"
	"github.com/huangchengsir/pipewright/internal/releaseguard"
	"github.com/huangchengsir/pipewright/internal/tenancy"
)

// projectDTO 是项目对外响应体(冻结契约;camelCase;无明文/无密文)。
// lastRunStatus / targetServers 本期为占位(null / []),数据由后续 story 填。
type projectDTO struct {
	ConfigRevision  string   `json:"configRevision,omitempty"`
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	RepoURL         string   `json:"repoUrl"`
	DefaultBranch   string   `json:"defaultBranch"`
	CredentialID    string   `json:"credentialId"`
	CredentialName  string   `json:"credentialName"`
	PacEnabled      bool     `json:"pacEnabled"`
	PRStatusEnabled bool     `json:"prStatusEnabled"`
	InsecureSkipTLS bool     `json:"insecureSkipTls"`
	LastRunStatus   *string  `json:"lastRunStatus"`
	TargetServers   []string `json:"targetServers"`
	CreatedAt       string   `json:"createdAt"`
	UpdatedAt       string   `json:"updatedAt"`
}

type projectLatestRunStatusReader interface {
	LatestRunStatusMap(context.Context, []string) (map[string]string, error)
}

func projectLatestRunStatuses(ctx context.Context, svc project.Service, ids []string) map[string]string {
	reader, ok := svc.(projectLatestRunStatusReader)
	if !ok {
		return nil
	}
	statuses, err := reader.LatestRunStatusMap(ctx, ids)
	if err != nil {
		return nil
	}
	return statuses
}

func applyProjectLastRunStatus(dto *projectDTO, domainStatus string) {
	if dto == nil || domainStatus == "" {
		return
	}
	if status := workspaceCardRunStatus(domainStatus); status != "" {
		dto.LastRunStatus = &status
	}
}

// toProjectDTO 把领域 Project 转为契约 DTO。
func toProjectDTO(p *project.Project) projectDTO {
	revision := ""
	if p.ConfigRevision > 0 {
		revision = fmt.Sprintf("cfg-%d", p.ConfigRevision)
	}
	return projectDTO{
		ConfigRevision:  revision,
		ID:              p.ID,
		Name:            p.Name,
		RepoURL:         p.RepoURL,
		DefaultBranch:   p.DefaultBranch,
		CredentialID:    p.CredentialID,
		CredentialName:  p.CredentialName,
		PacEnabled:      p.PacEnabled,
		PRStatusEnabled: p.PRStatusEnabled,
		InsecureSkipTLS: p.InsecureSkipTLS,
		LastRunStatus:   nil,        // 本期占位:尚无运行
		TargetServers:   []string{}, // 本期占位:空集合
		CreatedAt:       p.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:       p.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// writeProjectError 把领域错误映射为契约错误码/状态码;绝不回显明文/凭据/栈。
func writeProjectError(w http.ResponseWriter, err error) {
	if errors.Is(err, tenancy.ErrForbidden) || errors.Is(err, tenancy.ErrConflict) {
		accessError(w, err)
		return
	}
	switch {
	case errors.Is(err, project.ErrVaultUnconfigured):
		writeError(w, http.StatusUnprocessableEntity, "vault_unconfigured", "保险库未配置 master key,无法校验仓库连通")
	case errors.Is(err, project.ErrCredentialError),
		errors.Is(err, project.ErrCredentialNotFound):
		writeError(w, http.StatusUnprocessableEntity, "credential_error", "凭据无效或无权限,无法访问该仓库")
	case errors.Is(err, project.ErrRepoPolicyBlocked):
		writeError(w, http.StatusUnprocessableEntity, "repo_policy_blocked", "仓库地址被访问策略拒绝。使用本机 Gitea 时，请管理员登记对应仓库")
	case errors.Is(err, project.ErrRepoUnreachable):
		writeError(w, http.StatusUnprocessableEntity, "repo_unreachable", "仓库地址不可达,请检查地址")
	case errors.Is(err, project.ErrUnsupportedRepoProtocol):
		writeError(w, http.StatusUnprocessableEntity, "unsupported_repo_protocol", "目前仅支持 HTTP/HTTPS 仓库地址,暂不支持 Git SSH")
	case errors.Is(err, project.ErrNotFound):
		writeError(w, http.StatusNotFound, "project_not_found", "项目不存在")
	case errors.Is(err, project.ErrProjectHasActiveRuns):
		writeError(w, http.StatusConflict, "project_has_active_runs", "该项目有进行中的运行,无法删除")
	case errors.Is(err, project.ErrEmptyName):
		writeError(w, http.StatusBadRequest, "invalid_project", "项目名称不能为空")
	case errors.Is(err, project.ErrEmptyRepoURL):
		writeError(w, http.StatusBadRequest, "invalid_project", "仓库地址不能为空")
	case errors.Is(err, project.ErrEmptyCredentialID):
		writeError(w, http.StatusBadRequest, "invalid_project", "请选择仓库凭据")
	default:
		// 内部错误:不泄漏细节。
		writeError(w, http.StatusInternalServerError, "internal", "服务器内部错误")
	}
}

// atoiDefault 解析十进制整数;空串/非法值返回 def。
func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// makeListProjectsHandler 返回 GET /api/projects handler。
func makeListProjectsHandler(svc project.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "项目服务未初始化")
			return
		}
		// 可选分页参数(默认第 1 页);响应保持冻结契约:仍是 projectDTO 数组。
		page := atoiDefault(r.URL.Query().Get("page"), 1)
		pageSize := atoiDefault(r.URL.Query().Get("pageSize"), project.DefaultPageSize)
		res, err := svc.ListPaged(r.Context(), page, pageSize)
		if err != nil {
			writeProjectError(w, err)
			return
		}
		ids := make([]string, 0, len(res.Items))
		for i := range res.Items {
			ids = append(ids, res.Items[i].ID)
		}
		statuses := projectLatestRunStatuses(r.Context(), svc, ids)
		out := make([]projectDTO, 0, len(res.Items))
		for i := range res.Items {
			dto := toProjectDTO(&res.Items[i])
			applyProjectLastRunStatus(&dto, statuses[res.Items[i].ID])
			out = append(out, dto)
		}
		// 分页元信息经响应头暴露(不破坏数组契约;前端可选读取)。
		w.Header().Set("X-Total-Count", strconv.Itoa(res.Total))
		w.Header().Set("X-Page", strconv.Itoa(res.Page))
		w.Header().Set("X-Page-Size", strconv.Itoa(res.PageSize))
		writeJSON(w, http.StatusOK, out)
	}
}

// makeCreateProjectHandler 返回 POST /api/projects handler。
// 创建成功后追加 project_create 审计(detail 仅项目元数据)。
func makeCreateProjectHandler(svc project.Service, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "项目服务未初始化")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		var req struct {
			Name            string `json:"name"`
			RepoURL         string `json:"repoUrl"`
			CredentialID    string `json:"credentialId"`
			DefaultBranch   string `json:"defaultBranch"`
			InsecureSkipTLS bool   `json:"insecureSkipTls"`
			SkipTLSVerify   *bool  `json:"skipTlsVerify"`
			SkipTLS         *bool  `json:"skipTls"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		skipTLS := req.InsecureSkipTLS
		if p := firstBoolPtr(req.SkipTLSVerify, req.SkipTLS); p != nil {
			skipTLS = skipTLS || *p
		}
		p, err := svc.Create(r.Context(), project.CreateInput{
			Name:            req.Name,
			RepoURL:         req.RepoURL,
			CredentialID:    req.CredentialID,
			DefaultBranch:   req.DefaultBranch,
			InsecureSkipTLS: skipTLS,
		})
		if err != nil {
			writeProjectError(w, err)
			return
		}
		recordAudit(r.Context(), aud, audit.Entry{
			Actor:      auditActor,
			Action:     audit.ActionProjectCreate,
			TargetType: audit.TargetProject,
			TargetID:   p.ID,
			Detail:     map[string]any{"name": p.Name, "repoUrl": p.RepoURL, "defaultBranch": p.DefaultBranch},
			IP:         clientIP(r),
		})
		writeJSON(w, http.StatusCreated, toProjectDTO(p))
	}
}

// makeUpdateProjectHandler 返回 PATCH /api/projects/{id} handler。
// 更新成功后追加 project_update 审计。
func makeUpdateProjectHandler(svc project.Service, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "项目服务未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		var req struct {
			Name            *string `json:"name"`
			DefaultBranch   *string `json:"defaultBranch"`
			CredentialID    *string `json:"credentialId"`
			PacEnabled      *bool   `json:"pacEnabled"`
			PRStatusEnabled *bool   `json:"prStatusEnabled"`
			InsecureSkipTLS *bool   `json:"insecureSkipTls"`
			SkipTLSVerify   *bool   `json:"skipTlsVerify"`
			SkipTLS         *bool   `json:"skipTls"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		p, err := svc.Update(r.Context(), id, project.UpdateInput{
			Name:            req.Name,
			DefaultBranch:   req.DefaultBranch,
			CredentialID:    req.CredentialID,
			PacEnabled:      req.PacEnabled,
			PRStatusEnabled: req.PRStatusEnabled,
			InsecureSkipTLS: firstBoolPtr(req.InsecureSkipTLS, req.SkipTLSVerify, req.SkipTLS),
		})
		if err != nil {
			writeProjectError(w, err)
			return
		}
		recordAudit(r.Context(), aud, audit.Entry{
			Actor:      auditActor,
			Action:     audit.ActionProjectUpdate,
			TargetType: audit.TargetProject,
			TargetID:   p.ID,
			Detail:     map[string]any{"name": p.Name, "repoUrl": p.RepoURL, "defaultBranch": p.DefaultBranch},
			IP:         clientIP(r),
		})
		dto := toProjectDTO(p)
		statuses := projectLatestRunStatuses(r.Context(), svc, []string{p.ID})
		applyProjectLastRunStatus(&dto, statuses[p.ID])
		writeJSON(w, http.StatusOK, dto)
	}
}

// makeDeleteProjectHandler 返回 DELETE /api/projects/{id} handler。
// 删除成功后追加 project_delete 审计。
func makeDeleteProjectHandler(svc project.Service, aud audit.Recorder, guards *releaseguard.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "项目服务未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		if guards != nil {
			if err := guards.BeginProjectDeletion(r.Context(), id); err != nil {
				guardError(w, err)
				return
			}
		}
		if err := svc.Delete(r.Context(), id); err != nil {
			if guards != nil {
				guards.CancelProjectDeletion(id)
			}
			writeProjectError(w, err)
			return
		}
		recordAudit(r.Context(), aud, audit.Entry{
			Actor:      auditActor,
			Action:     audit.ActionProjectDelete,
			TargetType: audit.TargetProject,
			TargetID:   id,
			IP:         clientIP(r),
		})
		if guards != nil {
			if err := guards.DeleteProjectRecords(r.Context(), id); err != nil {
				guardError(w, err)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func safeRepoURLForLog(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// makeTestCloneHandler 返回 POST /api/projects/test-clone handler(不落库)。
func makeTestCloneHandler(svc project.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "项目服务未初始化")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		var req struct {
			RepoURL         string `json:"repoUrl"`
			CredentialID    string `json:"credentialId"`
			InsecureSkipTLS bool   `json:"insecureSkipTls"`
			SkipTLSVerify   bool   `json:"skipTlsVerify"`
			SkipTLS         bool   `json:"skipTls"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		skipTLS := req.InsecureSkipTLS || req.SkipTLSVerify || req.SkipTLS
		repoForLog := safeRepoURLForLog(req.RepoURL)
		started := time.Now()
		consolelog.Printf("[test-connection] start repo=%s credentialId=%s insecureSkipTls=%t", repoForLog, req.CredentialID, skipTLS)
		ctx := gitauth.WithInsecureSkipTLS(r.Context(), skipTLS)
		res, err := svc.TestClone(ctx, req.RepoURL, req.CredentialID)
		if err != nil {
			consolelog.Printf("[test-connection] failed repo=%s credentialId=%s insecureSkipTls=%t durationMs=%d error=%v",
				repoForLog, req.CredentialID, skipTLS, time.Since(started).Milliseconds(), err)
			writeProjectError(w, err)
			return
		}
		consolelog.Printf("[test-connection] success repo=%s credentialId=%s insecureSkipTls=%t defaultBranch=%s durationMs=%d",
			repoForLog, req.CredentialID, skipTLS, res.DefaultBranch, time.Since(started).Milliseconds())
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"defaultBranch": res.DefaultBranch,
		})
	}
}
