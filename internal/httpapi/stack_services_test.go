package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/huangchengsir/pipewright/internal/auth"
	"github.com/huangchengsir/pipewright/internal/target"
	"github.com/huangchengsir/pipewright/internal/vault"
	"github.com/moby/moby/api/types/swarm"
)

type stackServiceUpload struct {
	path string
	body string
}

type stackServiceDialer struct {
	calls          [][]string
	stdinAddrs     []string
	uploads        []stackServiceUpload
	uploadPath     string
	uploadBody     string
	result         *target.ExecResult
	runFn          func(cmd []string) (*target.ExecResult, error)
	runWithStdinFn func(cmd []string, stdin string) (*target.ExecResult, error)
}

func (d *stackServiceDialer) Run(_ context.Context, _ string, _ target.SSHConfig, cmd []string) (*target.ExecResult, error) {
	d.calls = append(d.calls, append([]string(nil), cmd...))
	if d.runFn != nil {
		return d.runFn(cmd)
	}
	if d.result != nil {
		cp := *d.result
		return &cp, nil
	}
	return &target.ExecResult{ExitCode: 0}, nil
}

func (d *stackServiceDialer) RunStream(_ context.Context, _ string, _ target.SSHConfig, _ []string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

func (d *stackServiceDialer) RunInteractive(_ context.Context, _ string, _ target.SSHConfig, _ []string) (target.Session, error) {
	return nil, errors.New("not supported")
}

func (d *stackServiceDialer) RunWithStdin(_ context.Context, addr string, _ target.SSHConfig, cmd []string, stdin io.Reader) (*target.ExecResult, error) {
	d.calls = append(d.calls, append([]string(nil), cmd...))
	d.stdinAddrs = append(d.stdinAddrs, addr)
	raw, _ := io.ReadAll(stdin)
	d.uploadBody = string(raw)
	if len(cmd) > 0 {
		d.uploadPath = cmd[len(cmd)-1]
		d.uploads = append(d.uploads, stackServiceUpload{path: cmd[len(cmd)-1], body: d.uploadBody})
	}
	if d.runWithStdinFn != nil {
		return d.runWithStdinFn(cmd, d.uploadBody)
	}
	return &target.ExecResult{ExitCode: 0}, nil
}

func createStackServiceAPI(t *testing.T, client *http.Client, srvURL, csrf string, input map[string]any) (int, stackServiceRecord, []byte) {
	t.Helper()
	body, _ := json.Marshal(input)
	resp := doJSON(t, client, http.MethodPost, srvURL+"/api/stack-services", csrf, string(body))
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var out stackServiceRecord
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out, raw
}

func TestStackServicesCRUDAndValidation(t *testing.T) {
	withFakeStackAPIEngine(t, &fakeStackAPIEngine{}, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, &stackServiceDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	stackServerID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")
	containerServerID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "container")

	code, created, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name":          "comm-app",
		"purpose":       "订单服务",
		"template":      "services:\r\n  app:\r\n    user: <username>\r\n    replicas: {{  svc_replicas  }}\r\n",
		"serverId":      stackServerID,
		"scriptPackage": "stack-scripts.tar.gz",
		"deployScript":  "deploy.sh",
		"replicas":      "3",
	})
	if code != http.StatusCreated || created.ID == "" || created.Name != "comm-app" || created.Purpose != "订单服务" || created.ServerID != stackServerID ||
		created.ScriptPackage != "stack-scripts.tar.gz" || created.DeployScript != "deploy.sh" || created.Replicas != "3" ||
		!strings.Contains(created.Template, "<username>") {
		t.Fatalf("create stack service wrong: status=%d out=%+v raw=%s", code, created, raw)
	}

	resp, _ := clientHTTP.Get(srv.URL + "/api/stack-services")
	listRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d: %s", resp.StatusCode, listRaw)
	}
	var list struct {
		Items []stackServiceRecord `json:"items"`
	}
	_ = json.Unmarshal(listRaw, &list)
	if len(list.Items) != 1 || list.Items[0].ID != created.ID || list.Items[0].Template != created.Template || list.Items[0].Replicas != "3" || list.Items[0].Purpose != "订单服务" {
		t.Fatalf("list stack services wrong: %+v", list)
	}
	wantLF := "services:\n  app:\n    user: <username>\n    replicas: {{  svc_replicas  }}\n"
	if created.Template != wantLF || strings.Contains(created.Template, "\r") {
		t.Fatalf("template not normalized to LF: %q want %q", created.Template, wantLF)
	}

	// invalid deploy script / non-stack target.
	if code, _, _ := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "bad", "template": "x", "serverId": stackServerID, "scriptPackage": "a.tar", "deployScript": "run.sh",
	}); code != http.StatusBadRequest {
		t.Fatalf("invalid deploy script status = %d, want 400", code)
	}
	if code, _, _ := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "bad2", "template": "x", "serverId": containerServerID, "scriptPackage": "a.tar", "deployScript": "deploy.sh",
	}); code != http.StatusBadRequest {
		t.Fatalf("non-stack target status = %d, want 400", code)
	}
	if code, _, _ := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "../bad", "template": "x", "serverId": stackServerID, "scriptPackage": "a.tar", "deployScript": "deploy.sh",
	}); code != http.StatusBadRequest {
		t.Fatalf("invalid name status = %d, want 400", code)
	}

	updateBody, _ := json.Marshal(map[string]any{
		"name":          "comm-app",
		"purpose":       "核心订单",
		"template":      "services:\n  app:\n    image: reg/app:1\n    user: <username>\n",
		"serverId":      stackServerID,
		"scriptPackage": "stack-scripts-v2.tar.gz",
		"deployScript":  "start.sh/stop.sh",
		"replicas":      "2",
	})
	resp = doJSON(t, clientHTTP, http.MethodPut, srv.URL+"/api/stack-services/"+created.ID, csrf, string(updateBody))
	updRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var updated stackServiceRecord
	_ = json.Unmarshal(updRaw, &updated)
	if resp.StatusCode != http.StatusOK || updated.DeployScript != "start.sh/stop.sh" || updated.ScriptPackage != "stack-scripts-v2.tar.gz" || updated.Replicas != "2" || updated.ID != created.ID || updated.Purpose != "核心订单" {
		t.Fatalf("update stack service wrong: status=%d out=%+v raw=%s", resp.StatusCode, updated, updRaw)
	}

	resp = doJSON(t, clientHTTP, http.MethodDelete, srv.URL+"/api/stack-services/"+created.ID, csrf, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", resp.StatusCode)
	}
	resp, _ = clientHTTP.Get(srv.URL + "/api/stack-services")
	listRaw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	list.Items = nil
	_ = json.Unmarshal(listRaw, &list)
	if len(list.Items) != 0 {
		t.Fatalf("list after delete not empty: %+v", list)
	}
}

