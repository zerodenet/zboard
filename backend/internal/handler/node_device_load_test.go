package handler

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/observabilitystore"
	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestNodeDeviceLoadEventHistoryAndLegacyFallback(t *testing.T) {
	h, _ := newPublishFixture(t)
	checkNodeDeviceLoadHistory(t, h)
}

func TestMySQLNodeDeviceLoadEventHistory(t *testing.T) {
	h, _ := newMySQLPublishHandlers(t)
	if err := h.db.Create(&model.Node{ID: 1, Name: "device-load", Config: "{}"}).Error; err != nil {
		t.Fatal(err)
	}
	checkNodeDeviceLoadHistory(t, h)
}

func checkNodeDeviceLoadHistory(t *testing.T, h *handlers) {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Minute)
	node, err := h.loadNodeContext(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	read := func(at time.Time) deviceLoadResponse {
		t.Helper()
		response, err := h.readDeviceLoad(ctx, node, 60, at)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	if value := read(now); value.Supported || value.Current != nil {
		t.Fatalf("unknown kernel must use the legacy view: %+v", value)
	}
	if err := observabilitystore.SetNodeDeviceLoadCapability(h.db, node, "sha", true, now); err != nil {
		t.Fatal(err)
	}
	if value := read(now); !value.Supported || value.Current != nil {
		t.Fatalf("supported kernel should be waiting for its first sample: %+v", value)
	}
	send := func(offset time.Duration, cpu string, wantStatus int) {
		t.Helper()
		at := now.Add(offset).UnixMilli()
		payload := fmt.Sprintf(`{"core_instance_id":"core-1","sampled_at_unix_ms":%d,"cpu_percent":%s,"memory":{"used_bytes":20,"total_bytes":40,"available_bytes":20},"network":[{"name":"eth0","rx_bytes_per_second":128,"tx_bytes_per_second":0}]}`, at, cpu)
		state := &zeroEventRequestState{
			event: zeroEventEnvelope{EventID: "fixture", EventType: zeroadapter.DeviceLoadEvent, OccurredAtUnixMillis: at, CoreInstanceID: "core-1", Payload: json.RawMessage(payload)},
			node:  network.EventNode{ID: node.ID, AssetTag: node.AssetTag}, receivedAt: now,
		}
		req := httptest.NewRequest("POST", "/api/zero/events", nil)
		req = withZeroEventState(req, state)
		w := httptest.NewRecorder()
		h.ZeroEventHandler(w, req)
		if w.Code != wantStatus {
			t.Fatalf("event offset %s returned %d: %s", offset, w.Code, w.Body.String())
		}
	}
	send(-5*time.Minute, "null", 200)
	send(-10*time.Second, "20", 200)
	send(-50*time.Second, "10", 200) // Out-of-order within the latest minute.
	send(-10*time.Second, "5", 200)  // Replay cannot replace the accepted point.
	send(-5*time.Second, "101", 400)
	send(-8*24*time.Hour, "90", 200) // Expired queued reports are acknowledged.
	got := read(now)
	if len(got.Points) != 2 || got.Points[0].CPU != nil || got.Current == nil || got.Current.CPU == nil || *got.Current.CPU != 20 || got.Stale {
		t.Fatalf("unexpected minute history: %+v", got)
	}
	if old := read(now.Add(2 * time.Hour)); !old.Stale || old.Current == nil || len(old.Points) != 0 {
		t.Fatalf("expected stale latest snapshot outside selected window: %+v", old)
	}
	if err := observabilitystore.SetNodeDeviceLoadCapability(h.db, node, "old-sha", false, now); err != nil {
		t.Fatal(err)
	}
	if old := read(now); old.Supported || old.Current != nil || len(old.Points) != 0 {
		t.Fatalf("downgraded node exposed its former telemetry: %+v", old)
	}
}

func TestNodeDeviceLoadPruneKeepsRecentAssets(t *testing.T) {
	h, _ := newPublishFixture(t)
	now := time.Now().UTC()
	old := now.Add(-8*24*time.Hour).UnixMilli() / deviceLoadMinuteMS
	fresh := now.UnixMilli() / deviceLoadMinuteMS
	for _, row := range []model.NodeDeviceLoadMinute{
		{NodeID: 1, AssetTag: "one", Minute: old, Payload: []byte("{}")},
		{NodeID: 1, AssetTag: "two", Minute: fresh, Payload: []byte("{}")},
	} {
		if err := h.db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := h.pruneNodeDeviceLoad(t.Context()); err != nil {
		t.Fatal(err)
	}
	var rows []model.NodeDeviceLoadMinute
	if err := h.db.Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].AssetTag != "two" {
		t.Fatalf("unexpected retained rows: %+v, %v", rows, err)
	}
}
