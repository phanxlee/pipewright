package run

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/huangchengsir/pipewright/internal/store"
	"github.com/huangchengsir/pipewright/internal/tenantdb"
)

// TestWorkerPoolRoutesToTenantDB 验证:以租户 store 创建的运行入队时携带 owner,
// worker 执行时按 owner 路由到该用户库(运行记录/步骤/终态全部落在用户库,主库无痕)。
func TestWorkerPoolRoutesToTenantDB(t *testing.T) {
	dir := t.TempDir()
	masterPath := filepath.Join(dir, "pipewright.db")
	master, err := store.OpenWithConfig(store.OpenConfig{Driver: "sqlite", DSN: masterPath})
	if err != nil {
		t.Fatalf("open master: %v", err)
	}
	defer master.Close()
	registry, err := tenantdb.New("sqlite", masterPath, master.DB)
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}
	defer registry.Close()
	aliceDB, err := registry.DB(context.Background(), "alice")
	if err != nil {
		t.Fatalf("open alice db: %v", err)
	}

	stamp := "2026-01-02T00:00:00Z"
	// 租户库已放宽凭据外键:credential_id 允许引用主库凭据。
	if _, err := aliceDB.Exec(`INSERT INTO projects(id,name,repo_url,credential_id,created_at,updated_at) VALUES('p-alice','alice app','https://git.invalid/repo','',?,?)`, stamp, stamp); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	svc := New(master.DB)
	pool := NewWorkerPool(svc, WithConcurrency(1), WithTenantDB(registry))
	pool.Start()
	defer pool.Stop(context.Background())

	aliceCtx := tenantdb.WithStore(context.Background(), tenantdb.NewStore(registry, "alice"))
	created, err := svc.Create(aliceCtx, "p-alice", Trigger{Type: TriggerManual, Branch: "main", Actor: "alice"})
	if err != nil {
		t.Fatalf("Create as alice: %v", err)
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		r, err := svc.Get(aliceCtx, created.ID)
		if err == nil && IsTerminal(r.Status) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	r, err := svc.Get(aliceCtx, created.ID)
	if err != nil {
		t.Fatalf("Get run from alice db: %v", err)
	}
	if r.Status != StatusSuccess {
		t.Fatalf("run status = %s, want success (steps/logs must land in alice db)", r.Status)
	}

	var n int
	if err := master.DB.QueryRow(`SELECT COUNT(1) FROM pipeline_runs WHERE id = ?`, created.ID).Scan(&n); err != nil {
		t.Fatalf("query master: %v", err)
	}
	if n != 0 {
		t.Fatal("run leaked into master db")
	}
}