func TestStackServicesPushValidateDeployActions(t *testing.T) {
	withFakeStackAPIEngine(t, &fakeStackAPIEngine{}, "127.0.0.1:2375")
	dialer := &stackServiceDialer{}
	srv, clientHTTP, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	stackServerID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")
	code, rec, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name":          "comm-app",
		"template":      "services:\n  app:\n    user: <username>\n    replicas: {{  svc_replicas  }}",
		"serverId":      stackServerID,
		"scriptPackage": "scripts.tar.gz",
		"deployScript":  "deploy.sh",
		"replicas":      "4",
	})
	if code != http.StatusCreated {
		t.Fatalf("create service failed: %d %s", code, raw)
	}

	action := func(act string) (stackServiceDefActionDTO, []byte) {
		t.Helper()
		resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/stack-services/"+rec.ID+"/action", csrf, `{"action":"`+act+`"}`)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var out stackServiceDefActionDTO
		_ = json.Unmarshal(body, &out)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d: %s", act, resp.StatusCode, body)
		}
		return out, body
	}

	// push: template <username> replaced and uploaded to /home/<appUser>/stack/<stack name>/compose.yaml.
	out, raw := action("push")
	if !out.OK || out.Error != "" {
		t.Fatalf("push failed: %+v %s", out, raw)
	}
	wantPath := "/home/commuser/stack/comm/app/compose.yaml"
	if !strings.Contains(dialer.uploadBody, "cd /home/commuser/stack/comm/app\n") ||
		!strings.Contains(dialer.uploadBody, "> compose.yaml\n") ||
		!strings.Contains(dialer.uploadBody, "user: commuser") ||
		!strings.Contains(dialer.uploadBody, "replicas: 4") ||
		!strings.Contains(dialer.uploadBody, "chown commuser:commuser compose.yaml") {
		t.Fatalf("push script wrong: %q", dialer.uploadBody)
	}
	// validate: checks compose.yaml plus configured deploy/env scripts.
	dialer.calls = nil
	dialer.result = &target.ExecResult{ExitCode: 0}
	out, _ = action("validate")
	if !out.OK || out.Error != "" {
		t.Fatalf("validate existing failed: %+v", out)
	}
	wantValidate := [][]string{
		{"test", "-f", wantPath},
		{"test", "-f", "/home/commuser/bin/deploy.sh"},
		{"test", "-f", "/home/commuser/stack/comm/app/env.sh"},
	}
	if !reflect.DeepEqual(dialer.calls, wantValidate) {
		t.Fatalf("validate commands = %#v, want %#v", dialer.calls, wantValidate)
	}
	dialer.calls = nil
	dialer.result = &target.ExecResult{ExitCode: 1}
	out, _ = action("validate")
	if out.OK || !strings.Contains(out.Error, "文件不存在") {
		t.Fatalf("validate missing file wrong: %+v", out)
	}

	// deploy with deploy.sh -> deploy.sh start under sudo app user + cd.
	dialer.calls = nil
	dialer.result = &target.ExecResult{Stdout: "deployed", ExitCode: 0}
	out, _ = action("deploy")
	if !out.OK || out.Error != "" || out.Output != "deployed" {
		t.Fatalf("deploy deploy.sh wrong: %+v", out)
	}
	if len(dialer.calls) != 1 || len(dialer.calls[0]) != 3 || dialer.calls[0][0] != "sh" || dialer.calls[0][1] != "-c" {
		t.Fatalf("deploy command shape wrong: %#v", dialer.calls)
	}
	pipe := dialer.calls[0][2]
	for _, part := range []string{
		"cd /home/commuser/stack/comm/app || exit 1",
		"set -e",
		"bash /home/commuser/bin/deploy.sh start",
		"| sudo -n -i -u commuser -- sh -s",
	} {
		if !strings.Contains(pipe, part) {
			t.Fatalf("deploy.sh command missing %q: %s", part, pipe)
		}
	}

	// switch deploy script to start.sh/stop.sh -> executes start.sh.
	updateBody, _ := json.Marshal(map[string]any{
		"name":          "comm-app",
		"template":      "services:\n  app:\n    user: <username>\n    replicas: {{ svc_replicas }}\n",
		"serverId":      stackServerID,
		"scriptPackage": "scripts.tar.gz",
		"deployScript":  "start.sh/stop.sh",
		"replicas":      "4",
	})
	resp := doJSON(t, clientHTTP, http.MethodPut, srv.URL+"/api/stack-services/"+rec.ID, csrf, string(updateBody))
	resp.Body.Close()
	dialer.calls = nil
	dialer.result = &target.ExecResult{ExitCode: 0}
	out, _ = action("deploy")
	if !out.OK {
		t.Fatalf("deploy start.sh wrong: %+v", out)
	}
	if len(dialer.calls) != 1 || len(dialer.calls[0]) != 3 || !strings.Contains(dialer.calls[0][2], "bash /home/commuser/bin/start.sh") || strings.Contains(dialer.calls[0][2], "deploy.sh start") {
		t.Fatalf("deploy start.sh command wrong: %#v", dialer.calls)
	}

	// missing app user rejected before remote execution.
	noAppID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "")
	_, noAppRec, _ := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "comm-app", "template": "x", "serverId": noAppID, "scriptPackage": "a.tar", "deployScript": "deploy.sh", "replicas": "1",
	})
	dialer.calls = nil
	resp = doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/stack-services/"+noAppRec.ID+"/action", csrf, `{"action":"deploy"}`)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var noAppOut stackServiceDefActionDTO
	_ = json.Unmarshal(body, &noAppOut)
	if noAppOut.OK || !strings.Contains(noAppOut.Error, "应用用户") || len(dialer.calls) != 0 {
		t.Fatalf("missing app user should fail without exec: out=%+v calls=%#v", noAppOut, dialer.calls)
	}
}

