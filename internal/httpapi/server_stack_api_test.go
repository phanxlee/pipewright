package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/huangchengsir/pipewright/internal/target"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"
)

type fakeStackAPIEngine struct {
	services       []swarm.Service
	tasks          []swarm.Task
	nodes          []swarm.Node
	serviceListErr error
	taskListErr    error
	nodeListErr    error

	nodeListCalls    int
	nodeInspectCalls int
	nodeUpdateCalls  []swarm.NodeSpec
	taskInspectSeq   []swarm.Task
	taskInspectErrs  []error
	taskInspectCall  int

	serviceListOptions  []client.ServiceListOptions
	serviceInspectCalls []string
	serviceUpdateCalls  []client.ServiceUpdateOptions
	serviceInspectErr   error
	serviceUpdateErr    error
	containers          []container.Summary
	containerListCalls  int
	stoppedIDs          []string
	removedServices     []string
	serviceRemoveErr    error
	closed              int
}

func (f *fakeStackAPIEngine) ServiceList(_ context.Context, opts client.ServiceListOptions) (client.ServiceListResult, error) {
	f.serviceListOptions = append(f.serviceListOptions, opts)
	if f.serviceListErr != nil {
		return client.ServiceListResult{}, f.serviceListErr
	}
	return client.ServiceListResult{Items: f.services}, nil
}

func (f *fakeStackAPIEngine) ServiceInspect(_ context.Context, serviceID string, _ client.ServiceInspectOptions) (client.ServiceInspectResult, error) {
	f.serviceInspectCalls = append(f.serviceInspectCalls, serviceID)
	if f.serviceInspectErr != nil {
		return client.ServiceInspectResult{}, f.serviceInspectErr
	}
	for _, service := range f.services {
		if service.ID == serviceID {
			return client.ServiceInspectResult{Service: service}, nil
		}
	}
	return client.ServiceInspectResult{}, errors.New("service not found")
}

func (f *fakeStackAPIEngine) ServiceUpdate(_ context.Context, serviceID string, opts client.ServiceUpdateOptions) (client.ServiceUpdateResult, error) {
	if f.serviceUpdateErr != nil {
		return client.ServiceUpdateResult{}, f.serviceUpdateErr
	}
	f.serviceUpdateCalls = append(f.serviceUpdateCalls, opts)
	for i := range f.services {
		if f.services[i].ID == serviceID {
			f.services[i].Version = opts.Version
			f.services[i].Version.Index++
			f.services[i].Spec = opts.Spec
			return client.ServiceUpdateResult{}, nil
		}
	}
	return client.ServiceUpdateResult{}, errors.New("service not found")
}

func (f *fakeStackAPIEngine) TaskList(_ context.Context, _ client.TaskListOptions) (client.TaskListResult, error) {
	if f.taskListErr != nil {
		return client.TaskListResult{}, f.taskListErr
	}
	return client.TaskListResult{Items: f.tasks}, nil
}

func (f *fakeStackAPIEngine) NodeList(_ context.Context, _ client.NodeListOptions) (client.NodeListResult, error) {
	f.nodeListCalls++
	if f.nodeListErr != nil {
		return client.NodeListResult{}, f.nodeListErr
	}
	return client.NodeListResult{Items: f.nodes}, nil
}

func (f *fakeStackAPIEngine) NodeInspect(_ context.Context, nodeID string, _ client.NodeInspectOptions) (client.NodeInspectResult, error) {
	f.nodeInspectCalls++
	for _, n := range f.nodes {
		if n.ID == nodeID || n.Description.Hostname == nodeID {
			return client.NodeInspectResult{Node: n}, nil
		}
	}
	return client.NodeInspectResult{}, errors.New("node not found")
}

func (f *fakeStackAPIEngine) NodeUpdate(_ context.Context, nodeID string, opts client.NodeUpdateOptions) (client.NodeUpdateResult, error) {
	f.nodeUpdateCalls = append(f.nodeUpdateCalls, opts.Spec)
	for i := range f.nodes {
		if f.nodes[i].ID == nodeID || f.nodes[i].Description.Hostname == nodeID {
			f.nodes[i].Version = opts.Version
			f.nodes[i].Version.Index++
			f.nodes[i].Spec = opts.Spec
			return client.NodeUpdateResult{}, nil
		}
	}
	return client.NodeUpdateResult{}, errors.New("node not found")
}

func (f *fakeStackAPIEngine) TaskInspect(_ context.Context, _ string, _ client.TaskInspectOptions) (client.TaskInspectResult, error) {
	idx := f.taskInspectCall
	f.taskInspectCall++
	if idx < len(f.taskInspectErrs) && f.taskInspectErrs[idx] != nil {
		return client.TaskInspectResult{}, f.taskInspectErrs[idx]
	}
	if len(f.taskInspectSeq) == 0 {
		return client.TaskInspectResult{}, errors.New("no task inspect fixture")
	}
	if idx >= len(f.taskInspectSeq) {
		idx = len(f.taskInspectSeq) - 1
	}
	return client.TaskInspectResult{Task: f.taskInspectSeq[idx]}, nil
}

func (f *fakeStackAPIEngine) ContainerList(_ context.Context, _ client.ContainerListOptions) (client.ContainerListResult, error) {
	f.containerListCalls++
	return client.ContainerListResult{Items: f.containers}, nil
}

func (f *fakeStackAPIEngine) ContainerStop(_ context.Context, containerID string, _ client.ContainerStopOptions) (client.ContainerStopResult, error) {
	f.stoppedIDs = append(f.stoppedIDs, containerID)
	return client.ContainerStopResult{}, nil
}

func (f *fakeStackAPIEngine) ServiceRemove(_ context.Context, serviceID string, _ client.ServiceRemoveOptions) (client.ServiceRemoveResult, error) {
	if f.serviceRemoveErr != nil {
		return client.ServiceRemoveResult{}, f.serviceRemoveErr
	}
	f.removedServices = append(f.removedServices, serviceID)
	kept := make([]swarm.Service, 0, len(f.services))
	for _, service := range f.services {
		if service.ID != serviceID {
			kept = append(kept, service)
		}
	}
	f.services = kept
	return client.ServiceRemoveResult{}, nil
}

func (f *fakeStackAPIEngine) Close() error {
	f.closed++
	return nil
}

func withFakeStackAPIEngine(t *testing.T, fake *fakeStackAPIEngine, wantAddr string) {
	t.Helper()
	old := stackAPIClientFactory
	stackAPIClientFactory = func(addr string) (stackAPIClient, error) {
		if wantAddr != "" && addr != wantAddr {
			return nil, fmt.Errorf("unexpected engine addr %q (want %q)", addr, wantAddr)
		}
		return fake, nil
	}
	t.Cleanup(func() { stackAPIClientFactory = old })
}

func strPtr(v string) *string { return &v }

