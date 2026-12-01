package networkstore

import (
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestPortForwardSQLStoresUsageAndPreservesItOnStop(t *testing.T) {
	db, _ := administrationFixture(t)
	seedNodeAdministrationAdmin(t, db)
	node := model.Node{Name: "forward", Config: "{}"}
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	store := PortForwards{DB: db}
	ctx := t.Context()
	rows, err := store.Create(ctx, 1, network.PortForwardBatch{
		NodeID: node.ID, ListenAddress: "0.0.0.0",
		Mappings: []network.PortForwardMapping{{Port: 30000, TargetAddress: "127.0.0.1", TargetPort: 443}},
	})
	if err != nil || len(rows) != 1 {
		t.Fatalf("create rows=%+v, err=%v", rows, err)
	}
	origin := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	square := network.PortForwardSample{
		NodeID: node.ID, ForwardID: rows[0].ID, CoreID: "kernel-1", FlowID: "flow-1",
		At: origin, BytesUp: 11, BytesDown: 7,
	}
	next := square
	next.At = origin.Add(time.Hour)
	next.BytesUp, next.BytesDown = 14, 25
	zero := next
	zero.FlowID, zero.BytesUp, zero.BytesDown = "flow-2", 0, 0
	if err := store.RecordTraffic(ctx, []network.PortForwardSample{square, square, next, square, next, zero}); err != nil {
		t.Fatal(err)
	}
	stopped := false
	if err := store.Change(ctx, 1, rows[0].ID, &stopped); err != nil {
		t.Fatal(err)
	}
	report, err := store.List(ctx, 1, next.At.Unix(), next.At.Add(time.Hour).Unix())
	if err != nil || len(report) != 1 || report[0].Enabled || !report[0].Pending || !report[0].Observed ||
		report[0].BytesUp == nil || *report[0].BytesUp != 3 || report[0].BytesDown == nil || *report[0].BytesDown != 18 {
		t.Fatalf("current-hour report=%+v, err=%v", report, err)
	}
	if err := store.Change(ctx, 1, rows[0].ID, nil); err != nil {
		t.Fatal(err)
	}
	var history int64
	if err := db.Model(&model.PortForwardHour{}).Where("port_forward_id = ?", rows[0].ID).Count(&history).Error; err != nil || history != 2 {
		t.Fatalf("historical buckets=%d, err=%v", history, err)
	}
}
