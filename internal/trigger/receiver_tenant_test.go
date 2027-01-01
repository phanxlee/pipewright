package trigger

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/huangchengsir/pipewright/internal/store"
	"github.com/huangchengsir/pipewright/internal/tenantdb"
	"github.com/huangchengsir/pipewright/internal/vault"
)

// TestReceiverRoutesToTenantDB 验证多租户路由:请求 ctx 携带租户 store 时,接收器在
// 对应用户库定位触发配置(主库无任何配置);无 store 时查主库返回 ErrTokenNotFound。
// 即:webhook 调用方在请求体携带 username → 平台注入该用户库 → 免遍历。
func TestReceiverRoutesToTenantDB(t *testing.T) {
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
	// 触发配置只存在于 alice 的用户库。
	v := vault.New(aliceDB, testMasterKey())
	svc := New(aliceDB, v)
	projID := seedProject(t, aliceDB)
	cfg, err := svc.Get(context.Background(), projID)
	if err != nil {
		t.Fatalf("get config: %v", err)
	}
	token := cfg.WebhookToken
	reset, err := svc.ResetSecret(context.Background(), projID)
	if err != nil {
		t.Fatalf("reset secret: %v", err)
	}
	secret := reset.Secret
	if _, err := svc.Save(context.Background(), projID, SaveInput{
		Events:          Events{Push: true},
		BranchMappings:  []BranchMapping{{BranchPattern: "main", Environment: "prod", TargetServerIDs: []string{"srv-1"}}},
		UnmatchedPolicy: PolicyIgnore,
	}); err != nil {
		t.Fatalf("save config: %v", err)
	}

	fake := &fakeRunCreator{}
	rc := NewReceiver(master.DB, v, fake)

	tenantCtx := tenantdb.WithStore(context.Background(), tenantdb.NewStore(registry, "alice"))
	res, err := rc.Handle(tenantCtx, Delivery{
		Token: token, Event: eventPush, TokenHdr: secret, DeliveryID: "t-1",
		RawBody: pushBody("main", "abc123"),
	})
	if err != nil {
		t.Fatalf("Handle as alice: %v", err)
	}
	if !res.Accepted || res.RunID == "" || fake.count() != 1 {
		t.Fatalf("expected accepted run via alice db, got %+v", res)
	}

	// 无租户 store → 查主库(无配置) → ErrTokenNotFound。
	if _, err := rc.Handle(context.Background(), Delivery{
		Token: token, Event: eventPush, TokenHdr: secret, DeliveryID: "t-2",
		RawBody: pushBody("main", "abc123"),
	}); err == nil {
		t.Fatal("expected token-not-found on master db")
	}
}
