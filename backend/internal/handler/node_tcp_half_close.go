package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	networkcap "github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

const (
	tcpHalfCloseUnsupportedTitle = "无法判定 · 当前内核不支持半关闭检测"
	tcpHalfCloseCapCheckTimeout  = 4 * time.Second
)

type tcpHalfCloseCapabilityStatus struct {
	Status    string `json:"status"` // supported | unsupported | unavailable
	Supported bool   `json:"supported"`
	Source    string `json:"source"` // control_link | ssh_control_socket | none
	Feature   string `json:"feature"`
	Summary   string `json:"summary"`
}

type tcpHalfCloseOutboundOption struct {
	Tag      string `json:"tag"`
	Label    string `json:"label"`
	Protocol string `json:"protocol,omitempty"`
	Source   string `json:"source"` // proxy_pool | endpoint_egress | entry_path
	PoolID   uint   `json:"pool_id,omitempty"`
	PoolName string `json:"pool_name,omitempty"`
	Binding  string `json:"binding,omitempty"`
}

type nodeTCPHalfCloseOptionsResponse struct {
	NodeID     uint                         `json:"node_id"`
	Capability tcpHalfCloseCapabilityStatus `json:"capability"`
	Outbounds  []tcpHalfCloseOutboundOption `json:"outbounds"`
}

type nodeTCPHalfCloseProbeRequest struct {
	TargetTag string `json:"target_tag"`
}

type tcpHalfClosePresentation struct {
	Verdict      string `json:"verdict"` // passed | failed | inconclusive
	VerdictLabel string `json:"verdict_label"`
	Tone         string `json:"tone"` // success | danger | warning
	Title        string `json:"title"`
	StageLabel   string `json:"stage_label"`
	Summary      string `json:"summary"`
	NextStep     string `json:"next_step,omitempty"`
}

type nodeTCPHalfCloseProbeResponse struct {
	NodeID              uint                                `json:"node_id"`
	Source              string                              `json:"source"` // control_link | ssh_control_socket
	CapabilitySupported bool                                `json:"capability_supported"`
	CheckedAt           time.Time                           `json:"checked_at"`
	Presentation        tcpHalfClosePresentation            `json:"presentation"`
	Result              zeroadapter.TCPHalfCloseProbeResult `json:"result"`
}

// NodeTCPHalfCloseOptionsHandler returns the concrete outbound members
// configured on the node together with a live capability check for Zero's
// `diagnostic_tcp_half_close_v1` feature. Read-only; never mutates policy,
// health counters, quarantine state, or active connections.
func (h *handlers) NodeTCPHalfCloseOptionsHandler(w http.ResponseWriter, r *http.Request) {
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

	outbounds := h.collectNodeTCPHalfCloseOutbounds(r.Context(), node)
	capability := h.inspectNodeTCPHalfCloseCapability(r.Context(), node)

	OK(w, nodeTCPHalfCloseOptionsResponse{
		NodeID:     node.ID,
		Capability: capability,
		Outbounds:  outbounds,
	})
}

