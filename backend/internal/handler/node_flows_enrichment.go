package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/credentialstore"
	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/flowstore"
	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/application"
	"github.com/zerodenet/zboard/backend/internal/capabilities/entitlements"
	"github.com/zerodenet/zboard/backend/internal/capabilities/metering"
	networkcap "github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

type nodeFlowIdentity struct {
	Status          string `json:"status"`
	Label           string `json:"label"`
	Reason          string `json:"reason,omitempty"`
	UserID          *uint  `json:"user_id,omitempty"`
	AccountAlias    string `json:"account_alias,omitempty"`
	SubscriptionID  *uint  `json:"subscription_id,omitempty"`
	PlanName        string `json:"plan_name,omitempty"`
	CredentialState string `json:"credential_state,omitempty"`
	MatchedCount    int    `json:"matched_count,omitempty"`
	IdentifierHint  string `json:"identifier_hint,omitempty"`
}

type nodeFlowRoute struct {
	Kind              string `json:"kind"`
	Label             string `json:"label"`
	InboundTag        string `json:"inbound_tag,omitempty"`
	Protocol          string `json:"protocol,omitempty"`
	RuleID            *uint  `json:"rule_id,omitempty"`
	RuleName          string `json:"rule_name,omitempty"`
	ListenAddress     string `json:"listen_address,omitempty"`
	ListenPort        int    `json:"listen_port,omitempty"`
	TargetAddress     string `json:"target_address,omitempty"`
	TargetPort        int    `json:"target_port,omitempty"`
	OutboundLabel     string `json:"outbound_label,omitempty"`
	RuleMissing       bool   `json:"rule_missing,omitempty"`
	LandingNodeID     *uint  `json:"landing_node_id,omitempty"`
	LandingNodeName   string `json:"landing_node_name,omitempty"`
	LandingEndpointID *uint  `json:"landing_endpoint_id,omitempty"`
	LandingEndpoint   string `json:"landing_endpoint,omitempty"`
	LandingMissing    bool   `json:"landing_missing,omitempty"`
}

type nodeFlowSourceMatch struct {
	Kind     string `json:"kind"`
	NodeID   *uint  `json:"node_id,omitempty"`
	NodeName string `json:"node_name,omitempty"`
	Label    string `json:"label"`
	Note     string `json:"note,omitempty"`
}

type nodeFlowItem struct {
	zeroadapter.FlowRecord
	Identity    nodeFlowIdentity     `json:"identity"`
	Route       nodeFlowRoute        `json:"route"`
	SourceMatch *nodeFlowSourceMatch `json:"source_match,omitempty"`
}

func (item *nodeFlowItem) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, &item.FlowRecord); err != nil {
		return err
	}
	var extra struct {
		Identity    nodeFlowIdentity     `json:"identity"`
		Route       nodeFlowRoute        `json:"route"`
		SourceMatch *nodeFlowSourceMatch `json:"source_match,omitempty"`
	}
	if err := json.Unmarshal(data, &extra); err != nil {
		return err
	}
	item.Identity = extra.Identity
	item.Route = extra.Route
	item.SourceMatch = extra.SourceMatch
	return nil
}

type nodeFlowEnricher struct {
	nodeID          uint
	canViewIdentity bool
	flowstore.Facts
}

func canViewFlowAccountIdentity(claims authClaims) bool {
	return claims.IsAdmin && claims.UserID > 0
}

func enrichNodeFlows(ctx context.Context, services *application.Services, node model.Node, canViewIdentity bool, active, recent []zeroadapter.FlowRecord) ([]nodeFlowItem, []nodeFlowItem) {
	return (&nodeFlowObservation{}).enrich(ctx, services, node, canViewIdentity, active, recent)
}

