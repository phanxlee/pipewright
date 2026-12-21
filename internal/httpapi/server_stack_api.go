package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/go-chi/chi/v5"
	"github.com/huangchengsir/pipewright/internal/audit"
	"github.com/huangchengsir/pipewright/internal/target"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"
)

// Stack-API 页面:与 Stack 页同一套 DTO/页面能力,但所有节点信息与动作都经 Docker Engine API
// (github.com/moby/moby/client) 获取/执行,不通过 SSH 在远端执行 docker 命令。
//
// 登记服务器的 Docker Engine API 默认开放于 HTTP tcp://<server.Host>:2375。

const (
	stackAPIEnginePort        = "2375"
	stackAPIListTimeout       = 12 * time.Second
	stackAPIActionTimeout     = 60 * time.Second
	stackAPIShutdownWaitLimit = 30 * time.Second
)

// stackAPIClient 是 moby Client 中本模块用到的子集(便于测试注入 fake)。
type stackAPIClient interface {
	ServiceList(ctx context.Context, options client.ServiceListOptions) (client.ServiceListResult, error)
	TaskList(ctx context.Context, options client.TaskListOptions) (client.TaskListResult, error)
	NodeList(ctx context.Context, options client.NodeListOptions) (client.NodeListResult, error)
	NodeInspect(ctx context.Context, nodeID string, options client.NodeInspectOptions) (client.NodeInspectResult, error)
	NodeUpdate(ctx context.Context, nodeID string, options client.NodeUpdateOptions) (client.NodeUpdateResult, error)
	TaskInspect(ctx context.Context, taskID string, options client.TaskInspectOptions) (client.TaskInspectResult, error)
	ContainerList(ctx context.Context, options client.ContainerListOptions) (client.ContainerListResult, error)
	ContainerStop(ctx context.Context, containerID string, options client.ContainerStopOptions) (client.ContainerStopResult, error)
	Close() error
}

// stackAPIClientFactory 可在测试中替换;addr 为 host:port。
var stackAPIClientFactory = func(addr string) (stackAPIClient, error) {
	return client.New(client.WithHost("tcp://"+addr), client.WithTimeout(10*time.Second))
}

func stackAPIHostPort(host string) string {
	return net.JoinHostPort(strings.TrimSpace(host), stackAPIEnginePort)
}

func stackAPIErrorText(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "Docker Engine API 请求超时"
	}
	if client.IsErrConnectionFailed(err) {
		return truncateLog("无法连接 Docker Engine API:"+err.Error(), 512)
	}
	return truncateLog("Docker Engine API 请求失败:"+err.Error(), 512)
}

func stackAPICapitalizeState(state string) string {
	s := strings.ToLower(strings.TrimSpace(state))
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func stackAPIHumanDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	plural := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	switch {
	case d < time.Second:
		return "Less than a second"
	case d < 2*time.Second:
		return "1 second"
	case d < time.Minute:
		return plural(int(d/time.Second), "second")
	case d < 2*time.Minute:
		return "About a minute"
	case d < time.Hour:
		return plural(int(d/time.Minute), "minute")
	case d < 2*time.Hour:
		return "About an hour"
	case d < 48*time.Hour:
		return plural(int(d/time.Hour), "hour")
	case d < 14*24*time.Hour:
		return plural(int(d/(24*time.Hour)), "day")
	case d < 8*7*24*time.Hour:
		return plural(int(d/(7*24*time.Hour)), "week")
	case d < 365*24*time.Hour:
		return plural(int(d/(30*24*time.Hour)), "month")
	default:
		return plural(int(d/(365*24*time.Hour)), "year")
	}
}