func TestStackAPIServicesFromEngineAPI(t *testing.T) {
	now := time.Now()
	replicas := uint64(4)
	fake := &fakeStackAPIEngine{
		services: []swarm.Service{
			{
				ID: "svc-1",
				Spec: swarm.ServiceSpec{
					Annotations: swarm.Annotations{Name: "env4-comm-app_app-comm-app", Labels: map[string]string{
						"com.docker.stack.namespace": "env4-comm-app",
					}},
					Mode: swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: &replicas}},
					TaskTemplate: swarm.TaskSpec{
						ContainerSpec: &swarm.ContainerSpec{Image: "foo.com/buzi/comm/app-comm-app:release_091120261219_1609"},
						Placement:     &swarm.Placement{MaxReplicas: 1},
					},
				},
				Endpoint: swarm.Endpoint{Ports: []swarm.PortConfig{{
					TargetPort: 80, PublishedPort: 8080, Protocol: network.TCP, PublishMode: swarm.PortConfigPublishModeIngress,
				}}},
				ServiceStatus: &swarm.ServiceStatus{RunningTasks: 4, DesiredTasks: 4},
			},
			{
				ID: "svc-2",
				Spec: swarm.ServiceSpec{
					Annotations: swarm.Annotations{Name: "standalone"},
					Mode:        swarm.ServiceMode{Global: &swarm.GlobalService{}},
					TaskTemplate: swarm.TaskSpec{
						ContainerSpec: &swarm.ContainerSpec{Image: "redis:7"},
					},
				},
			},
		},
		nodes: []swarm.Node{
			{ID: "node-1", Description: swarm.NodeDescription{Hostname: "0-node-env4-022.foo.com"}, Status: swarm.NodeStatus{Addr: "10.0.0.22"}},
		},
		tasks: []swarm.Task{
			// 故意乱序:同 slot 新旧任务 + 不同 slot。
			{
				ID:           "old-1",
				Meta:         swarm.Meta{CreatedAt: now.Add(-30 * time.Hour)},
				ServiceID:    "svc-1",
				Slot:         1,
				NodeID:       "node-1",
				DesiredState: swarm.TaskStateShutdown,
				Status: swarm.TaskStatus{
					State:     swarm.TaskStateShutdown,
					Timestamp: now.Add(-30 * time.Hour),
				},
				Spec: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "foo.com/buzi/comm/app-comm-app:old"}},
			},
			{
				ID:           "cur-1",
				Meta:         swarm.Meta{CreatedAt: now.Add(-8 * time.Hour)},
				ServiceID:    "svc-1",
				Slot:         1,
				NodeID:       "node-1",
				DesiredState: swarm.TaskStateRunning,
				Status: swarm.TaskStatus{
					State:     swarm.TaskStateRunning,
					Timestamp: now.Add(-8 * time.Hour),
				},
				Spec: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "foo.com/buzi/comm/app-comm-app:release_091120261219_1609"}},
			},
			{
				ID:           "cur-2",
				Meta:         swarm.Meta{CreatedAt: now.Add(-2 * time.Hour)},
				ServiceID:    "svc-1",
				Slot:         2,
				NodeID:       "node-1",
				DesiredState: swarm.TaskStateRunning,
				Status: swarm.TaskStatus{
					State:     swarm.TaskStateRunning,
					Timestamp: now.Add(-2 * time.Hour),
				},
				Spec: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "foo.com/buzi/comm/app-comm-app:release_091120261219_1609"}},
			},
		},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createServerAPI(t, clientHTTP, srv.URL, csrf, credID)

	resp, err := clientHTTP.Get(srv.URL + "/api/servers/" + id + "/stack-api/services")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var out serverStackServicesDTO
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if !out.Reachable || out.Runtime != "docker" || out.Error != "" || len(out.Services) != 2 {
		t.Fatalf("unexpected response: %+v", out)
	}
	if len(fake.serviceListOptions) != 1 || !fake.serviceListOptions[0].Status {
		t.Fatalf("ServiceList options = %+v, want Status:true", fake.serviceListOptions)
	}
	svc := out.Services[0]
	if svc.Name != "env4-comm-app_app-comm-app" || svc.StackName != "env4-comm-app" {
		t.Fatalf("service identity/label wrong: %+v", svc)
	}
	if svc.Mode != "replicated" || svc.Replicas != "4/4 (max 1 per node)" || svc.Ports != "*:8080->80/tcp" {
		t.Fatalf("service display fields wrong: %+v", svc)
	}
	if svc.Image != "foo.com/buzi/comm/app-comm-app:release_091120261219_1609" {
		t.Fatalf("image wrong: %+v", svc)
	}
	if svc.TasksError != "" || len(svc.Tasks) != 3 {
		t.Fatalf("tasks wrong: %+v", svc)
	}
	if svc.Tasks[0].ID != "cur-1" || svc.Tasks[0].Name != "env4-comm-app_app-comm-app.1" {
		t.Fatalf("task[0] wrong: %+v", svc.Tasks[0])
	}
	if svc.Tasks[0].Node != "0-node-env4-022.foo.com" || svc.Tasks[0].DesiredState != "Running" || !strings.HasPrefix(svc.Tasks[0].CurrentState, "Running ") || !strings.HasSuffix(svc.Tasks[0].CurrentState, " ago") {
		t.Fatalf("task[0] state/node wrong: %+v", svc.Tasks[0])
	}
	if svc.Tasks[1].ID != "old-1" || svc.Tasks[1].Name != `\_ env4-comm-app_app-comm-app.1` || svc.Tasks[1].DesiredState != "Shutdown" || !strings.HasPrefix(svc.Tasks[1].CurrentState, "Shutdown ") {
		t.Fatalf("task[1] historical naming/state wrong: %+v", svc.Tasks[1])
	}
	if svc.Tasks[1].Image != "foo.com/buzi/comm/app-comm-app:old" {
		t.Fatalf("task[1] image wrong: %+v", svc.Tasks[1])
	}
	if svc.Tasks[2].ID != "cur-2" || svc.Tasks[2].Name != "env4-comm-app_app-comm-app.2" {
		t.Fatalf("task[2] wrong: %+v", svc.Tasks[2])
	}
	standalone := out.Services[1]
	if standalone.Name != "standalone" || standalone.StackName != "" || standalone.Mode != "global" {
		t.Fatalf("standalone service wrong: %+v", standalone)
	}
}

func TestStackAPIServicesPartialFailures(t *testing.T) {
	otherEngine := func() *fakeStackAPIEngine {
		return &fakeStackAPIEngine{
			services: []swarm.Service{{
				ID: "svc-1",
				Spec: swarm.ServiceSpec{
					Annotations:  swarm.Annotations{Name: "comm-app_app"},
					TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:1"}},
				},
			}},
			nodes: []swarm.Node{{ID: "node-1", Description: swarm.NodeDescription{Hostname: "node-1"}}},
			tasks: []swarm.Task{{ID: "t1", ServiceID: "svc-1", NodeID: "node-1", DesiredState: swarm.TaskStateRunning}},
		}
	}
	withFakeStackAPIEngine(t, &fakeStackAPIEngine{serviceListErr: errors.New("connection refused")}, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createServerAPI(t, clientHTTP, srv.URL, csrf, credID)

	resp, _ := clientHTTP.Get(srv.URL + "/api/servers/" + id + "/stack-api/services")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var down serverStackServicesDTO
	_ = json.Unmarshal(raw, &down)
	if resp.StatusCode != 200 || down.Reachable || down.Error == "" || len(down.Services) != 0 {
		t.Fatalf("serviceList failure response wrong: status=%d %s", resp.StatusCode, raw)
	}

	fake := otherEngine()
	fake.taskListErr = errors.New("tasks unavailable")
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	resp, _ = clientHTTP.Get(srv.URL + "/api/servers/" + id + "/stack-api/services")
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	var partial serverStackServicesDTO
	_ = json.Unmarshal(raw, &partial)
	if !partial.Reachable || len(partial.Services) != 1 || partial.Services[0].TasksError == "" || len(partial.Services[0].Tasks) != 0 {
		t.Fatalf("taskList failure should keep services: %+v", partial)
	}
}

func TestStackAPIServiceActionRestart(t *testing.T) {
	oldInterval := stackShutdownPollInterval
	stackShutdownPollInterval = time.Millisecond
	defer func() { stackShutdownPollInterval = oldInterval }()

	fake := &fakeStackAPIEngine{
		nodes: []swarm.Node{{
			ID:          "node-id-1",
			Meta:        swarm.Meta{Version: swarm.Version{Index: 5}},
			Spec:        swarm.NodeSpec{Annotations: swarm.Annotations{Labels: map[string]string{"stack": "env4-comm-app", "keep": "yes"}}},
			Description: swarm.NodeDescription{Hostname: "0-node-env4-022.foo.com"},
		}},
		taskInspectSeq: []swarm.Task{
			{ID: "t5sn3ufeakn6", DesiredState: swarm.TaskStateRunning, Status: swarm.TaskStatus{State: swarm.TaskStateRunning}},
			{ID: "t5sn3ufeakn6", DesiredState: swarm.TaskStateShutdown, Status: swarm.TaskStatus{State: swarm.TaskStateShutdown}},
		},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createServerAPI(t, clientHTTP, srv.URL, csrf, credID)

	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/action", csrf,
		`{"action":"restart","service":"env4-comm-app_app-comm-app","stackName":"env4-comm-app","taskId":"t5sn3ufeakn6","node":"0-node-env4-022.foo.com"}`)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var out stackServiceActionDTO
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if !out.OK || out.Error != "" {
		t.Fatalf("restart result wrong: %+v", out)
	}
	if len(fake.nodeUpdateCalls) != 2 {
		t.Fatalf("nodeUpdate calls = %d, want 2", len(fake.nodeUpdateCalls))
	}
	if _, exists := fake.nodeUpdateCalls[0].Labels["stack"]; exists || fake.nodeUpdateCalls[0].Labels["keep"] != "yes" {
		t.Fatalf("first node update should remove stack and keep other labels: %+v", fake.nodeUpdateCalls[0].Labels)
	}
	if fake.nodeUpdateCalls[1].Labels["stack"] != "env4-comm-app" || fake.nodeUpdateCalls[1].Labels["keep"] != "yes" {
		t.Fatalf("second node update should restore stack label: %+v", fake.nodeUpdateCalls[1].Labels)
	}
	if fake.taskInspectCall != 2 {
		t.Fatalf("TaskInspect calls = %d, want 2 (poll until shutdown)", fake.taskInspectCall)
	}
}

func TestStackAPIServiceActionStop(t *testing.T) {
	fake := &fakeStackAPIEngine{
		nodes: []swarm.Node{{
			ID:          "node-id-1",
			Meta:        swarm.Meta{Version: swarm.Version{Index: 3}},
			Spec:        swarm.NodeSpec{Annotations: swarm.Annotations{Labels: map[string]string{"stack": "env4-comm-app"}}},
			Description: swarm.NodeDescription{Hostname: "0-node-env4-022.foo.com"},
			Status:      swarm.NodeStatus{Addr: "10.0.0.22"},
		}},
		containers: []container.Summary{
			{ID: "cid-match", Names: []string{"/env4-comm-app_app-comm-app.1"}},
			{ID: "cid-other", Names: []string{"/other-service"}},
		},
	}
	withFakeStackAPIEngine(t, fake, "")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createServerAPI(t, clientHTTP, srv.URL, csrf, credID)

	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/action", csrf,
		`{"action":"stop","service":"env4-comm-app_app-comm-app","stackName":"env4-comm-app","node":"0-node-env4-022.foo.com"}`)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var out stackServiceActionDTO
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if !out.OK || out.Error != "" {
		t.Fatalf("stop result wrong: %+v", out)
	}
	if len(fake.nodeUpdateCalls) != 1 {
		t.Fatalf("nodeUpdate calls = %d, want 1", len(fake.nodeUpdateCalls))
	}
	if _, exists := fake.nodeUpdateCalls[0].Labels["stack"]; exists {
		t.Fatalf("stop should remove stack label: %+v", fake.nodeUpdateCalls[0].Labels)
	}
	if fake.containerListCalls != 0 || len(fake.stoppedIDs) != 0 {
		t.Fatalf("stop must only remove label and let Swarm delete containers: listCalls=%d stopped=%v", fake.containerListCalls, fake.stoppedIDs)
	}
}

