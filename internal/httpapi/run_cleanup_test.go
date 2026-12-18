package httpapi

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/huangchengsir/pipewright/internal/audit"
	"github.com/huangchengsir/pipewright/internal/auth"
	"github.com/huangchengsir/pipewright/internal/mask"
	"github.com/huangchengsir/pipewright/internal/project"
	"github.com/huangchengsir/pipewright/internal/retention"
	"github.com/huangchengsir/pipewright/internal/run"
	"github.com/huangchengsir/pipewright/internal/vault"
)

func setupCleanupServer(t *testing.T) (*httptest.Server, *http.Client, string, *sql.DB, string) {
	t.Helper()
	st := testStoreAuth(t)
	svc := auth.NewService(st.DB, nil)
	if err := svc.Bootstrap("admin", "testpass"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	v := vault.New(st.DB, testMasterKey())
	psvc := project.New(st.DB, v, stubProber{branch: "main"})
	rsvc := run.New(st.DB)
	ret := retention.NewService(st.DB)
	aud := audit.New(st.DB, mask.NewMasker(), nil)
	srv := httptest.NewServer(New(testWebFSAuth(), svc,
		WithVault(v), WithProjects(psvc), WithRuns(rsvc, nil), WithRetention(ret), WithAudit(aud)))
	t.Cleanup(srv.Close)

	now := time.Now().UTC().Format(time.RFC3339)
	credID := uuid.NewString()
	if _, err := st.DB.Exec(`INSERT INTO credentials (id, name, type, scope, ciphertext, masked_value, created_at, updated_at) VALUES (?, 'c', 'git_token', '', X'00', 'm', ?, ?)`, credID, now, now); err != nil {
		t.Fatal(err)
	}
	projID := uuid.NewString()
	if _, err := st.DB.Exec(`INSERT INTO projects (id, name, repo_url, default_branch, credential_id, created_at, updated_at) VALUES (?, 'acme', 'https://example.com/p.git', 'main', ?, ?, ?)`, projID, credID, now, now); err != nil {
		t.Fatal(err)
	}
	client := newTestClient(t)
	csrf := loginWithClient(t, client, srv.URL)
	return srv, client, csrf, st.DB, projID
}

func seedCleanupRun(t *testing.T, db *sql.DB, projectID, status, branch, commit string, created time.Time) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := db.Exec(`INSERT INTO pipeline_runs (id, project_id, status, trigger_type, trigger_branch, trigger_commit, created_at) VALUES (?, ?, ?, 'manual', ?, ?, ?)`, id, projectID, status, branch, commit, created.UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	return id
}

func runCleanupExists(t *testing.T, db *sql.DB, id string) bool {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pipeline_runs WHERE id=?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

func decodeCleanup(t *testing.T, resp *http.Response) cleanupRunsResponse {
	t.Helper()
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cleanup status = %d body=%s", resp.StatusCode, raw)
	}
	var out cleanupRunsResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCleanupRunsSelectedDeletesOnlyFinishedAndAudits(t *testing.T) {
	srv, client, csrf, db, projID := setupCleanupServer(t)
	now := time.Now().UTC()
	success := seedCleanupRun(t, db, projID, "success", "main", "aaa", now.Add(-time.Hour))
	failed := seedCleanupRun(t, db, projID, "failed", "main", "bbb", now.Add(-2*time.Hour))
	running := seedCleanupRun(t, db, projID, "running", "main", "ccc", now)
	partial := seedCleanupRun(t, db, projID, "partial_failed", "main", "ddd", now.Add(-3*time.Hour))

	out := decodeCleanup(t, doJSON(t, client, http.MethodPost, srv.URL+"/api/runs/cleanup", csrf,
		`{"runIds":["`+success+`","`+failed+`","`+running+`","missing"]}`))
	if out.Deleted != 2 || out.Skipped != 2 {
		t.Fatalf("selected cleanup = %+v, want deleted=2 skipped=2", out)
	}
	if runCleanupExists(t, db, success) || runCleanupExists(t, db, failed) {
		t.Fatal("finished selected runs were not deleted")
	}
	if !runCleanupExists(t, db, running) || !runCleanupExists(t, db, partial) {
		t.Fatal("unselected or running runs must stay")
	}
	var audits int
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action='run_cleanup'`).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("cleanup audit = %d, %v", audits, err)
	}
	// partial_failed is also terminal and can be explicitly selected.
	out = decodeCleanup(t, doJSON(t, client, http.MethodPost, srv.URL+"/api/runs/cleanup", csrf,
		`{"runIds":["`+partial+`"]}`))
	if out.Deleted != 1 || out.Skipped != 0 || runCleanupExists(t, db, partial) {
		t.Fatalf("partial cleanup = %+v", out)
	}
}

func TestCleanupRunsByAppliedFilters(t *testing.T) {
	srv, client, csrf, db, projID := setupCleanupServer(t)
	otherProj := uuid.NewString()
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.Exec(`INSERT INTO projects (id, name, repo_url, default_branch, credential_id, created_at, updated_at) SELECT ?, 'other', repo_url, default_branch, credential_id, created_at, updated_at FROM projects WHERE id=?`, otherProj, projID); err != nil {
		t.Fatal(err)
	}
	created := time.Now().UTC().Add(-time.Hour)
	matchSuccess := seedCleanupRun(t, db, projID, "success", "release/1", "abc123", created)
	matchFailed := seedCleanupRun(t, db, projID, "failed", "release/1", "abc124", created)
	otherBranch := seedCleanupRun(t, db, projID, "failed", "main", "zzz999", created)
	otherRun := seedCleanupRun(t, db, otherProj, "failed", "release/1", "abc125", created)
	running := seedCleanupRun(t, db, projID, "running", "release/1", "abc126", created)
	_ = now

	// projectId + q filters, no status: only finished matching runs are deleted.
	out := decodeCleanup(t, doJSON(t, client, http.MethodPost, srv.URL+"/api/runs/cleanup", csrf,
		`{"projectId":"`+projID+`","q":"release"}`))
	if out.Deleted != 2 || out.Skipped != 1 {
		t.Fatalf("filtered cleanup = %+v, want deleted=2 skipped=1", out)
	}
	if runCleanupExists(t, db, matchSuccess) || runCleanupExists(t, db, matchFailed) {
		t.Fatal("filtered finished runs were not deleted")
	}
	for _, keep := range []string{otherBranch, otherRun, running} {
		if !runCleanupExists(t, db, keep) {
			t.Fatalf("run outside filter or still running was deleted: %s", keep)
		}
	}

	// Status filter alone cannot remove running runs.
	out = decodeCleanup(t, doJSON(t, client, http.MethodPost, srv.URL+"/api/runs/cleanup", csrf,
		`{"status":"running"}`))
	if out.Deleted != 0 || out.Skipped != 1 || !runCleanupExists(t, db, running) {
		t.Fatalf("running cleanup = %+v", out)
	}
}

func TestCleanupRunsRejectsMixedSelectors(t *testing.T) {
	srv, client, csrf, db, projID := setupCleanupServer(t)
	id := seedCleanupRun(t, db, projID, "success", "main", "abc", time.Now().UTC())
	resp := doJSON(t, client, http.MethodPost, srv.URL+"/api/runs/cleanup", csrf,
		`{"runIds":["`+id+`"],"status":"failed"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("mixed selectors status = %d, want 400", resp.StatusCode)
	}
	if !runCleanupExists(t, db, id) {
		t.Fatal("invalid cleanup must not delete runs")
	}
}

func TestForceCleanupRunsUnverifiedTerminalAndAudit(t *testing.T) {
	srv, client, csrf, db, projID := setupCleanupServer(t)
	now := time.Now().UTC()
	failed := seedCleanupRun(t, db, projID, "failed", "main", "def456", now)
	running := seedCleanupRun(t, db, projID, "running", "main", "def457", now)
	ts := now.UnixMilli()
	if _, err := db.Exec(`INSERT INTO run_retry_lineages(root_id,project_id,head_attempt_id,revision,active_attempt_id,updated_at) VALUES(?,?,?,1,?,?)`, failed, projID, failed, failed, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO run_retry_attempts(run_id,root_id,parent_id,revision,execution_kind,status,created_at) VALUES(?,?,'',1,'original','failed',?)`, failed, failed, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO run_retry_nodes(attempt_id,node_key,status,origin,source_attempt_id,source_node_key,updated_at) VALUES(?,'deploy','outcome_unknown','executed',?,'deploy',?)`, failed, failed, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO run_retry_external_targets(id,root_id,node_key,attempt_id,server_id,state,created_at,updated_at) VALUES('t-force',?,'deploy',?,'server','outcome_unknown',?,?)`, failed, failed, ts, ts); err != nil {
		t.Fatal(err)
	}

	// Normal cleanup refuses the unverified terminal run.
	out := decodeCleanup(t, doJSON(t, client, http.MethodPost, srv.URL+"/api/runs/cleanup", csrf, `{"runIds":["`+failed+`"]}`))
	if out.Deleted != 0 || out.Skipped != 1 || !runCleanupExists(t, db, failed) {
		t.Fatalf("normal cleanup = %+v", out)
	}
	// The dedicated force endpoint cleans it and its retry ledger.
	out = decodeCleanup(t, doJSON(t, client, http.MethodPost, srv.URL+"/api/runs/cleanup/force", csrf, `{"runIds":["`+failed+`","`+running+`"]}`))
	if out.Deleted != 1 || out.Skipped != 1 {
		t.Fatalf("force cleanup = %+v, want deleted=1 skipped=1", out)
	}
	if runCleanupExists(t, db, failed) || !runCleanupExists(t, db, running) {
		t.Fatal("force cleanup removed wrong runs")
	}
	for _, table := range []string{"run_retry_lineages", "run_retry_attempts", "run_retry_nodes", "run_retry_external_targets"} {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s rows left: %d %v", table, n, err)
		}
	}
	var audits int
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action='run_cleanup_force'`).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("force cleanup audit = %d, %v", audits, err)
	}
}
