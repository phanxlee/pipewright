//go:build linux

package target

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"hash/fnv"
	"net"
	"syscall"
	"time"
)

var (
	errSynUnavailable  = errors.New("syn probe unavailable")
	errSynNotPermitted = errors.New("syn probe permission denied")
	errSynTimeout      = errors.New("syn probe timeout")
)

// synProbeTCP performs a half-open TCP SYN scan: it sends a SYN packet and
// waits for SYN-ACK (open) or RST (closed), then sends RST after SYN-ACK so
// the kernel never completes the handshake and sshd never sees an accepted
// connection/login. Requires CAP_NET_RAW (root/Linux container usually has it);
// callers fall back to a plain TCP connect if raw sockets are unavailable.
func synProbeTCP(ctx context.Context, dst net.IP, port int, timeout time.Duration) (bool, error) {
	dst4 := dst.To4()
	if dst4 == nil || port < 1 || port > 65535 {
		return false, errSynUnavailable
	}
	src4, err := localIPv4For(ctx, dst4, timeout)
	if err != nil {
		return false, errSynUnavailable
	}
	srcPort, seq := probeTuple(dst4, port)
	synPkt := buildTCPPacket(src4, dst4, srcPort, port, seq, 0, tcpFlagSYN, 64240)

	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_RAW, syscall.IPPROTO_TCP)
	if err != nil {
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPROTONOSUPPORT) || errors.Is(err, syscall.EAFNOSUPPORT) {
			return false, errSynNotPermitted
		}
		return false, errSynUnavailable
	}
	defer func() { _ = syscall.Close(fd) }()
	if err := syscall.SetsockoptInt(fd, syscall.IPPROTO_IP, syscall.IP_HDRINCL, 1); err != nil {
		return false, errSynNotPermitted
	}

	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	if err := sendRawIPv4(fd, synPkt, dst4, port); err != nil {
		return false, errSynNotPermitted
	}

	// Short receive timeout lets us honor context cancellation and retry windows.
	tv := syscall.NsecToTimeval((100 * time.Millisecond).Nanoseconds())
	_ = syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv)
	buf := make([]byte, 4096)
	for {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if time.Now().After(deadline) {
			return false, errSynTimeout
		}
		n, _, rerr := syscall.Recvfrom(fd, buf, 0)
		if rerr != nil {
			if errors.Is(rerr, syscall.EAGAIN) || errors.Is(rerr, syscall.EWOULDBLOCK) || errors.Is(rerr, syscall.EINTR) {
				continue
			}
			return false, errSynTimeout
		}
		if n < 20 {
			continue
		}
		ihl := int(buf[0]&0x0f) * 4
		if buf[0]>>4 != 4 || ihl < 20 || n < ihl+20 || buf[9] != syscall.IPPROTO_TCP {
			continue
		}
		// Raw IP sockets include the IPv4 header; only accept the response from
		// our intended destination to our chosen source port.
		if !bytes.Equal(buf[12:16], dst4) || !bytes.Equal(buf[16:20], src4) {
			continue
		}
		tcp := buf[ihl:]
		if int(binary.BigEndian.Uint16(tcp[0:2])) != port || int(binary.BigEndian.Uint16(tcp[2:4])) != srcPort {
			continue
		}
		flags := tcp[13]
		if flags&tcpFlagSYN != 0 && flags&tcpFlagACK != 0 {
			// Send RST with seq=server ACK to tear down the half-open entry.
			ack := binary.BigEndian.Uint32(tcp[8:12])
			rst := buildTCPPacket(src4, dst4, srcPort, port, ack, 0, tcpFlagRST, 0)
			_ = sendRawIPv4(fd, rst, dst4, port)
			return true, nil
		}
		if flags&tcpFlagRST != 0 {
			return false, nil
		}
	}
}

const (
	tcpFlagSYN = 0x02
	tcpFlagRST = 0x04
	tcpFlagACK = 0x10
)

func localIPv4For(ctx context.Context, dst net.IP, timeout time.Duration) (net.IP, error) {
	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, "udp4", net.JoinHostPort(dst.String(), "9"))
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	udp, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return nil, errors.New("no local IPv4")
	}
	ip := udp.IP.To4()
	if ip == nil {
		return nil, errors.New("no local IPv4")
	}
	return append(net.IP(nil), ip...), nil
}

func sendRawIPv4(fd int, pkt []byte, dst net.IP, port int) error {
	var addr [4]byte
	copy(addr[:], dst.To4())
	return syscall.Sendto(fd, pkt, 0, &syscall.SockaddrInet4{Port: port, Addr: addr})
}

func buildTCPPacket(src, dst net.IP, srcPort, dstPort int, seq, ack uint32, flags byte, window uint16) []byte {
	src4, dst4 := src.To4(), dst.To4()
	packet := make([]byte, 20+20)
	// IPv4 header
	packet[0] = 0x45
	binary.BigEndian.PutUint16(packet[2:4], 40)
	binary.BigEndian.PutUint16(packet[4:6], randomUint16())
	binary.BigEndian.PutUint16(packet[6:8], 0x4000) // DF
	packet[8] = 64
	packet[9] = syscall.IPPROTO_TCP
	copy(packet[12:16], src4)
	copy(packet[16:20], dst4)
	binary.BigEndian.PutUint16(packet[10:12], checksum(packet[:20]))

	// TCP header
	tcp := packet[20:]
	binary.BigEndian.PutUint16(tcp[0:2], uint16(srcPort))
	binary.BigEndian.PutUint16(tcp[2:4], uint16(dstPort))
	binary.BigEndian.PutUint32(tcp[4:8], seq)
	binary.BigEndian.PutUint32(tcp[8:12], ack)
	tcp[12] = 5 << 4
	tcp[13] = flags
	binary.BigEndian.PutUint16(tcp[14:16], window)
	// checksum over pseudo-header + TCP header
	pseudo := make([]byte, 12, 12+len(tcp))
	copy(pseudo[0:4], src4)
	copy(pseudo[4:8], dst4)
	pseudo[9] = syscall.IPPROTO_TCP
	binary.BigEndian.PutUint16(pseudo[10:12], uint16(len(tcp)))
	pseudo = append(pseudo, tcp...)
	binary.BigEndian.PutUint16(tcp[16:18], checksum(pseudo))
	return packet
}

func checksum(data []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(data); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(data[i : i+2]))
	}
	if len(data)%2 == 1 {
		sum += uint32(data[len(data)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

// probeTuple returns a stable (srcPort, seq) per destination so repeated
// probes of a filtered/unanswered target reuse the same 4-tuple. The target
// then sees them as duplicate SYNs for one SYN_RECV entry instead of creating
// many half-open entries (SYN-flood-like buildup). Once SYN-ACK arrives we RST.
func probeTuple(dst net.IP, port int) (int, uint32) {
	h := fnv.New32a()
	_, _ = h.Write(dst.To4())
	var p [2]byte
	binary.BigEndian.PutUint16(p[:], uint16(port))
	_, _ = h.Write(p[:])
	a := h.Sum32()
	h.Reset()
	_, _ = h.Write(dst.To4())
	_, _ = h.Write(p[:])
	_, _ = h.Write([]byte("seq"))
	b := h.Sum32()
	return 40000 + int(a%20000), b
}

func randomUint16() uint16 {
	var b [2]byte
	_, _ = rand.Read(b[:])
	return binary.BigEndian.Uint16(b[:])
}