func TestStackAPIServiceActionStopNodeInspectFailure(t *testing.T) {
	fake := &fakeStackAPIEngine{}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createServerAPI(t, clientHTTP, srv.URL, csrf, credID)
	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/action", csrf,
		`{"action":"stop","service":"env4-comm-app_app-comm-app","stackName":"env4-comm-app","node":"0-node-env4-022.foo.com"}`)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var out stackServiceActionDTO
	_ = json.Unmarshal(raw, &out)
	if out.OK || !strings.Contains(out.Error, "node not found") {
		t.Fatalf("want ok=false + node inspect error, got %+v", out)
	}
	if len(fake.nodeUpdateCalls) != 0 || fake.containerListCalls != 0 || len(fake.stoppedIDs) != 0 {
		t.Fatalf("unexpected calls on node inspect failure: updates=%d list=%d stops=%v", len(fake.nodeUpdateCalls), fake.containerListCalls, fake.stoppedIDs)
	}
}

func TestStackAPIServicesRealMobyClientHTTP(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.41")
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/services"):
			if r.URL.Query().Get("status") != "true" {
				t.Errorf("services query missing status=true: %s?%s", r.URL.Path, r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode([]swarm.Service{{
				ID: "svc-real-1",
				Spec: swarm.ServiceSpec{
					Annotations:  swarm.Annotations{Name: "env4-comm-app_app-comm-app", Labels: map[string]string{"com.docker.stack.namespace": "env4-comm-app"}},
					TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:real"}},
				},
				ServiceStatus: &swarm.ServiceStatus{RunningTasks: 1, DesiredTasks: 1},
			}})
		case strings.HasSuffix(r.URL.Path, "/tasks"):
			_ = json.NewEncoder(w).Encode([]swarm.Task{{
				ID: "task-real-1", ServiceID: "svc-real-1", Slot: 1, NodeID: "node-real-1",
				DesiredState: swarm.TaskStateRunning,
				Status:       swarm.TaskStatus{State: swarm.TaskStateRunning},
				Spec:         swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:real"}},
			}})
		case strings.HasSuffix(r.URL.Path, "/nodes"):
			_ = json.NewEncoder(w).Encode([]swarm.Node{{ID: "node-real-1", Description: swarm.NodeDescription{Hostname: "0-node-real.foo.com"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	addr := strings.TrimPrefix(ts.URL, "http://")
	oldFactory := stackAPIClientFactory
	stackAPIClientFactory = func(string) (stackAPIClient, error) {
		return client.New(client.WithHost("tcp://"+addr), client.WithTimeout(5*time.Second))
	}
	defer func() { stackAPIClientFactory = oldFactory }()

	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createServerAPI(t, clientHTTP, srv.URL, csrf, credID)
	resp, err := clientHTTP.Get(srv.URL + "/api/servers/" + id + "/stack-api/services")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d: %s", resp.StatusCode, raw)
	}
	var out serverStackServicesDTO
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if !out.Reachable || len(out.Services) != 1 || out.Services[0].StackName != "env4-comm-app" || len(out.Services[0].Tasks) != 1 {
		t.Fatalf("real HTTP response wrong: %+v", out)
	}
	if out.Services[0].Tasks[0].Node != "0-node-real.foo.com" || out.Services[0].Tasks[0].Name != "env4-comm-app_app-comm-app.1" {
		t.Fatalf("real HTTP task wrong: %+v", out.Services[0].Tasks[0])
	}
}

func createTypedServerAPI(t *testing.T, client *http.Client, srvURL, csrf, credID, serverType string, appUser ...string) string {
	t.Helper()
	app := ""
	if len(appUser) > 0 {
		app = appUser[0]
	} else if serverType == "stack" {
		app = "deploy"
	}
	appField := ""
	if app != "" {
		appField = `,"appUser":"` + app + `"`
	}
	body := `{"name":"typed-` + serverType + `","type":"` + serverType + `","host":"127.0.0.1","port":22,"user":"deploy"` + appField + `,"credentialId":"` + credID + `"}`
	resp := doJSON(t, client, http.MethodPost, srvURL+"/api/servers", csrf, body)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var s map[string]any
	_ = json.Unmarshal(raw, &s)
	id, _ := s["id"].(string)
	if id == "" {
		t.Fatalf("create typed server failed: %s", raw)
	}
	return id
}

func TestStackAPITestEndpoint(t *testing.T) {
	var gotMethod, gotPath string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Version":"27.1.1","ApiVersion":"1.46"}`))
	}))
	defer mock.Close()
	oldEndpoint := stackAPIVersionEndpoint
	stackAPIVersionEndpoint = func(host string) string {
		if host != "127.0.0.1" {
			t.Errorf("version endpoint host = %q, want 127.0.0.1", host)
		}
		return mock.URL + "/version"
	}
	defer func() { stackAPIVersionEndpoint = oldEndpoint }()

	withFakeStackAPIEngine(t, &fakeStackAPIEngine{}, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack")

	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/test", csrf, "")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var out stackAPIVersionDTO
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if !out.OK || out.Error != nil || out.Version != "27.1.1" || out.APIVersion != "1.46" || out.Output != "Docker Engine 27.1.1 (API 1.46)" {
		t.Fatalf("unexpected version test result: %+v", out)
	}
	if gotMethod != http.MethodGet || gotPath != "/version" {
		t.Fatalf("remote probe = %s %s, want GET /version", gotMethod, gotPath)
	}

	// 非 Stack 节点拒绝。
	otherID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "container")
	resp = doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+otherID+"/stack-api/test", csrf, "")
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	var rejected stackAPIVersionDTO
	_ = json.Unmarshal(raw, &rejected)
	if rejected.OK || rejected.Error == nil || !strings.Contains(*rejected.Error, "Stack") {
		t.Fatalf("non-stack server should be rejected: %+v", rejected)
	}

	// 非 200 响应。
	failMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer failMock.Close()
	stackAPIVersionEndpoint = func(string) string { return failMock.URL + "/version" }
	resp = doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/test", csrf, "")
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	var failed stackAPIVersionDTO
	_ = json.Unmarshal(raw, &failed)
	if failed.OK || failed.Error == nil || !strings.Contains(*failed.Error, "401") {
		t.Fatalf("non-200 should fail: %+v", failed)
	}
}

func TestStackAPIServiceActionRestartTaskNotFoundTreatedAsStopped(t *testing.T) {
	fake := &fakeStackAPIEngine{
		nodes: []swarm.Node{{
			ID:          "node-id-1",
			Meta:        swarm.Meta{Version: swarm.Version{Index: 2}},
			Spec:        swarm.NodeSpec{Annotations: swarm.Annotations{Labels: map[string]string{"stack": "env4-comm-app"}}},
			Description: swarm.NodeDescription{Hostname: "0-node-env4-022.foo.com"},
		}},
		taskInspectErrs: []error{fmt.Errorf("Error response from daemon: task xzz1ht4bbxj412r5vpnxs876j not found: %w", cerrdefs.ErrNotFound)},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createServerAPI(t, clientHTTP, srv.URL, csrf, credID)

	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/action", csrf,
		`{"action":"restart","service":"env4-comm-app_app-comm-app","stackName":"env4-comm-app","taskId":"xzz1ht4bbxj412r5vpnxs876j","node":"0-node-env4-022.foo.com"}`)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var out stackServiceActionDTO
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if !out.OK || out.Error != "" {
		t.Fatalf("task-not-found should be treated as stopped: %+v", out)
	}
	if len(fake.nodeUpdateCalls) != 2 || fake.nodeUpdateCalls[1].Labels["stack"] != "env4-comm-app" {
		t.Fatalf("should remove then restore stack label: %+v", fake.nodeUpdateCalls)
	}
	if fake.taskInspectCall != 1 {
		t.Fatalf("TaskInspect calls = %d, want 1 (no polling after not found)", fake.taskInspectCall)
	}
}

func TestStackAPINodesAndServicesSQLiteCache(t *testing.T) {
	fake := &fakeStackAPIEngine{
		nodes: []swarm.Node{
			{
				ID:            "node-1",
				Description:   swarm.NodeDescription{Hostname: "0-node-env4-021.foo.com", Engine: swarm.EngineDescription{EngineVersion: "27.1.1"}},
				Spec:          swarm.NodeSpec{Annotations: swarm.Annotations{Labels: map[string]string{"stack": "env4-comm-app"}}, Availability: swarm.NodeAvailabilityActive},
				Status:        swarm.NodeStatus{State: swarm.NodeStateReady, Addr: "10.0.0.21"},
				ManagerStatus: &swarm.ManagerStatus{Leader: true, Reachability: swarm.ReachabilityReachable},
			},
			{
				ID:          "node-2",
				Description: swarm.NodeDescription{Hostname: "0-node-env4-022.foo.com", Engine: swarm.EngineDescription{EngineVersion: "27.1.1"}},
				Spec:        swarm.NodeSpec{Availability: swarm.NodeAvailabilityActive},
				Status:      swarm.NodeStatus{State: swarm.NodeStateReady, Addr: "10.0.0.22"},
			},
		},
		services: []swarm.Service{{
			ID: "svc-1",
			Spec: swarm.ServiceSpec{
				Annotations:  swarm.Annotations{Name: "env4-comm-app_app-comm-app", Labels: map[string]string{"com.docker.stack.namespace": "env4-comm-app"}},
				TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:1"}},
			},
		}},
		tasks: []swarm.Task{{
			ID: "task-1", ServiceID: "svc-1", Slot: 1, NodeID: "node-1",
			DesiredState: swarm.TaskStateRunning,
			Status:       swarm.TaskStatus{State: swarm.TaskStateRunning},
			Spec:         swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:1"}},
		}},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack")

	// 节点登记时通过 list node + inspect node 抓取一次并写入 sqlite。
	if fake.nodeListCalls != 1 || fake.nodeInspectCalls != 2 {
		t.Fatalf("registration node fetch calls: list=%d inspect=%d, want 1/2", fake.nodeListCalls, fake.nodeInspectCalls)
	}
	resp, _ := clientHTTP.Get(srv.URL + "/api/servers/" + id + "/stack-api/nodes")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("nodes status = %d: %s", resp.StatusCode, raw)
	}
	var nodesOut stackAPINodesDTO
	if err := json.Unmarshal(raw, &nodesOut); err != nil {
		t.Fatalf("unmarshal nodes: %v: %s", err, raw)
	}
	if len(nodesOut.Nodes) != 2 || fake.nodeListCalls != 1 || fake.nodeInspectCalls != 2 {
		t.Fatalf("node cache should serve without API: calls=%d/%d out=%+v", fake.nodeListCalls, fake.nodeInspectCalls, nodesOut)
	}
	first := nodesOut.Nodes[0]
	if first.ServerIP != "127.0.0.1" || first.NodeIP != "10.0.0.21" || first.Hostname != "0-node-env4-021.foo.com" ||
		first.Labels["stack"] != "env4-comm-app" || first.Status != "Ready" || first.Availability != "Active" ||
		first.ManagerStatus != "Leader" || first.EngineVersion != "27.1.1" {
		t.Fatalf("cached node fields wrong: %+v", first)
	}
	if nodesOut.Nodes[1].ManagerStatus != "" || nodesOut.Nodes[1].Labels == nil {
		t.Fatalf("worker node fields wrong: %+v", nodesOut.Nodes[1])
	}

	// 仅 ?refresh=1 时重新 list/inspect 并覆盖 sqlite 缓存。
	fake.nodes[0].Spec.Labels["zone"] = "az1"
	fake.nodes[0].Description.Engine.EngineVersion = "28.0.0"
	resp, _ = clientHTTP.Get(srv.URL + "/api/servers/" + id + "/stack-api/nodes?refresh=1")
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	var refreshed stackAPINodesDTO
	_ = json.Unmarshal(raw, &refreshed)
	if len(refreshed.Nodes) != 2 || refreshed.Nodes[0].Labels["zone"] != "az1" || refreshed.Nodes[0].EngineVersion != "28.0.0" {
		t.Fatalf("node refresh wrong: %+v", refreshed)
	}
	if fake.nodeListCalls != 2 || fake.nodeInspectCalls != 4 {
		t.Fatalf("node refresh API calls: list=%d inspect=%d, want 2/4", fake.nodeListCalls, fake.nodeInspectCalls)
	}

	// 首 TAB 服务列表:首次 API 获取后写 sqlite;默认读缓存;?refresh=1 重新获取并覆盖。
	resp, _ = clientHTTP.Get(srv.URL + "/api/servers/" + id + "/stack-api/services")
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("services status = %d: %s", resp.StatusCode, raw)
	}
	var svcOut serverStackServicesDTO
	_ = json.Unmarshal(raw, &svcOut)
	if len(svcOut.Services) != 1 || len(svcOut.Services[0].Tasks) != 1 || svcOut.Services[0].Tasks[0].NodeID != "node-1" {
		t.Fatalf("first services response wrong: %+v", svcOut)
	}
	if len(fake.serviceListOptions) != 1 {
		t.Fatalf("ServiceList calls = %d, want 1", len(fake.serviceListOptions))
	}
	fake.services = append(fake.services, swarm.Service{
		ID: "svc-2",
		Spec: swarm.ServiceSpec{
			Annotations:  swarm.Annotations{Name: "env4-comm-app_web"},
			TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:2"}},
		},
	})
	resp, _ = clientHTTP.Get(srv.URL + "/api/servers/" + id + "/stack-api/services")
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	var cached serverStackServicesDTO
	_ = json.Unmarshal(raw, &cached)
	if len(cached.Services) != 1 || len(fake.serviceListOptions) != 1 {
		t.Fatalf("services default should use sqlite cache: out=%+v calls=%d", cached, len(fake.serviceListOptions))
	}
	resp, _ = clientHTTP.Get(srv.URL + "/api/servers/" + id + "/stack-api/services?refresh=1")
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	var refreshedServices serverStackServicesDTO
	_ = json.Unmarshal(raw, &refreshedServices)
	if len(refreshedServices.Services) != 2 || len(fake.serviceListOptions) != 2 {
		t.Fatalf("services refresh wrong: out=%+v calls=%d", refreshedServices, len(fake.serviceListOptions))
	}
}

