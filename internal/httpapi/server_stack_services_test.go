package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/huangchengsir/pipewright/internal/target"
)

func TestParseDockerServices(t *testing.T) {
	out := "rdbi7gl61jp3\tcomm-app_app\treplicated\t1/1 (max 1 per node)\tsit.foo.com/plat/comm/app:d20261218-01\t\n" +
		"see3hn942vy0\tdev2-dept-app_app-dept-app\treplicated\t0/1 (max 1 per node)\tfoo.com/plat/dept/app-dept-app:dev2_20261214_1653\t8080:80\n" +
		"\n" +
		"\t\t\t\t\t\n"
	got := parseDockerServices(out)
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2: %+v", len(got), got)
	}
	if got[0].ID != "rdbi7gl61jp3" || got[0].Name != "comm-app_app" || got[0].Mode != "replicated" ||
		got[0].Replicas != "1/1 (max 1 per node)" || got[0].Image != "sit.foo.com/plat/comm/app:d20261218-01" || got[0].Ports != "" {
		t.Fatalf("first service wrong: %+v", got[0])
	}
	if got[1].ID != "see3hn942vy0" || got[1].Replicas != "0/1 (max 1 per node)" || got[1].Ports != "8080:80" {
		t.Fatalf("second service wrong: %+v", got[1])
	}
}

func TestParseDockerStackNamesAndAssign(t *testing.T) {
	out := "NAME                SERVICES\ncomm-app            1\ncomm-app2           2\ncomm                1\n\n"
	names := parseDockerStackNames(out)
	if len(names) != 3 || names[0] != "comm-app" || names[1] != "comm-app2" || names[2] != "comm" {
		t.Fatalf("stack names = %#v", names)
	}
	services := []dockerServiceDTO{
		{Name: "comm-app_app"},
		{Name: "comm-app_web"},
		{Name: "comm-app2_worker"},
		{Name: "comm_service"},
		{Name: "standalone"},
	}
	assignStackNames(services, names)
	want := []string{"comm-app", "comm-app", "comm-app2", "comm", ""}
	for i, w := range want {
		if services[i].StackName != w {
			t.Fatalf("service %s stackName = %q, want %q", services[i].Name, services[i].StackName, w)
		}
	}
}

func TestParseDockerServiceTasks(t *testing.T) {
	out := "t5sn3ufeakn6\tenv4-comm-app_app-comm-app.1\tfoo.com/buiz/comm/app-comm-app:d20260911-01\t0-newcore-env4-022.foo.com\tRunning\tRunning 8 hours ago\t\t\n" +
		"tth7ix7mjaly\t\\_ env4-comm-app_app-comm-app.1\tfoo.com/buiz/comm/app-comm-app:d20260911-01\t0-newcore-env05-002.foo.com\tShutdown\tShutdown 8 hours ago\t\t\n" +
		"\n" +
		"\t\t\t\t\t\t\t\n"
	got := parseDockerServiceTasks(out)
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2: %+v", len(got), got)
	}
	if got[0].ID != "t5sn3ufeakn6" || got[0].Name != "env4-comm-app_app-comm-app.1" ||
		got[0].Image != "foo.com/buiz/comm/app-comm-app:d20260911-01" || got[0].Node != "0-newcore-env4-022.foo.com" ||
		got[0].DesiredState != "Running" || got[0].CurrentState != "Running 8 hours ago" || got[0].Error != "" || got[0].Ports != "" {
		t.Fatalf("first task wrong: %+v", got[0])
	}
	if got[1].Name != `\_ env4-comm-app_app-comm-app.1` || got[1].DesiredState != "Shutdown" || got[1].CurrentState != "Shutdown 8 hours ago" {
		t.Fatalf("second task wrong: %+v", got[1])
	}
}