func stackAPIPortList(ports []swarm.PortConfig) string {
	if len(ports) == 0 {
		return ""
	}
	parts := make([]string, 0, len(ports))
	for _, p := range ports {
		proto := string(p.Protocol)
		if proto == "" {
			proto = "tcp"
		}
		switch {
		case p.PublishedPort != 0 && p.PublishMode == swarm.PortConfigPublishModeHost:
			parts = append(parts, fmt.Sprintf("%d->%d/%s", p.PublishedPort, p.TargetPort, proto))
		case p.PublishedPort != 0:
			parts = append(parts, fmt.Sprintf("*:%d->%d/%s", p.PublishedPort, p.TargetPort, proto))
		default:
			parts = append(parts, fmt.Sprintf("%d/%s", p.TargetPort, proto))
		}
	}
	return strings.Join(parts, ", ")
}

func stackAPIServiceMode(mode swarm.ServiceMode) string {
	switch {
	case mode.Replicated != nil:
		return "replicated"
	case mode.Global != nil:
		return "global"
	case mode.ReplicatedJob != nil:
		return "replicated-job"
	case mode.GlobalJob != nil:
		return "global-job"
	default:
		return ""
	}
}

func stackAPIServiceImage(service swarm.Service) string {
	if service.Spec.TaskTemplate.ContainerSpec != nil {
		return service.Spec.TaskTemplate.ContainerSpec.Image
	}
	return ""
}

func stackAPIServiceReplicas(service swarm.Service, tasks []swarm.Task) string {
	var running, desired uint64
	if service.ServiceStatus != nil {
		running = service.ServiceStatus.RunningTasks
		desired = service.ServiceStatus.DesiredTasks
	} else {
		switch {
		case service.Spec.Mode.Replicated != nil:
			desired = 1
			if service.Spec.Mode.Replicated.Replicas != nil {
				desired = *service.Spec.Mode.Replicated.Replicas
			}
		}
		for _, t := range tasks {
			if t.DesiredState == swarm.TaskStateRunning {
				desired++
			}
			if t.Status.State == swarm.TaskStateRunning {
				running++
			}
		}
	}
	text := fmt.Sprintf("%d/%d", running, desired)
	if p := service.Spec.TaskTemplate.Placement; p != nil && p.MaxReplicas == 1 {
		text += " (max 1 per node)"
	}
	return text
}

// stackAPIServiceTasks 把 Engine API 的 swarm.Task 列表转换为页面 task 行。
// 排序/命名对齐 `docker service ps`:按 Slot 升序、同 Slot 内最新任务在前;同 Slot 的
// 历史任务名前加 `\_ ` 前缀。
func stackAPIServiceTasks(service swarm.Service, tasks []swarm.Task, nodeNames map[string]string, now time.Time) []serviceTaskDTO {
	sorted := append([]swarm.Task(nil), tasks...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Slot != sorted[j].Slot {
			return sorted[i].Slot < sorted[j].Slot
		}
		if !sorted[i].CreatedAt.Equal(sorted[j].CreatedAt) {
			return sorted[i].CreatedAt.After(sorted[j].CreatedAt)
		}
		return sorted[i].ID < sorted[j].ID
	})
	out := make([]serviceTaskDTO, 0, len(sorted))
	seenSlots := map[int]bool{}
	serviceName := service.Spec.Name
	serviceImage := stackAPIServiceImage(service)
	for _, task := range sorted {
		name := strings.TrimSpace(task.Annotations.Name)
		if name == "" {
			if task.Slot > 0 {
				name = fmt.Sprintf("%s.%d", serviceName, task.Slot)
			} else {
				node := nodeNames[task.NodeID]
				if node == "" {
					node = task.NodeID
				}
				name = serviceName
				if node != "" {
					name += "." + node
				}
			}
		}
		if task.Slot > 0 {
			if seenSlots[task.Slot] {
				name = `\_ ` + name
			} else {
				seenSlots[task.Slot] = true
			}
		}
		image := serviceImage
		if task.Spec.ContainerSpec != nil && task.Spec.ContainerSpec.Image != "" {
			image = task.Spec.ContainerSpec.Image
		}
		node := nodeNames[task.NodeID]
		if node == "" {
			node = task.NodeID
		}
		desired := stackAPICapitalizeState(string(task.DesiredState))
		current := stackAPICapitalizeState(string(task.Status.State))
		if !task.Status.Timestamp.IsZero() {
			if current != "" {
				current += " "
			}
			current += stackAPIHumanDuration(now.Sub(task.Status.Timestamp)) + " ago"
		}
		out = append(out, serviceTaskDTO{
			ID:           task.ID,
			Name:         name,
			Image:        image,
			Node:         node,
			DesiredState: desired,
			CurrentState: current,
			Error:        task.Status.Err,
			Ports:        stackAPIPortList(task.Status.PortStatus.Ports),
		})
	}
	return out
}