func TestStackAPINodeLabelsAddRemove(t *testing.T) {
	fake := &fakeStackAPIEngine{
		nodes: []swarm.Node{
			{ID: "node-1", Meta: swarm.Meta{Version: swarm.Version{Index: 1}}, Spec: swarm.NodeSpec{Annotations: swarm.Annotations{Labels: map[string]string{"keep": "yes"}}}, Description: swarm.NodeDescription{Hostname: "node-1"}},
			{ID: "node-2", Meta: swarm.Meta{Version: swarm.Version{Index: 1}}, Spec: swarm.NodeSpec{Annotations: swarm.Annotations{Labels: map[string]string{"stack": "old"}}}, Description: swarm.NodeDescription{Hostname: "node-2"}},
			{ID: "node-3", Meta: swarm.Meta{Version: swarm.Version{Index: 1}}, Spec: swarm.NodeSpec{Annotations: swarm.Annotations{Labels: map[string]string{"keep": "yes", "stack": "comm-app"}}}, Description: swarm.NodeDescription{Hostname: "node-3"}},
		},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	serverID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")

	post := func(body string) stackNodeLabelDTO {
		t.Helper()
		resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+serverID+"/stack-api/node-labels", csrf, body)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("node-labels status = %d: %s", resp.StatusCode, raw)
		}
		var out stackNodeLabelDTO
		_ = json.Unmarshal(raw, &out)
		return out
	}

	out := post(`{"action":"add","stackName":"comm-app","nodeIds":["node-1","node-2","node-3"]}`)
	if !out.OK || out.Updated != 2 || out.Error != "" {
		t.Fatalf("add node labels should skip already-labeled node-3: %+v", out)
	}
	if len(fake.nodeUpdateCalls) != 2 {
		t.Fatalf("NodeUpdate calls = %d, want 2 (skip node-3)", len(fake.nodeUpdateCalls))
	}
	for id, want := range map[string]string{"node-1": "comm-app", "node-2": "comm-app", "node-3": "comm-app"} {
		var got string
		for _, n := range fake.nodes {
			if n.ID == id {
				got = n.Spec.Labels["stack"]
			}
		}
		if got != want {
			t.Fatalf("node %s stack label = %q, want %q", id, got, want)
		}
	}
	if fake.nodes[0].Spec.Labels["keep"] != "yes" {
		t.Fatalf("unrelated label lost: %+v", fake.nodes[0].Spec.Labels)
	}

	out = post(`{"action":"remove","stackName":"comm-app","nodeIds":["node-1","node-2","node-3"]}`)
	if !out.OK || out.Updated != 3 || out.Error != "" {
		t.Fatalf("remove node labels wrong: %+v", out)
	}
	if len(fake.nodeUpdateCalls) != 5 {
		t.Fatalf("NodeUpdate calls = %d, want 5", len(fake.nodeUpdateCalls))
	}
	for _, id := range []string{"node-1", "node-2", "node-3"} {
		for _, n := range fake.nodes {
			if n.ID == id {
				if _, exists := n.Spec.Labels["stack"]; exists {
					t.Fatalf("node %s stack label not removed: %+v", id, n.Spec.Labels)
				}
			}
		}
	}
	// 再执行一次 remove:所有节点都已无 stack 标签,不执行 label-rm,Updated=0。
	out = post(`{"action":"remove","stackName":"comm-app","nodeIds":["node-1","node-2","node-3"]}`)
	if !out.OK || out.Updated != 0 || out.Error != "" || len(fake.nodeUpdateCalls) != 5 {
		t.Fatalf("remove without labels should skip NodeUpdate: out=%+v updates=%d", out, len(fake.nodeUpdateCalls))
	}
	// invalid node id rejected before Engine API calls.
	badResp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers/"+serverID+"/stack-api/node-labels", csrf, `{"action":"add","stackName":"comm-app","nodeIds":["../bad"]}`)
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid node id status = %d, want 400", badResp.StatusCode)
	}
}

func TestStackServicesEmptyReplicasDefaultsToOne(t *testing.T) {
	withFakeStackAPIEngine(t, &fakeStackAPIEngine{}, "127.0.0.1:2375")
	dialer := &stackServiceDialer{}
	srv, clientHTTP, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	stackServerID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")
	code, rec, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name":          "comm-app",
		"template":      "services:/n  app:/n    replicas: {{ svc_replicas }}\n",
		"serverId":      stackServerID,
		"scriptPackage": "scripts.tar.gz",
		"deployScript":  "deploy.sh",
	})
	if code != http.StatusCreated || rec.Replicas != "1" {
		t.Fatalf("empty replicas should default to 1: code=%d rec=%+v raw=%s", code, rec, raw)
	}
	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/stack-services/"+rec.ID+"/action", csrf, `{"action":"push"}`)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var out stackServiceDefActionDTO
	_ = json.Unmarshal(body, &out)
	if !out.OK || !strings.Contains(dialer.uploadBody, "replicas: 1\n") || strings.Contains(dialer.uploadBody, "{{") {
		t.Fatalf("push with default replicas wrong: out=%+v body=%q raw=%s", out, dialer.uploadBody, body)
	}
}

func TestStackServicesPushChecksHomeAndCreatesDirectory(t *testing.T) {
	withFakeStackAPIEngine(t, &fakeStackAPIEngine{}, "127.0.0.1:2375")
	runPush := func(t *testing.T, runWithStdinFn func(cmd []string, stdin string) (*target.ExecResult, error)) (*stackServiceDefActionDTO, *stackServiceDialer) {
		t.Helper()
		dialer := &stackServiceDialer{runWithStdinFn: runWithStdinFn}
		srv, clientHTTP, csrf := setupServerAPI(t, dialer)
		credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
		serverID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")
		code, rec, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
			"name": "comm-app", "template": "services:/n  app:/n    user: <username>\n",
			"serverId": serverID, "scriptPackage": "deploy.sh", "deployScript": "deploy.sh",
			"replicas": "1", "scriptPaths": []string{"ops/deploy.sh"},
		})
		if code != http.StatusCreated {
			t.Fatalf("create service status=%d: %s", code, raw)
		}
		resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/stack-services/"+rec.ID+"/action", csrf, `{"action":"push"}`)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var out stackServiceDefActionDTO
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("unmarshal push: %v: %s", err, body)
		}
		return &out, dialer
	}

	t.Run("home missing", func(t *testing.T) {
		out, _ := runPush(t, func(_ []string, _ string) (*target.ExecResult, error) {
			return &target.ExecResult{ExitCode: 42, Stdout: stackAPIHomeMissingMarker + "\n"}, nil
		})
		if out.OK || !strings.Contains(out.Error, "目标服务器 typed-stack") ||
			!strings.Contains(out.Error, "应用用户 commuser 的主目录 /home/commuser 不存在") {
			t.Fatalf("home missing error wrong: %+v", out)
		}
	})

	t.Run("target dir missing creates and chowns", func(t *testing.T) {
		out, dialer := runPush(t, func(_ []string, _ string) (*target.ExecResult, error) {
			return &target.ExecResult{ExitCode: 0}, nil
		})
		if !out.OK || out.Error != "" {
			t.Fatalf("push failed: %+v", out)
		}
		script := dialer.uploadBody
		for _, want := range []string{
			"if [ ! -d /home/commuser/stack/comm/app ]; then",
			"mkdir -p /home/commuser/stack/comm/app",
			"chown commuser:commuser /home/commuser/stack /home/commuser/stack/comm /home/commuser/stack/comm/app",
			"if [ ! -d /home/commuser/bin ]; then",
			"mkdir -p /home/commuser/bin",
			"chown commuser:commuser /home/commuser/bin",
			"cd /home/commuser/stack/comm/app",
			"> compose.yaml",
			"chown commuser:commuser compose.yaml",
		} {
			if !strings.Contains(script, want) {
				t.Fatalf("push script missing %q: %s", want, script)
			}
		}
		if strings.Contains(script, "chown -R") {
			t.Fatalf("push script must not recursive-chown whole stack: %s", script)
		}
		if len(dialer.calls) != 1 || len(dialer.calls[0]) != 2 || dialer.calls[0][0] != "sh" || dialer.calls[0][1] != "-s" {
			t.Fatalf("push should use one SSH stdin command: %#v", dialer.calls)
		}
	})

	t.Run("target dir exists uploads directly", func(t *testing.T) {
		out, dialer := runPush(t, func(_ []string, _ string) (*target.ExecResult, error) {
			return &target.ExecResult{ExitCode: 0}, nil
		})
		if !out.OK || out.Error != "" {
			t.Fatalf("push failed: %+v", out)
		}
		if !strings.Contains(dialer.uploadBody, "if [ ! -d /home/commuser/stack/comm/app ]; then") ||
			!strings.Contains(dialer.uploadBody, "chown commuser:commuser compose.yaml") {
			t.Fatalf("existing dir push script wrong: %s", dialer.uploadBody)
		}
		if len(dialer.calls) != 1 {
			t.Fatalf("push should use one SSH stdin command: %#v", dialer.calls)
		}
	})
}

