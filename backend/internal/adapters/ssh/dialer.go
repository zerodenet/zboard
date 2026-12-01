package ssh

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	cryptossh "golang.org/x/crypto/ssh"
)

const (
	AuthPassword   = "password"
	AuthPrivateKey = "private_key"
)

type DialRequest struct {
	Jump                    *DialRequest
	Host                    string
	Port                    int
	User                    string
	AuthMethod              string
	Credential              string
	PrivateKeyPassphrase    string
	ExpectedHostFingerprint string
	Timeout                 time.Duration
}

type DialResult struct {
	Client                  *cryptossh.Client
	ObservedHostFingerprint string
	Elapsed                 time.Duration
}

func Dial(ctx context.Context, request DialRequest) (DialResult, error) {
	if request.Jump == nil {
		return dial(ctx, request, nil)
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, dialTimeout(request.Timeout))
	defer cancel()
	jumpRequest := *request.Jump
	if jumpRequest.Jump != nil {
		return DialResult{}, errors.New("SSH 跳板只支持单跳")
	}
	if err := ValidateHostKeyFingerprint(jumpRequest.ExpectedHostFingerprint); err != nil {
		return DialResult{}, fmt.Errorf("SSH 跳板主机指纹无效: %w", err)
	}
	jump, err := dial(ctx, jumpRequest, nil)
	if err != nil {
		return DialResult{Elapsed: time.Since(started)}, fmt.Errorf("连接 SSH 跳板失败: %w", err)
	}
	result, err := dial(ctx, request, jump.Client)
	result.Elapsed = time.Since(started)
	if err != nil {
		_ = jump.Client.Close()
	}
	return result, err
}

type jumpChannel struct {
	net.Conn
	jump      *cryptossh.Client
	closeOnce sync.Once
}

func (c *jumpChannel) Close() error {
	// Closing the transport also closes the forwarding channel and unblocks
	// a target handshake if the jump server stops responding.
	c.closeOnce.Do(func() { _ = c.jump.Close() })
	return nil
}

func openSSHTransport(ctx context.Context, address string, jump *cryptossh.Client) (net.Conn, error) {
	if jump == nil {
		return (&net.Dialer{}).DialContext(ctx, "tcp", address)
	}
	channel, err := jump.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("SSH 跳板无法转发到目标 %s: %w", address, err)
	}
	return &jumpChannel{Conn: channel, jump: jump}, nil
}

func dial(ctx context.Context, request DialRequest, jump *cryptossh.Client) (DialResult, error) {
	started := time.Now()
	auth, err := authMethod(request.AuthMethod, request.Credential, request.PrivateKeyPassphrase)
	if err != nil {
		if jump != nil {
			err = fmt.Errorf("目标 SSH 凭据无效: %w", err)
		}
		return DialResult{Elapsed: time.Since(started)}, err
	}
	timeout := dialTimeout(request.Timeout)
	observed := ""
	address := net.JoinHostPort(strings.TrimSpace(request.Host), strconv.Itoa(request.Port))
	config := &cryptossh.ClientConfig{
		User:            strings.TrimSpace(request.User),
		Auth:            []cryptossh.AuthMethod{auth},
		Timeout:         timeout,
		HostKeyCallback: VerifiedHostKeyCallback(request.ExpectedHostFingerprint, &observed),
	}
	handshakeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	raw, err := openSSHTransport(handshakeCtx, address, jump)
	if err != nil {
		return DialResult{Elapsed: time.Since(started)}, err
	}
	closed := make(chan struct{})
	stop := context.AfterFunc(handshakeCtx, func() {
		_ = raw.Close()
		close(closed)
	})
	clientConn, channels, requests, err := cryptossh.NewClientConn(raw, address, config)
	if !stop() {
		<-closed
	}
	if handshakeCtx.Err() != nil {
		err = handshakeCtx.Err()
	}
	if err != nil {
		_ = raw.Close()
		if jump != nil {
			err = fmt.Errorf("连接目标 SSH 失败: %w", err)
		}
		return DialResult{ObservedHostFingerprint: observed, Elapsed: time.Since(started)}, err
	}
	return DialResult{
		Client:                  cryptossh.NewClient(clientConn, channels, requests),
		ObservedHostFingerprint: observed,
		Elapsed:                 time.Since(started),
	}, nil
}

func dialTimeout(timeout time.Duration) time.Duration {
	if timeout > 0 {
		return timeout
	}
	return 12 * time.Second
}

func ParsePrivateKey(privateKey, passphrase string) (cryptossh.Signer, error) {
	if strings.TrimSpace(privateKey) == "" {
		return nil, errors.New("empty SSH private key")
	}
	if passphrase == "" {
		return cryptossh.ParsePrivateKey([]byte(privateKey))
	}
	return cryptossh.ParsePrivateKeyWithPassphrase([]byte(privateKey), []byte(passphrase))
}

func ValidateHostKeyFingerprint(fingerprint string) error {
	normalized := strings.TrimSpace(fingerprint)
	if !strings.HasPrefix(normalized, "SHA256:") {
		return errors.New("SSH host fingerprint must use SHA256 format")
	}
	encoded := strings.TrimPrefix(normalized, "SHA256:")
	decoded, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		decoded, err = base64.StdEncoding.DecodeString(encoded)
	}
	if err != nil || len(decoded) != sha256.Size {
		return errors.New("SSH host fingerprint is invalid")
	}
	return nil
}

func VerifiedHostKeyCallback(expectedFingerprint string, observedFingerprint *string) cryptossh.HostKeyCallback {
	expected := strings.TrimSpace(expectedFingerprint)
	return func(_ string, _ net.Addr, key cryptossh.PublicKey) error {
		actual := cryptossh.FingerprintSHA256(key)
		if observedFingerprint != nil {
			*observedFingerprint = actual
		}
		if expected == "" {
			return nil
		}
		if subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) != 1 {
			return fmt.Errorf("SSH host key changed: expected %s, received %s; verify the VPS identity before resetting trust", expected, actual)
		}
		return nil
	}
}

func authMethod(method, credential, passphrase string) (cryptossh.AuthMethod, error) {
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "", AuthPassword:
		return cryptossh.Password(credential), nil
	case AuthPrivateKey:
		signer, err := ParsePrivateKey(credential, passphrase)
		if err != nil {
			return nil, fmt.Errorf("parse SSH private key: %w", err)
		}
		return cryptossh.PublicKeys(signer), nil
	default:
		return nil, errors.New("unsupported SSH authentication method")
	}
}
