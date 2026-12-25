package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sort"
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
	Channel            string     `json:"channel"` // reverse_control | event_webhook | maintenance_download
	Title              string     `json:"title"`
	Initiator          string     `json:"initiator"`
	InitiatorLabel     string     `json:"initiator_label"`
	DetourSupport      string     `json:"detour_support"` // supported | unsupported | unknown | panel_managed
	DetourPolicy       string     `json:"detour_policy"`  // direct | fixed_proxy
	ConfiguredExit     string     `json:"configured_exit,omitempty"`
	EffectiveExit      string     `json:"effective_exit"`
	EffectiveExitState string     `json:"effective_exit_state"` // direct | fixed_proxy | legacy_direct | pending_confirmation
	Online             *bool      `json:"online,omitempty"`
	Phase              string     `json:"phase,omitempty"`
	LastSuccessAt      *time.Time `json:"last_success_at,omitempty"`
	LastError          string     `json:"last_error,omitempty"`
	Note               string     `json:"note"`
}

type nodeManagementConnectionsView struct {
	Delivery                   zeroadapter.EventDelivery     `json:"event_delivery"`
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
	forcePublishQueued bool,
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
		summary.EvidenceNote = "以下按已保存的配置展示分流。管理连接在线，实际流量走向请查看连接记录。"
	} else {
		summary.EvidenceMode = "config_preview"
		summary.EvidenceNote = "尚未确认节点在线，以下仅预览面板已保存的配置。"
	}

	// Publish status from kernel state / node status. When a save just queued a
	// new configuration, never report the previous "applied" state as if the
	// new management exit were already live.
	publishStatus := h.nodePublishStatus(ctx, node)
	if forcePublishQueued && publishStatus.State != "failed" {
		publishStatus.State = "queued"
		publishStatus.Label = "已保存并进入发布队列"
	}
	summary.PublishStatus = publishStatus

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
	mgmt := h.buildManagementConnectionsView(ctx, node, cfg, linkStatus, poolCatalogByID, publishStatus)
	return summary, mgmt
}

func (h *handlers) webhookReceipt(ctx context.Context, nodeID uint) (*time.Time, bool, string) {
	at, err := h.services.LastNodeEventReceipt(ctx, nodeID)
	if err != nil {
		return nil, false, "暂时无法读取事件接收记录，请稍后重试。"
	}
	if at == nil {
		return nil, false, "暂无带序号的事件接收记录。管理连接在线不能证明事件已送达。"
	}
	age := time.Since(*at)
	if age < 0 || age > nodeOnlineWindow {
		return at, false, "近期未收到带序号的事件，请核对节点的事件投递记录。"
	}
	return at, true, "面板近期已收到节点事件。接收记录不能证明队列已清空。"
}

