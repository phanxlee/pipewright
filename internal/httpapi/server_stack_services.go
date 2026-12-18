package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/huangchengsir/pipewright/internal/target"
)

// Stack 节点服务清单(docker service ls,只读)。与 compose stack 列表(stacks)独立:
// 前端「Stack」页只挑选 type=stack 的服务器,每台在页面加载时执行一条静态只读命令。
//
// AC-SEC-02:命令为固定 argv 数组,不接受任何用户输入拼接。

// 只读列表命令应快速返回;超时压到 8s,避免单台慢/挂起主机拖住该节点回显。
const stackServicesCmdTimeout = 8 * time.Second

var cmdDockerServiceLS = []string{
	"docker", "service", "ls",
	"--format", `{{.ID}}\t{{.Name}}\t{{.Mode}}\t{{.Replicas}}\t{{.Image}}\t{{.Ports}}`,
}

// dockerServiceDTO 是 `docker service ls` 单行服务的展示 DTO。
type dockerServiceDTO struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Mode     string `json:"mode"`
	Replicas string `json:"replicas"`
	Image    string `json:"image"`
	Ports    string `json:"ports"`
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
		})
	}
	return list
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