func TestServerAppUserFieldAndUpdate(t *testing.T) {
	fake := &fakeStackAPIEngine{}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "deploy")

	get := func() serverDTO {
		resp, _ := clientHTTP.Get(srv.URL + "/api/servers/" + id)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var out serverDTO
		_ = json.Unmarshal(raw, &out)
		return out
	}
	if got := get(); got.AppUser != "deploy" {
		t.Fatalf("created appUser = %q, want deploy", got.AppUser)
	}
	resp := doJSON(t, clientHTTP, http.MethodPut, srv.URL+"/api/servers/"+id, csrf, `{"appUser":"commuser"}`)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update status = %d: %s", resp.StatusCode, raw)
	}
	if got := get(); got.AppUser != "commuser" {
		t.Fatalf("updated appUser = %q, want commuser", got.AppUser)
	}
	// 非法应用用户被拒绝。
	bad := doJSON(t, clientHTTP, http.MethodPut, srv.URL+"/api/servers/"+id, csrf, `{"appUser":"../bad"}`)
	bad.Body.Close()
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid appUser status = %d, want 400", bad.StatusCode)
	}
}

func TestStackAPIStackActionStart(t *testing.T) {
	var calls [][]string
	dialer := cmdDialer{fn: func(cmd []string) (*target.ExecResult, error) {
		calls = append(calls, append([]string(nil), cmd...))
		return &target.ExecResult{Stdout: "started", ExitCode: 0}, nil
	}}
	fake := &fakeStackAPIEngine{
		services: []swarm.Service{{
			ID: "svc-after-start",
			Spec: swarm.ServiceSpec{
				Annotations:  swarm.Annotations{Name: "comm-app_app", Labels: map[string]string{"com.docker.stack.namespace": "comm-app"}},
				TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:1"}},
			},
		}},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")

	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/stack-action", csrf,
		`{"action":"start","stackName":"comm-app"}`)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start status = %d: %s", resp.StatusCode, raw)
	}
	var out stackAPIStackActionDTO
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if !out.OK || out.Error != "" || out.Action != "start" || out.StackName != "comm-app" {
		t.Fatalf("start result wrong: %+v", out)
	}
	if len(calls) != 1 || len(calls[0]) != 3 || calls[0][0] != "sh" || calls[0][1] != "-c" {
		t.Fatalf("start.sh commands = %#v, want one sh -c command", calls)
	}
	pipeCmd := calls[0][2]
	for _, wantPart := range []string{
		"printf '%s' '",
		"cd /home/commuser/stack/comm/app || exit 1",
		"set -e",
		"/home/commuser/stack/comm/app/start.sh",
		"| sudo -n -i -u commuser -- sh -s",
	} {
		if !strings.Contains(pipeCmd, wantPart) {
			t.Fatalf("start.sh command missing %q: %s", wantPart, pipeCmd)
		}
	}
	// Start 后通过 Docker API 重新获取并写入 sqlite 缓存。
	if len(fake.serviceListOptions) != 1 {
		t.Fatalf("ServiceList calls after start = %d, want 1", len(fake.serviceListOptions))
	}
	cachedResp, _ := clientHTTP.Get(srv.URL + "/api/servers/" + id + "/stack-api/services")
	cachedRaw, _ := io.ReadAll(cachedResp.Body)
	cachedResp.Body.Close()
	var cached serverStackServicesDTO
	_ = json.Unmarshal(cachedRaw, &cached)
	if len(cached.Services) != 1 || cached.Services[0].Name != "comm-app_app" || len(fake.serviceListOptions) != 1 {
		t.Fatalf("services cache not refreshed after start: out=%+v apiCalls=%d", cached, len(fake.serviceListOptions))
	}
}