// NodeTCPHalfCloseProbeHandler performs an on-demand TCP half-close diagnostic
// through a single administrator-selected outbound member on the target node.
//
// Strictly enforces:
//  1. Live `capabilities.features` check for `diagnostic_tcp_half_close_v1`
//     before calling `diagnostics.probe_tcp_half_close`.
//  2. When unsupported by an older kernel, returns a structured
//     `无法判定 · 当前内核不支持半关闭检测` verdict and NEVER falls back to
//     ordinary URL speed tests or external TCP probes.
//  3. Only passes `target_tag`; never accepts arbitrary target URLs, scripts,
//     or custom payloads from the caller.
func (h *handlers) NodeTCPHalfCloseProbeHandler(w http.ResponseWriter, r *http.Request) {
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

	var req nodeTCPHalfCloseProbeRequest
	if err := decodeBody(r, &req); err != nil {
		BadRequest(w, err.Error())
		return
	}
	targetTag, fields := normalizeAndValidateTCPHalfCloseTarget(req.TargetTag)
	if len(fields) > 0 {
		BadRequestFields(w, "TCP 半关闭检测参数校验失败。", fields)
		return
	}

	// Priority 1: Live reverse control link (`api.control.connect`).
	if session := h.controlLinkHub().Get(node.ID); session != nil {
		caps, capErr := session.RefreshCapabilities(r.Context())
		switch {
		case capErr == nil:
			if !caps.SupportsDiagnosticTCPHalfClose() {
				OK(w, buildUnsupportedKernelTCPHalfCloseResponse(node.ID, "control_link", targetTag, time.Now().UTC()))
				return
			}
			probeCtx, cancel := context.WithTimeout(r.Context(), zeroadapter.DiagnosticTCPHalfCloseRequestTimeout)
			result, probeErr := session.Client().ProbeTCPHalfCloseContext(probeCtx, zeroadapter.TCPHalfCloseProbeParams{
				TargetTag: targetTag,
			})
			cancel()
			if probeErr == nil {
				OK(w, buildTCPHalfCloseProbeResponse(node.ID, "control_link", result, time.Now().UTC()))
				return
			}
			if isUnsupportedControlMethodError(probeErr) {
				OK(w, buildUnsupportedKernelTCPHalfCloseResponse(node.ID, "control_link", targetTag, time.Now().UTC()))
				return
			}
			var cmdErr *zeroadapter.ControlCommandError
			if errors.As(probeErr, &cmdErr) {
				BadRequest(w, "Zero TCP 半关闭检测拒绝执行："+cmdErr.Error())
				return
			}
			BadRequest(w, "执行 TCP 半关闭检测失败："+probeErr.Error())
			return
		case isUnsupportedControlMethodError(capErr):
			OK(w, buildUnsupportedKernelTCPHalfCloseResponse(node.ID, "control_link", targetTag, time.Now().UTC()))
			return
		default:
			if h.validateNodeSSH(node) != nil {
				BadRequest(w, "无法核对节点内核半关闭检测能力："+capErr.Error())
				return
			}
		}
	}

	// Priority 2: SSH stream-local control socket.
	if h.validateNodeSSH(node) != nil {
		BadRequest(w, "节点反向控制通道未在线且未完成 SSH 验证，无法执行 TCP 半关闭检测")
		return
	}
	sshCtx, cancel := context.WithTimeout(r.Context(), zeroadapter.DiagnosticTCPHalfCloseRequestTimeout+tcpHalfCloseCapCheckTimeout)
	defer cancel()

	conn, closeConn, openErr := h.openZeroControlSocketOverSSH(sshCtx, node)
	if openErr != nil {
		BadRequest(w, openErr.Error())
		return
	}
	defer closeConn()
	stop := context.AfterFunc(sshCtx, func() { _ = conn.Close() })
	defer stop()

	client := zeroadapter.NewControlClient(conn)
	capCtx, capCancel := context.WithTimeout(sshCtx, tcpHalfCloseCapCheckTimeout)
	caps, capErr := client.CapabilitiesContext(capCtx)
	capCancel()
	if capErr != nil {
		if isUnsupportedControlMethodError(capErr) {
			OK(w, buildUnsupportedKernelTCPHalfCloseResponse(node.ID, "ssh_control_socket", targetTag, time.Now().UTC()))
			return
		}
		BadRequest(w, "无法核对节点内核半关闭检测能力："+capErr.Error())
		return
	}
	if !caps.SupportsDiagnosticTCPHalfClose() {
		OK(w, buildUnsupportedKernelTCPHalfCloseResponse(node.ID, "ssh_control_socket", targetTag, time.Now().UTC()))
		return
	}

	probeCtx, probeCancel := context.WithTimeout(sshCtx, zeroadapter.DiagnosticTCPHalfCloseRequestTimeout)
	defer probeCancel()
	result, probeErr := client.ProbeTCPHalfCloseContext(probeCtx, zeroadapter.TCPHalfCloseProbeParams{
		TargetTag: targetTag,
	})
	if probeErr != nil {
		if isUnsupportedControlMethodError(probeErr) {
			OK(w, buildUnsupportedKernelTCPHalfCloseResponse(node.ID, "ssh_control_socket", targetTag, time.Now().UTC()))
			return
		}
		var cmdErr *zeroadapter.ControlCommandError
		if errors.As(probeErr, &cmdErr) {
			BadRequest(w, "Zero TCP 半关闭检测拒绝执行："+cmdErr.Error())
			return
		}
		BadRequest(w, "执行远程 TCP 半关闭检测失败："+probeErr.Error())
		return
	}

	OK(w, buildTCPHalfCloseProbeResponse(node.ID, "ssh_control_socket", result, time.Now().UTC()))
}

func normalizeAndValidateTCPHalfCloseTarget(raw string) (string, map[string]string) {
	fields := map[string]string{}
	targetTag := strings.TrimSpace(raw)
	if targetTag == "" {
		fields["target_tag"] = "请选择或填写一个具体的出站成员标签。"
		return "", fields
	}
	if utf8.RuneCountInString(targetTag) > 256 || strings.IndexFunc(targetTag, unicode.IsControl) >= 0 {
		fields["target_tag"] = "出站成员标签不能包含控制字符，且长度不能超过 256。"
		return "", fields
	}
	return targetTag, fields
}

func (h *handlers) openZeroControlSocketOverSSH(ctx context.Context, node model.Node) (net.Conn, func(), error) {
	if h.openNodeControlSocket != nil {
		return h.openNodeControlSocket(ctx, node)
	}
	sshCtx, releaseSSH := withSharedNodeSSH(ctx, node.ID)
	sshSession, dialErr := (zeroKernelRemoteDialer{h: h, node: node}).Dial(sshCtx)
	if dialErr != nil {
		releaseSSH()
		return nil, nil, fmt.Errorf("无法建立 SSH 通道以连接 Zero 控制套接字：%w", dialErr)
	}
	opener, ok := sshSession.(zeroadapter.ControlSocketOpener)
	if !ok {
		_ = sshSession.Close()
		releaseSSH()
		return nil, nil, errors.New("当前 SSH 会话不支持 stream-local 控制套接字转发")
	}
	conn, openErr := opener.OpenControlSocket(sshCtx, zeroControlSocket)
	if openErr != nil {
		_ = sshSession.Close()
		releaseSSH()
		return nil, nil, fmt.Errorf("无法连接节点 Zero 控制套接字：%w", openErr)
	}
	cleanup := func() {
		_ = conn.Close()
		_ = sshSession.Close()
		releaseSSH()
	}
	return conn, cleanup, nil
}

func isUnsupportedControlMethodError(err error) bool {
	var cmdErr *zeroadapter.ControlCommandError
	if !errors.As(err, &cmdErr) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(cmdErr.Code)) {
	case "unsupported", "unknown_method", "feature_disabled":
		return true
	default:
		return false
	}
}

