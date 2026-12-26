package httpapi

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/huangchengsir/pipewright/internal/target"
)

// 原 SSH Stack 页已移除;此处仅保留 Stack-API 动作复用的公共校验/命令结果类型。
// stackShutdownPollInterval 可在测试中缩短。
var stackShutdownPollInterval = 1 * time.Second

var (
	reStackActionName = regexp.MustCompile(`^[A-Za-z0-9\p{L}][A-Za-z0-9_.\-\p{L}\p{N}]*$`)
	stackServiceOps   = map[string]bool{"restart": true, "stop": true, "start": true}
)

type stackServiceActionRequest struct {
	Action    string `json:"action"`              // restart|stop|start
	Service   string `json:"service"`             // docker service ls 的 NAME = <stack name>_<service name>
	StackName string `json:"stackName,omitempty"` // restart/stop/start 必填
	TaskID    string `json:"taskId,omitempty"`    // restart 必填
	TaskName  string `json:"taskName,omitempty"`  // task NAME(docker service ps);stop 记录 NODE,start 恢复标签
	Node      string `json:"node,omitempty"`      // restart/stop 必填;start 可选(缺省使用保存的停止 NODE)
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
		return http.StatusBadRequest, "非法动作(restart/stop/start)"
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
	if req.TaskName != "" {
		if len(req.TaskName) > 255 || strings.TrimSpace(req.TaskName) != req.TaskName || strings.ContainsAny(req.TaskName, "\r\n\x00") {
			return http.StatusBadRequest, "任务名称非法"
		}
	}
	if req.Action != "start" || req.Node != "" {
		node := strings.TrimSpace(req.Node)
		if node == "" || node != req.Node || len(node) > 255 || !reStackActionName.MatchString(node) {
			return http.StatusBadRequest, "节点名称非法"
		}
	} else if req.TaskName == "" {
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
