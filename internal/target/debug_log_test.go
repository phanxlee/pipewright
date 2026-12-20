package target

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/huangchengsir/pipewright/internal/vault"
)

func TestRemoteStackCommandDebugLog(t *testing.T) {
	db := testDB(t)
	v := vault.New(db, testMasterKey())
	credID := newSSHCred(t, v, "secret-pw")
	dialer := &capturingDialer{res: &ExecResult{
		Stdout:   "node output",
		Stderr:   "key env4-comm-app doesn't exist in node's labels",
		ExitCode: 1,
	}}
	svc := New(db, v, dialer)
	ctx := context.Background()
	stackSrv, err := svc.Create(ctx, CreateInput{Name: "stack-node", Host: "10.0.0.5", User: "deploy", CredentialID: credID, Type: ServerTypeStack})
	if err != nil {
		t.Fatalf("create stack server: %v", err)
	}
	vmSrv, err := svc.Create(ctx, CreateInput{Name: "vm-node", Host: "10.0.0.6", User: "deploy", CredentialID: credID, Type: ServerTypeVM})
	if err != nil {
		t.Fatalf("create vm server: %v", err)
	}

	logPath := filepath.Join(t.TempDir(), "ssh-remote-cmd.log")
	// 未启用时不得创建/写入日志。
	if _, err := svc.Exec(ctx, stackSrv.ID, []string{"docker", "service", "ls"}); err != nil {
		t.Fatalf("Exec before enable: %v", err)
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("disabled debug log created file: %v", err)
	}

	if err := EnableRemoteCmdDebug(logPath); err != nil {
		t.Fatalf("EnableRemoteCmdDebug: %v", err)
	}
	t.Cleanup(DisableRemoteCmdDebug)

	stackCmd := []string{"docker", "node", "update", "--label-rm", "stack", "0-node-env4-022.foo.com"}
	if _, err := svc.Exec(ctx, stackSrv.ID, stackCmd); err != nil {
		t.Fatalf("stack Exec: %v", err)
	}
	// 非 stack 类型节点不记录。
	if _, err := svc.Exec(ctx, vmSrv.ID, []string{"uname", "-s"}); err != nil {
		t.Fatalf("vm Exec: %v", err)
	}
	// 连接/执行错误也要记录(便于 Debug)。
	dialer.err = ErrUnreachable
	if _, err := svc.Exec(ctx, stackSrv.ID, []string{"docker", "service", "ps", "comm-app_app"}); err == nil {
		t.Fatal("expected Exec error")
	}

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read debug log: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, "secret-pw") {
		t.Fatal("debug log leaked SSH credential secret")
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) != 2 {
		t.Fatalf("log lines = %d, want 2: %s", len(lines), text)
	}
	var first remoteCmdDebugRecord
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("unmarshal first log line: %v: %s", err, lines[0])
	}
	if first.ServerID != stackSrv.ID || first.ServerName != "stack-node" || first.ServerType != ServerTypeStack {
		t.Fatalf("first server metadata wrong: %+v", first)
	}
	if first.Address != "deploy@10.0.0.5:22" || !reflect.DeepEqual(first.Command, stackCmd) {
		t.Fatalf("first command wrong: %+v", first)
	}
	if first.ExitCode != 1 || first.OK || first.Stdout != "node output" || !strings.Contains(first.Stderr, "doesn't exist in node's labels") || first.Error != "" {
		t.Fatalf("first result wrong: %+v", first)
	}

	var second remoteCmdDebugRecord
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatalf("unmarshal second log line: %v: %s", err, lines[1])
	}
	if second.ServerID != stackSrv.ID || !reflect.DeepEqual(second.Command, []string{"docker", "service", "ps", "comm-app_app"}) {
		t.Fatalf("second command wrong: %+v", second)
	}
	if second.OK || !strings.Contains(second.Error, "unreachable") {
		t.Fatalf("second error entry wrong: %+v", second)
	}

	// 关闭后不再写入。
	DisableRemoteCmdDebug()
	dialer.err = nil
	if _, err := svc.Exec(ctx, stackSrv.ID, []string{"docker", "stack", "ls"}); err != nil {
		t.Fatalf("Exec after disable: %v", err)
	}
	after, err := os.ReadFile(logPath)
	if err != nil || string(after) != text {
		t.Fatalf("log changed after disable: err=%v diff=%q", err, string(after))
	}
}