func TestStackServiceCopyNameAccepted(t *testing.T) {
	withFakeStackAPIEngine(t, &fakeStackAPIEngine{}, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, &stackServiceDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	serverID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")
	code, rec, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "comm-app副本", "template": "services: {}", "serverId": serverID,
		"scriptPackage": "deploy.sh", "deployScript": "deploy.sh", "replicas": "1",
		"scriptPaths": []string{"deploy.sh"},
	})
	if code != http.StatusCreated || rec.Name != "comm-app副本" {
		t.Fatalf("copy suffix stack name should be accepted: status=%d out=%+v raw=%s", code, rec, raw)
	}
}

func TestStackServicePushUploadsStartStopAndEnvScripts(t *testing.T) {
	repoURL := makeBareSourceRepo(t, map[string]string{
		"scripts/deploy.sh": "# deploy\n",
		"envs/prod.env":     "APP_ENV=prod\n",
	})
	withFakeStackAPIEngine(t, &fakeStackAPIEngine{}, "127.0.0.1:2375")
	dialer := &stackServiceDialer{}
	srv, clientHTTP, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	serverID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")
	repoBody, _ := json.Marshal(map[string]any{
		"name": "ops-repo", "repoUrl": repoURL, "credentialId": credID,
		"appUser": "commuser", "defaultBranch": "main",
	})
	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/deployment-repositories", csrf, string(repoBody))
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo status=%d: %s", resp.StatusCode, raw)
	}
	var repo deploymentRepoRecord
	_ = json.Unmarshal(raw, &repo)

	code, rec, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "comm-app", "template": "services:/n  app:/n    image: nginx:1\n",
		"serverId": serverID, "scriptPackage": "scripts/deploy.sh", "deployScript": "deploy.sh",
		"replicas": "1", "deployRepoId": repo.ID,
		"scriptPaths": []string{"scripts/deploy.sh"}, "envScriptPaths": []string{"envs/prod.env"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create stack service status=%d: %s", code, raw)
	}
	outResp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/stack-services/"+rec.ID+"/action", csrf, `{"action":"push"}`)
	outRaw, _ := io.ReadAll(outResp.Body)
	outResp.Body.Close()
	var out stackServiceDefActionDTO
	_ = json.Unmarshal(outRaw, &out)
	if !out.OK || out.Error != "" {
		t.Fatalf("push failed: %+v raw=%s", out, outRaw)
	}
	script := dialer.uploadBody
	for _, want := range []string{
		"if [ ! -d /home/commuser/bin ]; then",
		"mkdir -p /home/commuser/bin",
		"chown commuser:commuser /home/commuser/bin",
		"cd /home/commuser/stack/comm/app\n",
		"image: nginx:1",
		" > compose.yaml",
		"> prod.env",
		"chown commuser:commuser compose.yaml prod.env && chmod 755 prod.env",
		"cd /home/commuser/bin\n",
		"> deploy.sh",
		"chown commuser:commuser deploy.sh && chmod 755 deploy.sh",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("push script missing %q: %s", want, script)
		}
	}
	if !strings.Contains(out.Output, "/home/commuser/bin/deploy.sh") || strings.Contains(out.Output, "/home/commuser/stack/comm/app/deploy.sh") {
		t.Fatalf("push output should point scripts to /home/commuser/bin: %+v script=%s", out, script)
	}
	if len(dialer.uploads) != 1 {
		t.Fatalf("push should upload once as a single script, got %#v", dialer.uploads)
	}
	if len(dialer.calls) != 1 || len(dialer.calls[0]) != 2 || dialer.calls[0][0] != "sh" || dialer.calls[0][1] != "-s" {
		t.Fatalf("push should use one SSH stdin connection: %#v", dialer.calls)
	}
}

func TestStackServicePushUploadsStartStopPairIntoSharedBin(t *testing.T) {
	repoURL := makeBareSourceRepo(t, map[string]string{
		"scripts/start.sh": "#!/bin/bash\necho start\n",
		"scripts/stop.sh":  "#!/bin/bash\necho stop\n",
		"envs/env.sh":      "APP_ENV=prod\n",
	})
	withFakeStackAPIEngine(t, &fakeStackAPIEngine{}, "127.0.0.1:2375")
	dialer := &stackServiceDialer{}
	srv, clientHTTP, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	serverID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")
	repoBody, _ := json.Marshal(map[string]any{
		"name": "ops-repo", "repoUrl": repoURL, "credentialId": credID,
		"appUser": "commuser", "defaultBranch": "main",
	})
	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/deployment-repositories", csrf, string(repoBody))
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo status=%d: %s", resp.StatusCode, raw)
	}
	var repo deploymentRepoRecord
	_ = json.Unmarshal(raw, &repo)
	code, rec, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "comm-app", "template": "services:/n  app:/n    image: nginx:1\n",
		"serverId": serverID, "deployScript": "start.sh/stop.sh", "replicas": "1",
		"deployRepoId": repo.ID, "scriptPaths": []string{"scripts/start.sh", "scripts/stop.sh"},
		"envScriptPaths": []string{"envs/env.sh"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create stack service status=%d: %s", code, raw)
	}
	outResp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/stack-services/"+rec.ID+"/action", csrf, `{"action":"push"}`)
	outRaw, _ := io.ReadAll(outResp.Body)
	outResp.Body.Close()
	var out stackServiceDefActionDTO
	_ = json.Unmarshal(outRaw, &out)
	if !out.OK || out.Error != "" {
		t.Fatalf("push failed: %+v raw=%s", out, outRaw)
	}
	script := dialer.uploadBody
	for _, want := range []string{
		" > compose.yaml",
		" > env.sh",
		"chown commuser:commuser compose.yaml env.sh && chmod 755 env.sh",
		"cd /home/commuser/bin\n",
		" > start.sh",
		" > stop.sh",
		"chown commuser:commuser start.sh stop.sh && chmod 755 start.sh stop.sh",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("push script missing %q: %s", want, script)
		}
	}
	if !strings.Contains(out.Output, "/home/commuser/bin/start.sh") ||
		!strings.Contains(out.Output, "/home/commuser/bin/stop.sh") ||
		strings.Contains(out.Output, "/home/commuser/stack/comm/app/start.sh") ||
		strings.Contains(out.Output, "/home/commuser/stack/comm/app/stop.sh") {
		t.Fatalf("start/stop scripts should be pushed under /home/commuser/bin: out=%+v script=%s", out, script)
	}
}

