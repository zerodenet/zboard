package handler

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	networkcap "github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

// Runtime diagnostics are intentionally scoped to Zboard-owned service facts.
// The SSH command may inspect the host listener table as an ephemeral input,
// but host addresses, ports, process details, logs and resource information are
// never returned by the diagnostics API.
const nodeDiagnosticCommand = `LC_ALL=C; export LC_ALL
set +e
printf '__ZBOARD_DIAG_STATUS_BEGIN__\n'
timeout 3s /usr/local/bin/zero status --json --socket /run/zerodenet/control.sock 2>/dev/null | head -c 262144
printf '\n__ZBOARD_DIAG_STATUS_END__\n'
printf '__ZBOARD_DIAG_SS_BEGIN__\n'
timeout 2s ss -H -lntu 2>/dev/null | head -n 2048
printf '__ZBOARD_DIAG_SS_END__\n'`

const nodeDiagnosticListenersCommand = `LC_ALL=C; export LC_ALL
set +e
printf '__ZBOARD_DIAG_SS_BEGIN__\n'
timeout 2s ss -H -lntu 2>/dev/null | head -n 2048
printf '__ZBOARD_DIAG_SS_END__\n'`

const (
	nodeDiagnosticHealthy  = "healthy"
	nodeDiagnosticDegraded = "degraded"
	nodeDiagnosticError    = "error"
	nodeDiagnosticUnknown  = "unknown"
	nodeDiagnosticStale    = "stale"
	nodeDiagnosticPending  = "pending"
	nodeDiagnosticSkipped  = "skipped"

	nodeRuntimeHealthStaleWindow = 5 * time.Minute
)

type nodeDiagnosticChecks struct {
	SSH  string `json:"ssh"`
	Zero string `json:"zero"`
}