func (h *handlers) buildManagementConnectionsView(
	ctx context.Context,
	node model.Node,
	cfg zeroadapter.NodeZeroConfig,
	linkStatus zeroControlLinkStatus,
	poolCatalogByID map[uint]routePolicyProxyPoolOption,
	publishStatus routePolicyPublishStatus,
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
	effectiveExitState := "direct"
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
		confirmed, reason := evaluateFixedProxyConfirmation(node, cl, cl, linkStatus, detourKnown, detourSupported, publishStatus)
		switch {
		case detourKnown && !detourSupported:
			effectiveExit = "直连（当前节点 Zero 内核版本暂不支持管理连接代理，已按旧版兼容方式直连）"
			effectiveExitState = "legacy_direct"
		case confirmed:
			effectiveExit = fmt.Sprintf("固定代理 · %s（失败时不静默直连）", defaultString(configuredExit, "未指定"))
			effectiveExitState = "fixed_proxy"
		default:
			effectiveExitState = "pending_confirmation"
			exitLabel := defaultString(configuredExit, "未指定")
			switch reason {
			case "not_online":
				effectiveExit = fmt.Sprintf("待确认：固定代理 · %s 已配置，节点当前未在线，尚未取得新管理链路生效证据", exitLabel)
			case "capability_unknown":
				effectiveExit = fmt.Sprintf("待确认：固定代理 · %s 已配置，但尚未确认节点内核是否支持代理", exitLabel)
			default:
				effectiveExit = fmt.Sprintf("待确认：固定代理 · %s 已配置。当前在线会话仅证明原链路可达", exitLabel)
			}
		}
	} else if (publishStatus.State == "queued" || publishStatus.State == "reconciling") && linkStatus.Online {
		effectiveExit = "待确认：已配置直连，但新配置尚未发布生效，当前在线会话可能仍沿用旧管理链路"
		effectiveExitState = "pending_confirmation"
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
	reverseNote := "节点主动连接面板。切换此出口不影响用户流量或 SSH 救援。"
	if detourKnown && !detourSupported {
		reverseNote = "当前内核仅支持直连。升级内核后可为管理连接选择代理。"
	} else if effectiveExitState == "pending_confirmation" {
		reverseNote = "请在配置发布、节点重新连接后再检查出口。SSH 救援不受影响。"
	}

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

	delivery := h.controlLinkHub().eventDelivery(ctx, node.ID)
	webhookAt, webhookRecent, webhookNote := h.webhookReceipt(ctx, node.ID)
	channels := []managementConnectionChannel{
		{
			Channel:            "reverse_control",
			Title:              "反向控制通道",
			Initiator:          "node_kernel",
			InitiatorLabel:     "节点 Zero 内核主动发起",
			DetourSupport:      detourSupportState,
			DetourPolicy:       detourPolicy,
			ConfiguredExit:     configuredExit,
			EffectiveExit:      effectiveExit,
			EffectiveExitState: effectiveExitState,
			Online:             &reverseOnline,
			Phase:              reversePhase,
			LastSuccessAt:      reverseLastSuccess,
			LastError:          reverseLastErr,
			Note:               reverseNote,
		},
		{
			Channel:        "event_webhook",
			Title:          "事件与流量上报（Webhook）",
			Initiator:      "node_kernel",
			InitiatorLabel: "节点 Zero 内核独立拨号",
			DetourSupport:  "unknown",
			DetourPolicy:   cfg.EventEgress.Policy(),
			ConfiguredExit: describeEventEgress(cfg, poolCatalogByID),
			EffectiveExit:  defaultString(delivery.ActualEgress, "未知"),
			Online:         &webhookRecent,
			LastSuccessAt:  webhookAt,
			Note:           webhookNote,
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
		Delivery:                   delivery,
		Channels:                   channels,
		ReverseControlDetourKnown:  detourKnown,
		ReverseControlDetourReady:  detourSupported,
		SSHRescueAvailable:         sshReady,
		SSHRescueSummary:           sshSummary,
		MaintenanceNotifySupported: linkStatus.MaintenanceNotifySupported,
		KernelVersion:              kernelVersion,
	}
}

// controlLinkExitIdentityEqual compares only the management-exit identity of
// two control_link configurations. Non-exit options (timeout, health announce,
// event subscription) do not change which proxy carries reverse control.
func controlLinkExitIdentityEqual(a, b *zeroadapter.ControlLinkConnectOptions) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.EffectiveDetourPolicy() != b.EffectiveDetourPolicy() {
		return false
	}
	if a.EffectiveDetourPolicy() != zeroadapter.ControlLinkDetourPolicyFixedProxy {
		return true
	}
	if strings.TrimSpace(a.Detour) != strings.TrimSpace(b.Detour) {
		return false
	}
	aPool, bPool := uint(0), uint(0)
	if a.DetourProxyPoolID != nil {
		aPool = *a.DetourProxyPoolID
	}
	if b.DetourProxyPoolID != nil {
		bPool = *b.DetourProxyPoolID
	}
	if aPool != bPool {
		return false
	}
	return strings.TrimSpace(a.DetourProxyPoolSelector) == strings.TrimSpace(b.DetourProxyPoolSelector)
}

