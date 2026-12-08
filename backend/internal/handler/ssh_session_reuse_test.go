package handler

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	sshadapter "github.com/zerodenet/zboard/backend/internal/adapters/ssh"
	"github.com/zerodenet/zboard/backend/internal/model"
	"golang.org/x/crypto/ssh"
)

func startCountingSSHServer(t *testing.T, handler func(cmd string, ch ssh.Channel) uint32) (host string, port int, accepts *atomic.Int32) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	accepts = &atomic.Int32{}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			accepts.Add(1)
			go func(raw net.Conn) {
				defer raw.Close()
				server, channels, reqs, err := ssh.NewServerConn(raw, cfg)
				if err != nil {
					return
				}
				defer server.Close()
				go ssh.DiscardRequests(reqs)
				for ch := range channels {
					if ch.ChannelType() != "session" {
						_ = ch.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					stream, creqs, err := ch.Accept()
					if err != nil {
						return
					}
					go func(s ssh.Channel, requests <-chan *ssh.Request) {
						defer s.Close()
						for req := range requests {
							if req.Type != "exec" || len(req.Payload) < 4 {
								_ = req.Reply(false, nil)
								continue
							}
							cmdLen := binary.BigEndian.Uint32(req.Payload[:4])
							cmd := string(req.Payload[4 : 4+cmdLen])
							_ = req.Reply(true, nil)
							exitCode := handler(cmd, s)
							var status [4]byte
							binary.BigEndian.PutUint32(status[:], exitCode)
							_, _ = s.SendRequest("exit-status", false, status[:])
							return
						}
					}(stream, creqs)
				}
			}(conn)
		}
	}()
	h, pStr, _ := net.SplitHostPort(listener.Addr().String())
	p, _ := strconv.Atoi(pStr)
	return h, p, accepts
}

func TestSharedNodeSSHReusesSingleConnectionAcrossSteps(t *testing.T) {
	host, port, accepts := startCountingSSHServer(t, func(cmd string, ch ssh.Channel) uint32 {
		if cmd == "fail-exit" {
			_, _ = ch.Write([]byte("non-zero"))
			return 1
		}
		_, _ = ch.Write([]byte("ok:" + cmd))
		return 0
	})

	node := model.Node{ID: 42, SSHHost: host, SSHPort: port, SSHUser: "root"}
	dialSession := func(ctx context.Context) (*sshadapter.RemoteSession, error) {
		cfg := &ssh.ClientConfig{
			User:            node.SSHUser,
			HostKeyCallback: ssh.InsecureIgnoreHostKey(),
			Timeout:         5 * time.Second,
		}
		client, err := ssh.Dial("tcp", net.JoinHostPort(node.SSHHost, strconv.Itoa(node.SSHPort)), cfg)
		if err != nil {
			return nil, err
		}
		return sshadapter.NewRemoteSession(client, func(command string, _ bool) (string, string, bool, error) {
			return command, "", false, nil
		}), nil
	}

	ctx, release := withSharedNodeSSH(t.Context(), node.ID)
	defer release()

	// Re-entrant wrapping preserves the same shared lease.
	nestedCtx, nestedRelease := withSharedNodeSSH(ctx, node.ID)
	defer nestedRelease()

	lease := sharedNodeSSHFromContext(nestedCtx, node.ID)
	if lease == nil {
		t.Fatal("expected shared SSH lease in context")
	}

	for _, cmd := range []string{"step-probe", "step-publish", "step-reconcile"} {
		borrowed, err := lease.borrow(nestedCtx, node, dialSession)
		if err != nil {
			t.Fatalf("%s borrow error: %v", cmd, err)
		}
		out, err := borrowed.Run(cmd, false)
		if err != nil || out != "ok:"+cmd {
			t.Fatalf("%s run got out=%q err=%v", cmd, out, err)
		}
		_ = borrowed.Close()
	}

	// Non-zero exit status from a shell command must NOT invalidate the shared SSH transport.
	borrowed, err := lease.borrow(nestedCtx, node, dialSession)
	if err != nil {
		t.Fatalf("exit-error borrow: %v", err)
	}
	if _, err := borrowed.Run("fail-exit", false); err == nil {
		t.Fatal("expected non-zero exit error")
	}
	_ = borrowed.Close()

	// Subsequent step still reuses the exact same SSH connection.
	borrowed, err = lease.borrow(nestedCtx, node, dialSession)
	if err != nil {
		t.Fatalf("post-exit borrow: %v", err)
	}
	if out, err := borrowed.Run("step-after-exit", false); err != nil || out != "ok:step-after-exit" {
		t.Fatalf("post-exit run got out=%q err=%v", out, err)
	}
	_ = borrowed.Close()

	if got := accepts.Load(); got != 1 {
		t.Fatalf("expected exactly 1 SSH connection across 5 steps, got %d", got)
	}

	// Changing SSH endpoint metadata forces a fresh dial cleanly.
	updatedNode := node
	updatedNode.SSHUser = "ops"
	borrowed, err = lease.borrow(nestedCtx, updatedNode, dialSession)
	if err != nil {
		t.Fatalf("updated-endpoint borrow: %v", err)
	}
	if out, err := borrowed.Run("step-new-user", false); err != nil || out != "ok:step-new-user" {
		t.Fatalf("updated-endpoint run got out=%q err=%v", out, err)
	}
	_ = borrowed.Close()
	if got := accepts.Load(); got != 2 {
		t.Fatalf("expected 2nd SSH connection after endpoint change, got %d", got)
	}
}

