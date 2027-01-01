package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/huangchengsir/pipewright/internal/audit"
	"github.com/huangchengsir/pipewright/internal/consolelog"
	"github.com/huangchengsir/pipewright/internal/run"
	"github.com/huangchengsir/pipewright/internal/tenantdb"
	"github.com/huangchengsir/pipewright/internal/trigger"
)

// webhookMaxBody 限制 webhook 投递体大小(防超大 body 拖垮内存)。
const webhookMaxBody = 1 << 20 // 1 MiB

// NewRunCreator 把 run.Service 适配为 trigger.RunCreator(供 main 装配 webhook 接收器)。
func NewRunCreator(svc run.Service) trigger.RunCreator {
	return runCreatorAdapter{svc: svc}
}

// runCreatorAdapter 把 run.Service 适配为 trigger.RunCreator:
// 注入解析出的环境/目标服务器为运行内部元数据(供 Epic 4),并返回新运行 id。
type runCreatorAdapter struct {
	svc run.Service
}

// CreateWebhookRun 实现 trigger.RunCreator:以 webhook 触发类型创建运行。
func (a runCreatorAdapter) CreateWebhookRun(ctx context.Context, projectID string, in trigger.RunRequest) (string, error) {
	r, err := a.svc.Create(ctx, projectID, run.Trigger{
		Type:                    run.TriggerWebhook,
		Branch:                  in.Branch,
		Commit:                  in.Commit,
		Tag:                     in.Tag,
		Actor:                   in.Actor,
		ResolvedEnvironment:     in.ResolvedEnvironment,
		ResolvedTargetServerIDs: in.ResolvedTargetServerIDs,
	})
	if err != nil {
		return "", err
	}
	return r.ID, nil
}

// webhookAcceptedDTO 是命中创建运行的响应体(冻结契约)。
type webhookAcceptedDTO struct {
	Accepted bool   `json:"accepted"`
	RunID    string `json:"runId"`
}

// webhookIgnoredDTO 是未命中/被忽略的响应体(冻结契约;ignored 为原因枚举)。
type webhookIgnoredDTO struct {
	Accepted bool   `json:"accepted"`
	Ignored  string `json:"ignored"`
}

func webhookFirstHeader(r *http.Request, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(r.Header.Get(name)); value != "" {
			return value
		}
	}
	return ""
}

func webhookProvider(r *http.Request) string {
	if webhookFirstHeader(r, "X-Gitlab-Event", "X-Gitlab-Token", "X-Gitlab-Event-Uuid", "X-Gitlab-Webhook-Uuid") != "" ||
		strings.HasPrefix(strings.TrimSpace(r.Header.Get("User-Agent")), "GitLab/") {
		return "gitlab"
	}
	return "gitee"
}

