package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/zerodenet/zboard/backend/internal/capabilities/observability"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestZeroContractAlignmentControlLinkAnnouncementTraceRouteFlowsAndPolicy(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token
	if err := h.db.Create(&model.Installation{ID: 1, SiteURL: "https://panel.example.com"}).Error; err != nil {
		t.Fatal(err)
	}

	rawKey := "zero-v2-contract-alignment-secret"
	encryptedKey, err := h.credentialCipher.Encrypt(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	node := model.Node{
		Name:                 "gw-zero-trust-01",
		Region:               "SG",
		Address:              "198.51.100.77",
		Config:               "{}",
		IsEnabled:            true,
		NodeCredential:       encryptedKey,
		NodeCredentialPrefix: "zero-v2-cont",
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	h.invalidateZeroEventCredential(node.ID)

	server := httptest.NewServer(http.HandlerFunc(h.ZeroControlLinkWSHandler))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/zero/control/ws"

	headers := http.Header{
		"Authorization":    {"Bearer " + rawKey},
		"X-Zero-Source-Id": {fmt.Sprintf("node-%d", node.ID)},
		"X-Zero-Api-Id":    {"zero.api.v2"},
	}
	kernelConn, resp, err := websocket.DefaultDialer.Dial(wsURL, headers)
	if err != nil {
		t.Fatalf("dial control link failed: resp=%+v err=%v", resp, err)
	}
	defer kernelConn.Close()

	// 1. Kernel immediately pushes proactive `id: null` Health frame (announce_health_on_connect: true).
	announceFrame := map[string]any{
		"api_id":  "zero.api.v2",
		"version": "0.2.0-dev",
		"id":      nil,
		"ok":      true,
		"result": map[string]any{
			"health": map[string]any{
				"core_instance_id": "core-announce-1",
				"engine_build_id":  "0.2.0-dev+2c223ebb3",
				"healthy":          true,
				"control_link": map[string]any{
					"phase":                   "connected",
					"connected_url":           wsURL,
					"active_scheme":           "ws",
					"connect_attempts":        2,
					"successful_connects":     1,
					"disconnects":             1,
					"consecutive_failures":    0,
					"active_subscription":     []string{"config.changed", "flow.completed"},
					"connected_since_unix_ms": time.Now().UTC().UnixMilli(),
					"last_error":              "",
					"next_backoff_ms":         500,
				},
			},
		},
	}
	if err := kernelConn.WriteJSON(announceFrame); err != nil {
		t.Fatalf("write proactive health frame: %v", err)
	}

	// 2. Kernel pushes an auto_subscribe_events flow frame with source.mac and source.process_uid.
	pushedEvent := map[string]any{
		"type": "event",
		"event": map[string]any{
			"schema_id":           "zero.event.v2",
			"event_id":            "evt-flow-1",
			"event_type":          "flow.completed",
			"occurred_at_unix_ms": time.Now().UTC().UnixMilli(),
			"source_id":           fmt.Sprintf("node-%d", node.ID),
			"payload": map[string]any{
				"record": map[string]any{
					"flow_id":     "flow-lan-1",
					"state":       "closed",
					"inbound_tag": "lan-in",
					"source": map[string]any{
						"ip":           "192.168.10.21",
						"port":         50001,
						"mac":          "AA-BB-CC-DD-EE-01",
						"process_name": "curl",
						"process_uid":  1000,
					},
					"traffic": map[string]any{"bytes_up": 512, "bytes_down": 2048},
				},
			},
		},
	}
	if err := kernelConn.WriteJSON(pushedEvent); err != nil {
		t.Fatalf("write auto-subscribed flow event: %v", err)
	}

	// Wait briefly for the read loop to process the two pushed frames.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := h.controlLinkHub().Status(node.ID)
		if st.HealthAnnounced && st.ControlLink != nil && st.CoreInstanceID == "core-announce-1" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Verify NodeDetail returns HealthSnapshot.control_link telemetry without polling!
	detailReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d", node.ID), nil)
	detailReq.Header.Set("Authorization", "Bearer "+token)
	detailRec := httptest.NewRecorder()
	h.NodeDetailHandler(detailRec, detailReq)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("node detail status=%d body=%s", detailRec.Code, detailRec.Body.String())
	}
	var detailEnvelope struct {
		Data struct {
			ControlLinkOnline          bool   `json:"control_link_online"`
			ControlLinkPhase           string `json:"control_link_phase"`
			ControlLinkCoreInstanceID  string `json:"control_link_core_instance_id"`
			ControlLinkVersion         string `json:"control_link_version"`
			ControlLinkHealthAnnounced bool   `json:"control_link_health_announced"`
			ControlLink                *struct {
				Phase              string `json:"phase"`
				ActiveScheme       string `json:"active_scheme"`
				ConnectAttempts    uint64 `json:"connect_attempts"`
				SuccessfulConnects uint64 `json:"successful_connects"`
				Disconnects        uint64 `json:"disconnects"`
				NextBackoffMS      uint64 `json:"next_backoff_ms"`
			} `json:"control_link"`
		} `json:"data"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detailEnvelope); err != nil {
		t.Fatal(err)
	}
	if !detailEnvelope.Data.ControlLinkOnline || !detailEnvelope.Data.ControlLinkHealthAnnounced ||
		detailEnvelope.Data.ControlLinkCoreInstanceID != "core-announce-1" ||
		detailEnvelope.Data.ControlLink == nil || detailEnvelope.Data.ControlLink.Phase != "connected" ||
		detailEnvelope.Data.ControlLink.ConnectAttempts != 2 || detailEnvelope.Data.ControlLink.NextBackoffMS != 500 {
		t.Fatalf("unexpected node detail control_link telemetry: %+v", detailEnvelope.Data)
	}

	// Start kernel request responder for trace_route & active_flows/recent_flows.
	var lastTraceParams map[string]any
	kernelDone := make(chan struct{})
	go func() {
		defer close(kernelDone)
		for {
			_, raw, err := kernelConn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID      any                        `json:"id"`
				Type    string                     `json:"type"`
				Method  string                     `json:"method"`
				Params  map[string]any             `json:"params"`
				Request map[string]json.RawMessage `json:"request"`
			}
			if json.Unmarshal(raw, &req) != nil {
				return
			}
			reply := map[string]any{"api_id": "zero.api.v2", "version": "0.2.0-dev", "id": req.ID, "ok": true}
			if req.Type == "command" && req.Method == "diagnostics.trace_route" {
				lastTraceParams = req.Params
				reply["result"] = map[string]any{
					"route_mode":         "rule",
					"action":             "reject",
					"matched_rule_index": 0,
					"bypassed":           false,
				}
			} else if req.Type == "query" && req.Request["active_flows"] != nil {
				reply["result"] = map[string]any{
					"active_flows": []map[string]any{{
						"record": map[string]any{
							"flow_id":     "flow-lan-2",
							"throughput":  map[string]any{"upload_bps": 1200, "download_bps": 2400, "sampled_at_unix_ms": 13500},
							"state":       "active",
							"inbound_tag": "lan-in",
							"source": map[string]any{
								"ip":           "192.168.10.21",
								"port":         50002,
								"mac":          "aa:bb:cc:dd:ee:01",
								"process_name": "firefox",
								"process_uid":  1001,
							},
							"destination": map[string]any{"domain": "example.com", "port": 443},
							"traffic":     map[string]any{"bytes_up": 1000, "bytes_down": 4000},
						},
					}},
				}
			} else if req.Request["stats"] != nil {
				reply["result"] = map[string]any{"stats": map[string]any{"active_sessions": 101, "upload_bps": 0, "download_bps": 2400}}
			} else if req.Request["health"] != nil {
				reply["result"] = map[string]any{"health": map[string]any{"core_instance_id": "core-announce-1", "inbound_listeners": []any{map[string]any{"state": "ready"}, map[string]any{"state": "missing"}}}}
			} else if req.Request["principal_flows"] != nil {
				reply["result"] = map[string]any{"principal_flows": map[string]any{"core_instance_id": "core-announce-1", "session_registry_revision": 2, "principals": []any{map[string]any{"principal_key": "private-token", "active_flows": 101}}}}
			} else if req.Type == "query" && req.Request["recent_flows"] != nil {
				reply["result"] = map[string]any{"recent_flows": []map[string]any{}}
			}
			if err := kernelConn.WriteJSON(reply); err != nil {
				return
			}
		}
	}()

	// 3. Test POST /api/v1/nodes/{id}/diagnostics/trace-route with full optional params.
	traceBody := `{
		"host": "payments.prod.internal",
		"port": 443,
		"network": "tcp",
		"sni": "payments.prod.internal",
		"source_ip": "192.168.10.21",
		"source_port": 50002,
		"source_mac": "AA-BB-CC-DD-EE-01",
		"app_protocol": "tls",
		"process_name": "curl",
		"process_path": "/usr/bin/curl",
		"process_uid": 1000,
		"user": "alice",
		"principal": "spiffe://prod.internal/ns/payments/sa/web",
		"resolved_ips": ["10.0.0.8"]
	}`
	traceReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics/trace-route", node.ID), bytes.NewBufferString(traceBody))
	traceReq.Header.Set("Authorization", "Bearer "+token)
	traceRec := httptest.NewRecorder()
	h.NodeTraceRouteHandler(traceRec, traceReq)
	if traceRec.Code != http.StatusOK {
		t.Fatalf("trace_route status=%d body=%s", traceRec.Code, traceRec.Body.String())
	}
	if lastTraceParams["source_mac"] != "aa:bb:cc:dd:ee:01" || lastTraceParams["principal"] != "spiffe://prod.internal/ns/payments/sa/web" {
		t.Fatalf("unexpected forwarded trace_route params: %#v", lastTraceParams)
	}
	if !strings.Contains(traceRec.Body.String(), `"route_mode":"rule"`) {
		t.Fatalf("expected route_mode in trace_route response: %s", traceRec.Body.String())
	}

	// 4. Test PUT /api/v1/nodes/{id}/route-policy with source_mac, principal, asn, and dns.dispatch guard.
	badPolicyReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/nodes/%d/route-policy", node.ID), bytes.NewBufferString(`{
		"route_policy": {
			"rules": [],
			"dns_dispatch": [{"condition": {"type": "source_mac", "values": ["aa:bb:cc:dd:ee:01"]}, "server": "local"}]
		}
	}`))
	badPolicyReq.Header.Set("Authorization", "Bearer "+token)
	badPolicyRec := httptest.NewRecorder()
	h.NodeRoutePolicyHandler(badPolicyRec, badPolicyReq)
	if badPolicyRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for forbidden dns.dispatch condition, got %d body=%s", badPolicyRec.Code, badPolicyRec.Body.String())
	}

	goodPolicyBody := `{
		"control_link": {"connect_timeout_ms": 15000, "announce_health_on_connect": true, "auto_subscribe_events": ["config.changed", "flow.completed"]},
		"route_policy": {
			"asn_database": "/var/lib/zerodenet/asn.mmdb",
			"rules": [
				{"name": "block-mac", "condition": {"type": "source_mac", "values": ["AA-BB-CC-DD-EE-01"]}, "action": {"type": "reject"}},
				{"name": "spiffe-payments", "condition": {"type": "principal", "values": ["spiffe://prod.internal/ns/payments/*"]}, "action": {"type": "direct"}}
			],
			"dns_servers":{"corp":{"type":"udp","host":"192.0.2.53"}},"dns_default_server":"corp",
			"dns_dispatch": [
				{"condition": {"type": "domain_exact", "values": ["internal.corp"]}, "server": "corp"}
			]
		}
	}`
	goodPolicyReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/nodes/%d/route-policy", node.ID), bytes.NewBufferString(goodPolicyBody))
	goodPolicyReq.Header.Set("Authorization", "Bearer "+token)
	goodPolicyRec := httptest.NewRecorder()
	h.NodeRoutePolicyHandler(goodPolicyRec, goodPolicyReq)
	if goodPolicyRec.Code != http.StatusOK {
		t.Fatalf("save route policy status=%d body=%s", goodPolicyRec.Code, goodPolicyRec.Body.String())
	}

	// 5. Test GET /api/v1/nodes/{id}/flows returns MAC/UID and aggregated LAN device with matching policy_actions.
	flowsReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d/flows", node.ID), nil)
	flowsReq.Header.Set("Authorization", "Bearer "+token)
	flowsRec := httptest.NewRecorder()
	h.NodeFlowsHandler(flowsRec, flowsReq)
	if flowsRec.Code != http.StatusOK {
		t.Fatalf("node flows status=%d body=%s", flowsRec.Code, flowsRec.Body.String())
	}
	var observed struct {
		Data nodeFlowsResponse `json:"data"`
	}
	if err := json.Unmarshal(flowsRec.Body.Bytes(), &observed); err != nil {
		t.Fatal(err)
	}
	d := observed.Data
	if d.Partial || !d.ControlOnline || d.Stats == nil || d.Stats.Active == nil || *d.Stats.Active != 101 || d.Stats.Upload == nil || *d.Stats.Upload != 0 || d.Listeners == nil || d.Listeners.Ready != 1 || d.Listeners.Total != 2 || d.Unresolved != 101 || strings.Contains(flowsRec.Body.String(), "private-token") {
		t.Fatalf("bad flow summary: %+v", d)
	}
	if len(d.ActiveFlows) != 1 || d.ActiveFlows[0].Throughput == nil || *d.ActiveFlows[0].Throughput.Upload != 1200 || *d.ActiveFlows[0].Throughput.Download != 2400 {
		t.Fatal("detail rates lost")
	}
	var flowsEnv struct {
		Data struct {
			Source      string `json:"source"`
			ActiveFlows []struct {
				Source *struct {
					MAC        string  `json:"mac"`
					ProcessUID *uint32 `json:"process_uid"`
				} `json:"source"`
			} `json:"active_flows"`
			Devices []struct {
				MAC             string   `json:"mac"`
				ActiveFlowCount int      `json:"active_flow_count"`
				TotalBytes      int64    `json:"total_bytes"`
				ProcessUIDs     []uint32 `json:"process_uids"`
				PolicyActions   []string `json:"policy_actions"`
			} `json:"devices"`
		} `json:"data"`
	}
	if err := json.Unmarshal(flowsRec.Body.Bytes(), &flowsEnv); err != nil {
		t.Fatal(err)
	}
	if flowsEnv.Data.Source != "control_link" || len(flowsEnv.Data.ActiveFlows) != 1 || flowsEnv.Data.ActiveFlows[0].Source == nil ||
		flowsEnv.Data.ActiveFlows[0].Source.MAC != "aa:bb:cc:dd:ee:01" || flowsEnv.Data.ActiveFlows[0].Source.ProcessUID == nil || *flowsEnv.Data.ActiveFlows[0].Source.ProcessUID != 1001 {
		t.Fatalf("unexpected flows snapshot: %+v", flowsEnv.Data)
	}
	if len(flowsEnv.Data.Devices) != 1 || flowsEnv.Data.Devices[0].MAC != "aa:bb:cc:dd:ee:01" ||
		flowsEnv.Data.Devices[0].TotalBytes != 5000 || len(flowsEnv.Data.Devices[0].PolicyActions) != 1 || flowsEnv.Data.Devices[0].PolicyActions[0] != "reject" {
		t.Fatalf("unexpected LAN device aggregation: %+v", flowsEnv.Data.Devices)
	}

	_ = kernelConn.Close()
	<-kernelDone
}

func TestValidateProtocolEndpointMTLSAndSubscriptionZeroDNSDispatch(t *testing.T) {
	validServer := `{"type":"vless","users":[],"tls":{"cert_path":"/etc/zero/c.pem","key_path":"/etc/zero/k.pem","client_ca_paths":["/etc/zero/ca.pem"],"client_crl_paths":["/etc/zero/crl.pem"],"require_client_cert":true,"allowed_spiffe_trust_domains":["prod.internal"],"allowed_client_sans":["spiffe://prod.internal/ns/pay/sa/gw"],"reload_interval_secs":30}}`
	if err := validateNodeProtocolConfigs("vless", validServer, `{"type":"vless"}`); err != nil {
		t.Fatalf("expected valid inbound mTLS/CRL config to pass, got %v", err)
	}

	invalidServer := `{"type":"vless","users":[],"tls":{"cert_path":"/etc/zero/c.pem","key_path":"/etc/zero/k.pem","client_crl_paths":["/etc/zero/crl.pem"],"require_client_cert":true}}`
	if err := validateNodeProtocolConfigs("vless", invalidServer, `{"type":"vless"}`); err == nil {
		t.Fatal("expected inbound mTLS/CRL without client_ca_paths to fail")
	}

	baseDoc := func(dispatchCond map[string]any) map[string]any {
		return map[string]any{
			"outbounds":       []any{map[string]any{"tag": "direct", "protocol": map[string]any{"type": "direct"}}},
			"outbound_groups": []any{},
			"route": map[string]any{
				"rule_sets": []any{
					map[string]any{"tag": "cn-domains", "behavior": "domain"},
					map[string]any{"tag": "cn-cidr", "behavior": "ipcidr"},
				},
				"rules": []any{
					map[string]any{"condition": map[string]any{"type": "domain_exact", "values": []any{"api.example.com"}}, "action": map[string]any{"type": "direct"}},
				},
				"final": map[string]any{"type": "direct"},
			},
			"dns": map[string]any{
				"dispatch": []any{
					map[string]any{"condition": dispatchCond, "server": "default"},
				},
			},
		}
	}

	if err := validateGeneratedZeroDocument(baseDoc(map[string]any{"type": "domain_exact", "values": []any{"a.example.com"}})); err != nil {
		t.Fatalf("expected domain_exact in dns.dispatch to pass, got %v", err)
	}
	if err := validateGeneratedZeroDocument(baseDoc(map[string]any{"type": "rule_set", "tag": "cn-domains"})); err != nil {
		t.Fatalf("expected non-CIDR rule_set in dns.dispatch to pass, got %v", err)
	}
	if err := validateGeneratedZeroDocument(baseDoc(map[string]any{"type": "rule_set", "tag": "cn-cidr"})); err == nil {
		t.Fatal("expected pure-CIDR rule_set in dns.dispatch to be rejected")
	}
	if err := validateGeneratedZeroDocument(baseDoc(map[string]any{"type": "source_mac", "values": []any{"aa:bb:cc:dd:ee:ff"}})); err == nil {
		t.Fatal("expected source_mac in dns.dispatch to be rejected")
	}
}

func TestControlLinkSSHFreeKernelStateDetectionDeviceLoadAndDashboard(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token

	rawKey := "zero-ssh-free-control-link-secret"
	encryptedKey, err := h.credentialCipher.Encrypt(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	// Node has ZERO SSH fields configured (no ssh_host, ssh_user, ssh_pwd, ssh_verified_at).
	node := model.Node{
		Name:                 "shanghai-zero-ssh-free",
		Region:               "CN-SH",
		Address:              "198.51.100.88",
		Config:               "{}",
		IsEnabled:            true,
		LifecycleStatus:      "active",
		NodeCredential:       encryptedKey,
		NodeCredentialPrefix: "zero-ssh-fre",
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	h.invalidateZeroEventCredential(node.ID)

	server := httptest.NewServer(http.HandlerFunc(h.ZeroControlLinkWSHandler))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/zero/control/ws"

	headers := http.Header{
		"Authorization":    {"Bearer " + rawKey},
		"X-Zero-Source-Id": {fmt.Sprintf("node-%d", node.ID)},
		"X-Zero-Api-Id":    {"zero.api.v2"},
		"X-Zero-Version":   {"0.0.3"},
	}
	kernelConn, resp, err := websocket.DefaultDialer.Dial(wsURL, headers)
	if err != nil {
		t.Fatalf("dial control link: %v (status=%v)", err, resp)
	}
	defer kernelConn.Close()

	// Mock Zero kernel replying to health + config.validate (accepting stats.device_load_sampled & extended control link).
	kernelDone := make(chan struct{})
	go func() {
		defer close(kernelDone)
		for {
			_, raw, err := kernelConn.ReadMessage()
			if err != nil {
				return
			}
			var req map[string]any
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			id := uint64(req["id"].(float64))
			switch req["type"] {
			case "query":
				q, _ := req["request"].(map[string]any)
				if _, ok := q["health"]; ok {
					_ = kernelConn.WriteJSON(map[string]any{
						"api_id":  "zero.api.v2",
						"version": "0.0.3",
						"id":      id,
						"ok":      true,
						"result": map[string]any{
							"health": map[string]any{
								"core_instance_id": "core-ssh-free-1",
								"engine_build_id":  "0.0.3",
								"healthy":          true,
							},
						},
					})
				}
			case "command":
				if req["method"] == "config.validate" {
					_ = kernelConn.WriteJSON(map[string]any{
						"api_id":  "zero.api.v2",
						"version": "0.0.3",
						"id":      id,
						"ok":      true,
						"result":  map[string]any{"valid": true},
					})
				}
			}
		}
	}()

	// Wait until session is registered in hub and TouchControlLink completes.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if h.controlLinkHub().Status(node.ID).Online {
			var ks model.NodeKernelState
			if err := h.db.Where("node_id = ?", node.ID).First(&ks).Error; err == nil && ks.ServiceStatus == "active" && ks.ControlStatus == "healthy" {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 1. GET /api/v1/nodes/{id} must surface control_link_online, service=active,
	// control=healthy, and version without SSH, while NOT claiming status="healthy"
	// or writing last_healthy_at when no published per-inbound listener evidence exists (#86).
	detailReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d", node.ID), nil)
	detailReq.Header.Set("Authorization", "Bearer "+token)
	detailRec := httptest.NewRecorder()
	h.NodeDetailHandler(detailRec, detailReq)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("node detail status=%d body=%s", detailRec.Code, detailRec.Body.String())
	}
	var detailEnv struct {
		Data struct {
			ControlLinkOnline bool `json:"control_link_online"`
			KernelState       *struct {
				Status           string     `json:"status"`
				InstalledVersion string     `json:"installed_version"`
				ServiceStatus    string     `json:"service_status"`
				ControlStatus    string     `json:"control_status"`
				LastHealthyAt    *time.Time `json:"last_healthy_at"`
			} `json:"kernel_state"`
		} `json:"data"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detailEnv); err != nil {
		t.Fatal(err)
	}
	if !detailEnv.Data.ControlLinkOnline || detailEnv.Data.KernelState == nil ||
		detailEnv.Data.KernelState.Status != "unknown" ||
		detailEnv.Data.KernelState.LastHealthyAt != nil ||
		detailEnv.Data.KernelState.InstalledVersion != "0.0.3" ||
		detailEnv.Data.KernelState.ServiceStatus != "active" ||
		detailEnv.Data.KernelState.ControlStatus != "healthy" {
		t.Fatalf("expected online control_link with unverified status=unknown and nil LastHealthyAt without listener evidence, got %+v (kernel=%+v)", detailEnv.Data, detailEnv.Data.KernelState)
	}

	// 2. POST /api/v1/nodes/{id}/kernel/detect must succeed via reverse control link with ZERO SSH!
	detectReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/kernel/detect", node.ID), nil)
	detectReq.Header.Set("Authorization", "Bearer "+token)
	detectRec := httptest.NewRecorder()
	h.NodeKernelDetectHandler(detectRec, detectReq)
	if detectRec.Code != http.StatusOK {
		t.Fatalf("expected SSH-free kernel detect 200, got %d body=%s", detectRec.Code, detectRec.Body.String())
	}

	// 3. Device load capability must have been discovered via control link config.validate without SSH!
	loadResp, err := h.readDeviceLoad(t.Context(), node, 60, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if !loadResp.Supported {
		t.Fatalf("expected device load capability to be enabled over control link without SSH, got %+v", loadResp)
	}

	// 4. Dashboard infrastructure enrichment must count control_link_online and managed_nodes even when ssh_verified == 0!
	enriched, err := h.services.Dashboard.WithControlLinks(t.Context(), observability.DashboardInfrastructure{
		NodesTotal:  1,
		SSHVerified: 0,
	}, h.controlLinkHub().OnlineNodeIDs())
	if err != nil {
		t.Fatal(err)
	}
	if enriched.ControlLinkOnline != 1 || enriched.ManagedNodes != 1 {
		t.Fatalf("expected ControlLinkOnline=1 ManagedNodes=1, got %+v", enriched)
	}

	// 5. TouchControlLink must NOT clobber a node whose kernel_state is currently "reconciling".
	if err := h.db.Model(&model.NodeKernelState{}).Where("node_id = ?", node.ID).Update("status", "reconciling").Error; err != nil {
		t.Fatal(err)
	}
	if err := h.services.TouchControlLink(t.Context(), node.ID, time.Now().UTC(), "0.0.3"); err != nil {
		t.Fatal(err)
	}
	var afterTouch model.NodeKernelState
	if err := h.db.Where("node_id = ?", node.ID).First(&afterTouch).Error; err != nil {
		t.Fatal(err)
	}
	if afterTouch.Status != "reconciling" {
		t.Fatalf("TouchControlLink must preserve reconciling status, got %q", afterTouch.Status)
	}

	_ = kernelConn.Close()
	<-kernelDone
}
