package target

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// multiFactorSSHFixture 模拟 sshd 配置 AuthenticationMethods publickey,keyboard-interactive:
// 公钥验签通过后返回 partial success,要求继续完成 keyboard-interactive。
// requirePrompt=false 对应 PAM 按来源 IP 跳过 google_authenticator 后零提示直接通过。
func multiFactorSSHFixture(t *testing.T, requirePrompt bool) (string, string) {
	t.Helper()
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	_, clientPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	clientBlock, err := ssh.MarshalPrivateKey(clientPriv, "")
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := string(pem.EncodeToMemory(clientBlock))

	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			return nil, nil
		},
		VerifiedPublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey, perms *ssh.Permissions, signatureAlgorithm string) (*ssh.Permissions, error) {
			return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{
				KeyboardInteractiveCallback: func(conn ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
					if requirePrompt {
						if _, err := challenge("Google Authenticator", "Enter verification code", []string{"Verification code: "}, []bool{false}); err != nil {
							return nil, err
						}
						return nil, errors.New("unexpected interactive answer")
					}
					if _, err := challenge("", "", []string{}, []bool{}); err != nil {
						return nil, err
					}
					return nil, nil
				},
			}}
		},
	}
	cfg.AddHostKey(hostSigner)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		server, chans, reqs, err := ssh.NewServerConn(conn, cfg)
		if err != nil {
			return
		}
		defer server.Close()
		go ssh.DiscardRequests(reqs)
		for next := range chans {
			if next.ChannelType() != "session" {
				_ = next.Reject(ssh.UnknownChannelType, "no")
				continue
			}
			ch, requests, err := next.Accept()
			if err != nil {
				return
			}
			for req := range requests {
				if req.Type != "exec" {
					_ = req.Reply(false, nil)
					continue
				}
				_ = req.Reply(true, nil)
				_, _ = io.WriteString(ch, "ok\n")
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
				_ = ch.Close()
			}
			_ = ch.Close()
		}
	}()
	return listener.Addr().String(), keyPEM
}

func TestSSHPublicKeyThenKeyboardInteractiveZeroPrompt(t *testing.T) {
	addr, keyPEM := multiFactorSSHFixture(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := (sshDialer{}).Run(ctx, addr, SSHConfig{User: "root", PrivateKey: keyPEM}, []string{"test", "-f", "/tmp/compose.yaml"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 0 || res.Stdout != "ok\n" {
		t.Fatalf("result = %+v, want exit 0 and stdout ok", res)
	}
}

func TestSSHPublicKeyThenKeyboardInteractivePromptFailsAsAuth(t *testing.T) {
	addr, keyPEM := multiFactorSSHFixture(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := (sshDialer{}).Run(ctx, addr, SSHConfig{User: "root", PrivateKey: keyPEM}, []string{"true"})
	if err == nil {
		t.Fatal("want auth error when keyboard-interactive requires input")
	}
	if !errors.Is(err, ErrAuth) || !errors.Is(err, ErrNotStarted) {
		t.Fatalf("err = %v, want NotStarted(ErrAuth)", err)
	}
}
