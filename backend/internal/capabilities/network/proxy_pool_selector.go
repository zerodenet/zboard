package network

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

const (
	ProxyPoolSelectorModeDefault = "default"
	ProxyPoolSelectorModeTarget  = "target"
	ProxyPoolSelectorModeFilter  = "filter"

	ProxyPoolGroupTypeURLTest  = "url_test"
	ProxyPoolGroupTypeFallback = "fallback"
	ProxyPoolGroupTypeSelect   = "selector"

	ProxyPoolDefaultProbeURL        = "http://www.gstatic.com/generate_204"
	ProxyPoolDefaultIntervalSeconds = 300
	ProxyPoolDefaultToleranceMS     = 100
)

// ProxyPoolSelector selects how an L7 protocol endpoint or L4 forwarding entry
// routes through a shared upstream proxy pool: pool default, one explicit
// outbound/group tag, or a dynamically filtered outbound group.
type ProxyPoolSelector struct {
	Mode            string   `json:"mode"`
	Target          string   `json:"target,omitempty"`
	IncludePatterns []string `json:"include_patterns,omitempty"`
	ExcludePatterns []string `json:"exclude_patterns,omitempty"`
	Protocols       []string `json:"protocols,omitempty"`
	GroupType       string   `json:"group_type,omitempty"`
	ProbeURL        string   `json:"probe_url,omitempty"`
	IntervalSeconds int      `json:"interval_seconds,omitempty"`
	ToleranceMS     int      `json:"tolerance_ms,omitempty"`
}

type ProxyPoolMemberNode struct {
	Tag         string `json:"tag"`
	Protocol    string `json:"protocol"`
	SupportsUDP bool   `json:"supports_udp"`
}

type ProxyPoolMemberGroup struct {
	Tag         string `json:"tag"`
	Type        string `json:"type"`
	MemberCount int    `json:"member_count"`
}

type ProxyPoolMemberCatalog struct {
	PoolID        uint                   `json:"pool_id"`
	PoolName      string                 `json:"pool_name"`
	DefaultTarget string                 `json:"default_target"`
	Outbounds     []ProxyPoolMemberNode  `json:"outbounds"`
	Groups        []ProxyPoolMemberGroup `json:"groups"`
}

func NormalizeProxyPoolSelectorJSON(raw string) (*ProxyPoolSelector, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return nil, "", nil
	}
	var input ProxyPoolSelector
	if err := json.Unmarshal([]byte(trimmed), &input); err != nil {
		return nil, "", fmt.Errorf("代理池选路规则格式无效")
	}
	normalized, err := NormalizeProxyPoolSelector(input)
	if err != nil {
		return nil, "", err
	}
	if normalized == nil {
		return nil, "", nil
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return nil, "", err
	}
	return normalized, string(encoded), nil
}

func NormalizeProxyPoolSelector(input ProxyPoolSelector) (*ProxyPoolSelector, error) {
	mode := strings.ToLower(strings.TrimSpace(input.Mode))
	if mode == "" || mode == ProxyPoolSelectorModeDefault {
		return nil, nil
	}
	switch mode {
	case ProxyPoolSelectorModeTarget:
		target := strings.TrimSpace(input.Target)
		if target == "" || len(target) > 255 {
			return nil, fmt.Errorf("请选择代理池内的目标节点或策略组")
		}
		return &ProxyPoolSelector{Mode: ProxyPoolSelectorModeTarget, Target: target}, nil
	case ProxyPoolSelectorModeFilter:
		include, err := normalizeSelectorPatterns(input.IncludePatterns, "包含规则")
		if err != nil {
			return nil, err
		}
		exclude, err := normalizeSelectorPatterns(input.ExcludePatterns, "排除规则")
		if err != nil {
			return nil, err
		}
		protocols := normalizeSelectorProtocols(input.Protocols)
		if len(include) == 0 && len(exclude) == 0 && len(protocols) == 0 {
			return nil, fmt.Errorf("规则过滤至少需要填写包含规则、排除规则或协议类型中的一项")
		}
		groupType := normalizeSelectorGroupType(input.GroupType)
		if groupType == "" {
			return nil, fmt.Errorf("过滤子组策略仅支持 url_test、fallback 或 selector")
		}
		probeURL := strings.TrimSpace(input.ProbeURL)
		if probeURL != "" {
			parsed, parseErr := url.Parse(probeURL)
			if parseErr != nil || !strings.EqualFold(parsed.Scheme, "http") || parsed.Host == "" {
				return nil, fmt.Errorf("测速地址仅支持 http:// URL")
			}
		}
		interval := input.IntervalSeconds
		if interval < 0 || interval > 86400 {
			return nil, fmt.Errorf("测速间隔必须在 1–86400 秒之间")
		}
		if groupType != ProxyPoolGroupTypeSelect && interval == 0 {
			interval = ProxyPoolDefaultIntervalSeconds
		}
		tolerance := input.ToleranceMS
		if tolerance < 0 || tolerance > 10000 {
			return nil, fmt.Errorf("测速容差必须在 0–10000 毫秒之间")
		}
		if groupType == ProxyPoolGroupTypeURLTest && tolerance == 0 {
			tolerance = ProxyPoolDefaultToleranceMS
		}
		out := &ProxyPoolSelector{
			Mode:            ProxyPoolSelectorModeFilter,
			IncludePatterns: include,
			ExcludePatterns: exclude,
			Protocols:       protocols,
			GroupType:       groupType,
		}
		if groupType != ProxyPoolGroupTypeSelect {
			if probeURL != "" {
				out.ProbeURL = probeURL
			}
			out.IntervalSeconds = interval
			if groupType == ProxyPoolGroupTypeURLTest {
				out.ToleranceMS = tolerance
			}
		}
		return out, nil
	default:
		return nil, fmt.Errorf("代理池选路模式仅支持 default、target 或 filter")
	}
}

