package handler

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	sshadapter "github.com/zerodenet/zboard/backend/internal/adapters/ssh"
	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/model"
	"golang.org/x/crypto/ssh"
)

const (
	// sharedNodeSSHIdleTimeout closes an idle reused SSH connection so a long
	// operation never holds an SSH socket open while waiting on non-SSH work.
	sharedNodeSSHIdleTimeout = 30 * time.Second
	// sharedNodeSSHMaxLifetime softly caps how long an idle/reused SSH transport
	// may be reused before rotating between steps; it never interrupts an in-flight command.
	sharedNodeSSHMaxLifetime = 3 * time.Minute
)

type sharedNodeSSHContextKey struct{}

// sharedNodeSSH reuses a single authenticated SSH transport across multi-step
// operations on one node (e.g. kernel probe -> config publish -> UDS flow
// revocation -> receipt reconcile, or kernel activation stability checks).
// Borrowed handles multiplex channels on the shared client; the outer scope,
// idle timer, max lifetime, or context cancellation tears the transport down.
type sharedNodeSSH struct {
	nodeID        uint
	idleTimeout   time.Duration
	maxLifetime   time.Duration
	mu            sync.Mutex
	closed        bool
	endpointKey   string
	session       *sshadapter.RemoteSession
	createdAt     time.Time
	activeBorrows int
	idleTimer     *time.Timer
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
	lease := &sharedNodeSSH{
		nodeID:      nodeID,
		idleTimeout: sharedNodeSSHIdleTimeout,
		maxLifetime: sharedNodeSSHMaxLifetime,
	}
	stopCancel := context.AfterFunc(parent, lease.close)
	return context.WithValue(parent, sharedNodeSSHContextKey{}, lease), func() {
		stopCancel()
		lease.close()
	}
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

func (s *sharedNodeSSH) effectiveIdleTimeout() time.Duration {
	if s.idleTimeout > 0 {
		return s.idleTimeout
	}
	return sharedNodeSSHIdleTimeout
}

func (s *sharedNodeSSH) effectiveMaxLifetime() time.Duration {
	if s.maxLifetime > 0 {
		return s.maxLifetime
	}
	return sharedNodeSSHMaxLifetime
}

func (s *sharedNodeSSH) stopIdleTimerLocked() {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
}

func (s *sharedNodeSSH) borrow(ctx context.Context, node model.Node, dial func(context.Context) (*sshadapter.RemoteSession, error)) (*borrowedNodeSSHSession, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	key := nodeSSHEndpointKey(node)
	now := time.Now()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("shared SSH session is closed")
	}
	expired := s.session != nil && s.activeBorrows == 0 && !s.createdAt.IsZero() && now.Sub(s.createdAt) >= s.effectiveMaxLifetime()
	if s.session != nil && s.endpointKey == key && !expired {
		s.stopIdleTimerLocked()
		s.activeBorrows++
		session := s.session
		s.mu.Unlock()
		return &borrowedNodeSSHSession{owner: s, ctx: ctx, session: session}, nil
	}
	var old *sshadapter.RemoteSession
	if s.session != nil && (s.endpointKey != key || s.activeBorrows == 0) {
		s.stopIdleTimerLocked()
		old = s.session
		s.session = nil
		s.endpointKey = ""
		s.createdAt = time.Time{}
	}
	s.mu.Unlock()
	if old != nil {
		_ = old.Close()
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
	if s.session != nil && s.endpointKey == key && time.Since(s.createdAt) < s.effectiveMaxLifetime() {
		// Another concurrent borrower dialed first; keep theirs and close ours.
		s.stopIdleTimerLocked()
		s.activeBorrows++
		existing := s.session
		s.mu.Unlock()
		_ = session.Close()
		return &borrowedNodeSSHSession{owner: s, ctx: ctx, session: existing}, nil
	}
	s.stopIdleTimerLocked()
	s.session = session
	s.endpointKey = key
	s.createdAt = time.Now()
	s.activeBorrows++
	s.mu.Unlock()
	return &borrowedNodeSSHSession{owner: s, ctx: ctx, session: session}, nil
}

func (s *sharedNodeSSH) releaseBorrow(target *sshadapter.RemoteSession) {
	var toClose *sshadapter.RemoteSession
	s.mu.Lock()
	if s.activeBorrows > 0 {
		s.activeBorrows--
	}
	if !s.closed && s.session != nil && s.activeBorrows == 0 {
		if target == s.session && !s.createdAt.IsZero() && time.Since(s.createdAt) >= s.effectiveMaxLifetime() {
			s.stopIdleTimerLocked()
			toClose = s.session
			s.session = nil
			s.endpointKey = ""
			s.createdAt = time.Time{}
		} else {
			s.stopIdleTimerLocked()
			expected := s.session
			s.idleTimer = time.AfterFunc(s.effectiveIdleTimeout(), func() {
				s.expireIdleSession(expected)
			})
		}
	}
	s.mu.Unlock()
	if toClose != nil {
		_ = toClose.Close()
	}
}

func (s *sharedNodeSSH) expireIdleSession(target *sshadapter.RemoteSession) {
	s.mu.Lock()
	if s.closed || s.activeBorrows > 0 || s.session == nil || s.session != target {
		s.mu.Unlock()
		return
	}
	session := s.session
	s.session = nil
	s.endpointKey = ""
	s.createdAt = time.Time{}
	s.idleTimer = nil
	s.mu.Unlock()
	_ = session.Close()
}

func (s *sharedNodeSSH) invalidateSession(target *sshadapter.RemoteSession) {
	s.mu.Lock()
	if s.session == nil || (target != nil && s.session != target) {
		s.mu.Unlock()
		return
	}
	s.stopIdleTimerLocked()
	session := s.session
	s.session = nil
	s.endpointKey = ""
	s.createdAt = time.Time{}
	s.mu.Unlock()
	_ = session.Close()
}

func (s *sharedNodeSSH) close() {
	s.mu.Lock()
	s.closed = true
	s.stopIdleTimerLocked()
	session := s.session
	s.session = nil
	s.endpointKey = ""
	s.createdAt = time.Time{}
	s.mu.Unlock()
	if session != nil {
		_ = session.Close()
	}
}

type borrowedNodeSSHSession struct {
	owner     *sharedNodeSSH
	ctx       context.Context
	session   *sshadapter.RemoteSession
	closeOnce sync.Once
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

// Close releases this borrow back to the shared lease (arming the idle timer),
// and tears down the transport immediately if the context has been canceled.
func (b *borrowedNodeSSHSession) Close() error {
	b.closeOnce.Do(func() {
		if b.ctx != nil && b.ctx.Err() != nil {
			b.invalidate()
		}
		if b.owner != nil {
			b.owner.releaseBorrow(b.session)
		}
	})
	return nil
}
