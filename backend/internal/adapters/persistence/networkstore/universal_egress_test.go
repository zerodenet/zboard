package networkstore

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/datastore"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestUniversalEgressProxyPoolForL7EndpointLifecycle(t *testing.T) {
	db, _ := administrationFixture(t)
	prepareProviderDirectory(t, db)
	if err := db.AutoMigrate(&model.Installation{}, &model.NodeProxyPool{}, &model.NodeProxyPoolBinding{}, &model.PortForward{}, &model.ProtocolCredential{}, &model.CertificateProtocolEndpoint{}, &model.ManagedCertificate{}, &model.NodeGroup{}, &model.NodeGroupEndpoint{}, &model.Subscription{}, &model.Plan{}, &model.PlanNodeGroup{}, &model.NodeConfigPublish{}, &model.AuditLog{}); err != nil {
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
	if err := db.AutoMigrate(&model.NetworkEntryFlowCursor{}, &model.NetworkEntryHour{}, &model.NodeGroup{}, &model.NodeGroupEndpoint{}, &model.NodeConfigPublish{}); err != nil {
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
	parentID := landing.ID
	legacyID := uint(201)
	entry := model.ProtocolEndpoint{
		ID: 201, NodeID: entryNode.ID, ServiceKind: "forward", DeploymentMode: "managed", ForwardNetwork: "tcp_udp",
		ParentProtocolID: &parentID, LegacyEntryID: &legacyID, Name: "HK->JP Forward", RuntimeKey: "rk-fwd-201",
		Protocol: "vless", Address: "transit.example.com", ListenAddress: "0.0.0.0",
		Port: 10443, PublicPort: 10443, IsActive: true, Revision: 1,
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

func TestMigration0108ConsolidatesLegacyTablesIntoProtocolEndpoints(t *testing.T) {
	db, _ := administrationFixture(t)
	prepareProviderDirectory(t, db)

	entryNode := model.Node{ID: 31, Name: "Legacy-Entry", Address: "entry.example.test", IsEnabled: true}
	landingNode := model.Node{ID: 32, Name: "Legacy-Landing", Address: "landing.example.test", IsEnabled: true}
	pool := model.NodeProxyPool{ID: 41, Name: "Legacy-Pool", Config: "enc:{}", Revision: 1}
	group := model.NodeGroup{ID: 51, Name: "Legacy-Group", Code: "legacy-group", IsEnabled: true, Revision: 1}
	landing := model.ProtocolEndpoint{
		ID: 61, NodeID: landingNode.ID, Name: "Legacy-Landing-VLESS", RuntimeKey: "rk-legacy-61",
		Protocol: "vless", Address: "landing.example.test", ListenAddress: "::", Port: 443, PublicPort: 443,
		MultiplierMilli: 1500, IsActive: true,
	}
	for _, rec := range []any{&entryNode, &landingNode, &group, &landing} {
		if err := db.Create(rec).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Omit("node_id").Create(&pool).Error; err != nil {
		t.Fatal(err)
	}

	// Simulate pre-0108 state: recreate legacy tables, seed managed + external rows + group links, remove 0108 marker.
	if err := db.AutoMigrate(&model.NetworkEntry{}, &model.NodeGroupNetworkEntry{}); err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasColumn("network_entries", "delivery_required") {
		if err := db.Exec("ALTER TABLE network_entries ADD COLUMN delivery_required integer NOT NULL DEFAULT 0").Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec("DELETE FROM schema_migrations WHERE version = ?", "0108_unified_protocol_services.up.sql").Error; err != nil {
		t.Fatal(err)
	}

	poolID := pool.ID
	managed := model.NetworkEntry{
		ID: 77, DeploymentMode: "managed", NodeID: entryNode.ID, EndpointID: landing.ID,
		ProxyPoolID: &poolID, ProxyPoolSelector: `{"mode":"target","target":"hk-1"}`,
		Name: "Managed-HK", Network: "tcp_udp", Address: "entry.example.test", ListenAddress: "0.0.0.0",
		Port: 18443, PublicPort: 18443, PathConfig: "enc:path", Enabled: true, DeliveryRequired: true, Revision: 3,
	}
	if err := db.Create(&managed).Error; err != nil {
		t.Fatal(err)
	}
	external := model.NetworkEntry{
		ID: 88, DeploymentMode: "external", EndpointID: landing.ID,
		Name: "External-CDN", Network: "tcp", Address: "cdn.example.test",
		Port: 443, PublicPort: 443, Enabled: true, DeliveryRequired: false, Revision: 2,
	}
	if err := db.Omit("node_id").Create(&external).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.NodeGroupNetworkEntry{NodeGroupID: group.ID, NetworkEntryID: managed.ID, SortOrder: 5}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.NodeGroupNetworkEntry{NodeGroupID: group.ID, NetworkEntryID: external.ID, SortOrder: 9}).Error; err != nil {
		t.Fatal(err)
	}

	// Run full migration (twice to verify idempotency).
	for range 2 {
		if err := datastore.RunMigrations(db); err != nil {
			t.Fatalf("RunMigrations(0108): %v", err)
		}
	}

	// Legacy tables must be dropped.
	if db.Migrator().HasTable("network_entries") {
		t.Fatalf("legacy network_entries table still exists after 0108")
	}
	if db.Migrator().HasTable("node_group_network_entries") {
		t.Fatalf("legacy node_group_network_entries table still exists after 0108")
	}

	// Verify both migrated forward rows exist in protocol_endpoints with preserved legacy_entry_id and properties.
	var migratedManaged model.ProtocolEndpoint
	if err := db.Where("service_kind = ? AND legacy_entry_id = ?", "forward", uint(77)).First(&migratedManaged).Error; err != nil {
		t.Fatalf("migrated managed forward missing: %v", err)
	}
	if migratedManaged.NodeID != entryNode.ID || migratedManaged.ParentProtocolID == nil || *migratedManaged.ParentProtocolID != landing.ID ||
		migratedManaged.EgressProxyPoolID == nil || *migratedManaged.EgressProxyPoolID != pool.ID ||
		migratedManaged.EgressPoolSelector != `{"mode":"target","target":"hk-1"}` ||
		migratedManaged.ForwardNetwork != "tcp_udp" || migratedManaged.ForwardPathConfig != "enc:path" ||
		!migratedManaged.DeliveryRequired || migratedManaged.Revision != 3 {
		t.Fatalf("migrated managed forward mismatch: %+v", migratedManaged)
	}

	var migratedExternal model.ProtocolEndpoint
	if err := db.Where("service_kind = ? AND legacy_entry_id = ? AND node_id IS NULL", "forward", uint(88)).First(&migratedExternal).Error; err != nil {
		t.Fatalf("migrated external forward missing or non-NULL node_id: %v", err)
	}
	if migratedExternal.DeploymentMode != "external" || migratedExternal.ParentProtocolID == nil || *migratedExternal.ParentProtocolID != landing.ID || migratedExternal.Revision != 2 {
		t.Fatalf("migrated external forward mismatch: %+v", migratedExternal)
	}

	// Verify group memberships migrated into node_group_endpoints with sort order preserved.
	var groupLinks []model.NodeGroupEndpoint
	if err := db.Where("node_group_id = ?", group.ID).Order("sort_order ASC").Find(&groupLinks).Error; err != nil {
		t.Fatal(err)
	}
	if len(groupLinks) != 2 || groupLinks[0].ProtocolEndpointID != migratedManaged.ID || groupLinks[0].SortOrder != 5 ||
		groupLinks[1].ProtocolEndpointID != migratedExternal.ID || groupLinks[1].SortOrder != 9 {
		t.Fatalf("migrated group links mismatch: %+v", groupLinks)
	}

	// Verify NetworkEntryQueries exposes legacy IDs (77, 88) transparently.
	items, err := (NetworkEntryQueries{DB: db}).ListNetworkEntries(context.Background(), 1)
	if err != nil {
		t.Fatalf("ListNetworkEntries after 0108: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 forward items after 0108, got %d", len(items))
	}
	if items[0].ID != 88 || items[1].ID != 77 || items[1].ProxyPoolSelector != `{"mode":"target","target":"hk-1"}` {
		t.Fatalf("projected forward IDs/selector mismatch: %+v", items)
	}
}
