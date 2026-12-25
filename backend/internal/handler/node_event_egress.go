package handler

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	networkcap "github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func (h *handlers) loadEventPool(ctx context.Context, actor, nodeID uint, cfg zeroadapter.NodeZeroConfig, snap *networkcap.RuntimeConfigurationSnapshot) error {
	id := cfg.EventPoolID()
	if id == 0 {
		return nil
	}
	unavailable := errors.New("事件上报代理池失效、未绑定或无权访问，请重新选择")
	rows, err := h.services.ProxyPoolQueries.List(ctx, actor, nodeID)
	if err != nil {
		return unavailable
	}
	for _, row := range rows {
		if row.ID != id {
			continue
		}
		rec, err := h.services.ProxyPoolQueries.Get(ctx, actor, id)
		if err != nil {
			return unavailable
		}
		snap.EventProxyPool = &networkcap.RuntimeConfigurationProxyPool{ID: id, NodeID: rec.NodeID, Name: rec.Name, Config: rec.ConfigCiphertext}
		if cfg.EventEgress.Policy() == zeroadapter.FollowControl {
			snap.ControlLinkProxyPool = snap.EventProxyPool
		}
		return nil
	}
	return unavailable
}

func (h *handlers) validateEventRuntime(parent context.Context, node model.Node, doc []byte) error {
	if zeroadapter.EventTarget(doc) == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	if session := h.controlLinkHub().Get(node.ID); session != nil && session.conn != nil {
		return zeroadapter.ValidateEventEgress(ctx, session.Client(), doc)
	}
	unknown := errors.New("未能核实事件上报代理能力，请恢复反向控制或已验证的 SSH 后重试")
	if node.SSHVerifiedAt == nil || node.SSHHostKeyFingerprint == "" || h.validateNodeSSH(node) != nil {
		return unknown
	}
	session, err := (zeroKernelRemoteDialer{h: h, node: node}).Dial(ctx)
	if err != nil {
		return unknown
	}
	defer session.Close()
	opener, ok := session.(zeroadapter.ControlSocketOpener)
	if !ok {
		return unknown
	}
	conn, err := opener.OpenControlSocket(ctx, zeroControlSocket)
	if err != nil {
		return unknown
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	return zeroadapter.ValidateEventEgress(ctx, zeroadapter.NewControlClient(conn), doc)
}

func describeEventEgress(cfg zeroadapter.NodeZeroConfig, pools map[uint]routePolicyProxyPoolOption) string {
	e := cfg.EventEgress
	prefix := ""
	if e.Policy() == zeroadapter.FollowControl {
		prefix = "跟随管理连接 · "
		if cfg.ControlLink.EffectiveDetourPolicy() == zeroadapter.ControlLinkDetourPolicyDirect {
			return prefix + "直连（未配置控制代理）"
		}
		if cfg.EventPoolID() == 0 {
			return prefix + zeroadapter.SafeEventTag(cfg.ControlLink.Detour)
		}
	}
	if id := cfg.EventPoolID(); id != 0 {
		p, ok := pools[id]
		if !ok {
			return prefix + fmt.Sprintf("代理池 #%d 不可用", id)
		}
		selector := e.Selector
		if e.Mode == zeroadapter.FollowControl {
			selector = cfg.ControlLink.DetourProxyPoolSelector
		}
		return prefix + formatPoolBindingLabel(p.Name, selector, p.DefaultTarget)
	}
	return "直连"
}

// Preserve the last sampling time across disconnects, never reuse old values as live.
func (hub *zeroControlLinkHub) eventDelivery(parent context.Context, id uint) zeroadapter.EventDelivery {
	session := hub.Get(id)
	reason := "控制连接不可用"
	if session != nil && session.conn != nil && parent.Err() == nil {
		ctx, cancel := context.WithTimeout(parent, 1500*time.Millisecond)
		defer cancel()
		d, err := session.Client().EventDelivery(ctx)
		if err == nil && d.SampledAt != nil && hub.Get(id) == session {
			hub.mu.Lock()
			if hub.eventSamples == nil {
				hub.eventSamples = make(map[uint]time.Time)
			}
			if d.SampledAt.After(hub.eventSamples[id]) {
				hub.eventSamples[id] = *d.SampledAt
			}
			hub.mu.Unlock()
			if age := time.Since(*d.SampledAt); age >= -5*time.Second && age <= 2*time.Minute {
				return d
			}
			reason = "投递采样已过期或时钟偏差过大"
		} else {
			reason = "未取得有效的内核投递状态"
		}
	}
	hub.mu.RLock()
	at := hub.eventSamples[id]
	hub.mu.RUnlock()
	d := zeroadapter.EventDelivery{Unknown: true, Reason: reason, Suggestion: "检查控制连接、内核版本和节点时间后刷新"}
	if !at.IsZero() {
		d.SampledAt = &at
	}
	return d
}

func (hub *zeroControlLinkHub) sampleEventDeliveries(parent context.Context, items []nodeListItem) {
	ctx, cancel := context.WithTimeout(parent, 1800*time.Millisecond)
	defer cancel()
	slots := make(chan struct{}, 12)
	var wg sync.WaitGroup
	for i := range items {
		row := &items[i]
		if !row.ControlLinkOnline || ctx.Err() != nil {
			row.EventDelivery = hub.eventDelivery(ctx, row.ID)
			continue
		}
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			row.EventDelivery = hub.eventDelivery(ctx, row.ID)
		}()
	}
	wg.Wait()
}

