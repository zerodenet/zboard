package zero

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

const (
	DefaultControlLinkConnectTimeoutMS uint64 = 15000

	ControlLinkDetourPolicyDirect     = "direct"
	ControlLinkDetourPolicyFixedProxy = "fixed_proxy"
)

// ControlLinkConnectOptions captures the operator-configurable fields of Zero's
// `api.control.connect` section. Nil fields are omitted when rendering to keep
// legacy Zero builds strictly compatible.
type ControlLinkConnectOptions struct {
	ConnectTimeoutMS        *uint64   `json:"connect_timeout_ms,omitempty"`
	AnnounceHealthOnConnect *bool     `json:"announce_health_on_connect,omitempty"`
	AutoSubscribeEvents     *[]string `json:"auto_subscribe_events,omitempty"`
	// DetourPolicy selects management-egress behavior for reverse control:
	// "" / "direct" keeps direct dialing; "fixed_proxy" strictly uses the
	// configured outbound/group without silent direct fallback.
	DetourPolicy            string `json:"detour_policy,omitempty"`
	Detour                  string `json:"detour,omitempty"`
	DetourProxyPoolID       *uint  `json:"detour_proxy_pool_id,omitempty"`
	DetourProxyPoolSelector string `json:"detour_proxy_pool_selector,omitempty"`
}

// EffectiveDetourPolicy returns the normalized management detour policy.
func (o *ControlLinkConnectOptions) EffectiveDetourPolicy() string {
	if o == nil {
		return ControlLinkDetourPolicyDirect
	}
	policy := strings.ToLower(strings.TrimSpace(o.DetourPolicy))
	if policy == "" {
		if strings.TrimSpace(o.Detour) != "" || (o.DetourProxyPoolID != nil && *o.DetourProxyPoolID > 0) {
			return ControlLinkDetourPolicyFixedProxy
		}
		return ControlLinkDetourPolicyDirect
	}
	return policy
}

// NodeRouteRule represents one operator-managed Zero route rule stored on a
// node. The optional Name field is control-plane metadata and is stripped
// before compiling into Zero runtime JSON.
type NodeRouteRule struct {
	Name      string         `json:"name,omitempty"`
	Condition map[string]any `json:"condition"`
	Action    map[string]any `json:"action"`
}

// NodeDNSDispatchRule represents one Zero `dns.dispatch` rule stored on a node.
type NodeDNSDispatchRule struct {
	Name      string         `json:"name,omitempty"`
	Condition map[string]any `json:"condition"`
	Server    string         `json:"server"`
}

// NodeRoutePolicy holds node-level Zero routing policy extensions persisted in
// `Node.Config["route_policy"]`.
type NodeRoutePolicy struct {
	DNSServers       map[string]NodeDNSServer `json:"dns_servers,omitempty"`
	DNSDefaultServer string                   `json:"dns_default_server,omitempty"`
	ASNDatabase      string                   `json:"asn_database,omitempty"`
	Rules            []NodeRouteRule          `json:"rules,omitempty"`
	DNSDispatch      []NodeDNSDispatchRule    `json:"dns_dispatch,omitempty"`
}