func TestSharedNodeSSHExpiresOnIdleAndMaxLifetime(t *testing.T) {
	host, port, accepts := startCountingSSHServer(t, func(cmd string, ch ssh.Channel) uint32 {
		_, _ = ch.Write([]byte("ok:" + cmd))
		return 0
	})
	node := model.Node{ID: 43, SSHHost: host, SSHPort: port, SSHUser: "root"}
	dialSession := func(ctx context.Context) (*sshadapter.RemoteSession, error) {
		cfg := &ssh.ClientConfig{
			User:            node.SSHUser,
			HostKeyCallback: ssh.InsecureIgnoreHostKey(),
			Timeout:         5 * time.Second,
		}
		client, err := ssh.Dial("tcp", net.JoinHostPort(node.SSHHost, strconv.Itoa(node.SSHPort)), cfg)
		if err != nil {
			return nil, err
		}
		return sshadapter.NewRemoteSession(client, func(command string, _ bool) (string, string, bool, error) {
			return command, "", false, nil
		}), nil
	}

	ctx, release := withSharedNodeSSH(t.Context(), node.ID)
	defer release()
	lease := sharedNodeSSHFromContext(ctx, node.ID)
	lease.idleTimeout = 40 * time.Millisecond
	lease.maxLifetime = 120 * time.Millisecond

	// Step 1 dials connection #1, then closes borrow -> idle timer closes it after 40ms.
	b1, err := lease.borrow(ctx, node, dialSession)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b1.Run("first", false); err != nil {
		t.Fatal(err)
	}
	_ = b1.Close()

	time.Sleep(80 * time.Millisecond)

	// Step 2 must dial connection #2 because #1 was auto-closed on idle timeout.
	b2, err := lease.borrow(ctx, node, dialSession)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b2.Run("second", false); err != nil {
		t.Fatal(err)
	}
	_ = b2.Close()

	if got := accepts.Load(); got != 2 {
		t.Fatalf("expected idle expiry to trigger a fresh dial (2 accepts), got %d", got)
	}

	// Keep borrowing past maxLifetime with short gaps (< idleTimeout): connection must rotate.
	lease.idleTimeout = 500 * time.Millisecond
	lease.maxLifetime = 60 * time.Millisecond
	time.Sleep(80 * time.Millisecond)

	b3, err := lease.borrow(ctx, node, dialSession)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b3.Run("third", false); err != nil {
		t.Fatal(err)
	}
	_ = b3.Close()

	if got := accepts.Load(); got != 3 {
		t.Fatalf("expected maxLifetime expiry to rotate SSH connection (3 accepts), got %d", got)
	}
}
