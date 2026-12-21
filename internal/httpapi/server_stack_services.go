package httpapi

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/huangchengsir/pipewright/internal/target"
)

// Stack 节点服务清单(docker service ls,只读)。与 compose stack 列表(stacks)独立:
// 前端「Stack」页只挑选 type=stack 的服务器,每台在页面加载时执行一条静态只读命令。
//
// 同时预取每个 service 的 `docker service ps <service>` 节点(task)清单,以及 `docker stack ls`
// 得到真正的 stack 名称(service ls 的 NAME 为 `<stack name>_<service name>`),随列表一并返回,
// 前端展开子表格 / 执行 Stop 时不再临时查询。
//
// AC-SEC-02:命令为固定 argv 数组,不接受任何用户输入拼接;service 名来自 `docker service ls`
// 输出并经 reDockerTgt 白名单校验后才作为位置参数传入。

// 只读列表命令应快速返回;超时压到 8s,避免单台慢/挂起主机拖住该节点回显。
const (
	stackServicesCmdTimeout = 8 * time.Second
	stackListCmdTimeout     = 8 * time.Second
	// serviceTasksCmdTimeout 是预取单台服务器全部 service 节点清单的整体上限;单条失败不影响该节点服务列表。
	serviceTasksCmdTimeout  = 12 * time.Second
	serviceTasksConcurrency = 6
)

var cmdDockerStackLS = []string{"docker", "stack", "ls"}

var cmdDockerServiceLS = []string{
	"docker", "service", "ls",
	"--format", `{{.ID}}\t{{.Name}}\t{{.Mode}}\t{{.Replicas}}\t{{.Image}}\t{{.Ports}}`,
}

// cmdDockerServicePS 构造 `docker service ps <service>` 的静态模板参数(仅附加已校验的 service 名)。
func cmdDockerServicePS(service string) []string {
	return []string{
		"docker", "service", "ps",
		"--format", `{{.ID}}\t{{.Name}}\t{{.Image}}\t{{.Node}}\t{{.DesiredState}}\t{{.CurrentState}}\t{{.Error}}\t{{.Ports}}`,
		service,
	}
}

// dockerServiceDTO 是 `docker service ls` 单行服务的展示 DTO,附预取的节点(task)清单。
type dockerServiceDTO struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Stopped bool   `json:"stopped,omitempty"`
	// StackName 是 `docker stack ls` 的 NAME;service ls 的 NAME 为 `<stack name>_<service name>`.
	StackName  string           `json:"stackName"`
	Mode       string           `json:"mode"`
	Replicas   string           `json:"replicas"`
	Image      string           `json:"image"`
	Ports      string           `json:"ports"`
	Tasks      []serviceTaskDTO `json:"tasks"`
	TasksError string           `json:"tasksError,omitempty"`
}

// serviceTaskDTO 是 `docker service ps <service>` 单行节点(task)的展示 DTO。
type serviceTaskDTO struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Image        string `json:"image"`
	Node         string `json:"node"`
	NodeID       string `json:"nodeId,omitempty"`
	DesiredState string `json:"desiredState"`
	CurrentState string `json:"currentState"`
	Error        string `json:"error"`
	Ports        string `json:"ports"`
}

type serverStackServicesDTO struct {
	ServerID    string             `json:"serverId"`
	Reachable   bool               `json:"reachable"`
	Runtime     string             `json:"runtime"`
	Error       string             `json:"error"`
	Services    []dockerServiceDTO `json:"services"`
	CollectedAt string             `json:"collectedAt"`
}

// parseDockerServices 解析制表符分隔的 `docker service ls --format` 输出。
func parseDockerServices(out string) []dockerServiceDTO {
	list := []dockerServiceDTO{}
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
		id, name := field(0), field(1)
		if id == "" && name == "" {
			continue
		}
		list = append(list, dockerServiceDTO{
			ID:       id,
			Name:     name,
			Mode:     field(2),
			Replicas: field(3),
			Image:    field(4),
			Ports:    field(5),
			Tasks:    []serviceTaskDTO{},
		})
	}
	return list
}

// parseDockerStackNames 解析 `docker stack ls` 表格首列(跳过表头 NAME)。
func parseDockerStackNames(out string) []string {
	names := []string{}
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		name := fields[0]
		if strings.EqualFold(name, "NAME") || len(name) > 128 || !reStackActionName.MatchString(name) || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return names
}