func TestStackAPIStackActionStop(t *testing.T) {
	fake := &fakeStackAPIEngine{
		services: []swarm.Service{
			{ID: "svc-1", Spec: swarm.ServiceSpec{Annotations: swarm.Annotations{Name: "comm-app_app", Labels: map[string]string{"com.docker.stack.namespace": "comm-app"}}, TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:1"}}}},
			{ID: "svc-prefix", Spec: swarm.ServiceSpec{Annotations: swarm.Annotations{Name: "comm-app_web"}, TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:2"}}}},
			{ID: "svc-other", Spec: swarm.ServiceSpec{Annotations: swarm.Annotations{Name: "other_app", Labels: map[string]string{"com.docker.stack.namespace": "other"}}, TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:3"}}}},
		},
		tasks: []swarm.Task{{
			ID: "task-stop-1", ServiceID: "svc-1", Slot: 1,
			DesiredState: swarm.TaskStateRunning,
			Status:       swarm.TaskStatus{State: swarm.TaskStateRunning},
			Spec:         swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:1"}},
		}},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "deploy")

	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/stack-action", csrf,
		`{"action":"stop","stackName":"comm-app"}`)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var out stackAPIStackActionDTO
	_ = json.Unmarshal(raw, &out)
	if !out.OK || out.Error != "" {
		t.Fatalf("stop result wrong: %+v", out)
	}
	if !reflect.DeepEqual(fake.removedServices, []string{"svc-1", "svc-prefix"}) {
		t.Fatalf("removed services = %v, want [svc-1 svc-prefix]", fake.removedServices)
	}
	// Stop 后 SQLite 缓存保留被停止 stack 的条目并标记 Stopped(API 已无该 stack),其他 stack 正常刷新。
	cachedResp, _ := clientHTTP.Get(srv.URL + "/api/servers/" + id + "/stack-api/services")
	cachedRaw, _ := io.ReadAll(cachedResp.Body)
	cachedResp.Body.Close()
	var cached serverStackServicesDTO
	_ = json.Unmarshal(cachedRaw, &cached)
	if len(cached.Services) != 3 {
		t.Fatalf("services cache after stop should keep stopped stack: %+v", cached)
	}
	byName := map[string]dockerServiceDTO{}
	for _, svc := range cached.Services {
		byName[svc.Name] = svc
	}
	stopped := byName["comm-app_app"]
	if !stopped.Stopped || len(stopped.Tasks) != 1 || stopped.Tasks[0].DesiredState != "Stopped" || stopped.Tasks[0].CurrentState != "Stopped" {
		t.Fatalf("stopped stack cache not marked Stopped: %+v", stopped)
	}
	if !byName["comm-app_web"].Stopped || byName["other_app"].Stopped {
		t.Fatalf("stopped flags wrong: %+v", byName)
	}

	// 点击刷新(refresh=1)时即使 Docker API 已无该 stack,响应也必须合并保留 Stopped 缓存。
	refreshResp, _ := clientHTTP.Get(srv.URL + "/api/servers/" + id + "/stack-api/services?refresh=1")
	refreshRaw, _ := io.ReadAll(refreshResp.Body)
	refreshResp.Body.Close()
	var refreshedCache serverStackServicesDTO
	_ = json.Unmarshal(refreshRaw, &refreshedCache)
	if len(refreshedCache.Services) != 3 {
		t.Fatalf("services refresh should keep stopped stack in response: %+v", refreshedCache)
	}
	refreshedByName := map[string]dockerServiceDTO{}
	for _, svc := range refreshedCache.Services {
		refreshedByName[svc.Name] = svc
	}
	if !refreshedByName["comm-app_app"].Stopped || !refreshedByName["comm-app_web"].Stopped || refreshedByName["other_app"].Stopped {
		t.Fatalf("services refresh stopped flags wrong: %+v", refreshedByName)
	}
	// 刷新后默认读取 sqlite 仍保留 Stopped。
	afterResp, _ := clientHTTP.Get(srv.URL + "/api/servers/" + id + "/stack-api/services")
	afterRaw, _ := io.ReadAll(afterResp.Body)
	afterResp.Body.Close()
	var afterCache serverStackServicesDTO
	_ = json.Unmarshal(afterRaw, &afterCache)
	if len(afterCache.Services) != 3 {
		t.Fatalf("sqlite cache lost stopped stack after refresh: %+v", afterCache)
	}
}

func TestStackAPIStackActionRestartAndMissingAppUser(t *testing.T) {
	var calls [][]string
	dialer := cmdDialer{fn: func(cmd []string) (*target.ExecResult, error) {
		calls = append(calls, append([]string(nil), cmd...))
		return &target.ExecResult{Stdout: "started", ExitCode: 0}, nil
	}}
	fake := &fakeStackAPIEngine{
		services: []swarm.Service{{
			ID: "svc-r",
			Spec: swarm.ServiceSpec{
				Annotations:  swarm.Annotations{Name: "comm-app_app", Labels: map[string]string{"com.docker.stack.namespace": "comm-app"}},
				TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:1"}},
			},
		}},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "deploy")

	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/stack-action", csrf,
		`{"action":"restart","stackName":"comm-app"}`)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var out stackAPIStackActionDTO
	_ = json.Unmarshal(raw, &out)
	if !out.OK || out.Error != "" {
		t.Fatalf("restart result wrong: %+v", out)
	}
	if !reflect.DeepEqual(fake.removedServices, []string{"svc-r"}) {
		t.Fatalf("restart stop phase removed = %v, want [svc-r]", fake.removedServices)
	}
	if len(calls) != 1 || len(calls[0]) != 3 || calls[0][0] != "sh" || calls[0][1] != "-c" ||
		!strings.Contains(calls[0][2], "cd /home/deploy/stack/comm/app || exit 1") ||
		!strings.Contains(calls[0][2], "/home/deploy/stack/comm/app/start.sh") ||
		!strings.HasSuffix(calls[0][2], "| sh -s") || strings.Contains(calls[0][2], "sudo") {
		t.Fatalf("restart start commands wrong: %#v", calls)
	}

	noUserID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "")
	resp = doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+noUserID+"/stack-api/stack-action", csrf,
		`{"action":"start","stackName":"comm-app"}`)
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	var noUserOut stackAPIStackActionDTO
	_ = json.Unmarshal(raw, &noUserOut)
	if noUserOut.OK || !strings.Contains(noUserOut.Error, "应用用户") {
		t.Fatalf("missing app user should fail: %+v", noUserOut)
	}
	if len(calls) != 1 {
		t.Fatalf("missing app user executed start.sh: %#v", calls)
	}
}

func TestStackAPIManagersPersistedOnRegistrationAndEngineTest(t *testing.T) {
	mkManager := func(id, hostname, addr string, leader bool, reachability swarm.Reachability) swarm.Node {
		return swarm.Node{
			ID:            id,
			Spec:          swarm.NodeSpec{Role: swarm.NodeRoleManager, Availability: swarm.NodeAvailabilityActive},
			Description:   swarm.NodeDescription{Hostname: hostname, Engine: swarm.EngineDescription{EngineVersion: "27.1.1"}},
			Status:        swarm.NodeStatus{State: swarm.NodeStateReady, Addr: "10.0.0." + id[len(id)-1:]},
			ManagerStatus: &swarm.ManagerStatus{Leader: leader, Reachability: reachability, Addr: addr},
		}
	}
	fake := &fakeStackAPIEngine{
		nodes: []swarm.Node{
			mkManager("m1", "manager-1", "10.0.0.11:2377", true, "reachable"),
			{ID: "w1", Spec: swarm.NodeSpec{Role: swarm.NodeRoleWorker}, Description: swarm.NodeDescription{Hostname: "worker-1"}},
			mkManager("m2", "manager-2", "10.0.0.2:2377", false, "reachable"),
			mkManager("m3", "manager-3", "10.0.0.13:2377", false, "unreachable"),
		},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "deploy")
	wantManagers := "10.0.0.2:F:R,10.0.0.11:L:R,10.0.0.13:F:U"

	getServer := func() serverDTO {
		resp, _ := clientHTTP.Get(srv.URL + "/api/servers/" + id)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var out serverDTO
		_ = json.Unmarshal(raw, &out)
		return out
	}
	if got := getServer().Managers; got != wantManagers {
		t.Fatalf("managers after registration = %q, want %q", got, wantManagers)
	}

	// “测试Docker Engine API”完成后通过 /nodes(NodeList) 刷新 manager 状态并写回服务器表。
	versionMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Version":"27.1.1","ApiVersion":"1.46"}`))
	}))
	defer versionMock.Close()
	oldEndpoint := stackAPIVersionEndpoint
	stackAPIVersionEndpoint = func(string) string { return versionMock.URL + "/version" }
	defer func() { stackAPIVersionEndpoint = oldEndpoint }()

	fake.nodes = []swarm.Node{mkManager("m9", "manager-9", "10.0.0.20:2377", true, "reachable")}
	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/test", csrf, "")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var testOut stackAPIVersionDTO
	if err := json.Unmarshal(raw, &testOut); err != nil {
		t.Fatalf("unmarshal engine test: %v: %s", err, raw)
	}
	if !testOut.OK || testOut.Managers != "10.0.0.20:L:R" {
		t.Fatalf("engine test managers wrong: %+v", testOut)
	}
	if got := getServer().Managers; got != "10.0.0.20:L:R" {
		t.Fatalf("managers after engine test = %q, want 10.0.0.20:L:R", got)
	}

	// /nodes 失败时保留已有 managers,不影响版本可用性结果。
	fake.nodeListErr = errors.New("nodes unavailable")
	resp = doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/test", csrf, "")
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	var failedNodes stackAPIVersionDTO
	_ = json.Unmarshal(raw, &failedNodes)
	if !failedNodes.OK || failedNodes.Managers != "10.0.0.20:L:R" {
		t.Fatalf("engine test nodes failure should keep managers: %+v", failedNodes)
	}
	if got := getServer().Managers; got != "10.0.0.20:L:R" {
		t.Fatalf("managers changed on /nodes failure: %q", got)
	}
}

