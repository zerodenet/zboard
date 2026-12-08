package networkstore

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestUniversalEgressProxyPoolForL7EndpointLifecycle(t *testing.T) {
	db, _ := administrationFixture(t)
	prepareProviderDirectory(t, db)
	if err := db.AutoMigrate(&model.Installation{}, &model.NodeProxyPool{}, &model.NodeProxyPoolBinding{}, &model.NetworkEntry{}, &model.PortForward{}, &model.ProtocolCredential{}, &model.CertificateProtocolEndpoint{}, &model.ManagedCertificate{}, &model.NodeGroup{}, &model.NodeGroupEndpoint{}, &model.NodeGroupNetworkEntry{}, &model.Subscription{}, &model.Plan{}, &model.PlanNodeGroup{}, &model.NodeConfigPublish{}, &model.AuditLog{}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	adminID := uint(1)
	node := model.Node{ID: 10, Name: "Edge-1", Address: "edge1.example.com", IsEnabled: true}
	pool := model.NodeProxyPool{
		ID:       30,
		Name:     "HK-Upstream",
		Config:   `{"outbounds":[{"tag":"hk-1","protocol":{"type":"shadowsocks","server":"198.51.100.1","port":443,"cipher":"aes-128-gcm","password":"pw"}}],"outbound_groups":[],"target":"hk-1"}`,
		Revision: 1,
	}
	for _, record := range []interface{}{
		&model.Installation{ID: 1, SiteURL: "https://panel.example.com"},
		&node,
	} {
		if err := db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Omit("NodeID").Create(&pool).Error; err != nil {
		t.Fatal(err)
	}

	poolID := pool.ID
	selectorJSON := `{"mode":"target","target":"hk-1"}`
	endpointMutations := ProtocolEndpointMutations{DB: db}
	created, err := endpointMutations.CommitProtocolEndpointMutation(ctx, adminID, nil, network.ProtocolEndpointMutationChange{
		Endpoint: network.ProtocolEndpointRecord{
			NodeID:             node.ID,
			Name:               "Edge VLESS",
			RuntimeKey:         "rk-edge-vless",
			Protocol:           "vless",
			Address:            "edge1.example.com",
			ListenAddress:      "::",
			Port:               8443,
			PublicPort:         8443,
			MultiplierMilli:    1000,
			ServerCiphertext:   `{"type":"vless","users":[]}`,
			EgressProtocol:     "proxy_pool",
			EgressProxyPoolID:  &poolID,
			EgressPoolSelector: selectorJSON,
			ClientConfig:       `{"type":"vless"}`,
			OptionalConfig:     `{}`,
			Tags:               `[]`,
			IsActive:           true,
		},
		Effects: network.ProtocolEndpointChangeEffects{
			Effect:          network.ProtocolEndpointEffectRuntime,
			PublishStatus:   network.ProtocolEndpointPublishQueued,
			AffectedNodeIDs: []uint{node.ID},
		},
		Now: now,
	})
	if err != nil {
		t.Fatalf("CommitProtocolEndpointMutation: %v", err)
	}
	if created.ProtocolEndpoint.EgressProxyPoolID == nil || *created.ProtocolEndpoint.EgressProxyPoolID != poolID {
		t.Fatalf("egress_proxy_pool_id not persisted: %+v", created.ProtocolEndpoint)
	}
	if created.ProtocolEndpoint.EgressPoolSelector != selectorJSON {
		t.Fatalf("egress_pool_selector = %q, want %q", created.ProtocolEndpoint.EgressPoolSelector, selectorJSON)
	}

	// Auto-binding created for node 10 -> pool 30.
	var bindingCount int64
	if err := db.Model(&model.NodeProxyPoolBinding{}).Where("node_id = ? AND proxy_pool_id = ?", node.ID, poolID).Count(&bindingCount).Error; err != nil || bindingCount != 1 {
		t.Fatalf("expected auto-created binding, got count=%d err=%v", bindingCount, err)
	}

	// RuntimeConfiguration snapshot loads EgressProxyPool and EgressPoolSelector.
	runtimeStore := RuntimeConfiguration{DB: db}
	snapshot, err := runtimeStore.LoadRuntimeConfiguration(ctx, node.ID, now, []string{"vless"})
	if err != nil {
		t.Fatalf("LoadRuntimeConfiguration: %v", err)
	}
	if len(snapshot.Endpoints) != 1 || snapshot.Endpoints[0].EgressProxyPool == nil || snapshot.Endpoints[0].EgressProxyPool.ID != poolID {
		t.Fatalf("runtime snapshot missing EgressProxyPool: %+v", snapshot.Endpoints)
	}
	if snapshot.Endpoints[0].EgressPoolSelector != selectorJSON {
		t.Fatalf("runtime snapshot selector = %q, want %q", snapshot.Endpoints[0].EgressPoolSelector, selectorJSON)
	}

	// ProxyPool deletion check blocks while L7 endpoint is active.
	poolMutations := ProxyPoolMutations{DB: db}
	check, err := poolMutations.CheckProxyPoolDeletion(ctx, adminID, poolID)
	if err != nil {
		t.Fatalf("CheckProxyPoolDeletion: %v", err)
	}
	if len(check.Blockers) != 1 || check.Blockers[0].Code != "active_protocol_endpoints" {
		t.Fatalf("expected active_protocol_endpoints blocker, got %+v", check.Blockers)
	}

	// Disabling the L7 endpoint turns blocker into warning and allows deleting the pool + auto-unlinking.
	if err := db.Model(&model.ProtocolEndpoint{}).Where("id = ?", created.ProtocolEndpoint.ID).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	snap, err := poolMutations.LoadProxyPoolMutation(ctx, adminID, poolID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := poolMutations.CommitProxyPoolMutation(ctx, adminID, &snap, network.ProxyPoolMutationChange{Delete: true, Now: now}); err != nil {
		var blocked *network.DeletionBlocked
		if errors.As(err, &blocked) {
			t.Fatalf("pool delete unexpectedly blocked: %+v", blocked.Check)
		}
		t.Fatalf("pool delete failed: %v", err)
	}
	var refreshed model.ProtocolEndpoint
	if err := db.First(&refreshed, created.ProtocolEndpoint.ID).Error; err != nil {
		t.Fatal(err)
	}
	if refreshed.EgressProxyPoolID != nil || refreshed.EgressPoolSelector != "" || refreshed.EgressProtocol != "" {
		t.Fatalf("expected inactive endpoint egress pool unlinked on delete, got %+v", refreshed)
	}
}

func TestNetworkEntryTunnelTrafficMetering(t *testing.T) {
	db, _ := administrationFixture(t)
	prepareProviderDirectory(t, db)
	if err := db.AutoMigrate(&model.NetworkEntry{}, &model.NetworkEntryFlowCursor{}, &model.NetworkEntryHour{}, &model.NodeGroup{}, &model.NodeGroupNetworkEntry{}, &model.NodeConfigPublish{}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Hour)
	yesterday := now.Add(-48 * time.Hour)

	entryNode := model.Node{ID: 11, Name: "Transit-HK", Address: "transit.example.com", IsEnabled: true}
	landingNode := model.Node{ID: 12, Name: "Landing-JP", Address: "landing.example.com", IsEnabled: true}
	landing := model.ProtocolEndpoint{
		ID: 101, NodeID: landingNode.ID, Name: "JP VLESS", RuntimeKey: "rk-jp-vless",
		Protocol: "vless", Address: "landing.example.com", ListenAddress: "::", Port: 443, PublicPort: 443, IsActive: true,
	}
	entry := model.NetworkEntry{
		ID: 201, Name: "HK->JP Forward", NodeID: entryNode.ID, EndpointID: landing.ID,
		DeploymentMode: "managed", Network: "tcp_udp", Address: "transit.example.com", ListenAddress: "0.0.0.0",
		Port: 10443, PublicPort: 10443, Enabled: true, Revision: 1,
	}
	for _, record := range []interface{}{&entryNode, &landingNode, &landing, &entry} {
		if err := db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}

	store := PortForwards{DB: db}
	// Record 2 days ago + today + idempotent replay + monotonic update on same flow.
	if err := store.RecordTraffic(ctx, []network.PortForwardSample{
		{Kind: network.TunnelKindNetworkEntry, NodeID: entryNode.ID, ForwardID: entry.ID, CoreID: "core-1", FlowID: "flow-old", BytesUp: 1000, BytesDown: 2000, At: yesterday},
		{Kind: network.TunnelKindNetworkEntry, NodeID: entryNode.ID, ForwardID: entry.ID, CoreID: "core-1", FlowID: "flow-1", BytesUp: 300, BytesDown: 700, At: now},
		{Kind: network.TunnelKindNetworkEntry, NodeID: entryNode.ID, ForwardID: entry.ID, CoreID: "core-1", FlowID: "flow-1", BytesUp: 300, BytesDown: 700, At: now},
		{Kind: network.TunnelKindNetworkEntry, NodeID: entryNode.ID, ForwardID: entry.ID, CoreID: "core-1", FlowID: "flow-1", BytesUp: 500, BytesDown: 1500, At: now},
	}); err != nil {
		t.Fatalf("RecordTraffic: %v", err)
	}

	queries := NetworkEntryQueries{DB: db}
	items, err := queries.ListNetworkEntries(ctx, 1)
	if err != nil {
		t.Fatalf("ListNetworkEntries: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("items len = %d, want 1", len(items))
	}
	got := items[0]
	if !got.TunnelObserved {
		t.Fatalf("expected TunnelObserved=true")
	}
	if got.TunnelBytesUp != 1500 || got.TunnelBytesDown != 3500 || got.TunnelBytesTotal != 5000 {
		t.Fatalf("total tunnel traffic = (up=%d down=%d total=%d), want (1500, 3500, 5000)", got.TunnelBytesUp, got.TunnelBytesDown, got.TunnelBytesTotal)
	}
	if got.TunnelBytesToday != 2000 {
		t.Fatalf("TunnelBytesToday = %d, want 2000", got.TunnelBytesToday)
	}
}
