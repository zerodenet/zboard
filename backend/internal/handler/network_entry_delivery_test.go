package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestNetworkEntryGrantAuthenticatesLandingWithoutExposingDirectAddress(t *testing.T) {
	f, a, b := networkEntryFixture(t)
	assertNetworkEntryCredentialDelivery(t, f, a, b)
}
func TestMySQLNetworkEntryCredentialDeliveryRequiresBothNodes(t *testing.T) {
	h, _ := newMySQLBusinessHandlers(t)
	user := model.User{ID: 1, Email: "entry-delivery@example.test", Password: "hash", Status: userStatusActive, IsAdmin: true}
	if err := h.db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	token, _, err := h.issueToken(authClaims{UserID: 1, Email: user.Email, IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	f, a, b := seedNetworkEntryFixture(t, trafficReadFixture{h: h, admin: token, token: token})
	assertNetworkEntryCredentialDelivery(t, f, a, b)
}
func assertNetworkEntryCredentialDelivery(t *testing.T, f trafficReadFixture, a model.Node, b model.ProtocolEndpoint) {
	t.Helper()
	b.Protocol = "vless"
	b.ClientConfig = `{"type":"vless","server":"landing.example.test","port":1443}`
	b.ServerConfig, _ = f.h.credentialCipher.Encrypt(`{"type":"vless","users":[]}`)
	if err := f.h.db.Save(&b).Error; err != nil {
		t.Fatal(err)
	}
	entry := saveEntryForTest(t, f, a, b, "")
	group := model.NodeGroup{Name: "entry only", Code: "entry-only"}
	if err := f.h.db.Create(&group).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.h.db.Create(&model.NodeGroupEndpoint{NodeGroupID: group.ID, ProtocolEndpointID: entry.ID}).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	plan := model.Plan{Name: "entry-delivery-plan", Slug: "entry-delivery-plan", NodeGroupID: group.ID, TrafficBytes: 1000}
	if err := f.h.db.Create(&plan).Error; err != nil {
		t.Fatal(err)
	}
	sku := model.PlanSKU{PlanID: plan.ID, Name: "Monthly", Code: "entry-delivery-monthly", BillingUnit: "month", BillingValue: 1, PriceCents: 100, Currency: "CNY"}
	if err := f.h.db.Create(&sku).Error; err != nil {
		t.Fatal(err)
	}
	sub := model.Subscription{PlanID: plan.ID, PlanSKUID: sku.ID, StartAt: now, Config: "{}", UserID: 1, NodeGroupID: group.ID, Status: subStatusActive, EndAt: now.Add(time.Hour), FlowTotal: 1000}
	if err := f.h.db.Create(&sub).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.h.ensureCredentialsForSubscriptions([]model.Subscription{sub}); err != nil {
		t.Fatal(err)
	}
	var count int64
	f.h.db.Model(&model.ProtocolCredential{}).Where("subscription_id = ?", sub.ID).Count(&count)
	if count != 1 {
		t.Fatal("entry grant must create one landing credential")
	}
	pending, err := f.h.buildProjectedSubscriptionManifestNodes(context.Background(), []model.Subscription{sub}, subscriptionProjectionFilter{}, now)
	if err != nil || len(pending) != 0 {
		t.Fatal("unconfirmed listener became available", len(pending), err)
	}
	confirmTestCredentialConfiguration(t, f.h, b.NodeID)
	pending, err = f.h.buildProjectedSubscriptionManifestNodes(context.Background(), []model.Subscription{sub}, subscriptionProjectionFilter{}, now)
	if err != nil || len(pending) != 0 {
		t.Fatal("landing confirmation stood in for new listener delivery", len(pending), err)
	}
	confirmTestCredentialConfiguration(t, f.h, a.ID)
	f.h.db.Where("1 = 1").Delete(&model.NodeConfigPublish{})
	nodes, err := f.h.buildProjectedSubscriptionManifestNodes(context.Background(), []model.Subscription{sub}, subscriptionProjectionFilter{}, now)
	if err != nil || len(nodes) != 1 || nodes[0].CredentialID == "" {
		t.Fatalf("entry-only delivery: %v %v", nodes, err)
	}
	// Explicit B permission supplies one credential shared by direct and front.
	if err := f.h.db.Create(&model.NodeGroupEndpoint{NodeGroupID: group.ID, ProtocolEndpointID: b.ID}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.h.ensureCredentialsForSubscriptions([]model.Subscription{sub}); err != nil {
		t.Fatal(err)
	}
	f.h.db.Where("1 = 1").Delete(&model.NodeConfigPublish{})
	nodes, err = f.h.buildProjectedSubscriptionManifestNodes(context.Background(), []model.Subscription{sub}, subscriptionProjectionFilter{}, now)
	if err != nil || len(nodes) != 2 || nodes[0].CredentialID == "" || nodes[0].CredentialID != nodes[1].CredentialID {
		t.Fatalf("explicit A+B: %v %v", nodes, err)
	}
	stale := now.Add(-10 * time.Minute)
	if err := f.h.db.Model(&model.Node{}).Where("id IN ?", []uint{a.ID, b.NodeID}).Update("last_seen_at", stale).Error; err != nil {
		t.Fatal(err)
	}
	for _, nodeID := range []uint{a.ID, b.NodeID} {
		if err := enqueueNodeConfigPublish(f.h.db, nodeID, b.ID, 0); err != nil {
			t.Fatal(err)
		}
	}
	nodes, err = f.h.buildProjectedSubscriptionManifestNodes(context.Background(), []model.Subscription{sub}, subscriptionProjectionFilter{}, now)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("stale telemetry or pending publication removed working routes: %v %v", nodes, err)
	}
	if err := f.h.db.Model(&model.ProtocolEndpoint{}).Where("id = ?", entry.ID).Update("public_port", entry.PublicPort+1).Error; err != nil {
		t.Fatal(err)
	}
	changed, err := f.h.buildProjectedSubscriptionManifestNodes(context.Background(), []model.Subscription{sub}, subscriptionProjectionFilter{}, now)
	if err != nil || len(changed) != 1 || changed[0].NetworkEntryID != 0 {
		t.Fatal("old proof exposed changed listener binding or erased independent direct grant", len(changed), err)
	}
	if err := f.h.db.Model(&model.ProtocolEndpoint{}).Where("id = ?", entry.ID).Update("public_port", entry.PublicPort).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.h.db.Model(&model.Node{}).Where("id = ?", b.NodeID).Update("last_seen_at", nil).Error; err != nil {
		t.Fatal(err)
	}
	nodes, err = f.h.buildProjectedSubscriptionManifestNodes(context.Background(), []model.Subscription{sub}, subscriptionProjectionFilter{}, now)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("missing observation erased confirmed landing credentials: nodes=%d error=%v", len(nodes), err)
	}
	if err := f.h.db.Model(&model.Node{}).Where("id = ?", b.NodeID).Update("last_seen_at", stale).Error; err != nil {
		t.Fatal(err)
	}
	credentials := activeEndpointCredentialsForTest(t, f.h, b.ID, now)
	if len(credentials) != 1 {
		t.Fatalf("explicit B auth: %v", credentials)
	}
	// Removing direct access retains entry delivery and the shared credential.
	if err := f.h.db.Where("node_group_id = ? AND protocol_endpoint_id = ?", group.ID, b.ID).Delete(&model.NodeGroupEndpoint{}).Error; err != nil {
		t.Fatal(err)
	}
	nodes, err = f.h.buildProjectedSubscriptionManifestNodes(context.Background(), []model.Subscription{sub}, subscriptionProjectionFilter{}, now)
	if err != nil || len(nodes) != 1 {
		t.Fatalf("retained entry lost delivery: %v %v", nodes, err)
	}
	credentials = activeEndpointCredentialsForTest(t, f.h, b.ID, now)
	if len(credentials) != 1 {
		t.Fatalf("retained entry lost runtime authorization: %v", credentials)
	}
	// Removal of the final grant rejects stale credentials immediately.
	if err := f.h.db.Where("node_group_id = ?", group.ID).Delete(&model.NodeGroupEndpoint{}).Error; err != nil {
		t.Fatal(err)
	}
	nodes, err = f.h.buildProjectedSubscriptionManifestNodes(context.Background(), []model.Subscription{sub}, subscriptionProjectionFilter{}, now)
	if err != nil || len(nodes) != 0 {
		t.Fatalf("removed entry still delivered: %v %v", nodes, err)
	}
	if credentials = activeEndpointCredentialsForTest(t, f.h, b.ID, now); len(credentials) != 0 {
		t.Fatalf("removed entry still authenticates: %v", credentials)
	}
	if err := f.h.reconcileNodeGroupCredentials(group.ID); err != nil {
		t.Fatal(err)
	}
	var credential model.ProtocolCredential
	if err := f.h.db.Where("subscription_id = ?", sub.ID).First(&credential).Error; err != nil {
		t.Fatal(err)
	}
	if credential.Status != protocolCredentialStatusRevoked {
		t.Fatal("old implicit credential was not revoked")
	}
	// Static templates are also forbidden from smuggling a landing credential.
	b.Protocol = "http"
	b.ClientConfig = `{"type":"http","username":"shared","password":"secret"}`
	f.h.db.Save(&b)
	nodes, err = f.h.buildAuthorizedNetworkEntries(context.Background(), []model.Subscription{sub}, subscriptionProjectionFilter{}, now)
	if err != nil || len(nodes) != 0 {
		t.Fatalf("static B config bypassed grant: %v %v", nodes, err)
	}
}

func TestNodeGroupCanAssignOnlyNetworkEntryAndRejectStaleOrInvalidUpdates(t *testing.T) {
	f, a, b := networkEntryFixture(t)
	entry := saveEntryForTest(t, f, a, b, "")
	response := httptest.NewRecorder()
	f.h.NodeGroupCreateHandler(response, announcementRequest(http.MethodPost, "/api/v1/admin/node-groups", f.admin,
		fmt.Sprintf(`{"name":"Front only","code":"front-only","is_enabled":true,"protocol_endpoint_ids":[],"network_entry_ids":[%d]}`, entry.ID)))
	if response.Code != 200 {
		t.Fatalf("create front-only group: %d %s", response.Code, response.Body.String())
	}
	var created struct{ Data nodeGroupMutationResponse }
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	group := model.NodeGroup{
		ID: created.Data.ID, Name: created.Data.Name, Code: created.Data.Code,
		IsEnabled: created.Data.IsEnabled, Revision: created.Data.Revision,
		ProtocolEndpointIDs: created.Data.ProtocolEndpointIDs, NetworkEntryIDs: created.Data.NetworkEntryIDs,
	}
	if len(group.ProtocolEndpointIDs) != 0 || len(group.NetworkEntryIDs) != 1 {
		t.Fatalf("group=%+v", group)
	}
	if err := validateNodeGroupMembershipAvailability(f.h.db, group); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"expected_revision":0,"network_entry_ids":[]}`, 409},
		{`{"expected_revision":1,"network_entry_ids":[999999]}`, 400},
	} {
		w := httptest.NewRecorder()
		f.h.NodeGroupUpdateHandler(w, announcementRequest(http.MethodPut, fmt.Sprintf("/api/v1/admin/node-groups/%d", group.ID), f.admin, tc.body))
		if w.Code != tc.status {
			t.Fatalf("update %s: %d %s", tc.body, w.Code, w.Body.String())
		}
	}
	// Failed replacements roll back membership changes.
	if err := loadNodeGroupNetworkEntryIDs(f.h.db, &group); err != nil {
		t.Fatal(err)
	}
	if len(group.NetworkEntryIDs) != 1 {
		t.Fatal("failed mutation removed grant")
	}
	// Removing direct B access is allowed while the same group still has a front.
	if err := f.h.db.Create(&model.NodeGroupEndpoint{NodeGroupID: group.ID, ProtocolEndpointID: b.ID}).Error; err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	f.h.NodeGroupUpdateHandler(w, announcementRequest(http.MethodPut, fmt.Sprintf("/api/v1/admin/node-groups/%d", group.ID), f.admin, `{"expected_revision":1,"protocol_endpoint_ids":[]}`))
	if w.Code != http.StatusOK {
		t.Fatalf("remove direct access with retained front: %d %s", w.Code, w.Body.String())
	}
	// Flexible binding allows clearing the remaining entries on an enabled group.
	w = httptest.NewRecorder()
	f.h.NodeGroupUpdateHandler(w, announcementRequest(http.MethodPut, fmt.Sprintf("/api/v1/admin/node-groups/%d", group.ID), f.admin, `{"expected_revision":2,"network_entry_ids":[]}`))
	if w.Code != http.StatusOK {
		t.Fatalf("clear remaining entries under flexible binding: %d %s", w.Code, w.Body.String())
	}
}
