package cron

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/huangchengsir/pipewright/internal/tenantdb"
)

// recordingStore 记录 ListEnabled 收到的 ctx 中携带的租户用户名(空=主库)。
type recordingStore struct {
	mu       sync.Mutex
	tenants  []string
	entries  []Entry
	resolved map[string]string // username → projectID(该库返回的配置)
}

func (s *recordingStore) ListEnabled(ctx context.Context) ([]Entry, error) {
	tenant := ""
	if st, ok := tenantdb.FromContext(ctx); ok {
		tenant = st.Username()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tenants = append(s.tenants, tenant)
	if pid := s.resolved[tenant]; pid != "" {
		return []Entry{{ProjectID: pid, Expression: "* * * * *", Branch: "main"}}, nil
	}
	return []Entry{}, nil
}

type recordingRunner struct {
	mu       sync.Mutex
	tenants  []string
	projects []string
}

func (r *recordingRunner) CreateScheduledRun(ctx context.Context, projectID, _ string) (string, error) {
	tenant := ""
	if st, ok := tenantdb.FromContext(ctx); ok {
		tenant = st.Username()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tenants = append(r.tenants, tenant)
	r.projects = append(r.projects, projectID)
	return "run-1", nil
}

// TestSchedulerIteratesTenantScopes 验证多租户调度:主库 + 每个用户库各取一次启用配置,
// 且运行以该用户库上下文创建(owner 随 ctx 传播到 run.Service)。
func TestSchedulerIteratesTenantScopes(t *testing.T) {
	store := &recordingStore{resolved: map[string]string{"alice": "p-alice"}}
	runner := &recordingRunner{}
	now := time.Date(2026, 1, 2, 10, 30, 0, 0, time.UTC)
	s := NewScheduler(store, runner,
		WithTenantUsernames(func(ctx context.Context) ([]string, error) {
			return []string{"alice", "bob"}, nil
		}),
		WithTenantContext(func(ctx context.Context, username string) context.Context {
			return tenantdb.WithStore(ctx, tenantdb.NewStore(nil, username))
		}),
	)
	s.Tick(context.Background(), now)

	store.mu.Lock()
	defer store.mu.Unlock()
	scoped := map[string]int{}
	for _, tenant := range store.tenants {
		scoped[tenant]++
	}
	if len(scoped) != 3 || scoped[""] != 1 || scoped["alice"] != 1 || scoped["bob"] != 1 {
		t.Fatalf("expected one ListEnabled per scope (master/alice/bob), got %v", store.tenants)
	}

	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.tenants) != 1 || runner.tenants[0] != "alice" || runner.projects[0] != "p-alice" {
		t.Fatalf("expected scheduled run created under alice ctx, got %v / %v", runner.tenants, runner.projects)
	}
}
