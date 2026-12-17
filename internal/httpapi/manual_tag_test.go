package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/huangchengsir/pipewright/internal/auth"
	"github.com/huangchengsir/pipewright/internal/project"
	"github.com/huangchengsir/pipewright/internal/repocache"
	"github.com/huangchengsir/pipewright/internal/run"
	"github.com/huangchengsir/pipewright/internal/vault"
)

type manualTagRefs struct{}

func (manualTagRefs) ListRefs(context.Context, string, string, string) (*repocache.Refs, error) {
	return &repocache.Refs{Tags: []repocache.Ref{{Name: "v1.0.0", Commit: "a", IsTag: true}, {Name: "v2.0.0", Commit: "b", IsTag: true}}}, nil
}

func (manualTagRefs) ListCommits(context.Context, string, string, string, string, int) ([]repocache.Commit, error) {
	return nil, nil
}

func TestManualRunTagExplicitAndLatestFallback(t *testing.T) {
	st := testStoreAuth(t)
	svc := auth.NewService(st.DB, nil)
	if err := svc.Bootstrap("admin", "testpass"); err != nil {
		t.Fatal(err)
	}
	v := vault.New(st.DB, testMasterKey())
	psvc := project.New(st.DB, v, stubProber{branch: "main"})
	rsvc := run.New(st.DB)
	pool := run.NewWorkerPool(rsvc)
	pool.Start()
	t.Cleanup(func() { pool.Stop(context.Background()) })
	srv := httptest.NewServer(New(testWebFSAuth(), svc,
		WithVault(v), WithProjects(psvc), WithRuns(rsvc, pool), WithRefs(manualTagRefs{})))
	t.Cleanup(srv.Close)
	client := newTestClient(t)
	csrf := loginWithClient(t, client, srv.URL)
	credID := newGitCred(t, client, srv.URL, csrf, "ghp_manual_tag")
	resp := doJSON(t, client, http.MethodPost, srv.URL+"/api/projects", csrf,
		`{"name":"tagproj","repoUrl":"https://gitee.com/acme/tagproj.git","credentialId":"`+credID+`"}`)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var proj map[string]any
	_ = json.Unmarshal(raw, &proj)
	projID, _ := proj["id"].(string)
	if projID == "" {
		t.Fatalf("project create failed: %s", raw)
	}
	endpoint := srv.URL + "/api/projects/" + projID + "/runs"

	create := func(body string) map[string]any {
		t.Helper()
		res := doJSON(t, client, http.MethodPost, endpoint, csrf, body)
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusCreated {
			t.Fatalf("POST %s status=%d body=%s", body, res.StatusCode, raw)
		}
		var dto map[string]any
		_ = json.Unmarshal(raw, &dto)
		trig, _ := dto["trigger"].(map[string]any)
		if trig == nil {
			t.Fatalf("missing trigger block: %s", raw)
		}
		return trig
	}
	if trig := create(`{"branch":"main"}`); trig["tag"] != "v2.0.0" {
		t.Fatalf("empty manual tag did not resolve latest tag: %v", trig)
	}
	if trig := create(`{"branch":"main","tag":"v1.2.3"}`); trig["tag"] != "v1.2.3" {
		t.Fatalf("explicit manual tag lost: %v", trig)
	}
}
