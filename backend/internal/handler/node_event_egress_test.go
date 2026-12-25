package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestEventProbeRequiresAuthAndSkipsAllProjectors(t *testing.T) {
	h := &handlers{}
	h.zeroEventAuthCache.Store(uint(7), zeroEventCredentialCacheEntry{node: network.EventNode{ID: 7}, secret: "test", expiresAt: time.Now().Add(time.Minute)})
	for _, tc := range []struct {
		kind, key string
		code      int
	}{{"engine.started", "", 401}, {"flow.completed", "test", 400}, {"engine.started", "test", 204}} {
		r := httptest.NewRequest("POST", "/api/zero/events", strings.NewReader(fmt.Sprintf(`{"schema_id":"zero.event.v2","event_id":"probe","event_type":%q,"source_id":"node-7"}`, tc.kind)))
		r.Header.Set(zeroadapter.EventProbeHeader, "1")
		if tc.key != "" {
			r.Header.Set("Authorization", "Bearer "+tc.key)
		}
		w := httptest.NewRecorder()
		h.ZeroEventFairUseTelemetryHandler(w, r)
		if w.Code != tc.code {
			t.Fatal(w.Code, w.Body)
		}
	}
}

func TestEventEgressAuthorizationAndDisconnect(t *testing.T) {
	h, f, node := setupIssue83RouteFixture(t)
	user := model.User{AccountName: "User87", Email: "user87@example.invalid", Password: "hashed", Status: "active"}
	if err := h.db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	token, _, err := h.issueToken(authClaims{UserID: user.ID, Email: user.Email})
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range []http.HandlerFunc{h.NodeRoutePolicyHandler, h.NodeManagementConnectionTestHandler, h.NodeRoutePolicyPreviewHandler} {
		w := httptest.NewRecorder()
		fn(w, httptest.NewRequest("PUT", "/api/v1/nodes/1/route-policy", nil))
		if w.Code != 401 && w.Code != 403 {
			t.Fatal(w.Code)
		}
		req := httptest.NewRequest("PUT", "/api/v1/nodes/1/route-policy", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w = httptest.NewRecorder()
		fn(w, req)
		if w.Code != 403 {
			t.Fatalf("non-admin status %d", w.Code)
		}
	}
	r := httptest.NewRequest("PUT", fmt.Sprintf("/api/v1/nodes/%d/route-policy", node.ID), strings.NewReader(`{"event_egress":{"mode":"fixed_proxy","pool_id":39}}`))
	r.Header.Set("Authorization", "Bearer "+f.token)
	w := httptest.NewRecorder()
	h.NodeRoutePolicyHandler(w, r)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "未绑定") {
		t.Fatal(w.Code, w.Body)
	}
	now := time.Now().UTC()
	hub := h.controlLinkHub()
	hub.eventSamples = map[uint]time.Time{node.ID: now}
	d := hub.eventDelivery(t.Context(), node.ID)
	if d.Count != nil || d.SampledAt == nil || !now.Equal(*d.SampledAt) || !d.Unknown {
		t.Fatal(d)
	}
}

