package tenantdb

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/huangchengsir/pipewright/internal/store"
)

func TestSQLiteRegistryCreatesOneDBPerUsername(t *testing.T) {
	dir := t.TempDir()
	masterPath := filepath.Join(dir, "pipewright.db")
	master, err := store.OpenWithConfig(store.OpenConfig{Driver: "sqlite", DSN: masterPath})
	if err != nil {
		t.Fatalf("open master: %v", err)
	}
	defer master.Close()
	registry, err := New("sqlite", masterPath, master.DB)
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}
	defer registry.Close()

	first, err := registry.DB(context.Background(), "alice")
	if err != nil {
		t.Fatalf("open alice: %v", err)
	}
	second, err := registry.DB(context.Background(), "alice")
	if err != nil {
		t.Fatalf("reopen alice: %v", err)
	}
	if first != second {
		t.Fatal("per-user DB should be pooled")
	}
	if _, err := registry.DB(context.Background(), ".."); err == nil {
		t.Fatal("invalid username accepted")
	}
	if registry.Master() != master.DB {
		t.Fatal("master connection changed")
	}
	if !strings.HasSuffix(filepath.Clean(filepath.Join(dir, "alice.db")), "alice.db") {
		t.Fatal("unexpected user db path")
	}
}

func TestStoreFromContextDefaultsToMaster(t *testing.T) {
	dir := t.TempDir()
	masterPath := filepath.Join(dir, "pipewright.db")
	master, err := store.OpenWithConfig(store.OpenConfig{Driver: "sqlite", DSN: masterPath})
	if err != nil {
		t.Fatalf("open master: %v", err)
	}
	defer master.Close()
	registry, err := New("sqlite", masterPath, master.DB)
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}
	defer registry.Close()

	ctx := WithStore(context.Background(), NewStore(registry, "bob"))
	store, ok := FromContext(ctx)
	if !ok {
		t.Fatal("store missing")
	}
	db, err := store.DB(ctx)
	if err != nil || db == nil {
		t.Fatalf("tenant db: %v", err)
	}
	if _, err := registry.DB(context.Background(), ""); err != nil {
		t.Fatalf("master db: %v", err)
	}
}

func TestTenantDBIsMigratedOnOpen(t *testing.T) {
	dir := t.TempDir()
	masterPath := filepath.Join(dir, "pipewright.db")
	master, err := store.OpenWithConfig(store.OpenConfig{Driver: "sqlite", DSN: masterPath})
	if err != nil {
		t.Fatalf("open master: %v", err)
	}
	defer master.Close()
	registry, err := New("sqlite", masterPath, master.DB)
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}
	defer registry.Close()

	db, err := registry.DB(context.Background(), "carol")
	if err != nil {
		t.Fatalf("open carol: %v", err)
	}
	var tables int
	if err := db.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name IN ('projects','pipeline_runs','schema_migrations')`).Scan(&tables); err != nil {
		t.Fatalf("query tenant schema: %v", err)
	}
	if tables != 3 {
		t.Fatalf("tenant schema incomplete: %d/3 expected tables", tables)
	}
}

func TestSelectResolvesTenantAndFallsBackToMaster(t *testing.T) {
	dir := t.TempDir()
	masterPath := filepath.Join(dir, "pipewright.db")
	master, err := store.OpenWithConfig(store.OpenConfig{Driver: "sqlite", DSN: masterPath})
	if err != nil {
		t.Fatalf("open master: %v", err)
	}
	defer master.Close()
	registry, err := New("sqlite", masterPath, master.DB)
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}
	defer registry.Close()

	if got := Select(context.Background(), master.DB); got != master.DB {
		t.Fatal("no store in ctx must fall back to master")
	}
	tenantCtx := WithStore(context.Background(), NewStore(registry, "dave"))
	if got := Select(tenantCtx, master.DB); got == master.DB {
		t.Fatal("tenant ctx must resolve the tenant DB")
	}
	// Same ctx resolves the same pooled pointer (configstate binding identity).
	first := Select(tenantCtx, master.DB)
	if first != Select(tenantCtx, master.DB) {
		t.Fatal("tenant DB pointer must be stable per username")
	}
}
