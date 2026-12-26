package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/huangchengsir/pipewright/internal/auth"
	"github.com/huangchengsir/pipewright/internal/gitauth"
	"github.com/huangchengsir/pipewright/internal/project"
	"github.com/huangchengsir/pipewright/internal/vault"
)

type tlsCaptureProber struct {
	calls int
	skip  bool
}

func (p *tlsCaptureProber) Probe(ctx context.Context, _ string, _, _ string) (string, error) {
	p.calls++
	p.skip = gitauth.InsecureSkipTLS(ctx)
	return "main", nil
}

func TestDeploymentRepositorySkipTLSFlagAndTestClone(t *testing.T) {
	st := testStoreAuth(t)
	svc := auth.NewService(st.DB, nil)
	if err := svc.Bootstrap("admin", "testpass"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	v := vault.New(st.DB, testMasterKey())
	prober := &tlsCaptureProber{}
	psvc := project.New(st.DB, v, prober)
	srv := httptest.NewServer(New(testWebFSAuth(), svc,
		WithVault(v), WithProjects(psvc), WithDeploymentRepos(st.DB), WithSource(newInsecureSourceReader())))
	t.Cleanup(srv.Close)
	client := newTestClient(t)
	csrf := loginWithClient(t, client, srv.URL)
	respCred := doJSON(t, client, http.MethodPost, srv.URL+"/api/credentials", csrf,
		`{"name":"git-token","type":"git_token","scope":"","secret":"token-value"}`)
	rawCred, _ := io.ReadAll(respCred.Body)
	respCred.Body.Close()
	if respCred.StatusCode != http.StatusCreated {
		t.Fatalf("create credential status=%d: %s", respCred.StatusCode, rawCred)
	}
	var createdCred struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rawCred, &createdCred)
	credID := createdCred.ID

	// test-clone forwards insecureSkipTls from JSON to the probe context.
	postTestClone := func(body string, wantSkip bool) {
		t.Helper()
		resp := doJSON(t, client, http.MethodPost, srv.URL+"/api/projects/test-clone", csrf, body)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("test-clone status=%d: %s", resp.StatusCode, raw)
		}
		if prober.skip != wantSkip {
			t.Fatalf("test-clone skip=%v, want %v (body %s)", prober.skip, wantSkip, body)
		}
	}
	postTestClone(`{"repoUrl":"https://gitlab.example/group/repo.git","credentialId":"`+credID+`"}`, false)
	postTestClone(`{"repoUrl":"https://gitlab.example/group/repo.git","credentialId":"`+credID+`","insecureSkipTls":true}`, true)
	postTestClone(`{"repoUrl":"https://gitlab.example/group/repo.git","credentialId":"`+credID+`","skipTlsVerify":true}`, true)

	// Deployment repo create probes with the flag and persists it.
	body, _ := json.Marshal(map[string]any{
		"name": "self-signed-gitlab", "repoUrl": "https://gitlab.example/group/repo.git",
		"credentialId": credID, "appUser": "commuser", "insecureSkipTls": true,
	})
	resp := doJSON(t, client, http.MethodPost, srv.URL+"/api/deployment-repositories", csrf, string(body))
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create deployment repo status=%d: %s", resp.StatusCode, raw)
	}
	var created deploymentRepoRecord
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if !created.InsecureSkipTLS {
		t.Fatalf("created insecureSkipTls should be true: %+v", created)
	}
	if !prober.skip {
		t.Fatal("deployment repo create probe did not receive skip-TLS context")
	}

	resp, _ = client.Get(srv.URL + "/api/deployment-repositories")
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	var list struct {
		Items []deploymentRepoRecord `json:"items"`
	}
	_ = json.Unmarshal(raw, &list)
	if len(list.Items) != 1 || !list.Items[0].InsecureSkipTLS {
		t.Fatalf("list did not retain insecureSkipTls: %+v", list)
	}

	// Update can disable it; the flag change triggers a new probe with strict TLS context.
	upd, _ := json.Marshal(map[string]any{"insecureSkipTls": false})
	resp = doJSON(t, client, http.MethodPut, srv.URL+"/api/deployment-repositories/"+created.ID, csrf, string(upd))
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update status=%d: %s", resp.StatusCode, raw)
	}
	var updated deploymentRepoRecord
	_ = json.Unmarshal(raw, &updated)
	if updated.InsecureSkipTLS || prober.skip {
		t.Fatalf("updated skip flag wrong: record=%+v probeSkip=%v", updated, prober.skip)
	}
}
