package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"github.com/zerodenet/zboard/backend/internal/zeroevent"
)

func TestSharedPortForwardPublishesBareTCPUDPAndMetersListener(t *testing.T) {
	f, node, landing := networkEntryFixture(t)
	const base = "/api/v1/admin/port-forwards"
	manage := func(method, path, token, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		f.h.PortForwardsHandler(w, announcementRequest(method, path, token, body))
		return w
	}
	create := func(token string, mappings string) *httptest.ResponseRecorder {
		return manage(http.MethodPost, base, token, fmt.Sprintf(`{"node_id":%d,"listen_address":"0.0.0.0","mappings":%s}`, node.ID, mappings))
	}
	rowsJSON := fmt.Sprintf(`[{"port":32201,"target_address":"127.0.0.1","target_port":8443},{"port":32202,"target_address":%q,"target_port":%d},{"port":32203,"target_address":"outside.example.test","target_port":9443}]`, landing.Address, landing.PublicPort)
	if w := create(f.token, rowsJSON); w.Code != http.StatusForbidden {
		t.Fatalf("regular user created a forward: %s", w.Body)
	}
	if w := create(f.admin, `[{"port":32201,"target_address":"127.0.0.1","target_port":32201}]`); w.Code != http.StatusBadRequest {
		t.Fatalf("loop target accepted: %s", w.Body)
	}
	w := create(f.admin, rowsJSON)
	var created struct{ Data []model.PortForward }
	if err := json.Unmarshal(w.Body.Bytes(), &created); w.Code != http.StatusOK || err != nil || len(created.Data) != 3 {
		t.Fatalf("create: %d %s (%v)", w.Code, w.Body, err)
	}
	if w := create(f.admin, `[{"port":32204,"target_address":"127.0.0.1","target_port":8443},{"port":32202,"target_address":"outside.example.test","target_port":9443}]`); w.Code != http.StatusBadRequest {
		t.Fatalf("overlapping port accepted: %s", w.Body)
	}
	id := created.Data[0].ID
	payload, _, err := f.h.compileNodeRuntimeConfig(node, "connector-test", "0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Inbounds []struct {
			Tag      string
			Listen   struct{ Port int }
			UDP      struct{ Enabled bool }
			Protocol struct {
				Type, Target string
				Port         int
			}
		}
	}
	if err := json.Unmarshal(payload, &config); err != nil || len(config.Inbounds) != 3 {
		t.Fatalf("render: %v %s", err, payload)
	}
	for i, inbound := range config.Inbounds {
		if inbound.Tag != network.PortForwardTag(created.Data[i].ID) || !inbound.UDP.Enabled || inbound.Protocol.Type != "direct" ||
			inbound.Listen.Port != created.Data[i].Port || inbound.Protocol.Target != created.Data[i].TargetAddress || inbound.Protocol.Port != created.Data[i].TargetPort {
			t.Fatalf("unexpected raw inbound: %+v", inbound)
		}
	}
	now := time.Now().UTC()
	traffic := func(up, down int) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"flow_id":"flow-1","inbound":{"tag":%q},"traffic":{"bytes_up":%d,"bytes_down":%d}}`, network.PortForwardTag(id), up, down))
	}
	sample := zeroevent.Envelope{NodeID: uint64(node.ID), SourceID: "node", CoreInstanceID: "core-1", ID: "update-1", Type: "flow.updated", OccurredAt: now, ReceivedAt: now, Payload: traffic(30, 52)}
	finishes := zeroEventEnvelope{SourceID: "node", CoreInstanceID: sample.CoreInstanceID, EventID: "finish", EventType: "flow.completed", Payload: traffic(80, 53), OccurredAtUnixMillis: now.UnixMilli()}
	if err := f.h.projectZeroNodeEvents(t.Context(), []zeroevent.Envelope{sample}); err != nil {
		t.Fatal(err)
	}
	// On another node this tag must not add to this listener's usage.
	for _, reportNode := range []uint{landing.NodeID, node.ID, node.ID} {
		state := &zeroEventRequestState{node: network.EventNode{ID: reportNode}, event: finishes}
		w := httptest.NewRecorder()
		f.h.ZeroEventHandler(w, withZeroEventState(httptest.NewRequest(http.MethodPost, "/api/zero/events", nil), state))
		if w.Code != http.StatusOK {
			t.Fatalf("anonymous flow receipt: %d %s", w.Code, w.Body)
		}
	}
	w = manage(http.MethodGet, base+"?period=all", f.admin, "")
	var list struct {
		Data []struct {
			ID       uint
			Observed bool
			Pending  bool
			Up       *int64 `json:"bytes_up"`
			Down     *int64 `json:"bytes_down"`
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); w.Code != http.StatusOK || err != nil || len(list.Data) != 3 {
		t.Fatalf("usage: %d %s (%v)", w.Code, w.Body, err)
	}
	row := list.Data[2]
	if row.ID != id || !row.Observed || row.Up == nil || *row.Up != 80 || row.Down == nil || *row.Down != 53 {
		t.Fatalf("usage not deduplicated: %s", w.Body)
	}
	if unmatched := list.Data[1]; unmatched.Observed || unmatched.Up != nil || unmatched.Down != nil {
		t.Fatalf("unsampled listener reported bytes: %s", w.Body)
	}
	_, runtime := receiptFixture(t, f.h)
	finishes.EventID = "queued-completion"
	finishes.Payload = traffic(90, 61)
	if buffered, err := f.h.appendBufferedZeroEvent(t.Context(), network.EventNode{ID: node.ID}, finishes); !buffered || err != nil {
		t.Fatalf("anonymous completion not queued: buffered=%t, error=%v", buffered, err)
	}
	queued, err := runtime.spool.ReadBatch(t.Context(), 10)
	if err != nil || len(queued.Events) != 1 {
		t.Fatalf("spooled completion: %+v, error=%v", queued.Events, err)
	}
	samples, forwards, err := zeroFlowSamplesAndForwards(queued.Events, true)
	if err != nil || len(samples) != 0 || len(forwards) != 1 || forwards[0].BytesUp != 90 || forwards[0].BytesDown != 61 {
		t.Fatalf("completion sample charged as a subscription or discarded: samples=%v forwards=%v error=%v", samples, forwards, err)
	}
	path := fmt.Sprintf("%s/%d", base, id)
	if w := manage(http.MethodPatch, path, f.admin, `{"listen_address":"0.0.0.0","port":32202,"target_address":"new-landing.example.test","target_port":7443}`); w.Code != http.StatusBadRequest {
		t.Fatalf("editing into an occupied listener port: %d %s", w.Code, w.Body)
	}
	if w := manage(http.MethodPatch, path, f.admin, `{"listen_address":"0.0.0.0","port":32201,"target_address":"127.0.0.1","target_port":32201}`); w.Code != http.StatusBadRequest {
		t.Fatalf("editing into a self-loop: %d %s", w.Code, w.Body)
	}
	if err := f.h.db.Delete(&model.NodeConfigPublish{}, "node_id = ?", node.ID).Error; err != nil {
		t.Fatal(err)
	}
	if w := manage(http.MethodPatch, path, f.admin, `{"listen_address":"0.0.0.0","port":32201,"target_address":"new-landing.example.test","target_port":7443}`); w.Code != http.StatusOK {
		t.Fatalf("edit destination on the existing listener port: %d %s", w.Code, w.Body)
	}
	payload, _, err = f.h.compileNodeRuntimeConfig(node, "connector-test", "0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(payload, &config); err != nil || len(config.Inbounds) != 3 || config.Inbounds[0].Tag != network.PortForwardTag(id) ||
		config.Inbounds[0].Protocol.Target != "new-landing.example.test" || config.Inbounds[0].Protocol.Port != 7443 {
		t.Fatalf("edited listener not rendered with the original identity: %v %s", err, payload)
	}
	w = manage(http.MethodGet, base+"?period=all", f.admin, "")
	if err := json.Unmarshal(w.Body.Bytes(), &list); w.Code != http.StatusOK || err != nil || len(list.Data) != 3 ||
		list.Data[2].ID != id || !list.Data[2].Pending || list.Data[2].Up == nil || *list.Data[2].Up != 80 || list.Data[2].Down == nil || *list.Data[2].Down != 53 {
		t.Fatalf("editing did not queue publication while retaining traffic totals: %d %s (%v)", w.Code, w.Body, err)
	}
	if w := manage(http.MethodPut, path, f.admin, `{"enabled":false}`); w.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
	payload, _, err = f.h.compileNodeRuntimeConfig(node, "connector-test", "0.1.0")
	if err != nil || strings.Contains(string(payload), network.PortForwardTag(id)) {
		t.Fatalf("disabled listener still rendered: %v %s", err, payload)
	}
}
