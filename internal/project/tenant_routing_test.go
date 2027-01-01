package project

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/huangchengsir/pipewright/internal/store"
	"github.com/huangchengsir/pipewright/internal/tenantdb"
	"github.com/huangchengsir/pipewright/internal/vault"
)

// TestTenantContextRoutesToUserDB 验证带 tenant store 的请求把项目写入用户库,
// 且主库不可见;无 tenant store 的请求(后台任务 / legacy 单管理员)仍走主库。
func TestTenantContextRoutesToUserDB(t *testing.T) {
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

	v := vault.New(master.DB, testMasterKey())
	pr := &stubProber{branch: "main"}
	svc := New(master.DB, v, pr)

	cred, err := v.Create(vault.CreateInput{Name: "alice token", Type: vault.TypeGitToken, Secret: "token-value"})
	if err != nil {
		t.Fatalf("vault.Create: %v", err)
	}

	aliceCtx := tenantdb.WithStore(context.Background(), tenantdb.NewStore(registry, "alice"))
	created, err := svc.Create(aliceCtx, CreateInput{Name: "alice app", RepoURL: "https://gitee.com/alice/app.git", CredentialID: cred.ID})
	if err != nil {
		t.Fatalf("Create as alice: %v", err)
	}

	aliceDB, err := registry.DB(context.Background(), "alice")
	if err != nil {
		t.Fatalf("open alice db: %v", err)
	}
	var n int
	if err := aliceDB.QueryRow(`SELECT COUNT(1) FROM projects WHERE id = ?`, created.ID).Scan(&n); err != nil {
		t.Fatalf("query alice db: %v", err)
	}
	if n != 1 {
		t.Fatalf("project missing from alice db: %d", n)
	}
	if err := master.DB.QueryRow(`SELECT COUNT(1) FROM projects WHERE id = ?`, created.ID).Scan(&n); err != nil {
		t.Fatalf("query master: %v", err)
	}
	if n != 0 {
		t.Fatal("project leaked into master db")
	}

	// alice 在自己的库里能看到;主库视角(无 store)看不到。
	aliceList, err := svc.List(aliceCtx)
	if err != nil || len(aliceList) != 1 {
		t.Fatalf("alice List = %d items, err %v", len(aliceList), err)
	}
	masterList, err := svc.List(context.Background())
	if err != nil || len(masterList) != 0 {
		t.Fatalf("master List = %d items, err %v", len(masterList), err)
	}

	// 第二个用户有独立的库。
	bobCtx := tenantdb.WithStore(context.Background(), tenantdb.NewStore(registry, "bob"))
	bobList, err := svc.List(bobCtx)
	if err != nil || len(bobList) != 0 {
		t.Fatalf("bob List = %d items, err %v", len(bobList), err)
	}
}