// Run an actual kernel against an isolated admin fixture and native reverse link.
// No deployment worker or production credential is involved.
func TestNativeEventEgressManagement(t *testing.T) {
	binary := os.Getenv("ZERO_NATIVE_TEST_BINARY")
	if binary == "" {
		t.Skip("requires an explicitly supplied local Zero binary")
	}
	f := newOrderFixture(t)
	h := f.h
	key := "test-event-only-credential"
	encrypted, err := h.credentialCipher.Encrypt(key)
	if err != nil {
		t.Fatal(err)
	}
	node := model.Node{Name: "edge", Region: "test", Address: "127.0.0.1", Config: `{"control_link":{"connect_timeout_ms":13500},"custom":"retained"}`, NodeCredential: encrypted, IsEnabled: true, LifecycleStatus: "active"}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	var accepted atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/zero/control/ws", h.ZeroControlLinkWSHandler)
	mux.HandleFunc("/api/zero/events", func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		h.ZeroEventFairUseTelemetryHandler(rec, r)
		if rec.Code == 204 {
			accepted.Add(1)
		}
		w.WriteHeader(rec.Code)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	if err := h.db.Create(&model.Installation{ID: 1, SiteURL: server.URL}).Error; err != nil {
		t.Fatal(err)
	}
	raw := `{"target":"edge","outbounds":[{"tag":"edge","protocol":{"type":"socks5","server":"127.0.0.1","port":33277,"username":"example","password":"pool-secret"}}]}`
	enc, err := h.credentialCipher.Encrypt(raw)
	if err != nil {
		t.Fatal(err)
	}
	pool := model.NodeProxyPool{Name: "bound", Config: enc, Revision: 1}
	if err := h.db.Omit("NodeID").Create(&pool).Error; err != nil {
		t.Fatal(err)
	}
	binding := model.NodeProxyPoolBinding{ProxyPoolID: pool.ID, NodeID: node.ID}
	if err := h.db.Create(&binding).Error; err != nil {
		t.Fatal(err)
	}
	doc, _, err := (zeroadapter.RuntimeConfigurationRenderer{Cipher: h.credentialCipher}).Render(zeroadapter.RuntimeConfigurationRenderRequest{NodeID: node.ID, APIKey: key, Now: time.Now(), ControlLink: true, Snapshot: network.RuntimeConfigurationSnapshot{SiteURL: server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	json.Unmarshal(doc, &c)
	api := c["api"].(map[string]any)
	delete(api, "outbox_path")
	sink := api["event_sinks"].([]any)[0].(map[string]any)
	sink["headers"].(map[string]any)["x-zboard-event-probe"] = "1"
	sink["events"] = []string{"engine.started"}
	doc, _ = json.Marshal(c)
	dir, err := os.MkdirTemp("/tmp", "zb87-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(dir+"/runtime", doc, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "run", "--control-socket", dir+"/socket", dir+"/runtime")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	hub := h.controlLinkHub()
	for i := 0; i < 150 && (hub.Get(node.ID) == nil || accepted.Load() == 0); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if hub.Get(node.ID) == nil || accepted.Load() != 1 {
		t.Fatalf("reverse=%t authenticated probe posts=%d", hub.Get(node.ID) != nil, accepted.Load())
	}
	delivery := hub.eventDelivery(t.Context(), node.ID)
	// Receiving the POST precedes the dispatcher's ACK observation.
	for n := 0; n < 60 && (delivery.LastSuccess == nil || delivery.Count == nil || *delivery.Count != 0); n++ {
		time.Sleep(100 * time.Millisecond)
		delivery = hub.eventDelivery(t.Context(), node.ID)
	}
	if delivery.Unknown || delivery.Count == nil || *delivery.Count != 0 || delivery.ActualEgress != "direct" || delivery.LastSuccess == nil {
		t.Fatalf("delivery: %+v", delivery)
	}
	request := func(body string, preview bool, want int) string {
		t.Helper()
		method, path, fn := "PUT", fmt.Sprintf("/api/v1/nodes/%d/route-policy", node.ID), h.NodeRoutePolicyHandler
		if preview {
			method = "POST"
			path += "/preview"
			fn = h.NodeRoutePolicyPreviewHandler
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+f.token)
		rec := httptest.NewRecorder()
		fn(rec, req)
		result := rec.Body.String()
		if strings.Contains(result, key) || strings.Contains(result, "pool-secret") || strings.Contains(result, "Bearer ") {
			t.Fatal("credential leak")
		}
		if rec.Code != want {
			t.Fatalf("status %d: %s", rec.Code, result)
		}
		return result
	}
	fixed := fmt.Sprintf(`{"event_egress":{"mode":"fixed_proxy","pool_id":%d}}`, pool.ID)
	if body := request(fixed, true, 200); !strings.Contains(body, `"valid":true`) || !strings.Contains(body, "/edge") {
		t.Fatal(body)
	}
	request(fixed, false, 200)
	read := func() string {
		t.Helper()
		snap, err := h.services.RuntimeConfigurationSource().Load(t.Context(), node.ID, time.Now(), h.runtimeCredentialProtocols())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(snap.NodeConfig, "retained") || !strings.Contains(snap.NodeConfig, "13500") {
			t.Fatal("unrelated config overwritten")
		}
		payload, _, err := (zeroadapter.RuntimeConfigurationRenderer{Cipher: h.credentialCipher}).Render(zeroadapter.RuntimeConfigurationRenderRequest{NodeID: node.ID, APIKey: key, ControlLink: true, Now: time.Now(), Snapshot: snap})
		if err != nil {
			return "invalid"
		}
		return zeroadapter.EventTarget(payload)
	}
	if read() != fmt.Sprintf("pool-%d/edge", pool.ID) {
		t.Fatal("missing event-only pool")
	}
	if err := h.db.Where("node_id=?", node.ID).Delete(&model.NodeProxyPoolBinding{}).Error; err != nil {
		t.Fatal(err)
	}
	if read() != "invalid" {
		t.Fatal("unbound pool did not block rendering")
	}
	request(fixed, false, 400)
	if err := h.db.Create(&binding).Error; err != nil {
		t.Fatal(err)
	}
	if read() != fmt.Sprintf("pool-%d/edge", pool.ID) {
		t.Fatal("binding did not recover")
	}
	request(`{"event_egress":{"mode":"direct"}}`, false, 200)
	if read() != "" {
		t.Fatal("rollback failed")
	}
}
