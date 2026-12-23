package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestZeroControlLinkWSAuthPublishRevokeAndDiagnostics(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token
	ctx := t.Context()

	// Configure a node with an active connector credential and NO SSH credentials
	// so every operation is proven to run purely over the reverse control link.
	rawKey := "zero-reverse-link-test-secret-key"
	encryptedKey, err := h.credentialCipher.Encrypt(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	node := model.Node{
		Name:                 "reverse-link-node",
		Region:               "HK",
		Address:              "198.51.100.10",
		Config:               "{}",
		IsEnabled:            true,
		NodeCredential:       encryptedKey,
		NodeCredentialPrefix: "zero-rev",
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	h.invalidateZeroEventCredential(node.ID)

	endpoint := model.ProtocolEndpoint{
		NodeID:   node.ID,
		Name:     "VLESS 主入口",
		Protocol: "vless",
		Port:     14443,
		IsActive: true,
	}
	if err := h.db.Create(&endpoint).Error; err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(h.ZeroControlLinkWSHandler))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/zero/control/ws"

	// 1. Missing source header -> 400; invalid bearer -> 401.
	if _, resp, err := websocket.DefaultDialer.Dial(wsURL, nil); err == nil || resp == nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 without X-Zero-Source-Id, got resp=%+v err=%v", resp, err)
	}
	badHeaders := http.Header{
		"Authorization":    {"Bearer wrong-key"},
		"X-Zero-Source-Id": {fmt.Sprintf("node-%d", node.ID)},
	}
	if _, resp, err := websocket.DefaultDialer.Dial(wsURL, badHeaders); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong bearer, got resp=%+v err=%v", resp, err)
	}

	// 2. Connect as a simulated Zero v2 kernel over WebSocket.
	headers := http.Header{
		"Authorization":           {"Bearer " + rawKey},
		"X-Zero-Source-Id":        {fmt.Sprintf("node-%d", node.ID)},
		"X-Zero-Api-Id":           {"zero.api.v2"},
		"X-Zero-Version":          {"0.1.0-dev.test"},
		"X-Zero-Core-Instance-Id": {"core-ws-1"},
	}
	kernelConn, resp, err := websocket.DefaultDialer.Dial(wsURL, headers)
	if err != nil {
		t.Fatalf("dial control link failed: resp=%+v err=%v", resp, err)
	}
	defer kernelConn.Close()

	var appliedCount atomic.Int32
	var closedFlows atomic.Int32
	kernelDone := make(chan struct{})
	go func() {
		defer close(kernelDone)
		flowClosed := false
		for {
			_, raw, err := kernelConn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID      any                        `json:"id"`
				Type    string                     `json:"type"`
				Request map[string]json.RawMessage `json:"request"`
				Method  string                     `json:"method"`
			}
			if json.Unmarshal(raw, &req) != nil {
				return
			}
			reply := map[string]any{
				"api_id":  "zero.api.v2",
				"version": "0.1.0-dev.test",
				"id":      req.ID,
				"ok":      true,
			}
			switch req.Type {
			case "query":
				if req.Request["health"] != nil {
					reply["result"] = map[string]any{
						"health": map[string]any{
							"core_instance_id": "core-ws-1",
							"engine_build_id":  "0.1.0-dev.test",
							"healthy":          true,
							"forwarding_ready": true,
							"inbound_listeners": []map[string]any{
								{
									"tag":            "endpoint-1",
									"protocol":       "vless",
									"transport":      "tcp",
									"listen_address": "0.0.0.0",
									"listen_port":    14443,
									"state":          "ready",
									"ready":          true,
								},
							},
						},
					}
				} else if req.Request["capabilities"] != nil {
					reply["result"] = map[string]any{
						"capabilities": map[string]any{
							"api_id":         "zero.api.v2",
							"schema_id":      "zero.event.v2",
							"build_features": []string{"status-api", "connector"},
							"contracts": map[string]any{
								"control_api": map[string]any{"current": 2, "minimum_supported": 2},
							},
							"protocols": []map[string]any{
								{"protocol": "vless", "compiled": true},
								{"protocol": "direct", "compiled": true, "inbound": map[string]any{"udp": map[string]any{"supported": true}}},
							},
						},
					}
				} else if req.Request["config"] != nil {
					reply["result"] = map[string]any{
						"config": map[string]any{
							"rule_count": 1,
							"listeners": []map[string]any{
								{"tag": "endpoint-1", "protocol": "vless", "listen_address": "0.0.0.0", "listen_port": 14443, "udp_enabled": true},
							},
						},
					}
				} else if req.Request["principal_flows"] != nil {
					reply["result"] = map[string]any{
						"principal_flows": map[string]any{
							"core_instance_id":          "core-ws-1",
							"session_registry_revision": 1,
							"principals": []map[string]any{
								{"principal_key": "revoked-principal", "active_flows": 1},
							},
						},
					}
				} else if req.Request["active_flows"] != nil {
					flows := []map[string]any{}
					if !flowClosed {
						flows = append(flows, map[string]any{
							"record": map[string]any{
								"flow_id": "flow-ws-1",
								"state":   "active",
								"auth":    map[string]any{"principal_key": "revoked-principal"},
							},
						})
					}
					reply["result"] = map[string]any{"active_flows": flows}
				}
			case "command":
				switch req.Method {
				case "config.validate":
					reply["result"] = map[string]any{"accepted": true}
				case "config.apply":
					appliedCount.Add(1)
					reply["result"] = map[string]any{"accepted": true}
				case "flows.close":
					flowClosed = true
					closedFlows.Add(1)
					reply["result"] = map[string]any{"accepted": true}
				}
			}
			encoded, _ := json.Marshal(reply)
			if kernelConn.WriteMessage(websocket.TextMessage, encoded) != nil {
				return
			}
		}
	}()

	// Wait for hub registration.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h.controlLinkHub().Get(node.ID) != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	session := h.controlLinkHub().Get(node.ID)
	if session == nil {
		t.Fatal("reverse control link session was not registered")
	}

	// 3. Publish configuration directly over the reverse control link (zero SSH).
	desiredSHA := strings.Repeat("c", 64)
	pubResult, err := publishViaControlLink(ctx, h.controlLinkHub(), session, []byte(`{"inbounds":[{"protocol":{"type":"vless"}}]}`), desiredSHA)
	if err != nil || !pubResult.Committed || appliedCount.Load() != 1 {
		t.Fatalf("publishViaControlLink failed: result=%+v applied=%d err=%v", pubResult, appliedCount.Load(), err)
	}
	if !h.controlLinkHub().MatchesApplied(node.ID, desiredSHA, "core-ws-1") {
		t.Fatal("hub did not record applied config SHA for core-ws-1")
	}

	// 4. Run node diagnostics directly over the reverse control link (zero SSH).
	diagReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics", node.ID), nil)
	diagReq.Header.Set("Authorization", "Bearer "+token)
	diagRec := httptest.NewRecorder()
	h.NodeRuntimeDiagnosticsHandler(diagRec, diagReq)
	if diagRec.Code != http.StatusOK {
		t.Fatalf("diagnostics status=%d body=%s", diagRec.Code, diagRec.Body.String())
	}
	var diagEnvelope struct {
		Data nodeDiagnosticSnapshot `json:"data"`
	}
	if err := json.Unmarshal(diagRec.Body.Bytes(), &diagEnvelope); err != nil {
		t.Fatal(err)
	}
	if diagEnvelope.Data.Source != "control_link" || diagEnvelope.Data.Status != nodeDiagnosticHealthy || diagEnvelope.Data.Checks.SSH != nodeDiagnosticSkipped || diagEnvelope.Data.Checks.Zero != nodeDiagnosticHealthy {
		t.Fatalf("unexpected control_link diagnostics snapshot: %+v", diagEnvelope.Data)
	}
	if len(diagEnvelope.Data.Protocols) != 1 || diagEnvelope.Data.Protocols[0].Status != nodeDiagnosticHealthy {
		t.Fatalf("unexpected protocol diagnostics: %+v", diagEnvelope.Data.Protocols)
	}

	// 5. Drain revoked flows directly over the reverse control link (zero SSH).
	drainRes, err := zeroadapter.DrainRevokedFlowsWithClient(ctx, session.Client(), func(context.Context) error { return nil }, func(_ context.Context, principal string, closeFn func() error) (bool, error) {
		if principal != "revoked-principal" {
			return false, nil
		}
		return true, closeFn()
	})
	if err != nil || drainRes.ConfirmedClosed != 1 || closedFlows.Load() != 1 {
		t.Fatalf("reverse control link flow drain failed: res=%+v closed=%d err=%v", drainRes, closedFlows.Load(), err)
	}

	// 6. Invalidating the node credential disconnects the live control link immediately.
	h.invalidateZeroEventCredential(node.ID)
	select {
	case <-kernelDone:
	case <-time.After(2 * time.Second):
		t.Fatal("control link session was not closed after credential invalidation")
	}
	if h.controlLinkHub().Get(node.ID) != nil {
		t.Fatal("disconnected control link remained registered in hub")
	}
}
