package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	networkcap "github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

const (
	nodeDiagnosticSnapshotTimeout = 15 * time.Second
	nodeDiagnosticControlTimeout  = 5 * time.Second
	nodeExternalProbeTimeout      = 2 * time.Second
	nodeExternalProbeTotalBudget  = 6 * time.Second
)

type nodeDiagnosticRequest struct {
	IncludeExternalProbe bool `json:"include_external_probe"`
}

// NodeRuntimeDiagnosticsHandler runs an operator-triggered, read-only service
// check for the published Zero protocol landings, managed forward entries, and
// port forwards assigned to this node. Host-level evidence (addresses, ports,
// raw listener tables, process details, credentials and logs) is kept internal
// and never crosses the API boundary.
func (h *handlers) NodeRuntimeDiagnosticsHandler(w http.ResponseWriter, r *http.Request) {
	if _, err := h.requireAdmin(w, r); err != nil {
		return
	}
	nodeID, err := parsePathID(r.URL.Path, "/api/v1/nodes/")
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	var req nodeDiagnosticRequest
	if r.Body != nil {
		raw, readErr := io.ReadAll(io.LimitReader(r.Body, 4096))
		if readErr == nil && len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				BadRequest(w, "无效的诊断请求参数")
				return
			}
		}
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

	targets, err := h.services.NetworkInventory.DiagnosticEndpoints(r.Context(), node.ID)
	if err != nil {
		ServerError(w, err)
		return
	}

	snapshot := newNodeDiagnosticSnapshotFromTargets(node.ID, targets, now)
	snapshot.host = strings.TrimSpace(node.Address)
	var liveHealth *zeroadapter.ControlHealth

	// Priority 1: Zero's live outbound reverse control link (`api.control.connect`).
	// Uses bounded timeout lightweight health sampling first, falling back to on-demand
	// SSH listener verification only when per-inbound runtime evidence is absent or timed out.
	if controlSession != nil {
		diagCtx, cancel := context.WithTimeout(r.Context(), nodeDiagnosticControlTimeout)
		client := controlSession.Client()
		health, healthErr := client.HealthContext(diagCtx)
		if healthErr == nil {
			// Always record health (healthy OR degraded/isolated) so list/detail stay accurate.
			controlSession.RecordHealthAt(health, false, now)
			copied := health.Clone()
			liveHealth = &copied
			if health.HasInboundListenerDetails() {
				cancel()
				evaluateNodeDiagnosticFromControlHealth(&snapshot, targets, health, now)
				h.finishNodeDiagnosticResponse(r.Context(), w, node, targets, &snapshot, req.IncludeExternalProbe, now)
				return
			}
			// Older Zero kernel without `inbound_listeners`:
			// - If SSH is available, proceed to on-demand SSH `ss` verification below so we
			//   can pinpoint exact missing local sockets even on older kernels.
			// - If SSH is unavailable, never claim healthy solely from config presence.
			if sshErr != nil {
				var cfgPtr *zeroadapter.ControlConfigSnapshot
				if health.IsHealthy() && !health.HasLegacyIsolationWithoutDetails() {
					if cfg, cfgErr := client.ConfigContext(diagCtx); cfgErr == nil {
						cfgPtr = &cfg
					}
				}
				cancel()
				evaluateNodeDiagnosticFromLegacyControlHealth(&snapshot, targets, health, cfgPtr, now)
				h.finishNodeDiagnosticResponse(r.Context(), w, node, targets, &snapshot, req.IncludeExternalProbe, now)
				return
			}
		} else {
			cancel()
			if sshErr != nil {
				timedOut := errors.Is(healthErr, context.DeadlineExceeded) || errors.Is(diagCtx.Err(), context.DeadlineExceeded)
				evaluateNodeDiagnosticControlHealthTimeout(&snapshot, targets, timedOut, now)
				h.finishNodeDiagnosticResponse(r.Context(), w, node, targets, &snapshot, req.IncludeExternalProbe, now)
				return
			}
		}
		cancel()
	}

	if sshErr != nil {
		zeroHealthy := controlOnline && (node.KernelState == nil || node.KernelState.ControlStatus != "error")
		evaluateNodeDiagnosticWithoutLiveEvidence(&snapshot, targets, zeroHealthy, now)
		h.finishNodeDiagnosticResponse(r.Context(), w, node, targets, &snapshot, req.IncludeExternalProbe, now)
		return
	}

	snapshot.Source = "ssh"
	diagCtx, cancel := context.WithTimeout(r.Context(), nodeDiagnosticSnapshotTimeout)
	defer cancel()
	diagCtx, releaseSSH := withSharedNodeSSH(diagCtx, node.ID)
	defer releaseSSH()
	privileged := normalizeSSHPrivilegeMode(node.SSHPrivilegeMode) != sshPrivilegeNone

	// Priority 2: If reverse control link was not available, probe Zero's local
	// control socket over SSH stream-local forwarding; if that yields per-inbound
	// listener telemetry, use it directly without shelling out to `ss`.
	if liveHealth == nil {
		if session, dialErr := (zeroKernelRemoteDialer{h: h, node: node}).Dial(diagCtx); dialErr == nil {
			defer session.Close()
			if opener, ok := session.(zeroadapter.ControlSocketOpener); ok {
				probeCtx, probeCancel := context.WithTimeout(diagCtx, 3*time.Second)
				health, healthErr := zeroadapter.ProbeControlHealth(probeCtx, opener)
				probeCancel()
				if healthErr == nil {
					copied := health.Clone()
					liveHealth = &copied
					if health.HasInboundListenerDetails() {
						snapshot.Checks.SSH = nodeDiagnosticHealthy
						evaluateNodeDiagnosticFromControlHealth(&snapshot, targets, health, now)
						h.finishNodeDiagnosticResponse(r.Context(), w, node, targets, &snapshot, req.IncludeExternalProbe, now)
						return
					}
				}
			}
		}
	}

	// On-demand SSH `ss` verification when Zero control health is already known
	// (either via live reverse control link or local control socket) but lacks
	// per-inbound listener details.
	if liveHealth != nil && liveHealth.CoreInstanceID != "" {
		output, _, execErr := h.execSSHCommandWithPrivilegeContext(diagCtx, node, nodeDiagnosticListenersCommand, privileged)
		if execErr != nil {
			if liveHealth.HasLegacyIsolationWithoutDetails() {
				evaluateNodeDiagnosticFromLegacyControlHealth(&snapshot, targets, *liveHealth, nil, now)
				snapshot.Checks.SSH = nodeDiagnosticError
			} else {
				markNodeDiagnosticSSHUnavailable(&snapshot)
				if liveHealth.IsHealthy() {
					snapshot.Checks.Zero = nodeDiagnosticHealthy
				}
			}
			h.finishNodeDiagnosticResponse(r.Context(), w, node, targets, &snapshot, req.IncludeExternalProbe, now)
			return
		}
		evaluateNodeDiagnosticListenersTargets(&snapshot, targets, extractNodeDiagnosticSection(output, "SS"), liveHealth, now)
		h.finishNodeDiagnosticResponse(r.Context(), w, node, targets, &snapshot, req.IncludeExternalProbe, now)
		return
	}

	output, _, err := h.execSSHCommandWithPrivilegeContext(diagCtx, node, nodeDiagnosticCommand, privileged)
	if err != nil {
		markNodeDiagnosticSSHUnavailable(&snapshot)
		if controlOnline {
			snapshot.Checks.Zero = nodeDiagnosticUnknown
		}
		h.finishNodeDiagnosticResponse(r.Context(), w, node, targets, &snapshot, req.IncludeExternalProbe, now)
		return
	}
	evaluateNodeDiagnosticSnapshotTargets(&snapshot, targets, output, nil, now)
	h.finishNodeDiagnosticResponse(r.Context(), w, node, targets, &snapshot, req.IncludeExternalProbe, now)
}

