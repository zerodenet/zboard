package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	networkcap "github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

type routePolicyInboundBinding struct {
	Tag                   string `json:"tag"`
	Kind                  string `json:"kind"` // protocol_endpoint | network_entry | port_forward
	Label                 string `json:"label"`
	Listen                string `json:"listen"`
	SystemEgressKind      string `json:"system_egress_kind"` // direct | proxy_pool | custom_egress | forward_target
	SystemEgressTarget    string `json:"system_egress_target"`
	SystemEgressLabel     string `json:"system_egress_label"`
	EditableInRoutePolicy bool   `json:"editable_in_route_policy"`
}

type routePolicyOutboundOption struct {
	Tag      string `json:"tag"`
	Label    string `json:"label"`
	Source   string `json:"source"` // proxy_pool | endpoint_egress | entry_path
	Kind     string `json:"kind"`   // outbound | group
	PoolID   uint   `json:"pool_id,omitempty"`
	PoolName string `json:"pool_name,omitempty"`
}

type routePolicyProxyPoolOption struct {
	ID            uint                              `json:"id"`
	Name          string                            `json:"name"`
	DefaultTarget string                            `json:"default_target"`
	Outbounds     []networkcap.ProxyPoolMemberNode  `json:"outbounds"`
	Groups        []networkcap.ProxyPoolMemberGroup `json:"groups"`
}

type routePolicyPublishStatus struct {
	State               string     `json:"state"` // idle | queued | applied | reconciling | failed | disabled
	Label               string     `json:"label"`
	LastPublishedAt     *time.Time `json:"last_published_at,omitempty"`
	LastError           string     `json:"last_error,omitempty"`
	AppliedConfigSHA256 string     `json:"applied_config_sha256,omitempty"`
	DesiredConfigSHA256 string     `json:"desired_config_sha256,omitempty"`
}

type routePolicyEffectiveSummary struct {
	EvidenceMode        string                       `json:"evidence_mode"` // live_control_link | config_preview
	EvidenceNote        string                       `json:"evidence_note"`
	DefaultEgressType   string                       `json:"default_egress_type"`
	DefaultEgressLabel  string                       `json:"default_egress_label"`
	RuleOrderNote       string                       `json:"rule_order_note"`
	DNSRelationNote     string                       `json:"dns_relation_note"`
	Inbounds            []routePolicyInboundBinding  `json:"inbounds"`
	AvailableOutbounds  []routePolicyOutboundOption  `json:"available_outbounds"`
	AvailableProxyPools []routePolicyProxyPoolOption `json:"available_proxy_pools"`
	PublishStatus       routePolicyPublishStatus     `json:"publish_status"`
}

type managementConnectionChannel struct {
	Channel        string     `json:"channel"` // reverse_control | event_webhook | maintenance_download
	Title          string     `json:"title"`
	Initiator      string     `json:"initiator"`
	InitiatorLabel string     `json:"initiator_label"`
	DetourSupport  string     `json:"detour_support"` // supported | unsupported | unknown | panel_managed
	DetourPolicy   string     `json:"detour_policy"`  // direct | fixed_proxy
	ConfiguredExit string     `json:"configured_exit,omitempty"`
	EffectiveExit  string     `json:"effective_exit"`
	Online         *bool      `json:"online,omitempty"`
	Phase          string     `json:"phase,omitempty"`
	LastSuccessAt  *time.Time `json:"last_success_at,omitempty"`
	LastError      string     `json:"last_error,omitempty"`
	Note           string     `json:"note"`
}

type nodeManagementConnectionsView struct {
	Channels                   []managementConnectionChannel `json:"channels"`
	ReverseControlDetourKnown  bool                          `json:"reverse_control_detour_known"`
	ReverseControlDetourReady  bool                          `json:"reverse_control_detour_ready"`
	SSHRescueAvailable         bool                          `json:"ssh_rescue_available"`
	SSHRescueSummary           string                        `json:"ssh_rescue_summary"`
	MaintenanceNotifySupported bool                          `json:"maintenance_notify_supported"`
	KernelVersion              string                        `json:"kernel_version,omitempty"`
}

