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
)

// Stack 页 task 级动作:
//   - Restart:移除节点约束 label → 轮询 `docker service ps <service>` 确认任务进入
//     Shutdown → 重新添加 `stack=<stack name>` label 触发服务重新拉起。
//   - Stop:移除节点约束 label → ssh 到任务所在节点 docker stop 匹配容器;不删除容器。
//
// (`docker service update` 不支持 --task-id,不能用于按 task 重启。)
//
// AC-SEC-02:所有外部输入经严格 ASCII 白名单校验后才进入 argv;命令以参数数组经 SSH 执行,
// 不拼接 shell 字符串。远端节点上的 docker 命令经 `ssh <node> <单条远端命令>` 执行,
// 其中 service/container 名同样经过白名单校验。
//
// 写操作:过鉴权(container.operate)+ CSRF + 审计;SSH/命令失败 → 200 + ok:false + 人读
// error,不 500;绝不回显凭据。

const (
	stackServiceActionTimeout = 60 * time.Second
	stackShutdownWaitTimeout  = 30 * time.Second
)

// stackShutdownPollInterval 可在测试中缩短。
var stackShutdownPollInterval = 1 * time.Second

var (
	reStackActionName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	stackServiceOps   = map[string]bool{"restart": true, "stop": true}
)

type stackServiceActionRequest struct {
	Action    string `json:"action"`              // restart|stop
	Service   string `json:"service"`             // docker service ls 的 NAME = <stack name>_<service name>
	StackName string `json:"stackName,omitempty"` // restart/stop 必填:docker stack ls 的 NAME
	TaskID    string `json:"taskId,omitempty"`    // restart 必填:docker service ps 的 ID
	Node      string `json:"node,omitempty"`      // restart/stop 必填:task 所在节点名
}

type stackServiceActionDTO struct {
	ServerID string `json:"serverId"`
	Service  string `json:"service"`
	Action   string `json:"action"`
	OK       bool   `json:"ok"`
	Output   string `json:"output"`
	Error    string `json:"error"`
}

func validateStackServiceAction(req stackServiceActionRequest) (int, string) {
	if !stackServiceOps[req.Action] {
		return http.StatusBadRequest, "非法动作(restart/stop)"
	}
	if service := strings.TrimSpace(req.Service); service == "" || service != req.Service ||
		len(service) > 128 || !reStackActionName.MatchString(service) {
		return http.StatusBadRequest, "service 名称非法"
	}
	if stack := strings.TrimSpace(req.StackName); stack == "" || stack != req.StackName ||
		len(stack) > 128 || !reStackActionName.MatchString(stack) {
		return http.StatusBadRequest, "stack 名称非法"
	}
	if !strings.HasPrefix(req.Service, req.StackName+"_") {
		return http.StatusBadRequest, "service 与 stack 不匹配"
	}
	if node := strings.TrimSpace(req.Node); node == "" || node != req.Node ||
		len(node) > 255 || !reStackActionName.MatchString(node) {
		return http.StatusBadRequest, "节点名称非法"
	}
	if req.Action == "restart" {
		if taskID := strings.TrimSpace(req.TaskID); taskID == "" || taskID != req.TaskID ||
			len(taskID) > 64 || !reStackActionName.MatchString(taskID) {
			return http.StatusBadRequest, "任务 ID 非法"
		}
	}
	return 0, ""
}

func cmdDockerServicePSStatus(service string) []string {
	return []string{
		"docker", "service", "ps",
		"--format", `{{.ID}}\t{{.Node}}\t{{.DesiredState}}\t{{.CurrentState}}`,
		service,
	}
}

// stackTaskIsShutdown 确认 docker service ps 输出中目标 TaskID 已进入 Shutdown 状态
// (DESIRED STATE 为 Shutdown 或 CURRENT STATE 以 Shutdown 开头)。
func stackTaskIsShutdown(out, taskID string) bool {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		field := func(i int) string {
			if i < len(fields) {
				return strings.TrimSpace(fields[i])
			}
			return ""
		}
		if field(0) != taskID {
			continue
		}
		if field(2) == "Shutdown" || strings.HasPrefix(field(3), "Shutdown") {
			return true
		}
	}
	return false
}

// stackActionCmdResult 把单条命令的成功/失败统一成人读结果;error 仅返回传输/定位错误。
func stackActionCmdResult(ctx context.Context, svc target.Service, id string, cmd []string) (ok bool, output, errText string, err error) {
	res, e := svc.Exec(ctx, id, cmd)
	if e != nil {
		return false, "", "", e
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.Stdout)
		}
		if msg == "" {
			msg = "命令以非零状态退出"
		}
		return false, truncateLog(strings.TrimSpace(res.Stdout), 2048), truncateLog(msg, 1024), nil
	}
	return true, truncateLog(strings.TrimSpace(res.Stdout), 2048), "", nil
}