func (h *handlers) finishNodeDiagnosticResponse(
	ctx context.Context,
	w http.ResponseWriter,
	node model.Node,
	targets []networkcap.NodeDiagnosticEndpoint,
	snapshot *nodeDiagnosticSnapshot,
	includeExternalProbe bool,
	now time.Time,
) {
	hub := h.controlLinkHub()
	if includeExternalProbe {
		h.runNodeDiagnosticExternalProbes(ctx, node, targets, snapshot, now)
	}
	hub.RecordDiagnostic(snapshot, hub.Status(node.ID), includeExternalProbe)
	OK(w, snapshot)
}

func (h *handlers) probeExternalTCP(ctx context.Context, address string, port int) (time.Duration, error) {
	if h.externalTCPProbe != nil {
		return h.externalTCPProbe(ctx, address, port)
	}
	start := time.Now()
	dialer := net.Dialer{Timeout: nodeExternalProbeTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(address, strconv.Itoa(port)))
	elapsed := time.Since(start)
	if err != nil {
		return elapsed, err
	}
	_ = conn.Close()
	return elapsed, nil
}

// runNodeDiagnosticExternalProbes executes bounded, read-only external TCP
// reachability checks separately from local listener verification. Failures are
// reported as external reachability issues and NEVER trigger restarts.
func (h *handlers) runNodeDiagnosticExternalProbes(
	ctx context.Context,
	node model.Node,
	targets []networkcap.NodeDiagnosticEndpoint,
	snapshot *nodeDiagnosticSnapshot,
	now time.Time,
) {
	ts := now.UTC()
	summary := &nodeExternalProbeSummary{
		Attempted:         true,
		Status:            nodeDiagnosticSkipped,
		CheckedAt:         &ts,
		AutoRestartPolicy: "never",
	}
	host := strings.TrimSpace(node.Address)

	type probeWork struct {
		index int
		port  int
	}
	work := make([]probeWork, 0, len(targets))
	for i, target := range targets {
		if i >= len(snapshot.Protocols) {
			break
		}
		p := &snapshot.Protocols[i]
		if p.Status != nodeDiagnosticHealthy {
			p.ExternalProbe = &nodeExternalProbeResult{
				Status:    nodeDiagnosticSkipped,
				Reason:    "local_not_ready",
				CheckedAt: &ts,
				Summary:   "本机监听未确认就绪，跳过外部探测",
			}
			continue
		}
		if strings.EqualFold(strings.TrimSpace(target.Transport), "udp") {
			p.ExternalProbe = &nodeExternalProbeResult{
				Status:    nodeDiagnosticSkipped,
				Reason:    "udp_only",
				CheckedAt: &ts,
				Summary:   "纯 UDP 协议不执行外部 TCP 建连探测",
			}
			continue
		}
		probePort := target.PublicPort
		if probePort <= 0 {
			probePort = target.Port
		}
		if host == "" || probePort <= 0 || probePort > 65535 {
			p.ExternalProbe = &nodeExternalProbeResult{
				Status:    nodeDiagnosticSkipped,
				Reason:    "missing_target",
				CheckedAt: &ts,
				Summary:   "节点未设置外部地址，跳过外部探测",
			}
			continue
		}
		work = append(work, probeWork{index: i, port: probePort})
	}

	if len(work) > 0 {
		budgetCtx, budgetCancel := context.WithTimeout(ctx, nodeExternalProbeTotalBudget)
		defer budgetCancel()
		deadline, _ := budgetCtx.Deadline()
		for _, item := range work {
			p := &snapshot.Protocols[item.index]
			var latency time.Duration
			probeErr := budgetCtx.Err()
			if probeErr == nil && !time.Now().Before(deadline) {
				probeErr = context.DeadlineExceeded
			}
			if probeErr == nil {
				probeCtx, cancel := context.WithTimeout(budgetCtx, nodeExternalProbeTimeout)
				latency, probeErr = h.probeExternalTCP(probeCtx, host, item.port)
				cancel()
			}
			checkedAt := time.Now().UTC()
			// A per-port timeout is a real result. Cancellation of the whole
			// batch is not evidence about a port, even for an in-flight dial.
			if probeErr != nil && (budgetCtx.Err() != nil || !checkedAt.Before(deadline)) {
				reason, message := "budget_exhausted", "探测总时限已到，未取得此端口的结果"
				if errors.Is(budgetCtx.Err(), context.Canceled) {
					reason, message = "request_canceled", "请求已取消，未取得此端口的结果"
				}
				p.ExternalProbe = &nodeExternalProbeResult{Status: nodeDiagnosticSkipped, Reason: reason, Summary: message, CheckedAt: &checkedAt}
				continue
			}
			ms := latency.Milliseconds()
			if probeErr == nil {
				p.ExternalProbe = &nodeExternalProbeResult{
					Status:    "reachable",
					CheckedAt: &checkedAt,
					LatencyMS: &ms,
					Summary:   "外部 TCP 探测连通正常",
				}
			} else {
				p.ExternalProbe = &nodeExternalProbeResult{
					Status:    "failed",
					Reason:    "tcp_connect_failed",
					CheckedAt: &checkedAt,
					LatencyMS: &ms,
					Summary:   "本机已监听，但外部 TCP 探测失败",
				}
				p.Status = nodeDiagnosticDegraded
				p.Reason = "external_probe_failed"
				p.FaultSegment = "external_reachability"
				p.NextStep = "本机监听已确认正常，但外部 TCP 探测失败；请检查云安全组、防火墙、NAT 映射或上游链路（不会自动重启节点）"
			}
		}
	}

	snapshot.ExternalProbe = summarizeExternalProbes(snapshot.Protocols, summary)
	finalizeNodeDiagnosticSummary(snapshot, snapshot.Source == "control_link" || h.controlLinkHub().Get(node.ID) != nil)
}