// NodeBootstrapTokenRecord stores the hashed temporary install token and its
// installation preferences inside `Node.Config["bootstrap_token"]`. The raw
// token is never persisted in the database.
type NodeBootstrapTokenRecord struct {
	TokenHash   string `json:"token_hash"`
	TokenPrefix string `json:"token_prefix"`
	ExpiresAt   string `json:"expires_at"`
	MaxUses     int    `json:"max_uses"`
	UsedCount   int    `json:"used_count"`
	Version     string `json:"version,omitempty"`
	EnableBBR   bool   `json:"enable_bbr,omitempty"`
	ControlLink bool   `json:"control_link,omitempty"`
	CreatedBy   uint   `json:"created_by,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
}

// NodeRuntimeOptions captures strictly-allowlisted deployer-managed fields
// emitted into Zero's `runtime` configuration section. Unknown fields are
// rejected so arbitrary runtime settings cannot be smuggled through Node.Config.
type NodeRuntimeOptions struct {
	TCPHalfCloseProbeTarget string `json:"tcp_half_close_probe_target,omitempty"`
}

// NodeZeroConfig is the structured subset of `Node.Config` interpreted by
// ZBoard's Zero runtime compiler.
type NodeZeroConfig struct {
	ControlLink    *ControlLinkConnectOptions `json:"control_link,omitempty"`
	RoutePolicy    *NodeRoutePolicy           `json:"route_policy,omitempty"`
	Runtime        *NodeRuntimeOptions        `json:"runtime,omitempty"`
	BootstrapToken *NodeBootstrapTokenRecord  `json:"bootstrap_token,omitempty"`
}

// RouteConditionValidationOptions controls context-sensitive route condition
// validation (such as `dns.dispatch` restrictions).
type RouteConditionValidationOptions struct {
	DNSDispatch      bool
	CIDROnlyRuleSets map[string]bool
	AllowedTargets   map[string]struct{}
	NodePolicy       bool
	Inbounds         map[string]struct{}
}

var (
	macHexBytePattern       = regexp.MustCompile(`^[0-9a-fA-F]{2}$`)
	spiffeTrustDomainRegexp = regexp.MustCompile(`^[a-z0-9._-]+$`)
)

// NormalizeMACAddress validates a 6-octet MAC address separated by `:` or `-`
// and returns its canonical lowercase colon-separated form.
func NormalizeMACAddress(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("MAC 地址不能为空")
	}
	var sep string
	switch {
	case strings.Contains(trimmed, ":") && strings.Contains(trimmed, "-"):
		return "", fmt.Errorf("MAC 地址 %q 不能混用冒号和连字符", raw)
	case strings.Contains(trimmed, ":"):
		sep = ":"
	case strings.Contains(trimmed, "-"):
		sep = "-"
	default:
		return "", fmt.Errorf("MAC 地址 %q 必须使用 : 或 - 分隔的 6 组十六进制字节", raw)
	}
	parts := strings.Split(trimmed, sep)
	if len(parts) != 6 {
		return "", fmt.Errorf("MAC 地址 %q 必须包含 6 组十六进制字节", raw)
	}
	normalized := make([]string, 6)
	for i, part := range parts {
		if !macHexBytePattern.MatchString(part) {
			return "", fmt.Errorf("MAC 地址 %q 包含无效字节 %q", raw, part)
		}
		normalized[i] = strings.ToLower(part)
	}
	return strings.Join(normalized, ":"), nil
}

// ValidateSPIFFETrustDomain checks a SPIFFE trust domain string.
func ValidateSPIFFETrustDomain(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("SPIFFE trust domain 不能为空")
	}
	if len(trimmed) > 255 {
		return fmt.Errorf("SPIFFE trust domain %q 长度不能超过 255", raw)
	}
	if strings.Contains(trimmed, "://") || strings.Contains(trimmed, "/") || strings.ContainsAny(trimmed, " \t\r\n") {
		return fmt.Errorf("SPIFFE trust domain %q 不能包含协议前缀、斜杠或空白字符", raw)
	}
	if !spiffeTrustDomainRegexp.MatchString(trimmed) {
		return fmt.Errorf("SPIFFE trust domain %q 只能包含小写字母、数字、点、下划线或连字符", raw)
	}
	return nil
}

// ValidatePrincipalMatcher checks a Zero `principal` route matcher.
// Exact matches and segment-boundary `/*` prefixes are supported.
func ValidatePrincipalMatcher(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("principal 匹配值不能为空")
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return fmt.Errorf("principal 匹配值 %q 包含非法控制字符", raw)
	}
	if strings.Contains(trimmed, "*") {
		if !strings.HasSuffix(trimmed, "/*") {
			return fmt.Errorf("principal 匹配值 %q 仅支持段边界后缀 /* 通配", raw)
		}
		prefix := strings.TrimSuffix(trimmed, "/*")
		if prefix == "" || strings.Contains(prefix, "*") {
			return fmt.Errorf("principal 匹配值 %q 通配符格式无效", raw)
		}
	}
	return nil
}

// ValidateControlLinkConnectOptions validates `api.control.connect` tuning options.
func ValidateControlLinkConnectOptions(opts *ControlLinkConnectOptions) error {
	if opts == nil {
		return nil
	}
	if opts.ConnectTimeoutMS != nil {
		if *opts.ConnectTimeoutMS == 0 {
			return errors.New("control_link.connect_timeout_ms 必须大于 0")
		}
		if *opts.ConnectTimeoutMS > 600_000 {
			return errors.New("control_link.connect_timeout_ms 不能超过 600000 毫秒")
		}
	}
	if opts.AutoSubscribeEvents != nil {
		seen := make(map[string]bool)
		for i, eventType := range *opts.AutoSubscribeEvents {
			if !knownControlEvents[eventType] {
				return fmt.Errorf("control_link.auto_subscribe_events[%d] 不支持事件 %q", i, eventType)
			}
			if seen[eventType] {
				return fmt.Errorf("control_link.auto_subscribe_events[%d] 重复事件 %q", i, eventType)
			}
			seen[eventType] = true
		}
	}
	policy := strings.ToLower(strings.TrimSpace(opts.DetourPolicy))
	switch policy {
	case "", ControlLinkDetourPolicyDirect, ControlLinkDetourPolicyFixedProxy:
	default:
		return fmt.Errorf("control_link.detour_policy 不支持 %q（仅支持 direct 或 fixed_proxy）", opts.DetourPolicy)
	}
	opts.DetourPolicy = policy
	opts.Detour = strings.TrimSpace(opts.Detour)
	if opts.Detour != "" {
		if len(opts.Detour) > 128 || strings.ContainsAny(opts.Detour, " \t\r\n\x00") {
			return errors.New("control_link.detour 包含非法字符或超出长度限制")
		}
		lower := strings.ToLower(opts.Detour)
		if lower == "direct" || lower == "reject" || lower == "block" || lower == "zboard-control-bootstrap" ||
			strings.HasPrefix(lower, "entry-") || strings.HasPrefix(lower, "forward-") ||
			(strings.HasPrefix(lower, "endpoint-") && !strings.HasSuffix(lower, "-egress")) {
			return fmt.Errorf("control_link.detour 不能引用内置动作或本机入站 %q（避免循环依赖）", opts.Detour)
		}
	}
	if opts.DetourProxyPoolID != nil && *opts.DetourProxyPoolID == 0 {
		return errors.New("control_link.detour_proxy_pool_id 必须是有效的代理池 ID")
	}
	if strings.TrimSpace(opts.DetourProxyPoolSelector) != "" {
		if _, _, err := network.NormalizeProxyPoolSelectorJSON(opts.DetourProxyPoolSelector); err != nil {
			return fmt.Errorf("control_link.detour_proxy_pool_selector 无效: %w", err)
		}
	}
	if policy == ControlLinkDetourPolicyFixedProxy && opts.Detour == "" && (opts.DetourProxyPoolID == nil || *opts.DetourProxyPoolID == 0) {
		return errors.New("固定代理模式必须选择代理池或指定出站标签")
	}
	return nil
}

// ConditionRequiresASNDatabase reports whether cond (including nested all/any/not)
// references the `asn` matcher which requires `route.asn_database`.
func ConditionRequiresASNDatabase(cond map[string]any) bool {
	if cond == nil {
		return false
	}
	kind, _ := cond["type"].(string)
	switch strings.TrimSpace(kind) {
	case "asn":
		return true
	case "all", "any":
		children, _ := cond["conditions"].([]any)
		for _, item := range children {
			if child, ok := item.(map[string]any); ok && ConditionRequiresASNDatabase(child) {
				return true
			}
		}
	case "not":
		if child, ok := cond["condition"].(map[string]any); ok {
			return ConditionRequiresASNDatabase(child)
		}
	}
	return false
}

var (
	sanitizeURLPattern          = regexp.MustCompile(`https?://[^\s"'<>]+|wss?://[^\s"'<>]+|socks5h?://[^\s"'<>]+`)
	sanitizeUserinfoPattern     = regexp.MustCompile(`(https?|wss?|socks5h?)://[^/\s"'<>@]+@`)
	sanitizeBearerHeaderPattern = regexp.MustCompile(`(?i)(authorization|proxy-authorization)\s*[:=]\s*(bearer|basic)\s+[^\s,;"]+`)
	sanitizeBearerTokenPattern  = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{6,}`)
)

// SanitizeDiagnosticError strips temporary signed URL query parameters, embedded
// userinfo credentials, and Authorization / Proxy-Authorization tokens before
// errors are persisted to tasks, logs, or API responses.
func SanitizeDiagnosticError(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	cleaned := sanitizeURLPattern.ReplaceAllStringFunc(trimmed, func(match string) string {
		trailing := ""
		for len(match) > 0 {
			last := match[len(match)-1]
			if last == ')' || last == ']' || last == ',' || last == ';' || last == '.' || last == ':' {
				trailing = string(last) + trailing
				match = match[:len(match)-1]
			} else {
				break
			}
		}
		parsed, err := url.Parse(match)
		if err != nil || parsed.Host == "" {
			return sanitizeUserinfoPattern.ReplaceAllString(match, "$1://") + trailing
		}
		parsed.User = nil
		hadQuery := parsed.RawQuery != ""
		parsed.RawQuery = ""
		parsed.Fragment = ""
		out := parsed.String()
		if hadQuery {
			out += "?[redacted]"
		}
		return out + trailing
	})
	cleaned = sanitizeUserinfoPattern.ReplaceAllString(cleaned, "$1://")
	cleaned = sanitizeBearerHeaderPattern.ReplaceAllString(cleaned, "$1: $2 [redacted]")
	cleaned = sanitizeBearerTokenPattern.ReplaceAllString(cleaned, "$1 [redacted]")
	return cleaned
}

// ValidateServerTLSOptions validates Zero's `ServerTlsOptionsConfig` mTLS, CRL,
// SPIFFE, SAN, and hot-reload fields inside an inbound `tls` object.
func ValidateServerTLSOptions(tlsObj map[string]any) error {
	if tlsObj == nil {
		return nil
	}
	clientCAs, err := validateOptionalPathList(tlsObj, "client_ca_paths")
	if err != nil {
		return err
	}
	clientCRLs, err := validateOptionalPathList(tlsObj, "client_crl_paths")
	if err != nil {
		return err
	}
	requireClientCert := false
	if raw, exists := tlsObj["require_client_cert"]; exists && raw != nil {
		v, ok := raw.(bool)
		if !ok {
			return errors.New("tls.require_client_cert 必须是布尔值")
		}
		requireClientCert = v
	}
	trustDomains, err := validateOptionalStringList(tlsObj, "allowed_spiffe_trust_domains")
	if err != nil {
		return err
	}
	for _, td := range trustDomains {
		if err := ValidateSPIFFETrustDomain(td); err != nil {
			return fmt.Errorf("tls.allowed_spiffe_trust_domains: %w", err)
		}
	}
	clientSANs, err := validateOptionalStringList(tlsObj, "allowed_client_sans")
	if err != nil {
		return err
	}
	if raw, exists := tlsObj["reload_interval_secs"]; exists && raw != nil {
		v, ok := nonNegativeUint64(raw)
		if !ok {
			return errors.New("tls.reload_interval_secs 必须是非负整数")
		}
		if v > 86400*30 {
			return errors.New("tls.reload_interval_secs 不能超过 2592000 秒")
		}
	}
	if (requireClientCert || len(clientCRLs) > 0 || len(trustDomains) > 0 || len(clientSANs) > 0) && len(clientCAs) == 0 {
		return errors.New("启用入站 mTLS、CRL 吊销列表或客户端身份白名单时，必须配置至少一个 tls.client_ca_paths")
	}
	return nil
}

func validateOptionalPathList(obj map[string]any, key string) ([]string, error) {
	items, err := validateOptionalStringList(obj, key)
	if err != nil {
		return nil, err
	}
	for i, item := range items {
		if strings.ContainsAny(item, "\r\n\x00") {
			return nil, fmt.Errorf("tls.%s[%d] 包含非法路径字符", key, i)
		}
	}
	return items, nil
}

func validateOptionalStringList(obj map[string]any, key string) ([]string, error) {
	raw, exists := obj[key]
	if !exists || raw == nil {
		return nil, nil
	}
	slice, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("tls.%s 必须是字符串数组", key)
	}
	result := make([]string, 0, len(slice))
	for i, elem := range slice {
		str, ok := elem.(string)
		if !ok || strings.TrimSpace(str) == "" {
			return nil, fmt.Errorf("tls.%s[%d] 必须是非空字符串", key, i)
		}
		result = append(result, strings.TrimSpace(str))
	}
	return result, nil
}

// ParseAndValidateNodeZeroConfig parses and validates the Zero control-plane
// extensions inside `Node.Config`. Empty or `{}` config is valid and returns an
// empty NodeZeroConfig.
func ParseAndValidateNodeZeroConfig(raw string) (NodeZeroConfig, error) {
	cfg, err := ReadNodeZeroConfig(raw)
	if err != nil {
		return NodeZeroConfig{}, err
	}
	if err := ValidateControlLinkConnectOptions(cfg.ControlLink); err != nil {
		return NodeZeroConfig{}, err
	}
	if err := ValidateNodeRoutePolicy(cfg.RoutePolicy); err != nil {
		return NodeZeroConfig{}, err
	}
	if err := ValidateNodeRuntimeOptions(cfg.Runtime); err != nil {
		return NodeZeroConfig{}, err
	}
	return cfg, nil
}

// ReadNodeZeroConfig preserves legacy drafts so operators can repair invalid
// server references. All writes and publications require validation.
func ReadNodeZeroConfig(raw string) (NodeZeroConfig, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return NodeZeroConfig{}, nil
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &envelope); err != nil {
		return NodeZeroConfig{}, fmt.Errorf("节点扩展配置必须是有效 JSON 对象: %w", err)
	}
	if envelope == nil {
		return NodeZeroConfig{}, nil
	}
	var cfg NodeZeroConfig
	if rawCL, ok := envelope["control_link"]; ok && len(bytes.TrimSpace(rawCL)) > 0 && string(bytes.TrimSpace(rawCL)) != "null" {
		var cl ControlLinkConnectOptions
		dec := json.NewDecoder(bytes.NewReader(rawCL))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cl); err != nil {
			return NodeZeroConfig{}, fmt.Errorf("control_link 配置格式无效: %w", err)
		}
		cfg.ControlLink = &cl
	}
	if rawRP, ok := envelope["route_policy"]; ok && len(bytes.TrimSpace(rawRP)) > 0 && string(bytes.TrimSpace(rawRP)) != "null" {
		var rp NodeRoutePolicy
		dec := json.NewDecoder(bytes.NewReader(rawRP))
		dec.UseNumber()
		dec.DisallowUnknownFields()
		if err := dec.Decode(&rp); err != nil {
			return NodeZeroConfig{}, fmt.Errorf("route_policy 配置格式无效: %w", err)
		}
		cfg.RoutePolicy = &rp
	}
	if rawRT, ok := envelope["runtime"]; ok && len(bytes.TrimSpace(rawRT)) > 0 && string(bytes.TrimSpace(rawRT)) != "null" {
		var rt NodeRuntimeOptions
		dec := json.NewDecoder(bytes.NewReader(rawRT))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&rt); err != nil {
			return NodeZeroConfig{}, fmt.Errorf("runtime 配置格式无效（仅支持白名单字段 tcp_half_close_probe_target）: %w", err)
		}
		cfg.Runtime = &rt
	}
	if rawBT, ok := envelope["bootstrap_token"]; ok && len(bytes.TrimSpace(rawBT)) > 0 && string(bytes.TrimSpace(rawBT)) != "null" {
		var bt NodeBootstrapTokenRecord
		if err := json.Unmarshal(rawBT, &bt); err != nil {
			return NodeZeroConfig{}, fmt.Errorf("bootstrap_token 配置格式无效: %w", err)
		}
		cfg.BootstrapToken = &bt
	}
	return cfg, nil
}

// ValidateNodeRuntimeOptions validates strictly-allowlisted deployer runtime
// options persisted in `Node.Config["runtime"]`.
func ValidateNodeRuntimeOptions(opts *NodeRuntimeOptions) error {
	if opts == nil {
		return nil
	}
	normalized, err := ValidateTCPHalfCloseProbeTarget(opts.TCPHalfCloseProbeTarget)
	if err != nil {
		return err
	}
	opts.TCPHalfCloseProbeTarget = normalized
	return nil
}

// ValidateTCPHalfCloseProbeTarget validates `runtime.tcp_half_close_probe_target`
// using the same strict format rules as Zero Core #164 (`TcpHalfCloseProbeTarget::parse`):
// empty (unset), `host:port`, `[ipv6]:port`, or `tcp://host:port` / `tcp://[ipv6]:port`.
func ValidateTCPHalfCloseProbeTarget(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsAny(trimmed, " \t\r\n\v\f\x00") {
		return "", errors.New("runtime.tcp_half_close_probe_target 不能包含空白或控制字符")
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("runtime.tcp_half_close_probe_target 不能包含控制字符")
		}
	}
	authority := trimmed
	if strings.HasPrefix(authority, "tcp://") {
		authority = strings.TrimPrefix(authority, "tcp://")
	} else if strings.Contains(authority, "://") {
		return "", errors.New("runtime.tcp_half_close_probe_target 仅支持 host:port、[ipv6]:port 或 tcp://host:port")
	}
	if strings.ContainsAny(authority, "/?#@") {
		return "", errors.New("runtime.tcp_half_close_probe_target 不能包含路径、查询串、片段或用户信息")
	}
	var host, portStr string
	if strings.HasPrefix(authority, "[") {
		idx := strings.IndexByte(authority, ']')
		if idx < 0 {
			return "", errors.New("runtime.tcp_half_close_probe_target 的 IPv6 地址缺少闭合方括号")
		}
		host = authority[1:idx]
		suffix := authority[idx+1:]
		if !strings.HasPrefix(suffix, ":") {
			return "", errors.New("runtime.tcp_half_close_probe_target 必须显式指定 :port")
		}
		portStr = strings.TrimPrefix(suffix, ":")
	} else {
		idx := strings.LastIndexByte(authority, ':')
		if idx < 0 {
			return "", errors.New("runtime.tcp_half_close_probe_target 必须显式指定 host:port")
		}
		host = authority[:idx]
		portStr = authority[idx+1:]
		if strings.Contains(host, ":") {
			return "", errors.New("runtime.tcp_half_close_probe_target 的 IPv6 地址必须使用方括号包裹")
		}
	}
	if host == "" {
		return "", errors.New("runtime.tcp_half_close_probe_target 主机地址不能为空")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return "", errors.New("runtime.tcp_half_close_probe_target 端口必须是 1–65535 之间的整数")
	}
	return trimmed, nil
}

// ValidateNodeRoutePolicy validates a node's Zero route policy rules and DNS
// dispatch rules.
func ValidateNodeRoutePolicy(policy *NodeRoutePolicy) error {
	if policy == nil {
		return nil
	}
	policy.ASNDatabase = strings.TrimSpace(policy.ASNDatabase)
	if strings.ContainsAny(policy.ASNDatabase, "\r\n\x00") {
		return errors.New("route_policy.asn_database 包含非法路径字符")
	}
	if len(policy.Rules) > 256 {
		return errors.New("route_policy.rules 最多允许 256 条规则")
	}
	for i, rule := range policy.Rules {
		if err := ValidateZeroRouteCondition(rule.Condition, RouteConditionValidationOptions{NodePolicy: true}); err != nil {
			return fmt.Errorf("route_policy.rules[%d].condition: %w", i, err)
		}
		if err := ValidateZeroRouteAction(rule.Action, nil); err != nil {
			return fmt.Errorf("route_policy.rules[%d].action: %w", i, err)
		}
	}
	if err := policy.validateDNS(); err != nil {
		return err
	}
	if len(policy.DNSDispatch) > 128 {
		return errors.New("route_policy.dns_dispatch 最多允许 128 条规则")
	}
	for i, item := range policy.DNSDispatch {
		if strings.TrimSpace(item.Server) == "" {
			return fmt.Errorf("route_policy.dns_dispatch[%d].server 不能为空", i)
		}
		if err := ValidateZeroRouteCondition(item.Condition, RouteConditionValidationOptions{DNSDispatch: true, NodePolicy: true}); err != nil {
			return fmt.Errorf("route_policy.dns_dispatch[%d].condition: %w", i, err)
		}
	}
	return nil
}

// ValidateZeroRouteAction validates a Zero route action object.
func ValidateZeroRouteAction(action map[string]any, allowedTargets map[string]struct{}) error {
	if action == nil {
		return errors.New("action 必须是 JSON 对象")
	}
	kind, _ := action["type"].(string)
	kind = strings.TrimSpace(kind)
	switch kind {
	case "direct", "reject":
		return nil
	case "route":
		outbound, _ := action["outbound"].(string)
		outbound = strings.TrimSpace(outbound)
		if outbound == "" {
			return errors.New("route 动作必须指定 outbound")
		}
		if allowedTargets != nil {
			if _, ok := allowedTargets[outbound]; !ok {
				return fmt.Errorf("route 动作引用了不存在的 outbound %q", outbound)
			}
		}
		return nil
	default:
		return fmt.Errorf("不支持的路由动作类型 %q", kind)
	}
}

// ValidateZeroRouteCondition validates a Zero `RuleCondition` JSON object
// according to Zero core's route and `dns.dispatch` schema rules.
func ValidateZeroRouteCondition(cond map[string]any, opts RouteConditionValidationOptions) error {
	if cond == nil {
		return errors.New("condition 必须是 JSON 对象")
	}
	kind, _ := cond["type"].(string)
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return errors.New("condition.type 不能为空")
	}

	if opts.DNSDispatch {
		switch kind {
		case "domain", "domain_exact", "domain_keyword", "domain_regex", "rule_set", "all", "any", "not":
		default:
			return fmt.Errorf("dns.dispatch 仅允许使用 domain、domain_exact、domain_keyword、domain_regex 或非纯 CIDR 的 rule_set，禁止使用 %q", kind)
		}
	}

	switch kind {
	case "all", "any":
		rawList, ok := cond["conditions"].([]any)
		if !ok || len(rawList) == 0 {
			return fmt.Errorf("%s 条件必须包含非空的 conditions 数组", kind)
		}
		for i, item := range rawList {
			child, ok := item.(map[string]any)
			if !ok {
				return fmt.Errorf("%s.conditions[%d] 必须是对象", kind, i)
			}
			if err := ValidateZeroRouteCondition(child, opts); err != nil {
				return fmt.Errorf("%s.conditions[%d]: %w", kind, i, err)
			}
		}
		return nil

	case "not":
		child, ok := cond["condition"].(map[string]any)
		if !ok {
			return errors.New("not 条件必须包含 condition 对象")
		}
		return ValidateZeroRouteCondition(child, opts)

	case "domain", "domain_exact", "domain_keyword", "process_name", "process_path",
		"geoip", "source_geoip", "sni", "protocol", "app_protocol", "user":
		_, err := requireNonEmptyStringValues(cond, kind)
		return err

	case "inbound":
		values, err := requireNonEmptyStringValues(cond, kind)
		if err != nil {
			return err
		}
		if opts.Inbounds != nil {
			for _, tag := range values {
				if _, ok := opts.Inbounds[tag]; !ok {
					return fmt.Errorf("inbound 引用了不存在的入站 %q", tag)
				}
			}
		}
		return nil

	case "domain_regex", "process_path_regex":
		values, err := requireNonEmptyStringValues(cond, kind)
		if err != nil {
			return err
		}
		for i, pattern := range values {
			if _, err := regexp.Compile(pattern); err != nil {
				return fmt.Errorf("%s.values[%d] 正则表达式无效: %w", kind, i, err)
			}
		}
		return nil

	case "ip_cidr", "source_ip_cidr":
		values, err := requireNonEmptyStringValues(cond, kind)
		if err != nil {
			return err
		}
		for i, raw := range values {
			if _, err := netip.ParsePrefix(raw); err != nil {
				return fmt.Errorf("%s.values[%d] 不是有效 CIDR: %q", kind, i, raw)
			}
		}
		return nil

	case "source_mac":
		values, err := requireNonEmptyStringValues(cond, kind)
		if err != nil {
			return err
		}
		for i, raw := range values {
			if _, err := NormalizeMACAddress(raw); err != nil {
				return fmt.Errorf("source_mac.values[%d]: %w", i, err)
			}
		}
		return nil

	case "principal":
		values, err := requireNonEmptyStringValues(cond, kind)
		if err != nil {
			return err
		}
		for i, raw := range values {
			if err := ValidatePrincipalMatcher(raw); err != nil {
				return fmt.Errorf("principal.values[%d]: %w", i, err)
			}
		}
		return nil

	case "spiffe_trust_domain":
		values, err := requireNonEmptyStringValues(cond, kind)
		if err != nil {
			return err
		}
		for i, raw := range values {
			if err := ValidateSPIFFETrustDomain(raw); err != nil {
				return fmt.Errorf("spiffe_trust_domain.values[%d]: %w", i, err)
			}
		}
		return nil

	case "network":
		values, err := requireNonEmptyStringValues(cond, kind)
		if err != nil {
			return err
		}
		for i, raw := range values {
			switch strings.ToLower(raw) {
			case "tcp", "udp":
			default:
				return fmt.Errorf("network.values[%d] 仅支持 tcp 或 udp，收到 %q", i, raw)
			}
		}
		return nil

	case "process_uid":
		return validateUint32Values(cond, kind, false)

	case "asn":
		return validateUint32Values(cond, kind, true)

	case "port", "source_port":
		return validatePortValues(cond, kind)

	case "ip_version":
		return validateIPVersionCondition(cond)

	case "ip_is_private", "source_ip_is_private":
		if raw, exists := cond["value"]; exists && raw != nil {
			if _, ok := raw.(bool); !ok {
				return fmt.Errorf("%s.value 必须是布尔值", kind)
			}
		}
		return nil

	case "rule_set":
		// Node snapshots have no rule-set definitions. Subscription templates
		// have their own registry and continue to use the generic validator.
		if opts.NodePolicy {
			return errors.New("节点未定义可引用的 rule_set，请改用具体匹配条件")
		}
		tag, _ := cond["tag"].(string)
		tag = strings.TrimSpace(tag)
		if tag != "" {
			if opts.DNSDispatch && opts.CIDROnlyRuleSets[tag] {
				return fmt.Errorf("dns.dispatch 禁止引用纯 CIDR 规则集 %q", tag)
			}
			return nil
		}
		values, err := requireNonEmptyStringValues(cond, kind)
		if err != nil {
			return errors.New("rule_set 条件必须提供 tag 或非空 values")
		}
		if opts.DNSDispatch {
			for _, item := range values {
				if opts.CIDROnlyRuleSets[item] {
					return fmt.Errorf("dns.dispatch 禁止引用纯 CIDR 规则集 %q", item)
				}
			}
		}
		return nil

	default:
		return fmt.Errorf("不支持的路由条件类型 %q", kind)
	}
}

func requireNonEmptyStringValues(cond map[string]any, kind string) ([]string, error) {
	raw, exists := cond["values"]
	if !exists || raw == nil {
		return nil, fmt.Errorf("%s 条件必须包含非空 values 数组", kind)
	}
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return nil, fmt.Errorf("%s.values 必须是非空数组", kind)
	}
	values := make([]string, 0, len(list))
	for i, item := range list {
		str, ok := item.(string)
		if !ok || strings.TrimSpace(str) == "" {
			return nil, fmt.Errorf("%s.values[%d] 必须是非空字符串", kind, i)
		}
		values = append(values, strings.TrimSpace(str))
	}
	return values, nil
}

func validateUint32Values(cond map[string]any, kind string, positiveOnly bool) error {
	raw, exists := cond["values"]
	if !exists || raw == nil {
		return fmt.Errorf("%s 条件必须包含非空 values 数组", kind)
	}
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return fmt.Errorf("%s.values 必须是非空数组", kind)
	}
	for i, item := range list {
		val, ok := nonNegativeUint64(item)
		if !ok || val > math.MaxUint32 {
			return fmt.Errorf("%s.values[%d] 必须是有效的 32 位无符号整数", kind, i)
		}
		if positiveOnly && val == 0 {
			return fmt.Errorf("%s.values[%d] 必须大于 0", kind, i)
		}
	}
	return nil
}

func validatePortValues(cond map[string]any, kind string) error {
	raw, exists := cond["values"]
	if !exists || raw == nil {
		return fmt.Errorf("%s 条件必须包含非空 values 数组", kind)
	}
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return fmt.Errorf("%s.values 必须是非空数组", kind)
	}
	for i, item := range list {
		if val, ok := nonNegativeUint64(item); ok {
			if val < 1 || val > 65535 {
				return fmt.Errorf("%s.values[%d] 端口必须在 1-65535 之间", kind, i)
			}
			continue
		}
		if str, ok := item.(string); ok {
			str = strings.TrimSpace(str)
			start, end, found := strings.Cut(str, "-")
			if !found {
				end = start
			}
			a, e1 := strconv.ParseUint(strings.TrimSpace(start), 10, 16)
			b, e2 := strconv.ParseUint(strings.TrimSpace(end), 10, 16)
			if e1 != nil || e2 != nil || a == 0 || a > b {
				return fmt.Errorf("%s.values[%d] 端口范围无效", kind, i)
			}
			continue
		}
		return fmt.Errorf("%s.values[%d] 必须是端口号或端口范围", kind, i)
	}
	return nil
}

func validateIPVersionCondition(cond map[string]any) error {
	checkVersion := func(raw any) error {
		v, ok := nonNegativeUint64(raw)
		if !ok || (v != 4 && v != 6) {
			return errors.New("ip_version 仅支持 4 或 6")
		}
		return nil
	}
	if raw, exists := cond["value"]; exists && raw != nil {
		return checkVersion(raw)
	}
	if raw, exists := cond["version"]; exists && raw != nil {
		return checkVersion(raw)
	}
	if raw, exists := cond["values"]; exists && raw != nil {
		list, ok := raw.([]any)
		if !ok || len(list) == 0 {
			return errors.New("ip_version.values 必须是非空数组")
		}
		for _, item := range list {
			if err := checkVersion(item); err != nil {
				return err
			}
		}
		return nil
	}
	return errors.New("ip_version 条件必须指定 value（4 或 6）")
}

func nonNegativeUint64(raw any) (uint64, bool) {
	switch v := raw.(type) {
	case float64:
		if v < 0 || v != math.Trunc(v) || v > float64(math.MaxUint64) {
			return 0, false
		}
		return uint64(v), true
	case json.Number:
		i, err := v.Int64()
		if err != nil || i < 0 {
			return 0, false
		}
		return uint64(i), true
	case int:
		if v < 0 {
			return 0, false
		}
		return uint64(v), true
	case int64:
		if v < 0 {
			return 0, false
		}
		return uint64(v), true
	case uint64:
		return v, true
	case uint32:
		return uint64(v), true
	default:
		return 0, false
	}
}
