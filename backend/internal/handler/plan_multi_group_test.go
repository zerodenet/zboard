package handler

import (
	"slices"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/commerce"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestPlanMultipleGroupsDeliverAndRevokeOnlyRemovedRoutes(t *testing.T) {
	assertPlanMultipleGroups(t, newOrderFixture(t))
}

func TestMySQLPlanMultipleGroupsDeliverAndRevokeOnlyRemovedRoutes(t *testing.T) {
	assertPlanMultipleGroups(t, newMySQLBusinessOrderFixture(t))
}

func assertPlanMultipleGroups(t *testing.T, base orderFixture) {
	t.Helper()
	f := newPlanGroupFixture(t, base)
	ctx := t.Context()
	now := time.Now().UTC()
	groups := []uint{base.group.ID, f.group.ID}
	draft := planCreationRequest(0)
	draft.NodeGroupIDs = &groups
	created, err := base.h.services.PlanCreation.Create(ctx, 1, draft)
	if err != nil || !slices.Equal(created.NodeGroupIDs, groups) {
		t.Fatalf("create multiple groups: %+v %v", created, err)
	}
	details, err := base.h.services.PlanDetails.Administrative(ctx, 1, created.ID)
	if err != nil || !slices.Equal(details.NodeGroupIDs, groups) || len(details.NodeGroups) != 2 || details.NodeGroups[1].Name != f.group.Name {
		t.Fatalf("plan detail lost group selection: %+v %v", details, err)
	}

	list, err := base.h.services.PlanListing.Administrative(ctx, 1, commerce.PlanListQuery{PlanID: created.ID, IncludeInactive: true})
	if err != nil || len(list.Items) != 1 || !slices.Equal(list.Items[0].NodeGroupIDs, groups) || len(list.Items[0].NodeGroups) != 2 {
		t.Fatalf("plan list lost group selection: %+v %v", list, err)
	}
	var subscription model.Subscription
	if err := f.db.First(&subscription, f.subscription).Error; err != nil {
		t.Fatal(err)
	}
	parentID := f.added.ID
	entry := model.ProtocolEndpoint{ServiceKind: "forward", DeploymentMode: "external", Protocol: "forward", NodeID: f.added.NodeID, ParentProtocolID: &parentID, ForwardPathConfig: "{}", Name: "external front", ForwardNetwork: "tcp", Address: "front.example.test", Port: 443, PublicPort: 443, IsActive: true}
	if err := f.db.Create(&entry).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Create(&model.NodeGroupEndpoint{NodeGroupID: f.group.ID, ProtocolEndpointID: entry.ID}).Error; err != nil {
		t.Fatal(err)
	}
	plan, err := base.h.services.PlanUpdate.Update(ctx, 1, subscription.PlanID, commerce.PlanUpdateRequest{NodeGroupIDs: &groups, ExpectedRevision: &base.planRecord.Revision})
	if err != nil || !slices.Equal(plan.NodeGroupIDs, groups) {
		t.Fatalf("add access group: %+v %v", plan, err)
	}
	for _, endpoint := range []model.ProtocolEndpoint{f.old, f.shared, f.added} {
		confirmTestCredentialConfiguration(t, base.h, endpoint.NodeID)
	}

	view := func(filter subscriptionProjectionFilter) (map[uint]int, map[uint]int) {
		nodes, err := base.h.buildProjectedSubscriptionManifestNodes(ctx, []model.Subscription{subscription}, filter, now)
		if err != nil {
			t.Fatal(err)
		}
		direct, fronts := make(map[uint]int), make(map[uint]int)
		for _, node := range nodes {
			if node.NetworkEntryID != 0 {
				fronts[node.NetworkEntryID]++
			} else {
				direct[node.ID]++
			}
		}
		return direct, fronts
	}
	direct, fronts := view(subscriptionProjectionFilter{})
	if len(direct) != 3 || direct[f.old.ID] != 1 || direct[f.shared.ID] != 1 || direct[f.added.ID] != 1 || fronts[entry.ID] != 1 {
		t.Fatalf("combined subscription routes: direct=%v fronts=%v", direct, fronts)
	}
	direct, fronts = view(subscriptionProjectionFilter{NodeGroups: map[string]struct{}{f.group.Code: {}}})
	if len(direct) != 2 || direct[f.shared.ID] != 1 || direct[f.added.ID] != 1 || fronts[entry.ID] != 1 {
		t.Fatalf("group filter did not narrow routes: direct=%v fronts=%v", direct, fronts)
	}
	var added, shared model.ProtocolCredential
	for _, item := range []struct {
		endpoint uint
		row      *model.ProtocolCredential
	}{{f.added.ID, &added}, {f.shared.ID, &shared}} {
		if err := f.db.Where("subscription_id = ? AND protocol_endpoint_id = ?", subscription.ID, item.endpoint).First(item.row).Error; err != nil {
			t.Fatal(err)
		}
	}
	primaryOnly := groups[:1]
	if _, err := base.h.services.PlanUpdate.Update(ctx, 1, subscription.PlanID, commerce.PlanUpdateRequest{NodeGroupIDs: &primaryOnly, ExpectedRevision: &plan.Revision}); err != nil {
		t.Fatal(err)
	}
	direct, fronts = view(subscriptionProjectionFilter{})
	if len(direct) != 2 || direct[f.old.ID] != 1 || direct[f.shared.ID] != 1 || len(fronts) != 0 {
		t.Fatalf("removed routes still delivered or shared routes disappeared: direct=%v fronts=%v", direct, fronts)
	}
	if err := f.db.First(&added, added.ID).Error; err != nil || added.Status != "revoked" {
		t.Fatalf("removed route retained authorization: %+v %v", added, err)
	}
	var retained model.ProtocolCredential
	if err := f.db.First(&retained, shared.ID).Error; err != nil || retained.Status != "active" || retained.Secret != shared.Secret {
		t.Fatalf("shared route lost its credential: %+v %v", retained, err)
	}
}
