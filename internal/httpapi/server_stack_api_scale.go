package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/huangchengsir/pipewright/internal/audit"
	"github.com/huangchengsir/pipewright/internal/target"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"
)

// Stack-API 动态扩缩容:
//   GET  /api/servers/{id}/stack-api/services/scale-info?stackName=...&serviceId=...
//   POST /api/servers/{id}/stack-api/services/scale
//
// 获取信息/执行动作都直接经 Docker Engine API(一次 ServiceList/ServiceInspect +
// TaskList + NodeList),不逐个 NodeInspect。

type stackAPIScaleInfoDTO struct {
	ServerID        string            `json:"serverId"`
	StackName       string            `json:"stackName"`
	ServiceID       string            `json:"serviceId"`
	Service         dockerServiceDTO  `json:"service"`
	Nodes           []stackAPINodeDTO `json:"nodes"`
	CurrentReplicas uint64            `json:"currentReplicas"`
	Running         uint64            `json:"running"`
	Desired         uint64            `json:"desired"`
	MaxPerNode      uint64            `json:"maxPerNode"`
	Error           string            `json:"error,omitempty"`
}

type stackAPIScaleRequest struct {
	ServiceID      string   `json:"serviceId"`
	StackName      string   `json:"stackName"`
	TargetReplicas *uint64  `json:"targetReplicas"`
	AddNodeIDs     []string `json:"addNodeIds"`
	RemoveNodeIDs  []string `json:"removeNodeIds"`
}

type stackAPIScaleResultDTO struct {
	ServerID        string   `json:"serverId"`
	StackName       string   `json:"stackName"`
	ServiceID       string   `json:"serviceId"`
	OK              bool     `json:"ok"`
	TargetReplicas  uint64   `json:"targetReplicas"`
	CurrentReplicas uint64   `json:"currentReplicas"`
	AddedNodeIDs    []string `json:"addedNodeIds,omitempty"`
	RemovedNodeIDs  []string `json:"removedNodeIds,omitempty"`
	Error           string   `json:"error"`
}

type stackAPIScaleState struct {
	services        []swarm.Service
	anchor          swarm.Service
	stackTasks      []swarm.Task
	currentTasks    []swarm.Task
	anchorTasks     []swarm.Task
	workers         []swarm.Node
	workerByID      map[string]swarm.Node
	nodeNames       map[string]string
	nodeBase        map[string]string // nodeId -> green|red|white|blue
	currentReplicas uint64
	running         uint64
	desired         uint64
	maxPerNode      uint64
}

func stackAPIServiceStatusCounts(service swarm.Service, tasks []swarm.Task) (uint64, uint64) {
	var running, desired uint64
	if service.ServiceStatus != nil {
		running = service.ServiceStatus.RunningTasks
		desired = service.ServiceStatus.DesiredTasks
		return running, desired
	}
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
	return running, desired
}

func stackAPIServiceSpecReplicas(service swarm.Service) uint64 {
	if service.Spec.Mode.Replicated == nil {
		return 0
	}
	if service.Spec.Mode.Replicated.Replicas == nil {
		return 1
	}
	return *service.Spec.Mode.Replicated.Replicas
}

func stackAPIServiceMaxReplicas(service swarm.Service) uint64 {
	if p := service.Spec.TaskTemplate.Placement; p != nil {
		return p.MaxReplicas
	}
	return 0
}

func stackAPINodeDTOFromSwarm(serverIP string, node swarm.Node) stackAPINodeDTO {
	labels := make(map[string]string, len(node.Spec.Labels))
	for k, v := range node.Spec.Labels {
		labels[k] = v
	}
	return stackAPINodeDTO{
		ServerIP:      serverIP,
		NodeID:        node.ID,
		Role:          string(node.Spec.Role),
		NodeIP:        node.Status.Addr,
		Hostname:      node.Description.Hostname,
		Labels:        labels,
		Status:        stackAPINodeStatus(node),
		Availability:  stackAPINodeAvailability(node),
		ManagerStatus: stackAPIManagerStatus(node),
		EngineVersion: node.Description.Engine.EngineVersion,
	}
}