func (h *handlers) inspectNodeTCPHalfCloseCapability(ctx context.Context, node model.Node) tcpHalfCloseCapabilityStatus {
	base := tcpHalfCloseCapabilityStatus{
		Status:    "unavailable",
		Supported: false,
		Source:    "none",
		Feature:   zeroadapter.DiagnosticTCPHalfCloseCapability,
		Summary:   "节点控制通道未在线且未完成 SSH 验证，暂无法确认内核能力。",
	}

	if session := h.controlLinkHub().Get(node.ID); session != nil {
		caps, capErr := session.RefreshCapabilities(ctx)
		if capErr == nil {
			if caps.SupportsDiagnosticTCPHalfClose() {
				return tcpHalfCloseCapabilityStatus{
					Status:    "supported",
					Supported: true,
					Source:    "control_link",
					Feature:   zeroadapter.DiagnosticTCPHalfCloseCapability,
					Summary:   "当前节点内核支持 TCP 半关闭检测（diagnostic_tcp_half_close_v1）。",
				}
			}
			return tcpHalfCloseCapabilityStatus{
				Status:    "unsupported",
				Supported: false,
				Source:    "control_link",
				Feature:   zeroadapter.DiagnosticTCPHalfCloseCapability,
				Summary:   tcpHalfCloseUnsupportedTitle,
			}
		}
		if isUnsupportedControlMethodError(capErr) {
			return tcpHalfCloseCapabilityStatus{
				Status:    "unsupported",
				Supported: false,
				Source:    "control_link",
				Feature:   zeroadapter.DiagnosticTCPHalfCloseCapability,
				Summary:   tcpHalfCloseUnsupportedTitle,
			}
		}
	}

	if h.validateNodeSSH(node) != nil {
		return base
	}

	sshCtx, cancel := context.WithTimeout(ctx, tcpHalfCloseCapCheckTimeout+2*time.Second)
	defer cancel()

	conn, closeConn, openErr := h.openZeroControlSocketOverSSH(sshCtx, node)
	if openErr != nil {
		return base
	}
	defer closeConn()
	stop := context.AfterFunc(sshCtx, func() { _ = conn.Close() })
	defer stop()

	capCtx, capCancel := context.WithTimeout(sshCtx, tcpHalfCloseCapCheckTimeout)
	caps, capErr := zeroadapter.NewControlClient(conn).CapabilitiesContext(capCtx)
	capCancel()
	if capErr != nil {
		if isUnsupportedControlMethodError(capErr) {
			return tcpHalfCloseCapabilityStatus{
				Status:    "unsupported",
				Supported: false,
				Source:    "ssh_control_socket",
				Feature:   zeroadapter.DiagnosticTCPHalfCloseCapability,
				Summary:   tcpHalfCloseUnsupportedTitle,
			}
		}
		return base
	}
	if caps.SupportsDiagnosticTCPHalfClose() {
		return tcpHalfCloseCapabilityStatus{
			Status:    "supported",
			Supported: true,
			Source:    "ssh_control_socket",
			Feature:   zeroadapter.DiagnosticTCPHalfCloseCapability,
			Summary:   "当前节点内核支持 TCP 半关闭检测（diagnostic_tcp_half_close_v1）。",
		}
	}
	return tcpHalfCloseCapabilityStatus{
		Status:    "unsupported",
		Supported: false,
		Source:    "ssh_control_socket",
		Feature:   zeroadapter.DiagnosticTCPHalfCloseCapability,
		Summary:   tcpHalfCloseUnsupportedTitle,
	}
}

