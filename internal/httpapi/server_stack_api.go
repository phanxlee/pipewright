package httpapi

import (
	"bytes"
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
	stackAPINodeSyncTimeout   = 10 * time.Second
	stackAPIActionTimeout     = 60 * time.Second
	stackAPIShutdownWaitLimit = 30 * time.Second
)

type stackAPINodeDTO struct {
	ServerIP      string            `json:"serverIp"`
	NodeID        string            `json:"nodeId"`
	Role          string            `json:"role"`
	NodeIP        string            `json:"nodeIp"`
	Hostname      string            `json:"hostname"`
	Labels        map[string]string `json:"labels"`
	Status        string            `json:"status"`
	Availability  string            `json:"availability"`
	ManagerStatus string            `json:"managerStatus"`
	EngineVersion string            `json:"engineVersion"`
}

type stackAPINodesDTO struct {
	ServerID    string            `json:"serverId"`
	ServerIP    string            `json:"serverIp"`
	Nodes       []stackAPINodeDTO `json:"nodes"`
	CollectedAt string            `json:"collectedAt"`
	Error       string            `json:"error,omitempty"`
	// Managers 仅在服务端内部流转,格式 host:L|F:R|U,...;不随 Node TAB 响应输出。
	Managers string `json:"-"`
}

// stackAPIClient 是 moby Client 中本模块用到的子集(便于测试注入 fake)。
type stackAPIClient interface {
	ServiceList(ctx context.Context, options client.ServiceListOptions) (client.ServiceListResult, error)
	ServiceInspect(ctx context.Context, serviceID string, options client.ServiceInspectOptions) (client.ServiceInspectResult, error)
	ServiceUpdate(ctx context.Context, serviceID string, options client.ServiceUpdateOptions) (client.ServiceUpdateResult, error)
	TaskList(ctx context.Context, options client.TaskListOptions) (client.TaskListResult, error)
	NodeList(ctx context.Context, options client.NodeListOptions) (client.NodeListResult, error)
	NodeInspect(ctx context.Context, nodeID string, options client.NodeInspectOptions) (client.NodeInspectResult, error)
	NodeUpdate(ctx context.Context, nodeID string, options client.NodeUpdateOptions) (client.NodeUpdateResult, error)
	TaskInspect(ctx context.Context, taskID string, options client.TaskInspectOptions) (client.TaskInspectResult, error)
	ServiceRemove(ctx context.Context, serviceID string, options client.ServiceRemoveOptions) (client.ServiceRemoveResult, error)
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
			NodeID:       task.NodeID,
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

func stackAPINodeStatus(node swarm.Node) string {
	return stackAPICapitalizeState(string(node.Status.State))
}

func stackAPINodeAvailability(node swarm.Node) string {
	return stackAPICapitalizeState(string(node.Spec.Availability))
}

func stackAPIManagerStatus(node swarm.Node) string {
	if node.ManagerStatus == nil {
		return ""
	}
	if node.ManagerStatus.Leader {
		return "Leader"
	}
	return stackAPICapitalizeState(string(node.ManagerStatus.Reachability))
}

func stackAPIManagerHost(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	if i := strings.LastIndex(addr, ":"); i > 0 && strings.Count(addr, ":") == 1 {
		return addr[:i]
	}
	return addr
}

// stackAPIManagersFromNodes 从 NodeList 结果中提取所有 Role=manager 节点的 ManagerStatus,
// 序列化为 host:L|F:R|U,...(L=Leader,F=非Leader;R=reachable,U=其他)。
func stackAPIIPCompare(a, b string) int {
	ia, ib := net.ParseIP(a), net.ParseIP(b)
	if ia != nil && ib != nil {
		a4, b4 := ia.To4(), ib.To4()
		if a4 != nil && b4 != nil {
			return bytes.Compare(a4, b4)
		}
		if a4 == nil && b4 == nil {
			return bytes.Compare(ia.To16(), ib.To16())
		}
		if a4 != nil {
			return -1
		}
		return 1
	}
	if ia != nil {
		return -1
	}
	if ib != nil {
		return 1
	}
	return strings.Compare(a, b)
}

func stackAPIManagersFromNodes(nodes []swarm.Node) string {
	type managerEntry struct {
		host   string
		leader bool
		reach  bool
		drain  bool
	}
	entries := make([]managerEntry, 0)
	for _, node := range nodes {
		if node.Spec.Role != swarm.NodeRoleManager || node.ManagerStatus == nil {
			continue
		}
		host := stackAPIManagerHost(node.ManagerStatus.Addr)
		if host == "" {
			continue
		}
		entries = append(entries, managerEntry{
			host:   host,
			leader: node.ManagerStatus.Leader,
			reach:  strings.EqualFold(string(node.ManagerStatus.Reachability), "reachable"),
			drain:  strings.EqualFold(string(node.Spec.Availability), string(swarm.NodeAvailabilityDrain)),
		})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if cmp := stackAPIIPCompare(entries[i].host, entries[j].host); cmp != 0 {
			return cmp < 0
		}
		return entries[i].host < entries[j].host
	})
	parts := make([]string, 0, len(entries))
	for _, entry := range entries {
		leader := "F"
		if entry.leader {
			leader = "L"
		}
		reach := "U"
		if entry.reach {
			reach = "R"
		}
		encoded := entry.host + ":" + leader + ":" + reach
		if entry.drain {
			encoded += ":D"
		}
		parts = append(parts, encoded)
	}
	return strings.Join(parts, ",")
}

