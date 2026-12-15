package handler

import (
	"encoding/json"
	"fmt"
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
	if err := h.db.Exec("ALTER TABLE node_device_load_capabilities MODIFY asset_tag VARCHAR(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL").Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := h.db.Model(&model.Node{}).Where("id = ?", 1).Updates(map[string]interface{}{
		"ssh_verified_at": now, "node_credential_prefix": "test-prefix", "connector_last_seen_at": now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	node, found, err := h.services.NodeDeviceLoad.NextProbe(t.Context(), now.Add(-time.Minute), now.Add(time.Minute))
	if err != nil || !found || node.ID != 1 || node.AssetTag == "" {
		t.Fatalf("probe must tolerate differing asset collations: node=%d found=%t err=%v", node.ID, found, err)
	}
}

func TestNodeDeviceLoadJobsRegisterWithCoreScheduler(t *testing.T) {
	h, _ := newPublishFixture(t)
	for _, job := range h.deviceLoadJobs() {
		job.Immediate = false
		if err := h.services.RegisterPeriodicJob(job); err != nil {
			t.Fatalf("register %s: %v", job.ID, err)
		}
		t.Cleanup(func() { h.services.RemoveJob(job.ID) })
	}
}

func checkNodeDeviceLoadHistory(t *testing.T, h *handlers) {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Minute)
	node, err := h.loadNodeContext(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	var persisted model.Node
	if err := h.db.Select("asset_tag").First(&persisted, node.ID).Error; err != nil {
		t.Fatal(err)
	}
	if node.AssetTag == "" || node.AssetTag != persisted.AssetTag {
		t.Fatalf("runtime node did not retain its stored asset identity: %q != %q", node.AssetTag, persisted.AssetTag)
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
	if err := h.services.NodeDeviceLoad.SetCapability(ctx, node, "sha", true, now); err != nil {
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
	if err := h.services.NodeDeviceLoad.SetCapability(ctx, node, "old-sha", false, now); err != nil {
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

func TestControlLinkPublicationPreservesDeviceLoadForMatchingKernel(t *testing.T) {
	h, _ := newPublishFixture(t)
	ctx := t.Context()
	node, err := h.loadNode(1)
	if err != nil {
		t.Fatal(err)
	}
	// A real session must handle config.validate even when the installed
	// binary has no SHA. An inconclusive load probe must not reuse another SHA.
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		for {
			var req struct {
				ID     uint64          `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if conn.ReadJSON(&req) != nil {
				return
			}
			if req.Method != "config.validate" {
				t.Errorf("unexpected command %s", req.Method)
				return
			}
			reply := map[string]any{"api_id": "zero.api.v2", "id": req.ID, "ok": true, "result": map[string]any{"accepted": true}}
			if strings.Contains(string(req.Params), zeroadapter.DeviceLoadEvent) {
				reply["ok"] = false
				reply["error"] = map[string]string{"code": "unavailable", "message": "validation temporarily unavailable"}
			}
			if conn.WriteJSON(reply) != nil {
				return
			}
		}
	}))
	defer server.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	session := newZeroControlLinkSession(node.ID, node.AssetTag, "node-1", "zero.api.v2", "v0.1.0", "test-core", conn)
	done := make(chan struct{})
	go func() { defer close(done); session.runReadLoop(nil, nil, nil) }()
	defer func() { session.Close(websocket.CloseNormalClosure, "test complete"); <-done }()
	hub := h.controlLinkHub()
	hub.Register(node.ID, session)
	defer hub.Unregister(node.ID, session)
	const sha = "installed-binary"
	if err := h.services.NodeDeviceLoad.SetCapability(ctx, node, sha, true, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		current, err := h.loadNode(node.ID)
		if err != nil {
			t.Fatal(err)
		}
		probe, err := h.resolvePublicationKernelProbe(ctx, current)
		if err != nil {
			t.Fatal(err)
		}
		if got := h.deviceLoadForPublication(ctx, current, probe); got != want {
			t.Fatalf("device load enabled = %t, want %t (probe SHA %q)", got, want, probe.BinarySHA256)
		}
	}
	check(false)
	state := model.NodeKernelState{NodeID: node.ID, InstalledVersion: "0.1.0", InstalledSHA256: sha}
	if err := h.db.Create(&state).Error; err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := h.db.Model(&state).Update("installed_sha256", "different-binary").Error; err != nil {
		t.Fatal(err)
	}
	check(false)
}
