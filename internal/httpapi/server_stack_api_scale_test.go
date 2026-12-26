package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/swarm"
)

func scaleTestService(replicas uint64, maxReplicas uint64) swarm.Service {
	rep := replicas
	return swarm.Service{
		ID:   "svc-1",
		Meta: swarm.Meta{Version: swarm.Version{Index: 7}},
		Spec: swarm.ServiceSpec{
			Annotations: swarm.Annotations{
				Name:   "comm-app_app",
				Labels: map[string]string{"com.docker.stack.namespace": "comm-app"},
			},
			Mode: swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: &rep}},
			TaskTemplate: swarm.TaskSpec{
				ContainerSpec: &swarm.ContainerSpec{Image: "nginx:1"},
				Placement:     &swarm.Placement{MaxReplicas: maxReplicas},
			},
		},
		ServiceStatus: &swarm.ServiceStatus{RunningTasks: replicas, DesiredTasks: replicas},
	}
}

func scaleTestNode(id, hostname, role string, labels map[string]string) swarm.Node {
	return swarm.Node{
		ID:   id,
		Meta: swarm.Meta{Version: swarm.Version{Index: 1}},
		Description: swarm.NodeDescription{
			Hostname: hostname,
		},
		Status: swarm.NodeStatus{Addr: "10.0.0.1"},
		Spec: swarm.NodeSpec{
			Annotations: swarm.Annotations{Labels: labels},
			Role:        swarm.NodeRole(role),
		},
	}
}

func scaleTestTask(id string, slot int, nodeID, state string, createdAt time.Time) swarm.Task {
	return swarm.Task{
		ID:           id,
		Meta:         swarm.Meta{CreatedAt: createdAt},
		ServiceID:    "svc-1",
		Slot:         slot,
		NodeID:       nodeID,
		DesiredState: swarm.TaskStateRunning,
		Status: swarm.TaskStatus{
			State:     swarm.TaskState(state),
			Timestamp: createdAt,
		},
	}
}

func newScaleTestServer(t *testing.T, fake *fakeStackAPIEngine) (string, *http.Client, string, string) {
	t.Helper()
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	serverID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")
	return srv.URL, clientHTTP, csrf, serverID
}

func postScale(t *testing.T, baseURL string, clientHTTP *http.Client, csrf, serverID, body string) stackAPIScaleResultDTO {
	t.Helper()
	resp := doJSON(t, clientHTTP, http.MethodPost, baseURL+"/api/servers/"+serverID+"/stack-api/services/scale", csrf, body)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scale status = %d: %s", resp.StatusCode, raw)
	}
	var out stackAPIScaleResultDTO
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal scale response: %v: %s", err, raw)
	}
	return out
}

func TestStackAPIScaleInfoFromEngineAPI(t *testing.T) {
	now := time.Now()
	svc := scaleTestService(2, 1)
	fake := &fakeStackAPIEngine{
		services: []swarm.Service{svc},
		nodes: []swarm.Node{
			scaleTestNode("n1", "node-dev1", "worker", nil),
			scaleTestNode("n2", "node-dev2", "worker", map[string]string{"stack": "comm-app"}),
			scaleTestNode("n3", "node-dev3", "worker", nil),
			scaleTestNode("n4", "node-dev4", "worker", nil),
			scaleTestNode("mgr", "node-mgr", "manager", nil),
		},
		tasks: []swarm.Task{
			scaleTestTask("t1", 1, "n1", "running", now),
			// Same slot older history task on n2 must not make n2 red/green.
			scaleTestTask("t-old", 1, "n2", "running", now.Add(-time.Hour)),
			scaleTestTask("t2", 2, "n4", "failed", now),
			// Task on manager node must be ignored for node colors (also not worker).
			scaleTestTask("t3", 3, "mgr", "running", now),
		},
	}
	baseURL, clientHTTP, _, serverID := newScaleTestServer(t, fake)
	inspectsBefore := fake.nodeInspectCalls
	listsBefore := len(fake.serviceListOptions)

	resp, err := clientHTTP.Get(baseURL + "/api/servers/" + serverID + "/stack-api/services/scale-info?stackName=" + url.QueryEscape("comm-app"))
	if err != nil {
		t.Fatalf("GET scale-info: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scale-info status = %d: %s", resp.StatusCode, raw)
	}
	var out stackAPIScaleInfoDTO
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if out.Error != "" || out.ServiceID != "svc-1" || out.StackName != "comm-app" {
		t.Fatalf("unexpected scale-info identity: %+v", out)
	}
	if out.CurrentReplicas != 2 || out.Running != 2 || out.Desired != 2 || out.MaxPerNode != 1 {
		t.Fatalf("unexpected scale counts: %+v", out)
	}
	if out.Service.ID != "svc-1" || out.Service.Name != "comm-app_app" || out.Service.Mode != "replicated" || out.Service.Replicas != "2/2 (max 1 per node)" || out.Service.Image != "nginx:1" {
		t.Fatalf("unexpected service DTO: %+v", out.Service)
	}
	seenHistory := false
	for _, task := range out.Service.Tasks {
		if strings.HasPrefix(strings.TrimSpace(task.Name), `\_`) {
			seenHistory = true
		}
	}
	if len(out.Service.Tasks) != 4 || !seenHistory {
		t.Fatalf("expected all tasks including history prefix, got %+v", out.Service.Tasks)
	}
	if len(out.Nodes) != 4 {
		t.Fatalf("worker nodes = %d, want 4 (manager excluded): %+v", len(out.Nodes), out.Nodes)
	}
	wantHosts := []string{"node-dev1", "node-dev2", "node-dev3", "node-dev4"}
	for i, node := range out.Nodes {
		if node.Hostname != wantHosts[i] || node.Role != "worker" {
			t.Fatalf("node[%d] = %+v, want host %s", i, node, wantHosts[i])
		}
	}
	if fake.nodeInspectCalls != inspectsBefore {
		t.Fatalf("scale-info must not call NodeInspect: calls %d -> %d", inspectsBefore, fake.nodeInspectCalls)
	}
	if len(fake.serviceListOptions) != listsBefore+1 || !fake.serviceListOptions[listsBefore].Status {
		t.Fatalf("ServiceList calls = %+v, want 1 with Status:true", fake.serviceListOptions)
	}
}

