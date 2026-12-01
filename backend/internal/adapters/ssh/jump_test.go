package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	cryptossh "golang.org/x/crypto/ssh"
)

func TestDialSSHJump(t *testing.T) {
	for _, tc := range []struct {
		name, wantError string
		change          func(target, jump *DialRequest)
	}{
		{name: "success"},
		{name: "jump key", wantError: "连接 SSH 跳板失败", change: func(target, jump *DialRequest) {
			jump.ExpectedHostFingerprint = target.ExpectedHostFingerprint
		}},
		{name: "target key", wantError: "连接目标 SSH 失败", change: func(target, jump *DialRequest) {
			target.ExpectedHostFingerprint = jump.ExpectedHostFingerprint
		}},
		{name: "forwarding denied", wantError: "SSH 跳板无法转发到目标", change: func(target, jump *DialRequest) {
			target.Host = "denied.internal"
		}},
		{name: "target authentication", wantError: "连接目标 SSH 失败", change: func(target, jump *DialRequest) {
			target.Credential = jump.Credential
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target, _ := startJumpTestSSH(t, "target", serveJumpTestSession)
			destination := net.JoinHostPort(target.Host, fmt.Sprint(target.Port))
			jump, jumpDone := startJumpTestSSH(t, "jump", forwardJumpTestTo(destination))
			target.Host = "target.internal"
			target.Jump = &jump
			wantFingerprint := target.ExpectedHostFingerprint
			if tc.change != nil {
				tc.change(&target, &jump)
			}
			result, err := Dial(context.Background(), target)
			if tc.wantError != "" {
				if err == nil {
					result.Client.Close()
					t.Fatal("dial unexpectedly succeeded")
				}
				if !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("error = %v, want %q", err, tc.wantError)
				}
				if tc.name == "target key" && result.ObservedHostFingerprint != wantFingerprint {
					t.Fatalf("observed target = %q, want %q", result.ObservedHostFingerprint, wantFingerprint)
				}
				if tc.name == "jump key" && result.ObservedHostFingerprint != "" {
					t.Fatalf("jump key was reported as target key: %q", result.ObservedHostFingerprint)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				defer result.Client.Close()
				session, err := result.Client.NewSession()
				if err != nil {
					t.Fatal(err)
				}
				output, err := session.Output("probe")
				if err != nil || string(output) != "target" || result.ObservedHostFingerprint != wantFingerprint {
					t.Fatalf("target output=%q key=%q error=%v", output, result.ObservedHostFingerprint, err)
				}
				_ = result.Client.Close()
			}
			assertJumpTestClosed(t, jumpDone)
		})
	}
}

func TestDialSSHJumpCancellationClosesJumpDuringTargetHandshake(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	jump, jumpDone := startJumpTestSSH(t, "jump", forwardJumpTestTo(listener.Addr().String()))
	target := DialRequest{Host: "target.internal", Port: listener.Addr().(*net.TCPAddr).Port, User: "target", Credential: "password-target", Jump: &jump}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		dialed, err := Dial(ctx, target)
		if err == nil {
			dialed.Client.Close()
		}
		result <- err
	}()
	// The SSH client sends its version string before waiting for the target.
	// Observe it on the forwarded connection to prove the handshake is pending.
	if err := listener.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	version := make([]byte, 4)
	if _, err := io.ReadFull(conn, version); err != nil || string(version) != "SSH-" {
		t.Fatalf("target handshake=%q error=%v", version, err)
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error=%v, want canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("target handshake did not cancel")
	}
	assertJumpTestClosed(t, jumpDone)
}

func assertJumpTestClosed(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("jump connection remained open")
	}
}

func startJumpTestSSH(t *testing.T, user string, handle func(cryptossh.NewChannel)) (DialRequest, <-chan struct{}) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := cryptossh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	password := "password-" + user
	cfg := &cryptossh.ServerConfig{PasswordCallback: func(conn cryptossh.ConnMetadata, given []byte) (*cryptossh.Permissions, error) {
		if conn.User() != user || string(given) != password {
			return nil, errors.New("bad credential")
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	done := make(chan struct{})
	go func() {
		defer close(done)
		raw, err := listener.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		conn, channels, requests, err := cryptossh.NewServerConn(raw, cfg)
		if err != nil {
			return
		}
		defer conn.Close()
		go cryptossh.DiscardRequests(requests)
		for channel := range channels {
			go handle(channel)
		}
	}()
	return DialRequest{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, User: user, Credential: password, ExpectedHostFingerprint: cryptossh.FingerprintSHA256(signer.PublicKey()), Timeout: 5 * time.Second}, done
}

func forwardJumpTestTo(destination string) func(cryptossh.NewChannel) {
	return func(channel cryptossh.NewChannel) {
		var address struct {
			Host       string
			Port       uint32
			OriginHost string
			OriginPort uint32
		}
		if channel.ChannelType() != "direct-tcpip" || cryptossh.Unmarshal(channel.ExtraData(), &address) != nil || address.Host != "target.internal" {
			_ = channel.Reject(cryptossh.Prohibited, "forwarding denied")
			return
		}
		_, expectedPort, _ := net.SplitHostPort(destination)
		if fmt.Sprint(address.Port) != expectedPort {
			_ = channel.Reject(cryptossh.Prohibited, "invalid target port")
			return
		}
		target, err := net.DialTimeout("tcp", destination, time.Second)
		if err != nil {
			_ = channel.Reject(cryptossh.ConnectionFailed, "target unavailable")
			return
		}
		defer target.Close()
		stream, requests, err := channel.Accept()
		if err != nil {
			return
		}
		defer stream.Close()
		go cryptossh.DiscardRequests(requests)
		go func() { _, _ = io.Copy(stream, target); _ = stream.CloseWrite() }()
		_, _ = io.Copy(target, stream)
	}
}

func serveJumpTestSession(channel cryptossh.NewChannel) {
	if channel.ChannelType() != "session" {
		_ = channel.Reject(cryptossh.Prohibited, "expected session")
		return
	}
	session, requests, err := channel.Accept()
	if err != nil {
		return
	}
	defer session.Close()
	for request := range requests {
		_ = request.Reply(request.Type == "exec", nil)
		if request.Type == "exec" {
			_, _ = session.Write([]byte("target"))
			_, _ = session.SendRequest("exit-status", false, cryptossh.Marshal(struct{ Status uint32 }{0}))
			return
		}
	}
}