func (o *nodeFlowObservation) enrich(ctx context.Context, services *application.Services, node model.Node, canViewIdentity bool, active, recent []zeroadapter.FlowRecord) ([]nodeFlowItem, []nodeFlowItem) {
	keys := make([]flowstore.Key, 0, len(active)+len(recent)+len(o.principals))
	if canViewIdentity {
		for key, n := range o.principals {
			if n > 0 {
				keys = append(keys, flowstore.Key{AuthToken: key})
			}
		}
	}
	for _, batch := range [][]zeroadapter.FlowRecord{active, recent} {
		for _, flow := range batch {
			keys = append(keys, flowstore.Key{InboundTag: flow.InboundTag, AuthToken: extractRawFlowAuthToken(flow.Auth)})
		}
	}
	enricher := nodeFlowEnricher{
		nodeID:          node.ID,
		canViewIdentity: canViewIdentity,
		Facts:           services.NodeFlowFacts(ctx, node.ID, canViewIdentity, keys),
	}

	o.resolveCounts(&enricher)
	outActive := make([]nodeFlowItem, 0, len(active))
	for _, flow := range active {
		outActive = append(outActive, enricher.enrichOne(flow))
	}
	outRecent := make([]nodeFlowItem, 0, len(recent))
	for _, flow := range recent {
		outRecent = append(outRecent, enricher.enrichOne(flow))
	}
	return outActive, outRecent
}

func (e *nodeFlowEnricher) enrichOne(flow zeroadapter.FlowRecord) nodeFlowItem {
	route := e.resolveRoute(flow)
	identity := e.resolveIdentity(flow)
	sourceMatch := e.resolveSourceMatch(flow.Source)

	sanitized := flow
	sanitized.Auth = redactFlowAuth(flow.Auth)

	return nodeFlowItem{
		FlowRecord:  sanitized,
		Identity:    identity,
		Route:       route,
		SourceMatch: sourceMatch,
	}
}