func TestStackAPIStackActionUsesConfiguredDeployScript(t *testing.T) {
	var calls [][]string
	dialer := cmdDialer{fn: func(cmd []string) (*target.ExecResult, error) {
		calls = append(calls, append([]string(nil), cmd...))
		return &target.ExecResult{Stdout: "ok", ExitCode: 0}, nil
	}}
	fake := &fakeStackAPIEngine{
		services: []swarm.Service{{
			ID: "svc-1",
			Spec: swarm.ServiceSpec{
				Annotations:  swarm.Annotations{Name: "comm-app_app", Labels: map[string]string{"com.docker.stack.namespace": "comm-app"}},
				TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:1"}},
			},
		}},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")

	code, rec, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "comm-app", "template": "services: {}", "serverId": id,
		"scriptPackage": "stack-scripts.tar.gz", "deployScript": "deploy.sh", "replicas": "1",
	})
	if code != http.StatusCreated {
		t.Fatalf("create stack service status=%d: %s", code, raw)
	}

	post := func(action string) stackAPIStackActionDTO {
		t.Helper()
		resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/stack-action", csrf,
			`{"action":"`+action+`","stackName":"comm-app"}`)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status=%d: %s", action, resp.StatusCode, raw)
		}
		var out stackAPIStackActionDTO
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal %s: %v: %s", action, err, raw)
		}
		if !out.OK || out.Error != "" {
			t.Fatalf("%s result wrong: %+v", action, out)
		}
		return out
	}
	checkCall := func(call []string, want string) {
		t.Helper()
		if len(call) != 3 || call[0] != "sh" || call[1] != "-c" {
			t.Fatalf("call = %#v, want sh -c", call)
		}
		for _, part := range []string{
			"cd /home/commuser/stack/comm/app || exit 1",
			want,
			"| sudo -n -i -u commuser -- sh -s",
		} {
			if !strings.Contains(call[2], part) {
				t.Fatalf("command missing %q: %s", part, call[2])
			}
		}
	}

	post("start")
	if len(calls) != 1 {
		t.Fatalf("start calls = %#v, want 1", calls)
	}
	checkCall(calls[0], "bash /home/commuser/bin/deploy.sh start")
	if !reflect.DeepEqual(fake.removedServices, []string{"svc-1"}) {
		t.Fatalf("start should remove existing stack services before deploy: %v", fake.removedServices)
	}
	removedAfterStart := len(fake.removedServices)

	post("stop")
	if len(calls) != 2 {
		t.Fatalf("stop calls = %#v, want 2 total", calls)
	}
	checkCall(calls[1], "bash /home/commuser/bin/deploy.sh stop")
	if len(fake.removedServices) != removedAfterStart {
		t.Fatalf("stop with deploy.sh must not call ServiceRemove: %v", fake.removedServices)
	}

	post("restart")
	if len(calls) != 4 {
		t.Fatalf("restart calls = %#v, want 2 more (stop+start)", calls)
	}
	checkCall(calls[2], "bash /home/commuser/bin/deploy.sh stop")
	checkCall(calls[3], "bash /home/commuser/bin/deploy.sh start")
	if len(fake.removedServices) != removedAfterStart {
		t.Fatalf("restart with deploy.sh must not call ServiceRemove: %v", fake.removedServices)
	}

	// 定义切换为 start.sh/stop.sh 后使用对应脚本。
	updateMap := map[string]any{
		"name": "comm-app", "template": "services: {}", "serverId": id,
		"scriptPackage": "stack-scripts.tar.gz", "deployScript": "start.sh/stop.sh", "replicas": "1",
	}
	updateBody, _ := json.Marshal(updateMap)
	resp := doJSON(t, clientHTTP, http.MethodPut, srv.URL+"/api/stack-services/"+rec.ID, csrf, string(updateBody))
	updateRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update stack service status=%d: %s", resp.StatusCode, updateRaw)
	}
	post("start")
	checkCall(calls[4], "bash /home/commuser/bin/start.sh")
	post("stop")
	checkCall(calls[5], "bash /home/commuser/bin/stop.sh")
	if len(fake.removedServices) != removedAfterStart {
		t.Fatalf("stop with start.sh/stop.sh must not call ServiceRemove: %v", fake.removedServices)
	}
}