// evaluateFixedProxyConfirmation decides whether a fixed-proxy management exit
// has fresh evidence of being the live exit. A config + an existing online
// session are not enough: the saved desired config must be applied, the kernel
// detour capability must be known and supported, and the online session must not
// predate the applied publication.
func evaluateFixedProxyConfirmation(
	node model.Node,
	candidate *zeroadapter.ControlLinkConnectOptions,
	saved *zeroadapter.ControlLinkConnectOptions,
	linkStatus zeroControlLinkStatus,
	detourKnown bool,
	detourSupported bool,
	publishStatus routePolicyPublishStatus,
) (bool, string) {
	if candidate == nil || candidate.EffectiveDetourPolicy() != zeroadapter.ControlLinkDetourPolicyFixedProxy {
		return true, ""
	}
	if detourKnown && !detourSupported {
		return false, "legacy_unsupported"
	}
	if !detourKnown || !detourSupported {
		return false, "capability_unknown"
	}
	if saved == nil || !controlLinkExitIdentityEqual(candidate, saved) {
		return false, "candidate_not_saved"
	}
	if publishStatus.State != "applied" {
		return false, "publish_pending"
	}
	if !linkStatus.Online {
		return false, "not_online"
	}
	if publishStatus.LastPublishedAt == nil || linkStatus.ConnectedAt == nil {
		return false, "missing_timestamps"
	}
	if linkStatus.ConnectedAt.Before(*publishStatus.LastPublishedAt) {
		return false, "session_predates_apply"
	}
	return true, ""
}

func managementExitConfirmationPendingDetail(reason string, publishStatus routePolicyPublishStatus) string {
	switch reason {
	case "legacy_unsupported":
		return "当前节点内核不支持 detour，旧版兼容方式会保持直连；不能宣称固定代理已生效。"
	case "capability_unknown":
		return "内核 detour 能力尚未确认，未取得新管理出口链路证据，暂标为待确认。"
	case "candidate_not_saved":
		return "候选配置尚未保存发布，未建立新管理链路，不能证明所选代理出口连通。"
	case "publish_pending":
		label := publishStatus.Label
		if strings.TrimSpace(label) == "" {
			label = publishStatus.State
		}
		return fmt.Sprintf("新管理出口配置尚未发布生效（当前发布状态：%s）；现有在线会话仅证明原链路可达，不能证明候选代理出口连通。", defaultString(label, "待发布"))
	case "not_online":
		return "节点反向控制当前未在线，尚未取得新管理出口链路生效证据，暂标为待确认。"
	case "session_predates_apply":
		return "当前在线会话早于最近一次配置生效时间，尚未取得新出口重连证据，暂标为待确认。"
	default:
		return "尚未取得新管理出口链路证据，暂标为待确认。"
	}
}

