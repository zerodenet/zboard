package handler

import (
	"fmt"
	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/jobstore"
	"github.com/zerodenet/zboard/backend/internal/capabilities/jobs"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"net/http/httptest"
	"testing"
	"time"
)

func TestNodeDeletionRollsBackAssociationsWhenDeleteFails(t *testing.T) {
	f, a, b := networkEntryFixture(t)
	entry := saveEntryForTest(t, f, a, b, "")
	group := model.NodeGroup{Name: "rollback", Code: "rollback"}
	if err := f.h.db.Create(&group).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.h.db.Create(&model.NodeGroupEndpoint{NodeGroupID: group.ID, ProtocolEndpointID: entry.ID}).Error; err != nil {
		t.Fatal(err)
	}
	f.h.db.Where("1 = 1").Delete(&model.NodeConfigPublish{})
	if err := f.h.db.Exec(fmt.Sprintf("CREATE TRIGGER deny_node_delete BEFORE DELETE ON nodes WHEN OLD.id = %d BEGIN SELECT RAISE(ABORT, 'test delete failure'); END", b.NodeID)).Error; err != nil {
		t.Fatal(err)
	}
	var originalNode model.Node
	if err := f.h.db.First(&originalNode, b.NodeID).Error; err != nil {
		t.Fatal(err)
	}
	f.h.backgroundJobs()
	f.h.services.Jobs.Detach(network.NodeRetirementHandler)
	w := httptest.NewRecorder()
	f.h.NodeCascadeDeleteHandler(w, announcementRequest("DELETE", fmt.Sprintf("/api/v1/nodes/%d", b.NodeID), f.admin, ""))
	if w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	executor := jobs.Executor{Store: jobstore.New(f.h.db), Worker: "delete-rollback-test", Timeout: time.Minute, Handlers: map[string]jobs.Handler{network.NodeRetirementHandler: f.h.services.NodeRetirement(f.h).Execute}}
	if err := executor.RunOne(t.Context()); err == nil {
		t.Fatal("delete failure was ignored")
	}
	var retainedEntry model.ProtocolEndpoint
	if err := f.h.db.First(&retainedEntry, entry.ID).Error; err != nil {
		t.Fatal("failed deletion lost entry")
	}
	var links int64
	f.h.db.Model(&model.NodeGroupEndpoint{}).Where("protocol_endpoint_id = ?", entry.ID).Count(&links)
	if links != 1 {
		t.Fatal("failed deletion lost group link")
	}
	if err := f.h.db.First(&b, b.ID).Error; err != nil {
		t.Fatal("failed deletion lost landing protocol")
	}
	var retainedNode model.Node
	if err := f.h.db.First(&retainedNode, b.NodeID).Error; err != nil {
		t.Fatal(err)
	}
	if retainedNode.LifecycleStatus != "deleting" || retainedNode.IsEnabled || retainedNode.ArchivedAt != nil {
		t.Fatal("failed deletion left node disabled or deleting")
	}

	var queued int64
	f.h.db.Model(&model.NodeConfigPublish{}).Count(&queued)
	if queued != 0 {
		t.Fatal("failed deletion committed runtime withdrawal")
	}
}

func TestActiveProtocolDeletionClearsReferencesAndQueuesWithoutSSH(t *testing.T) {
	f, a, b := networkEntryFixture(t)
	entry := saveEntryForTest(t, f, a, b, "")
	group := model.NodeGroup{Name: "unused", Code: "unused"}
	if err := f.h.db.Create(&group).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.h.db.Create(&model.NodeGroupEndpoint{NodeGroupID: group.ID, ProtocolEndpointID: b.ID}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.h.db.Create(&model.NodeGroupEndpoint{NodeGroupID: group.ID, ProtocolEndpointID: entry.ID}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.h.db.Model(&group).Update("is_enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	f.h.db.Where("1 = 1").Delete(&model.NodeConfigPublish{})
	w := httptest.NewRecorder()
	f.h.ProtocolEndpointDeleteHandler(w, announcementRequest("DELETE", fmt.Sprintf("/api/v1/admin/protocol-endpoints/%d", b.ID), f.admin, ""))
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var entries, links, queued int64
	f.h.db.Model(&model.ProtocolEndpoint{}).Where("service_kind = ? AND (legacy_entry_id = ? OR id = ?)", "forward", entry.ID, entry.ID).Count(&entries)
	f.h.db.Model(&model.NodeGroupEndpoint{}).Where("node_group_id = ?", group.ID).Count(&links)
	f.h.db.Model(&model.NodeConfigPublish{}).Where("node_id IN ?", []uint{a.ID, b.NodeID}).Count(&queued)
	if entries != 0 || links != 0 || queued != 2 {
		t.Fatalf("entries=%d links=%d queued=%d", entries, links, queued)
	}
	var node model.Node
	if err := f.h.db.First(&node, b.NodeID).Error; err != nil {
		t.Fatal("protocol deletion deleted VPS")
	}
}

func TestProtocolEndpointDeletionQueuesWithdrawalDuringPublication(t *testing.T) {
	f, _, endpoint := networkEntryFixture(t)
	if err := f.h.db.Create(&model.ProtocolDeployment{ProtocolEndpointID: endpoint.ID, NodeID: endpoint.NodeID, Status: "running"}).Error; err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	f.h.ProtocolEndpointDeleteHandler(w, announcementRequest("DELETE", fmt.Sprintf("/api/v1/admin/protocol-endpoints/%d", endpoint.ID), f.admin, ""))
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var count int64
	if err := f.h.db.Model(&model.ProtocolEndpoint{}).Where("id = ?", endpoint.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("endpoint count=%d error=%v", count, err)
	}
}