func TestStackAPIScaleRulesAndExecution(t *testing.T) {
	t.Run("no change", func(t *testing.T) {
		fake := &fakeStackAPIEngine{services: []swarm.Service{scaleTestService(1, 1)}, nodes: []swarm.Node{scaleTestNode("n1", "node-dev1", "worker", map[string]string{"stack": "comm-app"})}}
		baseURL, clientHTTP, csrf, serverID := newScaleTestServer(t, fake)
		out := postScale(t, baseURL, clientHTTP, csrf, serverID, `{"serviceId":"svc-1","stackName":"comm-app","targetReplicas":1,"addNodeIds":[],"removeNodeIds":[]}`)
		if out.OK || out.Error != "无变化，无需执行扩缩容动作" || len(fake.nodeUpdateCalls) != 0 || len(fake.serviceUpdateCalls) != 0 {
			t.Fatalf("no change out=%+v nodeUpdates=%d serviceUpdates=%d", out, len(fake.nodeUpdateCalls), len(fake.serviceUpdateCalls))
		}
	})

	t.Run("increase without nodes", func(t *testing.T) {
		fake := &fakeStackAPIEngine{services: []swarm.Service{scaleTestService(1, 1)}, nodes: []swarm.Node{scaleTestNode("n1", "node-dev1", "worker", nil)}}
		baseURL, clientHTTP, csrf, serverID := newScaleTestServer(t, fake)
		out := postScale(t, baseURL, clientHTTP, csrf, serverID, `{"serviceId":"svc-1","stackName":"comm-app","targetReplicas":2}`)
		if out.OK || out.Error != "增加了设定副本数，但未指定增加的节点" || len(fake.nodeUpdateCalls) != 0 || len(fake.serviceUpdateCalls) != 0 {
			t.Fatalf("increase without nodes out=%+v", out)
		}
	})

	t.Run("decrease without nodes", func(t *testing.T) {
		fake := &fakeStackAPIEngine{services: []swarm.Service{scaleTestService(2, 1)}, nodes: []swarm.Node{scaleTestNode("n1", "node-dev1", "worker", nil)}}
		baseURL, clientHTTP, csrf, serverID := newScaleTestServer(t, fake)
		out := postScale(t, baseURL, clientHTTP, csrf, serverID, `{"serviceId":"svc-1","stackName":"comm-app","targetReplicas":1}`)
		if out.OK || out.Error != "减少了设定副本数，但未指定减少的节点" || len(fake.nodeUpdateCalls) != 0 || len(fake.serviceUpdateCalls) != 0 {
			t.Fatalf("decrease without nodes out=%+v", out)
		}
	})

	t.Run("over capacity", func(t *testing.T) {
		fake := &fakeStackAPIEngine{
			services: []swarm.Service{scaleTestService(2, 1)},
			nodes: []swarm.Node{
				scaleTestNode("n1", "node-dev1", "worker", map[string]string{"stack": "comm-app"}),
				scaleTestNode("n2", "node-dev2", "worker", map[string]string{"stack": "comm-app"}),
				scaleTestNode("n3", "node-dev3", "worker", nil),
			},
		}
		baseURL, clientHTTP, csrf, serverID := newScaleTestServer(t, fake)
		out := postScale(t, baseURL, clientHTTP, csrf, serverID, `{"serviceId":"svc-1","stackName":"comm-app","targetReplicas":2,"addNodeIds":["n3"]}`)
		if out.OK || out.Error != "扩容数量超过设定" || len(fake.nodeUpdateCalls) != 0 || len(fake.serviceUpdateCalls) != 0 {
			t.Fatalf("over capacity out=%+v", out)
		}
	})

	t.Run("adjust nodes only without service update", func(t *testing.T) {
		now := time.Now()
		fake := &fakeStackAPIEngine{
			services: []swarm.Service{scaleTestService(2, 1)},
			nodes: []swarm.Node{
				scaleTestNode("n1", "node-dev1", "worker", map[string]string{"stack": "comm-app"}),
				scaleTestNode("n2", "node-dev2", "worker", map[string]string{"stack": "comm-app"}),
				scaleTestNode("n3", "node-dev3", "worker", nil),
			},
			tasks: []swarm.Task{
				scaleTestTask("t1", 1, "n1", "running", now),
				scaleTestTask("t2", 2, "n2", "running", now),
			},
		}
		baseURL, clientHTTP, csrf, serverID := newScaleTestServer(t, fake)
		out := postScale(t, baseURL, clientHTTP, csrf, serverID, `{"serviceId":"svc-1","stackName":"comm-app","targetReplicas":2,"addNodeIds":["n3"],"removeNodeIds":["n2"]}`)
		if !out.OK || out.Error != "" || len(out.AddedNodeIDs) != 1 || out.AddedNodeIDs[0] != "n3" || len(out.RemovedNodeIDs) != 1 || out.RemovedNodeIDs[0] != "n2" {
			t.Fatalf("adjust nodes out=%+v", out)
		}
		if len(fake.nodeUpdateCalls) != 2 {
			t.Fatalf("NodeUpdate calls = %d, want 2", len(fake.nodeUpdateCalls))
		}
		if len(fake.serviceInspectCalls) != 0 || len(fake.serviceUpdateCalls) != 0 {
			t.Fatalf("replicas unchanged must not call ServiceInspect/ServiceUpdate: inspect=%v update=%d", fake.serviceInspectCalls, len(fake.serviceUpdateCalls))
		}
		labelsByID := map[string]map[string]string{}
		for _, node := range fake.nodes {
			labelsByID[node.ID] = node.Spec.Labels
		}
		if labelsByID["n3"]["stack"] != "comm-app" {
			t.Fatalf("n3 stack label = %q, want comm-app", labelsByID["n3"]["stack"])
		}
		if _, exists := labelsByID["n2"]["stack"]; exists {
			t.Fatalf("n2 stack label should be removed: %+v", labelsByID["n2"])
		}
		if labelsByID["n1"]["stack"] != "comm-app" {
			t.Fatalf("n1 stack label changed: %+v", labelsByID["n1"])
		}
	})

	t.Run("temporary shrink allowed with existing labels", func(t *testing.T) {
		fake := &fakeStackAPIEngine{
			services: []swarm.Service{scaleTestService(3, 1)},
			nodes: []swarm.Node{
				scaleTestNode("n1", "node-dev1", "worker", map[string]string{"stack": "comm-app"}),
				scaleTestNode("n2", "node-dev2", "worker", map[string]string{"stack": "comm-app"}),
				scaleTestNode("n3", "node-dev3", "worker", nil),
			},
		}
		baseURL, clientHTTP, csrf, serverID := newScaleTestServer(t, fake)
		out := postScale(t, baseURL, clientHTTP, csrf, serverID, `{"serviceId":"svc-1","stackName":"comm-app","targetReplicas":3,"removeNodeIds":["n2"]}`)
		if !out.OK || out.Error != "" || len(fake.serviceUpdateCalls) != 0 {
			t.Fatalf("temporary shrink out=%+v serviceUpdates=%d", out, len(fake.serviceUpdateCalls))
		}
		if len(fake.nodeUpdateCalls) != 1 {
			t.Fatalf("NodeUpdate calls = %d, want 1", len(fake.nodeUpdateCalls))
		}
	})

	t.Run("scale up labels then service update", func(t *testing.T) {
		now := time.Now()
		fake := &fakeStackAPIEngine{
			services: []swarm.Service{scaleTestService(1, 1)},
			nodes: []swarm.Node{
				scaleTestNode("n1", "node-dev1", "worker", map[string]string{"stack": "comm-app"}),
				scaleTestNode("n2", "node-dev2", "worker", nil),
			},
			tasks: []swarm.Task{scaleTestTask("t1", 1, "n1", "running", now)},
		}
		baseURL, clientHTTP, csrf, serverID := newScaleTestServer(t, fake)
		out := postScale(t, baseURL, clientHTTP, csrf, serverID, `{"serviceId":"svc-1","stackName":"comm-app","targetReplicas":2,"addNodeIds":["n2"]}`)
		if !out.OK || out.Error != "" || len(fake.nodeUpdateCalls) != 1 || len(fake.serviceInspectCalls) != 1 || len(fake.serviceUpdateCalls) != 1 {
			t.Fatalf("scale up out=%+v nodeUpdates=%d inspect=%v updates=%d", out, len(fake.nodeUpdateCalls), fake.serviceInspectCalls, len(fake.serviceUpdateCalls))
		}
		update := fake.serviceUpdateCalls[0]
		if update.Version.Index != 7 || update.Spec.Mode.Replicated == nil || update.Spec.Mode.Replicated.Replicas == nil || *update.Spec.Mode.Replicated.Replicas != 2 {
			t.Fatalf("ServiceUpdate options wrong: %+v", update)
		}
		if fake.services[0].Spec.Mode.Replicated.Replicas == nil || *fake.services[0].Spec.Mode.Replicated.Replicas != 2 {
			t.Fatalf("fake service replicas not updated: %+v", fake.services[0].Spec.Mode.Replicated)
		}
		if fake.nodes[1].Spec.Labels["stack"] != "comm-app" {
			t.Fatalf("n2 label not added before service update: %+v", fake.nodes[1].Spec.Labels)
		}
	})

	t.Run("cross stack label conflict rejected", func(t *testing.T) {
		fake := &fakeStackAPIEngine{
			services: []swarm.Service{scaleTestService(1, 1)},
			nodes: []swarm.Node{
				scaleTestNode("n1", "node-dev1", "worker", map[string]string{"stack": "other-app"}),
			},
		}
		baseURL, clientHTTP, csrf, serverID := newScaleTestServer(t, fake)
		out := postScale(t, baseURL, clientHTTP, csrf, serverID, `{"serviceId":"svc-1","stackName":"comm-app","targetReplicas":1,"addNodeIds":["n1"]}`)
		if out.OK || !strings.Contains(out.Error, "已属于其他 Stack other-app") || len(fake.nodeUpdateCalls) != 0 {
			t.Fatalf("cross stack conflict out=%+v updates=%d", out, len(fake.nodeUpdateCalls))
		}
	})

	t.Run("manager node rejected", func(t *testing.T) {
		fake := &fakeStackAPIEngine{
			services: []swarm.Service{scaleTestService(1, 1)},
			nodes:    []swarm.Node{scaleTestNode("mgr", "node-mgr", "manager", nil)},
		}
		baseURL, clientHTTP, csrf, serverID := newScaleTestServer(t, fake)
		out := postScale(t, baseURL, clientHTTP, csrf, serverID, `{"serviceId":"svc-1","stackName":"comm-app","targetReplicas":1,"addNodeIds":["mgr"]}`)
		if out.OK || !strings.Contains(out.Error, "worker") || len(fake.nodeUpdateCalls) != 0 {
			t.Fatalf("manager node out=%+v", out)
		}
	})

	t.Run("max replicas not one rejected", func(t *testing.T) {
		fake := &fakeStackAPIEngine{
			services: []swarm.Service{scaleTestService(1, 2)},
			nodes:    []swarm.Node{scaleTestNode("n1", "node-dev1", "worker", nil)},
		}
		baseURL, clientHTTP, csrf, serverID := newScaleTestServer(t, fake)
		out := postScale(t, baseURL, clientHTTP, csrf, serverID, `{"serviceId":"svc-1","stackName":"comm-app","targetReplicas":1,"addNodeIds":["n1"]}`)
		if out.OK || !strings.Contains(out.Error, "MaxReplicas=1") || len(fake.nodeUpdateCalls) != 0 || len(fake.serviceUpdateCalls) != 0 {
			t.Fatalf("max replicas != 1 out=%+v", out)
		}
	})
}
