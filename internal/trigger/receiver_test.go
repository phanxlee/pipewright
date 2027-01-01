package trigger

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/huangchengsir/pipewright/internal/vault"
)

// fakeRunCreator 记录被请求创建的运行(不触 run 包,避免领域互引)。
type fakeRunCreator struct {
	mu    sync.Mutex
	calls []RunRequest
	id    string
}

func (f *fakeRunCreator) CreateWebhookRun(_ context.Context, _ string, in RunRequest) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, in)
	if f.id == "" {
		f.id = "run-1"
	}
	return f.id, nil
}

func (f *fakeRunCreator) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// newReceiver 装配 Receiver + 已配 push 事件 + 分支映射 main→prod 的项目;返回 token、明文密钥。
func newReceiver(t *testing.T) (*Receiver, *fakeRunCreator, string, string) {
	t.Helper()
	db, _ := testDB(t)
	v := vault.New(db, testMasterKey())
	svc := New(db, v)
	projID := seedProject(t, db)

	ctx := context.Background()
	cfg, err := svc.Get(ctx, projID)
	if err != nil {
		t.Fatalf("get config: %v", err)
	}
	token := cfg.WebhookToken

	reset, err := svc.ResetSecret(ctx, projID)
	if err != nil {
		t.Fatalf("reset secret: %v", err)
	}
	secret := reset.Secret

	if _, err := svc.Save(ctx, projID, SaveInput{
		Events: Events{Push: true},
		BranchMappings: []BranchMapping{
			{BranchPattern: "main", Environment: "prod", TargetServerIDs: []string{"srv-1", "srv-2"}},
			{BranchPattern: "release/*", Environment: "staging", TargetServerIDs: []string{"srv-3"}},
		},
		UnmatchedPolicy: PolicyIgnore,
	}); err != nil {
		t.Fatalf("save config: %v", err)
	}

	fake := &fakeRunCreator{}
	rc := NewReceiver(db, v, fake)
	return rc, fake, token, secret
}

func pushBody(branch, commit string) []byte {
	return []byte(`{"ref":"refs/heads/` + branch + `","after":"` + commit + `"}`)
}

func TestWebhookPasswordModeCreatesRun(t *testing.T) {
	rc, fake, token, secret := newReceiver(t)
	res, err := rc.Handle(context.Background(), Delivery{
		Token:      token,
		Event:      eventPush,
		TokenHdr:   secret,
		DeliveryID: "d-1",
		RawBody:    pushBody("main", "abc123"),
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !res.Accepted || res.RunID == "" {
		t.Fatalf("expected accepted run, got %+v", res)
	}
	if fake.count() != 1 {
		t.Fatalf("expected 1 run created, got %d", fake.count())
	}
	got := fake.calls[0]
	if got.Branch != "main" || got.Commit != "abc123" {
		t.Fatalf("unexpected run req: %+v", got)
	}
	if got.ResolvedEnvironment != "prod" {
		t.Fatalf("expected resolved env prod, got %q", got.ResolvedEnvironment)
	}
	if len(got.ResolvedTargetServerIDs) != 2 {
		t.Fatalf("expected 2 target servers, got %v", got.ResolvedTargetServerIDs)
	}
	if got.Actor != "gitee" {
		t.Fatalf("expected actor gitee, got %q", got.Actor)
	}
}

func TestWebhookSignatureModeCreatesRun(t *testing.T) {
	rc, fake, token, secret := newReceiver(t)
	// 新鲜 timestamp(秒 epoch),落在防重放窗口内。
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "\n" + secret))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	res, err := rc.Handle(context.Background(), Delivery{
		Token:      token,
		Event:      eventPush,
		TokenHdr:   sig,
		Timestamp:  ts,
		DeliveryID: "d-sig",
		RawBody:    pushBody("main", "deadbeef"),
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !res.Accepted {
		t.Fatalf("expected accepted, got %+v", res)
	}
	if fake.count() != 1 {
		t.Fatalf("expected 1 run, got %d", fake.count())
	}
}

// TestWebhookSignatureReplayRejected 验证防重放:旧 timestamp(超窗)即便签名正确也 401。
func TestWebhookSignatureReplayRejected(t *testing.T) {
	rc, fake, token, secret := newReceiver(t)
	ts := "1700000000" // 2023,远超 5min 窗口
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "\n" + secret))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	_, err := rc.Handle(context.Background(), Delivery{
		Token:      token,
		Event:      eventPush,
		TokenHdr:   sig,
		Timestamp:  ts,
		DeliveryID: "d-replay",
		RawBody:    pushBody("main", "deadbeef"),
	})
	if err != ErrUnauthorized {
		t.Fatalf("旧 timestamp 应 401(防重放), got %v", err)
	}
	if fake.count() != 0 {
		t.Fatalf("重放不应创建运行, got %d", fake.count())
	}
}