func (e *nodeFlowEnricher) resolveRoute(flow zeroadapter.FlowRecord) nodeFlowRoute {
	tag := strings.TrimSpace(flow.InboundTag)
	outbound := firstNonEmpty(flow.OutboundTag, flow.RuleAction)

	if pfID, ok := networkcap.ParsePortForwardTag(tag); ok {
		ruleID := pfID
		route := nodeFlowRoute{
			Kind:          "port_forward",
			InboundTag:    tag,
			RuleID:        &ruleID,
			RuleName:      fmt.Sprintf("端口转发 #%d", pfID),
			OutboundLabel: outbound,
		}
		pf, found := e.PortForwards[pfID]
		if !found || pf.NodeID != e.nodeID {
			route.RuleMissing = true
			route.Label = fmt.Sprintf("端口转发 #%d（规则已变更或删除）", pfID)
			if flow.Destination != nil {
				route.TargetAddress = firstNonEmpty(flow.Destination.Domain, flow.Destination.Host, flow.Destination.IP)
				route.TargetPort = int(flow.Destination.Port)
			}
			return route
		}
		route.ListenAddress = pf.ListenAddress
		route.ListenPort = pf.Port
		route.TargetAddress = pf.TargetAddress
		route.TargetPort = pf.TargetPort
		route.Label = fmt.Sprintf("端口转发 #%d · :%d → %s:%d", pf.ID, pf.Port, pf.TargetAddress, pf.TargetPort)

		if targetKey := flowstore.NormalizeFlowHostKey(pf.TargetAddress); targetKey != "" {
			matches := e.NodesByAddr[targetKey]
			if len(matches) == 1 && matches[0].ID != e.nodeID {
				nodeID := matches[0].ID
				route.LandingNodeID = &nodeID
				route.LandingNodeName = matches[0].Name
			} else if len(matches) == 0 {
				route.LandingMissing = true
			}
		} else {
			route.LandingMissing = true
		}
		return route
	}

	if entryID, ok := networkcap.ParseNetworkEntryTag(tag); ok {
		ruleID := entryID
		route := nodeFlowRoute{
			Kind:          "network_entry",
			InboundTag:    tag,
			RuleID:        &ruleID,
			RuleName:      fmt.Sprintf("转发入口 #%d", entryID),
			OutboundLabel: outbound,
		}
		var parentEndpointID uint
		if ep, found := e.ForwardEntries[entryID]; found && ep.NodeID == e.nodeID {
			if strings.TrimSpace(ep.Name) != "" {
				route.RuleName = ep.Name
			}
			route.ListenAddress = ep.ListenAddress
			route.ListenPort = ep.Port
			if ep.ParentProtocolID != nil {
				parentEndpointID = *ep.ParentProtocolID
			}
		} else if entry, found := e.LegacyEntries[entryID]; found && entry.NodeID == e.nodeID {
			if strings.TrimSpace(entry.Name) != "" {
				route.RuleName = entry.Name
			}
			route.ListenAddress = entry.ListenAddress
			route.ListenPort = entry.Port
			parentEndpointID = entry.EndpointID
		} else {
			route.RuleMissing = true
			route.Label = fmt.Sprintf("转发入口 #%d（规则已变更或删除）", entryID)
			return route
		}

		if parentEndpointID != 0 {
			if landingEp, ok := e.EndpointsByID[parentEndpointID]; ok {
				epID := landingEp.ID
				route.LandingEndpointID = &epID
				route.LandingEndpoint = landingEp.Name
				route.Protocol = landingEp.Protocol
				route.TargetAddress = landingEp.Address
				route.TargetPort = landingEp.Port
				if landingNode, ok := e.NodesByID[landingEp.NodeID]; ok && landingNode.LifecycleStatus != "archived" {
					nodeID := landingNode.ID
					route.LandingNodeID = &nodeID
					route.LandingNodeName = landingNode.Name
				} else {
					route.LandingMissing = true
				}
			} else {
				route.LandingMissing = true
			}
		} else {
			route.LandingMissing = true
		}

		if route.LandingNodeName != "" {
			route.Label = fmt.Sprintf("%s (:%d) → 落地节点「%s」", route.RuleName, route.ListenPort, route.LandingNodeName)
		} else if route.TargetAddress != "" && route.TargetPort > 0 {
			route.Label = fmt.Sprintf("%s (:%d) → %s:%d", route.RuleName, route.ListenPort, route.TargetAddress, route.TargetPort)
		} else {
			route.Label = fmt.Sprintf("%s (:%d)", route.RuleName, route.ListenPort)
		}
		return route
	}

	if epID, ok := metering.IngressEndpoint(tag); ok {
		ruleID := epID
		route := nodeFlowRoute{
			Kind:          "protocol_endpoint",
			InboundTag:    tag,
			RuleID:        &ruleID,
			RuleName:      fmt.Sprintf("协议服务 #%d", epID),
			OutboundLabel: outbound,
		}
		if ep, found := e.EndpointsByID[epID]; found && ep.NodeID == e.nodeID {
			route.RuleName = ep.Name
			route.Protocol = ep.Protocol
			route.ListenAddress = ep.ListenAddress
			route.ListenPort = ep.Port
			route.Label = fmt.Sprintf("%s（%s :%d）", ep.Name, strings.ToUpper(ep.Protocol), ep.Port)
		} else {
			route.RuleMissing = true
			route.Label = fmt.Sprintf("协议服务 #%d（配置已变更或删除）", epID)
		}
		if flow.Destination != nil {
			route.TargetAddress = firstNonEmpty(flow.Destination.Domain, flow.Destination.Host, flow.Destination.IP)
			route.TargetPort = int(flow.Destination.Port)
		}
		return route
	}

	label := tag
	if label == "" {
		label = "未知入站"
	}
	route := nodeFlowRoute{
		Kind:          "unknown",
		Label:         label,
		InboundTag:    tag,
		OutboundLabel: outbound,
	}
	if flow.Destination != nil {
		route.TargetAddress = firstNonEmpty(flow.Destination.Domain, flow.Destination.Host, flow.Destination.IP)
		route.TargetPort = int(flow.Destination.Port)
	}
	return route
}

