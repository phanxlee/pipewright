package target

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"
)

// remote cmd debug 日志:仅当进程启动时 DEBUG=1,由 main 调 EnableRemoteCmdDebug 开启。
// 只记录 type=stack 的已登记服务器上经 Exec 执行的远端命令(含结果),写入
// ssh-remote-cmd.log(JSON lines);不包含 SSH 凭据/私钥/口令。
const remoteCmdDebugOutMax = 16 << 10

type remoteCmdDebugRecord struct {
	Time       string   `json:"time"`
	ServerID   string   `json:"serverId"`
	ServerName string   `json:"serverName"`
	ServerType string   `json:"serverType"`
	Address    string   `json:"address"`
	Command    []string `json:"command"`
	ExitCode   int      `json:"exitCode"`
	OK         bool     `json:"ok"`
	Stdout     string   `json:"stdout,omitempty"`
	Stderr     string   `json:"stderr,omitempty"`
	Error      string   `json:"error,omitempty"`
	DurationMs int64    `json:"durationMs"`
}

type remoteCmdDebugLogger struct {
	mu   sync.Mutex
	file *os.File
}

var remoteCmdDebugSink remoteCmdDebugLogger

// EnableRemoteCmdDebug 以追加模式打开远端命令 Debug 日志文件(0600)。
// 仅在进程启动时调用一次;后续运行期不重新读取环境变量。
func EnableRemoteCmdDebug(path string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	remoteCmdDebugSink.mu.Lock()
	old := remoteCmdDebugSink.file
	remoteCmdDebugSink.file = f
	remoteCmdDebugSink.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	return nil
}

// DisableRemoteCmdDebug 关闭并清空 Debug 日志(测试清理/退出用)。
func DisableRemoteCmdDebug() {
	remoteCmdDebugSink.mu.Lock()
	old := remoteCmdDebugSink.file
	remoteCmdDebugSink.file = nil
	remoteCmdDebugSink.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

func debugTruncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…(truncated)"
}

func logRemoteStackCommand(srv *Server, cmd []string, res *ExecResult, runErr error, elapsed time.Duration) {
	remoteCmdDebugSink.mu.Lock()
	defer remoteCmdDebugSink.mu.Unlock()
	if remoteCmdDebugSink.file == nil {
		return
	}
	rec := remoteCmdDebugRecord{
		Time:       time.Now().UTC().Format(time.RFC3339Nano),
		ServerID:   srv.ID,
		ServerName: srv.Name,
		ServerType: srv.Type,
		Address:    fmt.Sprintf("%s@%s:%d", srv.User, srv.Host, srv.Port),
		Command:    append([]string(nil), cmd...),
		DurationMs: elapsed.Milliseconds(),
	}
	if res != nil {
		rec.ExitCode = res.ExitCode
		rec.Stdout = debugTruncate(res.Stdout, remoteCmdDebugOutMax)
		rec.Stderr = debugTruncate(res.Stderr, remoteCmdDebugOutMax)
	}
	if runErr != nil {
		rec.Error = debugTruncate(runErr.Error(), 2048)
	} else {
		rec.OK = res != nil && res.ExitCode == 0
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	_, _ = remoteCmdDebugSink.file.Write(append(line, '\n'))
}