// collectNodeTCPHalfCloseOutbounds enumerates concrete outbound members that
// are actually emitted into this node's Zero runtime configuration (proxy pool
// members bound to endpoints/entries/control-link detour, custom endpoint
// egresses, and custom entry path outbounds), excluding non-concrete groups
// and `block` outbounds.
func (h *handlers) collectNodeTCPHalfCloseOutbounds(ctx context.Context, node model.Node) []tcpHalfCloseOutboundOption {
	options := []tcpHalfCloseOutboundOption{}
	if h.services == nil || h.credentialCipher == nil {
		return options
	}
	snap, err := h.services.RuntimeConfigurationSource().Load(ctx, node.ID, time.Now().UTC(), h.runtimeCredentialProtocols())
	if err != nil {
		return options
	}

	seen := map[string]bool{}
	appendPoolMembers := func(pool *networkcap.RuntimeConfigurationProxyPool, binding string) {
		if pool == nil || pool.ID == 0 || strings.TrimSpace(pool.Config) == "" {
			return
		}
		rawCfg, decErr := h.credentialCipher.Decrypt(pool.Config)
		if decErr != nil {
			return
		}
		poolName := strings.TrimSpace(pool.Name)
		if poolName == "" {
			poolName = fmt.Sprintf("代理池 #%d", pool.ID)
		}
		catalog, inspErr := zeroadapter.InspectProxyPoolMembers(pool.ID, poolName, rawCfg)
		if inspErr != nil {
			return
		}
		prefix := fmt.Sprintf("pool-%d/", pool.ID)
		for _, member := range catalog.Outbounds {
			if strings.EqualFold(strings.TrimSpace(member.Protocol), "block") {
				continue
			}
			tag := prefix + member.Tag
			if seen[tag] {
				continue
			}
			seen[tag] = true
			label := fmt.Sprintf("代理池「%s」· %s", poolName, member.Tag)
			if member.Protocol != "" {
				label = fmt.Sprintf("%s（%s）", label, strings.ToUpper(member.Protocol))
			}
			options = append(options, tcpHalfCloseOutboundOption{
				Tag:      tag,
				Label:    label,
				Protocol: member.Protocol,
				Source:   "proxy_pool",
				PoolID:   pool.ID,
				PoolName: poolName,
				Binding:  binding,
			})
		}
	}

	for _, ep := range snap.Endpoints {
		epBinding := fmt.Sprintf("%s 协议服务 #%d", strings.ToUpper(ep.Protocol), ep.ID)
		if ep.EgressProxyPoolID != nil && *ep.EgressProxyPoolID > 0 {
			appendPoolMembers(ep.EgressProxyPool, epBinding)
			continue
		}
		if strings.TrimSpace(ep.EgressConfig) == "" {
			continue
		}
		rawEgress, decErr := h.credentialCipher.Decrypt(ep.EgressConfig)
		if decErr != nil {
			continue
		}
		protoType := extractOutboundProtocolType(rawEgress)
		if strings.EqualFold(protoType, "block") {
			continue
		}
		tag := fmt.Sprintf("endpoint-%d-egress", ep.ID)
		if seen[tag] {
			continue
		}
		seen[tag] = true
		label := fmt.Sprintf("%s 独立出站（%s）", strings.ToUpper(ep.Protocol), tag)
		if protoType != "" {
			label = fmt.Sprintf("%s · %s", label, strings.ToUpper(protoType))
		}
		options = append(options, tcpHalfCloseOutboundOption{
			Tag:      tag,
			Label:    label,
			Protocol: protoType,
			Source:   "endpoint_egress",
			Binding:  epBinding,
		})
	}

	for _, entry := range snap.NetworkEntries {
		if !entry.Landing.EndpointExists || !entry.Landing.NodeExists || !entry.Landing.Active || !entry.Landing.NodeEnabled || networkcap.NodeManagementClosed(entry.Landing.NodeLifecycleStatus) {
			continue
		}
		entryBinding := fmt.Sprintf("转发入口 #%d", entry.ID)
		if entry.ProxyPoolID != nil && *entry.ProxyPoolID > 0 {
			appendPoolMembers(entry.ProxyPool, entryBinding)
			continue
		}
		if strings.TrimSpace(entry.PathConfig) == "" {
			continue
		}
		rawPath, decErr := h.credentialCipher.Decrypt(entry.PathConfig)
		if decErr != nil {
			continue
		}
		catalog, inspErr := zeroadapter.InspectProxyPoolMembers(0, "", rawPath)
		if inspErr != nil {
			continue
		}
		prefix := fmt.Sprintf("entry-%d/", entry.ID)
		for _, member := range catalog.Outbounds {
			if strings.EqualFold(strings.TrimSpace(member.Protocol), "block") {
				continue
			}
			tag := prefix + member.Tag
			if seen[tag] {
				continue
			}
			seen[tag] = true
			label := fmt.Sprintf("转发入口 #%d 代理成员 · %s", entry.ID, member.Tag)
			if member.Protocol != "" {
				label = fmt.Sprintf("%s（%s）", label, strings.ToUpper(member.Protocol))
			}
			options = append(options, tcpHalfCloseOutboundOption{
				Tag:      tag,
				Label:    label,
				Protocol: member.Protocol,
				Source:   "entry_path",
				Binding:  entryBinding,
			})
		}
	}

	if snap.ControlLinkProxyPool != nil {
		appendPoolMembers(snap.ControlLinkProxyPool, "反向控制管理连接代理池")
	}

	return options
}

func extractOutboundProtocolType(rawJSON string) string {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(rawJSON), &parsed); err != nil {
		return ""
	}
	if t, ok := parsed["type"].(string); ok {
		return strings.ToLower(strings.TrimSpace(t))
	}
	if proto, ok := parsed["protocol"].(map[string]any); ok {
		if t, ok := proto["type"].(string); ok {
			return strings.ToLower(strings.TrimSpace(t))
		}
	}
	return ""
}

func buildUnsupportedKernelTCPHalfCloseResponse(nodeID uint, source, targetTag string, now time.Time) nodeTCPHalfCloseProbeResponse {
	ts := now.UTC()
	tsMS := ts.UnixMilli()
	var zeroDur uint64
	result := zeroadapter.TCPHalfCloseProbeResult{
		OperationKind:                    "diagnostic_tcp_half_close",
		Protocol:                         zeroadapter.DiagnosticTCPHalfCloseProtocol,
		TargetTag:                        targetTag,
		Verdict:                          "inconclusive",
		TerminalStatus:                   "inconclusive",
		FailureStage:                     "capability",
		ErrorCode:                        "unsupported_kernel",
		Reason:                           "当前内核不支持半关闭检测",
		AffectsPolicySelection:           false,
		AffectsOutboundHealth:            false,
		BypassesOutboundHealthQuarantine: true,
		StartedAtUnixMS:                  &tsMS,
		CompletedAtUnixMS:                &tsMS,
		DurationMS:                       &zeroDur,
	}
	return nodeTCPHalfCloseProbeResponse{
		NodeID:              nodeID,
		Source:              source,
		CapabilitySupported: false,
		CheckedAt:           ts,
		Presentation:        presentTCPHalfCloseResult(result),
		Result:              result,
	}
}