func (e *nodeFlowEnricher) resolveIdentity(flow zeroadapter.FlowRecord) nodeFlowIdentity {
	tag := strings.TrimSpace(flow.InboundTag)
	if networkcap.IsTunnelForwardTag(tag) {
		return nodeFlowIdentity{
			Status: "unauthenticated_forward",
			Label:  "仅转发，本机未认证用户",
			Reason: "该连接经由四层端口转发或入口转发进入，当前节点只做转发，用户可能在落地节点认证。",
		}
	}

	rawToken := extractRawFlowAuthToken(flow.Auth)
	if rawToken == "" {
		return nodeFlowIdentity{
			Status: "kernel_unreported",
			Label:  "内核未上报身份",
			Reason: "连接记录未包含内核上报的认证标识，可能为未认证入站、握手尚未完成或当前内核版本未输出认证字段。",
		}
	}

	hint := redactFlowToken(rawToken)
	flowTime := flowObservedTime(flow)
	candidates := narrowCredentialsByEndpointAndTime(e.matchCredentials(rawToken, tag), tag, flowTime)
	if len(candidates) == 0 {
		return nodeFlowIdentity{
			Status:         "credential_unmatched",
			Label:          "凭据未匹配",
			Reason:         "未找到与本节点、入站和连接时间相符的订阅凭据。可能是本地账号，或历史凭据已清理。",
			IdentifierHint: hint,
		}
	}

	type ownerKey struct {
		userID uint
		subID  uint
	}
	grouped := map[ownerKey][]model.ProtocolCredential{}
	for _, cred := range candidates {
		key := ownerKey{userID: cred.UserID, subID: cred.SubscriptionID}
		grouped[key] = append(grouped[key], cred)
	}

	if len(grouped) > 1 {
		return nodeFlowIdentity{
			Status:         "ambiguous",
			Label:          "凭据存在歧义",
			Reason:         fmt.Sprintf("同一认证标识在当前节点匹配到 %d 条不同账号/订阅记录，系统不做猜测归属。", len(grouped)),
			MatchedCount:   len(grouped),
			IdentifierHint: hint,
		}
	}

	var owner ownerKey
	var ownerCreds []model.ProtocolCredential
	for k, v := range grouped {
		owner = k
		ownerCreds = v
	}

	if !e.canViewIdentity {
		return nodeFlowIdentity{
			Status:         "unauthorized",
			Label:          "无权查看账号信息",
			Reason:         "已确认该连接属于面板订阅凭据，但当前会话无权查看具体账号与订阅详情。",
			IdentifierHint: hint,
		}
	}

	userID := owner.userID
	subID := owner.subID
	alias := fmt.Sprintf("账号 #%d", userID)
	if user, ok := e.UsersByID[userID]; ok {
		alias = firstNonEmpty(user.AccountName, user.Email, alias)
	}
	planName := ""
	if sub, ok := e.SubsByID[subID]; ok {
		if plan, ok := e.PlansByID[sub.PlanID]; ok {
			planName = plan.Name
		}
	}

	credState, status, reason := classifyMatchedCredentials(ownerCreds, flowTime, e.SubsWithActive[subID])
	label := alias
	if subID != 0 {
		label = fmt.Sprintf("%s · 订阅 #%d", alias, subID)
	}

	identity := nodeFlowIdentity{
		Status:          status,
		Label:           label,
		Reason:          reason,
		AccountAlias:    alias,
		PlanName:        planName,
		CredentialState: credState,
		IdentifierHint:  hint,
	}
	if userID != 0 {
		identity.UserID = &userID
	}
	if subID != 0 {
		identity.SubscriptionID = &subID
	}
	return identity
}