func (h *handlers) nodePublishStatus(ctx context.Context, node model.Node) routePolicyPublishStatus {
	if !node.IsEnabled || networkcap.NodeManagementClosed(node.LifecycleStatus) {
		return routePolicyPublishStatus{
			State: "disabled",
			Label: "节点已停用或处于关闭状态，仅保存配置不自动发布",
		}
	}
	pending, err := h.services.HasPendingNodePublication(ctx, node.ID)
	if err != nil {
		return routePolicyPublishStatus{State: "idle", Label: "暂时无法核对发布队列"}
	}
	if pending && (node.KernelState == nil || node.KernelState.Status == "healthy") {
		return routePolicyPublishStatus{State: "queued", Label: "已保存，等待发布完成"}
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
			LastError:           lastErr,
			AppliedConfigSHA256: ks.AppliedConfigSHA256,
			DesiredConfigSHA256: ks.DesiredConfigSHA256,
		}
	case "apply_failed", "rollback_failed", "degraded":
		return routePolicyPublishStatus{
			State:               "failed",
			Label:               "最近一次发布或运行异常",
			LastError:           lastErr,
			AppliedConfigSHA256: ks.AppliedConfigSHA256,
			DesiredConfigSHA256: ks.DesiredConfigSHA256,
		}
	case "healthy":
		if ks.DesiredConfigSHA256 != "" && ks.AppliedConfigSHA256 != "" && ks.DesiredConfigSHA256 != ks.AppliedConfigSHA256 {
			return routePolicyPublishStatus{
				State:               "queued",
				Label:               "配置已变更，等待发布生效",
				AppliedConfigSHA256: ks.AppliedConfigSHA256,
				DesiredConfigSHA256: ks.DesiredConfigSHA256,
			}
		}
		if ks.DesiredConfigSHA256 == "" || ks.AppliedConfigSHA256 == "" {
			return routePolicyPublishStatus{State: "idle", Label: "配置生效情况待确认"}
		}
		published, err := h.services.ConfirmedPublicationTime(ctx, node.ID, ks.AppliedConfigSHA256)
		if err != nil || published == nil {
			return routePolicyPublishStatus{State: "idle", Label: "尚未核实配置发布记录"}
		}
		return routePolicyPublishStatus{
			LastPublishedAt:     published,
			State:               "applied",
			Label:               "已生效",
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
	mergedConfig, err := mergeNodeZeroConfig(node.Config, req.ControlLink, req.RoutePolicy, req.ControlLink != nil, req.RoutePolicy != nil, req.EventEgress)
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
			AffectsManagementConnection: req.ControlLink != nil || req.EventEgress != nil,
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
		for i, rule := range proposedCfg.RoutePolicy.Rules {
			condType, _ := rule.Condition["type"].(string)
			if condType == "source_mac" || strings.HasPrefix(condType, "process_") {
				resp.Warnings = append(resp.Warnings, fmt.Sprintf("第 %d 条规则使用了 %s 条件，仅对节点本机或局域网可见来源信息的流量生效。", i+1, condType))
			}
		}
	}

	// Reuse the exact validation path used by save so preview and persistence
	// cannot disagree about unresolved outbound/pool references.
	var rendered []byte
	validationIssues := h.evaluateNodePolicyConfigIssues(r.Context(), claims.UserID, node, mergedConfig, proposedCfg, &rendered)
	if len(validationIssues) > 0 {
		resp.Valid = false
		resp.ValidationErrors = append(resp.ValidationErrors, validationIssues...)
	}

	// Compute human-readable change summary.
	resp.Changes = summarizeNodePolicyChanges(existingCfg, proposedCfg, req.ControlLink != nil, req.RoutePolicy != nil)

	if req.EventEgress != nil || (req.ControlLink != nil && proposedCfg.EventEgress.Policy() == zeroadapter.FollowControl) {
		target := "未通过校验"
		fallback := "禁止回退"
		if resp.Valid {
			target = zeroadapter.SafeEventTag(zeroadapter.EventTarget(rendered))
			if target == "" {
				target = "直连"
			} else if proposedCfg.EventEgress != nil && proposedCfg.EventEgress.FallbackDirect {
				fallback = "仅代理建连失败时允许直连"
			}
		}
		resp.Changes = append(resp.Changes, "事件上报 → "+target+" · "+fallback+"。上报设置只影响事件接收端，下载与 SSH/SCP 保持独立。")
	}
	// Compute effective rule order (custom -> system -> default).
	summary, _ := h.buildNodePolicyAndManagementView(r.Context(), claims.UserID, node, proposedCfg, false)
	order := 1
	affectedInbounds, allInboundsAffected := changedRouteInbounds(existingCfg.RoutePolicy, proposedCfg.RoutePolicy)
	if proposedCfg.RoutePolicy != nil {
		for i, rule := range proposedCfg.RoutePolicy.Rules {
			name := strings.TrimSpace(rule.Name)
			if name == "" {
				name = fmt.Sprintf("自定义规则 #%d", i+1)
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
	if allInboundsAffected {
		for _, inbound := range summary.Inbounds {
			affectedInbounds[inbound.Tag] = true
		}
	}
	for _, inbound := range summary.Inbounds {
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
	affectedTags := make([]string, 0, len(affectedInbounds))
	for tag := range affectedInbounds {
		affectedTags = append(affectedTags, tag)
	}
	sort.Strings(affectedTags)
	resp.ImpactScope.AffectedInbounds = append(resp.ImpactScope.AffectedInbounds, affectedTags...)

	OK(w, resp)
}

// A rule can stop matching an inbound when it is changed, moved or deleted.
// Compare both sides in evaluation order, but render only the proposed rules.
func changedRouteInbounds(before, after *zeroadapter.NodeRoutePolicy) (map[string]bool, bool) {
	if before == nil {
		before = &zeroadapter.NodeRoutePolicy{}
	}
	if after == nil {
		after = &zeroadapter.NodeRoutePolicy{}
	}
	affected := map[string]bool{}
	if before.DNSDefaultServer != after.DNSDefaultServer || before.ASNDatabase != after.ASNDatabase ||
		!reflect.DeepEqual(before.DNSServers, after.DNSServers) || !reflect.DeepEqual(before.DNSDispatch, after.DNSDispatch) {
		return affected, true
	}
	for i := 0; i < max(len(before.Rules), len(after.Rules)); i++ {
		if i < len(before.Rules) && i < len(after.Rules) && reflect.DeepEqual(before.Rules[i], after.Rules[i]) {
			continue
		}
		for _, policy := range []*zeroadapter.NodeRoutePolicy{before, after} {
			if i >= len(policy.Rules) {
				continue
			}
			tags, restricted := inboundConstraintFromRouteCondition(policy.Rules[i].Condition)
			if !restricted {
				return affected, true
			}
			for tag := range tags {
				affected[tag] = true
			}
		}
	}
	return affected, false
}

// inboundConstraintFromRouteCondition reports whether a rule condition can
// only match a specific set of inbound tags. Conditions without an inbound
// constraint (for example domain rules) may affect every active inbound.
func inboundConstraintFromRouteCondition(cond map[string]any) (map[string]bool, bool) {
	if cond == nil {
		return nil, false
	}
	kind, _ := cond["type"].(string)
	switch kind {
	case "inbound":
		tags := map[string]bool{}
		switch values := cond["values"].(type) {
		case []any:
			for _, v := range values {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					tags[strings.TrimSpace(s)] = true
				}
			}
		case []string:
			for _, v := range values {
				if strings.TrimSpace(v) != "" {
					tags[strings.TrimSpace(v)] = true
				}
			}
		}
		return tags, true
	case "all":
		children := routeConditionChildren(cond)
		var result map[string]bool
		restricted := false
		for _, child := range children {
			tags, childRestricted := inboundConstraintFromRouteCondition(child)
			if !childRestricted {
				continue
			}
			if !restricted {
				result = map[string]bool{}
				for tag := range tags {
					result[tag] = true
				}
				restricted = true
				continue
			}
			for tag := range result {
				if !tags[tag] {
					delete(result, tag)
				}
			}
		}
		return result, restricted
	case "any":
		children := routeConditionChildren(cond)
		if len(children) == 0 {
			return nil, false
		}
		result := map[string]bool{}
		for _, child := range children {
			tags, childRestricted := inboundConstraintFromRouteCondition(child)
			if !childRestricted {
				return nil, false
			}
			for tag := range tags {
				result[tag] = true
			}
		}
		return result, true
	case "not":
		return nil, false
	default:
		return nil, false
	}
}

func routeConditionChildren(cond map[string]any) []map[string]any {
	if cond == nil {
		return nil
	}
	switch children := cond["conditions"].(type) {
	case []any:
		out := make([]map[string]any, 0, len(children))
		for _, child := range children {
			if m, ok := child.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	case []map[string]any:
		return children
	default:
		return nil
	}
}

// evaluateNodePolicyConfigIssues validates the proposed merged node config
// against the real runtime snapshot. Both preview and save call this helper so
// a config that preview reports invalid can never be persisted.
func (h *handlers) evaluateNodePolicyConfigIssues(
	ctx context.Context,
	actorID uint,
	node model.Node,
	mergedConfig string,
	proposedCfg zeroadapter.NodeZeroConfig,
	rendered *[]byte,
) []routePolicyPreviewIssue {
	issues := []routePolicyPreviewIssue{}
	if proposedCfg.RoutePolicy != nil {
		rp := proposedCfg.RoutePolicy
		if err := zeroadapter.ValidateNodeRoutePolicy(rp); err != nil {
			issues = append(issues, routePolicyPreviewIssue{
				Location:   "业务路由策略",
				Field:      "route_policy",
				Message:    err.Error(),
				Suggestion: "请检查对应规则的匹配条件、动作或 DNS 配置。",
			})
		}
		for i, rule := range rp.Rules {
			if zeroadapter.ConditionRequiresASNDatabase(rule.Condition) && strings.TrimSpace(rp.ASNDatabase) == "" {
				issues = append(issues, routePolicyPreviewIssue{
					Location:   fmt.Sprintf("自定义规则 #%d", i+1),
					Field:      "route_policy.asn_database",
					Message:    fmt.Sprintf("第 %d 条规则使用了 ASN 条件，但未填写节点上的 ASN 数据库文件路径。", i+1),
					Suggestion: "请展开该规则下方的 ASN 数据库路径输入框，填写节点上存在的 MMDB 文件路径（例如 /var/lib/zerodenet/GeoLite2-ASN.mmdb）。",
				})
			}
		}
	}

	now := time.Now().UTC()
	snapshot, snapErr := h.services.RuntimeConfigurationSource().Load(ctx, node.ID, now, h.runtimeCredentialProtocols())
	if snapErr != nil {
		issues = append(issues, routePolicyPreviewIssue{
			Location:   "配置编译校验",
			Field:      "route_policy",
			Message:    "无法加载节点运行时配置快照，无法验证路由规则和管理出口引用是否有效：" + zeroadapter.SanitizeDiagnosticError(snapErr.Error()),
			Suggestion: "请等待运行时配置源恢复后重试；验证完成前不会保存配置或加入发布队列。",
		})
		return issues
	}
	snapshot.NodeConfig = mergedConfig
	if err := h.loadEventPool(ctx, actorID, node.ID, proposedCfg, &snapshot); err != nil {
		return append(issues, classifyPreviewCompileError(err))
	}
	if proposedCfg.EventEgress.Policy() != zeroadapter.FollowControl && proposedCfg.ControlLink != nil && proposedCfg.ControlLink.DetourProxyPoolID != nil && *proposedCfg.ControlLink.DetourProxyPoolID > 0 {
		if poolRec, pErr := h.services.ProxyPoolQueries.Get(ctx, actorID, *proposedCfg.ControlLink.DetourProxyPoolID); pErr == nil {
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
	doc, _, compileErr := renderer.Render(zeroadapter.RuntimeConfigurationRenderRequest{
		NodeID:      node.ID,
		APIKey:      "preview-redacted-key",
		ControlLink: true,
		Now:         now,
		Snapshot:    snapshot,
	})
	if compileErr == nil {
		compileErr = h.validateEventRuntime(ctx, node, doc)
	}
	if compileErr != nil {
		issues = append(issues, classifyPreviewCompileError(compileErr))
	} else if rendered != nil {
		*rendered = doc
	}
	return issues
}

func classifyPreviewCompileError(err error) routePolicyPreviewIssue {
	msg := zeroadapter.SanitizeDiagnosticError(err.Error())
	issue := routePolicyPreviewIssue{
		Location: "配置编译校验",
		Field:    "route_policy",
		Message:  msg,
	}
	if strings.Contains(msg, "事件上报") || strings.Contains(msg, "config.validate") {
		issue.Location = "事件上报出口"
		issue.Field = "event_egress"
	} else if strings.Contains(msg, "route_policy.rules[") {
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
	EventEgress *zeroadapter.EventEgress               `json:"event_egress,omitempty"`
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
			mergedConfig, _ := mergeNodeZeroConfig(node.Config, candidateCL, nil, true, false, nil)
			now := time.Now().UTC()
			snap, sErr := h.services.RuntimeConfigurationSource().Load(r.Context(), node.ID, now, h.runtimeCredentialProtocols())
			if sErr != nil {
				overallOK = false
				steps = append(steps, managementConnectionTestStep{
					Key: "config_validation", Label: "配置与代理池独立加载检查", Status: "error",
					Detail: "无法读取节点配置，暂时无法验证所选出口，请稍后重试。",
				})
			} else {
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
		linkStatus := h.controlLinkHub().Status(node.ID)
		publishStatus := h.nodePublishStatus(r.Context(), node)
		detourKnown, detourOK := false, false
		if node.KernelState != nil && node.KernelState.InstalledSHA256 != "" {
			detourOK, detourKnown = h.controlLinkHub().DetourCapability(node.ID, node.KernelState.InstalledSHA256)
		}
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
			probedDetourOK, probedDetourKnown := zeroadapter.ProbeControlLinkDetourWithClient(probeCtx, session.Client())
			cancel()
			if probedDetourKnown {
				detourOK, detourKnown = probedDetourOK, true
			}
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
					Label:  "原链路探活（当前在线会话）",
					Status: "ok",
					Detail: fmt.Sprintf("当前在线会话健康（%s），内核版本 %s；该步骤只证明原链路可达，不等同于新管理出口连通。", scheme, defaultString(health.EngineBuildID, health.Version)),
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
						Label:  "内核 detour 能力校验（schema）",
						Status: "error",
						Detail: "当前节点 Zero 内核版本拒绝 api.control.connect.detour 字段，请先升级 Zero 内核，否则将继续保持直连。",
					})
				} else if detourOK {
					steps = append(steps, managementConnectionTestStep{
						Key:    "kernel_detour_capability",
						Label:  "内核 detour 能力校验（schema）",
						Status: "ok",
						Detail: "节点 Zero 内核已通过 config.validate 校验，确认支持 api.control.connect.detour；该步骤只证明内核能力，不能证明所选代理出口连通。",
					})
				} else {
					steps = append(steps, managementConnectionTestStep{
						Key:    "kernel_detour_capability",
						Label:  "内核 detour 能力校验（schema）",
						Status: "warning",
						Detail: "当前节点 Zero 内核版本较旧，不支持 api.control.connect.detour；直连模式不受影响。",
					})
				}
			}
		}

		// Step 2b: Separate configured exit, original-link health probe and new
		// exit activation evidence. An existing session or a schema probe alone
		// must never be reported as proof that the candidate proxy works.
		if candidateCL != nil && candidateCL.EffectiveDetourPolicy() == zeroadapter.ControlLinkDetourPolicyFixedProxy {
			confirmed, reason := evaluateFixedProxyConfirmation(node, candidateCL, cfg.ControlLink, linkStatus, detourKnown, detourOK, publishStatus)
			if confirmed && !overallOK {
				confirmed, reason = false, "probe_failed"
			}
			if confirmed {
				steps = append(steps, managementConnectionTestStep{
					Key:    "new_link_confirmation",
					Label:  "新管理出口链路生效确认",
					Status: "ok",
					Detail: "固定代理配置已发布生效，且当前在线会话建立于配置生效之后，确认新管理出口链路已生效。",
				})
			} else {
				overallOK = false
				steps = append(steps, managementConnectionTestStep{
					Key:    "new_link_confirmation",
					Label:  "新管理出口链路生效确认",
					Status: "warning",
					Detail: managementExitConfirmationPendingDetail(reason, publishStatus),
				})
			}
		} else if !controlLinkExitIdentityEqual(candidateCL, cfg.ControlLink) || publishStatus.State == "queued" || publishStatus.State == "reconciling" {
			overallOK = false
			steps = append(steps, managementConnectionTestStep{
				Key:    "new_link_confirmation",
				Label:  "新管理连接配置生效确认",
				Status: "warning",
				Detail: "当前探测仅验证现有会话与内核能力；新的直连管理连接配置尚未保存或尚未发布生效，需保存并等待节点应用后重新确认。",
			})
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
		steps, overallOK = h.testEventEgress(r.Context(), claims.UserID, node, req)
		h.recordMaintenanceAudit(r.Context(), claims.UserID, "node.event_egress.probe", node.ID, map[string]any{"ok": overallOK})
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
