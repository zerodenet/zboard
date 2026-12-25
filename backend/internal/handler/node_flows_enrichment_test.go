package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/capabilities/entitlements"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestNodePageKernelVersionFilterAndFailurePreservation(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token

	nodeA := model.Node{
		Name:      "edge-build-a",
		Region:    "HK",
		Address:   "203.0.113.10",
		Config:    "{}",
		IsEnabled: true,
		Version:   "0.0.3-dev.202612180100",
	}
	nodeB := model.Node{
		Name:      "edge-build-b",
		Region:    "JP",
		Address:   "203.0.113.20",
		Config:    "{}",
		IsEnabled: true,
		Version:   "0.0.3-dev.202612191457",
	}
	if err := h.db.Create(&nodeA).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Create(&nodeB).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Create(&model.NodeKernelState{
		NodeID:           nodeA.ID,
		Status:           "healthy",
		Phase:            "idle",
		InstalledVersion: "0.0.3-dev.202612180100",
		ServiceStatus:    "active",
		ControlStatus:    "healthy",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Create(&model.NodeKernelState{
		NodeID:           nodeB.ID,
		Status:           "failed",
		Phase:            "rolled_back",
		InstalledVersion: "0.0.3-dev.202612191457",
		DesiredVersion:   "0.0.3-dev.202612200001",
		ServiceStatus:    "active",
		ControlStatus:    "healthy",
		LastError:        "download failed from https://cdn.example.com/zero?X-Amz-Signature=secret123",
	}).Error; err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes?paged=true&offset=0&limit=50&kernel_version=v0.0.3-dev.202612191457", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.NodeListHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct {
			Items []nodeListItem `json:"items"`
			Total int64          `json:"total"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Data.Total != 1 || len(env.Data.Items) != 1 {
		t.Fatalf("expected 1 node matching full dev build, got total=%d items=%d", env.Data.Total, len(env.Data.Items))
	}
	got := env.Data.Items[0]
	if got.ID != nodeB.ID {
		t.Fatalf("expected nodeB (%d), got %d", nodeB.ID, got.ID)
	}
	if got.Version != "0.0.3-dev.202612191457" {
		t.Fatalf("expected version on list item, got %q", got.Version)
	}
	if got.KernelState == nil || got.KernelState.DesiredVersion != "0.0.3-dev.202612200001" {
		t.Fatalf("expected desired_version on list item, got %+v", got.KernelState)
	}

	// Verify enrichModelKernelStateFromControlLink preserves failed upgrade state
	// while still marking service active & control healthy ("上次升级失败，旧版本仍运行").
	now := time.Now().UTC()
	enriched := enrichModelKernelStateFromControlLink(got.KernelState, nodeB.ID, nodeB.Version, zeroControlLinkStatus{
		Online:          true,
		Version:         "0.0.3-dev.202612191457",
		HealthUpdatedAt: &now,
	})
	if enriched.Status != "failed" || enriched.Phase != "rolled_back" {
		t.Fatalf("expected failed upgrade state to be preserved while old version runs, got %+v", enriched)
	}
	if enriched.ServiceStatus != "active" || enriched.ControlStatus != "healthy" {
		t.Fatalf("expected live control link to mark service active & control healthy, got %+v", enriched)
	}
}

func TestNodeFlowsRouteRequiresLocalEndpointAndReportedOutbound(t *testing.T) {
	e := nodeFlowEnricher{nodeID: 1}
	e.EndpointsByID = map[uint]model.ProtocolEndpoint{7: {NodeID: 2, Name: "another node"}}
	route := e.resolveRoute(zeroadapter.FlowRecord{InboundTag: "endpoint-7"})
	if !route.RuleMissing || route.RuleName == "another node" || route.OutboundLabel != "" {
		t.Fatalf("unexpected route for foreign endpoint or missing outbound: %+v", route)
	}
}

func TestNodeFlowsEnrichmentDistinguishesUsersForwardsAndMissingIdentity(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token

	entryNode := model.Node{Name: "香港入口", Region: "HK", Address: "198.51.100.10", Config: "{}", IsEnabled: true}
	landingNode := model.Node{Name: "日本落地", Region: "JP", Address: "198.51.100.20", Config: "{}", IsEnabled: true}
	if err := h.db.Create(&entryNode).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Create(&landingNode).Error; err != nil {
		t.Fatal(err)
	}

	userA := model.User{AccountName: "Alice", Email: "alice@example.com", Password: "x", Status: "active"}
	userB := model.User{AccountName: "Bob", Email: "bob@example.com", Password: "x", Status: "active"}
	if err := h.db.Create(&userA).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Create(&userB).Error; err != nil {
		t.Fatal(err)
	}

	group := model.NodeGroup{Name: "亚洲专线"}
	if err := h.db.Create(&group).Error; err != nil {
		t.Fatal(err)
	}
	plan := model.Plan{Name: "高速年付", Slug: "fast-annual-flows-test", NodeGroupID: group.ID, TrafficBytes: 1 << 40, IsActive: true}
	if err := h.db.Create(&plan).Error; err != nil {
		t.Fatal(err)
	}
	subA := model.Subscription{UserID: userA.ID, PlanID: plan.ID, NodeGroupID: group.ID, Status: "active", StartAt: time.Now().Add(-time.Hour), EndAt: time.Now().Add(24 * time.Hour)}
	subB := model.Subscription{UserID: userB.ID, PlanID: plan.ID, NodeGroupID: group.ID, Status: "active", StartAt: time.Now().Add(-time.Hour), EndAt: time.Now().Add(24 * time.Hour)}
	if err := h.db.Create(&subA).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Create(&subB).Error; err != nil {
		t.Fatal(err)
	}

	landingEp := model.ProtocolEndpoint{
		NodeID: landingNode.ID, ServiceKind: "listener", Name: "东京 VLESS", RuntimeKey: "rk-tokyo-vless",
		Protocol: "vless", Address: landingNode.Address, ListenAddress: "0.0.0.0", Port: 443, PublicPort: 443, IsActive: true,
	}
	if err := h.db.Create(&landingEp).Error; err != nil {
		t.Fatal(err)
	}
	landingEpAlt := model.ProtocolEndpoint{
		NodeID: landingNode.ID, ServiceKind: "listener", Name: "东京 Trojan", RuntimeKey: "rk-tokyo-trojan",
		Protocol: "trojan", Address: landingNode.Address, ListenAddress: "0.0.0.0", Port: 8443, PublicPort: 8443, IsActive: true,
	}
	if err := h.db.Create(&landingEpAlt).Error; err != nil {
		t.Fatal(err)
	}

	pf := model.PortForward{
		NodeID: entryNode.ID, ListenAddress: "0.0.0.0", Port: 20443,
		TargetAddress: landingNode.Address, TargetPort: 443, Enabled: true,
	}
	if err := h.db.Create(&pf).Error; err != nil {
		t.Fatal(err)
	}
	pfUnknownTarget := model.PortForward{
		NodeID: entryNode.ID, ListenAddress: "0.0.0.0", Port: 20444,
		TargetAddress: "203.0.113.99", TargetPort: 8443, Enabled: true,
	}
	if err := h.db.Create(&pfUnknownTarget).Error; err != nil {
		t.Fatal(err)
	}

	// Two distinct credentials on landingNode for Alice and Bob, plus a rotated credential for Alice,
	// and an ambiguous shared token that matches both Alice and Bob.
	aliceSecret := "alice-super-secret-uuid-1111"
	bobSecret := "bob-super-secret-uuid-2222"
	aliceOldSecret := "alice-rotated-old-secret-3333"
	ambiguousSecret := "shared-ambiguous-secret-4444"
	now := time.Now().UTC()
	revokedAt := now.Add(-10 * time.Minute)

	// Simulate rotation: create Alice's old credential first, revoke it (clearing current_scope), then create her new active credential.
	oldCred := model.ProtocolCredential{
		NodeID: landingNode.ID, UserID: userA.ID, SubscriptionID: subA.ID, ProtocolEndpointID: landingEp.ID,
		CredentialID: "cred-a-old", PrincipalKey: aliceOldSecret, RetiredPrincipalHash: entitlements.RetiredPrincipalHash(landingNode.ID, aliceOldSecret),
		Status: "revoked", RevokedAt: &revokedAt, CreatedAt: now.Add(-time.Hour),
	}
	if err := h.db.Create(&oldCred).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Model(&oldCred).Update("current_scope", nil).Error; err != nil {
		t.Fatal(err)
	}

	creds := []model.ProtocolCredential{
		{
			NodeID: landingNode.ID, UserID: userA.ID, SubscriptionID: subA.ID, ProtocolEndpointID: landingEp.ID,
			CredentialID: "cred-a", PrincipalKey: aliceSecret, PrincipalDigest: entitlements.RetiredPrincipalHash(landingNode.ID, aliceSecret),
			Status: "active",
		},
		{
			NodeID: landingNode.ID, UserID: userB.ID, SubscriptionID: subB.ID, ProtocolEndpointID: landingEp.ID,
			CredentialID: "cred-b", PrincipalKey: bobSecret, PrincipalDigest: entitlements.RetiredPrincipalHash(landingNode.ID, bobSecret),
			Status: "active",
		},
		{
			NodeID: landingNode.ID, UserID: userA.ID, SubscriptionID: subA.ID, ProtocolEndpointID: landingEpAlt.ID,
			CredentialID: "cred-amb-a", PrincipalKey: "pk-amb-a", SecretPrincipalDigest: entitlements.RetiredPrincipalHash(landingNode.ID, ambiguousSecret),
			Status: "active",
		},
		{
			NodeID: landingNode.ID, UserID: userB.ID, SubscriptionID: subB.ID, ProtocolEndpointID: landingEpAlt.ID,
			CredentialID: "cred-amb-b", PrincipalKey: "pk-amb-b", SecretPrincipalDigest: entitlements.RetiredPrincipalHash(landingNode.ID, ambiguousSecret),
			Status: "active",
		},
	}
	for i := range creds {
		if err := h.db.Create(&creds[i]).Error; err != nil {
			t.Fatal(err)
		}
	}

	nowMS := time.Now().UTC().UnixMilli()
	oldMS := time.Now().UTC().Add(-20 * time.Minute).UnixMilli()
	sharedSourceIP := entryNode.Address // Same IP as known entryNode!

	// Seed cached flows on landingNode: same source IP for Alice, Bob, rotated Alice, ambiguous, unreported, unmatched.
	landingFlows := []zeroadapter.FlowRecord{
		{
			FlowID: "f-alice", State: "active", Network: "tcp",
			InboundTag: fmt.Sprintf("endpoint-%d", landingEp.ID), OutboundTag: "direct",
			StartedAtUnixMS: &nowMS,
			Source:          &zeroadapter.FlowSource{IP: sharedSourceIP, Port: 50001},
			Destination:     &zeroadapter.FlowDestination{Domain: "example.com", Port: 443},
			Traffic:         &zeroadapter.FlowTraffic{BytesUp: 1000, BytesDown: 2000},
			Auth:            &zeroadapter.FlowAuth{PrincipalKey: aliceSecret},
		},
		{
			FlowID: "f-bob", State: "active", Network: "tcp",
			InboundTag: fmt.Sprintf("endpoint-%d", landingEp.ID), OutboundTag: "direct",
			StartedAtUnixMS: &nowMS,
			Source:          &zeroadapter.FlowSource{IP: sharedSourceIP, Port: 50002},
			Destination:     &zeroadapter.FlowDestination{Domain: "github.com", Port: 443},
			Traffic:         &zeroadapter.FlowTraffic{BytesUp: 500, BytesDown: 900},
			Auth:            &zeroadapter.FlowAuth{PrincipalKey: bobSecret},
		},
		{
			FlowID: "f-rotated", State: "closed", Network: "tcp",
			InboundTag: fmt.Sprintf("endpoint-%d", landingEp.ID), OutboundTag: "direct",
			StartedAtUnixMS: &oldMS,
			Source:          &zeroadapter.FlowSource{IP: sharedSourceIP, Port: 50003},
			Auth:            &zeroadapter.FlowAuth{PrincipalKey: aliceOldSecret},
		},
		{
			FlowID: "f-ambiguous", State: "active", Network: "tcp",
			InboundTag: fmt.Sprintf("endpoint-%d", landingEpAlt.ID), OutboundTag: "direct",
			StartedAtUnixMS: &nowMS,
			Source:          &zeroadapter.FlowSource{IP: "203.0.113.55", Port: 50004},
			Auth:            &zeroadapter.FlowAuth{PrincipalKey: ambiguousSecret},
		},
		{
			FlowID: "f-unreported", State: "active", Network: "tcp",
			InboundTag: fmt.Sprintf("endpoint-%d", landingEp.ID), OutboundTag: "direct",
			StartedAtUnixMS: &nowMS,
			Source:          &zeroadapter.FlowSource{IP: sharedSourceIP, Port: 50005},
		},
		{
			FlowID: "f-unmatched", State: "active", Network: "tcp",
			InboundTag: fmt.Sprintf("endpoint-%d", landingEp.ID), OutboundTag: "direct",
			StartedAtUnixMS: &nowMS,
			Source:          &zeroadapter.FlowSource{IP: sharedSourceIP, Port: 50006},
			Auth:            &zeroadapter.FlowAuth{PrincipalKey: "unknown-static-credential-9999"},
		},
	}
	for _, rec := range landingFlows {
		eventType := "flow.started"
		if rec.State == "closed" {
			eventType = "flow.completed"
		}
		h.nodeFlowCache().Observe(landingNode.ID, eventType, rec, time.Now().UTC())
	}

	observation := nodeFlowObservation{principals: map[string]uint64{aliceSecret: 100, aliceOldSecret: 1, bobSecret: 4, ambiguousSecret: 2}}
	observation.enrich(t.Context(), h.services, landingNode, true, landingFlows[:1], nil)
	if observation.SubscriptionCounts == nil || (*observation.SubscriptionCounts)[subA.ID] != 101 || (*observation.SubscriptionCounts)[subB.ID] != 4 || observation.Unresolved != 2 {
		t.Fatal("complete registry must include unsampled subscriptions and exclude ambiguous keys")
	}
	restricted := nodeFlowObservation{principals: observation.principals}
	restricted.enrich(t.Context(), h.services, landingNode, false, nil, nil)
	if restricted.SubscriptionCounts != nil {
		t.Fatal("restricted identity counts leaked")
	}

	// Query landingNode flows via HTTP handler.
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d/flows", landingNode.ID), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.NodeFlowsHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	rawBody := rec.Body.String()
	// Raw secrets must NEVER appear in API response!
	for _, secret := range []string{aliceSecret, bobSecret, aliceOldSecret, ambiguousSecret, "unknown-static-credential-9999"} {
		if strings.Contains(rawBody, secret) {
			t.Fatalf("raw secret %q leaked into flows response body", secret)
		}
	}

	var landingResp struct {
		Data nodeFlowsResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &landingResp); err != nil {
		t.Fatal(err)
	}
	if landingResp.Data.LastEvent == nil || landingResp.Data.ControlOnline || landingResp.Data.Stats != nil {
		t.Fatal("offline event cache must retain event time without claiming live stats")
	}
	if landingResp.Data.CapturedAt.IsZero() {
		t.Fatalf("expected captured_at to be populated")
	}

	byID := map[string]nodeFlowItem{}
	for _, item := range landingResp.Data.ActiveFlows {
		byID[item.FlowID] = item
	}
	for _, item := range landingResp.Data.RecentFlows {
		byID[item.FlowID] = item
	}

	// 1. Alice and Bob on the SAME source IP must resolve to distinct users & subscriptions.
	aliceFlow := byID["f-alice"]
	bobFlow := byID["f-bob"]
	if aliceFlow.Identity.Status != "resolved" || aliceFlow.Identity.AccountAlias != "Alice" || aliceFlow.Identity.SubscriptionID == nil || *aliceFlow.Identity.SubscriptionID != subA.ID {
		t.Fatalf("unexpected alice identity: %+v", aliceFlow.Identity)
	}
	if bobFlow.Identity.Status != "resolved" || bobFlow.Identity.AccountAlias != "Bob" || bobFlow.Identity.SubscriptionID == nil || *bobFlow.Identity.SubscriptionID != subB.ID {
		t.Fatalf("unexpected bob identity: %+v", bobFlow.Identity)
	}
	if aliceFlow.SourceMatch == nil || aliceFlow.SourceMatch.NodeID == nil || *aliceFlow.SourceMatch.NodeID != entryNode.ID {
		t.Fatalf("expected source match to identify entryNode, got %+v", aliceFlow.SourceMatch)
	}

	// 2. Rotated credential resolves uniquely to Alice & reports rotated state.
	rotFlow := byID["f-rotated"]
	if rotFlow.Identity.Status != "revoked" || rotFlow.Identity.CredentialState != "rotated" || rotFlow.Identity.AccountAlias != "Alice" {
		t.Fatalf("unexpected rotated identity: %+v", rotFlow.Identity)
	}

	// 3. Ambiguous credential must not guess a user.
	ambFlow := byID["f-ambiguous"]
	if ambFlow.Identity.Status != "ambiguous" || ambFlow.Identity.UserID != nil || ambFlow.Identity.MatchedCount != 2 {
		t.Fatalf("unexpected ambiguous identity: %+v", ambFlow.Identity)
	}

	// 4. Missing auth -> kernel_unreported; unknown token -> credential_unmatched.
	if byID["f-unreported"].Identity.Status != "kernel_unreported" {
		t.Fatalf("expected kernel_unreported, got %+v", byID["f-unreported"].Identity)
	}
	if byID["f-unmatched"].Identity.Status != "credential_unmatched" {
		t.Fatalf("expected credential_unmatched, got %+v", byID["f-unmatched"].Identity)
	}

	// 5. Filtering by subscription_id returns only Alice's flows.
	filterReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d/flows?subscription_id=%d", landingNode.ID, subA.ID), nil)
	filterReq.Header.Set("Authorization", "Bearer "+token)
	filterRec := httptest.NewRecorder()
	h.NodeFlowsHandler(filterRec, filterReq)
	var filteredResp struct {
		Data nodeFlowsResponse `json:"data"`
	}
	if err := json.Unmarshal(filterRec.Body.Bytes(), &filteredResp); err != nil {
		t.Fatal(err)
	}
	if len(filteredResp.Data.ActiveFlows) != 1 || filteredResp.Data.ActiveFlows[0].FlowID != "f-alice" {
		t.Fatalf("expected only f-alice in filtered active flows, got %+v", filteredResp.Data.ActiveFlows)
	}

	// A single matching identifier cannot override contradictory endpoint or time evidence.
	beforeCreation := now.Add(-24 * time.Hour).UnixMilli()
	wrongEndpoint, tooEarly, afterRevocation := landingFlows[0], landingFlows[0], landingFlows[2]
	wrongEndpoint.InboundTag = fmt.Sprintf("endpoint-%d", landingEpAlt.ID)
	tooEarly.StartedAtUnixMS = &beforeCreation
	afterRevocation.StartedAtUnixMS = &nowMS
	conflicts, _ := enrichNodeFlows(t.Context(), h.services, landingNode, true, []zeroadapter.FlowRecord{wrongEndpoint, tooEarly, afterRevocation}, nil)
	for i, name := range []string{"wrong endpoint", "before creation", "after revocation"} {
		identity := conflicts[i].Identity
		if identity.Status != "credential_unmatched" || identity.UserID != nil || identity.SubscriptionID != nil || identity.AccountAlias != "" || identity.PlanName != "" {
			t.Errorf("%s: unexpected attribution %+v", name, identity)
		}
	}

	// 6. Unauthorized viewer must never receive user/subscription identity.
	unauthActive, _ := enrichNodeFlows(t.Context(), h.services, landingNode, false, []zeroadapter.FlowRecord{landingFlows[0]}, nil)
	if len(unauthActive) != 1 || unauthActive[0].Identity.Status != "unauthorized" || unauthActive[0].Identity.UserID != nil || unauthActive[0].Identity.AccountAlias != "" {
		t.Fatalf("expected unauthorized identity redaction, got %+v", unauthActive[0].Identity)
	}

	// 7. Forwarding node flows (port-forward + missing target + deleted rule): NEVER attributed to any user!
	entryFlows := []zeroadapter.FlowRecord{
		{
			FlowID: "f-pf-known", State: "active", Network: "tcp",
			InboundTag: fmt.Sprintf("port-forward-%d", pf.ID), OutboundTag: "direct",
			Source: &zeroadapter.FlowSource{IP: sharedSourceIP, Port: 60001},
		},
		{
			FlowID: "f-pf-unknown-landing", State: "active", Network: "tcp",
			InboundTag: fmt.Sprintf("port-forward-%d", pfUnknownTarget.ID), OutboundTag: "direct",
			Source: &zeroadapter.FlowSource{IP: "203.0.113.88", Port: 60002},
		},
		{
			FlowID: "f-pf-deleted", State: "active", Network: "tcp",
			InboundTag: "port-forward-99999", OutboundTag: "direct",
			Source: &zeroadapter.FlowSource{IP: "203.0.113.88", Port: 60003},
		},
	}
	enrichedEntry, _ := enrichNodeFlows(t.Context(), h.services, entryNode, true, entryFlows, nil)
	if enrichedEntry[0].Identity.Status != "unauthenticated_forward" || enrichedEntry[0].Identity.UserID != nil {
		t.Fatalf("port-forward must never attribute to a user, got %+v", enrichedEntry[0].Identity)
	}
	if enrichedEntry[0].Route.LandingNodeID == nil || *enrichedEntry[0].Route.LandingNodeID != landingNode.ID || enrichedEntry[0].Route.ListenPort != 20443 {
		t.Fatalf("expected known landing node on port-forward route, got %+v", enrichedEntry[0].Route)
	}
	if !enrichedEntry[1].Route.LandingMissing || enrichedEntry[1].Route.LandingNodeID != nil {
		t.Fatalf("expected landing_missing when target IP matches no known node, got %+v", enrichedEntry[1].Route)
	}
	if !enrichedEntry[2].Route.RuleMissing {
		t.Fatalf("expected rule_missing for deleted port-forward, got %+v", enrichedEntry[2].Route)
	}
}