func buildTCPHalfCloseProbeResponse(nodeID uint, source string, result zeroadapter.TCPHalfCloseProbeResult, now time.Time) nodeTCPHalfCloseProbeResponse {
	checkedAt := now.UTC()
	if result.CompletedAtUnixMS != nil && *result.CompletedAtUnixMS > 0 {
		checkedAt = time.UnixMilli(*result.CompletedAtUnixMS).UTC()
	}
	return nodeTCPHalfCloseProbeResponse{
		NodeID:              nodeID,
		Source:              source,
		CapabilitySupported: true,
		CheckedAt:           checkedAt,
		Presentation:        presentTCPHalfCloseResult(result),
		Result:              result,
	}
}

// presentTCPHalfCloseResult converts Core #164's `(verdict, failure_stage,
// error_code, half_close)` contract into clear, operator-friendly Chinese
// diagnostics without over-generalizing to an entire protocol or provider.
// Explicit `(stage, code)` pairs always take precedence over raw boolean flags
// (for example Core sets both `error_code="truncated_response"` and
// `eof_before_response=true` when a partial response ends in EOF).
func presentTCPHalfCloseResult(res zeroadapter.TCPHalfCloseProbeResult) tcpHalfClosePresentation {
	verdict := strings.ToLower(strings.TrimSpace(res.Verdict))
	stage := strings.ToLower(strings.TrimSpace(res.FailureStage))
	code := strings.ToLower(strings.TrimSpace(res.ErrorCode))
	if stage == "" && res.HalfClose != nil {
		stage = strings.ToLower(strings.TrimSpace(res.HalfClose.Stage))
	}
	if code == "" && res.HalfClose != nil {
		code = strings.ToLower(strings.TrimSpace(res.HalfClose.ErrorCode))
	}
	if stage == "" && res.Control != nil {
		stage = strings.ToLower(strings.TrimSpace(res.Control.Stage))
	}
	if code == "" && res.Control != nil {
		code = strings.ToLower(strings.TrimSpace(res.Control.ErrorCode))
	}

	earlyResp := res.HalfClose != nil && res.HalfClose.EarlyResponseDetected
	eofBeforeResp := res.HalfClose != nil && res.HalfClose.EOFBeforeResponse
	timedOut := res.HalfClose != nil && res.HalfClose.TimedOut
	bytesReceived := uint64(0)
	if res.HalfClose != nil {
		bytesReceived = res.HalfClose.BytesReceived
	}

	switch verdict {
	case "passed":
		return tcpHalfClosePresentation{
			Verdict:      "passed",
			VerdictLabel: "通过",
			Tone:         "success",
			Title:        "通过 · 指定出站支持 TCP 半关闭后回包",
			StageLabel:   "半关闭回包校验完成",
			Summary:      "普通对照请求已通过，且在写端关闭（发送 FIN）并由受控测试端确认 EOF 后收到完整专属回执；仅反映本次经该具体出站成员至受控测试端的检测结果。",
		}

	case "failed":
		switch stage {
		case "half_close_before_fin":
			switch {
			case code == "early_response" || (code == "" && earlyResp):
				return tcpHalfClosePresentation{
					Verdict:      "failed",
					VerdictLabel: "未通过",
					Tone:         "danger",
					Title:        "未通过 · 写端关闭前收到提前响应",
					StageLabel:   "写端关闭前守卫窗口",
					Summary:      "普通对照请求已通过，但在客户端发送 COMMIT 并关闭写端（FIN）前已收到对端字节；仅收到早期响应不能判定通过。该现象仅代表本次单路径实测结果，不能直接归因于整个协议或供应商。",
					NextStep:     "核对受控测试端是否严格在确认 EOF 后才回复，以及中间链路是否存在提前回包代理。",
				}
			case code == "premature_eof" || (code == "" && eofBeforeResp):
				return tcpHalfClosePresentation{
					Verdict:      "failed",
					VerdictLabel: "未通过",
					Tone:         "danger",
					Title:        "未通过 · 写端关闭前连接提前断开",
					StageLabel:   "写端关闭前守卫窗口",
					Summary:      "普通对照请求已通过，但在半关闭连接尚未关闭写端前对端或转发路径已提前断开连接。该现象仅反映本次路径表现，不对整个协议或供应商下结论。",
				}
			case code == "probe_timeout" || (code == "" && timedOut):
				return tcpHalfClosePresentation{
					Verdict:      "failed",
					VerdictLabel: "未通过",
					Tone:         "danger",
					Title:        "未通过 · 写端关闭前守卫窗口超时",
					StageLabel:   "写端关闭前守卫窗口",
					Summary:      "普通对照请求已通过，但在写端关闭前守卫窗口阶段超时，未能完成半关闭验证。该现象仅反映本次路径表现，不对整个协议或供应商下结论。",
				}
			default:
				return tcpHalfClosePresentation{
					Verdict:      "failed",
					VerdictLabel: "未通过",
					Tone:         "danger",
					Title:        "未通过 · 写端关闭前连接异常",
					StageLabel:   "写端关闭前守卫窗口",
					Summary:      "普通对照请求已通过，但在写端关闭（发送 FIN）前连接发生异常，未能完成半关闭验证。该现象仅反映本次路径表现，不对整个协议或供应商下结论。",
				}
			}

		case "half_close_read":
			switch {
			case code == "truncated_response":
				return tcpHalfClosePresentation{
					Verdict:      "failed",
					VerdictLabel: "未通过",
					Tone:         "danger",
					Title:        "未通过 · 半关闭后响应被截断",
					StageLabel:   "半关闭等待回包阶段",
					Summary:      "普通对照请求已通过，但半关闭后仅收到部分响应字节连接即断开，未能收到完整专属回执。该现象仅反映本次路径表现，不对整个协议或供应商下结论。",
				}
			case code == "premature_eof":
				return tcpHalfClosePresentation{
					Verdict:      "failed",
					VerdictLabel: "未通过",
					Tone:         "danger",
					Title:        "未通过 · 半关闭后提前断流（未收到回包）",
					StageLabel:   "半关闭等待回包阶段",
					Summary:      "普通对照请求已通过，但客户端关闭写端（发送 FIN）后立即收到连接关闭（EOF），未收到受控测试端在确认 EOF 后返回的专属响应。该现象仅反映本次所选出站路径表现，不直接对整个协议或供应商下结论。",
					NextStep:     "如需承载依赖半关闭后回包的业务，建议切换其他已通过检测的具体出站成员或排查该上游节点的连接转发实现。",
				}
			case code == "probe_timeout":
				return tcpHalfClosePresentation{
					Verdict:      "failed",
					VerdictLabel: "未通过",
					Tone:         "danger",
					Title:        "未通过 · 半关闭后等待回包超时",
					StageLabel:   "半关闭等待回包阶段",
					Summary:      "普通对照请求已通过，但客户端关闭写端（发送 FIN）后在限定超时内未收到受控测试端确认 EOF 后的专属回执（可能 FIN 未送达对端或回包被阻断）。该现象仅反映本次路径表现，不对整个协议或供应商下结论。",
					NextStep:     "可复测确认是否为瞬时抖动，或排查该上游链路对半关闭 FIN 透传及延迟回包的处理。",
				}
			case code == "invalid_response":
				return tcpHalfClosePresentation{
					Verdict:      "failed",
					VerdictLabel: "未通过",
					Tone:         "danger",
					Title:        "未通过 · 半关闭回执校验未通过",
					StageLabel:   "半关闭回包校验阶段",
					Summary:      "普通对照请求已通过，但半关闭后收到的回执与本次专属请求标识、字节数或 EOF 确认字段不匹配，不能判定通过。",
					NextStep:     "请确认部署方受控测试端版本符合 zero-tcp-half-close/v1 协议，且中间路径未篡改或复用旧响应。",
				}
			case code == "" && eofBeforeResp && bytesReceived > 0:
				return tcpHalfClosePresentation{
					Verdict:      "failed",
					VerdictLabel: "未通过",
					Tone:         "danger",
					Title:        "未通过 · 半关闭后响应被截断",
					StageLabel:   "半关闭等待回包阶段",
					Summary:      "普通对照请求已通过，但半关闭后仅收到部分响应字节连接即断开，未能收到完整专属回执。该现象仅反映本次路径表现，不对整个协议或供应商下结论。",
				}
			case code == "" && eofBeforeResp:
				return tcpHalfClosePresentation{
					Verdict:      "failed",
					VerdictLabel: "未通过",
					Tone:         "danger",
					Title:        "未通过 · 半关闭后提前断流（未收到回包）",
					StageLabel:   "半关闭等待回包阶段",
					Summary:      "普通对照请求已通过，但客户端关闭写端（发送 FIN）后立即收到连接关闭（EOF），未收到受控测试端在确认 EOF 后返回的专属响应。该现象仅反映本次所选出站路径表现，不直接对整个协议或供应商下结论。",
					NextStep:     "如需承载依赖半关闭后回包的业务，建议切换其他已通过检测的具体出站成员或排查该上游节点的连接转发实现。",
				}
			case code == "" && timedOut:
				return tcpHalfClosePresentation{
					Verdict:      "failed",
					VerdictLabel: "未通过",
					Tone:         "danger",
					Title:        "未通过 · 半关闭后等待回包超时",
					StageLabel:   "半关闭等待回包阶段",
					Summary:      "普通对照请求已通过，但客户端关闭写端（发送 FIN）后在限定超时内未收到受控测试端确认 EOF 后的专属回执（可能 FIN 未送达对端或回包被阻断）。该现象仅反映本次路径表现，不对整个协议或供应商下结论。",
					NextStep:     "可复测确认是否为瞬时抖动，或排查该上游链路对半关闭 FIN 透传及延迟回包的处理。",
				}
			default:
				return tcpHalfClosePresentation{
					Verdict:      "failed",
					VerdictLabel: "未通过",
					Tone:         "danger",
					Title:        "未通过 · 半关闭等待回包阶段读取失败",
					StageLabel:   "半关闭等待回包阶段",
					Summary:      "普通对照请求已通过，但半关闭后读取受控测试端回包时发生连接异常，未能收到完整专属回执。该现象仅反映本次路径表现，不对整个协议或供应商下结论。",
				}
			}

		case "half_close_shutdown":
			title := "未通过 · 半关闭写端关闭失败"
			if code == "probe_timeout" || (code == "" && timedOut) {
				title = "未通过 · 半关闭写端关闭超时"
			}
			return tcpHalfClosePresentation{
				Verdict:      "failed",
				VerdictLabel: "未通过",
				Tone:         "danger",
				Title:        title,
				StageLabel:   "半关闭写端关闭阶段",
				Summary:      "普通对照请求已通过，但在执行写端半关闭（shutdown）阶段失败或超时，未能完成半关闭回包验证。该现象仅反映本次路径表现，不对整个协议或供应商下结论。",
			}

		case "half_close_connect":
			title := "未通过 · 半关闭二次建连失败"
			if code == "probe_timeout" || (code == "" && timedOut) {
				title = "未通过 · 半关闭二次建连超时"
			}
			return tcpHalfClosePresentation{
				Verdict:      "failed",
				VerdictLabel: "未通过",
				Tone:         "danger",
				Title:        title,
				StageLabel:   "半关闭建连阶段",
				Summary:      "普通对照请求已通过，但二次半关闭连接在建连阶段失败或超时，未能完成半关闭验证。",
			}

		case "half_close_write":
			title := "未通过 · 半关闭发送测试数据失败"
			if code == "probe_timeout" || (code == "" && timedOut) {
				title = "未通过 · 半关闭发送测试数据超时"
			}
			return tcpHalfClosePresentation{
				Verdict:      "failed",
				VerdictLabel: "未通过",
				Tone:         "danger",
				Title:        title,
				StageLabel:   "半关闭发送阶段",
				Summary:      "普通对照请求已通过，但二次半关闭连接在发送合成测试数据阶段失败或超时，未能完成半关闭验证。",
			}

		default:
			return tcpHalfClosePresentation{
				Verdict:      "failed",
				VerdictLabel: "未通过",
				Tone:         "danger",
				Title:        "未通过 · 半关闭检测阶段异常",
				StageLabel:   tcpHalfCloseStageLabel(stage),
				Summary:      "普通对照请求已通过，但半关闭检测阶段未收到预期完整回执；该结果仅反映本次单路径现象，不对整个协议或供应商下结论。",
			}
		}

	default: // inconclusive
		switch {
		case stage == "capability" && code == "unsupported_kernel":
			return tcpHalfClosePresentation{
				Verdict:      "inconclusive",
				VerdictLabel: "无法判定",
				Tone:         "warning",
				Title:        tcpHalfCloseUnsupportedTitle,
				StageLabel:   "内核能力检查",
				Summary:      "当前节点 Zero 内核未声明 diagnostic_tcp_half_close_v1 能力，无法执行半关闭检测，面板不会使用普通测速代替。",
				NextStep:     "请升级该节点 Zero 内核至支持 diagnostics.probe_tcp_half_close 的版本后重试。",
			}
		case stage == "configuration" && code == "target_not_configured":
			return tcpHalfClosePresentation{
				Verdict:      "inconclusive",
				VerdictLabel: "无法判定",
				Tone:         "warning",
				Title:        "无法判定 · 节点未配置受控测试目标",
				StageLabel:   "受控目标配置检查",
				Summary:      "节点运行时未配置部署方受控测试目标（runtime.tcp_half_close_probe_target），不会回退公网地址或使用普通测速代替。",
				NextStep:     "请在节点 Zero 运行时配置受控测试端地址（host:port、[ipv6]:port 或 tcp://host:port）后重试。",
			}
		case stage == "configuration":
			return tcpHalfClosePresentation{
				Verdict:      "inconclusive",
				VerdictLabel: "无法判定",
				Tone:         "warning",
				Title:        "无法判定 · 受控测试目标配置无效",
				StageLabel:   "受控目标配置检查",
				Summary:      "节点配置的受控测试目标格式无效（仅支持 host:port、[ipv6]:port 或 tcp://host:port），无法执行半关闭检测。",
				NextStep:     "请修正节点 runtime.tcp_half_close_probe_target 配置后重试。",
			}
		case stage == "target_resolution" && code == "unsupported_target":
			return tcpHalfClosePresentation{
				Verdict:      "inconclusive",
				VerdictLabel: "无法判定",
				Tone:         "warning",
				Title:        "无法判定 · 所选目标不是单一具体出站成员",
				StageLabel:   "出站目标解析",
				Summary:      "所选目标对应负载均衡组、中继链或阻断出口（block），无法只读锁定单一具体出站成员。",
				NextStep:     "请直接选择一个具体的出站成员标签后重新检测。",
			}
		case stage == "target_resolution" && code == "target_not_found":
			return tcpHalfClosePresentation{
				Verdict:      "inconclusive",
				VerdictLabel: "无法判定",
				Tone:         "warning",
				Title:        "无法判定 · 节点运行时未找到指定出站成员",
				StageLabel:   "出站目标解析",
				Summary:      "当前节点运行配置中不存在所选出站成员标签，可能配置尚未发布生效或成员已被调整。",
				NextStep:     "请确认节点最新配置已发布生效，并重新选择有效的出站成员。",
			}
		case stage == "target_resolution":
			return tcpHalfClosePresentation{
				Verdict:      "inconclusive",
				VerdictLabel: "无法判定",
				Tone:         "warning",
				Title:        "无法判定 · 无法解析指定出站成员",
				StageLabel:   "出站目标解析",
				Summary:      "无法从节点当前只读运行快照解析出单一具体出站成员，未发起网络探测。",
			}
		case stage == "control_connect":
			title := "无法判定 · 普通对照请求建连失败"
			if code == "probe_timeout" {
				title = "无法判定 · 普通对照请求建连超时"
			}
			return tcpHalfClosePresentation{
				Verdict:      "inconclusive",
				VerdictLabel: "无法判定",
				Tone:         "warning",
				Title:        title,
				StageLabel:   "普通对照建连阶段",
				Summary:      "经所选出站成员连接受控测试端失败，未建立普通对照基线（已跳过半关闭步骤），因此无法判定半关闭兼容性。",
				NextStep:     "请先确认所选出站成员可达部署方受控测试端且受控测试端正常监听。",
			}
		case stage == "control_write":
			title := "无法判定 · 普通对照请求发送失败"
			if code == "probe_timeout" {
				title = "无法判定 · 普通对照请求发送超时"
			}
			return tcpHalfClosePresentation{
				Verdict:      "inconclusive",
				VerdictLabel: "无法判定",
				Tone:         "warning",
				Title:        title,
				StageLabel:   "普通对照发送阶段",
				Summary:      "普通对照请求发送阶段失败（已跳过半关闭步骤），未建立普通对照基线，无法判定半关闭兼容性。",
			}
		case stage == "control_read" && code == "probe_timeout":
			return tcpHalfClosePresentation{
				Verdict:      "inconclusive",
				VerdictLabel: "无法判定",
				Tone:         "warning",
				Title:        "无法判定 · 普通对照请求等待回包超时",
				StageLabel:   "普通对照回包阶段",
				Summary:      "普通对照请求在限定超时内未收到受控测试端回包（已跳过半关闭步骤），无法建立对照基线，因此无法判定半关闭兼容性。",
				NextStep:     "请确认受控测试端响应正常，以及当前出站链路基础连通性正常。",
			}
		case stage == "control_read":
			return tcpHalfClosePresentation{
				Verdict:      "inconclusive",
				VerdictLabel: "无法判定",
				Tone:         "warning",
				Title:        "无法判定 · 普通对照请求回包异常",
				StageLabel:   "普通对照回包阶段",
				Summary:      "普通对照请求未收到合规的 CONTROL_ACK 回包（已跳过半关闭步骤），无法建立对照基线，因此无法判定半关闭兼容性。",
				NextStep:     "请检查受控测试端是否按 zero-tcp-half-close/v1 协议正常运行。",
			}
		case stage == "half_close_connect":
			title := "无法判定 · 半关闭二次建连失败"
			if code == "probe_timeout" || (code == "" && timedOut) {
				title = "无法判定 · 半关闭二次建连超时"
			}
			return tcpHalfClosePresentation{
				Verdict:      "inconclusive",
				VerdictLabel: "无法判定",
				Tone:         "warning",
				Title:        title,
				StageLabel:   "半关闭建连阶段",
				Summary:      "普通对照请求已通过，但二次半关闭连接在建连阶段未能建立，尚未进入写端半关闭验证，因此无法判定半关闭兼容性。",
				NextStep:     "可复测确认是否为上游瞬时波动或并发连接限制。",
			}
		case stage == "half_close_write":
			title := "无法判定 · 半关闭发送请求失败"
			if code == "probe_timeout" || (code == "" && timedOut) {
				title = "无法判定 · 半关闭发送请求超时"
			}
			return tcpHalfClosePresentation{
				Verdict:      "inconclusive",
				VerdictLabel: "无法判定",
				Tone:         "warning",
				Title:        title,
				StageLabel:   "半关闭发送阶段",
				Summary:      "普通对照请求已通过，但二次半关闭连接在发送初始请求阶段中断或超时，尚未进入写端半关闭验证，因此无法判定半关闭兼容性。",
			}
		case stage == "cancelled":
			return tcpHalfClosePresentation{
				Verdict:      "inconclusive",
				VerdictLabel: "无法判定",
				Tone:         "warning",
				Title:        "无法判定 · 检测已取消",
				StageLabel:   "检测取消",
				Summary:      "本次半关闭检测在完成前被取消，未产出有效结论。",
			}
		case stage == "capability":
			return tcpHalfClosePresentation{
				Verdict:      "inconclusive",
				VerdictLabel: "无法判定",
				Tone:         "warning",
				Title:        "无法判定 · 当前节点暂无法执行半关闭检测",
				StageLabel:   "诊断能力与资源检查",
				Summary:      "当前节点内核诊断槽位或运行环境暂不可用，未能执行半关闭检测，不会降级使用普通测速代替。",
				NextStep:     "请稍后重试，或检查节点内核运行状态。",
			}
		default:
			return tcpHalfClosePresentation{
				Verdict:      "inconclusive",
				VerdictLabel: "无法判定",
				Tone:         "warning",
				Title:        "无法判定 · 未能完成半关闭检测",
				StageLabel:   tcpHalfCloseStageLabel(stage),
				Summary:      "本次未能完成有效普通对照与半关闭验证，请结合阶段与现象排查受控目标或出站基础连通性。",
			}
		}
	}
}

func tcpHalfCloseStageLabel(stage string) string {
	switch strings.ToLower(strings.TrimSpace(stage)) {
	case "capability":
		return "内核能力与资源检查"
	case "configuration":
		return "受控目标配置检查"
	case "target_resolution":
		return "出站目标解析"
	case "control_connect":
		return "普通对照建连阶段"
	case "control_write":
		return "普通对照发送阶段"
	case "control_read":
		return "普通对照回包阶段"
	case "half_close_connect":
		return "半关闭建连阶段"
	case "half_close_write":
		return "半关闭发送阶段"
	case "half_close_before_fin":
		return "写端关闭前守卫窗口"
	case "half_close_shutdown":
		return "半关闭写端关闭阶段"
	case "half_close_read":
		return "半关闭等待回包阶段"
	case "cancelled":
		return "检测取消"
	default:
		if strings.TrimSpace(stage) != "" {
			return stage
		}
		return "诊断执行"
	}
}
