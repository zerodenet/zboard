package networkstore

import (
	"fmt"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
)

func openDiagnosticTestDB(t *testing.T) *Inventory {
	t.Helper()
	db, _ := administrationFixture(t)
	return &Inventory{DB: db}
}

func TestNodeDiagnosticEndpointsIncludesManagedForwardsAndExcludesDisabledRemoteOrInactiveLanding(t *testing.T) {
	inv := openDiagnosticTestDB(t)
	db := inv.DB
	ctx := t.Context()

	entryNode := model.Node{Name: "ix-entry", Region: "SZ", Address: "203.0.113.1", Config: "{}", IsEnabled: true, LifecycleStatus: "active"}
	landingNode := model.Node{Name: "hk-landing", Region: "HK", Address: "203.0.113.2", Config: "{}", IsEnabled: true, LifecycleStatus: "active"}
	archivedLandingNode := model.Node{Name: "jp-archived", Region: "JP", Address: "203.0.113.3", Config: "{}", IsEnabled: false, LifecycleStatus: "archived"}
	for _, n := range []*model.Node{&entryNode, &landingNode, &archivedLandingNode} {
		if err := db.Create(n).Error; err != nil {
			t.Fatal(err)
		}
	}

	// Active landing protocol on landingNode + local landing protocol on entryNode + disabled protocol on entryNode.
	remoteLanding := model.ProtocolEndpoint{NodeID: landingNode.ID, Name: "HK VLESS", ServiceKind: "listener", Protocol: "vless", Address: "203.0.113.2", Port: 443, IsActive: true}
	inactiveLanding := model.ProtocolEndpoint{NodeID: landingNode.ID, Name: "HK Disabled", ServiceKind: "listener", Protocol: "vless", Address: "203.0.113.2", Port: 444, IsActive: true}
	archivedNodeLanding := model.ProtocolEndpoint{NodeID: archivedLandingNode.ID, Name: "JP Archived", ServiceKind: "listener", Protocol: "vless", Address: "203.0.113.3", Port: 445, IsActive: true}
	localLanding := model.ProtocolEndpoint{NodeID: entryNode.ID, Name: "本机落地 C", ServiceKind: "listener", Protocol: "shadowsocks", Address: "203.0.113.1", Port: 18388, IsActive: true}
	disabledLocal := model.ProtocolEndpoint{NodeID: entryNode.ID, Name: "禁用落地", ServiceKind: "listener", Protocol: "vless", Address: "203.0.113.1", Port: 18389, IsActive: true}
	for i, ep := range []*model.ProtocolEndpoint{&remoteLanding, &inactiveLanding, &archivedNodeLanding, &localLanding, &disabledLocal} {
		ep.RuntimeKey = fmt.Sprintf("rk-land-%d", i+1)
		if err := db.Create(ep).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Model(&inactiveLanding).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&disabledLocal).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}

	// Managed active forwards A (tcp+udp) & B (tcp), plus exclusions:
	// disabled managed forward, external remote forward, managed forward to inactive landing, managed forward to archived landing node.
	legacyA := uint(501)
	legacyB := uint(502)
	forwardA := model.ProtocolEndpoint{
		NodeID: entryNode.ID, Name: "转发入口 A", ServiceKind: "forward", DeploymentMode: "managed",
		ForwardNetwork: "tcp+udp", Port: 21001, PublicPort: 21001, Address: "203.0.113.1",
		ParentProtocolID: &remoteLanding.ID, LegacyEntryID: &legacyA, IsActive: true,
	}
	forwardB := model.ProtocolEndpoint{
		NodeID: entryNode.ID, Name: "转发入口 B", ServiceKind: "forward", DeploymentMode: "managed",
		ForwardNetwork: "tcp", Port: 21002, PublicPort: 21002, Address: "203.0.113.1",
		ParentProtocolID: &remoteLanding.ID, LegacyEntryID: &legacyB, IsActive: true,
	}
	disabledForward := model.ProtocolEndpoint{
		NodeID: entryNode.ID, Name: "禁用转发", ServiceKind: "forward", DeploymentMode: "managed",
		ForwardNetwork: "tcp", Port: 21003, Address: "203.0.113.1",
		ParentProtocolID: &remoteLanding.ID, IsActive: true,
	}
	externalForward := model.ProtocolEndpoint{
		NodeID: entryNode.ID, Name: "远端逻辑转发", ServiceKind: "forward", DeploymentMode: "external",
		ForwardNetwork: "tcp", Port: 21004, Address: "198.51.100.99",
		ParentProtocolID: &remoteLanding.ID, IsActive: true,
	}
	inactiveLandingForward := model.ProtocolEndpoint{
		NodeID: entryNode.ID, Name: "落地停用转发", ServiceKind: "forward", DeploymentMode: "managed",
		ForwardNetwork: "tcp", Port: 21005, Address: "203.0.113.1",
		ParentProtocolID: &inactiveLanding.ID, IsActive: true,
	}
	archivedNodeForward := model.ProtocolEndpoint{
		NodeID: entryNode.ID, Name: "落地归档转发", ServiceKind: "forward", DeploymentMode: "managed",
		ForwardNetwork: "tcp", Port: 21006, Address: "203.0.113.1",
		ParentProtocolID: &archivedNodeLanding.ID, IsActive: true,
	}
	for i, ep := range []*model.ProtocolEndpoint{&forwardA, &forwardB, &disabledForward, &externalForward, &inactiveLandingForward, &archivedNodeForward} {
		ep.RuntimeKey = fmt.Sprintf("rk-fwd-%d", i+1)
		if err := db.Create(ep).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Model(&disabledForward).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}

	// Simulate an already-published baseline at T1, then add a pending newly-created forward C at T2.
	t1 := time.Now().UTC().Add(-2 * time.Minute)
	if err := db.Model(&model.ProtocolEndpoint{}).Where("id IN ?", []uint{localLanding.ID, forwardA.ID, forwardB.ID}).
		Updates(map[string]any{"created_at": t1.Add(-time.Minute), "updated_at": t1.Add(-time.Minute)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ProtocolDeployment{
		NodeID: entryNode.ID, ProtocolEndpointID: localLanding.ID, Status: "succeeded",
		DesiredConfigSHA256: "sha1", AppliedConfigSHA256: "sha1", FinishedAt: &t1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	forwardPending := model.ProtocolEndpoint{
		NodeID: entryNode.ID, Name: "待发布转发 C", RuntimeKey: "rk-fwd-pending", ServiceKind: "forward", DeploymentMode: "managed",
		ForwardNetwork: "tcp", Port: 21009, Address: "203.0.113.1",
		ParentProtocolID: &remoteLanding.ID, IsActive: true,
	}
	if err := db.Create(&forwardPending).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.NodeConfigPublish{
		NodeID: entryNode.ID, Phase: "config", Generation: 2, NextAttemptAt: time.Now().UTC(), LeaseUntil: time.Now().UTC(),
	}).Error; err != nil {
		t.Fatal(err)
	}

	items, err := inv.NodeDiagnosticEndpoints(ctx, entryNode.ID)
	if err != nil {
		t.Fatalf("NodeDiagnosticEndpoints: %v", err)
	}
	if len(items) != 4 {
		t.Fatalf("expected exactly 4 local diagnostic targets (local landing + A + B + pending C), got %d: %+v", len(items), items)
	}

	byName := map[string]int{}
	for idx, item := range items {
		byName[item.Name] = idx
	}
	for _, forbidden := range []string{"禁用落地", "禁用转发", "远端逻辑转发", "落地停用转发", "落地归档转发"} {
		if _, ok := byName[forbidden]; ok {
			t.Fatalf("diagnostic endpoints must exclude %q, got %+v", forbidden, items)
		}
	}

	gotA := items[byName["转发入口 A"]]
	if gotA.ServiceKind != "forward" || gotA.InboundTag != "entry-501" || gotA.Transport != "tcp+udp" || gotA.Port != 21001 || gotA.PendingPublish {
		t.Fatalf("unexpected forward A target: %+v", gotA)
	}
	gotB := items[byName["转发入口 B"]]
	if gotB.ServiceKind != "forward" || gotB.InboundTag != "entry-502" || gotB.Transport != "tcp" || gotB.Port != 21002 || gotB.PendingPublish {
		t.Fatalf("unexpected forward B target: %+v", gotB)
	}
	gotPending := items[byName["待发布转发 C"]]
	if !gotPending.PendingPublish {
		t.Fatalf("expected newly created unpublished forward C to have PendingPublish=true: %+v", gotPending)
	}
	gotLocal := items[byName["本机落地 C"]]
	if gotLocal.ServiceKind != "listener" || gotLocal.Transport != "tcp+udp" || gotLocal.PendingPublish {
		t.Fatalf("unexpected local landing target: %+v", gotLocal)
	}
}

func TestTouchControlLinkDoesNotClearDegradedOrMaintenanceFailure(t *testing.T) {
	inv := openDiagnosticTestDB(t)
	db := inv.DB
	ctx := t.Context()

	nodeA := model.Node{Name: "degraded-node", Region: "HK", Address: "203.0.113.10", Config: "{}", IsEnabled: true}
	nodeB := model.Node{Name: "failed-upgrade-node", Region: "HK", Address: "203.0.113.11", Config: "{}", IsEnabled: true}
	if err := db.Create(&nodeA).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&nodeB).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.NodeKernelState{
		NodeID: nodeA.ID, Status: "degraded", ServiceStatus: "active", ControlStatus: "healthy",
		LastError: "控制在线 · 转发入口 A 未监听",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.NodeKernelState{
		NodeID: nodeB.ID, Status: "failed", Phase: "rolled_back", ServiceStatus: "active", ControlStatus: "healthy",
		InstalledVersion: "0.0.3-dev.1", DesiredVersion: "0.0.3-dev.2", LastError: "upgrade failed",
	}).Error; err != nil {
		t.Fatal(err)
	}

	act := ConnectorActivity{DB: db}
	now := time.Now().UTC()
	if err := act.TouchControlLink(ctx, nodeA.ID, now, "0.0.3-dev.202612231338"); err != nil {
		t.Fatal(err)
	}
	if err := act.TouchControlLink(ctx, nodeB.ID, now, "0.0.3-dev.1"); err != nil {
		t.Fatal(err)
	}

	var stA, stB model.NodeKernelState
	if err := db.First(&stA, nodeA.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&stB, nodeB.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stA.Status != "degraded" || stA.LastError != "控制在线 · 转发入口 A 未监听" {
		t.Fatalf("online heartbeat must not clear degraded alert: %+v", stA)
	}
	if stB.Status != "failed" || stB.Phase != "rolled_back" || stB.LastError != "upgrade failed" {
		t.Fatalf("online heartbeat must not overwrite maintenance failure: %+v", stB)
	}
}

func TestTouchControlLinkNeverPromotesHealthyOrWritesLastHealthyAt(t *testing.T) {
	inv := openDiagnosticTestDB(t)
	db := inv.DB
	ctx := t.Context()

	nodeFresh := model.Node{Name: "fresh-heartbeat-node", Region: "HK", Address: "203.0.113.12", Config: "{}", IsEnabled: true}
	nodeExistingHealthy := model.Node{Name: "prior-healthy-node", Region: "HK", Address: "203.0.113.13", Config: "{}", IsEnabled: true}
	for _, n := range []*model.Node{&nodeFresh, &nodeExistingHealthy} {
		if err := db.Create(n).Error; err != nil {
			t.Fatal(err)
		}
	}
	priorHealthyAt := time.Now().UTC().Add(-15 * time.Minute).Truncate(time.Second)
	if err := db.Create(&model.NodeKernelState{
		NodeID: nodeExistingHealthy.ID, Status: "healthy", Phase: "idle",
		ServiceStatus: "active", ControlStatus: "healthy", LastHealthyAt: &priorHealthyAt,
	}).Error; err != nil {
		t.Fatal(err)
	}

	act := ConnectorActivity{DB: db}
	now := time.Now().UTC().Truncate(time.Second)
	if err := act.TouchControlLink(ctx, nodeFresh.ID, now, "0.0.3-dev.202612231338"); err != nil {
		t.Fatal(err)
	}
	if err := act.TouchControlLink(ctx, nodeExistingHealthy.ID, now, "0.0.3-dev.202612231338"); err != nil {
		t.Fatal(err)
	}

	var stFresh, stHealthy model.NodeKernelState
	if err := db.First(&stFresh, nodeFresh.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&stHealthy, nodeExistingHealthy.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stFresh.Status != "unknown" || stFresh.ServiceStatus != "active" || stFresh.ControlStatus != "healthy" || stFresh.LastHealthyAt != nil {
		t.Fatalf("fresh heartbeat must keep status=unknown and LastHealthyAt=nil while surfacing control online: %+v", stFresh)
	}
	if stHealthy.LastHealthyAt == nil || !stHealthy.LastHealthyAt.UTC().Equal(priorHealthyAt) {
		t.Fatalf("heartbeat must not bump existing LastHealthyAt=%v, got %v", priorHealthyAt, stHealthy.LastHealthyAt)
	}
}
