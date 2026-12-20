package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/huangchengsir/pipewright/internal/target"
)

func TestValidateStackServiceAction(t *testing.T) {
	cases := []struct {
		name string
		req  stackServiceActionRequest
		ok   bool
	}{
		{"restart valid", stackServiceActionRequest{Action: "restart", Service: "env4-comm-app_app-comm-app", StackName: "env4-comm-app", TaskID: "t5sn3ufeakn6", Node: "0-node-env4-022.foo.com"}, true},
		{"stop valid", stackServiceActionRequest{Action: "stop", Service: "env4-comm-app_app-comm-app", StackName: "env4-comm-app", Node: "0-node-env4-022.foo.com"}, true},
		{"invalid action", stackServiceActionRequest{Action: "remove", Service: "svc_app", StackName: "svc", TaskID: "t", Node: "node-1"}, false},
		{"empty service", stackServiceActionRequest{Action: "restart", StackName: "svc", TaskID: "t", Node: "node-1"}, false},
		{"flag service", stackServiceActionRequest{Action: "restart", Service: "-svc", StackName: "svc", TaskID: "t", Node: "node-1"}, false},
		{"shell service", stackServiceActionRequest{Action: "restart", Service: "svc;rm", StackName: "svc", TaskID: "t", Node: "node-1"}, false},
		{"space service", stackServiceActionRequest{Action: "restart", Service: " svc", StackName: "svc", TaskID: "t", Node: "node-1"}, false},
		{"missing task", stackServiceActionRequest{Action: "restart", Service: "svc_app", StackName: "svc", Node: "node-1"}, false},
		{"flag task", stackServiceActionRequest{Action: "restart", Service: "svc_app", StackName: "svc", TaskID: "--help", Node: "node-1"}, false},
		{"missing node", stackServiceActionRequest{Action: "stop", Service: "svc_app", StackName: "svc"}, false},
		{"missing node restart", stackServiceActionRequest{Action: "restart", Service: "svc_app", StackName: "svc", TaskID: "t"}, false},
		{"missing stack", stackServiceActionRequest{Action: "stop", Service: "svc_app", Node: "node-1"}, false},
		{"missing stack restart", stackServiceActionRequest{Action: "restart", Service: "svc_app", TaskID: "t", Node: "node-1"}, false},
		{"stack service mismatch", stackServiceActionRequest{Action: "stop", Service: "other_app", StackName: "svc", Node: "node-1"}, false},
		{"stack service mismatch restart", stackServiceActionRequest{Action: "restart", Service: "other_app", StackName: "svc", TaskID: "t", Node: "node-1"}, false},
		{"flag stack", stackServiceActionRequest{Action: "stop", Service: "svc_app", StackName: "-svc", Node: "node-1"}, false},
		{"shell node", stackServiceActionRequest{Action: "stop", Service: "svc_app", StackName: "svc", Node: "node;rm"}, false},
		{"flag node", stackServiceActionRequest{Action: "stop", Service: "svc_app", StackName: "svc", Node: "-node"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, _ := validateStackServiceAction(tc.req)
			if (status == 0) != tc.ok {
				t.Fatalf("validate status = %d, want ok=%v", status, tc.ok)
			}
		})
	}
}

func TestStackServiceActionRestart(t *testing.T) {
	oldInterval := stackShutdownPollInterval
	stackShutdownPollInterval = time.Millisecond
	defer func() { stackShutdownPollInterval = oldInterval }()

	var calls [][]string
	psCalls := 0
	dialer := cmdDialer{fn: func(cmd []string) (*target.ExecResult, error) {
		calls = append(calls, append([]string(nil), cmd...))
		switch {
		case len(cmd) >= 4 && cmd[0] == "docker" && cmd[1] == "node" && cmd[2] == "update" && cmd[3] == "--label-rm":
			return &target.ExecResult{Stdout: "Node updated", ExitCode: 0}, nil
		case len(cmd) >= 3 && cmd[0] == "docker" && cmd[1] == "service" && cmd[2] == "ps":
			psCalls++
			if psCalls == 1 {
				return &target.ExecResult{Stdout: "t5sn3ufeakn6\t0-node-env4-022.foo.com\tRunning\tRunning 8 hours ago\n", ExitCode: 0}, nil
			}
			return &target.ExecResult{Stdout: "t5sn3ufeakn6\t0-node-env4-022.foo.com\tShutdown\tShutdown 1 second ago\n", ExitCode: 0}, nil
		case len(cmd) >= 4 && cmd[0] == "docker" && cmd[1] == "node" && cmd[2] == "update" && cmd[3] == "--label-add":
			return &target.ExecResult{Stdout: "Node updated", ExitCode: 0}, nil
		}
		return &target.ExecResult{Stderr: "unexpected command", ExitCode: 1}, nil
	}}
	srv, client, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, client, srv.URL, csrf, "pw")
	id := createServerAPI(t, client, srv.URL, csrf, credID)

	resp := doJSON(t, client, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-services/action", csrf,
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
	if !out.OK || out.Error != "" || out.Action != "restart" || out.Service != "env4-comm-app_app-comm-app" {
		t.Fatalf("unexpected action result: %+v", out)
	}
	psCmd := []string{"docker", "service", "ps", "--format", `{{.ID}}\t{{.Node}}\t{{.DesiredState}}\t{{.CurrentState}}`, "env4-comm-app_app-comm-app"}
	want := [][]string{
		{"docker", "node", "update", "--label-rm", "env4-comm-app", "0-node-env4-022.foo.com"},
		psCmd,
		psCmd,
		{"docker", "node", "update", "--label-add", "stack=env4-comm-app", "0-node-env4-022.foo.com"},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("commands = %#v, want %#v", calls, want)
	}
	for _, cmd := range calls {
		joined := strings.Join(cmd, " ")
		if strings.Contains(joined, "--task-id") || strings.Contains(joined, "service update") {
			t.Fatalf("restart must not use unsupported service update --task-id: %q", joined)
		}
	}
}

