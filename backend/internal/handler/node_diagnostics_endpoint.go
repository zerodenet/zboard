package handler

import (
	"context"
	"errors"
	"net/http"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

const nodeDiagnosticSnapshotTimeout = 15 * time.Second

// NodeRuntimeDiagnosticsHandler runs an operator-triggered, read-only service
// check for the Zero protocols that Zboard has actually assigned to this node.
// Host-level evidence is deliberately kept internal and is reduced to business
// status before crossing the API boundary.
func (h *handlers) NodeRuntimeDiagnosticsHandler(w http.ResponseWriter, r *http.Request) {
	if _, err := h.requireAdmin(w, r); err != nil {
		return
	}
	nodeID, err := parsePathID(r.URL.Path, "/api/v1/nodes/")
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	node, err := h.loadNodeContext(r.Context(), nodeID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			NotFound(w)
			return
		}
		ServerError(w, err)
		return
	}
	now := time.Now().UTC()
	controlSession := h.controlLinkHub().Get(node.ID)
	controlOnline := controlSession != nil || (node.ConnectorLastSeenAt != nil && !node.ConnectorLastSeenAt.Before(now.Add(-2*time.Minute)))
	sshErr := h.validateNodeSSH(node)
	if sshErr != nil && !controlOnline {
		BadRequest(w, "节点尚未完成 SSH 验证且 Zero 控制面未在线，无法运行诊断")
		return
	}

	rows, err := h.services.NetworkInventory.DiagnosticEndpoints(r.Context(), node.ID)
	if err != nil {
		ServerError(w, err)
		return
	}
	endpoints := make([]model.ProtocolEndpoint, 0, len(rows))
	for _, row := range rows {
		endpoints = append(endpoints, model.ProtocolEndpoint{ID: row.ID, NodeID: row.NodeID, Name: row.Name, Protocol: row.Protocol, Port: row.Port})
	}

	snapshot := newNodeDiagnosticSnapshot(node.ID, endpoints)

	// Priority 1: Zero's live outbound reverse control link (`api.control.connect`).
	// Verifies runtime health and active listeners directly from Zero with zero SSH.
	if controlSession != nil {
		diagCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		client := controlSession.Client()
		health, healthErr := client.HealthContext(diagCtx)
		var cfg zeroadapter.ControlConfigSnapshot
		var cfgErr error
		if healthErr == nil && health.IsHealthy() {
			controlSession.RecordHealth(health, false)
			snapshot.ControlLink = health.ControlLink
			cfg, cfgErr = client.ConfigContext(diagCtx)
		}
		cancel()
		if healthErr == nil && health.IsHealthy() && cfgErr == nil {
			evaluateNodeDiagnosticFromControlListeners(&snapshot, endpoints, cfg.Listeners)
			OK(w, snapshot)
			return
		}
	}

	if sshErr != nil {
		hasPending, _ := h.services.HasPendingNodePublication(r.Context(), node.ID)
		zeroHealthy := controlOnline && (node.KernelState == nil || node.KernelState.ControlStatus != "error")
		evaluateNodeDiagnosticFromControlPlane(&snapshot, endpoints, zeroHealthy, hasPending)
		OK(w, snapshot)
		return
	}

	snapshot.Source = "ssh"
	diagCtx, cancel := context.WithTimeout(r.Context(), nodeDiagnosticSnapshotTimeout)
	defer cancel()
	diagCtx, releaseSSH := withSharedNodeSSH(diagCtx, node.ID)
	defer releaseSSH()
	privileged := normalizeSSHPrivilegeMode(node.SSHPrivilegeMode) != sshPrivilegeNone

	// Priority 2: SSH stream-local to Zero's local control socket + `ss` listeners.
	if session, dialErr := (zeroKernelRemoteDialer{h: h, node: node}).Dial(diagCtx); dialErr == nil {
		defer session.Close()
		if opener, ok := session.(zeroadapter.ControlSocketOpener); ok {
			probeCtx, probeCancel := context.WithTimeout(diagCtx, 3*time.Second)
			health, healthErr := zeroadapter.ProbeControlHealth(probeCtx, opener)
			probeCancel()
			if healthErr == nil && health.IsHealthy() {
				output, _, err := h.execSSHCommandWithPrivilegeContext(diagCtx, node, nodeDiagnosticListenersCommand, privileged)
				if err != nil {
					markNodeDiagnosticSSHUnavailable(&snapshot)
					snapshot.Checks.Zero = nodeDiagnosticHealthy
					OK(w, snapshot)
					return
				}
				evaluateNodeDiagnosticListeners(&snapshot, endpoints, extractNodeDiagnosticSection(output, "SS"))
				OK(w, snapshot)
				return
			}
		}
	}

	output, _, err := h.execSSHCommandWithPrivilegeContext(diagCtx, node, nodeDiagnosticCommand, privileged)
	if err != nil {
		markNodeDiagnosticSSHUnavailable(&snapshot)
		if controlOnline {
			snapshot.Checks.Zero = nodeDiagnosticHealthy
		}
		OK(w, snapshot)
		return
	}
	evaluateNodeDiagnosticSnapshot(&snapshot, endpoints, output)
	OK(w, snapshot)
}