func TestServerStackServices_DockerServiceLS(t *testing.T) {
	var taskStackArg string
	dialer := cmdDialer{fn: func(cmd []string) (*target.ExecResult, error) {
		if len(cmd) >= 3 && cmd[0] == "docker" && cmd[1] == "service" && cmd[2] == "ls" {
			return &target.ExecResult{Stdout: "yeuaxcwvn6ud\tenv4-comm-app_app-comm-app\treplicated\t4/4 (max 1 per node)\tfoo.com/buiz/comm/app-comm-app:release_091120261219_1609\t\n", ExitCode: 0}, nil
		}
		if len(cmd) >= 3 && cmd[0] == "docker" && cmd[1] == "stack" && cmd[2] == "ls" {
			return &target.ExecResult{Stdout: "NAME                    SERVICES\nenv4-comm-app           1\n", ExitCode: 0}, nil
		}
		if len(cmd) >= 4 && cmd[0] == "docker" && cmd[1] == "service" && cmd[2] == "ps" {
			taskStackArg = cmd[len(cmd)-1]
			return &target.ExecResult{Stdout: "t5sn3ufeakn6\tenv4-comm-app_app-comm-app.1\tfoo.com/buiz/comm/app-comm-app:release_091120261219_1609\t0-node-env4-022.foo.com\tRunning\tRunning 8 hours ago\t\t\n", ExitCode: 0}, nil
		}
		return &target.ExecResult{Stderr: "unexpected command", ExitCode: 1}, nil
	}}
	srv, client, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, client, srv.URL, csrf, "pw")
	id := createServerAPI(t, client, srv.URL, csrf, credID)

	resp, err := client.Get(srv.URL + "/api/servers/" + id + "/stack-services")
	if err != nil {
		t.Fatalf("GET stack-services: %v", err)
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
	if !out.Reachable || out.Runtime != "docker" || out.Error != "" || len(out.Services) != 1 {
		t.Fatalf("unexpected response: %+v", out)
	}
	if out.Services[0].Name != "env4-comm-app_app-comm-app" || out.Services[0].Replicas != "4/4 (max 1 per node)" {
		t.Fatalf("service wrong: %+v", out.Services[0])
	}
	if out.Services[0].StackName != "env4-comm-app" {
		t.Fatalf("stackName = %q, want env4-comm-app", out.Services[0].StackName)
	}
	if taskStackArg != "env4-comm-app_app-comm-app" {
		t.Fatalf("docker service ps service arg = %q, want env4-comm-app_app-comm-app", taskStackArg)
	}
	if out.Services[0].TasksError != "" || len(out.Services[0].Tasks) != 1 {
		t.Fatalf("tasks not prefetched: %+v", out.Services[0])
	}
	task := out.Services[0].Tasks[0]
	if task.ID != "t5sn3ufeakn6" || task.Node != "0-node-env4-022.foo.com" || task.DesiredState != "Running" || task.CurrentState != "Running 8 hours ago" {
		t.Fatalf("task wrong: %+v", task)
	}
}

func TestServerStackServices_TaskFailureKeepsServiceList(t *testing.T) {
	dialer := cmdDialer{fn: func(cmd []string) (*target.ExecResult, error) {
		if len(cmd) >= 3 && cmd[0] == "docker" && cmd[1] == "service" && cmd[2] == "ls" {
			return &target.ExecResult{Stdout: "yeuaxcwvn6ud\tenv4-comm-app_app-comm-app\treplicated\t4/4\timg:1\t\n", ExitCode: 0}, nil
		}
		if len(cmd) >= 3 && cmd[0] == "docker" && cmd[1] == "stack" && cmd[2] == "ls" {
			return &target.ExecResult{Stdout: "NAME SERVICES\nenv4-comm-app 1\n", ExitCode: 0}, nil
		}
		if len(cmd) >= 3 && cmd[0] == "docker" && cmd[1] == "service" && cmd[2] == "ps" {
			return &target.ExecResult{Stderr: "Error response from daemon: service env4-comm-app_app-comm-app not found", ExitCode: 1}, nil
		}
		return &target.ExecResult{ExitCode: 1}, nil
	}}
	srv, client, csrf := setupServerAPI(t, dialer)
	credID := newSSHCredAPI(t, client, srv.URL, csrf, "pw")
	id := createServerAPI(t, client, srv.URL, csrf, credID)

	resp, _ := client.Get(srv.URL + "/api/servers/" + id + "/stack-services")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var out serverStackServicesDTO
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(out.Services) != 1 || out.Services[0].Name != "env4-comm-app_app-comm-app" {
		t.Fatalf("service list lost on task failure: %+v", out.Services)
	}
	if !strings.Contains(out.Services[0].TasksError, "not found") || len(out.Services[0].Tasks) != 0 {
		t.Fatalf("task failure not isolated: %+v", out.Services[0])
	}
}

func TestServerStackServices_NonZeroExit(t *testing.T) {
	srv, client, csrf := setupServerAPI(t, noDockerDialer())
	credID := newSSHCredAPI(t, client, srv.URL, csrf, "pw")
	id := createServerAPI(t, client, srv.URL, csrf, credID)

	resp, _ := client.Get(srv.URL + "/api/servers/" + id + "/stack-services")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var out serverStackServicesDTO
	_ = json.Unmarshal(raw, &out)
	if !out.Reachable || out.Runtime != "" || out.Error == "" || len(out.Services) != 0 {
		t.Fatalf("want reachable+human error+empty services: %+v", out)
	}
}

func TestServerStackServices_Unreachable(t *testing.T) {
	srv, client, csrf := setupServerAPI(t, stubDialer{err: target.ErrUnreachable})
	credID := newSSHCredAPI(t, client, srv.URL, csrf, "pw")
	id := createServerAPI(t, client, srv.URL, csrf, credID)

	resp, _ := client.Get(srv.URL + "/api/servers/" + id + "/stack-services")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var out serverStackServicesDTO
	_ = json.Unmarshal(raw, &out)
	if out.Reachable || out.Error == "" || len(out.Services) != 0 {
		t.Fatalf("want unreachable+human error: %+v", out)
	}
}
