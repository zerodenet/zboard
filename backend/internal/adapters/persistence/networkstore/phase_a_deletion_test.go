package networkstore

import (
	"errors"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestPhaseANodeGroupDeletionUnlinksPlansSubscriptionsAndNeverBlocks(t *testing.T) {
	db, _ := administrationFixture(t)
	prepareProviderDirectory(t, db)
	if err := db.AutoMigrate(&model.Plan{}, &model.PlanNodeGroup{}, &model.Subscription{}, &model.NodeGroup{}, &model.NodeGroupEndpoint{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	groupA := model.NodeGroup{ID: 10, Name: "Group A", Code: "group-a", IsEnabled: true, Revision: 1}
	groupB := model.NodeGroup{ID: 11, Name: "Group B", Code: "group-b", IsEnabled: true, Revision: 1}
	endpoint := model.ProtocolEndpoint{ID: 100, NodeID: 1, Name: "ep-1", Protocol: "vless", Address: "1.1.1.1", Port: 443, PublicPort: 443, IsActive: true}
	singlePlan := model.Plan{ID: 20, Name: "Single", Slug: "single", NodeGroupID: 10, IsActive: true, Revision: 1}
	multiPlan := model.Plan{ID: 21, Name: "Multi", Slug: "multi", NodeGroupID: 10, IsActive: true, Revision: 1}
	multiExtra := model.PlanNodeGroup{PlanID: 21, NodeGroupID: 11}
	singleSub := model.Subscription{ID: 30, UserID: 1, PlanID: 20, NodeGroupID: 10, Status: "active", StartAt: now.Add(-time.Hour), EndAt: now.Add(24 * time.Hour), FlowTotal: 1000}
	multiSub := model.Subscription{ID: 31, UserID: 1, PlanID: 21, NodeGroupID: 10, Status: "active", StartAt: now.Add(-time.Hour), EndAt: now.Add(24 * time.Hour), FlowTotal: 1000}
	link := model.NodeGroupEndpoint{NodeGroupID: 10, ProtocolEndpointID: 100}
	for _, row := range []any{&groupA, &groupB, &endpoint, &singlePlan, &multiPlan, &multiExtra, &singleSub, &multiSub, &link} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	svc := network.NodeGroupRemoval{Repository: NodeGroupRemoval{DB: db}}
	check, err := svc.Check(t.Context(), 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(check.Blockers) != 0 {
		t.Fatalf("node group deletion must never block on plans/subscriptions, got: %+v", check.Blockers)
	}
	if len(check.Warnings) < 2 {
		t.Fatalf("expected warnings for plans and active subscriptions, got: %+v", check.Warnings)
	}

	facts, err := svc.Remove(t.Context(), 1, 10)
	if err != nil || facts.ID != 10 {
		t.Fatalf("remove failed: %+v %v", facts, err)
	}

	var refreshedSingle, refreshedMulti model.Plan
	if err := db.First(&refreshedSingle, 20).Error; err != nil || refreshedSingle.NodeGroupID != 0 {
		t.Fatalf("single-group plan should become unassigned (0): %+v %v", refreshedSingle, err)
	}
	if err := db.First(&refreshedMulti, 21).Error; err != nil || refreshedMulti.NodeGroupID != 11 {
		t.Fatalf("multi-group plan should promote remaining group 11: %+v %v", refreshedMulti, err)
	}
	var refreshedSingleSub, refreshedMultiSub model.Subscription
	if err := db.First(&refreshedSingleSub, 30).Error; err != nil || refreshedSingleSub.NodeGroupID != 0 {
		t.Fatalf("single-group sub should become unassigned (0): %+v %v", refreshedSingleSub, err)
	}
	if err := db.First(&refreshedMultiSub, 31).Error; err != nil || refreshedMultiSub.NodeGroupID != 11 {
		t.Fatalf("multi-group sub should follow promoted group 11: %+v %v", refreshedMultiSub, err)
	}
	var pubCount int64
	if err := db.Model(&model.NodeConfigPublish{}).Where("node_id = 1").Count(&pubCount).Error; err != nil || pubCount != 1 {
		t.Fatalf("expected affected node publication enqueued, got count=%d err=%v", pubCount, err)
	}
}

func TestPhaseAProxyPoolDeletionUnlinksDisabledAndBlocksEnabledEntries(t *testing.T) {
	db, _ := administrationFixture(t)
	prepareProviderDirectory(t, db)
	if err := db.AutoMigrate(&model.NodeProxyPool{}, &model.NodeProxyPoolBinding{}, &model.NetworkEntry{}); err != nil {
		t.Fatal(err)
	}
	endpoint := model.ProtocolEndpoint{ID: 1, NodeID: 1, Name: "ep-landing", Protocol: "vless", Address: "1.1.1.1", Port: 443, PublicPort: 443, IsActive: true}
	if err := db.Create(&endpoint).Error; err != nil {
		t.Fatal(err)
	}
	pool := model.NodeProxyPool{ID: 50, Name: "Pool-1", Config: "cipher", Revision: 1}
	if err := db.Omit("NodeID").Create(&pool).Error; err != nil {
		t.Fatal(err)
	}
	poolID := uint(50)
	parentID := uint(1)
	disabledEntry := model.ProtocolEndpoint{ID: 60, NodeID: 1, ServiceKind: "forward", DeploymentMode: "managed", ForwardNetwork: "tcp_udp", Name: "DisabledEntry", RuntimeKey: "fwd-60", Protocol: "vless", Address: "1.1.1.1", ParentProtocolID: &parentID, Port: 10060, PublicPort: 10060, EgressProxyPoolID: &poolID, IsActive: false}
	enabledEntry := model.ProtocolEndpoint{ID: 61, NodeID: 1, ServiceKind: "forward", DeploymentMode: "managed", ForwardNetwork: "tcp_udp", Name: "EnabledEntry", RuntimeKey: "fwd-61", Protocol: "vless", Address: "1.1.1.1", ParentProtocolID: &parentID, Port: 10061, PublicPort: 10061, EgressProxyPoolID: &poolID, IsActive: true}
	for _, row := range []any{&disabledEntry, &enabledEntry} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Model(&model.ProtocolEndpoint{}).Where("id = 60").Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}

	store := ProxyPoolMutations{DB: db}
	check, err := store.CheckProxyPoolDeletion(t.Context(), 1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(check.Blockers) != 1 || check.Blockers[0].Code != "enabled_network_entries" {
		t.Fatalf("expected enabled entry blocker, got: %+v", check.Blockers)
	}
	if len(check.Warnings) != 1 || check.Warnings[0].Code != "disabled_network_entries" {
		t.Fatalf("expected disabled entry warning, got: %+v", check.Warnings)
	}
	snapshot, err := store.LoadProxyPoolMutation(t.Context(), 1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitProxyPoolMutation(t.Context(), 1, &snapshot, network.ProxyPoolMutationChange{Delete: true}); err == nil {
		t.Fatal("expected enabled entry to block proxy pool deletion")
	} else {
		var blocked *network.DeletionBlocked
		if !errors.As(err, &blocked) || len(blocked.Check.Blockers) != 1 {
			t.Fatalf("expected DeletionBlocked with check, got: %v", err)
		}
	}

	// Disable the remaining entry -> deletion now succeeds and clears egress_proxy_pool_id on both disabled entries.
	if err := db.Model(&model.ProtocolEndpoint{}).Where("id = 61").Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitProxyPoolMutation(t.Context(), 1, &snapshot, network.ProxyPoolMutationChange{Delete: true}); err != nil {
		t.Fatalf("expected pool deletion to succeed after disabling entries: %v", err)
	}
	var linked int64
	if err := db.Model(&model.ProtocolEndpoint{}).Where("egress_proxy_pool_id = 50").Count(&linked).Error; err != nil || linked != 0 {
		t.Fatalf("disabled entries should have egress_proxy_pool_id cleared, remaining=%d err=%v", linked, err)
	}
}

func TestPhaseANodeDeletionCheckWarnsJumpHostAndClearsExpiredLease(t *testing.T) {
	db, _ := administrationFixture(t)
	prepareProviderDirectory(t, db)
	jumpID := uint(1)
	downstream := model.Node{ID: 2, Name: "downstream-vps", LifecycleStatus: "active", IsEnabled: true, SSHJumpNodeID: &jumpID}
	expired := time.Now().UTC().Add(-time.Hour)
	stalePub := model.NodeConfigPublish{NodeID: 1, Generation: 1, LeaseToken: "stale-lease", LeaseUntil: expired, NextAttemptAt: expired}
	for _, row := range []any{&downstream, &stalePub} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	store := NodeRetirement{DB: db}
	check, err := store.CheckNodeDeletion(t.Context(), 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(check.Blockers) != 0 {
		t.Fatalf("expired lease must not hard-block node delete check, got: %+v", check.Blockers)
	}
	codes := map[string]bool{}
	for _, w := range check.Warnings {
		codes[w.Code] = true
	}
	if !codes["expired_publication_lease"] || !codes["ssh_jump_dependents"] {
		t.Fatalf("expected expired_publication_lease and ssh_jump_dependents warnings, got: %+v", check.Warnings)
	}

	if err := finalizeManagedNodeDeletion(db, 1); err != nil {
		t.Fatalf("finalizeManagedNodeDeletion failed: %v", err)
	}
	var refreshed model.Node
	if err := db.First(&refreshed, 2).Error; err != nil || refreshed.SSHJumpNodeID != nil {
		t.Fatalf("downstream ssh_jump_node_id should be cleared on jump host deletion: %+v %v", refreshed, err)
	}
}