type routePolicyPreviewIssue struct {
	Location   string `json:"location"`
	Field      string `json:"field"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
}

type routePolicyPreviewRule struct {
	Order     int    `json:"order"`
	Source    string `json:"source"` // custom | system | default
	Name      string `json:"name"`
	Condition string `json:"condition"`
	Action    string `json:"action"`
	Editable  bool   `json:"editable"`
}

type routePolicyPreviewImpact struct {
	AffectsBusinessRouting      bool     `json:"affects_business_routing"`
	AffectsManagementConnection bool     `json:"affects_management_connection"`
	AffectedInbounds            []string `json:"affected_inbounds"`
	SSHRescuePreserved          bool     `json:"ssh_rescue_preserved"`
}

type routePolicyPreviewResponse struct {
	Valid              bool                      `json:"valid"`
	EvidenceMode       string                    `json:"evidence_mode"`
	ValidationErrors   []routePolicyPreviewIssue `json:"validation_errors"`
	Warnings           []string                  `json:"warnings"`
	Changes            []string                  `json:"changes"`
	EffectiveRuleOrder []routePolicyPreviewRule  `json:"effective_rule_order"`
	ImpactScope        routePolicyPreviewImpact  `json:"impact_scope"`
}

func (h *handlers) buildNodePolicyAndManagementView(
	ctx context.Context,
	actorID uint,
	node model.Node,
	cfg zeroadapter.NodeZeroConfig,
) (routePolicyEffectiveSummary, nodeManagementConnectionsView) {
	now := time.Now().UTC()
	linkStatus := h.controlLinkHub().Status(node.ID)

	summary := routePolicyEffectiveSummary{
		DefaultEgressType:   "direct",
		DefaultEgressLabel:  "直连（未命中任何规则时按节点默认网络直接出站）",
		RuleOrderNote:       "匹配顺序：① 自定义业务规则（自上而下优先，可编辑） → ② 协议与转发入口的默认绑定（系统生成，只读） → ③ 默认出口（直连）。",
		DNSRelationNote:     "业务分流中的域名匹配基于连接目标域名或嗅探 SNI；未单独配置 DNS 服务器时沿用系统解析器，配置 DNS 分流后可为指定域名切换解析服务器。",
		Inbounds:            []routePolicyInboundBinding{},
		AvailableOutbounds:  []routePolicyOutboundOption{},
		AvailableProxyPools: []routePolicyProxyPoolOption{},
	}
	if linkStatus.Online {
		summary.EvidenceMode = "live_control_link"
		summary.EvidenceNote = "节点反向控制在线，以下结合当前已保存配置与在线运行状态展示。"
	} else {
		summary.EvidenceMode = "config_preview"
		summary.EvidenceNote = "当前拿不到节点在线运行证据，以下为基于面板配置的生效预览。"
	}

	// Publish status from kernel state / node status.
	summary.PublishStatus = buildNodePublishStatus(node)

	// Load accessible proxy pools for this node.
	poolCatalogByID := map[uint]routePolicyProxyPoolOption{}
	seenOutboundTags := map[string]bool{}
	if h.services != nil && actorID > 0 {
		if pools, err := h.services.ProxyPoolQueries.List(ctx, actorID, node.ID); err == nil {
			for _, rec := range pools {
				poolRow, getErr := h.services.ProxyPoolQueries.Get(ctx, actorID, rec.ID)
				if getErr != nil {
					continue
				}
				rawCfg, decErr := h.credentialCipher.Decrypt(proxyPoolQueryModel(poolRow).Config)
				if decErr != nil {
					continue
				}
				catalog, inspErr := zeroadapter.InspectProxyPoolMembers(rec.ID, rec.Name, rawCfg)
				if inspErr != nil {
					continue
				}
				opt := routePolicyProxyPoolOption{
					ID:            rec.ID,
					Name:          rec.Name,
					DefaultTarget: catalog.DefaultTarget,
					Outbounds:     catalog.Outbounds,
					Groups:        catalog.Groups,
				}
				summary.AvailableProxyPools = append(summary.AvailableProxyPools, opt)
				poolCatalogByID[rec.ID] = opt
			}
		}
	}

	// Load runtime snapshot to show real active inbounds and system bindings.
	if h.services != nil {
		if snap, err := h.services.RuntimeConfigurationSource().Load(ctx, node.ID, now, h.runtimeCredentialProtocols()); err == nil {
			for _, ep := range snap.Endpoints {
				tag := fmt.Sprintf("endpoint-%d", ep.ID)
				binding := routePolicyInboundBinding{
					Tag:                   tag,
					Kind:                  "protocol_endpoint",
					Label:                 fmt.Sprintf("%s 协议服务 #%d", strings.ToUpper(ep.Protocol), ep.ID),
					Listen:                fmt.Sprintf("%s:%d", defaultString(ep.ListenAddress, "0.0.0.0"), ep.Port),
					SystemEgressKind:      "direct",
					SystemEgressTarget:    "direct",
					SystemEgressLabel:     "直连（跟随默认出口）",
					EditableInRoutePolicy: false,
				}
				if ep.EgressProxyPoolID != nil && *ep.EgressProxyPoolID > 0 {
					poolName := fmt.Sprintf("代理池 #%d", *ep.EgressProxyPoolID)
					defaultTarget := ""
					if ep.EgressProxyPool != nil && strings.TrimSpace(ep.EgressProxyPool.Name) != "" {
						poolName = ep.EgressProxyPool.Name
					} else if p, ok := poolCatalogByID[*ep.EgressProxyPoolID]; ok {
						poolName = p.Name
						defaultTarget = p.DefaultTarget
					}
					targetTag := fmt.Sprintf("pool-%d/%s", *ep.EgressProxyPoolID, defaultString(defaultTarget, "default"))
					binding.SystemEgressKind = "proxy_pool"
					binding.SystemEgressTarget = targetTag
					binding.SystemEgressLabel = formatPoolBindingLabel(poolName, ep.EgressPoolSelector, defaultTarget)
					appendPoolOutboundOptions(&summary.AvailableOutbounds, seenOutboundTags, *ep.EgressProxyPoolID, poolName, poolCatalogByID[*ep.EgressProxyPoolID])
				} else if strings.TrimSpace(ep.EgressConfig) != "" {
					egressTag := fmt.Sprintf("endpoint-%d-egress", ep.ID)
					binding.SystemEgressKind = "custom_egress"
					binding.SystemEgressTarget = egressTag
					binding.SystemEgressLabel = fmt.Sprintf("独立代理出口（%s）", egressTag)
					if !seenOutboundTags[egressTag] {
						seenOutboundTags[egressTag] = true
						summary.AvailableOutbounds = append(summary.AvailableOutbounds, routePolicyOutboundOption{
							Tag:    egressTag,
							Label:  fmt.Sprintf("%s 独立代理出口（%s）", strings.ToUpper(ep.Protocol), egressTag),
							Source: "endpoint_egress",
							Kind:   "outbound",
						})
					}
				}
				summary.Inbounds = append(summary.Inbounds, binding)
			}

			for _, entry := range snap.NetworkEntries {
				if !entry.Landing.EndpointExists || !entry.Landing.NodeExists || !entry.Landing.Active || !entry.Landing.NodeEnabled || networkcap.NodeManagementClosed(entry.Landing.NodeLifecycleStatus) {
					continue
				}
				tag := fmt.Sprintf("entry-%d", entry.ID)
				binding := routePolicyInboundBinding{
					Tag:                   tag,
					Kind:                  "network_entry",
					Label:                 fmt.Sprintf("转发入口 #%d（%s）", entry.ID, strings.ToUpper(defaultString(entry.Network, "tcp+udp"))),
					Listen:                fmt.Sprintf("%s:%d", defaultString(entry.ListenAddress, "0.0.0.0"), entry.Port),
					SystemEgressKind:      "direct",
					SystemEgressTarget:    "direct",
					SystemEgressLabel:     fmt.Sprintf("直连落地 %s:%d", entry.Landing.Address, firstNonZero(entry.Landing.PublicPort, entry.Landing.Port)),
					EditableInRoutePolicy: false,
				}
				if entry.ProxyPoolID != nil && *entry.ProxyPoolID > 0 {
					poolName := fmt.Sprintf("代理池 #%d", *entry.ProxyPoolID)
					defaultTarget := ""
					if entry.ProxyPool != nil && strings.TrimSpace(entry.ProxyPool.Name) != "" {
						poolName = entry.ProxyPool.Name
					} else if p, ok := poolCatalogByID[*entry.ProxyPoolID]; ok {
						poolName = p.Name
						defaultTarget = p.DefaultTarget
					}
					targetTag := fmt.Sprintf("pool-%d/%s", *entry.ProxyPoolID, defaultString(defaultTarget, "default"))
					binding.SystemEgressKind = "proxy_pool"
					binding.SystemEgressTarget = targetTag
					binding.SystemEgressLabel = formatPoolBindingLabel(poolName, entry.ProxyPoolSelector, defaultTarget)
					appendPoolOutboundOptions(&summary.AvailableOutbounds, seenOutboundTags, *entry.ProxyPoolID, poolName, poolCatalogByID[*entry.ProxyPoolID])
				} else if strings.TrimSpace(entry.PathConfig) != "" {
					binding.SystemEgressKind = "custom_egress"
					binding.SystemEgressTarget = tag + "/..."
					binding.SystemEgressLabel = "自定义转发代理链"
				}
				summary.Inbounds = append(summary.Inbounds, binding)
			}

			for _, pf := range snap.PortForwards {
				tag := networkcap.PortForwardTag(pf.ID)
				summary.Inbounds = append(summary.Inbounds, routePolicyInboundBinding{
					Tag:                   tag,
					Kind:                  "port_forward",
					Label:                 fmt.Sprintf("端口转发 #%d", pf.ID),
					Listen:                fmt.Sprintf("%s:%d", defaultString(pf.ListenAddress, "0.0.0.0"), pf.Port),
					SystemEgressKind:      "forward_target",
					SystemEgressTarget:    fmt.Sprintf("%s:%d", pf.TargetAddress, pf.TargetPort),
					SystemEgressLabel:     fmt.Sprintf("直连转发至 %s:%d", pf.TargetAddress, pf.TargetPort),
					EditableInRoutePolicy: false,
				})
			}
		}
	}

	// Build management connections view (#84).
	mgmt := h.buildManagementConnectionsView(node, cfg, linkStatus, poolCatalogByID)
	return summary, mgmt
}

func (h *handlers) buildManagementConnectionsView(
	node model.Node,
	cfg zeroadapter.NodeZeroConfig,
	linkStatus zeroControlLinkStatus,
	poolCatalogByID map[uint]routePolicyProxyPoolOption,
) nodeManagementConnectionsView {
	detourSupported, detourKnown := false, false
	binarySHA := ""
	kernelVersion := linkStatus.Version
	if node.KernelState != nil {
		binarySHA = node.KernelState.InstalledSHA256
		if kernelVersion == "" {
			kernelVersion = node.KernelState.InstalledVersion
		}
	}
	if binarySHA != "" {
		detourSupported, detourKnown = h.controlLinkHub().DetourCapability(node.ID, binarySHA)
	}

	cl := cfg.ControlLink
	detourPolicy := cl.EffectiveDetourPolicy()
	configuredExit := ""
	effectiveExit := "直连（未经过业务代理）"
	if detourPolicy == zeroadapter.ControlLinkDetourPolicyFixedProxy && cl != nil {
		if cl.DetourProxyPoolID != nil && *cl.DetourProxyPoolID > 0 {
			poolName := fmt.Sprintf("代理池 #%d", *cl.DetourProxyPoolID)
			defaultTarget := ""
			if p, ok := poolCatalogByID[*cl.DetourProxyPoolID]; ok {
				poolName = p.Name
				defaultTarget = p.DefaultTarget
			}
			configuredExit = formatPoolBindingLabel(poolName, cl.DetourProxyPoolSelector, defaultTarget)
		} else if strings.TrimSpace(cl.Detour) != "" {
			configuredExit = strings.TrimSpace(cl.Detour)
		}
		if detourKnown && !detourSupported {
			effectiveExit = "直连（当前节点 Zero 内核版本暂不支持管理连接代理，已按旧版兼容方式直连）"
		} else {
			effectiveExit = fmt.Sprintf("固定代理 · %s（失败时不静默直连）", defaultString(configuredExit, "未指定"))
		}
	}

	detourSupportState := "unknown"
	if detourKnown {
		if detourSupported {
			detourSupportState = "supported"
		} else {
			detourSupportState = "unsupported"
		}
	}

	reverseOnline := linkStatus.Online
	var reverseLastSuccess *time.Time
	reversePhase := ""
	reverseLastErr := ""
	if linkStatus.HealthUpdatedAt != nil {
		reverseLastSuccess = linkStatus.HealthUpdatedAt
	} else if linkStatus.ConnectedAt != nil {
		reverseLastSuccess = linkStatus.ConnectedAt
	}
	if linkStatus.ControlLink != nil {
		reversePhase = linkStatus.ControlLink.Phase
		reverseLastErr = zeroadapter.SanitizeDiagnosticError(linkStatus.ControlLink.LastError)
	}
	reverseNote := "由节点 Zero 内核主动拨号连接面板（api.control.connect）。支持单独指定代理池或策略组，不会改动用户业务分流，也不接管宿主机流量。"
	if detourKnown && !detourSupported {
		reverseNote = "当前节点运行的 Zero 内核暂不支持 api.control.connect.detour，已保持旧版直连行为；升级内核后即可启用代理出口。"
	}

	webhookOnline := node.ConnectorLastSeenAt != nil && time.Since(*node.ConnectorLastSeenAt) <= nodeOnlineWindow
	sshReady := node.SSHVerifiedAt != nil && strings.TrimSpace(node.SSHHostKeyFingerprint) != ""
	sshSummary := "未配置或尚未验证 SSH 主机指纹"
	if sshReady {
		sshSummary = fmt.Sprintf("独立 SSH/SCP 救援通道已验证（%s:%d），修改业务路由或代理池不会影响 SSH 连接", node.SSHHost, firstNonZero(node.SSHPort, 22))
	} else if strings.TrimSpace(node.SSHHost) != "" {
		sshSummary = fmt.Sprintf("已填写 SSH 主机 %s，但尚未验证主机指纹", node.SSHHost)
	}

	maintNote := "面板侧从 GitHub 拉取发布清单与安装包由全局「发布源下载设置」控制；节点侧通过反向维护通道或独立 SSH/SCP 获取面板已校验的制品，与节点业务路由隔离。"
	if !sshReady && !linkStatus.MaintenanceNotifySupported {
		maintNote = "建议验证独立 SSH/SCP 救援通道，或升级至支持 maintenance.notify.v1 的 Zero 内核，确保调整代理出口失联时仍可恢复。"
	}

	channels := []managementConnectionChannel{
		{
			Channel:        "reverse_control",
			Title:          "反向控制通道",
			Initiator:      "node_kernel",
			InitiatorLabel: "节点 Zero 内核主动发起",
			DetourSupport:  detourSupportState,
			DetourPolicy:   detourPolicy,
			ConfiguredExit: configuredExit,
			EffectiveExit:  effectiveExit,
			Online:         &reverseOnline,
			Phase:          reversePhase,
			LastSuccessAt:  reverseLastSuccess,
			LastError:      reverseLastErr,
			Note:           reverseNote,
		},
		{
			Channel:        "event_webhook",
			Title:          "事件与流量上报（Webhook）",
			Initiator:      "node_kernel",
			InitiatorLabel: "节点 Zero 内核独立拨号",
			DetourSupport:  "unsupported",
			DetourPolicy:   zeroadapter.ControlLinkDetourPolicyDirect,
			EffectiveExit:  "直连（独立拨号路径，不受反向控制代理影响）",
			Online:         &webhookOnline,
			LastSuccessAt:  node.ConnectorLastSeenAt,
			Note:           "Zero 当前的 Webhook 事件投递与反向控制为独立拨号路径；切换反向控制代理出口不会改变事件上报路径，也不会展示为已全部代理。",
		},
		{
			Channel:        "maintenance_download",
			Title:          "内核维护下载与独立恢复",
			Initiator:      "panel_and_node",
			InitiatorLabel: "面板拉取发布源 + 节点反向维护 / 独立 SSH/SCP",
			DetourSupport:  "panel_managed",
			DetourPolicy:   zeroadapter.ControlLinkDetourPolicyDirect,
			EffectiveExit: func() string {
				if linkStatus.MaintenanceNotifySupported && sshReady {
					return "反向维护通道（主） + 独立 SSH/SCP 救援（备）"
				}
				if linkStatus.MaintenanceNotifySupported {
					return "反向维护通道（建议补充 SSH 救援）"
				}
				if sshReady {
					return "独立 SSH/SCP 通道"
				}
				return "尚未就绪（需一键安装脚本或验证 SSH）"
			}(),
			Note: maintNote,
		},
	}

	return nodeManagementConnectionsView{
		Channels:                   channels,
		ReverseControlDetourKnown:  detourKnown,
		ReverseControlDetourReady:  detourSupported,
		SSHRescueAvailable:         sshReady,
		SSHRescueSummary:           sshSummary,
		MaintenanceNotifySupported: linkStatus.MaintenanceNotifySupported,
		KernelVersion:              kernelVersion,
	}
}

func buildNodePublishStatus(node model.Node) routePolicyPublishStatus {
	if !node.IsEnabled || networkcap.NodeManagementClosed(node.LifecycleStatus) {
		return routePolicyPublishStatus{
			State: "disabled",
			Label: "节点已停用或处于关闭状态，仅保存配置不自动发布",
		}
	}
	if node.KernelState == nil {
		return routePolicyPublishStatus{
			State: "idle",
			Label: "尚未发布过运行时配置",
		}
	}
	ks := node.KernelState
	lastErr := zeroadapter.SanitizeDiagnosticError(ks.LastError)
	switch ks.Status {
	case "reconciling", "publishing":
		return routePolicyPublishStatus{
			State:               "reconciling",
			Label:               "配置发布/核对中",
			LastPublishedAt:     ks.LastHealthyAt,
			LastError:           lastErr,
			AppliedConfigSHA256: ks.AppliedConfigSHA256,
			DesiredConfigSHA256: ks.DesiredConfigSHA256,
		}
	case "apply_failed", "rollback_failed", "degraded":
		return routePolicyPublishStatus{
			State:               "failed",
			Label:               "最近一次发布或运行异常",
			LastPublishedAt:     ks.LastHealthyAt,
			LastError:           lastErr,
			AppliedConfigSHA256: ks.AppliedConfigSHA256,
			DesiredConfigSHA256: ks.DesiredConfigSHA256,
		}
	case "healthy":
		if ks.DesiredConfigSHA256 != "" && ks.AppliedConfigSHA256 != "" && ks.DesiredConfigSHA256 != ks.AppliedConfigSHA256 {
			return routePolicyPublishStatus{
				State:               "queued",
				Label:               "配置已变更，等待发布生效",
				LastPublishedAt:     ks.LastHealthyAt,
				AppliedConfigSHA256: ks.AppliedConfigSHA256,
				DesiredConfigSHA256: ks.DesiredConfigSHA256,
			}
		}
		return routePolicyPublishStatus{
			State:               "applied",
			Label:               "已生效",
			LastPublishedAt:     ks.LastHealthyAt,
			AppliedConfigSHA256: ks.AppliedConfigSHA256,
			DesiredConfigSHA256: ks.DesiredConfigSHA256,
		}
	default:
		return routePolicyPublishStatus{
			State:               "idle",
			Label:               "已保存（等待节点接入后发布）",
			AppliedConfigSHA256: ks.AppliedConfigSHA256,
			DesiredConfigSHA256: ks.DesiredConfigSHA256,
		}
	}
}

func appendPoolOutboundOptions(
	dst *[]routePolicyOutboundOption,
	seen map[string]bool,
	poolID uint,
	poolName string,
	opt routePolicyProxyPoolOption,
) {
	prefix := fmt.Sprintf("pool-%d/", poolID)
	for _, grp := range opt.Groups {
		tag := prefix + grp.Tag
		if seen[tag] {
			continue
		}
		seen[tag] = true
		*dst = append(*dst, routePolicyOutboundOption{
			Tag:      tag,
			Label:    fmt.Sprintf("代理池「%s」· 策略组 %s（%s）", poolName, grp.Tag, grp.Type),
			Source:   "proxy_pool",
			Kind:     "group",
			PoolID:   poolID,
			PoolName: poolName,
		})
	}
	for _, node := range opt.Outbounds {
		tag := prefix + node.Tag
		if seen[tag] {
			continue
		}
		seen[tag] = true
		*dst = append(*dst, routePolicyOutboundOption{
			Tag:      tag,
			Label:    fmt.Sprintf("代理池「%s」· 出口 %s", poolName, node.Tag),
			Source:   "proxy_pool",
			Kind:     "outbound",
			PoolID:   poolID,
			PoolName: poolName,
		})
	}
}

func formatPoolBindingLabel(poolName, selectorRaw, defaultTarget string) string {
	sel, _, err := networkcap.NormalizeProxyPoolSelectorJSON(selectorRaw)
	if err != nil || sel == nil || sel.Mode == "" || sel.Mode == networkcap.ProxyPoolSelectorModeDefault {
		if defaultTarget != "" {
			return fmt.Sprintf("代理池「%s」→ 默认出口（%s）", poolName, defaultTarget)
		}
		return fmt.Sprintf("代理池「%s」→ 默认出口", poolName)
	}
	switch sel.Mode {
	case networkcap.ProxyPoolSelectorModeTarget:
		return fmt.Sprintf("代理池「%s」→ 指定出口 %s", poolName, sel.Target)
	case networkcap.ProxyPoolSelectorModeFilter:
		return fmt.Sprintf("代理池「%s」→ 条件筛选组（%s）", poolName, defaultString(sel.GroupType, "urltest"))
	default:
		return fmt.Sprintf("代理池「%s」", poolName)
	}
}

func defaultString(val, fallback string) string {
	if strings.TrimSpace(val) == "" {
		return fallback
	}
	return strings.TrimSpace(val)
}

func firstNonZero(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

// NodeRoutePolicyPreviewHandler dry-runs a proposed route_policy and/or
// control_link change against the node's real runtime snapshot before saving,
// returning exact validation locations, change summary, effective rule order,
// and impact scope without persisting or leaking secrets.
func (h *handlers) NodeRoutePolicyPreviewHandler(w http.ResponseWriter, r *http.Request) {
	claims, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	nodeID, err := parsePathID(strings.TrimSuffix(r.URL.Path, "/preview"), "/api/v1/nodes/")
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

	var req nodeRoutePolicyPayload
	if err := decodeBody(r, &req); err != nil {
		BadRequest(w, err.Error())
		return
	}

	existingCfg, _ := zeroadapter.ReadNodeZeroConfig(node.Config)
	mergedConfig, err := mergeNodeZeroConfig(node.Config, req.ControlLink, req.RoutePolicy, req.ControlLink != nil, req.RoutePolicy != nil)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	proposedCfg, _ := zeroadapter.ReadNodeZeroConfig(mergedConfig)

	linkOnline := h.controlLinkHub().Status(node.ID).Online
	resp := routePolicyPreviewResponse{
		Valid: true,
		EvidenceMode: func() string {
			if linkOnline {
				return "live_control_link"
			}
			return "config_preview"
		}(),
		ValidationErrors:   []routePolicyPreviewIssue{},
		Warnings:           []string{},
		Changes:            []string{},
		EffectiveRuleOrder: []routePolicyPreviewRule{},
		ImpactScope: routePolicyPreviewImpact{
			AffectsBusinessRouting:      req.RoutePolicy != nil,
			AffectsManagementConnection: req.ControlLink != nil,
			AffectedInbounds:            []string{},
			SSHRescuePreserved:          true,
		},
	}

	if !linkOnline {
		resp.Warnings = append(resp.Warnings, "当前节点未在线，以下结果为基于面板配置的静态预览，保存后将在节点恢复在线或下次发布时生效。")
	}

	// Validate control_link options.
	if req.ControlLink != nil {
		if err := zeroadapter.ValidateControlLinkConnectOptions(req.ControlLink); err != nil {
			resp.Valid = false
			resp.ValidationErrors = append(resp.ValidationErrors, routePolicyPreviewIssue{
				Location:   "管理连接",
				Field:      "control_link",
				Message:    err.Error(),
				Suggestion: "请检查反向控制出口策略、连接超时和事件订阅配置。",
			})
		}
	}

	// Validate route_policy with pinpoint rule locations.
	if proposedCfg.RoutePolicy != nil {
		rp := proposedCfg.RoutePolicy
		if err := zeroadapter.ValidateNodeRoutePolicy(rp); err != nil {
			resp.Valid = false
			resp.ValidationErrors = append(resp.ValidationErrors, routePolicyPreviewIssue{
				Location:   "业务路由策略",
				Field:      "route_policy",
				Message:    err.Error(),
				Suggestion: "请检查对应规则的匹配条件、动作或 DNS 配置。",
			})
		}
		for i, rule := range rp.Rules {
			if zeroadapter.ConditionRequiresASNDatabase(rule.Condition) && strings.TrimSpace(rp.ASNDatabase) == "" {
				resp.Valid = false
				resp.ValidationErrors = append(resp.ValidationErrors, routePolicyPreviewIssue{
					Location:   fmt.Sprintf("自定义规则 #%d", i+1),
					Field:      "route_policy.asn_database",
					Message:    fmt.Sprintf("第 %d 条规则使用了 ASN 条件，但未填写节点上的 ASN 数据库文件路径。", i+1),
					Suggestion: "请展开该规则下方的 ASN 数据库路径输入框，填写节点上存在的 MMDB 文件路径（例如 /var/lib/zerodenet/GeoLite2-ASN.mmdb）。",
				})
			}
			condType, _ := rule.Condition["type"].(string)
			if condType == "source_mac" || strings.HasPrefix(condType, "process_") {
				resp.Warnings = append(resp.Warnings, fmt.Sprintf("第 %d 条规则使用了 %s 条件，仅对节点本机或局域网可见来源信息的流量生效。", i+1, condType))
			}
		}
	}

	// Load real snapshot and dry-run full Zero runtime compilation to catch
	// unresolved outbound/inbound/pool references!
	now := time.Now().UTC()
	snapshot, snapErr := h.services.RuntimeConfigurationSource().Load(r.Context(), node.ID, now, h.runtimeCredentialProtocols())
	if snapErr == nil {
		snapshot.NodeConfig = mergedConfig
		if proposedCfg.ControlLink != nil && proposedCfg.ControlLink.DetourProxyPoolID != nil && *proposedCfg.ControlLink.DetourProxyPoolID > 0 {
			if poolRec, pErr := h.services.ProxyPoolQueries.Get(r.Context(), claims.UserID, *proposedCfg.ControlLink.DetourProxyPoolID); pErr == nil {
				poolModel := proxyPoolQueryModel(poolRec)
				snapshot.ControlLinkProxyPool = &networkcap.RuntimeConfigurationProxyPool{
					ID:     poolModel.ID,
					NodeID: poolModel.NodeID,
					Name:   poolModel.Name,
					Config: poolModel.Config,
				}
			}
		}
		if strings.TrimSpace(snapshot.SiteURL) == "" {
			snapshot.SiteURL = "https://preview.invalid"
		}
		renderer := zeroadapter.RuntimeConfigurationRenderer{Cipher: h.credentialCipher}
		if _, _, compileErr := renderer.Render(zeroadapter.RuntimeConfigurationRenderRequest{
			NodeID:      node.ID,
			APIKey:      "preview-redacted-key",
			ControlLink: true,
			Now:         now,
			Snapshot:    snapshot,
		}); compileErr != nil {
			resp.Valid = false
			resp.ValidationErrors = append(resp.ValidationErrors, classifyPreviewCompileError(compileErr))
		}
	}

	// Compute human-readable change summary.
	resp.Changes = summarizeNodePolicyChanges(existingCfg, proposedCfg, req.ControlLink != nil, req.RoutePolicy != nil)

	// Compute effective rule order (custom -> system -> default).
	summary, _ := h.buildNodePolicyAndManagementView(r.Context(), claims.UserID, node, proposedCfg)
	order := 1
	affectedInbounds := map[string]bool{}
	if proposedCfg.RoutePolicy != nil {
		for i, rule := range proposedCfg.RoutePolicy.Rules {
			name := strings.TrimSpace(rule.Name)
			if name == "" {
				name = fmt.Sprintf("自定义规则 #%d", i+1)
			}
			if kind, _ := rule.Condition["type"].(string); kind == "inbound" {
				if vals, ok := rule.Condition["values"].([]any); ok {
					for _, v := range vals {
						if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
							affectedInbounds[strings.TrimSpace(s)] = true
						}
					}
				}
			}
			resp.EffectiveRuleOrder = append(resp.EffectiveRuleOrder, routePolicyPreviewRule{
				Order:     order,
				Source:    "custom",
				Name:      name,
				Condition: describeRouteCondition(rule.Condition),
				Action:    describeRouteAction(rule.Action),
				Editable:  true,
			})
			order++
		}
	}
	for _, inbound := range summary.Inbounds {
		if len(affectedInbounds) == 0 && req.RoutePolicy != nil && proposedCfg.RoutePolicy != nil && len(proposedCfg.RoutePolicy.Rules) > 0 {
			affectedInbounds[inbound.Tag] = true
		}
		resp.EffectiveRuleOrder = append(resp.EffectiveRuleOrder, routePolicyPreviewRule{
			Order:     order,
			Source:    "system",
			Name:      inbound.Label,
			Condition: fmt.Sprintf("来自入口 %s（%s）", inbound.Tag, inbound.Listen),
			Action:    inbound.SystemEgressLabel,
			Editable:  false,
		})
		order++
	}
	resp.EffectiveRuleOrder = append(resp.EffectiveRuleOrder, routePolicyPreviewRule{
		Order:     order,
		Source:    "default",
		Name:      "默认出口",
		Condition: "未命中以上任何规则的其余连接",
		Action:    "直连（direct）",
		Editable:  false,
	})
	for tag := range affectedInbounds {
		resp.ImpactScope.AffectedInbounds = append(resp.ImpactScope.AffectedInbounds, tag)
	}

	OK(w, resp)
}

func classifyPreviewCompileError(err error) routePolicyPreviewIssue {
	msg := zeroadapter.SanitizeDiagnosticError(err.Error())
	issue := routePolicyPreviewIssue{
		Location: "配置编译校验",
		Field:    "route_policy",
		Message:  msg,
	}
	if strings.Contains(msg, "route_policy.rules[") {
		issue.Location = "自定义路由规则"
		if strings.Contains(msg, "不存在的 outbound") {
			issue.Suggestion = "请从节点当前已加载的代理池或出站列表中选择有效出口，或改为直连/拒绝。"
		} else if strings.Contains(msg, "不存在的入站") {
			issue.Suggestion = "请选择当前节点已启用的入口标签（可在首屏「已有入口绑定」中查看）。"
		}
	} else if strings.Contains(msg, "管理连接") || strings.Contains(msg, "detour") {
		issue.Location = "管理连接"
		issue.Field = "control_link"
		issue.Suggestion = "请选择当前节点可用的代理池或策略组，避免引用本机入站或不存在的出站。"
	}
	return issue
}

func summarizeNodePolicyChanges(before, after zeroadapter.NodeZeroConfig, touchedCL, touchedRP bool) []string {
	changes := []string{}
	if touchedRP {
		beforeRules := 0
		if before.RoutePolicy != nil {
			beforeRules = len(before.RoutePolicy.Rules)
		}
		afterRules := 0
		if after.RoutePolicy != nil {
			afterRules = len(after.RoutePolicy.Rules)
		}
		if beforeRules != afterRules {
			changes = append(changes, fmt.Sprintf("自定义业务路由规则数量：%d → %d 条", beforeRules, afterRules))
		} else {
			bJSON, _ := json.Marshal(before.RoutePolicy)
			aJSON, _ := json.Marshal(after.RoutePolicy)
			if string(bJSON) != string(aJSON) {
				changes = append(changes, fmt.Sprintf("已更新自定义业务路由或 DNS 分流配置（当前共 %d 条自定义规则）", afterRules))
			} else {
				changes = append(changes, "业务路由配置与当前已保存版本一致，无实质变更")
			}
		}
	}
	if touchedCL {
		beforePolicy := before.ControlLink.EffectiveDetourPolicy()
		afterPolicy := after.ControlLink.EffectiveDetourPolicy()
		if beforePolicy != afterPolicy {
			changes = append(changes, fmt.Sprintf("反向控制出口策略：%s → %s（不影响业务路由与 SSH 救援）", detourPolicyLabel(beforePolicy), detourPolicyLabel(afterPolicy)))
		} else {
			bJSON, _ := json.Marshal(before.ControlLink)
			aJSON, _ := json.Marshal(after.ControlLink)
			if string(bJSON) != string(aJSON) {
				changes = append(changes, "已更新反向控制连接参数（超时、健康通知、事件订阅或出口目标）")
			} else {
				changes = append(changes, "管理连接选项与当前已保存版本一致")
			}
		}
	}
	return changes
}

func detourPolicyLabel(policy string) string {
	switch policy {
	case zeroadapter.ControlLinkDetourPolicyFixedProxy:
		return "固定代理（不静默回退直连）"
	default:
		return "直连"
	}
}

func describeRouteCondition(cond map[string]any) string {
	if cond == nil {
		return "未配置条件"
	}
	kind, _ := cond["type"].(string)
	switch kind {
	case "all":
		return "同时满足多个组合条件"
	case "any":
		return "满足任一组合条件"
	case "not":
		return "取反组合条件"
	case "ip_is_private", "source_ip_is_private":
		return kind
	default:
		if vals, ok := cond["values"].([]any); ok && len(vals) > 0 {
			parts := make([]string, 0, len(vals))
			for _, v := range vals {
				parts = append(parts, fmt.Sprint(v))
			}
			return fmt.Sprintf("%s: %s", kind, strings.Join(parts, ", "))
		}
		if v, ok := cond["value"]; ok {
			return fmt.Sprintf("%s: %v", kind, v)
		}
		return kind
	}
}

func describeRouteAction(action map[string]any) string {
	if action == nil {
		return "未配置动作"
	}
	kind, _ := action["type"].(string)
	switch kind {
	case "direct":
		return "直连（direct）"
	case "reject":
		return "拒绝（reject）"
	case "route":
		out, _ := action["outbound"].(string)
		return fmt.Sprintf("走出口 %s", out)
	default:
		return kind
	}
}

type managementConnectionTestReq struct {
	Target      string                                 `json:"target"` // reverse_control | event_webhook | ssh_rescue
	ControlLink *zeroadapter.ControlLinkConnectOptions `json:"control_link,omitempty"`
}

type managementConnectionTestStep struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Status string `json:"status"` // ok | warning | error | skipped
	Detail string `json:"detail"`
}

// NodeManagementConnectionTestHandler validates and probes the real initiator
// capabilities and connectivity for a node's management connections without
// leaking credentials or modifying business routing.
func (h *handlers) NodeManagementConnectionTestHandler(w http.ResponseWriter, r *http.Request) {
	claims, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	nodeID, err := parsePathID(strings.TrimSuffix(r.URL.Path, "/test"), "/api/v1/nodes/")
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

	var req managementConnectionTestReq
	if err := decodeBody(r, &req); err != nil {
		BadRequest(w, err.Error())
		return
	}
	target := strings.ToLower(strings.TrimSpace(req.Target))
	if target == "" {
		target = "reverse_control"
	}

	cfg, _ := zeroadapter.ReadNodeZeroConfig(node.Config)
	candidateCL := cfg.ControlLink
	if req.ControlLink != nil {
		candidateCL = req.ControlLink
	}

	steps := []managementConnectionTestStep{}
	overallOK := true

	switch target {
	case "reverse_control":
		// Step 1: Configuration & circular dependency validation.
		if err := zeroadapter.ValidateControlLinkConnectOptions(candidateCL); err != nil {
			overallOK = false
			steps = append(steps, managementConnectionTestStep{
				Key:    "config_validation",
				Label:  "配置与循环依赖检查",
				Status: "error",
				Detail: zeroadapter.SanitizeDiagnosticError(err.Error()),
			})
		} else {
			// Verify dry-run compilation with real snapshot and pool loading.
			mergedConfig, _ := mergeNodeZeroConfig(node.Config, candidateCL, nil, true, false)
			now := time.Now().UTC()
			snap, sErr := h.services.RuntimeConfigurationSource().Load(r.Context(), node.ID, now, h.runtimeCredentialProtocols())
			if sErr == nil {
				snap.NodeConfig = mergedConfig
				if candidateCL != nil && candidateCL.DetourProxyPoolID != nil && *candidateCL.DetourProxyPoolID > 0 {
					if poolRec, pErr := h.services.ProxyPoolQueries.Get(r.Context(), claims.UserID, *candidateCL.DetourProxyPoolID); pErr == nil {
						poolModel := proxyPoolQueryModel(poolRec)
						snap.ControlLinkProxyPool = &networkcap.RuntimeConfigurationProxyPool{
							ID:     poolModel.ID,
							NodeID: poolModel.NodeID,
							Name:   poolModel.Name,
							Config: poolModel.Config,
						}
					}
				}
				if strings.TrimSpace(snap.SiteURL) == "" {
					snap.SiteURL = "https://preview.invalid"
				}
				_, _, compileErr := (zeroadapter.RuntimeConfigurationRenderer{Cipher: h.credentialCipher}).Render(zeroadapter.RuntimeConfigurationRenderRequest{
					NodeID:      node.ID,
					APIKey:      "probe-redacted",
					ControlLink: true,
					Now:         now,
					Snapshot:    snap,
				})
				if compileErr != nil {
					overallOK = false
					steps = append(steps, managementConnectionTestStep{
						Key:    "config_validation",
						Label:  "配置与代理池独立加载检查",
						Status: "error",
						Detail: zeroadapter.SanitizeDiagnosticError(compileErr.Error()),
					})
				} else {
					steps = append(steps, managementConnectionTestStep{
						Key:    "config_validation",
						Label:  "配置与代理池独立加载检查",
						Status: "ok",
						Detail: "管理连接配置合法，未发现循环依赖，且不会修改业务路由规则。",
					})
				}
			}
		}

		// Step 2: Live node kernel capability & transport check.
		session := h.controlLinkHub().Get(node.ID)
		if session == nil {
			overallOK = false
			steps = append(steps, managementConnectionTestStep{
				Key:    "kernel_probe",
				Label:  "节点内核能力与链路检查",
				Status: "warning",
				Detail: "当前节点反向控制未在线，无法由节点侧实时验证内核 detour 能力与 TLS/应用响应；请先确认节点在线或通过 SSH 救援通道检查。",
			})
		} else {
			probeCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			health, hErr := session.Client().HealthContext(probeCtx)
			detourOK, detourKnown := zeroadapter.ProbeControlLinkDetourWithClient(probeCtx, session.Client())
			cancel()
			if hErr != nil {
				overallOK = false
				steps = append(steps, managementConnectionTestStep{
					Key:    "transport_health",
					Label:  "实时反向控制健康检查",
					Status: "error",
					Detail: "控制面探活失败：" + zeroadapter.SanitizeDiagnosticError(hErr.Error()),
				})
			} else {
				session.RecordHealth(health, false)
				scheme := "wss"
				if health.ControlLink != nil && health.ControlLink.ActiveScheme != "" {
					scheme = health.ControlLink.ActiveScheme
				}
				steps = append(steps, managementConnectionTestStep{
					Key:    "transport_health",
					Label:  "实时反向控制连通性与应用响应",
					Status: "ok",
					Detail: fmt.Sprintf("反向控制在线（%s），内核版本 %s，应用层健康响应正常。", scheme, defaultString(health.EngineBuildID, health.Version)),
				})
			}
			if detourKnown {
				if node.KernelState != nil && node.KernelState.InstalledSHA256 != "" {
					h.controlLinkHub().SetDetourCapability(node.ID, node.KernelState.InstalledSHA256, detourOK)
				}
				if candidateCL.EffectiveDetourPolicy() == zeroadapter.ControlLinkDetourPolicyFixedProxy && !detourOK {
					overallOK = false
					steps = append(steps, managementConnectionTestStep{
						Key:    "kernel_detour_capability",
						Label:  "内核代理出口（detour）能力校验",
						Status: "error",
						Detail: "当前节点 Zero 内核版本拒绝 api.control.connect.detour 字段，请先升级 Zero 内核，否则将继续保持直连。",
					})
				} else if detourOK {
					steps = append(steps, managementConnectionTestStep{
						Key:    "kernel_detour_capability",
						Label:  "内核代理出口（detour）能力校验",
						Status: "ok",
						Detail: "节点 Zero 内核已通过 config.validate 校验，确认支持 api.control.connect.detour。",
					})
				} else {
					steps = append(steps, managementConnectionTestStep{
						Key:    "kernel_detour_capability",
						Label:  "内核代理出口（detour）能力校验",
						Status: "warning",
						Detail: "当前节点 Zero 内核版本较旧，不支持 api.control.connect.detour；直连模式不受影响。",
					})
				}
			}
		}

		// Step 3: Independent recovery channel check.
		if node.SSHVerifiedAt != nil && strings.TrimSpace(node.SSHHostKeyFingerprint) != "" {
			steps = append(steps, managementConnectionTestStep{
				Key:    "ssh_rescue",
				Label:  "独立 SSH/SCP 恢复通道",
				Status: "ok",
				Detail: "已验证独立 SSH 通道，若新代理出口异常，仍可通过 SSH 立即恢复。",
			})
		} else {
			steps = append(steps, managementConnectionTestStep{
				Key:    "ssh_rescue",
				Label:  "独立 SSH/SCP 恢复通道",
				Status: "warning",
				Detail: "尚未验证 SSH 救援通道；切换固定代理出口前建议先验证 SSH，避免代理失效后无法远程恢复。",
			})
		}

	case "event_webhook":
		online := node.ConnectorLastSeenAt != nil && time.Since(*node.ConnectorLastSeenAt) <= nodeOnlineWindow
		overallOK = online
		detail := "尚未收到节点 Webhook 事件上报。"
		if node.ConnectorLastSeenAt != nil {
			detail = fmt.Sprintf("最近一次事件上报时间：%s。Webhook 投递独立直连面板，不经过反向控制代理出口。", node.ConnectorLastSeenAt.UTC().Format(time.RFC3339))
		}
		steps = append(steps, managementConnectionTestStep{
			Key:   "webhook_status",
			Label: "节点 Webhook 事件上报路径",
			Status: func() string {
				if online {
					return "ok"
				}
				return "warning"
			}(),
			Detail: detail,
		})

	case "ssh_rescue":
		if err := h.validateNodeSSH(node); err != nil {
			overallOK = false
			steps = append(steps, managementConnectionTestStep{
				Key:    "ssh_config",
				Label:  "独立 SSH/SCP 救援通道",
				Status: "error",
				Detail: "SSH 通道未就绪：" + zeroadapter.SanitizeDiagnosticError(err.Error()),
			})
		} else if node.SSHVerifiedAt == nil || strings.TrimSpace(node.SSHHostKeyFingerprint) == "" {
			overallOK = false
			steps = append(steps, managementConnectionTestStep{
				Key:    "ssh_host_key",
				Label:  "SSH 主机指纹验证",
				Status: "warning",
				Detail: "已配置 SSH 参数但尚未完成主机指纹验证，请在节点操作菜单中点击「验证 SSH」。",
			})
		} else {
			steps = append(steps, managementConnectionTestStep{
				Key:    "ssh_rescue",
				Label:  "独立 SSH/SCP 救援通道",
				Status: "ok",
				Detail: fmt.Sprintf("独立 SSH 通道已验证（%s:%d），与 Zero 业务路由和代理池完全隔离。", node.SSHHost, firstNonZero(node.SSHPort, 22)),
			})
		}

	default:
		BadRequest(w, "不支持的探测目标，仅支持 reverse_control、event_webhook 或 ssh_rescue")
		return
	}

	OK(w, map[string]any{
		"node_id":   node.ID,
		"target":    target,
		"ok":        overallOK,
		"tested_at": time.Now().UTC(),
		"steps":     steps,
	})
}
