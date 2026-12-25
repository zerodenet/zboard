package zero

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

const FollowControl = "follow_control"

type EventEgress struct {
	Mode           string `json:"mode"`
	PoolID         uint   `json:"pool_id,omitempty"`
	Selector       string `json:"selector,omitempty"`
	FallbackDirect bool   `json:"fallback_direct,omitempty"`
}

func (e *EventEgress) Policy() string {
	if e == nil {
		return ControlLinkDetourPolicyDirect
	}
	return e.Mode
}

func (e *EventEgress) Validate() error {
	if e == nil {
		return nil
	}
	switch e.Mode {
	case ControlLinkDetourPolicyFixedProxy:
		if e.PoolID == 0 {
			return errors.New("请为事件上报选择已绑定的代理池")
		}
		sel, canonical, err := network.NormalizeProxyPoolSelectorJSON(e.Selector)
		if err != nil || (sel != nil && sel.Mode != network.ProxyPoolSelectorModeDefault && sel.Mode != network.ProxyPoolSelectorModeTarget) {
			return errors.New("事件上报请选择池内已有出口或策略组")
		}
		if sel == nil && strings.TrimSpace(e.Selector) != "" && strings.TrimSpace(e.Selector) != "{}" {
			var input network.ProxyPoolSelector
			if json.Unmarshal([]byte(e.Selector), &input) != nil || input.Mode != "default" {
				return errors.New("事件上报出口选择器无效")
			}
		}
		e.Selector = canonical
		return nil
	case ControlLinkDetourPolicyDirect:
		if e.FallbackDirect {
			return errors.New("直连模式不能设置代理回退")
		}
	case FollowControl:
	default:
		return errors.New("事件上报出口模式无效")
	}
	if e.PoolID != 0 || e.Selector != "" {
		return errors.New("只有指定代理池模式可以设置事件上报代理池")
	}
	return nil
}

func (cfg NodeZeroConfig) EventPoolID() uint {
	switch cfg.EventEgress.Policy() {
	case ControlLinkDetourPolicyFixedProxy:
		return cfg.EventEgress.PoolID
	case FollowControl:
		if cfg.ControlLink.EffectiveDetourPolicy() == ControlLinkDetourPolicyFixedProxy && cfg.ControlLink.DetourProxyPoolID != nil {
			return *cfg.ControlLink.DetourProxyPoolID
		}
	}
	return 0
}

func (r RuntimeConfigurationRenderer) applyEventEgress(req RuntimeConfigurationRenderRequest, cfg NodeZeroConfig, config map[string]any, pools map[uint]*loadedPoolGraph, control string) error {
	e := cfg.EventEgress
	var target string
	if id := cfg.EventPoolID(); id != 0 && (req.Snapshot.EventProxyPool == nil || req.Snapshot.EventProxyPool.ID != id) {
		return errors.New("事件上报代理池失效或未绑定，请重新选择")
	}
	switch e.Policy() {
	case ControlLinkDetourPolicyDirect:
		return nil
	case FollowControl:
		if cfg.ControlLink.EffectiveDetourPolicy() == ControlLinkDetourPolicyDirect {
			return nil
		}
		if control == "" {
			return errors.New("无法解析反向控制代理，请检查设置并升级节点内核")
		}
		target = control
	case ControlLinkDetourPolicyFixedProxy:
		pool, err := r.loadOrAppendPoolGraph(config, pools, req.Snapshot.EventProxyPool)
		if err != nil {
			return errors.New("事件上报代理池无法加载，请检查出口配置")
		}
		target, err = pool.resolveSelector(config, "event-webhook", e.Selector, false)
		if err != nil {
			return errors.New("事件上报出口已失效，请重新选择池内目标")
		}
	}
	if req.ConnectorContract == "legacy.push" {
		return errors.New("事件上报代理需要升级节点内核")
	}
	if err := checkEventPath(config, target); err != nil {
		return err
	}
	api := config["api"].(map[string]any)
	for _, raw := range api["event_sinks"].([]any) {
		sink := raw.(map[string]any)
		if sink["type"] == "webhook" && sink["tag"] == "zboard" {
			sink["detour"] = target
			sink["fallback_direct"] = e.FallbackDirect
			return nil
		}
	}
	return errors.New("未找到事件上报接收端")
}

// Check every selectable member, not just the group's current default.
func checkEventPath(config map[string]any, target string) error {
	invalid := errors.New("事件上报代理路径缺失、包含直连或存在循环引用")
	graph := map[string]map[string]any{}
	for _, k := range []string{"outbounds", "outbound_groups"} {
		list, _ := config[k].([]any)
		for _, v := range list {
			m := v.(map[string]any)
			tag := stringField(m, "tag")
			if tag == "" || graph[tag] != nil {
				return invalid
			}
			graph[tag] = m
		}
	}
	state := map[string]int{}
	var visit func(string) error
	visit = func(tag string) error {
		m := graph[tag]
		if m == nil || state[tag] == 1 {
			return invalid
		}
		if state[tag] == 2 {
			return nil
		}
		state[tag] = 1
		if p, ok := m["protocol"].(map[string]any); ok {
			host := strings.Trim(strings.ToLower(stringField(p, "server")), "[]")
			ip := net.ParseIP(host)
			if host == "localhost" || ip.IsLoopback() || ip.IsUnspecified() {
				port, _ := p["port"].(float64)
				inbounds, _ := config["inbounds"].([]map[string]any)
				for _, in := range inbounds {
					listen, _ := in["listen"].(map[string]any)
					if port > 0 && listen["port"] == int(port) {
						return invalid
					}
				}
			}
			switch strings.ToLower(stringField(p, "type")) {
			case "", "direct", "block", "reject":
				return invalid
			}
		} else {
			key := "outbounds"
			if m["type"] == "relay" {
				key = "proxies"
			}
			members, _ := m[key].([]any)
			if len(members) == 0 {
				return invalid
			}
			for _, raw := range members {
				child, _ := raw.(string)
				if err := visit(child); err != nil {
					return err
				}
			}
		}
		state[tag] = 2
		return nil
	}
	return visit(target)
}

func EventTarget(doc []byte) string {
	var c struct {
		API struct {
			Sinks []struct{ Tag, Type, Detour string } `json:"event_sinks"`
		} `json:"api"`
	}
	if json.Unmarshal(doc, &c) == nil {
		for _, s := range c.API.Sinks {
			if s.Tag == "zboard" && s.Type == "webhook" {
				return s.Detour
			}
		}
	}
	return ""
}

// Require the kernel's affirmative result; a transport ACK alone is insufficient.
func ValidateEventEgress(ctx context.Context, client *ControlClient, doc []byte) error {
	var result struct {
		Accepted bool
		Result   struct{ Valid bool }
	}
	err := client.CommandResultContext(ctx, "config.validate", map[string]any{"config": json.RawMessage(doc)}, &result)
	if err != nil || !result.Accepted || !result.Result.Valid {
		var rejected *ControlCommandError
		if errors.As(err, &rejected) {
			if strings.Contains(strings.ToLower(rejected.Message), "unknown field") || rejected.Code == "unsupported" || rejected.Code == "unknown_method" {
				return errors.New("当前内核不支持事件上报代理，请升级 Zero 内核")
			}
			return errors.New("内核拒绝事件上报配置，请检查代理路径、TCP 支持和内核版本")
		}
		return errors.New("未取得内核 config.validate 有效回执，请恢复管理连接或升级内核")
	}
	return nil
}
