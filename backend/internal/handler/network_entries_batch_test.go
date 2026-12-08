package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestNetworkEntryBatchCreatesIXListenersAndRollsBackInvalidRows(t *testing.T) {
	f, ix, landing := networkEntryFixture(t)
	call := func(token string, secondEndpoint uint) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"node_id":%d,"address":"front.example.test","listen_address":"10.1.0.2","ports":[{"endpoint_id":%d,"port":30001,"public_port":20001,"network":"tcp"},{"endpoint_id":%d,"port":30002,"public_port":20002,"network":"tcp_udp"}]}`, ix.ID, landing.ID, secondEndpoint)
		w := httptest.NewRecorder()
		f.h.NetworkEntryBatchCreateHandler(w, announcementRequest(http.MethodPost, "/api/v1/admin/network-entries/batch", token, body))
		return w
	}
	if w := call(f.token, landing.ID); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin status=%d: %s", w.Code, w.Body)
	}
	if w := call(f.admin, landing.ID+100); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "第 2 行") {
		t.Fatalf("invalid batch status=%d: %s", w.Code, w.Body)
	}
	var entries, publications int64
	if err := f.h.db.Model(&model.ProtocolEndpoint{}).Where("service_kind = ? AND node_id = ?", "forward", ix.ID).Count(&entries).Error; err != nil || entries != 0 {
		t.Fatalf("partial entries after rollback: %d, error=%v", entries, err)
	}
	if err := f.h.db.Model(&model.NodeConfigPublish{}).Where("node_id = ?", ix.ID).Count(&publications).Error; err != nil || publications != 0 {
		t.Fatalf("partial publications after rollback: %d, error=%v", publications, err)
	}
	w := call(f.admin, landing.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("valid batch status=%d: %s", w.Code, w.Body)
	}
	var response struct{ Data []networkEntryView }
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || len(response.Data) != 2 {
		t.Fatalf("batch entries=%+v, error=%v", response.Data, err)
	}
	for index, entry := range response.Data {
		if entry.NodeID != ix.ID || entry.EndpointID != landing.ID || entry.Address != "front.example.test" ||
			entry.ListenAddress != "10.1.0.2" || entry.Port != 30001+index || entry.PublicPort != 20001+index || !entry.Pending {
			t.Fatalf("unexpected saved entry: %+v", entry)
		}
	}
	if err := f.h.db.Model(&model.NodeConfigPublish{}).Where("node_id = ?", ix.ID).Count(&publications).Error; err != nil || publications != 1 {
		t.Fatalf("IX publication intents=%d, error=%v", publications, err)
	}
	payload, _, err := f.h.compileNodeRuntimeConfig(ix, "connector-fixture", "0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Inbounds []struct {
			Listen struct {
				Address string
				Port    int
			}
			UDP      struct{ Enabled bool }
			Protocol struct {
				Type   string
				Target string
				Port   int
			}
		}
	}
	if err := json.Unmarshal(payload, &config); err != nil || len(config.Inbounds) != 2 {
		t.Fatalf("IX inbounds=%+v, error=%v", config.Inbounds, err)
	}
	for index, inbound := range config.Inbounds {
		if inbound.Listen.Address != "10.1.0.2" || inbound.Listen.Port != 30001+index ||
			inbound.UDP.Enabled != (index == 1) || inbound.Protocol.Type != "direct" ||
			inbound.Protocol.Target != landing.Address || inbound.Protocol.Port != landing.PublicPort {
			t.Fatalf("unexpected IX inbound: %+v", inbound)
		}
	}
}