type nodeExternalProbeResult struct {
	Status    string     `json:"status"`
	Reason    string     `json:"reason,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	LatencyMS *int64     `json:"latency_ms,omitempty"`
	Summary   string     `json:"summary,omitempty"`
}

type nodeExternalProbeSummary struct {
	Attempted         bool       `json:"attempted"`
	Status            string     `json:"status"`
	CheckedAt         *time.Time `json:"checked_at,omitempty"`
	ReachableCount    int        `json:"reachable_count"`
	FailedCount       int        `json:"failed_count"`
	SkippedCount      int        `json:"skipped_count"`
	Summary           string     `json:"summary,omitempty"`
	AutoRestartPolicy string     `json:"auto_restart_policy,omitempty"`
}

type nodeDiagnosticProtocolResult struct {
	Name            string                   `json:"name"`
	ServiceKind     string                   `json:"service_kind,omitempty"`
	Protocol        string                   `json:"protocol"`
	Transport       string                   `json:"transport,omitempty"`
	InboundTag      string                   `json:"inbound_tag,omitempty"`
	LandingName     string                   `json:"landing_name,omitempty"`
	LandingProtocol string                   `json:"landing_protocol,omitempty"`
	Status          string                   `json:"status"`
	Reason          string                   `json:"reason,omitempty"`
	FaultSegment    string                   `json:"fault_segment,omitempty"`
	EvidenceSource  string                   `json:"evidence_source,omitempty"`
	CheckedAt       *time.Time               `json:"checked_at,omitempty"`
	NextStep        string                   `json:"next_step,omitempty"`
	RecoveryPhase   string                   `json:"recovery_phase,omitempty"`
	CapacityWaiting bool                     `json:"capacity_waiting,omitempty"`
	ExternalProbe   *nodeExternalProbeResult `json:"external_probe,omitempty"`
}

type nodeDiagnosticSnapshot struct {
	// Internal identity only. Never serialize listener ports or the probe host.
	targets                       []networkcap.NodeDiagnosticEndpoint
	host                          string
	NodeID                        uint                             `json:"node_id"`
	Source                        string                           `json:"source,omitempty"`
	Status                        string                           `json:"status"`
	Reason                        string                           `json:"reason,omitempty"`
	Summary                       string                           `json:"summary,omitempty"`
	NextStep                      string                           `json:"next_step,omitempty"`
	EvidenceSource                string                           `json:"evidence_source,omitempty"`
	CheckedAt                     *time.Time                       `json:"checked_at,omitempty"`
	Stale                         bool                             `json:"stale,omitempty"`
	LastAnomalySummary            string                           `json:"last_anomaly_summary,omitempty"`
	LastAnomalyReason             string                           `json:"last_anomaly_reason,omitempty"`
	LastAnomalyAt                 *time.Time                       `json:"last_anomaly_at,omitempty"`
	ForwardingReady               *bool                            `json:"forwarding_ready,omitempty"`
	IsolatedInbounds              int                              `json:"isolated_inbounds,omitempty"`
	MissingInbounds               int                              `json:"missing_inbounds,omitempty"`
	DegradedReasons               []string                         `json:"degraded_reasons,omitempty"`
	LegacyIsolationWithoutDetails bool                             `json:"legacy_isolation_without_details,omitempty"`
	Checks                        nodeDiagnosticChecks             `json:"checks"`
	ControlLink                   *zeroadapter.ControlLinkSnapshot `json:"control_link,omitempty"`
	ExternalProbe                 *nodeExternalProbeSummary        `json:"external_probe,omitempty"`
	Protocols                     []nodeDiagnosticProtocolResult   `json:"protocols"`
}

type nodeRuntimeHealthSummary struct {
	Status                        string                         `json:"status"`
	Reason                        string                         `json:"reason,omitempty"`
	Summary                       string                         `json:"summary"`
	NextStep                      string                         `json:"next_step,omitempty"`
	EvidenceSource                string                         `json:"evidence_source,omitempty"`
	CheckedAt                     *time.Time                     `json:"checked_at,omitempty"`
	Stale                         bool                           `json:"stale,omitempty"`
	LastAnomalySummary            string                         `json:"last_anomaly_summary,omitempty"`
	LastAnomalyReason             string                         `json:"last_anomaly_reason,omitempty"`
	LastAnomalyAt                 *time.Time                     `json:"last_anomaly_at,omitempty"`
	ControlOnline                 bool                           `json:"control_online"`
	ForwardingReady               *bool                          `json:"forwarding_ready,omitempty"`
	IsolatedInbounds              int                            `json:"isolated_inbounds,omitempty"`
	MissingInbounds               int                            `json:"missing_inbounds,omitempty"`
	DegradedReasons               []string                       `json:"degraded_reasons,omitempty"`
	LegacyIsolationWithoutDetails bool                           `json:"legacy_isolation_without_details,omitempty"`
	TotalCount                    int                            `json:"total_count"`
	HealthyCount                  int                            `json:"healthy_count"`
	DegradedCount                 int                            `json:"degraded_count"`
	ErrorCount                    int                            `json:"error_count"`
	PendingCount                  int                            `json:"pending_count"`
	UnknownCount                  int                            `json:"unknown_count"`
	ExternalProbe                 *nodeExternalProbeSummary      `json:"external_probe,omitempty"`
	Routes                        []nodeDiagnosticProtocolResult `json:"routes,omitempty"`
}

type nodeDiagnosticListener struct {
	Network string
	Port    uint16
}

func cloneNodeDiagnosticSnapshot(in nodeDiagnosticSnapshot) nodeDiagnosticSnapshot {
	out := in
	if in.CheckedAt != nil {
		t := *in.CheckedAt
		out.CheckedAt = &t
	}
	if in.LastAnomalyAt != nil {
		t := *in.LastAnomalyAt
		out.LastAnomalyAt = &t
	}
	if in.ForwardingReady != nil {
		v := *in.ForwardingReady
		out.ForwardingReady = &v
	}
	if len(in.DegradedReasons) > 0 {
		out.DegradedReasons = append([]string(nil), in.DegradedReasons...)
	}
	if in.ControlLink != nil {
		copied := *in.ControlLink
		if in.ControlLink.ActiveSubscription != nil {
			sub := *in.ControlLink.ActiveSubscription
			if in.ControlLink.ActiveSubscription.Events != nil {
				sub.Events = append([]string(nil), in.ControlLink.ActiveSubscription.Events...)
			}
			copied.ActiveSubscription = &sub
		}
		if in.ControlLink.ConnectedSinceUnixMS != nil {
			v := *in.ControlLink.ConnectedSinceUnixMS
			copied.ConnectedSinceUnixMS = &v
		}
		if in.ControlLink.NextBackoffMS != nil {
			v := *in.ControlLink.NextBackoffMS
			copied.NextBackoffMS = &v
		}
		out.ControlLink = &copied
	}
	if in.ExternalProbe != nil {
		ext := *in.ExternalProbe
		if in.ExternalProbe.CheckedAt != nil {
			t := *in.ExternalProbe.CheckedAt
			ext.CheckedAt = &t
		}
		out.ExternalProbe = &ext
	}
	if in.Protocols != nil {
		out.Protocols = make([]nodeDiagnosticProtocolResult, len(in.Protocols))
		for i, p := range in.Protocols {
			cp := p
			if p.CheckedAt != nil {
				t := *p.CheckedAt
				cp.CheckedAt = &t
			}
			if p.ExternalProbe != nil {
				ep := *p.ExternalProbe
				if p.ExternalProbe.CheckedAt != nil {
					t := *p.ExternalProbe.CheckedAt
					ep.CheckedAt = &t
				}
				if p.ExternalProbe.LatencyMS != nil {
					v := *p.ExternalProbe.LatencyMS
					ep.LatencyMS = &v
				}
				cp.ExternalProbe = &ep
			}
			out.Protocols[i] = cp
		}
	}
	return out
}

func diagnosticEndpointsFromModels(endpoints []model.ProtocolEndpoint) []networkcap.NodeDiagnosticEndpoint {
	out := make([]networkcap.NodeDiagnosticEndpoint, 0, len(endpoints))
	for _, ep := range endpoints {
		kind := strings.ToLower(strings.TrimSpace(ep.ServiceKind))
		if kind == "" {
			kind = "listener"
		}
		proto := strings.ToLower(strings.TrimSpace(ep.Protocol))
		transport := diagnosticTransportFromNetworks(nodeDiagnosticEndpointNetworks(proto))
		tag := ""
		if kind == "forward" {
			id := ep.ForwardPublicID()
			if id > 0 {
				tag = fmt.Sprintf("entry-%d", id)
			}
			if strings.EqualFold(strings.TrimSpace(ep.ForwardNetwork), "tcp") {
				transport = "tcp"
			} else {
				transport = "tcp+udp"
			}
			if proto == "" {
				proto = "direct"
			}
		} else if ep.ID > 0 {
			tag = fmt.Sprintf("endpoint-%d", ep.ID)
		}
		out = append(out, networkcap.NodeDiagnosticEndpoint{
			ID:          ep.ID,
			NodeID:      ep.NodeID,
			Name:        strings.TrimSpace(ep.Name),
			ServiceKind: kind,
			InboundTag:  tag,
			Protocol:    proto,
			Transport:   transport,
			Port:        ep.Port,
			PublicPort:  ep.PublicPort,
		})
	}
	return out
}

func diagnosticTransportFromNetworks(networks []string) string {
	hasTCP, hasUDP := false, false
	for _, netName := range networks {
		switch strings.ToLower(strings.TrimSpace(netName)) {
		case "tcp":
			hasTCP = true
		case "udp":
			hasUDP = true
		}
	}
	switch {
	case hasTCP && hasUDP:
		return "tcp+udp"
	case hasUDP:
		return "udp"
	default:
		return "tcp"
	}
}

func diagnosticTargetNetworks(target networkcap.NodeDiagnosticEndpoint) []string {
	switch strings.ToLower(strings.TrimSpace(target.Transport)) {
	case "tcp+udp":
		return []string{"tcp", "udp"}
	case "udp":
		return []string{"udp"}
	case "tcp":
		return []string{"tcp"}
	default:
		if target.ServiceKind == "forward" || target.ServiceKind == "port_forward" {
			return []string{"tcp", "udp"}
		}
		return nodeDiagnosticEndpointNetworks(target.Protocol)
	}
}

func newNodeDiagnosticSnapshot(nodeID uint, endpoints []model.ProtocolEndpoint) nodeDiagnosticSnapshot {
	return newNodeDiagnosticSnapshotFromTargets(nodeID, diagnosticEndpointsFromModels(endpoints), time.Now().UTC())
}

func newNodeDiagnosticSnapshotFromTargets(nodeID uint, targets []networkcap.NodeDiagnosticEndpoint, now time.Time) nodeDiagnosticSnapshot {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ts := now.UTC()
	protocols := make([]nodeDiagnosticProtocolResult, 0, len(targets))
	for _, target := range targets {
		kind := target.ServiceKind
		if kind == "" {
			kind = "listener"
		}
		proto := strings.ToLower(strings.TrimSpace(target.Protocol))
		if kind == "forward" && proto == "" {
			proto = "direct"
		}
		transport := strings.ToLower(strings.TrimSpace(target.Transport))
		if transport == "" {
			transport = diagnosticTransportFromNetworks(diagnosticTargetNetworks(target))
		}
		protocols = append(protocols, nodeDiagnosticProtocolResult{
			Name:            strings.TrimSpace(target.Name),
			ServiceKind:     kind,
			Protocol:        proto,
			Transport:       transport,
			InboundTag:      strings.TrimSpace(target.InboundTag),
			LandingName:     strings.TrimSpace(target.LandingName),
			LandingProtocol: strings.ToLower(strings.TrimSpace(target.LandingProtocol)),
			Status:          nodeDiagnosticError,
			Reason:          "not_checked",
			FaultSegment:    "unknown",
			EvidenceSource:  "none",
			CheckedAt:       &ts,
		})
	}
	return nodeDiagnosticSnapshot{
		targets:        slices.Clone(targets),
		NodeID:         nodeID,
		Status:         nodeDiagnosticError,
		CheckedAt:      &ts,
		EvidenceSource: "none",
		Checks: nodeDiagnosticChecks{
			SSH:  nodeDiagnosticError,
			Zero: nodeDiagnosticError,
		},
		Protocols: protocols,
	}
}

var canonicalDegradedReasonCodes = map[string]struct{}{
	"config_rollback_failed":        {},
	"config_rollback_unconfirmed":   {},
	"inbound_listener_isolated":     {},
	"inbound_listener_missing":      {},
	"inbound_listener_recovering":   {},
	"inbound_listener_circuit_open": {},
	"inbound_listener_degraded":     {},
	"inbound_capacity_waiting":      {},
	"forwarding_not_ready":          {},
	"metadata_budget_exhausted":     {},
	"isolated_components":           {},
	"pending_cleanup":               {},
	"control_link_degraded":         {},
	"kernel_degraded":               {},
	"unknown_degraded_reason":       {},
}

var canonicalControlLinkPhases = map[string]struct{}{
	"connected":    {},
	"connecting":   {},
	"reconnecting": {},
	"disconnected": {},
	"backoff":      {},
	"stopped":      {},
	"idle":         {},
	"degraded":     {},
	"error":        {},
	"unknown":      {},
}

var canonicalControlLinkSchemes = map[string]struct{}{
	"ws":    {},
	"wss":   {},
	"http":  {},
	"https": {},
	"grpc":  {},
	"grpcs": {},
	"unix":  {},
}

var canonicalControlLinkErrors = map[string]struct{}{
	"connection_refused":          {},
	"handshake_failed":            {},
	"auth_failed":                 {},
	"timeout":                     {},
	"tls_error":                   {},
	"dns_error":                   {},
	"disconnected":                {},
	"protocol_error":              {},
	"control_link_error_redacted": {},
}

var canonicalControlLinkEvents = map[string]struct{}{
	"config.changed":            {},
	"flow.started":              {},
	"flow.updated":              {},
	"flow.completed":            {},
	"stats.device_load_sampled": {},
	"health.changed":            {},
	"maintenance.changed":       {},
	"inbound.changed":           {},
}

var canonicalRecoveryPhases = map[string]struct{}{
	"scheduled":    {},
	"closing_old":  {},
	"rebuilding":   {},
	"recovered":    {},
	"circuit_open": {},
	"idle":         {},
}

func sanitizeRecoveryPhase(raw string) string {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return ""
	}
	if _, ok := canonicalRecoveryPhases[trimmed]; ok {
		return trimmed
	}
	return "unknown"
}

func sanitizeControlLinkURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	switch scheme {
	case "ws", "wss", "http", "https", "grpc", "grpcs":
	default:
		return ""
	}
	clean := url.URL{
		Scheme: scheme,
		Host:   parsed.Host,
		Path:   parsed.Path,
	}
	return clean.String()
}

func sanitizeControlLinkSnapshot(in *zeroadapter.ControlLinkSnapshot, forDiagnostics bool) *zeroadapter.ControlLinkSnapshot {
	if in == nil {
		return nil
	}
	out := &zeroadapter.ControlLinkSnapshot{
		ConnectAttempts:     in.ConnectAttempts,
		SuccessfulConnects:  in.SuccessfulConnects,
		Disconnects:         in.Disconnects,
		ConsecutiveFailures: in.ConsecutiveFailures,
	}
	if phase := strings.ToLower(strings.TrimSpace(in.Phase)); phase != "" {
		if _, ok := canonicalControlLinkPhases[phase]; ok {
			out.Phase = phase
		} else {
			out.Phase = "unknown"
		}
	}
	if scheme := strings.ToLower(strings.TrimSpace(in.ActiveScheme)); scheme != "" {
		if _, ok := canonicalControlLinkSchemes[scheme]; ok {
			out.ActiveScheme = scheme
		}
	}
	if !forDiagnostics {
		out.ConnectedURL = sanitizeControlLinkURL(in.ConnectedURL)
	}
	if lastErr := strings.TrimSpace(in.LastError); lastErr != "" {
		lower := strings.ToLower(lastErr)
		if _, ok := canonicalControlLinkErrors[lower]; ok {
			out.LastError = lower
		} else {
			out.LastError = "control_link_error_redacted"
		}
	}
	if in.ConnectedSinceUnixMS != nil {
		v := *in.ConnectedSinceUnixMS
		out.ConnectedSinceUnixMS = &v
	}
	if in.NextBackoffMS != nil {
		v := *in.NextBackoffMS
		out.NextBackoffMS = &v
	}
	if in.ActiveSubscription != nil {
		sub := &zeroadapter.ControlLinkSubscription{
			Enabled: in.ActiveSubscription.Enabled,
		}
		if len(in.ActiveSubscription.Events) > 0 {
			seen := make(map[string]struct{}, len(in.ActiveSubscription.Events))
			for _, evt := range in.ActiveSubscription.Events {
				code := strings.ToLower(strings.TrimSpace(evt))
				if _, ok := canonicalControlLinkEvents[code]; !ok {
					continue
				}
				if _, dup := seen[code]; dup {
					continue
				}
				seen[code] = struct{}{}
				sub.Events = append(sub.Events, code)
			}
		}
		out.ActiveSubscription = sub
	}
	return out
}

func applyControlHealthMetadata(snapshot *nodeDiagnosticSnapshot, health zeroadapter.ControlHealth) {
	snapshot.ControlLink = sanitizeControlLinkSnapshot(health.ControlLink, true)
	if health.ForwardingReady != nil {
		v := *health.ForwardingReady
		snapshot.ForwardingReady = &v
	}
	snapshot.IsolatedInbounds = health.IsolatedInbounds
	snapshot.MissingInbounds = health.MissingInbounds
	if len(health.DegradedReasons) > 0 {
		snapshot.DegradedReasons = sanitizeDegradedReasons(health.DegradedReasons)
	}
	snapshot.LegacyIsolationWithoutDetails = health.HasLegacyIsolationWithoutDetails()
}

func sanitizeDegradedReasons(reasons []string) []string {
	out := make([]string, 0, len(reasons))
	seen := make(map[string]struct{}, len(reasons))
	for _, r := range reasons {
		code := strings.ToLower(strings.TrimSpace(r))
		if code == "" {
			continue
		}
		// Core appends counts or inbound tags. Never return the free-form suffix.
		switch prefix, _, _ := strings.Cut(code, ":"); prefix {
		case "missing_inbounds", "inbound_missing":
			code = "inbound_listener_missing"
		case "inbound_capacity_waiting":
			code = "inbound_capacity_waiting"
		case "isolated_components":
			code = "isolated_components"
		case "isolated_inbounds":
			code = "inbound_listener_isolated"
		case "pending_resource_cleanup":
			code = "pending_cleanup"
		}
		if _, ok := canonicalDegradedReasonCodes[code]; !ok {
			code = "unknown_degraded_reason"
		}
		if _, ok := seen[code]; ok {
			continue
		}
		seen[code] = struct{}{}
		out = append(out, code)
	}
	return out
}

func evaluateNodeDiagnosticSnapshot(snapshot *nodeDiagnosticSnapshot, endpoints []model.ProtocolEndpoint, output string) {
	evaluateNodeDiagnosticSnapshotTargets(snapshot, diagnosticEndpointsFromModels(endpoints), output, nil, time.Now().UTC())
}

func evaluateNodeDiagnosticSnapshotTargets(snapshot *nodeDiagnosticSnapshot, targets []networkcap.NodeDiagnosticEndpoint, output string, health *zeroadapter.ControlHealth, now time.Time) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ts := now.UTC()
	snapshot.CheckedAt = &ts
	snapshot.Checks.SSH = nodeDiagnosticHealthy
	statusText := extractNodeDiagnosticSection(output, "STATUS")
	if !nodeDiagnosticRuntimeAvailable(statusText) {
		snapshot.Checks.Zero = nodeDiagnosticError
		snapshot.Status = nodeDiagnosticError
		snapshot.Reason = "zero_unavailable"
		snapshot.EvidenceSource = "ssh_listeners"
		for index := range snapshot.Protocols {
			snapshot.Protocols[index].Status = nodeDiagnosticError
			snapshot.Protocols[index].Reason = "zero_unavailable"
			snapshot.Protocols[index].FaultSegment = "control_plane"
			snapshot.Protocols[index].EvidenceSource = "ssh_listeners"
			snapshot.Protocols[index].CheckedAt = &ts
			snapshot.Protocols[index].NextStep = "检查宿主机 zero.service 状态并在需要时通过维护入口修复"
		}
		finalizeNodeDiagnosticSummary(snapshot, false)
		return
	}

	snapshot.Checks.Zero = nodeDiagnosticHealthy
	evaluateNodeDiagnosticListenersTargets(snapshot, targets, extractNodeDiagnosticSection(output, "SS"), health, now)
}

func evaluateNodeDiagnosticListeners(snapshot *nodeDiagnosticSnapshot, endpoints []model.ProtocolEndpoint, ssOutput string) {
	evaluateNodeDiagnosticListenersTargets(snapshot, diagnosticEndpointsFromModels(endpoints), ssOutput, nil, time.Now().UTC())
}

func evaluateNodeDiagnosticListenersTargets(snapshot *nodeDiagnosticSnapshot, targets []networkcap.NodeDiagnosticEndpoint, ssOutput string, health *zeroadapter.ControlHealth, now time.Time) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ts := now.UTC()
	snapshot.CheckedAt = &ts
	snapshot.Checks.SSH = nodeDiagnosticHealthy
	snapshot.Checks.Zero = nodeDiagnosticHealthy
	snapshot.EvidenceSource = "ssh_listeners"
	if health != nil {
		applyControlHealthMetadata(snapshot, *health)
		if !health.IsHealthy() && !health.HasLegacyIsolationWithoutDetails() && health.IsolatedInbounds == 0 && health.MissingInbounds == 0 {
			snapshot.Checks.Zero = nodeDiagnosticDegraded
		}
	}
	listeners := parseNodeDiagnosticListeners(ssOutput)
	for index, target := range targets {
		snapshot.Protocols[index].CheckedAt = &ts
		snapshot.Protocols[index].EvidenceSource = "ssh_listeners"
		if target.Port <= 0 || target.Port > 65535 {
			snapshot.Protocols[index].Status = nodeDiagnosticError
			snapshot.Protocols[index].Reason = "config_invalid"
			snapshot.Protocols[index].FaultSegment = "publication"
			snapshot.Protocols[index].NextStep = "修正该服务的本机监听配置后重新发布"
			continue
		}
		if nodeDiagnosticTargetListening(target, listeners) {
			snapshot.Protocols[index].Status = nodeDiagnosticHealthy
			snapshot.Protocols[index].Reason = ""
			snapshot.Protocols[index].FaultSegment = ""
			snapshot.Protocols[index].NextStep = ""
			continue
		}
		if target.PendingPublish {
			snapshot.Protocols[index].Status = nodeDiagnosticPending
			snapshot.Protocols[index].Reason = "publish_pending"
			snapshot.Protocols[index].FaultSegment = "publication"
			snapshot.Protocols[index].NextStep = "该条目有待发布变更，等待配置同步完成后再复检"
			continue
		}
		snapshot.Protocols[index].Status = nodeDiagnosticError
		snapshot.Protocols[index].Reason = "listener_unavailable"
		snapshot.Protocols[index].FaultSegment = "local_listener"
		snapshot.Protocols[index].NextStep = "本机监听缺失，请检查端口冲突、重新发布配置或在内核页核对状态"
	}

	// If SSH confirms all configured listeners exist yet legacy control health still
	// reports isolated/missing inbounds, preserve that warning instead of masking it.
	if health != nil && (health.IsolatedInbounds > 0 || health.MissingInbounds > 0) {
		anyFailed := false
		for _, p := range snapshot.Protocols {
			if p.Status == nodeDiagnosticError || p.Status == nodeDiagnosticDegraded {
				anyFailed = true
				break
			}
		}
		if !anyFailed {
			snapshot.LegacyIsolationWithoutDetails = true
		} else {
			// SSH pinpointed concrete missing listener(s), so details are no longer unknown.
			snapshot.LegacyIsolationWithoutDetails = false
		}
	}

	finalizeNodeDiagnosticSummary(snapshot, snapshot.Source == "control_link" || (health != nil && health.CoreInstanceID != ""))
}

func evaluateNodeDiagnosticFromControlHealth(
	snapshot *nodeDiagnosticSnapshot,
	targets []networkcap.NodeDiagnosticEndpoint,
	health zeroadapter.ControlHealth,
	now time.Time,
) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ts := now.UTC()
	snapshot.CheckedAt = &ts
	if snapshot.Source == "" {
		snapshot.Source = "control_link"
	}
	if snapshot.Source == "control_link" {
		snapshot.Checks.SSH = nodeDiagnosticSkipped
	}
	snapshot.Checks.Zero = nodeDiagnosticHealthy
	applyControlHealthMetadata(snapshot, health)
	if !health.IsHealthy() && health.ForwardingReady != nil && !*health.ForwardingReady {
		snapshot.Checks.Zero = nodeDiagnosticError
	} else if !health.IsHealthy() {
		snapshot.Checks.Zero = nodeDiagnosticDegraded
	}
	snapshot.EvidenceSource = "control_health"

	byTag := make(map[string][]zeroadapter.ControlInboundListenerHealth, len(health.InboundListeners))
	var untagged []zeroadapter.ControlInboundListenerHealth
	for _, item := range health.InboundListeners {
		tag := strings.TrimSpace(item.Tag)
		if tag != "" {
			byTag[tag] = append(byTag[tag], item)
		} else {
			untagged = append(untagged, item)
		}
	}

	matchListener := func(target networkcap.NodeDiagnosticEndpoint) (zeroadapter.ControlInboundListenerHealth, bool) {
		if target.InboundTag != "" {
			candidates := byTag[target.InboundTag]
			if len(candidates) == 0 {
				return zeroadapter.ControlInboundListenerHealth{}, false
			}
			for _, item := range candidates {
				if int(item.ListenPort) == target.Port && listenerMatchesTargetTransport(item, target) {
					return item, true
				}
			}
			for _, item := range candidates {
				if int(item.ListenPort) == target.Port {
					return item, true
				}
			}
			return candidates[0], true
		}
		// Defensive fallback only for synthetic untagged targets: never cross-match a tagged listener.
		for _, item := range untagged {
			if int(item.ListenPort) == target.Port && target.Port > 0 && listenerMatchesTargetTransport(item, target) {
				return item, true
			}
		}
		return zeroadapter.ControlInboundListenerHealth{}, false
	}

	for index, target := range targets {
		p := &snapshot.Protocols[index]
		p.CheckedAt = &ts
		p.EvidenceSource = "control_health"
		if (target.NodeID != 0 && snapshot.NodeID != 0 && target.NodeID != snapshot.NodeID) || target.Port <= 0 || target.Port > 65535 {
			p.Status = nodeDiagnosticError
			p.Reason = "config_invalid"
			p.FaultSegment = "publication"
			p.NextStep = "修正该服务的监听配置后重新发布"
			continue
		}
		listener, found := matchListener(target)
		if !found {
			if target.PendingPublish {
				p.Status = nodeDiagnosticPending
				p.Reason = "publish_pending"
				p.FaultSegment = "publication"
				p.NextStep = "该条目尚未完成配置发布，等待发布完成后重新检测"
				continue
			}
			p.Status = nodeDiagnosticError
			p.Reason = "listener_unavailable"
			p.FaultSegment = "local_listener"
			p.NextStep = "该已发布入口未出现在 Zero 运行监听中，请核对配置发布或在内核页检查隔离状态"
			continue
		}

		portPresent := listener.ListenPort > 0
		portMatches := portPresent && int(listener.ListenPort) == target.Port
		hasTCP, hasUDP := parseTransportNetworks(listener.Transport)
		transportPresent := hasTCP || hasUDP
		transportMatches := transportPresent && listenerMatchesTargetTransport(listener, target)

		// Separate pending unpublished changes from the old running listener on a
		// different port or transport (even if the old port is missing/isolated or ready).
		if target.PendingPublish && (!portMatches || !transportMatches) {
			p.Status = nodeDiagnosticPending
			p.Reason = "publish_pending"
			p.FaultSegment = "publication"
			p.NextStep = "该条目有待发布变更，当前运行监听与新端口或传输协议尚未同步，等待发布完成后复检"
			continue
		}

		if listener.Recovery != nil {
			p.RecoveryPhase = sanitizeRecoveryPhase(listener.Recovery.Phase)
		}
		p.CapacityWaiting = listener.CapacityWaiting

		if portPresent && !portMatches {
			p.Status = nodeDiagnosticError
			p.Reason = "listener_unavailable"
			p.FaultSegment = "local_listener"
			p.NextStep = "当前运行监听端口与已发布配置不一致，请核对配置发布或在内核页检查状态"
			continue
		}

		state := listener.NormalizedState()
		switch {
		case state == "circuit_open":
			p.Status = nodeDiagnosticError
			p.Reason = "listener_circuit_open"
			p.FaultSegment = "local_listener"
			p.NextStep = "入口自动恢复已熔断，请检查端口占用或内核故障后重新应用配置"
		case listener.Isolated || state == "isolated":
			p.Status = nodeDiagnosticError
			p.Reason = "listener_isolated"
			p.FaultSegment = "local_listener"
			p.NextStep = "该入口已被 Zero 监督隔离，请查看内核故障并重新发布配置或等待重建"
		case state == "recovering":
			p.Status = nodeDiagnosticDegraded
			p.Reason = "listener_recovering"
			p.FaultSegment = "local_listener"
			p.NextStep = "Zero 正在自动退避重建该监听，稍后再次运行诊断确认是否恢复"
		case listener.Missing || state == "missing" || state == "starting" || (listener.Ready != nil && !*listener.Ready):
			p.Status = nodeDiagnosticError
			p.Reason = "listener_unavailable"
			p.FaultSegment = "local_listener"
			p.NextStep = "该入口本机监听未就绪，请检查端口冲突或重新下发配置"
		case !portPresent || !transportPresent:
			p.Status = nodeDiagnosticUnknown
			p.Reason = "incomplete_listener_evidence"
			p.FaultSegment = "unknown"
			p.NextStep = "控制通道健康帧缺少该入口的端口或传输协议证据，无法确认监听正常；请升级 Zero 内核或通过 SSH 复核"
		case !transportMatches:
			p.Status = nodeDiagnosticError
			p.Reason = "listener_unavailable"
			p.FaultSegment = "local_listener"
			p.NextStep = "本机运行监听未覆盖该入口所需的全部传输协议（TCP/UDP），请检查端口占用并重新发布配置"
		case !listenerHasExplicitReadyProof(listener):
			p.Status = nodeDiagnosticUnknown
			p.Reason = "incomplete_listener_evidence"
			p.FaultSegment = "unknown"
			p.NextStep = "控制通道健康帧未明确报告该入口就绪状态，无法确认监听正常；请稍后重试或通过 SSH 复核"
		case listener.CapacityWaiting:
			p.Status = nodeDiagnosticDegraded
			p.Reason = "capacity_waiting"
			p.FaultSegment = "admission_capacity"
			p.NextStep = "本机监听已开启，但接入并发/连接槽位繁忙，请检查连接积压或调大并发配额"
		default:
			p.Status = nodeDiagnosticHealthy
			p.Reason = ""
			p.FaultSegment = ""
			p.NextStep = ""
		}
	}

	finalizeNodeDiagnosticSummary(snapshot, true)
}

func parseTransportNetworks(raw string) (hasTCP, hasUDP bool) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return false, false
	}
	tokens := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == '+' || r == ',' || r == '/' || r == ' ' || r == '\t'
	})
	for _, token := range tokens {
		switch token {
		case "tcp":
			hasTCP = true
		case "udp":
			hasUDP = true
		}
	}
	return hasTCP, hasUDP
}

func listenerHasExplicitReadyProof(listener zeroadapter.ControlInboundListenerHealth) bool {
	if listener.Isolated || listener.Missing {
		return false
	}
	state := listener.NormalizedState()
	if state != "" {
		if state != "ready" {
			return false
		}
		if listener.Ready != nil {
			return *listener.Ready
		}
		return true
	}
	return listener.Ready != nil && *listener.Ready
}

func listenerMatchesTargetTransport(listener zeroadapter.ControlInboundListenerHealth, target networkcap.NodeDiagnosticEndpoint) bool {
	hasTCP, hasUDP := parseTransportNetworks(listener.Transport)
	if !hasTCP && !hasUDP {
		return false
	}
	want := diagnosticTargetNetworks(target)
	for _, netName := range want {
		switch netName {
		case "tcp":
			if !hasTCP {
				return false
			}
		case "udp":
			if !hasUDP {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// evaluateNodeDiagnosticFromLegacyControlHealth handles older Zero kernels that
// do not populate HealthSnapshot.inbound_listeners when SSH is unavailable.
// Configuration presence (`cfg.Listeners`) can identify definite absences, but
// NEVER proves a live socket is accepting traffic on an older kernel.
func evaluateNodeDiagnosticFromLegacyControlHealth(
	snapshot *nodeDiagnosticSnapshot,
	targets []networkcap.NodeDiagnosticEndpoint,
	health zeroadapter.ControlHealth,
	cfg *zeroadapter.ControlConfigSnapshot,
	now time.Time,
) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ts := now.UTC()
	snapshot.CheckedAt = &ts
	snapshot.Source = "control_link"
	snapshot.Checks.SSH = nodeDiagnosticSkipped
	applyControlHealthMetadata(snapshot, health)

	if health.HasLegacyIsolationWithoutDetails() {
		snapshot.Checks.Zero = nodeDiagnosticDegraded
		snapshot.EvidenceSource = "legacy_control_health"
		snapshot.LegacyIsolationWithoutDetails = true
		for index, target := range targets {
			p := &snapshot.Protocols[index]
			p.CheckedAt = &ts
			p.EvidenceSource = "legacy_control_health"
			if target.PendingPublish {
				p.Status = nodeDiagnosticPending
				p.Reason = "publish_pending"
				p.FaultSegment = "publication"
				p.NextStep = "该条目存在待发布变更，等待配置同步完成后再检测"
				continue
			}
			p.Status = nodeDiagnosticUnknown
			p.Reason = "legacy_isolated_unknown"
			p.FaultSegment = "local_listener"
			p.NextStep = "旧版内核仅报告隔离数量，请升级 Zero 内核或配置 SSH 复核具体端口"
		}
		finalizeNodeDiagnosticSummary(snapshot, true)
		return
	}

	if !health.IsHealthy() {
		snapshot.Checks.Zero = nodeDiagnosticError
		snapshot.EvidenceSource = "legacy_control_health"
		for index, target := range targets {
			p := &snapshot.Protocols[index]
			p.CheckedAt = &ts
			p.EvidenceSource = "legacy_control_health"
			if target.PendingPublish {
				p.Status = nodeDiagnosticPending
				p.Reason = "publish_pending"
				p.FaultSegment = "publication"
				continue
			}
			p.Status = nodeDiagnosticError
			p.Reason = "zero_unavailable"
			p.FaultSegment = "control_plane"
			p.NextStep = "Zero 健康检查返回异常，请检查节点内核状态或通过 SSH 复核"
		}
		finalizeNodeDiagnosticSummary(snapshot, true)
		return
	}

	// Old kernel reported healthy=true without per-listener runtime status and
	// without SSH verification. Never report healthy solely from config presence.
	snapshot.Checks.Zero = nodeDiagnosticHealthy
	snapshot.EvidenceSource = "legacy_control_health"
	var configuredListeners []nodeDiagnosticListener
	configuredByTag := map[string]struct{}{}
	if cfg != nil {
		configuredListeners = controlConfigListenersToDiagnostic(cfg.Listeners)
		for _, l := range cfg.Listeners {
			if tag := strings.TrimSpace(l.Tag); tag != "" {
				configuredByTag[tag] = struct{}{}
			}
		}
	}
	for index, target := range targets {
		p := &snapshot.Protocols[index]
		p.CheckedAt = &ts
		p.EvidenceSource = "legacy_control_health"
		if target.Port <= 0 || target.Port > 65535 {
			p.Status = nodeDiagnosticError
			p.Reason = "config_invalid"
			p.FaultSegment = "publication"
			p.NextStep = "修正该服务的监听配置后重新发布"
			continue
		}
		if target.PendingPublish {
			p.Status = nodeDiagnosticPending
			p.Reason = "publish_pending"
			p.FaultSegment = "publication"
			p.NextStep = "该条目有待发布变更，等待配置同步完成后再检测"
			continue
		}
		if cfg != nil {
			_, tagPresent := configuredByTag[target.InboundTag]
			if !tagPresent && !nodeDiagnosticTargetListening(target, configuredListeners) {
				p.Status = nodeDiagnosticError
				p.Reason = "listener_unavailable"
				p.FaultSegment = "local_listener"
				p.NextStep = "当前运行配置中未包含该入口，请重新发布节点配置"
				continue
			}
		}
		p.Status = nodeDiagnosticUnknown
		p.Reason = "unverified_legacy_kernel"
		p.FaultSegment = "unknown"
		p.NextStep = "旧版内核未上报逐入口监听状态，且无 SSH 复核，建议升级 Zero 内核或验证 SSH 后再检测"
	}
	finalizeNodeDiagnosticSummary(snapshot, true)
}

func evaluateNodeDiagnosticControlHealthTimeout(
	snapshot *nodeDiagnosticSnapshot,
	targets []networkcap.NodeDiagnosticEndpoint,
	timedOut bool,
	now time.Time,
) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ts := now.UTC()
	snapshot.CheckedAt = &ts
	snapshot.Source = "control_link"
	snapshot.Checks.SSH = nodeDiagnosticSkipped
	snapshot.Checks.Zero = nodeDiagnosticUnknown
	snapshot.EvidenceSource = "none"
	reason := "control_health_failed"
	nextStep := "控制通道健康查询失败且无 SSH 复核，请稍后重试或配置 SSH 排查"
	if timedOut {
		reason = "health_timeout"
		nextStep = "控制通道健康采样超时，无有效监听证据；请检查节点负载或网络延迟后重试"
	}
	snapshot.Reason = reason
	for index, target := range targets {
		p := &snapshot.Protocols[index]
		p.CheckedAt = &ts
		p.EvidenceSource = "none"
		if target.PendingPublish {
			p.Status = nodeDiagnosticPending
			p.Reason = "publish_pending"
			p.FaultSegment = "publication"
			p.NextStep = "该条目有待发布变更，等待配置同步完成后再检测"
			continue
		}
		p.Status = nodeDiagnosticUnknown
		p.Reason = reason
		p.FaultSegment = "control_plane"
		p.NextStep = nextStep
	}
	finalizeNodeDiagnosticSummary(snapshot, true)
}

func controlConfigListenersToDiagnostic(active []zeroadapter.ControlListenerSnapshot) []nodeDiagnosticListener {
	listeners := make([]nodeDiagnosticListener, 0, len(active)*2)
	seen := make(map[string]struct{}, len(active)*2)
	add := func(network string, port uint16) {
		if port == 0 {
			return
		}
		key := network + "|" + strconv.Itoa(int(port))
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		listeners = append(listeners, nodeDiagnosticListener{Network: network, Port: port})
	}
	for _, listener := range active {
		proto := strings.ToLower(strings.TrimSpace(listener.Protocol))
		switch proto {
		case "hysteria2", "tuic", "wireguard":
			add("udp", listener.ListenPort)
		default:
			add("tcp", listener.ListenPort)
			if listener.UDPEnabled {
				add("udp", listener.ListenPort)
			}
		}
	}
	return listeners
}

// evaluateNodeDiagnosticFromControlListeners is retained for unit tests exercising
// direct listener matching against ControlListenerSnapshot slices.
func evaluateNodeDiagnosticFromControlListeners(snapshot *nodeDiagnosticSnapshot, endpoints []model.ProtocolEndpoint, active []zeroadapter.ControlListenerSnapshot) {
	snapshot.Source = "control_link"
	snapshot.Checks.SSH = nodeDiagnosticSkipped
	snapshot.Checks.Zero = nodeDiagnosticHealthy
	listeners := controlConfigListenersToDiagnostic(active)
	for index, endpoint := range endpoints {
		if endpoint.Port <= 0 || endpoint.Port > 65535 {
			snapshot.Protocols[index].Status = nodeDiagnosticError
			snapshot.Protocols[index].Reason = "config_invalid"
			continue
		}
		if nodeDiagnosticEndpointListening(endpoint, listeners) {
			snapshot.Protocols[index].Status = nodeDiagnosticHealthy
			snapshot.Protocols[index].Reason = ""
			continue
		}
		snapshot.Protocols[index].Status = nodeDiagnosticError
		snapshot.Protocols[index].Reason = "listener_unavailable"
	}
	snapshot.Status = nodeDiagnosticHealthy
	for _, protocol := range snapshot.Protocols {
		if protocol.Status != nodeDiagnosticHealthy {
			snapshot.Status = nodeDiagnosticError
			break
		}
	}
}

func markNodeDiagnosticSSHUnavailable(snapshot *nodeDiagnosticSnapshot) {
	now := time.Now().UTC()
	snapshot.CheckedAt = &now
	snapshot.Status = nodeDiagnosticError
	snapshot.Reason = "ssh_unavailable"
	snapshot.EvidenceSource = "none"
	snapshot.Checks.SSH = nodeDiagnosticError
	snapshot.Checks.Zero = nodeDiagnosticError
	for index := range snapshot.Protocols {
		snapshot.Protocols[index].Status = nodeDiagnosticError
		snapshot.Protocols[index].Reason = "ssh_unavailable"
		snapshot.Protocols[index].FaultSegment = "control_plane"
		snapshot.Protocols[index].EvidenceSource = "none"
		snapshot.Protocols[index].CheckedAt = &now
		snapshot.Protocols[index].NextStep = "请检查节点 SSH 连通性或等待反向控制通道恢复"
	}
	finalizeNodeDiagnosticSummary(snapshot, false)
}

func evaluateNodeDiagnosticFromControlPlane(snapshot *nodeDiagnosticSnapshot, endpoints []model.ProtocolEndpoint, zeroHealthy, pendingPublish bool) {
	targets := diagnosticEndpointsFromModels(endpoints)
	if pendingPublish {
		for i := range targets {
			targets[i].PendingPublish = true
		}
	}
	evaluateNodeDiagnosticWithoutLiveEvidence(snapshot, targets, zeroHealthy, time.Now().UTC())
}

// evaluateNodeDiagnosticWithoutLiveEvidence is used when neither a live reverse
// control link nor SSH is available. An online connector heartbeat NEVER proves
// local listeners are actually bound and accepting traffic.
func evaluateNodeDiagnosticWithoutLiveEvidence(snapshot *nodeDiagnosticSnapshot, targets []networkcap.NodeDiagnosticEndpoint, connectorHealthy bool, now time.Time) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ts := now.UTC()
	snapshot.CheckedAt = &ts
	snapshot.Source = "connector"
	snapshot.Checks.SSH = nodeDiagnosticSkipped
	snapshot.EvidenceSource = "none"
	if !connectorHealthy {
		snapshot.Checks.Zero = nodeDiagnosticError
		snapshot.Reason = "zero_unavailable"
		for index := range snapshot.Protocols {
			snapshot.Protocols[index].Status = nodeDiagnosticError
			snapshot.Protocols[index].Reason = "zero_unavailable"
			snapshot.Protocols[index].FaultSegment = "control_plane"
			snapshot.Protocols[index].EvidenceSource = "none"
			snapshot.Protocols[index].CheckedAt = &ts
			snapshot.Protocols[index].NextStep = "节点控制面与上报均未就绪，请检查宿主机服务状态"
		}
		snapshot.Status = nodeDiagnosticError
		finalizeNodeDiagnosticSummary(snapshot, false)
		return
	}
	snapshot.Checks.Zero = nodeDiagnosticUnknown
	snapshot.Reason = "no_runtime_evidence"
	for index, target := range targets {
		p := &snapshot.Protocols[index]
		p.CheckedAt = &ts
		p.EvidenceSource = "none"
		if target.Port <= 0 || target.Port > 65535 {
			p.Status = nodeDiagnosticError
			p.Reason = "config_invalid"
			p.FaultSegment = "publication"
			p.NextStep = "修正该服务的监听配置后重新发布"
			continue
		}
		if target.PendingPublish {
			p.Status = nodeDiagnosticPending
			p.Reason = "publish_pending"
			p.FaultSegment = "publication"
			p.NextStep = "该条目有待发布变更，等待配置同步完成后再检测"
			continue
		}
		p.Status = nodeDiagnosticUnknown
		p.Reason = "no_runtime_evidence"
		p.FaultSegment = "unknown"
		p.NextStep = "仅收到节点心跳上报，缺少反向控制健康帧和 SSH 复核；请建立反向控制或验证 SSH 后再检测"
	}
	finalizeNodeDiagnosticSummary(snapshot, false)
}

func finalizeNodeDiagnosticSummary(snapshot *nodeDiagnosticSnapshot, controlOnline bool) {
	var (
		healthyCount  int
		degradedCount int
		errorCount    int
		pendingCount  int
		unknownCount  int
	)
	for _, p := range snapshot.Protocols {
		switch p.Status {
		case nodeDiagnosticHealthy:
			healthyCount++
		case nodeDiagnosticDegraded:
			degradedCount++
		case nodeDiagnosticError:
			errorCount++
		case nodeDiagnosticPending:
			pendingCount++
		case nodeDiagnosticUnknown, nodeDiagnosticStale:
			unknownCount++
		default:
			errorCount++
		}
	}

	total := len(snapshot.Protocols)

	switch {
	case snapshot.LegacyIsolationWithoutDetails:
		snapshot.Status = nodeDiagnosticDegraded
		if snapshot.Reason == "" {
			snapshot.Reason = "legacy_isolated_unknown"
		}
	case errorCount > 0 && healthyCount > 0:
		snapshot.Status = nodeDiagnosticDegraded
	case errorCount > 0:
		snapshot.Status = nodeDiagnosticError
	case degradedCount > 0:
		snapshot.Status = nodeDiagnosticDegraded
	case snapshot.IsolatedInbounds > 0 || snapshot.MissingInbounds > 0 || len(snapshot.DegradedReasons) > 0 || (snapshot.ForwardingReady != nil && !*snapshot.ForwardingReady):
		snapshot.Status = nodeDiagnosticDegraded
	case total == 0:
		if snapshot.Checks.Zero == nodeDiagnosticError || snapshot.Checks.SSH == nodeDiagnosticError {
			snapshot.Status = nodeDiagnosticError
		} else {
			snapshot.Status = nodeDiagnosticUnknown
			if snapshot.Reason == "" {
				snapshot.Reason = "no_diagnostic_endpoints"
			}
		}
	case unknownCount > 0:
		snapshot.Status = nodeDiagnosticUnknown
		if snapshot.Reason == "" {
			for _, p := range snapshot.Protocols {
				if p.Reason != "" {
					snapshot.Reason = p.Reason
					break
				}
			}
		}
	case pendingCount == total:
		snapshot.Status = nodeDiagnosticUnknown
		if snapshot.Reason == "" {
			snapshot.Reason = "publish_pending"
		}
	default:
		snapshot.Status = nodeDiagnosticHealthy
		snapshot.Reason = ""
	}

	if snapshot.Stale && snapshot.Status == nodeDiagnosticHealthy {
		snapshot.Status = nodeDiagnosticStale
		snapshot.Reason = "stale_evidence"
	}

	snapshot.Summary, snapshot.NextStep = buildDiagnosticHeadlineAndNextStep(snapshot, controlOnline, healthyCount, degradedCount, errorCount, pendingCount, unknownCount)
}

func formatDiagnosticRouteName(p nodeDiagnosticProtocolResult) string {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		if p.ServiceKind == "forward" {
			return "转发入口"
		}
		if p.ServiceKind == "port_forward" {
			return "端口转发"
		}
		return strings.ToUpper(strings.TrimSpace(p.Protocol))
	}
	if p.ServiceKind == "forward" && !strings.Contains(name, "转发") && !strings.Contains(name, "入口") {
		return "转发入口 " + name
	}
	return name
}

func formatDiagnosticRouteProblem(p nodeDiagnosticProtocolResult) string {
	label := formatDiagnosticRouteName(p)
	switch p.Reason {
	case "listener_isolated":
		return label + " 已隔离"
	case "listener_circuit_open":
		return label + " 恢复已熔断"
	case "listener_recovering":
		return label + " 自动恢复中"
	case "listener_unavailable":
		return label + " 未监听"
	case "capacity_waiting":
		return label + " 接入容量繁忙"
	case "external_probe_failed":
		return label + " 本机已监听但外部探测失败"
	case "publish_pending":
		return label + " 待发布"
	case "legacy_isolated_unknown":
		return label + " 监听待确认"
	case "health_timeout":
		return label + " 采样超时"
	case "incomplete_listener_evidence":
		return label + " 监听证据不足"
	case "unverified_legacy_kernel":
		return label + " 未核验"
	case "no_runtime_evidence":
		return label + " 缺少监听证据"
	case "zero_unavailable":
		return label + " Zero 不可用"
	case "ssh_unavailable":
		return label + " SSH 不可用"
	case "config_invalid":
		return label + " 配置无效"
	default:
		return label + " 异常"
	}
}

func buildDiagnosticHeadlineAndNextStep(
	snapshot *nodeDiagnosticSnapshot,
	controlOnline bool,
	healthyCount, degradedCount, errorCount, pendingCount, unknownCount int,
) (string, string) {
	prefix := "控制未在线"
	if controlOnline {
		prefix = "控制在线"
	} else if snapshot.Checks.SSH == nodeDiagnosticHealthy && snapshot.Checks.Zero == nodeDiagnosticHealthy {
		prefix = "SSH 已复核"
	} else if snapshot.Checks.Zero == nodeDiagnosticError {
		prefix = "Zero 控制异常"
	}

	if snapshot.LegacyIsolationWithoutDetails {
		msg := prefix + " · 有入口被隔离，具体端口待确认"
		if snapshot.IsolatedInbounds > 1 {
			msg = fmt.Sprintf("%s · 有入口被隔离，具体端口待确认（隔离 %d 个）", prefix, snapshot.IsolatedInbounds)
		}
		return msg, "旧版内核仅上报隔离数量，请升级 Zero 内核获取逐入口明细，或通过已验证 SSH 复核监听端口"
	}

	if snapshot.Stale {
		if errorCount > 0 || degradedCount > 0 {
			return prefix + " · 存在历史监听异常（检测数据已过期）", "上次检测时间已超过有效窗口，请重新运行诊断确认当前状态"
		}
		return prefix + " · 运行检测数据已过期", "上次检测证据已过期，请点击「运行诊断」获取最新监听状态"
	}

	if snapshot.Reason == "health_timeout" {
		if strings.TrimSpace(snapshot.LastAnomalySummary) != "" {
			return prefix + " · 健康采样超时，待核对（保留上次异常）", "控制通道健康查询超时，未清除上次异常，请检查节点负载、网络延迟或通过 SSH 复核"
		}
		return prefix + " · 健康采样超时，无有效监听证据", "控制通道健康查询超时，请检查节点负载、网络延迟或通过 SSH 复核"
	}
	if snapshot.Reason == "control_health_failed" {
		if strings.TrimSpace(snapshot.LastAnomalySummary) != "" {
			return prefix + " · 控制健康查询失败，待核对（保留上次异常）", "无法从控制通道读取监听状态，未清除上次异常，请重试或通过 SSH 复核"
		}
		return prefix + " · 控制健康查询失败，无有效监听证据", "无法从控制通道读取监听状态，请重试或通过 SSH 复核"
	}
	if snapshot.Reason == "incomplete_listener_evidence" && errorCount == 0 && degradedCount == 0 {
		return prefix + " · 监听证据不完整，状态待核对", "健康帧缺少完整的端口、传输或就绪确认，请升级 Zero 内核或通过 SSH 复核"
	}
	if snapshot.Reason == "targets_changed" {
		if len(snapshot.Protocols) == 0 {
			return prefix + " · 当前无已发布的本机监听服务", "请核对入口启用和发布状态"
		}
		return prefix + " · 监听配置已变更，待复检", "请重新运行诊断，核对当前入口的监听状态"
	}
	if snapshot.Reason == "no_runtime_evidence" {
		return "仅收到心跳 · 无有效监听证据", "在线心跳无法证明本机监听正常，请建立反向控制通道或验证 SSH 后运行诊断"
	}
	if snapshot.Reason == "unverified_legacy_kernel" && errorCount == 0 && degradedCount == 0 {
		return prefix + " · 旧内核未上报逐入口状态，监听待确认", "配置存在无法证明本机正在监听，请升级 Zero 内核或配置 SSH 复核"
	}
	if len(snapshot.Protocols) == 0 {
		if snapshot.Status == nodeDiagnosticError || snapshot.Status == nodeDiagnosticDegraded {
			return prefix + " · Zero 报告运行异常", "节点无已启用业务监听但内核报告异常，请进入「内核」分区核对状态"
		}
		return prefix + " · 当前无已发布的本机监听服务", "尚未为该节点启用或发布任何本机协议落地或托管转发入口"
	}

	if errorCount == 0 && degradedCount == 0 && unknownCount == 0 && pendingCount == 0 {
		if snapshot.ForwardingReady != nil && !*snapshot.ForwardingReady {
			return prefix + " · 本机已监听，转发未就绪", "检查内核降级原因和资源使用情况，恢复后重新检测"
		}
		if snapshot.Status == nodeDiagnosticDegraded {
			return prefix + " · 本机已监听，内核报告降级", "请核对内核降级原因后重新检测"
		}
		return fmt.Sprintf("%s · 全部 %d 个已发布监听正常", prefix, healthyCount), ""
	}

	parts := []string{prefix}
	problems := make([]string, 0, 2)
	healthyNames := make([]string, 0, 2)
	firstNextStep := ""
	for _, p := range snapshot.Protocols {
		if p.Status == nodeDiagnosticError || p.Status == nodeDiagnosticDegraded {
			if len(problems) < 2 {
				problems = append(problems, formatDiagnosticRouteProblem(p))
			}
			if firstNextStep == "" && p.NextStep != "" {
				firstNextStep = p.NextStep
			}
		} else if p.Status == nodeDiagnosticHealthy {
			if len(healthyNames) < 2 {
				healthyNames = append(healthyNames, formatDiagnosticRouteName(p))
			}
		}
	}
	parts = append(parts, problems...)
	remainingProblems := (errorCount + degradedCount) - len(problems)
	if remainingProblems > 0 {
		parts = append(parts, fmt.Sprintf("另有 %d 项异常", remainingProblems))
	}
	if healthyCount == 1 && len(healthyNames) == 1 {
		parts = append(parts, healthyNames[0]+" 正常")
	} else if healthyCount > 1 {
		parts = append(parts, fmt.Sprintf("%s 等 %d 项正常", healthyNames[0], healthyCount))
	}
	if pendingCount > 0 {
		parts = append(parts, fmt.Sprintf("%d 项待发布", pendingCount))
	}
	if len(problems) == 0 && (snapshot.IsolatedInbounds > 0 || snapshot.MissingInbounds > 0) {
		parts = append(parts, fmt.Sprintf("现有运行监听存在 %d 项隔离/缺失", snapshot.IsolatedInbounds+snapshot.MissingInbounds))
	}
	if unknownCount > 0 && len(problems) == 0 {
		parts = append(parts, fmt.Sprintf("%d 项待确认", unknownCount))
	}
	if firstNextStep == "" {
		for _, p := range snapshot.Protocols {
			if p.NextStep != "" {
				firstNextStep = p.NextStep
				break
			}
		}
	}
	return strings.Join(parts, " · "), firstNextStep
}

func (s *nodeDiagnosticSnapshot) matches(id uint, targets []networkcap.NodeDiagnosticEndpoint) bool {
	return s != nil && s.NodeID == id && s.CheckedAt != nil && slices.Equal(s.targets, targets)
}

func hasConfirmedHealthySnapshot(snapshot nodeDiagnosticSnapshot) bool {
	if snapshot.Stale || snapshot.Status != nodeDiagnosticHealthy || snapshot.LegacyIsolationWithoutDetails {
		return false
	}
	if snapshot.IsolatedInbounds > 0 || snapshot.MissingInbounds > 0 || len(snapshot.DegradedReasons) > 0 {
		return false
	}
	if snapshot.EvidenceSource != "control_health" && snapshot.EvidenceSource != "ssh_listeners" {
		return false
	}
	if len(snapshot.Protocols) == 0 {
		return false
	}
	for _, p := range snapshot.Protocols {
		if p.Status != nodeDiagnosticHealthy {
			return false
		}
	}
	return true
}

func hasConfirmedHealthyRuntimeEvidence(summary *nodeRuntimeHealthSummary) bool {
	if summary == nil || summary.Stale || summary.Status != nodeDiagnosticHealthy || summary.LegacyIsolationWithoutDetails {
		return false
	}
	if summary.IsolatedInbounds > 0 || summary.MissingInbounds > 0 || len(summary.DegradedReasons) > 0 {
		return false
	}
	if summary.EvidenceSource != "control_health" && summary.EvidenceSource != "ssh_listeners" {
		return false
	}
	return summary.TotalCount > 0 && summary.HealthyCount == summary.TotalCount
}

func controlDiagnostic(id uint, targets []networkcap.NodeDiagnosticEndpoint, health zeroadapter.ControlHealth, at time.Time) nodeDiagnosticSnapshot {
	snap := newNodeDiagnosticSnapshotFromTargets(id, targets, at)
	snap.Source = "control_link"
	if health.HasInboundListenerDetails() {
		evaluateNodeDiagnosticFromControlHealth(&snap, targets, health, at)
	} else {
		evaluateNodeDiagnosticFromLegacyControlHealth(&snap, targets, health, nil, at)
	}
	return snap
}

// Only conclusive observations change the alarm. A timeout or a legacy reply
// must carry forward the latest unresolved failure, including when an
// automatic sample arrived between two manual requests.
func retainDiagnosticAnomaly(snap, previous *nodeDiagnosticSnapshot, link zeroControlLinkStatus, probes *nodeExternalProbeCache) {
	if snap.Status == nodeDiagnosticError || snap.Status == nodeDiagnosticDegraded || hasConfirmedHealthySnapshot(*snap) {
		return
	}
	obs := link.observation
	if obs.health != nil && obs.at.Before(*snap.CheckedAt) && (previous == nil || previous.CheckedAt == nil || obs.at.After(*previous.CheckedAt)) {
		live := controlDiagnostic(snap.NodeID, snap.targets, *obs.health, obs.at)
		applyIndependentExternalProbe(&live, probes, link.Online)
		if hasConfirmedHealthySnapshot(live) {
			return
		}
		if live.Status == nodeDiagnosticError || live.Status == nodeDiagnosticDegraded {
			previous = &live
		}
	}
	if previous == nil {
		return
	}
	if previous.Status == nodeDiagnosticError || previous.Status == nodeDiagnosticDegraded {
		snap.LastAnomalySummary = previous.Summary
		snap.LastAnomalyReason = previous.Reason
		snap.LastAnomalyAt = previous.CheckedAt
	} else {
		snap.LastAnomalySummary = previous.LastAnomalySummary
		snap.LastAnomalyReason = previous.LastAnomalyReason
		snap.LastAnomalyAt = previous.LastAnomalyAt
	}
}

func (p *nodeExternalProbeResult) interrupted() bool {
	return p != nil && p.Status == nodeDiagnosticSkipped && (p.Reason == "budget_exhausted" || p.Reason == "request_canceled")
}

func applyIndependentExternalProbe(snapshot *nodeDiagnosticSnapshot, extCache *nodeExternalProbeCache, controlOnline bool) {
	if extCache == nil || len(extCache.byTarget) == 0 {
		return
	}
	appliedFailure := false
	matched := false
	for i, target := range snapshot.targets {
		p := &snapshot.Protocols[i]
		// A canceled batch is not recovery. In a cloned list/detail view,
		// fill interrupted slots only, keeping completed observations intact.
		if snapshot.ExternalProbe != nil && !p.ExternalProbe.interrupted() {
			continue
		}
		epCopy, ok := extCache.byTarget[probeTarget(target)]
		if !ok {
			continue
		}
		matched = true
		p.ExternalProbe = &epCopy
		if p.Status == nodeDiagnosticHealthy && epCopy.Status == "failed" {
			p.Status = nodeDiagnosticDegraded
			p.Reason = "external_probe_failed"
			p.FaultSegment = "external_reachability"
			p.NextStep = "本机监听已确认正常，但外部 TCP 探测失败；请检查云安全组、防火墙、NAT 映射或重新执行含外部探测的诊断（不会自动重启节点）"
			appliedFailure = true
		}
	}
	if matched {
		snapshot.ExternalProbe = summarizeExternalProbes(snapshot.Protocols, &nodeExternalProbeSummary{Attempted: true, AutoRestartPolicy: "never"})
	}
	if appliedFailure {
		finalizeNodeDiagnosticSummary(snapshot, controlOnline)
	}
}

func summarizeNodeDiagnosticSnapshot(snapshot nodeDiagnosticSnapshot, controlOnline bool) nodeRuntimeHealthSummary {
	summary := nodeRuntimeHealthSummary{
		Status:                        snapshot.Status,
		Reason:                        snapshot.Reason,
		Summary:                       snapshot.Summary,
		NextStep:                      snapshot.NextStep,
		EvidenceSource:                snapshot.EvidenceSource,
		CheckedAt:                     snapshot.CheckedAt,
		Stale:                         snapshot.Stale,
		LastAnomalySummary:            snapshot.LastAnomalySummary,
		LastAnomalyReason:             snapshot.LastAnomalyReason,
		LastAnomalyAt:                 snapshot.LastAnomalyAt,
		ControlOnline:                 controlOnline,
		ForwardingReady:               snapshot.ForwardingReady,
		IsolatedInbounds:              snapshot.IsolatedInbounds,
		MissingInbounds:               snapshot.MissingInbounds,
		DegradedReasons:               snapshot.DegradedReasons,
		LegacyIsolationWithoutDetails: snapshot.LegacyIsolationWithoutDetails,
		TotalCount:                    len(snapshot.Protocols),
		ExternalProbe:                 snapshot.ExternalProbe,
		Routes:                        snapshot.Protocols,
	}
	for _, p := range snapshot.Protocols {
		switch p.Status {
		case nodeDiagnosticHealthy:
			summary.HealthyCount++
		case nodeDiagnosticDegraded:
			summary.DegradedCount++
		case nodeDiagnosticError:
			summary.ErrorCount++
		case nodeDiagnosticPending:
			summary.PendingCount++
		default:
			summary.UnknownCount++
		}
	}
	return summary
}

// synthesizeNodeRuntimeHealth builds the live runtime health summary for node
// list and detail views from the freshest valid evidence (live control health
// snapshot or cached diagnostic snapshot), marking stale data without letting
// online heartbeats mask active listener anomalies or maintenance failures.
func synthesizeNodeRuntimeHealth(
	nodeID uint,
	targets []networkcap.NodeDiagnosticEndpoint,
	link zeroControlLinkStatus,
	cachedDiag *nodeDiagnosticSnapshot,
	now time.Time,
) *nodeRuntimeHealthSummary {
	return synthesizeNodeRuntimeHealthWithContext(nodeID, targets, link, cachedDiag, nil, now)
}

func (hub *zeroControlLinkHub) runtimeHealth(id uint, host string, targets []networkcap.NodeDiagnosticEndpoint, link zeroControlLinkStatus, now time.Time) *nodeRuntimeHealthSummary {
	cached, probes := hub.diagnosticEvidence(id, host)
	return synthesizeNodeRuntimeHealthWithContext(id, targets, link, cached, probes, now)
}

func synthesizeNodeRuntimeHealthWithContext(
	nodeID uint,
	targets []networkcap.NodeDiagnosticEndpoint,
	link zeroControlLinkStatus,
	cachedDiag *nodeDiagnosticSnapshot,
	extCache *nodeExternalProbeCache,
	now time.Time,
) *nodeRuntimeHealthSummary {
	if now.IsZero() {
		now = time.Now().UTC()
	}

	var (
		hasLiveHealth = link.Online && link.Health != nil && link.HealthUpdatedAt != nil
		hasCachedDiag = cachedDiag.matches(nodeID, targets)
	)

	if !hasCachedDiag {
		if !hasLiveHealth && cachedDiag == nil {
			return nil
		}
		if cachedDiag != nil && (!hasLiveHealth || cachedDiag.CheckedAt == nil || !link.HealthUpdatedAt.After(*cachedDiag.CheckedAt)) {
			// The previous sample predates a change in the published target set.
			// Neither its cached verdict nor the same raw frame proves the new state.
			snap := newNodeDiagnosticSnapshotFromTargets(nodeID, targets, now)
			evaluateNodeDiagnosticWithoutLiveEvidence(&snap, targets, true, now)
			snap.Reason = "targets_changed"
			finalizeNodeDiagnosticSummary(&snap, link.Online)
			snap.CheckedAt = nil
			for i := range snap.Protocols {
				p := &snap.Protocols[i]
				p.CheckedAt = nil
				if p.Status == nodeDiagnosticUnknown {
					p.NextStep = snap.NextStep
				}
			}
			out := summarizeNodeDiagnosticSnapshot(snap, link.Online)
			return &out
		}
		cachedDiag = nil
	}

	// Prefer the fresher authoritative evidence. On equal timestamp (e.g., same-request
	// POST /diagnostics that also ran external probes or SSH checks), keep the richer
	// cached diagnostic instead of discarding it via strict After().
	useCached := false
	if hasCachedDiag && !hasLiveHealth {
		useCached = true
	} else if hasCachedDiag && hasLiveHealth {
		cachedAtLeastAsFresh := !cachedDiag.CheckedAt.Before(*link.HealthUpdatedAt)
		if cachedAtLeastAsFresh {
			useCached = true
		} else if cachedDiag.EvidenceSource == "ssh_listeners" &&
			(cachedDiag.Status == nodeDiagnosticError || cachedDiag.Status == nodeDiagnosticDegraded) &&
			!link.Health.HasInboundListenerDetails() {
			useCached = true
		}
	}

	var snap nodeDiagnosticSnapshot
	if useCached {
		snap = cloneNodeDiagnosticSnapshot(*cachedDiag)
	} else {
		snap = controlDiagnostic(nodeID, targets, *link.Health, *link.HealthUpdatedAt)
	}
	applyIndependentExternalProbe(&snap, extCache, link.Online)

	if snap.CheckedAt != nil && now.Sub(*snap.CheckedAt) > nodeRuntimeHealthStaleWindow {
		snap.Stale = true
	}
	if !useCached {
		retainDiagnosticAnomaly(&snap, cachedDiag, link, extCache)
	}
	finalizeNodeDiagnosticSummary(&snap, link.Online)
	out := summarizeNodeDiagnosticSnapshot(snap, link.Online)
	return &out
}

func extractNodeDiagnosticSection(output, name string) string {
	startMarker := "__ZBOARD_DIAG_" + name + "_BEGIN__"
	endMarker := "__ZBOARD_DIAG_" + name + "_END__"
	start := strings.Index(output, startMarker)
	if start < 0 {
		return ""
	}
	start += len(startMarker)
	end := strings.Index(output[start:], endMarker)
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(output[start : start+end])
}

func nodeDiagnosticRuntimeAvailable(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(value), &object); err != nil || len(object) == 0 {
		return false
	}
	if raw, ok := object["runtime"]; ok && len(raw) > 0 && string(raw) != "null" {
		var runtime map[string]json.RawMessage
		if json.Unmarshal(raw, &runtime) == nil && len(runtime) > 0 {
			return true
		}
	}
	// `zero status --socket` may serialize RuntimeSnapshot directly depending on
	// the Core CLI/control-plane generation. Runtime fields are sufficient to
	// prove the Zero control query succeeded; none of them are returned to UI.
	for _, field := range []string{"core_instance_id", "engine_build_id", "version", "config_revision", "stats", "active_sessions"} {
		if _, ok := object[field]; ok {
			return true
		}
	}
	return false
}

func parseNodeDiagnosticListeners(output string) []nodeDiagnosticListener {
	listeners := make([]nodeDiagnosticListener, 0)
	seen := make(map[string]struct{})
	for _, line := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 6 {
			continue
		}
		network := strings.ToLower(fields[0])
		if network != "tcp" && network != "udp" {
			continue
		}
		port, ok := parseNodeDiagnosticPort(fields[len(fields)-2])
		if !ok {
			continue
		}
		key := network + "|" + strconv.Itoa(int(port))
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		listeners = append(listeners, nodeDiagnosticListener{Network: network, Port: port})
	}
	return listeners
}

func parseNodeDiagnosticPort(value string) (uint16, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if _, portText, err := net.SplitHostPort(value); err == nil {
		port, err := strconv.ParseUint(portText, 10, 16)
		return uint16(port), err == nil && port > 0
	}
	index := strings.LastIndex(value, ":")
	if index < 0 || index == len(value)-1 {
		return 0, false
	}
	port, err := strconv.ParseUint(value[index+1:], 10, 16)
	return uint16(port), err == nil && port > 0
}

func nodeDiagnosticTargetListening(target networkcap.NodeDiagnosticEndpoint, actual []nodeDiagnosticListener) bool {
	required := diagnosticTargetNetworks(target)
	for _, netName := range required {
		found := false
		for _, listener := range actual {
			if listener.Network == netName && int(listener.Port) == target.Port {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func nodeDiagnosticEndpointListening(endpoint model.ProtocolEndpoint, actual []nodeDiagnosticListener) bool {
	required := nodeDiagnosticEndpointNetworks(endpoint.Protocol)
	for _, network := range required {
		found := false
		for _, listener := range actual {
			if listener.Network == network && int(listener.Port) == endpoint.Port {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func nodeDiagnosticEndpointNetworks(protocol string) []string {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "shadowsocks":
		return []string{"tcp", "udp"}
	case "hysteria2", "hysteria", "tuic", "quic":
		return []string{"udp"}
	default:
		return []string{"tcp"}
	}
}
