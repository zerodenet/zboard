package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/credentialstore"
	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/capabilities/entitlements"
	"github.com/zerodenet/zboard/backend/internal/capabilities/metering"
	networkcap "github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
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
	nodesByID       map[uint]flowNodeRef
	nodesByAddr     map[string][]flowNodeRef
	portForwards    map[uint]model.PortForward
	forwardEntries  map[uint]model.ProtocolEndpoint
	legacyEntries   map[uint]model.NetworkEntry
	endpointsByID   map[uint]model.ProtocolEndpoint
	credsByID       map[uint]model.ProtocolCredential
	credsByToken    map[string][]model.ProtocolCredential
	usersByID       map[uint]model.User
	subsByID        map[uint]model.Subscription
	plansByID       map[uint]model.Plan
	subsWithActive  map[uint]bool
}

type flowNodeRef struct {
	ID              uint
	Name            string
	Address         string
	SSHHost         string
	LifecycleStatus string
}

func canViewFlowAccountIdentity(claims authClaims) bool {
	return claims.IsAdmin && claims.UserID > 0
}

func enrichNodeFlows(ctx context.Context, db *gorm.DB, node model.Node, canViewIdentity bool, active, recent []zeroadapter.FlowRecord) ([]nodeFlowItem, []nodeFlowItem) {
	enricher := &nodeFlowEnricher{
		nodeID:          node.ID,
		canViewIdentity: canViewIdentity,
		nodesByID:       make(map[uint]flowNodeRef),
		nodesByAddr:     make(map[string][]flowNodeRef),
		portForwards:    make(map[uint]model.PortForward),
		forwardEntries:  make(map[uint]model.ProtocolEndpoint),
		legacyEntries:   make(map[uint]model.NetworkEntry),
		endpointsByID:   make(map[uint]model.ProtocolEndpoint),
		credsByID:       make(map[uint]model.ProtocolCredential),
		credsByToken:    make(map[string][]model.ProtocolCredential),
		usersByID:       make(map[uint]model.User),
		subsByID:        make(map[uint]model.Subscription),
		plansByID:       make(map[uint]model.Plan),
		subsWithActive:  make(map[uint]bool),
	}

	allFlows := make([]zeroadapter.FlowRecord, 0, len(active)+len(recent))
	allFlows = append(allFlows, active...)
	allFlows = append(allFlows, recent...)
	if db != nil && len(allFlows) > 0 {
		enricher.loadBatch(ctx, db, allFlows)
	}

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

func (e *nodeFlowEnricher) loadBatch(ctx context.Context, db *gorm.DB, flows []zeroadapter.FlowRecord) {
	// 1. Load active/non-archived nodes once for source IP and landing node matching.
	var nodeRows []flowNodeRef
	_ = db.WithContext(ctx).Table("nodes").
		Select("id, name, address, ssh_host, lifecycle_status").
		Where("lifecycle_status <> ?", "archived").
		Scan(&nodeRows).Error
	for _, row := range nodeRows {
		e.nodesByID[row.ID] = row
		seenAddr := map[string]struct{}{}
		for _, candidate := range []string{row.Address, row.SSHHost} {
			if norm := normalizeFlowHostKey(candidate); norm != "" {
				if _, dup := seenAddr[norm]; !dup {
					seenAddr[norm] = struct{}{}
					e.nodesByAddr[norm] = append(e.nodesByAddr[norm], row)
				}
			}
		}
	}

	// 2. Collect inbound rule IDs and raw auth identifiers across all flows.
	pfIDSet := map[uint]struct{}{}
	entryIDSet := map[uint]struct{}{}
	endpointIDSet := map[uint]struct{}{}
	sp1CredIDSet := map[uint]struct{}{}
	legacyTokenSet := map[string]struct{}{}
	legacyDigestToTokens := map[string][]string{}

	for _, flow := range flows {
		tag := strings.TrimSpace(flow.InboundTag)
		if id, ok := networkcap.ParsePortForwardTag(tag); ok {
			pfIDSet[id] = struct{}{}
		} else if id, ok := networkcap.ParseNetworkEntryTag(tag); ok {
			entryIDSet[id] = struct{}{}
		} else if id, ok := metering.IngressEndpoint(tag); ok {
			endpointIDSet[id] = struct{}{}
		}
		if networkcap.IsTunnelForwardTag(tag) {
			continue
		}
		rawToken := extractRawFlowAuthToken(flow.Auth)
		if rawToken == "" {
			continue
		}
		if strings.HasPrefix(rawToken, "sp1:") {
			if binding, err := entitlements.ParseCredentialBinding(rawToken); err == nil && binding.NodeID == e.nodeID && binding.CredentialID != 0 {
				sp1CredIDSet[binding.CredentialID] = struct{}{}
			}
			continue
		}
		if _, seen := legacyTokenSet[rawToken]; !seen {
			legacyTokenSet[rawToken] = struct{}{}
			digest := entitlements.RetiredPrincipalHash(e.nodeID, rawToken)
			legacyDigestToTokens[digest] = append(legacyDigestToTokens[digest], rawToken)
		}
	}

	// 3. Batch load port forwards.
	if len(pfIDSet) > 0 {
		var pfs []model.PortForward
		_ = db.WithContext(ctx).Where("id IN ?", uintSetKeys(pfIDSet)).Find(&pfs).Error
		for _, pf := range pfs {
			e.portForwards[pf.ID] = pf
		}
	}

	// 4. Batch load network entries (both unified protocol_endpoints forward rows and legacy network_entries).
	if len(entryIDSet) > 0 {
		entryIDs := uintSetKeys(entryIDSet)
		var forwardEps []model.ProtocolEndpoint
		_ = db.WithContext(ctx).Unscoped().
			Where("service_kind = ? AND (id IN ? OR legacy_entry_id IN ?)", "forward", entryIDs, entryIDs).
			Find(&forwardEps).Error
		for _, ep := range forwardEps {
			e.forwardEntries[ep.ID] = ep
			if ep.LegacyEntryID != nil && *ep.LegacyEntryID != 0 {
				e.forwardEntries[*ep.LegacyEntryID] = ep
			}
			if ep.ParentProtocolID != nil && *ep.ParentProtocolID != 0 {
				endpointIDSet[*ep.ParentProtocolID] = struct{}{}
			}
		}
		var legacy []model.NetworkEntry
		_ = db.WithContext(ctx).Where("id IN ?", entryIDs).Find(&legacy).Error
		for _, entry := range legacy {
			e.legacyEntries[entry.ID] = entry
			if entry.EndpointID != 0 {
				endpointIDSet[entry.EndpointID] = struct{}{}
			}
		}
	}

	// 5. Batch load protocol endpoints (inbounds + landing endpoints).
	if len(endpointIDSet) > 0 {
		var eps []model.ProtocolEndpoint
		_ = db.WithContext(ctx).Unscoped().Where("id IN ?", uintSetKeys(endpointIDSet)).Find(&eps).Error
		missingNodeIDs := map[uint]struct{}{}
		for _, ep := range eps {
			e.endpointsByID[ep.ID] = ep
			if ep.NodeID != 0 {
				if _, ok := e.nodesByID[ep.NodeID]; !ok {
					missingNodeIDs[ep.NodeID] = struct{}{}
				}
			}
		}
		if len(missingNodeIDs) > 0 {
			var extraNodes []flowNodeRef
			_ = db.WithContext(ctx).Table("nodes").
				Select("id, name, address, ssh_host, lifecycle_status").
				Where("id IN ?", uintSetKeys(missingNodeIDs)).
				Scan(&extraNodes).Error
			for _, row := range extraNodes {
				e.nodesByID[row.ID] = row
			}
		}
	}

	// 6. Batch load credentials (sp1 roots + node-scoped legacy/rotated/digest matches).
	userIDSet := map[uint]struct{}{}
	subIDSet := map[uint]struct{}{}
	recordCredUsers := func(c model.ProtocolCredential) {
		if c.UserID != 0 {
			userIDSet[c.UserID] = struct{}{}
		}
		if c.SubscriptionID != 0 {
			subIDSet[c.SubscriptionID] = struct{}{}
		}
	}

	if len(sp1CredIDSet) > 0 {
		var roots []model.ProtocolCredential
		_ = db.WithContext(ctx).Where("id IN ?", uintSetKeys(sp1CredIDSet)).Find(&roots).Error
		for _, root := range roots {
			e.credsByID[root.ID] = root
			recordCredUsers(root)
		}
	}

	if len(legacyTokenSet) > 0 {
		tokens := make([]string, 0, len(legacyTokenSet))
		for token := range legacyTokenSet {
			tokens = append(tokens, token)
		}
		digests := make([]string, 0, len(legacyDigestToTokens))
		for digest := range legacyDigestToTokens {
			digests = append(digests, digest)
		}
		var rows []model.ProtocolCredential
		_ = db.WithContext(ctx).
			Where("node_id = ? AND (principal_key IN ? OR principal_digest IN ? OR secret_principal_digest IN ? OR retired_principal_hash IN ?)",
				e.nodeID, tokens, digests, digests, digests).
			Find(&rows).Error
		for _, row := range rows {
			recordCredUsers(row)
			matchedTokens := map[string]struct{}{}
			if _, ok := legacyTokenSet[row.PrincipalKey]; ok {
				matchedTokens[row.PrincipalKey] = struct{}{}
			}
			for _, digest := range []string{row.PrincipalDigest, row.SecretPrincipalDigest, row.RetiredPrincipalHash} {
				if digest == "" {
					continue
				}
				for _, tok := range legacyDigestToTokens[digest] {
					matchedTokens[tok] = struct{}{}
				}
			}
			for tok := range matchedTokens {
				e.credsByToken[tok] = append(e.credsByToken[tok], row)
			}
		}
	}

	// 7. Batch load users, subscriptions, plans, and active-credential presence (for rotation status).
	if e.canViewIdentity && len(userIDSet) > 0 {
		var users []model.User
		_ = db.WithContext(ctx).Unscoped().
			Select("id, account_name, email, status").
			Where("id IN ?", uintSetKeys(userIDSet)).
			Find(&users).Error
		for _, user := range users {
			e.usersByID[user.ID] = user
		}
	}
	if e.canViewIdentity && len(subIDSet) > 0 {
		subIDs := uintSetKeys(subIDSet)
		var subs []model.Subscription
		_ = db.WithContext(ctx).
			Select("id, user_id, plan_id, status").
			Where("id IN ?", subIDs).
			Find(&subs).Error
		planIDSet := map[uint]struct{}{}
		for _, sub := range subs {
			e.subsByID[sub.ID] = sub
			if sub.PlanID != 0 {
				planIDSet[sub.PlanID] = struct{}{}
			}
		}
		if len(planIDSet) > 0 {
			var plans []model.Plan
			_ = db.WithContext(ctx).
				Select("id, name").
				Where("id IN ?", uintSetKeys(planIDSet)).
				Find(&plans).Error
			for _, plan := range plans {
				e.plansByID[plan.ID] = plan
			}
		}
		var activeSubIDs []uint
		_ = db.WithContext(ctx).Model(&model.ProtocolCredential{}).
			Distinct("subscription_id").
			Where("subscription_id IN ? AND revoked_at IS NULL AND status = ?", subIDs, "active").
			Pluck("subscription_id", &activeSubIDs).Error
		for _, sid := range activeSubIDs {
			e.subsWithActive[sid] = true
		}
	}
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
	outbound := firstNonEmpty(flow.OutboundTag, flow.RuleAction, "direct")

	if pfID, ok := networkcap.ParsePortForwardTag(tag); ok {
		ruleID := pfID
		route := nodeFlowRoute{
			Kind:          "port_forward",
			InboundTag:    tag,
			RuleID:        &ruleID,
			RuleName:      fmt.Sprintf("端口转发 #%d", pfID),
			OutboundLabel: outbound,
		}
		pf, found := e.portForwards[pfID]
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

		if targetKey := normalizeFlowHostKey(pf.TargetAddress); targetKey != "" {
			matches := e.nodesByAddr[targetKey]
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
		if ep, found := e.forwardEntries[entryID]; found && ep.NodeID == e.nodeID {
			if strings.TrimSpace(ep.Name) != "" {
				route.RuleName = ep.Name
			}
			route.ListenAddress = ep.ListenAddress
			route.ListenPort = ep.Port
			if ep.ParentProtocolID != nil {
				parentEndpointID = *ep.ParentProtocolID
			}
		} else if entry, found := e.legacyEntries[entryID]; found && entry.NodeID == e.nodeID {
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
			if landingEp, ok := e.endpointsByID[parentEndpointID]; ok {
				epID := landingEp.ID
				route.LandingEndpointID = &epID
				route.LandingEndpoint = landingEp.Name
				route.Protocol = landingEp.Protocol
				route.TargetAddress = landingEp.Address
				route.TargetPort = landingEp.Port
				if landingNode, ok := e.nodesByID[landingEp.NodeID]; ok && landingNode.LifecycleStatus != "archived" {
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
		if ep, found := e.endpointsByID[epID]; found {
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
			Reason: "该连接经由四层端口转发或入口转发进入，当前节点不解析用户凭据；最终用户认证发生在落地节点。",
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
	candidates := e.matchCredentials(rawToken, tag)
	if len(candidates) == 0 {
		return nodeFlowIdentity{
			Status:         "credential_unmatched",
			Label:          "凭据未匹配",
			Reason:         "内核上报了认证标识，但未在当前节点匹配到面板订阅凭据（可能已清理、轮换前未建索引，或为节点本地静态账号）。",
			IdentifierHint: hint,
		}
	}

	flowTime := flowObservedTime(flow)
	candidates = narrowCredentialsByEndpointAndTime(candidates, tag, flowTime)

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
	if user, ok := e.usersByID[userID]; ok {
		alias = firstNonEmpty(user.AccountName, user.Email, alias)
	}
	planName := ""
	if sub, ok := e.subsByID[subID]; ok {
		if plan, ok := e.plansByID[sub.PlanID]; ok {
			planName = plan.Name
		}
	}

	credState, status, reason := classifyMatchedCredentials(ownerCreds, flowTime, e.subsWithActive[subID])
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
		root, ok := e.credsByID[binding.CredentialID]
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
	return e.credsByToken[rawToken]
}

func narrowCredentialsByEndpointAndTime(candidates []model.ProtocolCredential, inboundTag string, flowTime time.Time) []model.ProtocolCredential {
	if len(candidates) <= 1 {
		return candidates
	}
	if epID, managed := metering.IngressEndpoint(inboundTag); managed {
		byEndpoint := make([]model.ProtocolCredential, 0, len(candidates))
		for _, cand := range candidates {
			if cand.ProtocolEndpointID == epID {
				byEndpoint = append(byEndpoint, cand)
			}
		}
		if len(byEndpoint) > 0 {
			candidates = byEndpoint
		}
	}
	if len(candidates) <= 1 || flowTime.IsZero() {
		return candidates
	}
	const skew = 5 * time.Minute
	byTime := make([]model.ProtocolCredential, 0, len(candidates))
	for _, cand := range candidates {
		if !cand.CreatedAt.IsZero() && flowTime.Add(skew).Before(cand.CreatedAt) {
			continue
		}
		if cand.RevokedAt != nil && flowTime.After(cand.RevokedAt.Add(skew)) {
			if cand.CompatibilityUntil == nil || flowTime.After(cand.CompatibilityUntil.Add(skew)) {
				continue
			}
		}
		byTime = append(byTime, cand)
	}
	if len(byTime) > 0 {
		return byTime
	}
	return candidates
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
	key := normalizeFlowHostKey(source.IP)
	if key == "" {
		return nil
	}
	matches := e.nodesByAddr[key]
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

func normalizeFlowHostKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		trimmed = host
	}
	trimmed = strings.TrimSuffix(strings.Trim(trimmed, "[]"), ".")
	if addr, err := netip.ParseAddr(trimmed); err == nil {
		return addr.Unmap().String()
	}
	return strings.ToLower(trimmed)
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

func uintSetKeys(m map[uint]struct{}) []uint {
	out := make([]uint, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
