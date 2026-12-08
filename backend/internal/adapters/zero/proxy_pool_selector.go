package zero

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

// InspectProxyPoolMembers extracts a credential-free member catalog (outbounds
// and outbound groups) from a decrypted proxy pool JSON document.
func InspectProxyPoolMembers(poolID uint, poolName, raw string) (network.ProxyPoolMemberCatalog, error) {
	var path runtimeNetworkPath
	if err := json.Unmarshal([]byte(raw), &path); err != nil {
		return network.ProxyPoolMemberCatalog{}, errors.New("代理池配置无效")
	}
	return path.memberCatalog(poolID, poolName), nil
}

func (path runtimeNetworkPath) memberCatalog(poolID uint, poolName string) network.ProxyPoolMemberCatalog {
	outbounds := make([]network.ProxyPoolMemberNode, 0, len(path.Outbounds))
	for _, item := range path.Outbounds {
		tag, _ := item["tag"].(string)
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		protoType := ""
		supportsUDP := true
		if protocol, ok := item["protocol"].(map[string]interface{}); ok {
			protoType, _ = protocol["type"].(string)
			protoType = strings.ToLower(strings.TrimSpace(protoType))
			if protoType == "http" {
				supportsUDP = false
			}
			if protoType == "vless" && strings.EqualFold(strings.TrimSpace(stringField(protocol, "flow")), "xtls-rprx-vision") {
				supportsUDP = false
			}
		}
		if udpMap, ok := item["udp"].(map[string]interface{}); ok {
			if enabled, ok := udpMap["enabled"].(bool); ok && !enabled {
				supportsUDP = false
			}
		}
		outbounds = append(outbounds, network.ProxyPoolMemberNode{
			Tag:         tag,
			Protocol:    protoType,
			SupportsUDP: supportsUDP,
		})
	}
	groups := make([]network.ProxyPoolMemberGroup, 0, len(path.Groups))
	for _, item := range path.Groups {
		tag, _ := item["tag"].(string)
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		groupType, _ := item["type"].(string)
		groupType = strings.ToLower(strings.TrimSpace(groupType))
		memberKey := "outbounds"
		if groupType == "relay" {
			memberKey = "proxies"
		}
		members, _ := item[memberKey].([]interface{})
		groups = append(groups, network.ProxyPoolMemberGroup{
			Tag:         tag,
			Type:        groupType,
			MemberCount: len(members),
		})
	}
	return network.ProxyPoolMemberCatalog{
		PoolID:        poolID,
		PoolName:      poolName,
		DefaultTarget: strings.TrimSpace(path.Target),
		Outbounds:     outbounds,
		Groups:        groups,
	}
}

func stringField(m map[string]interface{}, key string) string {
	v, _ := m[key].(string)
	return v
}

// loadedPoolGraph caches one shared proxy pool that has already been emitted
// once into config["outbounds"] / config["outbound_groups"] under prefix
// "pool-<poolID>/", while retaining an unmutated copy of the pool graph so
// multiple L7 endpoints and L4 entries can safely apply distinct selectors.
type loadedPoolGraph struct {
	poolID        uint
	prefix        string
	defaultTarget string
	rawPath       runtimeNetworkPath
	catalog       network.ProxyPoolMemberCatalog
	validTags     map[string]bool
}

