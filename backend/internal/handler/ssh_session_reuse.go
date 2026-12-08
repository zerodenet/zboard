package handler

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"

	sshadapter "github.com/zerodenet/zboard/backend/internal/adapters/ssh"
	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/model"
	"golang.org/x/crypto/ssh"
)

type sharedNodeSSHContextKey struct{}

// sharedNodeSSH reuses a single authenticated SSH transport across multi-step
// operations on one node (e.g. kernel probe -> config publish -> UDS flow
// revocation -> receipt reconcile, or kernel activation stability checks).
// Borrowed handles multiplex channels on the shared client and treat Close()
// as a no-op; the outer scope releases the underlying connection when done.
type sharedNodeSSH struct {
	nodeID      uint
	mu          sync.Mutex
	closed      bool
	endpointKey string
	session     *sshadapter.RemoteSession
}

func withSharedNodeSSH(parent context.Context, nodeID uint) (context.Context, func()) {
	if parent == nil {
		parent = context.Background()
	}
	if nodeID == 0 {
		return parent, func() {}
	}
	if existing, ok := parent.Value(sharedNodeSSHContextKey{}).(*sharedNodeSSH); ok && existing != nil && existing.nodeID == nodeID {
		return parent, func() {}
	}
	lease := &sharedNodeSSH{nodeID: nodeID}
	return context.WithValue(parent, sharedNodeSSHContextKey{}, lease), lease.close
}

func sharedNodeSSHFromContext(ctx context.Context, nodeID uint) *sharedNodeSSH {
	if ctx == nil || nodeID == 0 {
		return nil
	}
	lease, _ := ctx.Value(sharedNodeSSHContextKey{}).(*sharedNodeSSH)
	if lease == nil || lease.nodeID != nodeID {
		return nil
	}
	return lease
}

func nodeSSHEndpointKey(node model.Node) string {
	return fmt.Sprintf("%d|%s|%d|%s|%s|%d|%s|%s",
		node.ID, node.SSHHost, node.SSHPort, node.SSHUser,
		node.SSHAuthMethod, node.SSHJumpID(), node.SSHHostKeyFingerprint, node.SSHPrivilegeMode,
	)
}

func (s *sharedNodeSSH) borrow(ctx context.Context, node model.Node, dial func(context.Context) (*sshadapter.RemoteSession, error)) (*borrowedNodeSSHSession, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	key := nodeSSHEndpointKey(node)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("shared SSH session is closed")
	}
	if s.session != nil && s.endpointKey == key {
		session := s.session
		s.mu.Unlock()
		return &borrowedNodeSSHSession{owner: s, ctx: ctx, session: session}, nil
	}
	if s.session != nil {
		old := s.session
		s.session = nil
		s.endpointKey = ""
		s.mu.Unlock()
		_ = old.Close()
	} else {
		s.mu.Unlock()
	}

	session, err := dial(ctx)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = session.Close()
		return nil, errors.New("shared SSH session is closed")
	}
	if s.session != nil {
		// Another concurrent borrower dialed first; keep theirs and close ours.
		existing := s.session
		s.mu.Unlock()
		_ = session.Close()
		return &borrowedNodeSSHSession{owner: s, ctx: ctx, session: existing}, nil
	}
	s.session = session
	s.endpointKey = key
	s.mu.Unlock()
	return &borrowedNodeSSHSession{owner: s, ctx: ctx, session: session}, nil
}

func (s *sharedNodeSSH) invalidateSession(target *sshadapter.RemoteSession) {
	s.mu.Lock()
	if s.session == nil || (target != nil && s.session != target) {
		s.mu.Unlock()
		return
	}
	session := s.session
	s.session = nil
	s.endpointKey = ""
	s.mu.Unlock()
	_ = session.Close()
}

func (s *sharedNodeSSH) close() {
	s.mu.Lock()
	s.closed = true
	session := s.session
	s.session = nil
	s.endpointKey = ""
	s.mu.Unlock()
	if session != nil {
		_ = session.Close()
	}
}

type borrowedNodeSSHSession struct {
	owner   *sharedNodeSSH
	ctx     context.Context
	session *sshadapter.RemoteSession
}

var _ zeroadapter.KernelRemoteSession = (*borrowedNodeSSHSession)(nil)

func isSSHCommandExitError(err error) bool {
	var exitErr *ssh.ExitError
	var missingErr *ssh.ExitMissingError
	return errors.As(err, &exitErr) || errors.As(err, &missingErr)
}

func (b *borrowedNodeSSHSession) Run(command string, privileged bool) (string, error) {
	out, err := b.session.Run(command, privileged)
	if err != nil && !isSSHCommandExitError(err) {
		b.invalidate()
	}
	return out, err
}

func (b *borrowedNodeSSHSession) RunWithLifetime(ctx context.Context, command string, privileged bool) (string, error) {
	out, err := b.session.RunWithLifetime(ctx, command, privileged)
	if err != nil && !isSSHCommandExitError(err) {
		b.invalidate()
	}
	return out, err
}

func (b *borrowedNodeSSHSession) RunWithInput(command string, privileged bool, input string) (string, error) {
	out, err := b.session.RunWithInput(command, privileged, input)
	if err != nil && !isSSHCommandExitError(err) {
		b.invalidate()
	}
	return out, err
}

func (b *borrowedNodeSSHSession) Upload(path, mode string, payload []byte) error {
	err := b.session.Upload(path, mode, payload)
	if err != nil && !isSSHCommandExitError(err) {
		b.invalidate()
	}
	return err
}

func (b *borrowedNodeSSHSession) OpenControlSocket(ctx context.Context, path string) (net.Conn, error) {
	conn, err := b.session.OpenControlSocket(ctx, path)
	if err != nil {
		b.invalidate()
	}
	return conn, err
}

func (b *borrowedNodeSSHSession) invalidate() {
	if b.owner != nil {
		b.owner.invalidateSession(b.session)
	}
}

// Close keeps the shared transport alive across healthy steps, while still
// tearing it down immediately when triggered by context cancellation.
func (b *borrowedNodeSSHSession) Close() error {
	if b.ctx != nil && b.ctx.Err() != nil {
		b.invalidate()
	}
	return nil
}
