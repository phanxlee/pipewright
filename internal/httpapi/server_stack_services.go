package httpapi

// Stack-API 复用的服务/任务 DTO(原 SSH Stack 页接口已移除)。

type dockerServiceDTO struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Stopped bool   `json:"stopped,omitempty"`
	// StackName 是 stack label com.docker.stack.namespace。
	StackName  string           `json:"stackName"`
	Mode       string           `json:"mode"`
	Replicas   string           `json:"replicas"`
	Image      string           `json:"image"`
	Ports      string           `json:"ports"`
	Tasks      []serviceTaskDTO `json:"tasks"`
	TasksError string           `json:"tasksError,omitempty"`
}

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
	ServerID  string             `json:"serverId"`
	Reachable bool               `json:"reachable"`
	Runtime   string             `json:"runtime"`
	Error     string             `json:"error"`
	Services  []dockerServiceDTO `json:"services"`
	// StoppedTaskNodes 保存任务被单实例 Stop 时的 task NAME -> NODE 关系,
	// 供 Pending 行点击启动时恢复该节点的 stack=<stackName> 标签。
	StoppedTaskNodes map[string]string `json:"stoppedTaskNodes,omitempty"`
	CollectedAt      string            `json:"collectedAt"`
}
