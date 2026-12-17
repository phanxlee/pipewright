package target

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"
)

// probeDialTimeout bounds a single availability probe (SYN/connect + optional
// fallback). It is intentionally short: this is a status probe, not a job.
const probeDialTimeout = 3 * time.Second

// ProbeResult is the lightweight availability probe result. Unlike TestResult
// it never logs in over SSH and never reads credentials.
type ProbeResult struct {
	OK        bool
	LatencyMs int64
	// Err is a human-readable reason when OK is false; never contains secrets.
	Err string
}

// Probe checks whether a registered server's TCP port is open using a
// half-open SYN scan (same idea as `nmap -sS -p <port> --open <host>`),
// falling back to a TCP connect only when raw sockets are unavailable.
// SSH authentication/login and command execution are never performed.
func (s *service) Probe(ctx context.Context, id string) (*ProbeResult, error) {
	// Read-only status probing only needs visibility of the server row; it does
	// not require server.use / credential.use because no SSH login happens.
	srv, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	res := s.probeLimited(ctx, srv)
	return &res, nil
}

const (
	probeConcurrency = 4
	probeCooldown    = 5 * time.Second
)

// probeEntry is per target:port: concurrent callers share one in-flight probe
// and repeated calls within probeCooldown reuse the cached result, preventing
// browser tabs / concurrent requests from amplifying SYN traffic.
type probeEntry struct {
	ready  chan struct{}
	at     time.Time
	has    bool
	result ProbeResult
}

func (s *service) probeLimited(ctx context.Context, srv *Server) ProbeResult {
	key := strings.ToLower(strings.TrimSpace(srv.Host)) + ":" + strconv.Itoa(srv.Port)
	s.probeMu.Lock()
	if s.probeEntries == nil {
		s.probeEntries = map[string]*probeEntry{}
	}
	if s.probeSem == nil {
		s.probeSem = make(chan struct{}, probeConcurrency)
	}
	e := s.probeEntries[key]
	if e == nil {
		e = &probeEntry{}
		s.probeEntries[key] = e
	}
	if e.ready != nil {
		wait := e.ready
		s.probeMu.Unlock()
		select {
		case <-wait:
			s.probeMu.Lock()
			res := e.result
			s.probeMu.Unlock()
			return res
		case <-ctx.Done():
			return ProbeResult{OK: false, Err: "探测已取消"}
		}
	}
	if e.has && time.Since(e.at) < probeCooldown {
		res := e.result
		s.probeMu.Unlock()
		return res
	}
	ready := make(chan struct{})
	e.ready = ready
	sem := s.probeSem
	s.probeMu.Unlock()

	// Bound total concurrent probes so a large server inventory is scanned in
	// small waves, never as a burst.
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		s.probeMu.Lock()
		if e.ready == ready {
			e.ready = nil
			close(ready)
		}
		s.probeMu.Unlock()
		return ProbeResult{OK: false, Err: "探测已取消"}
	}

	start := time.Now()
	open, probeErr := probeTCPService(ctx, srv.Host, srv.Port, probeDialTimeout)
	latency := time.Since(start).Milliseconds()
	var res ProbeResult
	switch {
	case probeErr != nil:
		res = ProbeResult{OK: false, LatencyMs: latency, Err: probeErrMessage(probeErr)}
	case !open:
		res = ProbeResult{OK: false, LatencyMs: latency, Err: "目标端口未开放"}
	default:
		res = ProbeResult{OK: true, LatencyMs: latency}
	}
	<-sem
	s.probeMu.Lock()
	if e.ready == ready {
		e.ready = nil
		e.at = time.Now()
		e.has = true
		e.result = res
		close(ready)
	}
	s.probeMu.Unlock()
	return res
}

func probeTCPService(ctx context.Context, host string, port int, timeout time.Duration) (bool, error) {
	host = strings.TrimSpace(host)
	if host == "" || port < 1 || port > 65535 {
		return false, errors.New("invalid target")
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ips, err := net.DefaultResolver.LookupIP(probeCtx, "ip4", host)
	if err == nil && len(ips) > 0 {
		dst := ips[0].To4()
		if dst != nil {
			open, synErr := synProbeTCP(probeCtx, dst, port, timeout)
			if synErr == nil {
				return open, nil
			}
			if !errors.Is(synErr, errSynUnavailable) && !errors.Is(synErr, errSynNotPermitted) {
				return false, synErr
			}
		}
	}
	// IPv6-only hosts or environments without raw-socket privileges fall back
	// to a plain TCP connect. This never performs an SSH handshake or login.
	return probeTCPConnect(probeCtx, host, port, timeout)
}

func probeTCPConnect(ctx context.Context, host string, port int, timeout time.Duration) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	addr := net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port))
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(dialCtx, "tcp", addr)
	if err != nil {
		return false, err
	}
	_ = conn.Close()
	return true, nil
}

func probeErrMessage(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, errSynTimeout):
		return "连接超时"
	case errors.Is(err, errSynNotPermitted):
		return "无法执行 SYN 探测"
	case errors.Is(err, errSynUnavailable):
		return "无法连接服务器:端口未开放、主机不可达或超时"
	default:
		return "无法连接服务器:端口未开放、主机不可达或超时"
	}
}
