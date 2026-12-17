//go:build !linux

package target

import (
	"context"
	"errors"
	"net"
	"time"
)

var (
	errSynUnavailable  = errors.New("syn probe unavailable")
	errSynNotPermitted = errors.New("syn probe permission denied")
	errSynTimeout      = errors.New("syn probe timeout")
)

// synProbeTCP is only implemented on Linux with raw sockets (CAP_NET_RAW).
// Other platforms use the plain TCP-connect fallback in probe.go.
func synProbeTCP(context.Context, net.IP, int, time.Duration) (bool, error) {
	return false, errSynUnavailable
}