func (e *nodeFlowEnricher) matchCredentials(rawToken, inboundTag string) []model.ProtocolCredential {
	if strings.HasPrefix(rawToken, "sp1:") {
		binding, err := entitlements.ParseCredentialBinding(rawToken)
		if err != nil || binding.NodeID != e.nodeID {
			return nil
		}
		if epID, managed := metering.IngressEndpoint(inboundTag); managed && epID != binding.EndpointID {
			return nil
		}
		root, ok := e.CredsByID[binding.CredentialID]
		if !ok || root.MaterialVersion != entitlements.CredentialMaterialVersion {
			return nil
		}
		if err := credentialstore.VerifyMaterialBinding(root, e.nodeID, rawToken); err != nil {
			return nil
		}
		bound := root
		bound.NodeID = e.nodeID
		bound.ProtocolEndpointID = binding.EndpointID
		return []model.ProtocolCredential{bound}
	}
	return e.CredsByToken[rawToken]
}

func narrowCredentialsByEndpointAndTime(candidates []model.ProtocolCredential, inboundTag string, flowTime time.Time) []model.ProtocolCredential {
	// One identifier can be reused across inbounds or credential rotations.
	// Never fall back to an owner contradicted by the observed connection.
	const skew = 5 * time.Minute
	matches := make([]model.ProtocolCredential, 0, len(candidates))
	for _, cand := range candidates {
		if metering.ValidateCredentialIngress(inboundTag, cand.ProtocolEndpointID) != nil {
			continue
		}
		if !flowTime.IsZero() {
			if !cand.CreatedAt.IsZero() && flowTime.Add(skew).Before(cand.CreatedAt) {
				continue
			}
			if !cand.ExpiresAt.IsZero() && flowTime.After(cand.ExpiresAt.Add(skew)) {
				continue
			}
			if cand.CompatibilityUntil != nil && flowTime.After(cand.CompatibilityUntil.Add(skew)) {
				continue
			}
			if cand.RevokedAt != nil && flowTime.After(cand.RevokedAt.Add(skew)) &&
				(cand.CompatibilityUntil == nil || (cand.CompatibilityStartedAt != nil && flowTime.Add(skew).Before(*cand.CompatibilityStartedAt))) {
				continue
			}
		}
		matches = append(matches, cand)
	}
	return matches
}

func classifyMatchedCredentials(creds []model.ProtocolCredential, flowTime time.Time, subHasActive bool) (credState, status, reason string) {
	now := flowTime
	if now.IsZero() {
		now = time.Now().UTC()
	}
	hasRevoked := false
	hasExpired := false
	for _, cred := range creds {
		isRevoked := cred.RevokedAt != nil || strings.EqualFold(cred.Status, "revoked")
		isExpired := !cred.ExpiresAt.IsZero() && now.After(cred.ExpiresAt)
		if !isRevoked && !isExpired && (cred.Status == "" || strings.EqualFold(cred.Status, "active")) {
			return "active", "resolved", "已按当前节点与可信认证凭据唯一匹配。"
		}
		if isRevoked {
			hasRevoked = true
		} else if isExpired {
			hasExpired = true
		}
	}
	if hasRevoked {
		if subHasActive {
			return "rotated", "revoked", "该连接使用的是已轮换的旧凭据，已按节点历史凭据唯一关联到原订阅。"
		}
		return "revoked", "revoked", "该连接使用的是已撤销凭据，已按节点历史凭据唯一关联到原订阅。"
	}
	if hasExpired {
		return "expired", "resolved", "该连接使用的是已过期凭据，已按节点历史凭据唯一关联到原订阅。"
	}
	return "active", "resolved", "已按当前节点与可信认证凭据唯一匹配。"
}