// TestWebhookSignatureMissingTimestampRejected 验证签名模式缺失 timestamp → 401。
func TestWebhookSignatureMissingTimestampRejected(t *testing.T) {
	rc, _, token, secret := newReceiver(t)
	// 用空 timestamp 计算的签名(攻击者可构造),但缺失 timestamp 头本身应被拒。
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("\n" + secret))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	_, err := rc.Handle(context.Background(), Delivery{
		Token:      token,
		Event:      eventPush,
		TokenHdr:   sig,
		Timestamp:  "",
		DeliveryID: "d-no-ts",
		RawBody:    pushBody("main", "deadbeef"),
	})
	if err != ErrUnauthorized {
		t.Fatalf("签名模式缺 timestamp 应 401, got %v", err)
	}
}

// TestWebhookTimestampMillisAccepted 验证毫秒 epoch 也被正确解析为新鲜。
func TestWebhookTimestampMillisAccepted(t *testing.T) {
	rc, fake, token, secret := newReceiver(t)
	ts := strconv.FormatInt(time.Now().UnixMilli(), 10) // 13 位毫秒
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "\n" + secret))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	res, err := rc.Handle(context.Background(), Delivery{
		Token:      token,
		Event:      eventPush,
		TokenHdr:   sig,
		Timestamp:  ts,
		DeliveryID: "d-ms",
		RawBody:    pushBody("main", "deadbeef"),
	})
	if err != nil {
		t.Fatalf("Handle(ms ts): %v", err)
	}
	if !res.Accepted || fake.count() != 1 {
		t.Fatalf("毫秒 timestamp 应被接受, res=%+v count=%d", res, fake.count())
	}
}

