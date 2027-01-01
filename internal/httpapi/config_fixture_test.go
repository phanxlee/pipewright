package httpapi

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/huangchengsir/pipewright/internal/auth"
	"github.com/huangchengsir/pipewright/internal/configstate"
	"github.com/huangchengsir/pipewright/internal/run"
	"github.com/huangchengsir/pipewright/internal/storetest"
)

type configSessionAuth struct {
	auth.Authenticator
	store *auth.SessionStore
}

func (a configSessionAuth) Verify(token string) (*auth.Session, error) { return a.store.Get(token) }

type configFixture struct {
	db      *sql.DB
	project string
	runs    run.Service
}

func configHTTPFixture(t *testing.T) (*configFixture, any, http.Handler, *auth.Session, string) {
	t.Helper()
	db := storetest.OpenDB(t)
	ctx := context.Background()
	projectID := "config-project"
	stamp := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.Exec(`INSERT INTO credentials(id,name,type,scope,ciphertext,masked_value,created_at,updated_at) VALUES('config-fixture-cred','fixture token','git_token','','x','****',?,?)`, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO projects(id,name,repo_url,credential_id,created_at,updated_at) VALUES(?,'config fixture','https://git.invalid/repo','config-fixture-cred',?,?)`, projectID, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if err := configstate.EnsureProject(ctx, db, db, projectID); err != nil {
		t.Fatal(err)
	}
	auth.NewService(db, nil).Bootstrap("admin", "config-admin-password")
	runs := run.New(db)
	ss := auth.NewSessionStore(db)
	sess, err := ss.Create()
	if err != nil {
		t.Fatal(err)
	}
	admin := New(testWebFSAuth(), configSessionAuth{store: ss}, WithRuns(runs, nil))
	return &configFixture{db: db, project: projectID, runs: runs}, nil, admin, sess, ""
}

func configAdminRequest(handler http.Handler, sess *auth.Session, method, path, body, revision string, csrf bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if sess != nil {
		r.AddCookie(&http.Cookie{Name: cookieSession, Value: sess.Token})
		if csrf {
			r.Header.Set(headerCsrf, sess.CSRFToken)
		}
	}
	if revision != "" {
		r.Header.Set("If-Match", revision)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}