func (r RuntimeConfigurationRenderer) loadOrAppendPoolGraph(
	config map[string]interface{},
	loaded map[uint]*loadedPoolGraph,
	pool *network.RuntimeConfigurationProxyPool,
) (*loadedPoolGraph, error) {
	if pool == nil || pool.ID == 0 {
		return nil, errors.New("请选择存在的共享代理池")
	}
	if existing, ok := loaded[pool.ID]; ok {
		return existing, nil
	}
	raw, err := r.Cipher.Decrypt(pool.Config)
	if err != nil {
		return nil, errors.New("代理池配置无法解密")
	}
	var inspectPath runtimeNetworkPath
	if err := json.Unmarshal([]byte(raw), &inspectPath); err != nil {
		return nil, errors.New("代理池配置无效")
	}
	var emitPath runtimeNetworkPath
	if err := json.Unmarshal([]byte(raw), &emitPath); err != nil {
		return nil, errors.New("代理池配置无效")
	}
	prefix := fmt.Sprintf("pool-%d/", pool.ID)
	defaultTarget, err := emitPath.appendGraph(config, prefix)
	if err != nil {
		return nil, err
	}
	validTags := make(map[string]bool, len(inspectPath.Outbounds)+len(inspectPath.Groups))
	for _, list := range [][]map[string]interface{}{inspectPath.Outbounds, inspectPath.Groups} {
		for _, item := range list {
			if tag, _ := item["tag"].(string); tag != "" {
				validTags[tag] = true
			}
		}
	}
	state := &loadedPoolGraph{
		poolID:        pool.ID,
		prefix:        prefix,
		defaultTarget: defaultTarget,
		rawPath:       inspectPath,
		catalog:       inspectPath.memberCatalog(pool.ID, ""),
		validTags:     validTags,
	}
	loaded[pool.ID] = state
	return state, nil
}

// resolveSelector resolves an optional ProxyPoolSelector JSON against a loaded
// proxy pool graph. When selector is filter-based, it appends a dedicated
// dynamic outbound_group scoped under "pool-<id>/sel-<ownerTag>" to config.
func (g *loadedPoolGraph) resolveSelector(
	config map[string]interface{},
	ownerTag string,
	selectorRaw string,
	requireUDP bool,
) (string, error) {
	selector, _, err := network.NormalizeProxyPoolSelectorJSON(selectorRaw)
	if err != nil {
		return "", err
	}
	if selector == nil || selector.Mode == "" || selector.Mode == network.ProxyPoolSelectorModeDefault {
		if requireUDP {
			if err := g.rawPath.validateDatagramFrom(g.rawPath.Target); err != nil {
				return "", err
			}
		}
		return g.defaultTarget, nil
	}
	switch selector.Mode {
	case network.ProxyPoolSelectorModeTarget:
		if !g.validTags[selector.Target] {
			return "", fmt.Errorf("代理池 %d 中不存在目标节点或策略组“%s”", g.poolID, selector.Target)
		}
		if requireUDP {
			if err := g.rawPath.validateDatagramFrom(selector.Target); err != nil {
				return "", err
			}
		}
		return g.prefix + selector.Target, nil
	case network.ProxyPoolSelectorModeFilter:
		matched, err := network.MatchProxyPoolFilter(g.catalog.Outbounds, *selector, requireUDP)
		if err != nil {
			return "", err
		}
		if len(matched) == 0 {
			if requireUDP {
				return "", fmt.Errorf("代理池 %d 中没有匹配过滤规则且支持 UDP 的出口节点", g.poolID)
			}
			return "", fmt.Errorf("代理池 %d 中没有匹配过滤规则的出口节点", g.poolID)
		}
		prefixedMembers := make([]interface{}, 0, len(matched))
		for _, tag := range matched {
			prefixedMembers = append(prefixedMembers, g.prefix+tag)
		}
		groupTag := fmt.Sprintf("%ssel-%s", g.prefix, ownerTag)
		group := map[string]interface{}{
			"tag":       groupTag,
			"type":      selector.GroupType,
			"outbounds": prefixedMembers,
		}
		if selector.GroupType != network.ProxyPoolGroupTypeSelect {
			if selector.ProbeURL != "" {
				group["url"] = selector.ProbeURL
			}
			if selector.IntervalSeconds > 0 {
				group["interval_seconds"] = selector.IntervalSeconds
			}
			if selector.GroupType == network.ProxyPoolGroupTypeURLTest && selector.ToleranceMS > 0 {
				group["tolerance_ms"] = selector.ToleranceMS
			}
		}
		groups, _ := config["outbound_groups"].([]interface{})
		if groups == nil {
			groups = []interface{}{}
		}
		config["outbound_groups"] = append(groups, group)
		return groupTag, nil
	default:
		return "", fmt.Errorf("不支持的代理池选路模式 %q", selector.Mode)
	}
}
