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
// 同时预取每个 stack 的 `docker stack ps <stack>` 节点(task)清单,随列表一并返回,
// 前端展开子表格时不再触发远端 SSH,避免点击展开卡顿。
//
// AC-SEC-02:命令为固定 argv 数组,不接受任何用户输入拼接;stack 名来自 docker 输出并
// 经 reDockerTgt 白名单校验后才作为位置参数传入。

// 只读列表命令应快速返回;超时压到 8s,避免单台慢/挂起主机拖住该节点回显。
const (
	stackServicesCmdTimeout = 8 * time.Second
	// stackTasksCmdTimeout 是预取单个 stack 节点清单的整体上限;单台失败不影响该节点服务列表。
	stackTasksCmdTimeout  = 12 * time.Second
	stackTasksConcurrency = 6
)

var cmdDockerServiceLS = []string{
	"docker", "service", "ls",
	"--format", `{{.ID}}\t{{.Name}}\t{{.Mode}}\t{{.Replicas}}\t{{.Image}}\t{{.Ports}}`,
}

// cmdDockerStackPS 构造 `docker stack ps <stack>` 的静态模板参数(仅附加已校验的 stack 名)。
func cmdDockerStackPS(stack string) []string {
	return []string{
		"docker", "stack", "ps",
		"--format", `{{.ID}}\t{{.Name}}\t{{.Image}}\t{{.Node}}\t{{.DesiredState}}\t{{.CurrentState}}\t{{.Error}}\t{{.Ports}}`,
		stack,
	}
}

// dockerServiceDTO 是 `docker service ls` 单行服务的展示 DTO,附预取的节点(task)清单。
type dockerServiceDTO struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Mode       string         `json:"mode"`
	Replicas   string         `json:"replicas"`
	Image      string         `json:"image"`
	Ports      string         `json:"ports"`
	Tasks      []stackTaskDTO `json:"tasks"`
	TasksError string         `json:"tasksError,omitempty"`
}

// stackTaskDTO 是 `docker stack ps <stack>` 单行节点(task)的展示 DTO。
type stackTaskDTO struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Image        string `json:"image"`
	Node         string `json:"node"`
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
			Tasks:    []stackTaskDTO{},
		})
	}
	return list
}

// parseDockerStackTasks 解析制表符分隔的 `docker stack ps --format` 输出。
func parseDockerStackTasks(out string) []stackTaskDTO {
	list := []stackTaskDTO{}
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
		list = append(list, stackTaskDTO{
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

// collectStackTasks 为每个 stack 预取 `docker stack ps`;有界并发,单条失败仅记录该条
// TasksError,不影响该节点其它服务或其余节点展示。
func collectStackTasks(ctx context.Context, svc target.Service, id string, services []dockerServiceDTO) {
	if len(services) == 0 {
		return
	}
	tctx, cancel := context.WithTimeout(ctx, stackTasksCmdTimeout)
	defer cancel()
	sem := make(chan struct{}, stackTasksConcurrency)
	var wg sync.WaitGroup
	for i := range services {
		item := &services[i]
		item.Tasks = []stackTaskDTO{}
		stack := strings.TrimSpace(item.Name)
		if stack == "" || len(stack) > 128 || !reDockerTgt.MatchString(stack) {
			item.TasksError = "Stack 名称非法,无法获取 service 节点"
			continue
		}
		wg.Add(1)
		go func(item *dockerServiceDTO, stack string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-tctx.Done():
				item.TasksError = "获取 Stack service 节点超时"
				return
			}
			res, err := svc.Exec(tctx, id, cmdDockerStackPS(stack))
			if err != nil {
				item.TasksError = humanContainersError(err)
				return
			}
			if res.ExitCode != 0 {
				if msg := strings.TrimSpace(res.Stderr); msg != "" {
					item.TasksError = truncateLog(msg, 512)
				} else {
					item.TasksError = "docker stack ps 失败"
				}
				return
			}
			item.Tasks = parseDockerStackTasks(res.Stdout)
		}(item, stack)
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
	collectStackTasks(ctx, svc, id, out.Services)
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