func TestStackServicePushFansOutToAllHostsAndReplacesTags(t *testing.T) {
	withFakeStackAPIEngine(t, &fakeStackAPIEngine{}, "")
	dialer := &stackServiceDialer{}
	srv, clientHTTP, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")

	serverBody, _ := json.Marshal(map[string]any{
		"name": "multi-stack", "type": "stack",
		"host": "1.1.1.2", "hosts": []string{"1.1.1.1", "1.1.1.2", "1.1.1.3"},
		"port": 22, "user": "deploy", "appUser": "commuser", "credentialId": credID,
	})
	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/servers", csrf, string(serverBody))
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create multi-host server status=%d: %s", resp.StatusCode, raw)
	}
	var createdServer map[string]any
	_ = json.Unmarshal(raw, &createdServer)
	serverID, _ := createdServer["id"].(string)
	if serverID == "" {
		t.Fatalf("missing server id: %s", raw)
	}
	if hosts, ok := createdServer["hosts"].([]any); !ok || len(hosts) != 3 {
		t.Fatalf("created server hosts = %v, want 3 hosts: %s", createdServer["hosts"], raw)
	}

	code, rec, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "comm-app", "template": "services:\n  app:\n    image: nginx:${TAG}\n",
		"serverId": serverID, "deployScript": "deploy.sh", "replicas": "1",
		"tagMode": "manual", "tagValue": "a20261228-01",
	})
	if code != http.StatusCreated {
		t.Fatalf("create stack service status=%d: %s", code, raw)
	}
	resp = doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/stack-services/"+rec.ID+"/action", csrf, `{"action":"push"}`)
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	var out stackServiceDefActionDTO
	_ = json.Unmarshal(raw, &out)
	if !out.OK || out.Error != "" {
		t.Fatalf("multi-host push failed: %+v raw=%s", out, raw)
	}
	wantAddrs := []string{"1.1.1.2:22", "1.1.1.1:22", "1.1.1.3:22"}
	if !reflect.DeepEqual(dialer.stdinAddrs, wantAddrs) {
		t.Fatalf("push target addrs = %v, want %v", dialer.stdinAddrs, wantAddrs)
	}
	if len(dialer.uploads) != 3 {
		t.Fatalf("push uploads = %d, want 3", len(dialer.uploads))
	}
	for i, up := range dialer.uploads {
		if !strings.Contains(up.body, "awk -v name=") || !strings.Contains(up.body, "a20261228-01") || !strings.Contains(up.body, "> compose.yaml") {
			t.Fatalf("push script %d missing tag replacement or compose upload: %s", i, up.body)
		}
	}
	for _, host := range []string{"1.1.1.1", "1.1.1.2", "1.1.1.3"} {
		if !strings.Contains(out.Output, host) {
			t.Fatalf("push output missing host %s: %s", host, out.Output)
		}
	}
}

func TestStackServiceUpdateReplicasThenPushRendersUpdatedReplicas(t *testing.T) {
	dialer := &stackServiceDialer{}
	srv, clientHTTP, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	stackServerID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")
	code, rec, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name":          "comm-app",
		"template":      "services:/n  app:/n    replicas: {{ svc_replicas }}\n",
		"serverId":      stackServerID,
		"scriptPackage": "deploy.sh",
		"deployScript":  "deploy.sh",
		"replicas":      "1",
	})
	if code != http.StatusCreated {
		t.Fatalf("create status=%d: %s", code, raw)
	}
	updateBody, _ := json.Marshal(map[string]any{
		"name":          rec.Name,
		"template":      rec.Template,
		"serverId":      rec.ServerID,
		"scriptPackage": rec.ScriptPackage,
		"deployScript":  rec.DeployScript,
		"replicas":      "2",
	})
	resp := doJSON(t, clientHTTP, http.MethodPut, srv.URL+"/api/stack-services/"+rec.ID, csrf, string(updateBody))
	updateRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update status=%d: %s", resp.StatusCode, updateRaw)
	}
	var updated stackServiceRecord
	if err := json.Unmarshal(updateRaw, &updated); err != nil || updated.Replicas != "2" {
		t.Fatalf("update replicas not persisted: %v %s", err, updateRaw)
	}
	resp = doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/stack-services/"+rec.ID+"/action", csrf, `{"action":"push"}`)
	pushRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var out stackServiceDefActionDTO
	_ = json.Unmarshal(pushRaw, &out)
	if !out.OK || out.Error != "" {
		t.Fatalf("push after update failed: %+v %s", out, pushRaw)
	}
	if !strings.Contains(dialer.uploadBody, "replicas: 2") || strings.Contains(dialer.uploadBody, "replicas: 1") {
		t.Fatalf("push compose content did not render updated replicas: %q", dialer.uploadBody)
	}
}

