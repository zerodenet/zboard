package handler

import (
	"context"
	"fmt"
	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"time"
)

func (h *handlers) revokeNodeConnections(parent context.Context, nodeID uint, expectedSHA string) error {
	// Connection verification is independent of publication success. Retrying
	// this phase cannot compile, apply or create another configuration deployment.
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	pending := func(reason string) error { return fmt.Errorf("%w: %s", network.ErrConnectionRevocationPending, reason) }
	if len(expectedSHA) != 64 {
		return pending("applied configuration identity missing")
	}
	node, err := h.loadNode(nodeID)
	if err != nil {
		return pending("node inventory unavailable")
	}
	authority := h.services.ConnectionRevocation(h.credentialCipher)

	// Prefer Zero's live outbound reverse control link (`api.control.connect`)
	// so daily connection revocations run with zero SSH dialing.
	if controlSession := h.controlLinkHub().Get(nodeID); controlSession != nil {
		client := controlSession.Client()
		runtimeReplaced := false
		_, linkErr := zeroadapter.DrainRevokedFlowsWithClient(ctx, client, func(ctx context.Context) error {
			health, err := client.HealthContext(ctx)
			if err != nil {
				return err
			}
			if h.controlLinkHub().MatchesApplied(nodeID, expectedSHA, health.CoreInstanceID) {
				return nil
			}
			if node.KernelState != nil && node.KernelState.AppliedConfigSHA256 == expectedSHA && health.IsHealthy() {
				if controlSession.coreInstanceID == "" || health.CoreInstanceID == controlSession.coreInstanceID {
					return nil
				}
				runtimeReplaced = true
				return zeroadapter.ErrFlowControlEvidence
			}
			runtimeReplaced = true
			return zeroadapter.ErrFlowControlEvidence
		}, func(ctx context.Context, principal string, close func() error) (bool, error) {
			commandCtx, release := context.WithTimeout(ctx, 3*time.Second)
			defer release()
			return authority.WithRevokedPrincipal(commandCtx, nodeID, principal, close)
		})
		if runtimeReplaced {
			return network.ErrConfigurationReapplyRequired
		}
		if linkErr == nil {
			return nil
		}
		if h.validateNodeSSH(node) != nil {
			return pending(linkErr.Error())
		}
	}

	ctx, releaseSSH := withSharedNodeSSH(ctx, nodeID)
	defer releaseSSH()
	session, err := (zeroKernelRemoteDialer{h: h, node: node}).Dial(ctx)
	if err != nil {
		return pending("native control connection unavailable")
	}
	defer session.Close()
	socketSession, ok := session.(zeroadapter.ControlSocketOpener)
	if !ok {
		return pending("native stream-local transport unsupported")
	}
	conn, err := socketSession.OpenControlSocket(ctx, "/run/zerodenet/control.sock")
	if err != nil {
		return pending("native socket access unavailable; configuration remains applied")
	}
	runtimeReplaced := false
	_, err = zeroadapter.DrainRevokedFlows(ctx, conn, func(ctx context.Context) error {
		remote, err := (zeroadapter.ConfigurationPublisher{Dialer: zeroKernelRemoteDialer{h: h, node: node}}).Reconcile(ctx, zeroadapter.ConfigurationReconciliationRequest{DesiredSHA256: expectedSHA})
		runtimeReplaced = err == nil && remote.RetrySafe
		if err != nil || !remote.Applied {
			return zeroadapter.ErrFlowControlEvidence
		}
		return nil
	}, func(ctx context.Context, principal string, close func() error) (bool, error) {
		commandCtx, release := context.WithTimeout(ctx, 3*time.Second)
		defer release()
		stop := context.AfterFunc(commandCtx, func() { conn.Close() })
		defer stop()
		return authority.WithRevokedPrincipal(commandCtx, nodeID, principal, close)
	})
	if runtimeReplaced {
		return network.ErrConfigurationReapplyRequired
	}
	if err != nil {
		return pending(err.Error())
	}
	return nil
}