func TestStackAPIStackActionStartAndRestartApplyDeployTags(t *testing.T) {
	var calls [][]string
	dialer := cmdDialer{fn: func(cmd []string) (*target.ExecResult, error) {
		calls = append(calls, append([]string(nil), cmd...))
		return &target.ExecResult{Stdout: "ok", ExitCode: 0}, nil
	}}
	fake := &fakeStackAPIEngine{
		services: []swarm.Service{{
			ID: "svc-existing",
			Spec: swarm.ServiceSpec{
				Annotations:  swarm.Annotations{Name: "comm-app_app", Labels: map[string]string{"com.docker.stack.namespace": "comm-app"}},
				TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:1"}},
			},
		}},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")

	code, _, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "comm-app", "template": "services: {}", "serverId": id,
		"deployScript": "deploy.sh", "replicas": "1",
		"tagMode": "manual", "tagValue": "a20261228-01",
	})
	if code != http.StatusCreated {
		t.Fatalf("create stack service status=%d: %s", code, raw)
	}

	post := func(action string) stackAPIStackActionDTO {
		t.Helper()
		resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/stack-action", csrf,
			`{"action":"`+action+`","stackName":"comm-app"}`)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status=%d: %s", action, resp.StatusCode, body)
		}
		var out stackAPIStackActionDTO
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("unmarshal %s: %v: %s", action, err, body)
		}
		if !out.OK || out.Error != "" {
			t.Fatalf("%s result wrong: %+v", action, out)
		}
		return out
	}

	post("start")
	if len(calls) != 1 {
		t.Fatalf("start calls = %#v, want 1", calls)
	}
	startPipe := calls[0][2]
	for _, want := range []string{
		"cd /home/commuser/stack/comm/app || exit 1",
		"awk -v name=",
		"a20261228-01",
		`(export[[:space:]]+)?`,
		"bash /home/commuser/bin/deploy.sh start",
		"| sudo -n -i -u commuser -- sh -s",
	} {
		if !strings.Contains(startPipe, want) {
			t.Fatalf("stack start command missing %q: %s", want, startPipe)
		}
	}
	if !reflect.DeepEqual(fake.removedServices, []string{"svc-existing"}) {
		t.Fatalf("stack start should remove existing services before deploy: %v", fake.removedServices)
	}

	post("restart")
	if len(calls) != 3 {
		t.Fatalf("restart calls = %#v, want 3 total (start + stop + start)", calls)
	}
	stopPipe := calls[1][2]
	if !strings.Contains(stopPipe, "bash /home/commuser/bin/deploy.sh stop") || strings.Contains(stopPipe, "awk -v name=") {
		t.Fatalf("restart stop phase should run stop script without TAG replacement: %s", stopPipe)
	}
	restartStartPipe := calls[2][2]
	for _, want := range []string{
		"awk -v name=",
		"a20261228-01",
		"bash /home/commuser/bin/deploy.sh start",
	} {
		if !strings.Contains(restartStartPipe, want) {
			t.Fatalf("restart start phase missing %q: %s", want, restartStartPipe)
		}
	}
}

func TestStackAPITaskActionDoesNotStopWholeConfiguredStack(t *testing.T) {
	var calls [][]string
	dialer := cmdDialer{fn: func(cmd []string) (*target.ExecResult, error) {
		calls = append(calls, append([]string(nil), cmd...))
		return &target.ExecResult{Stdout: "ok", ExitCode: 0}, nil
	}}
	fake := &fakeStackAPIEngine{
		services: []swarm.Service{{
			ID: "svc-1",
			Spec: swarm.ServiceSpec{
				Annotations:  swarm.Annotations{Name: "comm-app_app", Labels: map[string]string{"com.docker.stack.namespace": "comm-app"}},
				TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:1"}},
			},
		}},
		nodes: []swarm.Node{{
			ID:   "node-1",
			Meta: swarm.Meta{Version: swarm.Version{Index: 1}},
			Spec: swarm.NodeSpec{
				Annotations: swarm.Annotations{Labels: map[string]string{"stack": "comm-app", "keep": "yes"}},
			},
			Description: swarm.NodeDescription{Hostname: "node-1"},
		}},
		tasks: []swarm.Task{{
			ID: "task-1", ServiceID: "svc-1", Slot: 1, NodeID: "node-1",
			DesiredState: swarm.TaskStateRunning,
			Status:       swarm.TaskStatus{State: swarm.TaskStateRunning},
			Spec:         swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:1"}},
		}},
		taskInspectSeq: []swarm.Task{{
			ID: "task-1", ServiceID: "svc-1", Slot: 1, NodeID: "node-1",
			DesiredState: swarm.TaskStateShutdown,
			Status:       swarm.TaskStatus{State: swarm.TaskStateShutdown},
		}},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")

	code, _, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "comm-app", "template": "services: {}", "serverId": id,
		"scriptPackage": "stack-scripts.tar.gz", "deployScript": "deploy.sh", "replicas": "1",
	})
	if code != http.StatusCreated {
		t.Fatalf("create stack service status=%d: %s", code, raw)
	}

	post := func(body string) stackServiceActionDTO {
		t.Helper()
		resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/action", csrf, body)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("action status=%d: %s", resp.StatusCode, raw)
		}
		var out stackServiceActionDTO
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal action: %v: %s", err, raw)
		}
		if !out.OK || out.Error != "" {
			t.Fatalf("action result wrong: %+v", out)
		}
		return out
	}

	// 停止单个实例仅移除该节点的 stack label,不执行 deploy.sh stop,也不把整个 Stack 标记 stopped。
	post(`{"action":"stop","service":"comm-app_app","stackName":"comm-app","node":"node-1"}`)
	if len(calls) != 0 {
		t.Fatalf("task stop must not run deploy scripts via SSH: calls=%#v", calls)
	}
	if len(fake.nodeUpdateCalls) != 1 {
		t.Fatalf("task stop NodeUpdate calls = %d, want 1", len(fake.nodeUpdateCalls))
	}
	if got := fake.nodes[0].Spec.Labels["stack"]; got != "" {
		t.Fatalf("task stop should remove stack label, got %q", got)
	}
	if fake.nodes[0].Spec.Labels["keep"] != "yes" {
		t.Fatalf("task stop lost unrelated label: %+v", fake.nodes[0].Spec.Labels)
	}

	// 重启单个实例:移除 label -> 等待 task Shutdown -> 恢复 label;不执行 deploy.sh。
	post(`{"action":"restart","service":"comm-app_app","stackName":"comm-app","taskId":"task-1","node":"node-1"}`)
	if len(calls) != 0 {
		t.Fatalf("task restart must not run deploy scripts via SSH: calls=%#v", calls)
	}
	if fake.taskInspectCall != 1 || len(fake.nodeUpdateCalls) != 3 {
		t.Fatalf("task restart inspect=%d nodeUpdates=%d, want 1 and 3", fake.taskInspectCall, len(fake.nodeUpdateCalls))
	}
	if got := fake.nodes[0].Spec.Labels["stack"]; got != "comm-app" {
		t.Fatalf("task restart should restore stack label, got %q", got)
	}
}

func TestStackAPIForceDeleteStoppedCache(t *testing.T) {
	fake := &fakeStackAPIEngine{
		services: []swarm.Service{{
			ID: "svc-force",
			Spec: swarm.ServiceSpec{
				Annotations:  swarm.Annotations{Name: "comm-app_app", Labels: map[string]string{"com.docker.stack.namespace": "comm-app"}},
				TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:1"}},
			},
		}},
		tasks: []swarm.Task{{
			ID: "task-force", ServiceID: "svc-force", Slot: 1,
			DesiredState: swarm.TaskStateRunning,
			Status:       swarm.TaskStatus{State: swarm.TaskStateRunning},
			Spec:         swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:1"}},
		}},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "deploy")

	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/stack-action", csrf,
		`{"action":"stop","stackName":"comm-app"}`)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stop status=%d: %s", resp.StatusCode, raw)
	}
	// Stopped service remains in cache before force delete.
	resp, _ = clientHTTP.Get(srv.URL + "/api/servers/" + id + "/stack-api/services")
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	var cached serverStackServicesDTO
	_ = json.Unmarshal(raw, &cached)
	if len(cached.Services) != 1 || !cached.Services[0].Stopped {
		t.Fatalf("stopped service not cached: %+v", cached)
	}

	resp = doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/services/force-delete", csrf,
		`{"stackName":"comm-app"}`)
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("force-delete status=%d: %s", resp.StatusCode, raw)
	}
	var deleted stackAPIForceDeleteDTO
	_ = json.Unmarshal(raw, &deleted)
	if !deleted.OK || deleted.Error != "" || deleted.Deleted != 1 {
		t.Fatalf("force-delete result wrong: %+v", deleted)
	}
	resp, _ = clientHTTP.Get(srv.URL + "/api/servers/" + id + "/stack-api/services")
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	var after serverStackServicesDTO
	_ = json.Unmarshal(raw, &after)
	if len(after.Services) != 0 {
		t.Fatalf("force-deleted entry still cached: %+v", after)
	}
}

