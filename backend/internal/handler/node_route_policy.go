package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	networkcap "github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"gorm.io/gorm"
)

type nodeRoutePolicyPayload struct {
	EventEgress *zeroadapter.EventEgress               `json:"event_egress,omitempty"`
	NodeID      uint                                   `json:"node_id,omitempty"`
	ControlLink *zeroadapter.ControlLinkConnectOptions `json:"control_link,omitempty"`
	RoutePolicy *zeroadapter.NodeRoutePolicy           `json:"route_policy,omitempty"`
}

// NodeRoutePolicyHandler reads or updates a node's Zero `control_link` options
// and `route_policy` (including zero-trust `principal`/`spiffe_trust_domain`,
// `source_mac`, process/geo/ASN conditions, `route.asn_database`, and
// `dns.dispatch`) persisted inside `Node.Config`, and triggers configuration
// publication on write.
func (h *handlers) NodeRoutePolicyHandler(w http.ResponseWriter, r *http.Request) {
	claims, err := h.requireAdmin(w, r)
	if err != nil {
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

	if r.Method == http.MethodGet {
		cfg, err := zeroadapter.ReadNodeZeroConfig(node.Config)
		if err != nil {
			BadRequest(w, err.Error())
			return
		}
		rp := normalizeRoutePolicyResponse(cfg.RoutePolicy)
		summary, mgmt := h.buildNodePolicyAndManagementView(r.Context(), claims.UserID, node, cfg, false)
		OK(w, map[string]any{
			"node_id":                node.ID,
			"control_link":           cfg.ControlLink,
			"event_egress":           cfg.EventEgress,
			"route_policy":           rp,
			"effective_summary":      summary,
			"management_connections": mgmt,
		})
		return
	}

	var req nodeRoutePolicyPayload
	if err := decodeBody(r, &req); err != nil {
		BadRequest(w, err.Error())
		return
	}
	if err := req.EventEgress.Validate(); err != nil {
		BadRequestFields(w, "事件上报出口配置校验失败。", map[string]string{"event_egress": err.Error()})
		return
	}
	if req.ControlLink != nil {
		if err := zeroadapter.ValidateControlLinkConnectOptions(req.ControlLink); err != nil {
			BadRequestFields(w, "节点控制链路配置校验失败。", map[string]string{"control_link": err.Error()})
			return
		}
		if req.ControlLink.DetourProxyPoolID != nil && *req.ControlLink.DetourProxyPoolID > 0 && req.ControlLink.EffectiveDetourPolicy() == zeroadapter.ControlLinkDetourPolicyFixedProxy {
			if _, poolErr := h.services.ProxyPoolQueries.Get(r.Context(), claims.UserID, *req.ControlLink.DetourProxyPoolID); poolErr != nil {
				BadRequestFields(w, "节点管理连接代理池不存在或无权访问。", map[string]string{"control_link": "所选代理池不存在，请重新选择可用代理池。"})
				return
			}
		}
	}
	if req.RoutePolicy != nil {
		if err := zeroadapter.ValidateNodeRoutePolicy(req.RoutePolicy); err != nil {
			BadRequestFields(w, "节点路由策略校验失败。", map[string]string{"route_policy": err.Error()})
			return
		}
	}

	mergedConfig, err := mergeNodeZeroConfig(node.Config, req.ControlLink, req.RoutePolicy, req.ControlLink != nil, req.RoutePolicy != nil, req.EventEgress)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	parsedProposed, err := zeroadapter.ParseAndValidateNodeZeroConfig(mergedConfig)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	if issues := h.evaluateNodePolicyConfigIssues(r.Context(), claims.UserID, node, mergedConfig, parsedProposed, nil); len(issues) > 0 {
		fields := map[string]string{}
		details := make([]string, 0, len(issues))
		for _, issue := range issues {
			message := issue.Message
			if strings.TrimSpace(issue.Suggestion) != "" {
				message += "（建议：" + issue.Suggestion + "）"
			}
			field := strings.TrimSpace(issue.Field)
			if field == "" {
				field = "route_policy"
			}
			if previous, ok := fields[field]; ok && previous != "" {
				fields[field] = previous + "；" + message
			} else {
				fields[field] = message
			}
			location := strings.TrimSpace(issue.Location)
			if location == "" {
				location = "配置校验"
			}
			details = append(details, fmt.Sprintf("[%s] %s", location, message))
		}
		BadRequestFields(w, "配置校验未通过，未保存且未进入发布队列："+strings.Join(details, "；"), fields)
		return
	}

	updated, err := h.services.NodeAdministration.Update(r.Context(), claims.UserID, networkcap.NodeUpdateRequest{
		ID:             node.ID,
		Config:         &mergedConfig,
		ExpectedConfig: &node.Config,
	})
	if err != nil {
		if writeNodeAdministrationError(w, err) {
			return
		}
		ServerError(w, err)
		return
	}

	publishQueued := updated.IsEnabled && !networkcap.NodeManagementClosed(updated.LifecycleStatus)
	rp := normalizeRoutePolicyResponse(parsedProposed.RoutePolicy)
	node.Config = mergedConfig
	summary, mgmt := h.buildNodePolicyAndManagementView(r.Context(), claims.UserID, node, parsedProposed, publishQueued)
	OK(w, map[string]any{
		"node_id":                node.ID,
		"control_link":           parsedProposed.ControlLink,
		"event_egress":           parsedProposed.EventEgress,
		"route_policy":           rp,
		"publish_queued":         publishQueued,
		"effective_summary":      summary,
		"management_connections": mgmt,
	})
}

func normalizeRoutePolicyResponse(rp *zeroadapter.NodeRoutePolicy) *zeroadapter.NodeRoutePolicy {
	if rp == nil {
		return &zeroadapter.NodeRoutePolicy{
			Rules:       []zeroadapter.NodeRouteRule{},
			DNSDispatch: []zeroadapter.NodeDNSDispatchRule{},
		}
	}
	copied := *rp
	if copied.Rules == nil {
		copied.Rules = []zeroadapter.NodeRouteRule{}
	}
	if copied.DNSDispatch == nil {
		copied.DNSDispatch = []zeroadapter.NodeDNSDispatchRule{}
	}
	return &copied
}

func mergeNodeZeroConfig(existing string, cl *zeroadapter.ControlLinkConnectOptions, rp *zeroadapter.NodeRoutePolicy, setCL, setRP bool, event *zeroadapter.EventEgress) (string, error) {
	envelope := map[string]any{}
	trimmed := strings.TrimSpace(existing)
	if trimmed != "" && trimmed != "null" {
		decoder := json.NewDecoder(strings.NewReader(trimmed))
		decoder.UseNumber()
		if err := decoder.Decode(&envelope); err != nil || envelope == nil || !json.Valid([]byte(trimmed)) {
			return "", errors.New("现有节点配置无效，请先修复后再保存")
		}
	}
	if setCL {
		if cl == nil {
			delete(envelope, "control_link")
		} else {
			envelope["control_link"] = cl
		}
	}
	if setRP {
		if rp == nil || (rp.ASNDatabase == "" && len(rp.Rules) == 0 && len(rp.DNSDispatch) == 0 && len(rp.DNSServers) == 0 && rp.DNSDefaultServer == "") {
			delete(envelope, "route_policy")
		} else {
			envelope["route_policy"] = rp
		}
	}
	if event != nil {
		envelope["event_egress"] = event
	}
	encoded, err := json.Marshal(envelope)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// NodeTraceRouteHandler invokes Zero's remote `diagnostics.trace_route` command
// over the live reverse control link (or SSH stream-local control socket) with
// all optional Zero v2 route evaluation parameters.
func (h *handlers) NodeTraceRouteHandler(w http.ResponseWriter, r *http.Request) {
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

	var params zeroadapter.TraceRouteParams
	if err := decodeBody(r, &params); err != nil {
		BadRequest(w, err.Error())
		return
	}
	normalized, fields := normalizeAndValidateTraceRouteParams(params)
	if len(fields) > 0 {
		BadRequestFields(w, "路由诊断参数校验失败。", fields)
		return
	}

	// Priority 1: Live reverse control link (`api.control.connect`).
	if session := h.controlLinkHub().Get(node.ID); session != nil {
		traceCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		result, traceErr := session.Client().TraceRouteContext(traceCtx, normalized)
		cancel()
		if traceErr == nil {
			OK(w, map[string]any{
				"node_id": node.ID,
				"source":  "control_link",
				"result":  result,
			})
			return
		}
		var cmdErr *zeroadapter.ControlCommandError
		if errors.As(traceErr, &cmdErr) {
			BadRequest(w, "Zero 路由诊断拒绝执行："+cmdErr.Error())
			return
		}
	}

	// Priority 2: SSH stream-local control socket.
	if h.validateNodeSSH(node) != nil {
		BadRequest(w, "节点反向控制通道未在线且未完成 SSH 验证，无法执行远程路由诊断")
		return
	}
	traceCtx, cancel := context.WithTimeout(r.Context(), nodeDiagnosticSnapshotTimeout)
	defer cancel()
	traceCtx, releaseSSH := withSharedNodeSSH(traceCtx, node.ID)
	defer releaseSSH()

	sshSession, dialErr := (zeroKernelRemoteDialer{h: h, node: node}).Dial(traceCtx)
	if dialErr != nil {
		BadRequest(w, "无法建立 SSH 通道以连接 Zero 控制套接字："+dialErr.Error())
		return
	}
	defer sshSession.Close()
	opener, ok := sshSession.(zeroadapter.ControlSocketOpener)
	if !ok {
		BadRequest(w, "当前 SSH 会话不支持 stream-local 控制套接字转发")
		return
	}
	conn, openErr := opener.OpenControlSocket(traceCtx, zeroControlSocket)
	if openErr != nil {
		BadRequest(w, "无法连接节点 Zero 控制套接字："+openErr.Error())
		return
	}
	defer conn.Close()
	stop := context.AfterFunc(traceCtx, func() { _ = conn.Close() })
	defer stop()

	result, traceErr := zeroadapter.NewControlClient(conn).TraceRouteContext(traceCtx, normalized)
	if traceErr != nil {
		var cmdErr *zeroadapter.ControlCommandError
		if errors.As(traceErr, &cmdErr) {
			BadRequest(w, "Zero 路由诊断拒绝执行："+cmdErr.Error())
			return
		}
		BadRequest(w, "执行远程路由诊断失败："+traceErr.Error())
		return
	}
	OK(w, map[string]any{
		"node_id": node.ID,
		"source":  "ssh_control_socket",
		"result":  result,
	})
}

func normalizeAndValidateTraceRouteParams(params zeroadapter.TraceRouteParams) (zeroadapter.TraceRouteParams, map[string]string) {
	fields := map[string]string{}
	params.Host = strings.TrimSpace(params.Host)
	params.Domain = strings.TrimSpace(params.Domain)
	params.IP = strings.TrimSpace(params.IP)
	params.Network = strings.ToLower(strings.TrimSpace(params.Network))
	params.Inbound = strings.TrimSpace(params.Inbound)
	params.SNI = strings.TrimSpace(params.SNI)
	params.SourceIP = strings.TrimSpace(params.SourceIP)
	params.SourceMAC = strings.TrimSpace(params.SourceMAC)
	params.AppProtocol = strings.TrimSpace(params.AppProtocol)
	params.ProcessName = strings.TrimSpace(params.ProcessName)
	params.ProcessPath = strings.TrimSpace(params.ProcessPath)
	params.User = strings.TrimSpace(params.User)
	params.Principal = strings.TrimSpace(params.Principal)

	if params.Host == "" && params.Domain == "" && params.IP == "" && params.SNI == "" {
		fields["host"] = "请至少填写目标主机（host / domain / ip）或 SNI。"
	}
	if params.Network != "" && params.Network != "tcp" && params.Network != "udp" {
		fields["network"] = "network 仅支持 tcp 或 udp。"
	}
	if params.IP != "" {
		if _, err := netip.ParseAddr(params.IP); err != nil {
			fields["ip"] = "目标 IP 格式无效。"
		}
	}
	if params.Port != nil && *params.Port == 0 {
		fields["port"] = "目标端口必须在 1–65535 之间。"
	}
	if params.SourceIP != "" {
		if _, err := netip.ParseAddr(params.SourceIP); err != nil {
			fields["source_ip"] = "source_ip 格式无效。"
		}
	}
	if params.SourcePort != nil && *params.SourcePort == 0 {
		fields["source_port"] = "source_port 必须在 1–65535 之间。"
	}
	if params.SourceMAC != "" {
		norm, err := zeroadapter.NormalizeMACAddress(params.SourceMAC)
		if err != nil {
			fields["source_mac"] = err.Error()
		} else {
			params.SourceMAC = norm
		}
	}
	if params.Principal != "" {
		if err := zeroadapter.ValidatePrincipalMatcher(params.Principal); err != nil {
			fields["principal"] = err.Error()
		}
	}
	if len(params.ResolvedIPs) > 0 {
		cleaned := make([]string, 0, len(params.ResolvedIPs))
		for _, raw := range params.ResolvedIPs {
			ip := strings.TrimSpace(raw)
			if ip == "" {
				continue
			}
			if _, err := netip.ParseAddr(ip); err != nil {
				fields["resolved_ips"] = "resolved_ips 包含无效 IP：" + ip
				break
			}
			cleaned = append(cleaned, ip)
		}
		params.ResolvedIPs = cleaned
	}
	return params, fields
}
