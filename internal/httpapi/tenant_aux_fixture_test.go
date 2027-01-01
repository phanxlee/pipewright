package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/huangchengsir/pipewright/internal/ai"
	"github.com/huangchengsir/pipewright/internal/auth"
	"github.com/huangchengsir/pipewright/internal/authz"
	"github.com/huangchengsir/pipewright/internal/chain"
	"github.com/huangchengsir/pipewright/internal/config"
	"github.com/huangchengsir/pipewright/internal/configstate"
	"github.com/huangchengsir/pipewright/internal/cron"
	"github.com/huangchengsir/pipewright/internal/metrics"
	"github.com/huangchengsir/pipewright/internal/pipeline"
	"github.com/huangchengsir/pipewright/internal/project"
	"github.com/huangchengsir/pipewright/internal/promotion"
	"github.com/huangchengsir/pipewright/internal/repocache"
	"github.com/huangchengsir/pipewright/internal/run"
	"github.com/huangchengsir/pipewright/internal/runner"
	"github.com/huangchengsir/pipewright/internal/storetest"
	"github.com/huangchengsir/pipewright/internal/tenancy"
	"github.com/huangchengsir/pipewright/internal/trigger"
	"github.com/huangchengsir/pipewright/internal/vault"
)

type tenantAuxAnalyzer struct {
	calls  int
	during func()
}

func (a *tenantAuxAnalyzer) Analyze(context.Context, string, string, string) ai.RepoAnalysis {
	a.calls++
	if a.during != nil {
		a.during()
	}
	return ai.RepoAnalysis{Cloned: true, Signals: []string{"private-analysis"}}
}

type tenantAuxAI struct {
	stubAIService
	calls      int
	during     func()
	riskCalls  int
	duringRisk func()
}

func (a *tenantAuxAI) Generate(context.Context, ai.GenerateInput) (*ai.Proposal, error) {
	a.calls++
	if a.during != nil {
		a.during()
	}
	return sampleProposal(), nil
}

func (a *tenantAuxAI) AnnotateRisks(context.Context, ai.AnnotateRisksInput) (*ai.RiskReport, error) {
	a.riskCalls++
	if a.duringRisk != nil {
		a.duringRisk()
	}
	return &ai.RiskReport{AIEnhanced: true, AIReason: "synthetic-permitted-risk-result"}, nil
}

type tenantAuxSource struct {
	calls  int
	during func()
}

func (s *tenantAuxSource) Tree(context.Context, string, string, string, string, string) (sourceTreeDTO, error) {
	s.calls++
	if s.during != nil {
		s.during()
	}
	return sourceTreeDTO{Entries: []sourceEntryDTO{{Name: "private-file", Path: "private-file", Type: "file"}}}, nil
}
func (s *tenantAuxSource) ListRefs(context.Context, string, string, string) (*repocache.Refs, error) {
	return nil, errors.New("fixture refs unavailable")
}
func (s *tenantAuxSource) ListCommits(context.Context, string, string, string, string, int) ([]repocache.Commit, error) {
	return nil, errors.New("fixture refs unavailable")
}
func (s *tenantAuxSource) Blob(context.Context, string, string, string, string, string) (sourceBlobDTO, error) {
	s.calls++
	if s.during != nil {
		s.during()
	}
	return sourceBlobDTO{Content: "private-source"}, nil
}

type tenantAuxProber struct {
	calls  int
	during func()
}

func (p *tenantAuxProber) Probe(context.Context, string, string, string) (string, error) {
	p.calls++
	if p.during != nil {
		p.during()
	}
	return "main", nil
}

type tenantAuxFixture struct {
	prober    *tenantAuxProber
	setGrants func(bool, ...authz.Grant)
	ctx       context.Context
	db        *sql.DB
	request   func(string, string, string) *httptest.ResponseRecorder
	grant     func(bool, bool)
	readScope func(authz.Scope)
	analyzer  *tenantAuxAnalyzer
	model     *tenantAuxAI
	source    *tenantAuxSource
}