func TestStackServiceCopyToOtherClusterCreatesNewRecordsAndSkipsSameNames(t *testing.T) {
	withFakeStackAPIEngine(t, &fakeStackAPIEngine{}, "")
	srv, clientHTTP, csrf := setupServerAPI(t, &stackServiceDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	sourceServerID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")
	targetServerID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")

	create := func(serverID, name, purpose string) stackServiceRecord {
		t.Helper()
		code, rec, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
			"name": name, "purpose": purpose,
			"template": "services:\n  app:\n    image: nginx:${TAG}\n    replicas: {{ svc_replicas }}\n",
			"serverId": serverID, "deployScript": "deploy.sh", "replicas": "2",
			"tagMode": "manual", "tagValue": "a20261228-01",
		})
		if code != http.StatusCreated {
			t.Fatalf("create stack service %s status=%d: %s", name, code, raw)
		}
		return rec
	}
	source1 := create(sourceServerID, "comm-app", "订单")
	source2 := create(sourceServerID, "new-app", "新服务")
	existing := create(targetServerID, "comm-app", "目标已有")

	copyReq, _ := json.Marshal(map[string]any{
		"sourceServerId": sourceServerID,
		"targetServerId": targetServerID,
		"ids":            []string{source1.ID, source2.ID},
	})
	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/stack-services/copy", csrf, string(copyReq))
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("copy status=%d: %s", resp.StatusCode, raw)
	}
	var copied stackServiceCopyDTO
	if err := json.Unmarshal(raw, &copied); err != nil {
		t.Fatalf("unmarshal copy: %v: %s", err, raw)
	}
	if copied.Created != 1 || !reflect.DeepEqual(copied.Skipped, []string{"comm-app"}) || len(copied.Items) != 1 {
		t.Fatalf("copy result wrong: %+v raw=%s", copied, raw)
	}
	newRec := copied.Items[0]
	if newRec.ID == "" || newRec.ID == source2.ID || newRec.ServerID != targetServerID || newRec.Name != "new-app" ||
		newRec.Purpose != "新服务" || newRec.Template != source2.Template || newRec.ScriptPackage != source2.ScriptPackage ||
		newRec.DeployScript != source2.DeployScript || newRec.Replicas != source2.Replicas ||
		newRec.TagMode != source2.TagMode || newRec.TagValue != source2.TagValue ||
		newRec.CreatedAt == "" || newRec.UpdatedAt == "" {
		t.Fatalf("copied record fields wrong: new=%+v source=%+v", newRec, source2)
	}
	if newRec.ID == existing.ID {
		t.Fatalf("copied record should have new id")
	}

	// 目标服务器已有同名服务时不再新增;本次源服务均已被忽略。
	resp = doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/stack-services/copy", csrf, string(copyReq))
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second copy status=%d: %s", resp.StatusCode, raw)
	}
	var second stackServiceCopyDTO
	_ = json.Unmarshal(raw, &second)
	if second.Created != 0 || len(second.Skipped) != 2 {
		t.Fatalf("second copy should skip duplicates: %+v", second)
	}

	resp, _ = clientHTTP.Get(srv.URL + "/api/stack-services")
	listRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var list struct {
		Items []stackServiceRecord `json:"items"`
	}
	_ = json.Unmarshal(listRaw, &list)
	if len(list.Items) != 4 {
		t.Fatalf("list after copy = %d, want 4 (2 source + 2 target): %s", len(list.Items), listRaw)
	}
}