// assignStackNames 为每个 service 匹配最长的 `<stack name>_` 前缀。
func assignStackNames(services []dockerServiceDTO, stacks []string) {
	for i := range services {
		best := ""
		for _, stack := range stacks {
			if strings.HasPrefix(services[i].Name, stack+"_") && len(stack) > len(best) {
				best = stack
			}
		}
		services[i].StackName = best
	}
}

// collectDockerStackNames 执行 `docker stack ls` 获取当前节点的 stack 名称列表;
// 失败时返回空列表(不影响 service 列表展示,仅 StackName 为空)。
func collectDockerStackNames(ctx context.Context, svc target.Service, id string) []string {
	sctx, cancel := context.WithTimeout(ctx, stackListCmdTimeout)
	defer cancel()
	res, err := svc.Exec(sctx, id, cmdDockerStackLS)
	if err != nil || res.ExitCode != 0 {
		return []string{}
	}
	return parseDockerStackNames(res.Stdout)
}

// parseDockerServiceTasks 解析制表符分隔的 `docker service ps --format` 输出。
func parseDockerServiceTasks(out string) []serviceTaskDTO {
	list := []serviceTaskDTO{}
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
		id, name := field(0), field(1)
		if id == "" && name == "" {
			continue
		}
		list = append(list, serviceTaskDTO{
			ID:           id,
			Name:         name,
			Image:        field(2),
			Node:         field(3),
			DesiredState: field(4),
			CurrentState: field(5),
			Error:        field(6),
			Ports:        field(7),
		})
	}
	return list
}

// collectServiceTasks 为每个 service 预取 `docker service ps`;有界并发,单条失败仅记录该条
// TasksError,不影响该节点其它服务或其余节点展示。
func collectServiceTasks(ctx context.Context, svc target.Service, id string, services []dockerServiceDTO) {
	if len(services) == 0 {
		return
	}
	tctx, cancel := context.WithTimeout(ctx, serviceTasksCmdTimeout)
	defer cancel()
	sem := make(chan struct{}, serviceTasksConcurrency)
	var wg sync.WaitGroup
	for i := range services {
		item := &services[i]
		item.Tasks = []serviceTaskDTO{}
		service := strings.TrimSpace(item.Name)
		if service == "" || len(service) > 128 || !reDockerTgt.MatchString(service) {
			item.TasksError = "Service 名称非法,无法获取 service 节点"
			continue
		}
		wg.Add(1)
		go func(item *dockerServiceDTO, service string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-tctx.Done():
				item.TasksError = "获取 service 节点超时"
				return
			}
			res, err := svc.Exec(tctx, id, cmdDockerServicePS(service))
			if err != nil {
				item.TasksError = humanContainersError(err)
				return
			}
			if res.ExitCode != 0 {
				if msg := strings.TrimSpace(res.Stderr); msg != "" {
					item.TasksError = truncateLog(msg, 512)
				} else {
					item.TasksError = "docker service ps 失败"
				}
				return
			}
			item.Tasks = parseDockerServiceTasks(res.Stdout)
		}(item, service)
	}
	wg.Wait()
}

func collectServerStackServices(ctx context.Context, svc target.Service, id string) (serverStackServicesDTO, error) {
	out := serverStackServicesDTO{
		ServerID:    id,
		Services:    []dockerServiceDTO{},
		CollectedAt: time.Now().UTC().Format(time.RFC3339),
	}
	cctx, cancel := context.WithTimeout(ctx, stackServicesCmdTimeout)
	defer cancel()

	res, err := svc.Exec(cctx, id, cmdDockerServiceLS)
	if err != nil {
		out.Reachable = false
		out.Error = humanContainersError(err)
		if isLocateError(err) {
			return out, err
		}
		return out, nil
	}
	out.Reachable = true
	if res.ExitCode != 0 {
		if msg := strings.TrimSpace(res.Stderr); msg != "" {
			out.Error = truncateLog(msg, 512)
		} else {
			out.Error = "docker service ls 失败:当前节点未加入 Swarm 或 Docker 不可用"
		}
		return out, nil
	}
	out.Runtime = "docker"
	out.Services = parseDockerServices(res.Stdout)
	assignStackNames(out.Services, collectDockerStackNames(ctx, svc, id))
	collectServiceTasks(ctx, svc, id, out.Services)
	return out, nil
}

// makeServerStackServicesHandler 返回 GET /api/servers/{id}/stack-services(认证,只读)。
func makeServerStackServicesHandler(svc target.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "服务器服务未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		if _, err := svc.Get(r.Context(), id); err != nil {
			writeServerError(w, err)
			return
		}
		out, locErr := collectServerStackServices(r.Context(), svc, id)
		if locErr != nil {
			writeServerError(w, locErr)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}
