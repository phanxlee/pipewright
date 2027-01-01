// Package consolelog writes diagnostic lines to ./console.log in the process
// working directory. It is intentionally file-only: runtime console output is
// not used for these diagnostics.
package consolelog

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

var mu sync.Mutex

// Printf appends one timestamped line to console.log. Errors are ignored so
// diagnostics can never block the request path.
func Printf(format string, args ...any) {
	line := time.Now().UTC().Format(time.RFC3339Nano) + " " + fmt.Sprintf(format, args...) + "\n"
	mu.Lock()
	defer mu.Unlock()
	f, err := os.OpenFile("console.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = f.WriteString(line)
}

// Debugf writes like Printf only when the process environment has DEBUG=1.
func Debugf(format string, args ...any) {
	if strings.TrimSpace(os.Getenv("DEBUG")) != "1" {
		return
	}
	Printf(format, args...)
}