func copyStringLabels(in map[string]string) map[string]string {
	out := make(map[string]string, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	return out
}

// stackAPICurrentServiceTasks 仅返回每个 service 每个 Slot 的最新任务(与
// stackAPIServiceTasks 的历史 `\_ ` 前缀规则一致)。
func stackAPICurrentServiceTasks(tasks []swarm.Task) []swarm.Task {
	grouped := map[string][]swarm.Task{}
	for _, t := range tasks {
		grouped[t.ServiceID] = append(grouped[t.ServiceID], t)
	}
	out := make([]swarm.Task, 0, len(tasks))
	for _, list := range grouped {
		sorted := append([]swarm.Task(nil), list...)
		sort.SliceStable(sorted, func(i, j int) bool {
			if sorted[i].Slot != sorted[j].Slot {
				return sorted[i].Slot < sorted[j].Slot
			}
			if !sorted[i].CreatedAt.Equal(sorted[j].CreatedAt) {
				return sorted[i].CreatedAt.After(sorted[j].CreatedAt)
			}
			return sorted[i].ID < sorted[j].ID
		})
		seen := map[int]bool{}
		for _, t := range sorted {
			if t.Slot > 0 {
				if seen[t.Slot] {
					continue
				}
				seen[t.Slot] = true
			}
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ServiceID != out[j].ServiceID {
			return out[i].ServiceID < out[j].ServiceID
		}
		if out[i].Slot != out[j].Slot {
			return out[i].Slot < out[j].Slot
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func fetchStackAPIScaleState(ctx context.Context, cli stackAPIClient, stackName, serviceID string) (stackAPIScaleState, string) {
	var st stackAPIScaleState
	servicesRes, err := cli.ServiceList(ctx, client.ServiceListOptions{Status: true})
	if err != nil {
		return st, stackAPIErrorText(err)
	}
	for _, svc := range servicesRes.Items {
		if stackAPIMatchStackService(svc, stackName) {
			st.services = append(st.services, svc)
		}
	}
	sort.SliceStable(st.services, func(i, j int) bool {
		if st.services[i].Spec.Name != st.services[j].Spec.Name {
			return st.services[i].Spec.Name < st.services[j].Spec.Name
		}
		return st.services[i].ID < st.services[j].ID
	})
	if len(st.services) == 0 {
		return st, "未找到该 Stack 对应的 Docker service(可能尚未部署或已停止)"
	}
	if serviceID != "" {
		found := false
		for _, svc := range st.services {
			if svc.ID == serviceID {
				st.anchor = svc
				found = true
				break
			}
		}
		if !found {
			return st, "service 不存在或不属于该 Stack"
		}
	} else {
		st.anchor = st.services[0]
	}
	for _, svc := range st.services {
		if svc.Spec.Mode.Replicated == nil {
			return st, "仅支持 replicated 模式服务动态扩缩容"
		}
	}
	if st.anchor.Spec.Mode.Replicated == nil {
		return st, "仅支持 replicated 模式服务动态扩缩容"
	}
	st.currentReplicas = stackAPIServiceSpecReplicas(st.anchor)
	st.maxPerNode = stackAPIServiceMaxReplicas(st.anchor)

	tasksRes, err := cli.TaskList(ctx, client.TaskListOptions{})
	if err != nil {
		return st, stackAPIErrorText(err)
	}
	serviceIDs := map[string]bool{}
	for _, svc := range st.services {
		serviceIDs[svc.ID] = true
	}
	for _, task := range tasksRes.Items {
		if serviceIDs[task.ServiceID] {
			st.stackTasks = append(st.stackTasks, task)
		}
	}
	st.currentTasks = stackAPICurrentServiceTasks(st.stackTasks)
	for _, task := range st.stackTasks {
		if task.ServiceID == st.anchor.ID {
			st.anchorTasks = append(st.anchorTasks, task)
		}
	}
	st.running, st.desired = stackAPIServiceStatusCounts(st.anchor, st.anchorTasks)

	nodesRes, err := cli.NodeList(ctx, client.NodeListOptions{})
	if err != nil {
		return st, stackAPIErrorText(err)
	}
	st.workerByID = map[string]swarm.Node{}
	st.nodeNames = map[string]string{}
	for _, node := range nodesRes.Items {
		if h := node.Description.Hostname; h != "" {
			st.nodeNames[node.ID] = h
		}
		if node.Spec.Role != swarm.NodeRoleWorker {
			continue
		}
		st.workers = append(st.workers, node)
		st.workerByID[node.ID] = node
	}
	sort.SliceStable(st.workers, func(i, j int) bool {
		hi, hj := st.workers[i].Description.Hostname, st.workers[j].Description.Hostname
		if hi != hj {
			return hi < hj
		}
		return st.workers[i].ID < st.workers[j].ID
	})
	st.nodeBase = map[string]string{}
	for _, task := range st.currentTasks {
		node, ok := st.workerByID[task.NodeID]
		if !ok {
			continue
		}
		state := "red"
		if strings.HasPrefix(strings.ToLower(string(task.Status.State)), string(swarm.TaskStateRunning)) {
			state = "green"
		}
		if st.nodeBase[node.ID] != "green" {
			st.nodeBase[node.ID] = state
		}
	}
	for _, node := range st.workers {
		if _, ok := st.nodeBase[node.ID]; ok {
			continue
		}
		if node.Spec.Labels["stack"] == stackName {
			st.nodeBase[node.ID] = "blue"
		} else {
			st.nodeBase[node.ID] = "white"
		}
	}
	return st, ""
}

func stackAPIScaleInfoFromState(srv *target.Server, stackName string, st stackAPIScaleState) stackAPIScaleInfoDTO {
	now := time.Now()
	serviceDTO := dockerServiceDTO{
		ID:        st.anchor.ID,
		Name:      st.anchor.Spec.Name,
		StackName: st.anchor.Spec.Labels["com.docker.stack.namespace"],
		Mode:      stackAPIServiceMode(st.anchor.Spec.Mode),
		Replicas:  stackAPIServiceReplicas(st.anchor, st.anchorTasks),
		Image:     stackAPIServiceImage(st.anchor),
		Ports:     stackAPIPortList(st.anchor.Endpoint.Ports),
		Tasks:     []serviceTaskDTO{},
	}
	for _, svc := range st.services {
		var svcTasks []swarm.Task
		for _, task := range st.stackTasks {
			if task.ServiceID == svc.ID {
				svcTasks = append(svcTasks, task)
			}
		}
		serviceDTO.Tasks = append(serviceDTO.Tasks, stackAPIServiceTasks(svc, svcTasks, st.nodeNames, now)...)
	}
	nodes := make([]stackAPINodeDTO, 0, len(st.workers))
	for _, node := range st.workers {
		nodes = append(nodes, stackAPINodeDTOFromSwarm(srv.Host, node))
	}
	return stackAPIScaleInfoDTO{
		ServerID:        srv.ID,
		StackName:       stackName,
		ServiceID:       st.anchor.ID,
		Service:         serviceDTO,
		Nodes:           nodes,
		CurrentReplicas: st.currentReplicas,
		Running:         st.running,
		Desired:         st.desired,
		MaxPerNode:      st.maxPerNode,
	}
}

func normalizeScaleNodeIDs(raw []string, label string) ([]string, int, string) {
	if len(raw) > 1000 {
		return nil, http.StatusBadRequest, label + "节点数量过多"
	}
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, item := range raw {
		id := strings.TrimSpace(item)
		if id == "" || id != item || len(id) > 128 || !reStackActionName.MatchString(id) {
			return nil, http.StatusBadRequest, label + "节点 ID 非法"
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, 0, ""
}

func makeStackAPIScaleInfoHandler(svc target.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		stackName := r.URL.Query().Get("stackName")
		if stackName == "" || len(stackName) > 128 || !reStackActionName.MatchString(stackName) {
			writeError(w, http.StatusBadRequest, "invalid_stack", "Stack 名称非法")
			return
		}
		rawServiceID := r.URL.Query().Get("serviceId")
		serviceID := strings.TrimSpace(rawServiceID)
		if serviceID != rawServiceID || (serviceID != "" && (len(serviceID) > 128 || !reStackActionName.MatchString(serviceID))) {
			writeError(w, http.StatusBadRequest, "invalid_service", "service 名称非法")
			return
		}
		srv, err := svc.Get(r.Context(), id)
		if err != nil {
			writeServerError(w, err)
			return
		}
		if srv.Type != target.ServerTypeStack {
			writeError(w, http.StatusBadRequest, "invalid_server", "仅 Docker Stack部署节点支持动态扩缩容")
			return
		}
		out := stackAPIScaleInfoDTO{
			ServerID:  id,
			StackName: stackName,
			ServiceID: serviceID,
			Nodes:     []stackAPINodeDTO{},
		}
		cli, err := stackAPIClientFactory(stackAPIHostPort(srv.Host))
		if err != nil {
			out.Error = stackAPIErrorText(err)
			writeJSON(w, http.StatusOK, out)
			return
		}
		defer func() { _ = cli.Close() }()
		cctx, cancel := context.WithTimeout(r.Context(), stackAPIListTimeout)
		defer cancel()
		st, errText := fetchStackAPIScaleState(cctx, cli, stackName, serviceID)
		if errText != "" {
			out.Error = errText
			writeJSON(w, http.StatusOK, out)
			return
		}
		out = stackAPIScaleInfoFromState(srv, stackName, st)
		out.ServiceID = serviceID
		if out.ServiceID == "" {
			out.ServiceID = st.anchor.ID
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func makeStackAPIScaleHandler(svc target.Service, cache *stackAPICache, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req stackAPIScaleRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		if req.StackName == "" || len(req.StackName) > 128 || !reStackActionName.MatchString(req.StackName) {
			writeError(w, http.StatusBadRequest, "invalid_stack", "Stack 名称非法")
			return
		}
		if req.ServiceID == "" || len(req.ServiceID) > 128 || !reStackActionName.MatchString(req.ServiceID) {
			writeError(w, http.StatusBadRequest, "invalid_service", "service 名称非法")
			return
		}
		if req.TargetReplicas == nil || *req.TargetReplicas > 9999 {
			writeError(w, http.StatusBadRequest, "invalid_replicas", "副本数必须为 1-4 位数字")
			return
		}
		addNodeIDs, status, msg := normalizeScaleNodeIDs(req.AddNodeIDs, "新增")
		if status != 0 {
			writeError(w, status, "invalid_node_ids", msg)
			return
		}
		removeNodeIDs, status, msg := normalizeScaleNodeIDs(req.RemoveNodeIDs, "移除")
		if status != 0 {
			writeError(w, status, "invalid_node_ids", msg)
			return
		}
		addSet := map[string]bool{}
		for _, nodeID := range addNodeIDs {
			addSet[nodeID] = true
		}
		for _, nodeID := range removeNodeIDs {
			if addSet[nodeID] {
				writeError(w, http.StatusBadRequest, "invalid_node_ids", "新增节点与移除节点不能重叠")
				return
			}
		}
		srv, err := svc.Get(r.Context(), id)
		if err != nil {
			writeServerError(w, err)
			return
		}
		if srv.Type != target.ServerTypeStack {
			writeError(w, http.StatusBadRequest, "invalid_server", "仅 Docker Stack部署节点支持动态扩缩容")
			return
		}
		targetReplicas := *req.TargetReplicas
		out := stackAPIScaleResultDTO{
			ServerID:       id,
			StackName:      req.StackName,
			ServiceID:      req.ServiceID,
			TargetReplicas: targetReplicas,
		}
		auditOp := func(ok bool, currentReplicas uint64, added, removed []string) {
			recordAudit(r.Context(), aud, audit.Entry{
				Actor: auditActor, Action: "stack_service.scale", TargetType: audit.TargetServer,
				TargetID: id, Detail: map[string]any{
					"stackName":       req.StackName,
					"serviceId":       req.ServiceID,
					"targetReplicas":  targetReplicas,
					"currentReplicas": currentReplicas,
					"addNodeIds":      addNodeIDs,
					"removeNodeIds":   removeNodeIDs,
					"updatedAdd":      added,
					"updatedRemove":   removed,
					"ok":              ok,
				}, IP: clientIP(r),
			})
		}
		fail := func(msg string) {
			out.OK = false
			out.Error = truncateLog(msg, 1024)
			auditOp(false, out.CurrentReplicas, out.AddedNodeIDs, out.RemovedNodeIDs)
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

		st, errText := fetchStackAPIScaleState(cctx, cli, req.StackName, req.ServiceID)
		if errText != "" {
			fail(errText)
			return
		}
		out.CurrentReplicas = st.currentReplicas
		for _, service := range st.services {
			if service.Spec.Mode.Replicated == nil {
				fail("仅支持 replicated 模式服务动态扩缩容")
				return
			}
			if stackAPIServiceMaxReplicas(service) != 1 {
				fail("仅支持单节点最多 1 个实例的服务动态扩缩容(MaxReplicas=1)")
				return
			}
		}
		// Validate requested nodes before mutating anything.
		for _, nodeID := range addNodeIDs {
			node, ok := st.workerByID[nodeID]
			if !ok {
				fail("节点不存在或不是 worker 节点: " + nodeID)
				return
			}
			if cur := node.Spec.Labels["stack"]; cur != "" && cur != req.StackName {
				fail("节点 " + node.Description.Hostname + " 已属于其他 Stack " + cur + "，不允许覆盖")
				return
			}
		}
		for _, nodeID := range removeNodeIDs {
			node, ok := st.workerByID[nodeID]
			if !ok {
				fail("节点不存在或不是 worker 节点: " + nodeID)
				return
			}
			if cur := node.Spec.Labels["stack"]; cur != "" && cur != req.StackName {
				fail("节点 " + node.Description.Hostname + " 已属于其他 Stack " + cur + "，不允许覆盖")
				return
			}
		}
		removeSet := map[string]bool{}
		for _, nodeID := range removeNodeIDs {
			removeSet[nodeID] = true
		}
		effective := 0
		for _, node := range st.workers {
			base := st.nodeBase[node.ID]
			inScope := base == "green" || base == "red" || base == "blue"
			if removeSet[node.ID] {
				inScope = false
			}
			if addSet[node.ID] {
				inScope = true
			}
			if inScope {
				effective++
			}
		}
		hasChanges := len(addNodeIDs) > 0 || len(removeNodeIDs) > 0
		if !hasChanges {
			switch {
			case targetReplicas == st.currentReplicas:
				fail("无变化，无需执行扩缩容动作")
				return
			case targetReplicas > st.currentReplicas:
				fail("增加了设定副本数，但未指定增加的节点")
				return
			default:
				fail("减少了设定副本数，但未指定减少的节点")
				return
			}
		}
		if uint64(effective) > targetReplicas {
			fail("扩容数量超过设定")
			return
		}

		// 1) Node labels: add new blue nodes, then remove gray nodes.
		updatedAdd := make([]string, 0, len(addNodeIDs))
		updatedRemove := make([]string, 0, len(removeNodeIDs))
		for _, nodeID := range addNodeIDs {
			node := st.workerByID[nodeID]
			if node.Spec.Labels["stack"] == req.StackName {
				continue
			}
			spec := node.Spec
			labels := copyStringLabels(node.Spec.Labels)
			labels["stack"] = req.StackName
			spec.Labels = labels
			if _, err := cli.NodeUpdate(cctx, node.ID, client.NodeUpdateOptions{Version: node.Version, Spec: spec}); err != nil {
				out.AddedNodeIDs = updatedAdd
				out.RemovedNodeIDs = updatedRemove
				fail(stackAPIErrorText(err))
				return
			}
			updatedAdd = append(updatedAdd, node.ID)
		}
		for _, nodeID := range removeNodeIDs {
			node := st.workerByID[nodeID]
			if node.Spec.Labels["stack"] != req.StackName {
				continue
			}
			spec := node.Spec
			labels := copyStringLabels(node.Spec.Labels)
			delete(labels, "stack")
			spec.Labels = labels
			if _, err := cli.NodeUpdate(cctx, node.ID, client.NodeUpdateOptions{Version: node.Version, Spec: spec}); err != nil {
				out.AddedNodeIDs = updatedAdd
				out.RemovedNodeIDs = updatedRemove
				fail(stackAPIErrorText(err))
				return
			}
			updatedRemove = append(updatedRemove, node.ID)
		}

		// 2) ServiceUpdate only when replicas actually change.
		for _, service := range st.services {
			if stackAPIServiceSpecReplicas(service) == targetReplicas {
				continue
			}
			inspect, err := cli.ServiceInspect(cctx, service.ID, client.ServiceInspectOptions{})
			if err != nil {
				out.AddedNodeIDs = updatedAdd
				out.RemovedNodeIDs = updatedRemove
				fail(stackAPIErrorText(err))
				return
			}
			cur := inspect.Service
			if cur.Spec.Mode.Replicated == nil {
				out.AddedNodeIDs = updatedAdd
				out.RemovedNodeIDs = updatedRemove
				fail("仅支持 replicated 模式服务动态扩缩容")
				return
			}
			spec := cur.Spec
			replicated := *spec.Mode.Replicated
			replicas := targetReplicas
			replicated.Replicas = &replicas
			spec.Mode.Replicated = &replicated
			if _, err := cli.ServiceUpdate(cctx, cur.ID, client.ServiceUpdateOptions{Version: cur.Version, Spec: spec}); err != nil {
				out.AddedNodeIDs = updatedAdd
				out.RemovedNodeIDs = updatedRemove
				fail(stackAPIErrorText(err))
				return
			}
		}
		refreshStackAPIServicesCache(cctx, srv, cache)
		out.OK = true
		out.AddedNodeIDs = updatedAdd
		out.RemovedNodeIDs = updatedRemove
		out.Error = ""
		auditOp(true, st.currentReplicas, updatedAdd, updatedRemove)
		writeJSON(w, http.StatusOK, out)
	}
}