func TestStackServiceActionStop(t *testing.T) {
	var calls [][]string
	dialer := cmdDialer{fn: func(cmd []string) (*target.ExecResult, error) {
		calls = append(calls, append([]string(nil), cmd...))
		switch {
		case len(cmd) >= 3 && cmd[0] == "docker" && cmd[1] == "node" && cmd[2] == "update":
			return &target.ExecResult{Stdout: "Node updated", ExitCode: 0}, nil
		case len(cmd) == 3 && cmd[0] == "ssh" && strings.HasPrefix(cmd[2], "docker ps "):
			return &target.ExecResult{Stdout: "env4-comm-app_app-comm-app.1\n", ExitCode: 0}, nil
		case len(cmd) == 3 && cmd[0] == "ssh" && strings.HasPrefix(cmd[2], "docker stop "):
			return &target.ExecResult{Stdout: "env4-comm-app_app-comm-app.1\n", ExitCode: 0}, nil
		}
		return &target.ExecResult{Stderr: "unexpected command", ExitCode: 1}, nil
	}}
	srv, client, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, client, srv.URL, csrf, "pw")
	id := createServerAPI(t, client, srv.URL, csrf, credID)

	resp := doJSON(t, client, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-services/action", csrf,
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
	if !out.OK || out.Error != "" || out.Action != "stop" || out.Service != "env4-comm-app_app-comm-app" {
		t.Fatalf("unexpected action result: %+v", out)
	}
	want := [][]string{
		{"docker", "node", "update", "--label-rm", "env4-comm-app", "0-node-env4-022.foo.com"},
		{"ssh", "0-node-env4-022.foo.com", "docker ps --format 'table {{.Names}}' | grep env4-comm-app"},
		{"ssh", "0-node-env4-022.foo.com", "docker stop env4-comm-app_app-comm-app.1"},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("commands = %#v, want %#v", calls, want)
	}
	for _, cmd := range calls {
		joined := strings.Join(cmd, " ")
		if strings.Contains(joined, "docker rm") {
			t.Fatalf("stop must not remove containers: %q", joined)
		}
	}
}

func TestStackServiceActionStopNoContainer(t *testing.T) {
	var calls [][]string
	dialer := cmdDialer{fn: func(cmd []string) (*target.ExecResult, error) {
		calls = append(calls, append([]string(nil), cmd...))
		if len(cmd) >= 3 && cmd[0] == "docker" && cmd[1] == "node" {
			return &target.ExecResult{Stdout: "Node updated", ExitCode: 0}, nil
		}
		// grep 无匹配 → exit 1、无 stdout。
		return &target.ExecResult{ExitCode: 1}, nil
	}}
	srv, client, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, client, srv.URL, csrf, "pw")
	id := createServerAPI(t, client, srv.URL, csrf, credID)

	resp := doJSON(t, client, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-services/action", csrf,
		`{"action":"stop","service":"env4-comm-app_app-comm-app","stackName":"env4-comm-app","node":"0-node-env4-022.foo.com"}`)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var out stackServiceActionDTO
	_ = json.Unmarshal(raw, &out)
	if out.OK || !strings.Contains(out.Error, "未在节点") {
		t.Fatalf("want ok=false + human error, got %+v", out)
	}
	if len(calls) != 2 {
		t.Fatalf("commands = %#v, want label update + list only", calls)
	}
}

func TestStackServiceActionRejectsInvalidInputBeforeExec(t *testing.T) {
	var calls int
	dialer := cmdDialer{fn: func(_ []string) (*target.ExecResult, error) {
		calls++
		return &target.ExecResult{ExitCode: 0}, nil
	}}
	srv, client, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, client, srv.URL, csrf, "pw")
	id := createServerAPI(t, client, srv.URL, csrf, credID)

	for _, body := range []string{
		`{"action":"restart","service":"env4-comm-app_app-comm-app","stackName":"env4-comm-app","taskId":"--help","node":"0-node-env4-022.foo.com"}`,
		`{"action":"restart","service":"env4-comm-app_app-comm-app","taskId":"t5sn3ufeakn6","node":"0-node-env4-022.foo.com"}`,
		`{"action":"restart","service":"env4-comm-app_app-comm-app","stackName":"env4-comm-app","taskId":"t5sn3ufeakn6"}`,
		`{"action":"stop","service":"env4-comm-app_app-comm-app","stackName":"env4-comm-app","node":"node;rm -rf /"}`,
		`{"action":"stop","service":"env4-comm-app_app-comm-app","stackName":"env4-comm-app","node":"-node"}`,
		`{"action":"stop","service":"env4-comm-app_app-comm-app","node":"node-1"}`,
		`{"action":"stop","service":"env4-comm-app_app-comm-app","stackName":"wrong-stack","node":"node-1"}`,
		`{"action":"remove","service":"env4-comm-app_app-comm-app","stackName":"env4-comm-app","taskId":"t5sn3ufeakn6","node":"node-1"}`,
	} {
		resp := doJSON(t, client, http.MethodPost, srv.URL+"/api/servers/"+id+"/stack-services/action", csrf, body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("body %s status = %d, want 400", body, resp.StatusCode)
		}
	}
	if calls != 0 {
		t.Fatalf("invalid requests executed %d commands", calls)
	}
}