func normalizeSelectorPatterns(raw []string, label string) ([]string, error) {
	if len(raw) > 20 {
		return nil, fmt.Errorf("%s最多支持 20 条", label)
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		value := strings.TrimSpace(item)
		if value == "" {
			continue
		}
		if len(value) > 128 {
			return nil, fmt.Errorf("%s单条长度不能超过 128 字节", label)
		}
		if _, err := compileSelectorPattern(value); err != nil {
			return nil, fmt.Errorf("%s“%s”语法无效", label, value)
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out, nil
}

func normalizeSelectorProtocols(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		value := strings.ToLower(strings.TrimSpace(item))
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	slices.Sort(out)
	return out
}

func normalizeSelectorGroupType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "url_test", "urltest", "url-test":
		return ProxyPoolGroupTypeURLTest
	case "fallback":
		return ProxyPoolGroupTypeFallback
	case "selector", "select":
		return ProxyPoolGroupTypeSelect
	default:
		return ""
	}
}

func compileSelectorPattern(pattern string) (*regexp.Regexp, error) {
	return regexp.Compile("(?i)" + pattern)
}

// MatchProxyPoolFilter evaluates a normalized filter selector against a pool's
// outbound members and returns matching outbound tags in original order.
func MatchProxyPoolFilter(nodes []ProxyPoolMemberNode, selector ProxyPoolSelector, requireUDP bool) ([]string, error) {
	includes := make([]*regexp.Regexp, 0, len(selector.IncludePatterns))
	for _, p := range selector.IncludePatterns {
		re, err := compileSelectorPattern(p)
		if err != nil {
			return nil, fmt.Errorf("包含规则“%s”语法无效", p)
		}
		includes = append(includes, re)
	}
	excludes := make([]*regexp.Regexp, 0, len(selector.ExcludePatterns))
	for _, p := range selector.ExcludePatterns {
		re, err := compileSelectorPattern(p)
		if err != nil {
			return nil, fmt.Errorf("排除规则“%s”语法无效", p)
		}
		excludes = append(excludes, re)
	}
	protoSet := make(map[string]bool, len(selector.Protocols))
	for _, proto := range selector.Protocols {
		protoSet[strings.ToLower(strings.TrimSpace(proto))] = true
	}
	matched := make([]string, 0, len(nodes))
	for _, node := range nodes {
		if requireUDP && !node.SupportsUDP {
			continue
		}
		if len(protoSet) > 0 && !protoSet[strings.ToLower(strings.TrimSpace(node.Protocol))] {
			continue
		}
		if len(includes) > 0 {
			ok := false
			for _, re := range includes {
				if re.MatchString(node.Tag) {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
		}
		excluded := false
		for _, re := range excludes {
			if re.MatchString(node.Tag) {
				excluded = true
				break
			}
		}
		if excluded {
			continue
		}
		matched = append(matched, node.Tag)
	}
	return matched, nil
}
