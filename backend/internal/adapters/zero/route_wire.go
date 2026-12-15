package zero

import (
	"fmt"
	"net/netip"
	"strings"
)

// NodeDNSServer describes the backends managed by the node editor. Never
// substitute a public resolver for an unresolved operator-supplied tag.
type NodeDNSServer struct {
	Type string  `json:"type"`
	Host string  `json:"host,omitempty"`
	Port *uint16 `json:"port,omitempty"`
}

func (p NodeRoutePolicy) validateDNS() error {
	if len(p.DNSServers) == 0 && p.DNSDefaultServer == "" && len(p.DNSDispatch) == 0 {
		return nil
	}
	if _, ok := p.DNSServers[p.DNSDefaultServer]; !ok {
		return fmt.Errorf("请在 dns_servers 中配置默认服务器 dns_default_server %q", p.DNSDefaultServer)
	}
	for tag, server := range p.DNSServers {
		if tag == "" || tag != strings.TrimSpace(tag) {
			return fmt.Errorf("无效 DNS 服务器名 %q", tag)
		}
		switch server.Type {
		case "system":
			if server.Host != "" || server.Port != nil {
				return fmt.Errorf("系统 DNS %q 不接受地址或端口", tag)
			}
		case "udp":
			addr, err := netip.ParseAddr(server.Host)
			if err != nil || addr.Zone() != "" || (server.Port != nil && *server.Port == 0) {
				return fmt.Errorf("UDP DNS %q 必须使用 IP 和有效端口", tag)
			}
		default:
			return fmt.Errorf("DNS 服务器 %q 仅支持 system 或 udp", tag)
		}
	}
	for i, item := range p.DNSDispatch {
		if _, ok := p.DNSServers[item.Server]; !ok {
			return fmt.Errorf("dns_dispatch[%d] 引用未定义的 DNS 服务器 %q", i, item.Server)
		}
	}
	return nil
}

// Compile validated panel conditions without changing saved editor data.
func runtimeCondition(c map[string]any) map[string]any {
	kind := strings.TrimSpace(c["type"].(string))
	switch kind {
	case "all", "any":
		children := c["conditions"].([]any)
		items := make([]any, 0, len(children))
		for _, child := range children {
			items = append(items, runtimeCondition(child.(map[string]any)))
		}
		if kind == "all" {
			kind = "and"
		} else {
			kind = "or"
		}
		return map[string]any{"type": kind, "items": items}
	case "not":
		return map[string]any{"type": "not", "item": runtimeCondition(c["condition"].(map[string]any))}
	case "ip_version":
		for _, key := range []string{"value", "version"} {
			if v := c[key]; v != nil {
				return map[string]any{"type": kind, "values": []any{v}}
			}
		}
	case "ip_is_private", "source_ip_is_private":
		v, ok := c["value"].(bool)
		return map[string]any{"type": kind, "value": !ok || v}
	case "ip_cidr":
		kind = "ip"
	case "source_ip_cidr":
		kind = "source_ip"
	case "app_protocol":
		kind = "protocol"
	case "inbound":
		values, _ := requireNonEmptyStringValues(c, kind)
		return map[string]any{"type": kind, "values": values}
	}
	if kind == "ip" || kind == "source_ip" {
		values, _ := requireNonEmptyStringValues(c, kind)
		return map[string]any{"type": kind, "values": values}
	}
	return map[string]any{"type": kind, "values": c["values"]}
}

func runtimeAction(action map[string]any) map[string]any {
	kind := strings.TrimSpace(action["type"].(string))
	result := map[string]any{"type": kind}
	if kind == "route" {
		result["outbound"] = strings.TrimSpace(action["outbound"].(string))
	}
	return result
}

// Endpoint and proxy-pool tags only exist once the complete node snapshot
// has been rendered. Validate user rules against that specific generation.
func validatePolicyReferences(policy *NodeRoutePolicy, inbounds []map[string]any, config map[string]any) error {
	if policy == nil || len(policy.Rules) == 0 {
		return nil
	}
	sources, targets := map[string]struct{}{}, map[string]struct{}{}
	for _, item := range inbounds {
		if tag, ok := item["tag"].(string); ok {
			sources[tag] = struct{}{}
		}
	}
	for _, key := range []string{"outbounds", "outbound_groups"} {
		entries, _ := config[key].([]any)
		for _, entry := range entries {
			item, _ := entry.(map[string]any)
			if tag, ok := item["tag"].(string); ok {
				targets[tag] = struct{}{}
			}
		}
	}
	for i, rule := range policy.Rules {
		if err := ValidateZeroRouteCondition(rule.Condition, RouteConditionValidationOptions{NodePolicy: true, Inbounds: sources}); err != nil {
			return fmt.Errorf("route_policy.rules[%d].condition: %w", i, err)
		}
		if err := ValidateZeroRouteAction(rule.Action, targets); err != nil {
			return fmt.Errorf("route_policy.rules[%d].action: %w", i, err)
		}
	}
	return nil
}

// Matches zero_api::event_type::ALL for the supported control contract.
var knownControlEvents = map[string]bool{
	"flow.started":                        true,
	"flow.routed":                         true,
	"flow.updated":                        true,
	"flow.completed":                      true,
	"flow.snapshot":                       true,
	"principal.revoked":                   true,
	"policy.selected":                     true,
	"policy.probe.completed":              true,
	"policy.passive_relay_health.changed": true,
	"stats.reset":                         true,
	"stats.scopes_sampled":                true,
	"stats.host_interfaces_sampled":       true,
	"stats.device_load_sampled":           true,
	"dns.query.completed":                 true,
	"stats.sampled":                       true,
	"packet_route.closed":                 true,
	"endpoint.state_changed":              true,
	"endpoint.stats_sampled":              true,
	"config.changed":                      true,
	"engine.started":                      true,
	"engine.stopped":                      true,
	"engine.warning":                      true,
	"ipc.connected":                       true,
	"ipc.disconnected":                    true,
}