func setupStackServiceAPIDB(t *testing.T, dialer target.SSHDialer) (*httptest.Server, *http.Client, string, *sql.DB) {
	t.Helper()
	st := testStoreAuth(t)
	authSvc := auth.NewService(st.DB, nil)
	if err := authSvc.Bootstrap("admin", "testpass"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	v := vault.New(st.DB, testMasterKey())
	tsvc := target.New(st.DB, v, dialer)
	srv := httptest.NewServer(New(testWebFSAuth(), authSvc, WithVault(v), WithServers(tsvc), WithStackAPICache(st.DB), WithStackServices(st.DB), WithDeploymentRepos(st.DB), WithSource(newInsecureSourceReader())))
	t.Cleanup(srv.Close)
	client := newTestClient(t)
	csrf := loginWithClient(t, client, srv.URL)
	return srv, client, csrf, st.DB
}

func TestStackServiceTagApplicationsAndDeployTagReplacement(t *testing.T) {
	withFakeStackAPIEngine(t, &fakeStackAPIEngine{}, "127.0.0.1:2375")
	dialer := &stackServiceDialer{}
	srv, clientHTTP, csrf, db := setupStackServiceAPIDB(t, dialer)
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	stackServerID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "buzi")

	stamp := "2026-01-01T00:00:00Z"
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %s: %v", q, err)
		}
	}
	exec(`INSERT INTO projects(id,name,repo_url,default_branch,credential_id,created_at,updated_at) VALUES('app-gvnr','gvnr','https://example.invalid/gvnr.git','main',?,?,?)`, credID, stamp, stamp)
	exec(`INSERT INTO projects(id,name,repo_url,default_branch,credential_id,created_at,updated_at) VALUES('app-other','other','https://example.invalid/other.git','main',?,?,?)`, credID, stamp, stamp)
	exec(`INSERT INTO projects(id,name,repo_url,default_branch,credential_id,created_at,updated_at) VALUES('app-out','outside','https://example.invalid/out.git','main',?,?,?)`, credID, stamp, stamp)
	exec(`INSERT INTO workspace_business_projects(id,name,revision) VALUES('bp-buzi','buzi',1)`)
	exec(`INSERT INTO workspace_business_projects(id,name,revision) VALUES('bp-other','someoneelse',1)`)
	exec(`INSERT INTO workspace_products(id,business_project_id,name,revision) VALUES('prod-gvnr','bp-buzi','核心产品',1)`)
	exec(`INSERT INTO workspace_applications(application_id,product_id) VALUES('app-gvnr','prod-gvnr')`)
	exec(`INSERT INTO workspace_applications(application_id,product_id,business_project_id) VALUES('app-other',NULL,'bp-buzi')`)
	exec(`INSERT INTO workspace_products(id,business_project_id,name,revision) VALUES('prod-other','bp-other','x',1)`)
	exec(`INSERT INTO workspace_applications(application_id,product_id) VALUES('app-out','prod-other')`)
	exec(`INSERT INTO pipeline_runs(id,project_id,status,created_at) VALUES('run-old','app-gvnr','success','2026-01-01T00:00:00Z')`)
	exec(`INSERT INTO pipeline_runs(id,project_id,status,created_at) VALUES('run-new','app-gvnr','success','2026-01-02T00:00:00Z')`)
	exec(`INSERT INTO run_artifacts(id,run_id,type,name,reference,size_bytes,metadata_json,created_at) VALUES('art-old','run-old','image','be','reg/buzi/gvnr/be:old',0,?,?)`, `{"registryChecked":true,"tag":"p20260101-01"}`, stamp)
	exec(`INSERT INTO run_artifacts(id,run_id,type,name,reference,size_bytes,metadata_json,created_at) VALUES('art-new','run-new','image','be','reg/buzi/gvnr/be:new',0,?,?)`, `{"registryChecked":true,"tag":"p20260102-09"}`, "2026-01-02T00:00:00Z")
	exec(`INSERT INTO run_artifacts(id,run_id,type,name,reference,size_bytes,metadata_json,created_at) VALUES('art-push','run-new','image','fe','reg/buzi/gvnr/fe:new',0,?,?)`, `{"pushed":true}`, "2026-01-02T00:00:01Z")

	resp, err := clientHTTP.Get(srv.URL + "/api/stack-services/tag-applications?serverId=" + stackServerID)
	if err != nil {
		t.Fatal(err)
	}
	listRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tag applications status=%d: %s", resp.StatusCode, listRaw)
	}
	var apps struct {
		Items []stackServiceTagApplicationDTO `json:"items"`
	}
	if err := json.Unmarshal(listRaw, &apps); err != nil {
		t.Fatal(err)
	}
	if len(apps.Items) != 2 || apps.Items[0].Label != "buzi-gvnr" || apps.Items[1].Label != "buzi-other" {
		t.Fatalf("tag applications = %+v, want only the matching business project apps", apps.Items)
	}

	// invalid manual tag rejected; invalid project app rejected.
	if code, _, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "comm-app", "template": "services:/n  app:/n    replicas: {{ svc_replicas }}\n", "serverId": stackServerID,
		"deployScript": "deploy.sh", "replicas": "1", "tagMode": "manual", "tagValue": "",
	}); code != http.StatusBadRequest || !strings.Contains(string(raw), "请输入标签") {
		t.Fatalf("empty manual tag status=%d: %s", code, raw)
	}
	if code, _, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "comm-app", "template": "services:/n  app:/n    replicas: {{ svc_replicas }}\n", "serverId": stackServerID,
		"deployScript": "deploy.sh", "replicas": "1", "tagMode": "manual", "tagValue": "bad-tag",
	}); code != http.StatusBadRequest {
		t.Fatalf("invalid manual tag status=%d: %s", code, raw)
	}
	if code, _, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "comm-app", "template": "services:\n  be:\n    image: reg:${TAG1}\n  fe:\n    image: reg2:${TAG2}\n    replicas: {{ svc_replicas }}\n", "serverId": stackServerID,
		"deployScript": "deploy.sh", "replicas": "1", "tagMode": "manual", "multiTag": true,
		"tagBindings": []map[string]any{{"name": "TAG1", "value": ""}, {"name": "TAG2", "value": "b20261228-02"}},
	}); code != http.StatusBadRequest || !strings.Contains(string(raw), "请输入标签 TAG1") {
		t.Fatalf("empty multi tag status=%d: %s", code, raw)
	}
	if code, _, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "comm-app", "template": "services:/n  app:/n    replicas: {{ svc_replicas }}\n", "serverId": stackServerID,
		"deployScript": "deploy.sh", "replicas": "1", "tagMode": "pipeline", "tagAppId": "app-out",
	}); code != http.StatusBadRequest {
		t.Fatalf("unmatched tag app status=%d: %s", code, raw)
	}

	// manual tag: deploy replaces TAG= in env.sh before deploy.sh start.
	code, rec, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "comm-app", "template": "services:/n  app:/n    replicas: {{ svc_replicas }}\n", "serverId": stackServerID,
		"deployScript": "deploy.sh", "replicas": "1", "tagMode": "manual", "tagValue": "a20261228-01",
	})
	if code != http.StatusCreated || rec.TagMode != "manual" || rec.TagValue != "a20261228-01" {
		t.Fatalf("create manual tag service wrong: status=%d out=%+v raw=%s", code, rec, raw)
	}
	dialer.calls = nil
	resp = doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/stack-services/"+rec.ID+"/action", csrf, `{"action":"deploy"}`)
	deployBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var out stackServiceDefActionDTO
	_ = json.Unmarshal(deployBody, &out)
	if !out.OK {
		t.Fatalf("manual deploy failed: %+v %s", out, deployBody)
	}
	pipe := dialer.calls[len(dialer.calls)-1][2]
	if !strings.Contains(pipe, "awk -v name=") || !strings.Contains(pipe, "TAG") || !strings.Contains(pipe, "a20261228-01") || !strings.Contains(pipe, `(export[[:space:]]+)?`) || !strings.Contains(pipe, "bash /home/buzi/bin/deploy.sh start") {
		t.Fatalf("manual deploy script missing TAG replacement: %s", pipe)
	}

	// pipeline tag: use check_image artifact tag from the app's latest run.
	updateBody, _ := json.Marshal(map[string]any{
		"name": "comm-app", "template": "services:/n  app:/n    replicas: {{ svc_replicas }}\n", "serverId": stackServerID,
		"deployScript": "deploy.sh", "replicas": "1", "tagMode": "pipeline", "tagAppId": "app-gvnr", "tagAppLabel": "stale",
	})
	resp = doJSON(t, clientHTTP, http.MethodPut, srv.URL+"/api/stack-services/"+rec.ID, csrf, string(updateBody))
	updRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var updated stackServiceRecord
	_ = json.Unmarshal(updRaw, &updated)
	if resp.StatusCode != http.StatusOK || updated.TagAppID != "app-gvnr" || updated.TagAppLabel != "buzi-gvnr" {
		t.Fatalf("update pipeline tag service wrong: status=%d out=%+v raw=%s", resp.StatusCode, updated, updRaw)
	}
	dialer.calls = nil
	resp = doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/stack-services/"+rec.ID+"/action", csrf, `{"action":"deploy"}`)
	pipelineBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	out = stackServiceDefActionDTO{}
	_ = json.Unmarshal(pipelineBody, &out)
	if !out.OK {
		t.Fatalf("pipeline deploy failed: %+v %s", out, pipelineBody)
	}
	pipe = dialer.calls[len(dialer.calls)-1][2]
	if !strings.Contains(pipe, "awk -v name=") || !strings.Contains(pipe, "p20260102-09") || strings.Contains(pipe, "p20260101-01") {
		t.Fatalf("pipeline deploy did not use latest check_image tag: %s", pipe)
	}

	// multi-service independent tags: manual values are persisted per variable in the record row.
	multiUpdate, _ := json.Marshal(map[string]any{
		"name": "comm-app", "template": "services:\n  be:\n    image: reg/buzi/gvnr/be:${TAG1}\n  fe:\n    image: reg/buzi/gvnr/fe:${TAG2}\n", "serverId": stackServerID,
		"deployScript": "deploy.sh", "replicas": "1", "tagMode": "manual", "multiTag": true,
		"tagBindings": []map[string]any{
			{"name": "TAG1", "value": "a20261229-01"},
			{"name": "TAG2", "value": "b20261229-02"},
		},
	})
	resp = doJSON(t, clientHTTP, http.MethodPut, srv.URL+"/api/stack-services/"+rec.ID, csrf, string(multiUpdate))
	multiRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var multiRec stackServiceRecord
	_ = json.Unmarshal(multiRaw, &multiRec)
	if resp.StatusCode != http.StatusOK || !multiRec.MultiTag || len(multiRec.TagBindings) != 2 ||
		multiRec.TagBindings[0].Name != "TAG1" || multiRec.TagBindings[0].Value != "a20261229-01" ||
		multiRec.TagBindings[1].Name != "TAG2" || multiRec.TagBindings[1].Value != "b20261229-02" {
		t.Fatalf("multi manual tag not persisted: status=%d out=%+v raw=%s", resp.StatusCode, multiRec, multiRaw)
	}
	dialer.calls = nil
	resp = doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/stack-services/"+rec.ID+"/action", csrf, `{"action":"deploy"}`)
	multiDeployRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	out = stackServiceDefActionDTO{}
	_ = json.Unmarshal(multiDeployRaw, &out)
	if !out.OK {
		t.Fatalf("multi manual deploy failed: %+v %s", out, multiDeployRaw)
	}
	pipe = dialer.calls[len(dialer.calls)-1][2]
	for _, want := range []string{"-v name=", "TAG1", "a20261229-01", "TAG2", "b20261229-02"} {
		if !strings.Contains(pipe, want) {
			t.Fatalf("multi manual deploy script missing %q: %s", want, pipe)
		}
	}

	// multi pipeline tags: each variable resolves from its own selected application's latest check_image tag.
	exec(`INSERT INTO pipeline_runs(id,project_id,status,created_at) VALUES('run-other','app-other','success','2026-01-03T00:00:00Z')`)
	exec(`INSERT INTO run_artifacts(id,run_id,type,name,reference,size_bytes,metadata_json,created_at) VALUES('art-other','run-other','image','be','reg/buzi/other/be:new',0,?,?)`, `{"registryChecked":true,"tag":"q20260103-03"}`, "2026-01-03T00:00:00Z")
	multiPipeline, _ := json.Marshal(map[string]any{
		"name": "comm-app", "template": "services:\n  be:\n    image: reg/buzi/gvnr/be:${TAG1}\n  fe:\n    image: reg/buzi/gvnr/fe:${TAG2}\n", "serverId": stackServerID,
		"deployScript": "deploy.sh", "replicas": "1", "tagMode": "pipeline", "multiTag": true,
		"tagBindings": []map[string]any{
			{"name": "TAG1", "appId": "app-gvnr", "appLabel": "stale"},
			{"name": "TAG2", "appId": "app-other", "appLabel": "stale"},
		},
	})
	resp = doJSON(t, clientHTTP, http.MethodPut, srv.URL+"/api/stack-services/"+rec.ID, csrf, string(multiPipeline))
	multiPipeRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	multiRec = stackServiceRecord{}
	_ = json.Unmarshal(multiPipeRaw, &multiRec)
	if resp.StatusCode != http.StatusOK || len(multiRec.TagBindings) != 2 ||
		multiRec.TagBindings[0].AppLabel != "buzi-gvnr" || multiRec.TagBindings[1].AppLabel != "buzi-other" {
		t.Fatalf("multi pipeline tag not canonicalized: status=%d out=%+v raw=%s", resp.StatusCode, multiRec, multiPipeRaw)
	}
	dialer.calls = nil
	resp = doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/stack-services/"+rec.ID+"/action", csrf, `{"action":"deploy"}`)
	multiPipeDeployRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	out = stackServiceDefActionDTO{}
	_ = json.Unmarshal(multiPipeDeployRaw, &out)
	if !out.OK {
		t.Fatalf("multi pipeline deploy failed: %+v %s", out, multiPipeDeployRaw)
	}
	pipe = dialer.calls[len(dialer.calls)-1][2]
	for _, want := range []string{"TAG1", "p20260102-09", "TAG2", "q20260103-03"} {
		if !strings.Contains(pipe, want) {
			t.Fatalf("multi pipeline deploy script missing %q: %s", want, pipe)
		}
	}
}