// collectServerStackAPIServices 通过 Docker Engine API 获取一台 Stack 节点的 service 列表与
// 各 service 的 task 节点清单(1 次 ServiceList + 1 次 TaskList + 1 次 NodeList)。
func collectServerStackAPIServices(ctx context.Context, srv *target.Server) serverStackServicesDTO {
	out := serverStackServicesDTO{
		ServerID:    srv.ID,
		Services:    []dockerServiceDTO{},
		CollectedAt: time.Now().UTC().Format(time.RFC3339),
	}
	cli, err := stackAPIClientFactory(stackAPIHostPort(srv.Host))
	if err != nil {
		out.Error = stackAPIErrorText(err)
		return out
	}
	defer func() { _ = cli.Close() }()

	cctx, cancel := context.WithTimeout(ctx, stackAPIListTimeout)
	defer cancel()

	services, err := cli.ServiceList(cctx, client.ServiceListOptions{Status: true})
	if err != nil {
		out.Error = stackAPIErrorText(err)
		return out
	}
	out.Reachable = true
	out.Runtime = "docker"

	tasksRes, taskErr := cli.TaskList(cctx, client.TaskListOptions{})
	nodesRes, nodeErr := cli.NodeList(cctx, client.NodeListOptions{})
	tasksByService := map[string][]swarm.Task{}
	if taskErr == nil {
		for _, task := range tasksRes.Items {
			tasksByService[task.ServiceID] = append(tasksByService[task.ServiceID], task)
		}
	}
	nodeNames := map[string]string{}
	if nodeErr == nil {
		for _, node := range nodesRes.Items {
			if node.Description.Hostname != "" {
				nodeNames[node.ID] = node.Description.Hostname
			}
		}
	}

	now := time.Now()
	items := make([]dockerServiceDTO, 0, len(services.Items))
	for _, service := range services.Items {
		item := dockerServiceDTO{
			ID:        service.ID,
			Name:      service.Spec.Name,
			StackName: service.Spec.Labels["com.docker.stack.namespace"],
			Mode:      stackAPIServiceMode(service.Spec.Mode),
			Replicas:  stackAPIServiceReplicas(service, tasksByService[service.ID]),
			Image:     stackAPIServiceImage(service),
			Ports:     stackAPIPortList(service.Endpoint.Ports),
			Tasks:     []serviceTaskDTO{},
		}
		if taskErr != nil {
			item.TasksError = truncateLog("获取 service 节点失败:"+taskErr.Error(), 512)
		} else {
			item.Tasks = stackAPIServiceTasks(service, tasksByService[service.ID], nodeNames, now)
		}
		items = append(items, item)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].ID < items[j].ID
	})
	out.Services = items
	return out
}

func makeServerStackAPIServicesHandler(svc target.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		srv, err := svc.Get(r.Context(), id)
		if err != nil {
			writeServerError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, collectServerStackAPIServices(r.Context(), srv))
	}
}

// ─── Stack-API 动作(经 Engine API) ──────────────────────────────────────────────

func stackAPISetNodeLabel(ctx context.Context, cli stackAPIClient, nodeName, key string, value *string) error {
	res, err := cli.NodeInspect(ctx, nodeName, client.NodeInspectOptions{})
	if err != nil {
		return err
	}
	spec := res.Node.Spec
	labels := make(map[string]string, len(spec.Labels)+1)
	for k, v := range spec.Labels {
		if k == key {
			continue
		}
		labels[k] = v
	}
	if value != nil {
		labels[key] = *value
	}
	spec.Labels = labels
	_, err = cli.NodeUpdate(ctx, res.Node.ID, client.NodeUpdateOptions{
		Version: res.Node.Version,
		Spec:    spec,
	})
	return err
}

