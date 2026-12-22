// Package flowstore loads the routing and account facts for a batch of node flows.
package flowstore

import (
	"context"
	"net"
	"net/netip"
	"strings"

	"github.com/zerodenet/zboard/backend/internal/capabilities/entitlements"
	"github.com/zerodenet/zboard/backend/internal/capabilities/metering"
	networkcap "github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

// Key contains only the fields needed for a lookup. AuthToken must not be logged.
type Key struct {
	InboundTag string
	AuthToken  string
}

type Facts struct {
	NodesByID      map[uint]FlowNodeRef
	NodesByAddr    map[string][]FlowNodeRef
	PortForwards   map[uint]model.PortForward
	ForwardEntries map[uint]model.ProtocolEndpoint
	LegacyEntries  map[uint]model.NetworkEntry
	EndpointsByID  map[uint]model.ProtocolEndpoint
	CredsByID      map[uint]model.ProtocolCredential
	CredsByToken   map[string][]model.ProtocolCredential
	UsersByID      map[uint]model.User
	SubsByID       map[uint]model.Subscription
	PlansByID      map[uint]model.Plan
	SubsWithActive map[uint]bool
}

type FlowNodeRef struct {
	ID              uint
	Name            string
	Address         string
	SSHHost         string
	LifecycleStatus string
}

func Load(ctx context.Context, db *gorm.DB, nodeID uint, canViewIdentity bool, flows []Key) Facts {
	if db == nil || len(flows) == 0 {
		return Facts{}
	}
	e := Facts{
		NodesByID:      make(map[uint]FlowNodeRef),
		NodesByAddr:    make(map[string][]FlowNodeRef),
		PortForwards:   make(map[uint]model.PortForward),
		ForwardEntries: make(map[uint]model.ProtocolEndpoint),
		LegacyEntries:  make(map[uint]model.NetworkEntry),
		EndpointsByID:  make(map[uint]model.ProtocolEndpoint),
		CredsByID:      make(map[uint]model.ProtocolCredential),
		CredsByToken:   make(map[string][]model.ProtocolCredential),
		UsersByID:      make(map[uint]model.User),
		SubsByID:       make(map[uint]model.Subscription),
		PlansByID:      make(map[uint]model.Plan),
		SubsWithActive: make(map[uint]bool),
	}
	// 1. Load active/non-archived nodes once for source IP and landing node matching.
	var nodeRows []FlowNodeRef
	_ = db.WithContext(ctx).Table("nodes").
		Select("id, name, address, ssh_host, lifecycle_status").
		Where("lifecycle_status <> ?", "archived").
		Scan(&nodeRows).Error
	for _, row := range nodeRows {
		e.NodesByID[row.ID] = row
		seenAddr := map[string]struct{}{}
		for _, candidate := range []string{row.Address, row.SSHHost} {
			if norm := NormalizeFlowHostKey(candidate); norm != "" {
				if _, dup := seenAddr[norm]; !dup {
					seenAddr[norm] = struct{}{}
					e.NodesByAddr[norm] = append(e.NodesByAddr[norm], row)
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
		rawToken := flow.AuthToken
		if rawToken == "" {
			continue
		}
		if strings.HasPrefix(rawToken, "sp1:") {
			if binding, err := entitlements.ParseCredentialBinding(rawToken); err == nil && binding.NodeID == nodeID && binding.CredentialID != 0 {
				sp1CredIDSet[binding.CredentialID] = struct{}{}
			}
			continue
		}
		if _, seen := legacyTokenSet[rawToken]; !seen {
			legacyTokenSet[rawToken] = struct{}{}
			digest := entitlements.RetiredPrincipalHash(nodeID, rawToken)
			legacyDigestToTokens[digest] = append(legacyDigestToTokens[digest], rawToken)
		}
	}

	// 3. Batch load port forwards.
	if len(pfIDSet) > 0 {
		var pfs []model.PortForward
		_ = db.WithContext(ctx).Where("id IN ?", uintSetKeys(pfIDSet)).Find(&pfs).Error
		for _, pf := range pfs {
			e.PortForwards[pf.ID] = pf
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
			e.ForwardEntries[ep.ID] = ep
			if ep.LegacyEntryID != nil && *ep.LegacyEntryID != 0 {
				e.ForwardEntries[*ep.LegacyEntryID] = ep
			}
			if ep.ParentProtocolID != nil && *ep.ParentProtocolID != 0 {
				endpointIDSet[*ep.ParentProtocolID] = struct{}{}
			}
		}
		var legacy []model.NetworkEntry
		_ = db.WithContext(ctx).Where("id IN ?", entryIDs).Find(&legacy).Error
		for _, entry := range legacy {
			e.LegacyEntries[entry.ID] = entry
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
			e.EndpointsByID[ep.ID] = ep
			if ep.NodeID != 0 {
				if _, ok := e.NodesByID[ep.NodeID]; !ok {
					missingNodeIDs[ep.NodeID] = struct{}{}
				}
			}
		}
		if len(missingNodeIDs) > 0 {
			var extraNodes []FlowNodeRef
			_ = db.WithContext(ctx).Table("nodes").
				Select("id, name, address, ssh_host, lifecycle_status").
				Where("id IN ?", uintSetKeys(missingNodeIDs)).
				Scan(&extraNodes).Error
			for _, row := range extraNodes {
				e.NodesByID[row.ID] = row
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
			e.CredsByID[root.ID] = root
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
				nodeID, tokens, digests, digests, digests).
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
				e.CredsByToken[tok] = append(e.CredsByToken[tok], row)
			}
		}
	}

	// 7. Batch load users, subscriptions, plans, and active-credential presence (for rotation status).
	if canViewIdentity && len(userIDSet) > 0 {
		var users []model.User
		_ = db.WithContext(ctx).Unscoped().
			Select("id, account_name, email, status").
			Where("id IN ?", uintSetKeys(userIDSet)).
			Find(&users).Error
		for _, user := range users {
			e.UsersByID[user.ID] = user
		}
	}
	if canViewIdentity && len(subIDSet) > 0 {
		subIDs := uintSetKeys(subIDSet)
		var subs []model.Subscription
		_ = db.WithContext(ctx).
			Select("id, user_id, plan_id, status").
			Where("id IN ?", subIDs).
			Find(&subs).Error
		planIDSet := map[uint]struct{}{}
		for _, sub := range subs {
			e.SubsByID[sub.ID] = sub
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
				e.PlansByID[plan.ID] = plan
			}
		}
		var activeSubIDs []uint
		_ = db.WithContext(ctx).Model(&model.ProtocolCredential{}).
			Distinct("subscription_id").
			Where("subscription_id IN ? AND revoked_at IS NULL AND status = ?", subIDs, "active").
			Pluck("subscription_id", &activeSubIDs).Error
		for _, sid := range activeSubIDs {
			e.SubsWithActive[sid] = true
		}
	}
	return e
}

func NormalizeFlowHostKey(raw string) string {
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

func uintSetKeys(m map[uint]struct{}) []uint {
	out := make([]uint, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