func (e *nodeFlowEnricher) resolveSourceMatch(source *zeroadapter.FlowSource) *nodeFlowSourceMatch {
	if source == nil || strings.TrimSpace(source.IP) == "" {
		return nil
	}
	key := flowstore.NormalizeFlowHostKey(source.IP)
	if key == "" {
		return nil
	}
	matches := e.NodesByAddr[key]
	if len(matches) == 0 {
		return nil
	}
	if len(matches) == 1 {
		nodeID := matches[0].ID
		return &nodeFlowSourceMatch{
			Kind:     "known_node",
			NodeID:   &nodeID,
			NodeName: matches[0].Name,
			Label:    fmt.Sprintf("来源地址匹配节点「%s」", matches[0].Name),
			Note:     "该来源 IP 与面板已登记节点地址一致，可能来自前置转发节点或共享出口，不能直接推断终端用户。",
		}
	}
	names := make([]string, 0, len(matches))
	for _, m := range matches {
		names = append(names, m.Name)
	}
	return &nodeFlowSourceMatch{
		Kind:  "known_node",
		Label: fmt.Sprintf("来源地址匹配 %d 个已知节点（%s）", len(matches), strings.Join(names, "、")),
		Note:  "多个已登记节点共享此地址，系统不按来源 IP 猜测归属。",
	}
}

func extractRawFlowAuthToken(auth *zeroadapter.FlowAuth) string {
	if auth == nil {
		return ""
	}
	return firstNonEmpty(auth.PrincipalKey, auth.Principal, auth.User)
}

func redactFlowAuth(auth *zeroadapter.FlowAuth) *zeroadapter.FlowAuth {
	if auth == nil {
		return nil
	}
	redacted := &zeroadapter.FlowAuth{
		Scheme:       auth.Scheme,
		PrincipalKey: redactFlowToken(auth.PrincipalKey),
		Principal:    redactFlowToken(auth.Principal),
		User:         redactFlowToken(auth.User),
	}
	if redacted.Scheme == "" && redacted.PrincipalKey == "" && redacted.Principal == "" && redacted.User == "" {
		return nil
	}
	return redacted
}

func redactFlowToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	runes := []rune(trimmed)
	if len(runes) <= 6 {
		return "•••"
	}
	if len(runes) <= 12 {
		return string(runes[:2]) + "…" + string(runes[len(runes)-2:])
	}
	return string(runes[:6]) + "…" + string(runes[len(runes)-4:])
}

func flowObservedTime(flow zeroadapter.FlowRecord) time.Time {
	for _, ts := range []*int64{flow.StartedAtUnixMS, flow.UpdatedAtUnixMS, flow.ClosedAtUnixMS} {
		if ts != nil && *ts > 0 {
			return time.UnixMilli(*ts).UTC()
		}
	}
	return time.Time{}
}

func filterEnrichedFlows(flows []nodeFlowItem, inboundFilter, userFilter string, subscriptionFilter uint) []nodeFlowItem {
	if inboundFilter == "" && userFilter == "" && subscriptionFilter == 0 {
		return flows
	}
	inNeedle := strings.ToLower(strings.TrimSpace(inboundFilter))
	userNeedle := strings.ToLower(strings.TrimSpace(userFilter))
	out := make([]nodeFlowItem, 0, len(flows))
	for _, flow := range flows {
		if inNeedle != "" {
			matched := strings.Contains(strings.ToLower(flow.InboundTag), inNeedle) ||
				strings.Contains(strings.ToLower(flow.Route.RuleName), inNeedle) ||
				strings.Contains(strings.ToLower(flow.Route.Label), inNeedle)
			if !matched {
				continue
			}
		}
		if subscriptionFilter != 0 {
			if flow.Identity.SubscriptionID == nil || *flow.Identity.SubscriptionID != subscriptionFilter {
				continue
			}
		}
		if userNeedle != "" {
			matched := strings.Contains(strings.ToLower(flow.Identity.AccountAlias), userNeedle) ||
				strings.Contains(strings.ToLower(flow.Identity.Label), userNeedle) ||
				strings.Contains(strings.ToLower(flow.Identity.PlanName), userNeedle)
			if !matched && flow.Identity.UserID != nil && strconv.FormatUint(uint64(*flow.Identity.UserID), 10) == userNeedle {
				matched = true
			}
			if !matched && flow.Identity.SubscriptionID != nil && strconv.FormatUint(uint64(*flow.Identity.SubscriptionID), 10) == userNeedle {
				matched = true
			}
			if !matched {
				continue
			}
		}
		out = append(out, flow)
	}
	return out
}