func TestStackServiceDeployRemovesExistingStackViaEngineBeforeStart(t *testing.T) {
	fake := &fakeStackAPIEngine{
		services: []swarm.Service{
			{ID: "svc-be", Spec: swarm.ServiceSpec{Annotations: swarm.Annotations{Name: "comm-app_be", Labels: map[string]string{"com.docker.stack.namespace": "comm-app"}}}},
			{ID: "svc-fe", Spec: swarm.ServiceSpec{Annotations: swarm.Annotations{Name: "comm-app_fe", Labels: map[string]string{"com.docker.stack.namespace": "comm-app"}}}},
			{ID: "svc-other", Spec: swarm.ServiceSpec{Annotations: swarm.Annotations{Name: "other_be", Labels: map[string]string{"com.docker.stack.namespace": "other"}}}},
		},
		tasks: []swarm.Task{{
			ID: "task-be-1", ServiceID: "svc-be", Slot: 1, NodeID: "node-1",
			DesiredState: swarm.TaskStateRunning,
			Status:       swarm.TaskStatus{State: swarm.TaskStateRunning},
			Spec:         swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "img:be"}},
		}},
		nodes: []swarm.Node{{ID: "node-1", Description: swarm.NodeDescription{Hostname: "node-a"}}},
	}
	withFakeStackAPIEngine(t, fake, "127.0.0.1:2375")
	dialer := &stackServiceDialer{}
	srv, clientHTTP, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	stackServerID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")
	code, rec, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "comm-app", "template": "services:/n  app:/n    replicas: {{ svc_replicas }}\n", "serverId": stackServerID,
		"deployScript": "deploy.sh", "replicas": "1",
	})
	if code != http.StatusCreated {
		t.Fatalf("create service failed: %d %s", code, raw)
	}
	dialer.calls = nil
	previewResp, err := clientHTTP.Get(srv.URL + "/api/stack-services/" + rec.ID + "/deploy-preview")
	if err != nil {
		t.Fatal(err)
	}
	previewRaw, _ := io.ReadAll(previewResp.Body)
	previewResp.Body.Close()
	if previewResp.StatusCode != http.StatusOK {
		t.Fatalf("deploy preview status=%d: %s", previewResp.StatusCode, previewRaw)
	}
	var preview stackServiceDeployPreviewDTO
	if err := json.Unmarshal(previewRaw, &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Error != "" || preview.StackName != "comm-app" || !reflect.DeepEqual(preview.Services, []string{"comm-app_be", "comm-app_fe"}) {
		t.Fatalf("deploy preview = %+v raw=%s", preview, previewRaw)
	}
	if len(preview.ServiceDetails) != 2 || preview.ServiceDetails[0].Name != "comm-app_be" {
		t.Fatalf("deploy preview service details = %+v raw=%s", preview.ServiceDetails, previewRaw)
	}
	if tasks := preview.ServiceDetails[0].Tasks; len(tasks) != 1 || tasks[0].ID != "task-be-1" || tasks[0].Name != "comm-app_be.1" || tasks[0].Node != "node-a" || tasks[0].Image != "img:be" || tasks[0].DesiredState != "Running" || tasks[0].CurrentState != "Running" {
		t.Fatalf("deploy preview service tasks = %+v raw=%s", tasks, previewRaw)
	}
	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/stack-services/"+rec.ID+"/action", csrf, `{"action":"deploy"}`)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var out stackServiceDefActionDTO
	_ = json.Unmarshal(body, &out)
	if !out.OK || !strings.Contains(out.Output, "已删除已存在的 Stack 服务") || !strings.Contains(out.Output, "comm-app_be") || !strings.Contains(out.Output, "comm-app_fe") {
		t.Fatalf("deploy did not remove existing stack: %+v %s", out, body)
	}
	if !reflect.DeepEqual(fake.removedServices, []string{"svc-be", "svc-fe"}) {
		t.Fatalf("removed services = %v, want comm-app services only", fake.removedServices)
	}
	if len(fake.services) != 1 || fake.services[0].ID != "svc-other" {
		t.Fatalf("unrelated stack service was modified: %+v", fake.services)
	}
	if len(dialer.calls) != 1 || !strings.Contains(dialer.calls[0][2], "bash /home/commuser/bin/deploy.sh start") {
		t.Fatalf("deploy.sh start not executed after stack removal: %#v", dialer.calls)
	}
}