func TestStackAPIServiceStopPersistsTaskNodeAndPendingStartRestoresLabel(t *testing.T) {
	fake := &fakeStackAPIEngine{
		services: []swarm.Service{{
			ID: "svc-1",
			Spec: swarm.ServiceSpec{
				Annotations:  swarm.Annotations{Name: "comm-app_app", Labels: map[string]string{"com.docker.stack.namespace": "comm-app"}},
				Mode:         swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: uint64Ptr(1)}},
				TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:1"}},
			},
		}},
		nodes: []swarm.Node{{
			ID:   "node-1",
			Meta: swarm.Meta{Version: swarm.Version{Index: 1}},
			Spec: swarm.NodeSpec{
				Annotations: swarm.Annotations{Labels: map[string]string{"stack": "comm-app"}},
				Role:        swarm.NodeRoleWorker,
			},
			Description: swarm.NodeDescription{Hostname: "node-1"},
		}},
		tasks: []swarm.Task{{
			ID: "task-1", ServiceID: "svc-1", Slot: 1, NodeID: "node-1",
			DesiredState: swarm.TaskStateRunning,
			Status:       swarm.TaskStatus{State: swarm.TaskStateRunning},
			Spec:         swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:1"}},
		}},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")

	postAction := func(body string) stackServiceActionDTO {
		t.Helper()
		resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/action", csrf, body)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("action status=%d: %s", resp.StatusCode, raw)
		}
		var out stackServiceActionDTO
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal action: %v: %s", err, raw)
		}
		return out
	}
	getServices := func(refresh bool) serverStackServicesDTO {
		t.Helper()
		url := srv.URL + "/api/servers/" + id + "/stack-api/services"
		if refresh {
			url += "?refresh=1"
		}
		resp, err := clientHTTP.Get(url)
		if err != nil {
			t.Fatalf("GET services: %v", err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("services status=%d: %s", resp.StatusCode, raw)
		}
		var out serverStackServicesDTO
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal services: %v: %s", err, raw)
		}
		return out
	}

	// Stop 单实例:移除节点 stack 标签,并保存 task NAME -> NODE 关系。
	out := postAction(`{"action":"stop","service":"comm-app_app","stackName":"comm-app","taskName":"comm-app_app.1","node":"node-1"}`)
	if !out.OK || out.Error != "" {
		t.Fatalf("stop failed: %+v", out)
	}
	if got := fake.nodes[0].Spec.Labels["stack"]; got != "" {
		t.Fatalf("stop should remove stack label, got %q", got)
	}
	// 刷新后仍保留 stoppedTaskNodes 关系(缓存刷新不能丢)。
	fresh := getServices(true)
	if fresh.StoppedTaskNodes["comm-app_app.1"] != "node-1" {
		t.Fatalf("stopped task node relation not persisted: %+v", fresh.StoppedTaskNodes)
	}

	// Pending 行启动:仅提交 taskName 时后台从保存关系取 NODE 并恢复 stack 标签,随后清除关系。
	out = postAction(`{"action":"start","service":"comm-app_app","stackName":"comm-app","taskName":"comm-app_app.1"}`)
	if !out.OK || out.Error != "" {
		t.Fatalf("start pending failed: %+v", out)
	}
	if got := fake.nodes[0].Spec.Labels["stack"]; got != "comm-app" {
		t.Fatalf("start should restore stack label, got %q", got)
	}
	cached := getServices(false)
	if len(cached.StoppedTaskNodes) != 0 {
		t.Fatalf("start should clear stopped task node relation: %+v", cached.StoppedTaskNodes)
	}
}

func uint64Ptr(v uint64) *uint64 { return &v }

func TestStackAPIDrainManagersUpdatesNonDrainManagersAndPersists(t *testing.T) {
	mkManager := func(id, addr string, leader bool, availability swarm.NodeAvailability) swarm.Node {
		return swarm.Node{
			ID:   id,
			Meta: swarm.Meta{Version: swarm.Version{Index: 1}},
			Spec: swarm.NodeSpec{Role: swarm.NodeRoleManager, Availability: availability},
			Description: swarm.NodeDescription{
				Hostname: id,
			},
			ManagerStatus: &swarm.ManagerStatus{Leader: leader, Reachability: swarm.ReachabilityReachable, Addr: addr},
		}
	}
	fake := &fakeStackAPIEngine{
		nodes: []swarm.Node{
			mkManager("m1", "10.0.0.11:2377", true, swarm.NodeAvailabilityActive),
			mkManager("m2", "10.0.0.12:2377", false, swarm.NodeAvailabilityDrain),
			{
				ID:          "w1",
				Meta:        swarm.Meta{Version: swarm.Version{Index: 1}},
				Spec:        swarm.NodeSpec{Role: swarm.NodeRoleWorker, Availability: swarm.NodeAvailabilityActive},
				Description: swarm.NodeDescription{Hostname: "worker-1"},
			},
		},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	id := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")

	getServer := func() serverDTO {
		resp, _ := clientHTTP.Get(srv.URL + "/api/servers/" + id)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var out serverDTO
		_ = json.Unmarshal(raw, &out)
		return out
	}
	// Registration persists drain marker for already-drained manager.
	if got := getServer().Managers; got != "10.0.0.11:L:R,10.0.0.12:F:R:D" {
		t.Fatalf("managers after registration = %q", got)
	}

	beforeUpdates := len(fake.nodeUpdateCalls)
	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-api/managers/drain", csrf, "")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("drain status=%d: %s", resp.StatusCode, raw)
	}
	var out stackAPIDrainManagersDTO
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal drain: %v: %s", err, raw)
	}
	if !out.OK || out.Error != "" || out.Updated != 1 {
		t.Fatalf("drain result wrong: %+v", out)
	}
	if out.Managers != "10.0.0.11:L:R:D,10.0.0.12:F:R:D" {
		t.Fatalf("drain managers = %q", out.Managers)
	}
	if got := getServer().Managers; got != out.Managers {
		t.Fatalf("persisted managers = %q, want %q", got, out.Managers)
	}
	if len(fake.nodeUpdateCalls) != beforeUpdates+1 {
		t.Fatalf("NodeUpdate calls = %d, want %d", len(fake.nodeUpdateCalls), beforeUpdates+1)
	}
	if fake.nodes[0].Spec.Availability != swarm.NodeAvailabilityDrain {
		t.Fatalf("m1 availability = %q, want drain", fake.nodes[0].Spec.Availability)
	}
	if fake.nodes[2].Spec.Availability != swarm.NodeAvailabilityActive {
		t.Fatalf("worker availability changed: %q", fake.nodes[2].Spec.Availability)
	}
}

func TestServerShowInStackApiFieldPersistsForStackNodes(t *testing.T) {
	withFakeStackAPIEngine(t, &fakeStackAPIEngine{}, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")

	create := func(body string) serverDTO {
		t.Helper()
		resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers", csrf, body)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create status=%d: %s", resp.StatusCode, raw)
		}
		var out serverDTO
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal create: %v: %s", err, raw)
		}
		return out
	}
	get := func(id string) serverDTO {
		t.Helper()
		resp, _ := clientHTTP.Get(srv.URL + "/api/servers/" + id)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var out serverDTO
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal get: %v: %s", err, raw)
		}
		return out
	}
	put := func(id, body string) serverDTO {
		t.Helper()
		resp := doJSON(t, clientHTTP, http.MethodPut, srv.URL+"/api/servers/"+id, csrf, body)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("update status=%d: %s", resp.StatusCode, raw)
		}
		var out serverDTO
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal update: %v: %s", err, raw)
		}
		return out
	}

	created := create(`{"name":"stack-1","type":"stack","host":"127.0.0.1","port":22,"user":"deploy","credentialId":"` + credID + `","showInStackApi":true}`)
	if !created.ShowInStackAPI {
		t.Fatalf("created showInStackApi = false, want true")
	}
	if got := get(created.ID); !got.ShowInStackAPI {
		t.Fatalf("get showInStackApi = false, want true")
	}
	updated := put(created.ID, `{"showInStackApi":false}`)
	if updated.ShowInStackAPI {
		t.Fatalf("updated showInStackApi = true, want false")
	}
	if got := get(created.ID); got.ShowInStackAPI {
		t.Fatalf("persisted showInStackApi = true, want false")
	}

	// 非 stack 类型永远不保留该标记。
	container := create(`{"name":"docker-1","type":"container","host":"127.0.0.1","port":22,"user":"deploy","credentialId":"` + credID + `","showInStackApi":true}`)
	if container.ShowInStackAPI {
		t.Fatalf("container showInStackApi should be false")
	}
	switched := put(created.ID, `{"type":"container","showInStackApi":true}`)
	if switched.ShowInStackAPI {
		t.Fatalf("non-stack server showInStackApi should be forced false")
	}
}