func (h *handlers) testEventEgress(parent context.Context, actor uint, node model.Node, req managementConnectionTestReq) ([]managementConnectionTestStep, bool) {
	fail := func(detail string) ([]managementConnectionTestStep, bool) {
		return []managementConnectionTestStep{{Key: "event_probe", Label: "节点上报探测", Status: "error", Detail: detail}}, false
	}
	merged, err := mergeNodeZeroConfig(node.Config, req.ControlLink, nil, req.ControlLink != nil, false, req.EventEgress)
	if err != nil {
		return fail("无法解析节点配置")
	}
	cfg, err := zeroadapter.ParseAndValidateNodeZeroConfig(merged)
	if err != nil {
		return fail("请先修正上报出口及控制连接配置")
	}
	var doc []byte
	if issues := h.evaluateNodePolicyConfigIssues(parent, actor, node, merged, cfg, &doc); len(issues) > 0 {
		return fail(issues[0].Message)
	}
	if node.SSHVerifiedAt == nil || node.SSHHostKeyFingerprint == "" || h.validateNodeSSH(node) != nil {
		return fail("请先验证 SSH，探测需要在节点临时启动独立 Zero 实例，不会修改运行配置")
	}
	key, err := h.nodeConnectorCredential(node)
	if err != nil || key.IsNew {
		return fail("请先激活节点上报凭据")
	}
	probe, tls, err := zeroadapter.EventProbeDocument(doc, key.Raw)
	if err != nil {
		return fail("请检查面板地址和上报配置")
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	result, err := zeroadapter.RunEventProbe(ctx, zeroKernelRemoteDialer{h: h, node: node}, probe)
	if err != nil {
		return fail(err.Error())
	}
	path := defaultString(result.Path, "未知")
	if result.Fallback != nil && *result.Fallback {
		path += "（代理建连失败，已回退直连）"
	}
	steps := []managementConnectionTestStep{{Key: "path", Label: "探测实际出口", Status: "ok", Detail: path}}
	if result.Path == "" || result.Fallback != nil && *result.Fallback {
		steps[0].Status = "warning"
	}
	reached := true
	for i, key := range []string{"connect", "tls", "application"} {
		step := managementConnectionTestStep{Key: key, Label: []string{"建立连接", "TLS 握手", "事件接口认证 POST"}[i], Status: "ok", Detail: "通过"}
		switch {
		case !reached:
			step.Status = "skipped"
			step.Detail = "上一步未确认"
		case key == "tls" && !tls:
			step.Status = "skipped"
			step.Detail = "面板使用 HTTP，未进行 TLS 握手"
		case key == "tls" && result.Stage == "unknown":
			step.Status = "warning"
			step.Detail = "无法确认 TLS 握手结果"
		case result.Stage == key || result.Stage == "unknown" && key == "application":
			step.Status = "error"
			step.Detail = result.Reason
			reached = false
		case key == "application":
			step.Detail = "接收端返回成功，未进入计量和正式队列。请另行核对真实事件确认。"
		}
		steps = append(steps, step)
	}
	return steps, result.Success && result.Path != "" && steps[0].Status == "ok"
}
