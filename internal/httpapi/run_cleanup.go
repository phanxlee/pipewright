package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/huangchengsir/pipewright/internal/audit"
	"github.com/huangchengsir/pipewright/internal/retention"
	"github.com/huangchengsir/pipewright/internal/run"
)

const maxCleanupRunIDs = 5000

type cleanupRunsRequest struct {
	RunIDs    []string `json:"runIds"`
	ProjectID string   `json:"projectId"`
	Status    string   `json:"status"`
	Query     string   `json:"q"`
	After     string   `json:"after"`
}

type cleanupRunsResponse struct {
	Deleted int `json:"deleted"`
	Skipped int `json:"skipped"`
}

type runIDLister interface {
	ListIDs(context.Context, run.ListFilter) ([]string, error)
}

// POST /api/runs/cleanup — 手动清理运行历史(实例管理员)。
// 两种模式:
//   - runIds 非空:清理指定运行;
//   - runIds 为空:按当前页面筛选条件(projectId/status/q/after)清理匹配的运行;
//     条件全为空表示清理全部已结束运行。
//
// 仅删除终态运行;进行中运行、受产品发布/重试占用的运行会被跳过。
func makeCleanupRunsHandler(runs run.Service, retentionSvc *retention.Service, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if runs == nil || retentionSvc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "运行清理服务未初始化")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req cleanupRunsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		req.ProjectID = strings.TrimSpace(req.ProjectID)
		req.Status = strings.TrimSpace(req.Status)
		req.Query = strings.TrimSpace(req.Query)
		req.After = strings.TrimSpace(req.After)
		hasFilter := req.ProjectID != "" || req.Status != "" || req.Query != "" || req.After != ""

		var ids []string
		if len(req.RunIDs) > 0 {
			if hasFilter {
				writeError(w, http.StatusBadRequest, "invalid_cleanup", "不能同时指定运行列表和筛选条件")
				return
			}
			seen := make(map[string]bool, len(req.RunIDs))
			for _, raw := range req.RunIDs {
				id := strings.TrimSpace(raw)
				if id == "" || seen[id] {
					continue
				}
				seen[id] = true
				ids = append(ids, id)
				if len(ids) > maxCleanupRunIDs {
					writeError(w, http.StatusBadRequest, "invalid_cleanup", "一次清理的运行数量过多")
					return
				}
			}
			if len(ids) == 0 {
				writeError(w, http.StatusBadRequest, "invalid_cleanup", "缺少要清理的运行")
				return
			}
		} else {
			var after time.Time
			if req.After != "" {
				parsed, err := time.Parse(time.RFC3339, req.After)
				if err != nil {
					writeError(w, http.StatusBadRequest, "invalid_after", "after 必须为 RFC3339 时间")
					return
				}
				after = parsed
			}
			lister, ok := runs.(runIDLister)
			if !ok {
				writeError(w, http.StatusServiceUnavailable, "internal", "运行清理服务未初始化")
				return
			}
			var err error
			ids, err = lister.ListIDs(r.Context(), run.ListFilter{
				ProjectID: req.ProjectID,
				Status:    req.Status,
				Query:     req.Query,
				After:     after,
			})
			if err != nil {
				writeRunError(w, err)
				return
			}
		}

		deleted, err := retentionSvc.DeleteRuns(r.Context(), ids)
		if err != nil {
			writeRetentionConfigError(w, err)
			return
		}
		skipped := len(ids) - deleted
		if skipped < 0 {
			skipped = 0
		}
		mode := "filtered"
		if len(req.RunIDs) > 0 {
			mode = "selected"
		}
		recordAudit(r.Context(), aud, audit.Entry{
			Actor: auditActor, Action: audit.ActionRunCleanup, TargetType: audit.TargetRun, TargetID: "cleanup",
			Detail: map[string]any{"mode": mode, "deleted": deleted, "skipped": skipped},
			IP:     clientIP(r),
		})
		writeJSON(w, http.StatusOK, cleanupRunsResponse{Deleted: deleted, Skipped: skipped})
	}
}