// webhookTenantUsername 从 webhook 请求体顶层提取租户用户名。
// 多租户部署下,调用方在请求体 JSON 中携带 "username"(或 "user_name")字段,
// 平台据此直接路由到该用户的库,无需遍历所有用户库。缺失/非法 → 空串(主库,
// 兼容 legacy 单管理员部署)。注意:仅凭 username 选中库并不能通过校验——
// 目标库内的触发配置仍要验签通过才会创建运行。
func webhookTenantUsername(body []byte) string {
	var probe struct {
		Username string `json:"username"`
		UserName string `json:"user_name"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return ""
	}
	name := strings.TrimSpace(probe.Username)
	if name == "" {
		name = strings.TrimSpace(probe.UserName)
	}
	if name == "" || tenantdb.ValidateUsername(name) != nil {
		return ""
	}
	return name
}

// makeWebhookHandler 返回 POST /api/webhooks/{token} handler(公开;靠签名校验;豁免 auth/CSRF）。
// 验签失败 → 401(不创建);命中 → 200 {accepted:true,runId};否则 200 {accepted:false,ignored}.
// 绝不回显密钥明文/密文;错误体永不含 secret。
func makeWebhookHandler(rc *trigger.Receiver, registry *tenantdb.Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if rc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "webhook 接收服务未初始化")
			return
		}
		token := chi.URLParam(r, "token")

		// 限体积后读取原始 body(验签 + 解析 + 租户路由所需)。
		r.Body = http.MaxBytesReader(w, r.Body, webhookMaxBody)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			consolelog.Debugf("[webhook] request error event=%q delivery=%q error=%v",
				webhookFirstHeader(r, "X-Gitlab-Event", trigger.HeaderGiteeEvent),
				webhookFirstHeader(r, trigger.HeaderGiteeDelivery, "Idempotency-Key", "X-Gitlab-Event-Uuid", "X-Gitlab-Webhook-Uuid"), err)
			writeError(w, http.StatusBadRequest, "bad_request", "请求体过大或读取失败")
			return
		}

		// 多租户路由:请求体携带 username → 注入该用户的库;否则走主库。
		ctx := r.Context()
		if registry != nil {
			if username := webhookTenantUsername(body); username != "" {
				consolelog.Debugf("[webhook] tenant=%q event=%q delivery=%q", username, webhookFirstHeader(r, "X-Gitlab-Event", trigger.HeaderGiteeEvent), webhookFirstHeader(r, trigger.HeaderGiteeDelivery, "Idempotency-Key", "X-Gitlab-Event-Uuid", "X-Gitlab-Webhook-Uuid"))
				ctx = tenantdb.WithStore(ctx, tenantdb.NewStore(registry, username))
			}
		}

		res, err := rc.Handle(ctx, trigger.Delivery{
			Token:      token,
			Provider:   webhookProvider(r),
			Event:      webhookFirstHeader(r, "X-Gitlab-Event", trigger.HeaderGiteeEvent),
			TokenHdr:   webhookFirstHeader(r, "X-Gitlab-Token", trigger.HeaderGiteeToken),
			Timestamp:  webhookFirstHeader(r, trigger.HeaderGiteeTimestamp),
			DeliveryID: webhookFirstHeader(r, trigger.HeaderGiteeDelivery, "Idempotency-Key", "X-Gitlab-Event-Uuid", "X-Gitlab-Webhook-Uuid"),
			RawBody:    body,
		})
		if err != nil {
			switch {
			case errors.Is(err, trigger.ErrUnauthorized):
				// 验签失败:401,不创建。错误体不含任何密钥信息。
				writeError(w, http.StatusUnauthorized, "unauthorized", "webhook 签名校验失败")
			case errors.Is(err, trigger.ErrTokenNotFound):
				writeError(w, http.StatusNotFound, "webhook_token_not_found", "webhook 端点不存在")
			default:
				writeError(w, http.StatusInternalServerError, "internal", "服务器内部错误")
			}
			return
		}

		if res.Accepted {
			writeJSON(w, http.StatusOK, webhookAcceptedDTO{Accepted: true, RunID: res.RunID})
			return
		}
		writeJSON(w, http.StatusOK, webhookIgnoredDTO{Accepted: false, Ignored: res.Ignored})
	}
}

// makeManualRunHandler 返回 POST /api/projects/{id}/runs handler(认证 + CSRF;手动触发）。
// body {branch, commit?};actor=admin;成功 → 201 冻结 run-detail DTO。
// 成功后追加 run_trigger_manual 审计(detail 记分支/commit/运行 id)。
func makeManualRunHandler(svc run.Service, params run.ParameterService, aud audit.Recorder, latestTags ...func(ctx context.Context, projectID string) string) http.HandlerFunc {
	latestTag := func(context.Context, string) string { return "" }
	if len(latestTags) > 0 && latestTags[0] != nil {
		latestTag = latestTags[0]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "运行服务未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		var req struct {
			Branch string            `json:"branch"`
			Commit string            `json:"commit"`
			Tag    string            `json:"tag"`
			Params map[string]string `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		// 分支可选:留空时由 run.Service.Create 取项目默认分支(项目已知默认分支,系统自动解析)。
		branch := strings.TrimSpace(req.Branch)
		commit := strings.TrimSpace(req.Commit)
		tag := strings.TrimSpace(req.Tag)
		if tag == "" {
			tag = strings.TrimSpace(latestTag(r.Context(), id))
		}
		// 参数化运行(Story 8-11):trim key、剔空 key;明文构建参数(注入 script 步骤容器环境)。
		if err := run.AuthorizeManualStart(r.Context(), svc, id); err != nil {
			writeRunError(w, err)
			return
		}
		runParams := normalizeRunParams(req.Params)
		// 类型化参数(P0):有项目参数定义时校验 + 强转 + 填默认;无定义则透传(向后兼容)。
		// 非法值(必填缺失 / 枚举越界 / 类型不符)→ 422,不创建运行。
		if params != nil {
			resolved, perr := params.Resolve(r.Context(), id, runParams)
			if perr != nil {
				if errors.Is(perr, run.ErrInvalidParamValue) {
					writeError(w, http.StatusUnprocessableEntity, "invalid_parameter", perr.Error())
					return
				}
				writeError(w, http.StatusInternalServerError, "internal", "参数校验失败")
				return
			}
			runParams = resolved
		}
		rn, err := svc.Create(r.Context(), id, run.Trigger{
			Type:   run.TriggerManual,
			Branch: branch,
			Commit: commit,
			Tag:    tag,
			Actor:  "admin",
			Params: runParams,
		})
		if err != nil {
			writeRunError(w, err)
			return
		}
		recordAudit(r.Context(), aud, audit.Entry{
			Actor:      auditActor,
			Action:     audit.ActionRunTriggerManual,
			TargetType: audit.TargetRun,
			TargetID:   rn.ID,
			Detail:     map[string]any{"projectId": id, "branch": branch, "commit": commit, "tag": tag, "paramCount": len(runParams)},
			IP:         clientIP(r),
		})
		// 刚创建(queued)的运行尚无产物/无部署;nil → []/null。产物在成功路径由 worker emit、部署经 deploy 端点。
		writeJSON(w, http.StatusCreated, toRunDetailDTO(rn, nil, nil))
	}
}

// normalizeRunParams 规范化运行参数:trim key、剔除空 key(value 原样保留)。nil/空 → nil。
func normalizeRunParams(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		k = strings.TrimSpace(k)
		if k != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