// listNodeServiceContainers 在任务所在节点上执行 `docker ps --format 'table {{.Names}}' | grep <stack name>`
// 获取匹配容器名;只保留通过白名单校验的名称。
func listNodeServiceContainers(ctx context.Context, svc target.Service, id, stackName, node string) ([]string, string, error) {
	remote := "docker ps --format 'table {{.Names}}' | grep " + stackName
	res, err := svc.Exec(ctx, id, []string{"ssh", node, remote})
	if err != nil {
		return nil, "", err
	}
	names := []string{}
	seen := map[string]bool{}
	for _, line := range strings.Split(res.Stdout, "\n") {
		name := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if name == "" || name == "NAMES" || seen[name] || len(name) > 255 || !reStackActionName.MatchString(name) {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	detail := strings.TrimSpace(res.Stderr)
	if res.ExitCode != 0 && len(names) == 0 && detail == "" {
		detail = strings.TrimSpace(res.Stdout)
	}
	return names, detail, nil
}

// makeStackServiceActionHandler 返回 POST /api/servers/{id}/stack-services/action
// (认证 + CSRF;写操作;鉴权 container.operate)。
func makeStackServiceActionHandler(svc target.Service, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		var req stackServiceActionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		if status, msg := validateStackServiceAction(req); status != 0 {
			writeError(w, status, "invalid_stack", msg)
			return
		}
		if _, err := svc.Get(r.Context(), id); err != nil {
			writeServerError(w, err)
			return
		}

		out := stackServiceActionDTO{ServerID: id, Service: req.Service, Action: req.Action}
		auditOp := func(ok bool) {
			detail := map[string]any{"service": req.Service, "action": req.Action, "ok": ok}
			if req.TaskID != "" {
				detail["taskId"] = req.TaskID
			}
			if req.StackName != "" {
				detail["stackName"] = req.StackName
			}
			if req.Node != "" {
				detail["node"] = req.Node
			}
			recordAudit(r.Context(), aud, audit.Entry{
				Actor:      auditActor,
				Action:     audit.ActionStackOp,
				TargetType: audit.TargetServer,
				TargetID:   id,
				Detail:     detail,
				IP:         clientIP(r),
			})
		}
		fail := func(errText string) {
			out.OK = false
			out.Error = truncateLog(errText, 1024)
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

		cctx, cancel := context.WithTimeout(r.Context(), stackServiceActionTimeout)
		defer cancel()

		if req.Action == "restart" {
			// 1) 移除节点上的部署约束 label。
			rmOK, rmOut, rmErr, err := stackActionCmdResult(cctx, svc, id,
				[]string{"docker", "node", "update", "--label-rm", req.StackName, req.Node})
			if err != nil {
				execFailure(err)
				return
			}
			if !rmOK {
				fail(rmErr)
				return
			}
			outputs := []string{}
			if rmOut != "" {
				outputs = append(outputs, rmOut)
			}

			// 2) 轮询 docker service ps <service>,确认目标任务进入 Shutdown。
			deadline := time.Now().Add(stackShutdownWaitTimeout)
			psCmd := cmdDockerServicePSStatus(req.Service)
			for {
				psOK, psOut, psErr, err := stackActionCmdResult(cctx, svc, id, psCmd)
				if err != nil {
					execFailure(err)
					return
				}
				if !psOK {
					fail(psErr)
					return
				}
				if stackTaskIsShutdown(psOut, req.TaskID) {
					break
				}
				if time.Now().After(deadline) {
					fail("等待任务进入 Shutdown 状态超时")
					return
				}
				select {
				case <-cctx.Done():
					fail("等待任务进入 Shutdown 状态超时")
					return
				case <-time.After(stackShutdownPollInterval):
				}
			}

			// 3) 重新添加 stack=<stack name> label,触发服务重新拉起。
			addOK, addOut, addErr, err := stackActionCmdResult(cctx, svc, id,
				[]string{"docker", "node", "update", "--label-add", "stack=" + req.StackName, req.Node})
			if err != nil {
				execFailure(err)
				return
			}
			if !addOK {
				fail(addErr)
				return
			}
			if addOut != "" {
				outputs = append(outputs, addOut)
			}
			out.OK = true
			out.Output = truncateLog(strings.Join(outputs, "\n"), 4096)
			auditOp(true)
			writeJSON(w, http.StatusOK, out)
			return
		}

		// Stop:
		// 1) 在当前主机按 stack 名(docker stack ls NAME)移除节点上的部署约束 label;
		// 2) ssh 到该节点,按 stack 名 grep 运行中的 Stack 容器;
		// 3) 逐个 ssh 到节点执行 docker stop(仅停止容器,不执行 docker rm)。
		labelOK, labelOut, labelErr, err := stackActionCmdResult(cctx, svc, id,
			[]string{"docker", "node", "update", "--label-rm", req.StackName, req.Node})
		if err != nil {
			execFailure(err)
			return
		}
		if !labelOK {
			fail(labelErr)
			return
		}
		out.Output = labelOut

		names, detail, err := listNodeServiceContainers(cctx, svc, id, req.StackName, req.Node)
		if err != nil {
			execFailure(err)
			return
		}
		if len(names) == 0 {
			msg := "未在节点 " + req.Node + " 找到运行中的 Stack 容器"
			if detail != "" {
				msg += ":" + detail
			}
			fail(msg)
			return
		}

		outputs := []string{}
		if labelOut != "" {
			outputs = append(outputs, labelOut)
		}
		for _, name := range names {
			stopOK, stopOut, stopErr, err := stackActionCmdResult(cctx, svc, id,
				[]string{"ssh", req.Node, "docker stop " + name})
			if err != nil {
				execFailure(err)
				return
			}
			if !stopOK {
				fail(stopErr)
				return
			}
			if stopOut != "" {
				outputs = append(outputs, stopOut)
			}
		}
		out.OK = true
		out.Output = truncateLog(strings.Join(outputs, "\n"), 4096)
		auditOp(true)
		writeJSON(w, http.StatusOK, out)
	}
}