func stackAPIMatchingContainerIDs(items []container.Summary, stackName string) []string {
	ids := []string{}
	seen := map[string]bool{}
	for _, c := range items {
		for _, raw := range c.Names {
			name := strings.TrimPrefix(strings.TrimSpace(raw), "/")
			if !strings.Contains(name, stackName) || len(name) > 255 || !reStackActionName.MatchString(name) {
				continue
			}
			if !seen[c.ID] {
				seen[c.ID] = true
				ids = append(ids, c.ID)
			}
			break
		}
	}
	return ids
}

// stackAPINodeCandidateHosts 解析任务所在节点可访问的 Engine API 主机候选顺序。
func stackAPINodeCandidateHosts(ctx context.Context, manager stackAPIClient, srv *target.Server, nodeName string) []string {
	hosts := []string{}
	add := func(h string) {
		h = strings.TrimSpace(h)
		if h == "" {
			return
		}
		for _, old := range hosts {
			if old == h {
				return
			}
		}
		hosts = append(hosts, h)
	}
	if res, err := manager.NodeList(ctx, client.NodeListOptions{}); err == nil {
		for _, n := range res.Items {
			if n.Description.Hostname == nodeName || n.ID == nodeName {
				add(n.Description.Hostname)
				add(n.Status.Addr)
				break
			}
		}
	}
	add(nodeName)
	add(srv.Host)
	return hosts
}