func stackAPISetManagersTarget(ctx context.Context, svc target.Service, id, managers string) bool {
	if svc == nil {
		return false
	}
	updater, ok := svc.(target.StackManagersUpdater)
	if !ok {
		return false
	}
	return updater.SetStackManagers(ctx, id, managers) == nil
}

// stackAPIListManagersFromEngine 通过 Engine API NodeList(GET /nodes) 获取 manager 状态。
func stackAPIListManagersFromEngine(ctx context.Context, srv *target.Server) (string, bool) {
	cli, err := stackAPIClientFactory(stackAPIHostPort(srv.Host))
	if err != nil {
		return "", false
	}
	defer func() { _ = cli.Close() }()
	cctx, cancel := context.WithTimeout(ctx, stackAPIListTimeout)
	defer cancel()
	res, err := cli.NodeList(cctx, client.NodeListOptions{})
	if err != nil {
		return "", false
	}
	return stackAPIManagersFromNodes(res.Items), true
}

// collectStackAPINodes 通过 Engine API list node 获取集群全部节点,再逐个 inspect node
// 取得节点 label 等详细信息。
func collectStackAPINodes(ctx context.Context, srv *target.Server) stackAPINodesDTO {
	out := stackAPINodesDTO{
		ServerID:    srv.ID,
		ServerIP:    srv.Host,
		Nodes:       []stackAPINodeDTO{},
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
	list, err := cli.NodeList(cctx, client.NodeListOptions{})
	if err != nil {
		out.Error = stackAPIErrorText(err)
		return out
	}
	out.Managers = stackAPIManagersFromNodes(list.Items)
	nodes := make([]stackAPINodeDTO, 0, len(list.Items))
	for _, listed := range list.Items {
		inspect, err := cli.NodeInspect(cctx, listed.ID, client.NodeInspectOptions{})
		if err != nil {
			out.Error = stackAPIErrorText(err)
			return out
		}
		node := inspect.Node
		labels := make(map[string]string, len(node.Spec.Labels))
		for k, v := range node.Spec.Labels {
			labels[k] = v
		}
		nodes = append(nodes, stackAPINodeDTO{
			ServerIP:      srv.Host,
			NodeID:        node.ID,
			Role:          string(node.Spec.Role),
			NodeIP:        node.Status.Addr,
			Hostname:      node.Description.Hostname,
			Labels:        labels,
			Status:        stackAPINodeStatus(node),
			Availability:  stackAPINodeAvailability(node),
			ManagerStatus: stackAPIManagerStatus(node),
			EngineVersion: node.Description.Engine.EngineVersion,
		})
	}
	sort.SliceStable(nodes, func(i, j int) bool {
		if nodes[i].Hostname != nodes[j].Hostname {
			return nodes[i].Hostname < nodes[j].Hostname
		}
		return nodes[i].NodeID < nodes[j].NodeID
	})
	out.Nodes = nodes
	return out
}

// syncStackNodesForServer 在 Stack 服务器登记/修改时抓取 swarm 节点并写入 sqlite 缓存。
// 抓取失败不阻塞服务器登记(缓存保留旧值/为空,可在节点 TAB 点击刷新重试)。
func syncStackNodesForServer(ctx context.Context, svc target.Service, srv *target.Server, cache *stackAPICache) string {
	if cache == nil || srv == nil || srv.Type != target.ServerTypeStack {
		if srv != nil {
			return srv.Managers
		}
		return ""
	}
	cctx, cancel := context.WithTimeout(ctx, stackAPINodeSyncTimeout)
	defer cancel()
	out := collectStackAPINodes(cctx, srv)
	if out.Error != "" {
		return srv.Managers
	}
	_ = cache.replaceNodes(ctx, srv.ID, srv.Host, out.Nodes, out.CollectedAt)
	if stackAPISetManagersTarget(ctx, svc, srv.ID, out.Managers) {
		return out.Managers
	}
	return srv.Managers
}

func stackAPIStackIdentity(svc dockerServiceDTO) string {
	if svc.StackName != "" {
		return svc.StackName
	}
	if i := strings.Index(svc.Name, "_"); i > 0 {
		return svc.Name[:i]
	}
	return ""
}

func stackAPIMatchServiceDTO(svc dockerServiceDTO, stackName string) bool {
	return svc.StackName == stackName || strings.HasPrefix(svc.Name, stackName+"_")
}

// stackAPIMarkStoppedServices 保留被 Stop 的 stack 的缓存 service/task,并标记为 Stopped。
// task 的 DESIRED/CURRENT STATE 同步标记为 Stopped,供前端展示。
func stackAPIMarkStoppedServices(services []dockerServiceDTO, stackName string) []dockerServiceDTO {
	out := make([]dockerServiceDTO, 0, len(services))
	for _, svc := range services {
		if !stackAPIMatchServiceDTO(svc, stackName) {
			out = append(out, svc)
			continue
		}
		copySvc := svc
		copySvc.Stopped = true
		tasks := make([]serviceTaskDTO, len(svc.Tasks))
		copy(tasks, svc.Tasks)
		for i := range tasks {
			tasks[i].DesiredState = "Stopped"
			tasks[i].CurrentState = "Stopped"
			tasks[i].Error = ""
		}
		copySvc.Tasks = tasks
		out = append(out, copySvc)
	}
	return out
}

// mergeStackAPIServiceCaches 将 API fresh 列表与旧缓存中已标记 Stopped 的条目合并:
// 仅当 fresh 中没有任何该 stack 的 service 时保留旧 Stopped 条目;其他 stack 的 Stopped
// 缓存持续保留。fresh 重新出现该 stack 时以 fresh 数据覆盖。
func mergeStackAPIServiceCaches(fresh, previous []dockerServiceDTO) []dockerServiceDTO {
	freshNames := map[string]bool{}
	freshStacks := map[string]bool{}
	for _, svc := range fresh {
		freshNames[svc.Name] = true
		if id := stackAPIStackIdentity(svc); id != "" {
			freshStacks[id] = true
		}
	}
	merged := append([]dockerServiceDTO{}, fresh...)
	for _, svc := range previous {
		if !svc.Stopped || freshNames[svc.Name] {
			continue
		}
		if id := stackAPIStackIdentity(svc); id != "" && freshStacks[id] {
			continue
		}
		dup := false
		for _, m := range merged {
			if m.Name == svc.Name {
				dup = true
				break
			}
		}
		if !dup {
			merged = append(merged, svc)
		}
	}
	sort.SliceStable(merged, func(i, j int) bool {
		if merged[i].Name != merged[j].Name {
			return merged[i].Name < merged[j].Name
		}
		return merged[i].ID < merged[j].ID
	})
	return merged
}

// saveStackAPIServicesFresh 用 fresh 覆盖服务缓存,同时保留旧缓存中已标记 Stopped 且未恢复的 stack。
func saveStackAPIServicesFresh(ctx context.Context, cache *stackAPICache, serverID, serverIP string, fresh *serverStackServicesDTO) {
	if cache == nil || fresh == nil {
		return
	}
	prev, ok, _ := cache.loadServices(ctx, serverID)
	previous := []dockerServiceDTO{}
	if ok {
		previous = prev.Services
		if len(prev.StoppedTaskNodes) > 0 {
			if fresh.StoppedTaskNodes == nil {
				fresh.StoppedTaskNodes = map[string]string{}
			}
			for taskName, nodeName := range prev.StoppedTaskNodes {
				if _, exists := fresh.StoppedTaskNodes[taskName]; !exists {
					fresh.StoppedTaskNodes[taskName] = nodeName
				}
			}
		}
	}
	fresh.Services = mergeStackAPIServiceCaches(fresh.Services, previous)
	_ = cache.saveServices(ctx, serverID, serverIP, *fresh)
}

func makeServerStackAPIServicesHandler(svc target.Service, cache *stackAPICache) http.HandlerFunc {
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
		refresh := r.URL.Query().Get("refresh") == "1"
		if !refresh && cache != nil {
			if cached, ok, err := cache.loadServices(r.Context(), srv.ID); err == nil && ok {
				writeJSON(w, http.StatusOK, cached)
				return
			}
		}
		out := collectServerStackAPIServices(r.Context(), srv)
		if cache != nil && out.Reachable && out.Error == "" {
			saveStackAPIServicesFresh(r.Context(), cache, srv.ID, srv.Host, &out)
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// makeServerStackAPINodesHandler 返回 GET /api/servers/{id}/stack-api/nodes。
// 默认直接读取 sqlite 缓存的节点信息;?refresh=1 时通过 Engine API 重新抓取并覆盖缓存。
func makeServerStackAPINodesHandler(svc target.Service, cache *stackAPICache) http.HandlerFunc {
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
		refresh := r.URL.Query().Get("refresh") == "1"
		if refresh || cache == nil {
			out := collectStackAPINodes(r.Context(), srv)
			if out.Error == "" {
				if cache != nil {
					_ = cache.replaceNodes(r.Context(), srv.ID, srv.Host, out.Nodes, out.CollectedAt)
				}
				_ = stackAPISetManagersTarget(r.Context(), svc, srv.ID, out.Managers)
				writeJSON(w, http.StatusOK, out)
				return
			}
			// 刷新失败:如有缓存则回退缓存并附带错误信息。
			if cache != nil {
				if nodes, collectedAt, err := cache.loadNodes(r.Context(), srv.ID); err == nil && len(nodes) > 0 {
					out.Nodes = nodes
					out.CollectedAt = collectedAt
				}
			}
			writeJSON(w, http.StatusOK, out)
			return
		}
		nodes, collectedAt, err := cache.loadNodes(r.Context(), srv.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "读取节点缓存失败")
			return
		}
		writeJSON(w, http.StatusOK, stackAPINodesDTO{
			ServerID:    srv.ID,
			ServerIP:    srv.Host,
			Nodes:       nodes,
			CollectedAt: collectedAt,
		})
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

func makeStackAPIServiceActionHandler(svc target.Service, cache *stackAPICache, store *stackServiceStore, aud audit.Recorder) http.HandlerFunc {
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
			if req.TaskName != "" {
				detail["taskName"] = req.TaskName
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

		// 单个 task/实例的 Restart/Stop 始终通过 Docker Engine API 移除/恢复该节点上的
		// stack 约束 label 实现,只影响该实例;不能执行 Stack服务的 deploy.sh stop/start,
		// 否则会把整个 Stack 的所有 service 一起停止并标记为 Stopped。
		// Stack 级 Start/Stop/Restart(服务部署 TAB)才使用配置的部署脚本。
		cli, err := stackAPIClientFactory(stackAPIHostPort(srv.Host))
		if err != nil {
			fail(stackAPIErrorText(err))
			return
		}
		defer func() { _ = cli.Close() }()

		if req.Action == "start" {
			// 启动 Pending 实例:恢复该 NODE 的 stack=<stack name> 标签。
			// 优先使用请求中的节点(前端来自已保存关系);缺省时从 sqlite 缓存关系读取。
			nodeName := req.Node
			if nodeName == "" && cache != nil && req.TaskName != "" {
				mapped, found, lookupErr := cache.lookupStoppedTaskNode(cctx, srv.ID, req.TaskName)
				if lookupErr != nil {
					fail("读取停止实例节点关系失败")
					return
				}
				if found {
					nodeName = mapped
				}
			}
			if nodeName == "" {
				fail("未找到该实例停止时的节点记录")
				return
			}
			stackValue := req.StackName
			if err := stackAPISetNodeLabel(cctx, cli, nodeName, "stack", &stackValue); err != nil {
				fail(stackAPIErrorText(err))
				return
			}
			if cache != nil && req.TaskName != "" {
				if err := cache.setStoppedTaskNode(cctx, srv.ID, srv.Host, req.TaskName, ""); err != nil {
					fail("清除停止实例节点关系失败")
					return
				}
			}
			out.OK = true
			auditOp(true)
			writeJSON(w, http.StatusOK, out)
			return
		}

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
			if cache != nil && req.TaskName != "" {
				_ = cache.setStoppedTaskNode(cctx, srv.ID, srv.Host, req.TaskName, "")
			}
			out.OK = true
			auditOp(true)
			writeJSON(w, http.StatusOK, out)
			return
		}

		// Stop:仅移除节点约束 label(key=stack)。Docker Swarm 在 label 被删除后会立即自动
		// 删除该节点上该 service 的容器,无需再连接目标节点执行容器 stop/删除。
		if err := stackAPISetNodeLabel(cctx, cli, req.Node, "stack", nil); err != nil {
			fail(stackAPIErrorText(err))
			return
		}
		if cache != nil && req.TaskName != "" {
			if err := cache.setStoppedTaskNode(cctx, srv.ID, srv.Host, req.TaskName, req.Node); err != nil {
				fail("保存停止实例节点关系失败")
				return
			}
		}
		out.OK = true
		auditOp(true)
		writeJSON(w, http.StatusOK, out)
	}
}

type stackAPIForceDeleteRequest struct {
	Service   string `json:"service,omitempty"`
	StackName string `json:"stackName,omitempty"`
}

type stackAPIForceDeleteDTO struct {
	ServerID  string `json:"serverId"`
	Service   string `json:"service,omitempty"`
	StackName string `json:"stackName,omitempty"`
	OK        bool   `json:"ok"`
	Deleted   int    `json:"deleted"`
	Error     string `json:"error"`
}

// makeStackAPIForceDeleteServiceHandler removes stopped cached service entries
// from the Stack-API sqlite cache without calling the Docker Engine API.
func makeStackAPIForceDeleteServiceHandler(svc target.Service, cache *stackAPICache, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil || cache == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		var req stackAPIForceDeleteRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		if req.Service == "" && req.StackName == "" {
			writeError(w, http.StatusBadRequest, "invalid_stack", "请指定 service 或 stackName")
			return
		}
		if req.Service != "" && (len(req.Service) > 128 || !reStackActionName.MatchString(req.Service)) {
			writeError(w, http.StatusBadRequest, "invalid_stack", "service 名称非法")
			return
		}
		if req.StackName != "" && (len(req.StackName) > 128 || !reStackActionName.MatchString(req.StackName)) {
			writeError(w, http.StatusBadRequest, "invalid_stack", "stack 名称非法")
			return
		}
		srv, err := svc.Get(r.Context(), id)
		if err != nil {
			writeServerError(w, err)
			return
		}
		out := stackAPIForceDeleteDTO{ServerID: id, Service: req.Service, StackName: req.StackName}
		auditOp := func(ok bool) {
			recordAudit(r.Context(), aud, audit.Entry{
				Actor: auditActor, Action: "stack_service.force_delete", TargetType: audit.TargetServer,
				TargetID: id, Detail: map[string]any{"service": req.Service, "stackName": req.StackName, "deleted": out.Deleted, "ok": ok},
				IP: clientIP(r),
			})
		}
		deleted, _, _, err := cache.removeStoppedServices(r.Context(), srv.ID, srv.Host, req.StackName, req.Service)
		if err != nil {
			if errors.Is(err, errStackAPIOnlyStoppedRemovable) {
				out.OK = false
				out.Error = "仅支持清理 stopped 状态的缓存条目"
				auditOp(false)
				writeJSON(w, http.StatusOK, out)
				return
			}
			writeError(w, http.StatusInternalServerError, "internal", "清理缓存失败")
			return
		}
		out.OK = true
		out.Deleted = deleted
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
	Managers   string  `json:"managers,omitempty"`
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
		// 版本测试完成后,通过 Engine API /nodes 获取 manager 状态并写回服务器表。
		out.Managers = srv.Managers
		if managers, ok := stackAPIListManagersFromEngine(r.Context(), srv); ok {
			if stackAPISetManagersTarget(r.Context(), svc, srv.ID, managers) {
				out.Managers = managers
			}
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// ─── 将非 drain 状态的 Manager 节点全部 update 为 drain ───────────────────────

type stackAPIDrainManagersDTO struct {
	OK       bool   `json:"ok"`
	Updated  int    `json:"updated"`
	Managers string `json:"managers,omitempty"`
	Error    string `json:"error,omitempty"`
}

// makeStackAPIDrainManagersHandler 通过 Docker Engine API NodeList/NodeUpdate 把集群内
// 所有非 drain 状态的 Manager 节点更新为 Availability=drain,并持久化新的 manager 状态串。
func makeStackAPIDrainManagersHandler(svc target.Service, aud audit.Recorder) http.HandlerFunc {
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
		out := stackAPIDrainManagersDTO{}
		auditOp := func(ok bool) {
			recordAudit(r.Context(), aud, audit.Entry{
				Actor: auditActor, Action: "stack_manager.drain", TargetType: audit.TargetServer,
				TargetID: srv.ID, Detail: map[string]any{"updated": out.Updated, "ok": ok},
				IP: clientIP(r),
			})
		}
		fail := func(msg string) {
			out.OK = false
			out.Error = truncateLog(msg, 512)
			auditOp(false)
			writeJSON(w, http.StatusOK, out)
		}
		if srv.Type != target.ServerTypeStack {
			fail("仅 Docker Stack部署节点支持设置排空")
			return
		}
		cli, err := stackAPIClientFactory(stackAPIHostPort(srv.Host))
		if err != nil {
			fail(stackAPIErrorText(err))
			return
		}
		defer func() { _ = cli.Close() }()
		cctx, cancel := context.WithTimeout(r.Context(), stackAPIActionTimeout)
		defer cancel()
		res, err := cli.NodeList(cctx, client.NodeListOptions{})
		if err != nil {
			fail(stackAPIErrorText(err))
			return
		}
		items := append([]swarm.Node(nil), res.Items...)
		updated := 0
		for i := range items {
			node := &items[i]
			if node.Spec.Role != swarm.NodeRoleManager {
				continue
			}
			if strings.EqualFold(string(node.Spec.Availability), string(swarm.NodeAvailabilityDrain)) {
				continue
			}
			spec := node.Spec
			spec.Availability = swarm.NodeAvailabilityDrain
			if _, err := cli.NodeUpdate(cctx, node.ID, client.NodeUpdateOptions{
				Version: node.Version,
				Spec:    spec,
			}); err != nil {
				out.Updated = updated
				fail(stackAPIErrorText(err))
				return
			}
			node.Spec = spec
			node.Version = swarm.Version{Index: node.Version.Index + 1}
			updated++
		}
		managers := stackAPIManagersFromNodes(items)
		if !stackAPISetManagersTarget(r.Context(), svc, srv.ID, managers) {
			out.Updated = updated
			fail("保存 Manager 节点状态失败")
			return
		}
		out.OK = true
		out.Updated = updated
		out.Managers = managers
		auditOp(true)
		writeJSON(w, http.StatusOK, out)
	}
}
