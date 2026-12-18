package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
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

func TestServerStackServices_DockerServiceLS(t *testing.T) {
	dialer := cmdDialer{fn: func(cmd []string) (*target.ExecResult, error) {
		if len(cmd) >= 3 && cmd[0] == "docker" && cmd[1] == "service" && cmd[2] == "ls" {
			return &target.ExecResult{Stdout: "rdbi7gl61jp3\tcomm-app_app\treplicated\t1/1 (max 1 per node)\tsit.foo.com/plat/comm/app:d20261218-01\t\n", ExitCode: 0}, nil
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
	if out.Services[0].Name != "comm-app_app" || out.Services[0].Replicas != "1/1 (max 1 per node)" {
		t.Fatalf("service wrong: %+v", out.Services[0])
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