func makeStackAPIServiceActionHandler(svc target.Service, aud audit.Recorder) http.HandlerFunc {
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
		srv, err := svc.Get(r.Context(), id)
		if err != nil {
			writeServerError(w, err)
			return
		}

		out := stackServiceActionDTO{ServerID: id, Service: req.Service, Action: req.Action}
		auditOp := func(ok bool) {
			detail := map[string]any{"service": req.Service, "action": req.Action, "ok": ok, "transport": "docker-engine-api"}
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

		cctx, cancel := context.WithTimeout(r.Context(), stackAPIActionTimeout)
		defer cancel()
		cli, err := stackAPIClientFactory(stackAPIHostPort(srv.Host))
		if err != nil {
			fail(stackAPIErrorText(err))
			return
		}
		defer func() { _ = cli.Close() }()

		if req.Action == "restart" {
			// 1) 移除节点约束 label(key=stack)。
			if err := stackAPISetNodeLabel(cctx, cli, req.Node, "stack", nil); err != nil {
				fail(stackAPIErrorText(err))
				return
			}
			// 2) 轮询 TaskInspect,确认目标任务进入 Shutdown。
			deadline := time.Now().Add(stackAPIShutdownWaitLimit)
			for {
				inspect, err := cli.TaskInspect(cctx, req.TaskID, client.TaskInspectOptions{})
				if err != nil {
					// 若节点配置了较小的 --task-history-limit(如 1),删除 label 后旧 task
					// 可能已被历史清理;Engine API 返回 404/not found 同样视为已停止。
					if cerrdefs.IsNotFound(err) {
						break
					}
					fail(stackAPIErrorText(err))
					return
				}
				task := inspect.Task
				if task.DesiredState == swarm.TaskStateShutdown || task.Status.State == swarm.TaskStateShutdown {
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
			stackValue := req.StackName
			if err := stackAPISetNodeLabel(cctx, cli, req.Node, "stack", &stackValue); err != nil {
				fail(stackAPIErrorText(err))
				return
			}
			out.OK = true
			auditOp(true)
			writeJSON(w, http.StatusOK, out)
			return
		}

		// Stop:移除节点约束 label → 在任务所在节点 Engine API 中查找匹配 stack 的运行容器并
		// 逐个 ContainerStop(仅停止,不删除容器)。
		if err := stackAPISetNodeLabel(cctx, cli, req.Node, "stack", nil); err != nil {
			fail(stackAPIErrorText(err))
			return
		}
		hosts := stackAPINodeCandidateHosts(cctx, cli, srv, req.Node)
		var stopErr string
		stopped := false
		for _, host := range hosts {
			nodeCLI, err := stackAPIClientFactory(stackAPIHostPort(host))
			if err != nil {
				stopErr = stackAPIErrorText(err)
				continue
			}
			listRes, err := nodeCLI.ContainerList(cctx, client.ContainerListOptions{})
			if err != nil {
				stopErr = stackAPIErrorText(err)
				_ = nodeCLI.Close()
				continue
			}
			ids := stackAPIMatchingContainerIDs(listRes.Items, req.StackName)
			if len(ids) == 0 {
				stopErr = ""
				_ = nodeCLI.Close()
				continue
			}
			for _, cid := range ids {
				if _, err := nodeCLI.ContainerStop(cctx, cid, client.ContainerStopOptions{}); err != nil {
					stopErr = stackAPIErrorText(err)
					break
				}
				stopped = true
			}
			_ = nodeCLI.Close()
			if stopped {
				break
			}
			if stopErr != "" {
				break
			}
		}
		if !stopped {
			if stopErr != "" {
				fail(stopErr)
			} else {
				fail("未在节点 " + req.Node + " 找到运行中的 Stack 容器")
			}
			return
		}
		out.OK = true
		auditOp(true)
		writeJSON(w, http.StatusOK, out)
	}
}

// ─── 测试 Docker Engine API 可用性(GET http://<host>:2375/version) ───────────────

type stackAPIVersionDTO struct {
	OK         bool    `json:"ok"`
	LatencyMs  int64   `json:"latencyMs"`
	Version    string  `json:"version"`
	APIVersion string  `json:"apiVersion"`
	Output     string  `json:"output"`
	Error      *string `json:"error"`
}

var stackAPIVersionHTTPClient = &http.Client{Timeout: 5 * time.Second}

// stackAPIVersionEndpoint 可在测试中替换;默认按登记服务器 host + 2375 的 /version。
var stackAPIVersionEndpoint = func(host string) string {
	return "http://" + net.JoinHostPort(strings.TrimSpace(host), stackAPIEnginePort) + "/version"
}

func makeStackAPITestHandler(svc target.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		srv, err := svc.Get(r.Context(), chi.URLParam(r, "id"))
		if err != nil {
			writeServerError(w, err)
			return
		}
		out := stackAPIVersionDTO{}
		fail := func(msg string) {
			m := truncateLog(msg, 512)
			out.Error = &m
			writeJSON(w, http.StatusOK, out)
		}
		if srv.Type != target.ServerTypeStack {
			fail("仅 Docker Stack部署节点支持测试 Docker Engine API")
			return
		}
		endpoint := stackAPIVersionEndpoint(srv.Host)
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, endpoint, nil)
		if err != nil {
			fail("Docker Engine API 地址无效:" + err.Error())
			return
		}
		started := time.Now()
		resp, err := stackAPIVersionHTTPClient.Do(req)
		out.LatencyMs = time.Since(started).Milliseconds()
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				fail("连接 Docker Engine API 超时")
			} else {
				fail("无法连接 Docker Engine API:" + err.Error())
			}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if resp.StatusCode != http.StatusOK {
			fail(fmt.Sprintf("Docker Engine API /version 返回状态 %d", resp.StatusCode))
			return
		}
		if readErr != nil {
			fail("读取 Docker Engine API /version 响应失败:" + readErr.Error())
			return
		}
		var info struct {
			Version    string `json:"Version"`
			APIVersion string `json:"ApiVersion"`
		}
		if err := json.Unmarshal(body, &info); err != nil || strings.TrimSpace(info.Version) == "" {
			fail("Docker Engine API /version 响应格式无效")
			return
		}
		out.OK = true
		out.Version = strings.TrimSpace(info.Version)
		out.APIVersion = strings.TrimSpace(info.APIVersion)
		out.Output = "Docker Engine " + out.Version
		if out.APIVersion != "" {
			out.Output += " (API " + out.APIVersion + ")"
		}
		writeJSON(w, http.StatusOK, out)
	}
}