func summarizeExternalProbes(routes []nodeDiagnosticProtocolResult, summary *nodeExternalProbeSummary) *nodeExternalProbeSummary {
	interrupted := false
	for _, p := range routes {
		if p.ExternalProbe == nil {
			continue
		}
		switch p.ExternalProbe.Status {
		case "failed":
			summary.FailedCount++
		case "reachable":
			summary.ReachableCount++
		case nodeDiagnosticSkipped:
			interrupted = interrupted || p.ExternalProbe.interrupted()
			summary.SkippedCount++
			continue
		}
		if at := p.ExternalProbe.CheckedAt; at != nil && (summary.CheckedAt == nil || at.After(*summary.CheckedAt)) {
			summary.CheckedAt = at
		}
	}
	switch {
	case summary.FailedCount > 0:
		summary.Status = nodeDiagnosticDegraded
		summary.Summary = "部分入口本机已监听但外部 TCP 探测失败（单独展示，不会触发节点重启）"
	case interrupted:
		summary.Status = nodeDiagnosticSkipped
		summary.Summary = "外部 TCP 探测超时或已取消，未完成的入口已跳过"
	case summary.ReachableCount > 0:
		summary.Status = nodeDiagnosticHealthy
		summary.Summary = "已检测 TCP 入口外部连通性正常"
	default:
		summary.Status = nodeDiagnosticSkipped
		summary.Summary = "未执行外部 TCP 探测（无已就绪 TCP 入口或节点地址为空）"
	}
	return summary
}