func TestWebhookWrongSecretUnauthorized(t *testing.T) {
	rc, fake, token, _ := newReceiver(t)
	_, err := rc.Handle(context.Background(), Delivery{
		Token:      token,
		Event:      eventPush,
		TokenHdr:   "whsec_wrong",
		DeliveryID: "d-bad",
		RawBody:    pushBody("main", "x"),
	})
	if err != ErrUnauthorized {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	if fake.count() != 0 {
		t.Fatalf("expected no run on bad secret, got %d", fake.count())
	}
}

func TestWebhookEventNotSubscribed(t *testing.T) {
	rc, fake, token, secret := newReceiver(t)
	// Tag 未勾选(仅 push 开)。
	res, err := rc.Handle(context.Background(), Delivery{
		Token:      token,
		Event:      eventTag,
		TokenHdr:   secret,
		DeliveryID: "d-tag",
		RawBody:    []byte(`{"ref":"refs/tags/v1","after":"t1"}`),
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if res.Accepted || res.Ignored != IgnoredEventNotSubscribed {
		t.Fatalf("expected event_not_subscribed, got %+v", res)
	}
	if fake.count() != 0 {
		t.Fatalf("expected no run, got %d", fake.count())
	}
}

func TestWebhookNoBranchMatchIgnored(t *testing.T) {
	rc, fake, token, secret := newReceiver(t)
	// UnmatchedPolicy=ignore;dev 不匹配任何映射。
	res, err := rc.Handle(context.Background(), Delivery{
		Token:      token,
		Event:      eventPush,
		TokenHdr:   secret,
		DeliveryID: "d-dev",
		RawBody:    pushBody("dev", "c1"),
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if res.Accepted || res.Ignored != IgnoredUnmatchedIgnored {
		t.Fatalf("expected unmatched_ignored, got %+v", res)
	}
	if fake.count() != 0 {
		t.Fatalf("expected no run, got %d", fake.count())
	}
}

func TestWebhookWildcardBranchMatch(t *testing.T) {
	rc, fake, token, secret := newReceiver(t)
	res, err := rc.Handle(context.Background(), Delivery{
		Token:      token,
		Event:      eventPush,
		TokenHdr:   secret,
		DeliveryID: "d-rel",
		RawBody:    pushBody("release/1.2", "r12"),
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !res.Accepted {
		t.Fatalf("expected accepted for release/1.2, got %+v", res)
	}
	if fake.calls[0].ResolvedEnvironment != "staging" {
		t.Fatalf("expected staging env, got %q", fake.calls[0].ResolvedEnvironment)
	}
}

func TestWebhookDuplicateDeliveryIgnored(t *testing.T) {
	rc, fake, token, secret := newReceiver(t)
	d := Delivery{
		Token:      token,
		Event:      eventPush,
		TokenHdr:   secret,
		DeliveryID: "dup-1",
		RawBody:    pushBody("main", "samecommit"),
	}
	first, err := rc.Handle(context.Background(), d)
	if err != nil || !first.Accepted {
		t.Fatalf("first delivery should be accepted: %+v err=%v", first, err)
	}
	second, err := rc.Handle(context.Background(), d)
	if err != nil {
		t.Fatalf("second Handle: %v", err)
	}
	if second.Accepted || second.Ignored != IgnoredDuplicate {
		t.Fatalf("expected duplicate ignored, got %+v", second)
	}
	if fake.count() != 1 {
		t.Fatalf("expected exactly 1 run despite duplicate, got %d", fake.count())
	}
}

// TestDerivedKeyNoColonCollision 验证派生去重键对含 ':' 的分支名不碰撞
// (长度前缀+hash 消歧:不同分段不能产生相同键)。
func TestDerivedKeyNoColonCollision(t *testing.T) {
	// 旧实现 "derived:event:branch:commit" 下,这两组会拼成相同串。
	a := derivedKey("push", "a:b", "c")
	b := derivedKey("push", "a", "b:c")
	if a == b {
		t.Fatalf("含冒号分支名派生键碰撞: %q == %q", a, b)
	}
	// 空 payload(空 branch/commit)与非空也应区分。
	if derivedKey("push", "", "") == derivedKey("push", "x", "") {
		t.Fatalf("空 payload 与非空派生键碰撞")
	}
}

// TestWebhookUnmatchedRecordIdempotent 验证未匹配 record 路径走同一 dedup claim:
// 同 delivery 重复投递不无界灌库(第二次判 duplicate),只入一行。
func TestWebhookUnmatchedRecordIdempotent(t *testing.T) {
	db, _ := testDB(t)
	v := vault.New(db, testMasterKey())
	svc := New(db, v)
	projID := seedProject(t, db)
	ctx := context.Background()
	cfg, err := svc.Get(ctx, projID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	reset, _ := svc.ResetSecret(ctx, projID)
	// Push 订阅,但无任何分支映射 + policy=record(分支必不匹配 → unmatched_recorded)。
	if _, err := svc.Save(ctx, projID, SaveInput{
		Events:          Events{Push: true},
		BranchMappings:  []BranchMapping{},
		UnmatchedPolicy: PolicyRecord,
	}); err != nil {
		t.Fatalf("save: %v", err)
	}
	rc := NewReceiver(db, v, &fakeRunCreator{})
	d := Delivery{
		Token:      cfg.WebhookToken,
		Event:      eventPush,
		TokenHdr:   reset.Secret,
		DeliveryID: "rec-1",
		RawBody:    pushBody("feature/x", "c1"),
	}
	r1, err := rc.Handle(ctx, d)
	if err != nil || r1.Ignored != IgnoredUnmatchedRecorded {
		t.Fatalf("first: %+v err=%v, want unmatched_recorded", r1, err)
	}
	r2, err := rc.Handle(ctx, d)
	if err != nil || r2.Ignored != IgnoredDuplicate {
		t.Fatalf("second(same delivery): %+v err=%v, want duplicate", r2, err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(1) FROM webhook_deliveries WHERE project_id = ?`, projID).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Fatalf("同 delivery 应只入 1 行(防无界灌库), got %d", n)
	}
}

// newTagReleaseReceiver 装配 Receiver + 已配 tag+release 事件 + 分支映射 v*→prod 的项目;
// 返回 token、明文密钥(供 tag/release 上下文与订阅用例复用)。
func newTagReleaseReceiver(t *testing.T) (*Receiver, *fakeRunCreator, string, string) {
	t.Helper()
	db, _ := testDB(t)
	v := vault.New(db, testMasterKey())
	svc := New(db, v)
	projID := seedProject(t, db)

	ctx := context.Background()
	cfg, err := svc.Get(ctx, projID)
	if err != nil {
		t.Fatalf("get config: %v", err)
	}
	token := cfg.WebhookToken

	reset, err := svc.ResetSecret(ctx, projID)
	if err != nil {
		t.Fatalf("reset secret: %v", err)
	}
	secret := reset.Secret

	if _, err := svc.Save(ctx, projID, SaveInput{
		Events: Events{Tag: true, Release: true},
		BranchMappings: []BranchMapping{
			{BranchPattern: "v*", Environment: "prod", TargetServerIDs: []string{"srv-1"}},
		},
		UnmatchedPolicy: PolicyIgnore,
	}); err != nil {
		t.Fatalf("save config: %v", err)
	}

	fake := &fakeRunCreator{}
	rc := NewReceiver(db, v, fake)
	return rc, fake, token, secret
}

// TestWebhookTagPushCarriesTagRefAndCommit 验证 Tag Push Hook 命中后:
// 运行按标签名匹配映射(v1.2.3 → prod),运行分支取项目默认分支 main,标签名落入 Tag,并携带 commit。
func TestWebhookTagPushCarriesTagRefAndCommit(t *testing.T) {
	rc, fake, token, secret := newTagReleaseReceiver(t)
	res, err := rc.Handle(context.Background(), Delivery{
		Token:      token,
		Event:      eventTag,
		TokenHdr:   secret,
		DeliveryID: "d-tagpush",
		RawBody:    []byte(`{"ref":"refs/tags/v1.2.3","after":"tagsha123"}`),
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !res.Accepted || res.RunID == "" {
		t.Fatalf("expected accepted run for tag push, got %+v", res)
	}
	if fake.count() != 1 {
		t.Fatalf("expected 1 run, got %d", fake.count())
	}
	got := fake.calls[0]
	if got.Branch != "main" {
		t.Fatalf("expected default branch main in Branch, got %q", got.Branch)
	}
	if got.Tag != "v1.2.3" {
		t.Fatalf("expected tag v1.2.3 in Tag, got %q", got.Tag)
	}
	if got.Commit != "tagsha123" {
		t.Fatalf("expected commit tagsha123, got %q", got.Commit)
	}
	if got.ResolvedEnvironment != "prod" {
		t.Fatalf("expected env prod via v* mapping, got %q", got.ResolvedEnvironment)
	}
}

func TestWebhookTagPushPrefersCheckoutSHAAndIgnoresDeletion(t *testing.T) {
	rc, fake, token, secret := newTagReleaseReceiver(t)
	const tagObjectSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const commitSHA = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	res, err := rc.Handle(context.Background(), Delivery{
		Token:      token,
		Event:      eventTag,
		TokenHdr:   secret,
		DeliveryID: "d-annotated-tag",
		RawBody:    []byte(`{"ref":"refs/tags/v1.2.3","before":"0000000000000000000000000000000000000000","after":"` + tagObjectSHA + `","checkout_sha":"` + commitSHA + `"}`),
	})
	if err != nil || !res.Accepted {
		t.Fatalf("expected accepted annotated tag run, got %+v err=%v", res, err)
	}
	if got := fake.calls[0]; got.Commit != commitSHA || got.Branch != "main" || got.Tag != "v1.2.3" {
		t.Fatalf("annotated tag run unexpected: %+v", got)
	}

	del, err := rc.Handle(context.Background(), Delivery{
		Token:      token,
		Event:      eventTag,
		TokenHdr:   secret,
		DeliveryID: "d-deleted-tag",
		RawBody:    []byte(`{"ref":"refs/tags/v1.2.3","before":"` + commitSHA + `","after":"0000000000000000000000000000000000000000","checkout_sha":null}`),
	})
	if err != nil {
		t.Fatalf("Handle delete: %v", err)
	}
	if del.Accepted || del.Ignored != IgnoredDeletedRef {
		t.Fatalf("expected deleted_ref ignored, got %+v", del)
	}
	if fake.count() != 1 {
		t.Fatalf("deletion must not create a run, count=%d", fake.count())
	}
}

// TestWebhookReleaseHookCreatesRunWithTagName 验证 Release Hook 命中后:
// 按 release.tag_name 匹配映射,运行分支取默认分支 main,标签名落入 Tag,commit 回退到 target_commitish。
func TestWebhookReleaseHookCreatesRunWithTagName(t *testing.T) {
	rc, fake, token, secret := newTagReleaseReceiver(t)
	res, err := rc.Handle(context.Background(), Delivery{
		Token:      token,
		Event:      eventRelease,
		TokenHdr:   secret,
		DeliveryID: "d-release",
		RawBody:    []byte(`{"action":"published","release":{"tag_name":"v2.0.0","target_commitish":"main"}}`),
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !res.Accepted || res.RunID == "" {
		t.Fatalf("expected accepted run for release, got %+v", res)
	}
	if fake.count() != 1 {
		t.Fatalf("expected 1 run, got %d", fake.count())
	}
	got := fake.calls[0]
	if got.Branch != "main" {
		t.Fatalf("expected default branch main in Branch, got %q", got.Branch)
	}
	if got.Tag != "v2.0.0" {
		t.Fatalf("expected release tag v2.0.0 in Tag, got %q", got.Tag)
	}
	if got.Commit != "main" {
		t.Fatalf("expected commit fallback to target_commitish 'main', got %q", got.Commit)
	}
	if got.ResolvedEnvironment != "prod" {
		t.Fatalf("expected env prod via v* mapping, got %q", got.ResolvedEnvironment)
	}
}

// TestWebhookReleaseNotSubscribed 验证未勾选 Release 时,Release Hook 投递被忽略(不创建运行)。
func TestWebhookReleaseNotSubscribed(t *testing.T) {
	// newReceiver 只开 Push(Release=false)。
	rc, fake, token, secret := newReceiver(t)
	res, err := rc.Handle(context.Background(), Delivery{
		Token:      token,
		Event:      eventRelease,
		TokenHdr:   secret,
		DeliveryID: "d-rel-nosub",
		RawBody:    []byte(`{"release":{"tag_name":"v9","target_commitish":"main"}}`),
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if res.Accepted || res.Ignored != IgnoredEventNotSubscribed {
		t.Fatalf("expected event_not_subscribed, got %+v", res)
	}
	if fake.count() != 0 {
		t.Fatalf("expected no run, got %d", fake.count())
	}
}

func TestWebhookTokenNotFound(t *testing.T) {
	rc, _, _, secret := newReceiver(t)
	_, err := rc.Handle(context.Background(), Delivery{
		Token:    "nonexistent",
		Event:    eventPush,
		TokenHdr: secret,
		RawBody:  pushBody("main", "x"),
	})
	if err != ErrTokenNotFound {
		t.Fatalf("expected ErrTokenNotFound, got %v", err)
	}
}

func TestWebhookVaultUnconfiguredRejects(t *testing.T) {
	db, _ := testDB(t)
	v := vault.New(db, testMasterKey())
	svc := New(db, v)
	projID := seedProject(t, db)
	cfg, err := svc.Get(context.Background(), projID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	// 用未配置 vault 的 Receiver(master key 缺失)→ 验签不可用,明确拒绝。
	rc := NewReceiver(db, vault.New(db, nil), &fakeRunCreator{})
	_, err = rc.Handle(context.Background(), Delivery{
		Token:    cfg.WebhookToken,
		Event:    eventPush,
		TokenHdr: "anything",
		RawBody:  pushBody("main", "x"),
	})
	if err != ErrUnauthorized {
		t.Fatalf("expected ErrUnauthorized when vault unconfigured, got %v", err)
	}
}

func TestGlobMatch(t *testing.T) {
	cases := []struct {
		pattern, s string
		want       bool
	}{
		{"main", "main", true},
		{"main", "master", false},
		{"release/*", "release/1.2", true},
		{"release/*", "release/", true},
		{"release/*", "dev", false},
		{"feature/*-hotfix", "feature/x-hotfix", true},
		{"feature/*-hotfix", "feature/x", false},
		{"*", "anything", true},
	}
	for _, c := range cases {
		if got := globMatch(c.pattern, c.s); got != c.want {
			t.Errorf("globMatch(%q,%q)=%v want %v", c.pattern, c.s, got, c.want)
		}
	}
}

func TestWebhookDebugLogWritesConsoleLogOnlyWhenDebugEnabled(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	rc, _, token, secret := newReceiver(t)
	delivery := func(id string) Delivery {
		return Delivery{Token: token, Event: eventPush, TokenHdr: secret, DeliveryID: id, RawBody: pushBody("main", "abc123")}
	}

	t.Setenv("DEBUG", "")
	if _, err := rc.Handle(context.Background(), delivery("debug-off")); err != nil {
		t.Fatalf("handle with debug off: %v", err)
	}
	if _, err := os.Stat("console.log"); !os.IsNotExist(err) {
		t.Fatalf("console.log should not be written when DEBUG is unset: %v", err)
	}

	t.Setenv("DEBUG", "1")
	if _, err := rc.Handle(context.Background(), delivery("debug-on")); err != nil {
		t.Fatalf("handle with debug on: %v", err)
	}
	raw, err := os.ReadFile("console.log")
	if err != nil {
		t.Fatalf("read console.log: %v", err)
	}
	log := string(raw)
	for _, want := range []string{"[webhook] received", "event=\"Push Hook\"", "delivery=\"debug-on\"", "[webhook] parsed", "branch=\"main\"", "outcome=accepted", "runId=run-1"} {
		if !strings.Contains(log, want) {
			t.Fatalf("console.log missing %q://n%s", want, log)
		}
	}
	if strings.Contains(log, secret) || strings.Contains(log, token) {
		t.Fatalf("console.log leaked webhook secret or token")
	}
}

func TestWebhookProviderSetsRunActor(t *testing.T) {
	rc, fake, token, secret := newReceiver(t)
	res, err := rc.Handle(context.Background(), Delivery{
		Token:      token,
		Provider:   "gitlab",
		Event:      eventPush,
		TokenHdr:   secret,
		DeliveryID: "d-gitlab-actor",
		RawBody:    pushBody("main", "abc123"),
	})
	if err != nil || !res.Accepted {
		t.Fatalf("gitlab handle: %+v err=%v", res, err)
	}
	if got := fake.calls[0].Actor; got != "gitlab" {
		t.Fatalf("expected actor gitlab, got %q", got)
	}
	res, err = rc.Handle(context.Background(), Delivery{
		Token:      token,
		Provider:   "gitee",
		Event:      eventPush,
		TokenHdr:   secret,
		DeliveryID: "d-gitee-actor",
		RawBody:    pushBody("main", "def456"),
	})
	if err != nil || !res.Accepted {
		t.Fatalf("gitee handle: %+v err=%v", res, err)
	}
	if got := fake.calls[1].Actor; got != "gitee" {
		t.Fatalf("expected actor gitee, got %q", got)
	}
}