func newTenantAuxFixture(t *testing.T) *tenantAuxFixture {
	t.Helper()
	ctx := context.Background()
	db := storetest.OpenDB(t)
	v := vault.New(db, testMasterKey())
	cred, e := v.Create(vault.CreateInput{Name: "Test Git", Type: "git_token", Secret: "synthetic-local-test-token"})
	if e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{"p", "outside", "foreign"} {
		if _, e = db.Exec(`INSERT INTO projects(id,name,repo_url,default_branch,credential_id,created_at,updated_at) VALUES(?,?,'https://example.invalid/repo','main',?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, id, id, cred.ID); e != nil {
			t.Fatal(e)
		}
	}
	for _, id := range []string{"p", "outside", "foreign"} {
		if e = configstate.EnsureProject(ctx, db, db, id); e != nil {
			t.Fatal(e)
		}
	}
	if e = auth.NewService(db, nil).Bootstrap("admin", "auxiliary-admin-password"); e != nil {
		t.Fatal(e)
	}
	repo := tenancy.NewRepository(db)
	mode, e := repo.ReconcileMode(ctx, config.MultiTenantMode{Enabled: true, Explicit: true}, true)
	if e != nil {
		t.Fatal(e)
	}
	accounts := tenancy.NewAccounts(db)
	admin, e := accounts.Login(ctx, "admin", "auxiliary-admin-password")
	if e != nil {
		t.Fatal(e)
	}
	var team string
	if e = db.QueryRow(`SELECT default_team_id FROM access_control WHERE id=1`).Scan(&team); e != nil {
		t.Fatal(e)
	}
	other, e := repo.CreateTeamAs(ctx, admin.Actor, "Other")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(`UPDATE access_ownership SET tenant_id=? WHERE resource_kind='project' AND resource_id='foreign'`, other.ID); e != nil {
		t.Fatal(e)
	}
	for _, record := range []struct{ id, team string }{{"s1", team}, {"s2", team}, {"foreign-server", other.ID}} {
		if _, e = db.Exec(`INSERT INTO access_ownership(resource_kind,resource_id,tenant_id,owner_id) VALUES('server',?,?,?)`, record.id, record.team, admin.User.ID); e != nil {
			t.Fatal(e)
		}
	}
	f := &tenantAuxFixture{db: db, analyzer: &tenantAuxAnalyzer{}, model: &tenantAuxAI{}, source: &tenantAuxSource{}, prober: &tenantAuxProber{}}
	roleID := ""
	var roleRevision uint64
	saveGrants := func(read, edit bool, projectScope authz.Scope, more ...authz.Grant) {
		t.Helper()
		grants := slices.Clone(more)
		if read {
			for _, a := range []string{"project.read", "pipeline.read"} {
				grants = append(grants, authz.Grant{Action: a, Scope: projectScope})
			}
			for _, a := range []string{"credential.metadata", "credential.use"} {
				grants = append(grants, authz.Grant{Action: a, Scope: authz.Scope{Kind: authz.ScopeTeam}})
			}
		}
		if read {
			grants = append(grants, authz.Grant{Action: "server.inspect", Scope: authz.Scope{Kind: authz.ScopeSelected, ResourceIDs: []string{"s1"}}})
		}
		if edit {
			grants = append(grants, authz.Grant{Action: "pipeline.edit", Scope: authz.Scope{Kind: authz.ScopeSelected, ProjectIDs: []string{"p"}}})
		}
		role, e := repo.SaveRole(ctx, admin.Actor, team, roleID, tenancy.RoleInput{Name: "Auxiliary", ExpectedRevision: roleRevision, Pages: []string{"page.projects", "page.pipeline", "page.vault", "page.servers"}, Grants: grants})
		if e != nil {
			t.Fatal(e)
		}
		roleID = role.ID
		roleRevision = role.Revision
	}
	f.grant = func(read, edit bool) { saveGrants(read, edit, authz.Scope{Kind: authz.ScopeTeam}) }
	f.readScope = func(scope authz.Scope) { saveGrants(true, false, scope) }
	f.setGrants = func(read bool, more ...authz.Grant) {
		saveGrants(read, false, authz.Scope{Kind: authz.ScopeTeam}, more...)
	}
	f.grant(true, true)
	initial, e := accounts.Create(ctx, admin.Actor, tenancy.CreateUserInput{Username: "auxmember", DisplayName: "Member", Assignments: []tenancy.MemberAssignment{{TeamID: team, RoleID: roleID, Scope: authz.Scope{Kind: authz.ScopeTeam}}}})
	if e != nil {
		t.Fatal(e)
	}
	login, e := accounts.Login(ctx, "auxmember", initial.Password)
	if e != nil {
		t.Fatal(e)
	}
	login, e = accounts.ChangePassword(ctx, login.Token, initial.Password, "auxiliary-member-password")
	if e != nil {
		t.Fatal(e)
	}
	f.ctx = tenancy.WithActor(ctx, login.Actor, team)
	router := New(testWebFSAuth(), tenancy.NewAuthenticator(accounts, mode.Epoch), WithTenancyAccounts(accounts), WithVault(v), WithProjects(project.New(db, v, f.prober)), WithPipelines(pipeline.New(db)), WithPipelineSettings(pipeline.NewSettingsService(db, v)), WithTriggers(trigger.New(db, v)), WithAISettings(f.model), WithAIGenerate(f.analyzer), WithSource(f.source), WithRefs(f.source), WithMetricsHistory(metrics.New(db)), WithCron(cron.NewService(db)), WithChain(chain.NewService(db)), WithConcurrency(run.NewConcurrencyService(db)), WithParameters(run.NewParameterService(db)), WithRunnerConfig(runner.New(db, nil)), WithPromotion(promotion.NewStore(db)))
	f.request = func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Pipewright-Team", team)
		r.Header.Set(headerCsrf, login.CSRFToken)
		r.AddCookie(&http.Cookie{Name: cookieSession, Value: login.Token})
		r.AddCookie(&http.Cookie{Name: cookieCsrf, Value: login.CSRFToken})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	return f
}
