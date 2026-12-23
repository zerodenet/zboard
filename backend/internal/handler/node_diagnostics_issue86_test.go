package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	networkcap "github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func setupIssue86NodeAndWS(
	t *testing.T,
	h *handlers,
	node model.Node,
	healthFn func() (map[string]any, time.Duration),
	configListeners []map[string]any,
) (model.Node, func()) {
	t.Helper()
	rawKey := fmt.Sprintf("zero-issue86-key-%d", time.Now().UnixNano())
	encKey, err := h.credentialCipher.Encrypt(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	node.NodeCredential = encKey
	node.NodeCredentialPrefix = "z86"
	if node.Config == "" {
		node.Config = "{}"
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	h.invalidateZeroEventCredential(node.ID)

	server := httptest.NewServer(http.HandlerFunc(h.ZeroControlLinkWSHandler))
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/zero/control/ws"
	headers := http.Header{
		"Authorization":           {"Bearer " + rawKey},
		"X-Zero-Source-Id":        {fmt.Sprintf("node-%d", node.ID)},
		"X-Zero-Api-Id":           {"zero.api.v2"},
		"X-Zero-Version":          {"0.0.3-dev.202612231338"},
		"X-Zero-Core-Instance-Id": {fmt.Sprintf("core-86-%d", node.ID)},
	}
	kernelConn, resp, err := websocket.DefaultDialer.Dial(wsURL, headers)
	if err != nil {
		server.Close()
		t.Fatalf("dial ws: resp=%+v err=%v", resp, err)
	}

	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		for {
			_, raw, err := kernelConn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID      any                        `json:"id"`
				Type    string                     `json:"type"`
				Request map[string]json.RawMessage `json:"request"`
			}
			if json.Unmarshal(raw, &req) != nil {
				return
			}
			reply := map[string]any{
				"api_id":  "zero.api.v2",
				"version": "0.0.3-dev.202612231338",
				"id":      req.ID,
				"ok":      true,
			}
			if req.Type == "query" {
				if req.Request["health"] != nil {
					payload, delay := healthFn()
					if delay > 0 {
						select {
						case <-time.After(delay):
						case <-stopCh:
							return
						}
					}
					if payload == nil {
						// Intentionally do not reply (simulate timeout)
						continue
					}
					reply["result"] = map[string]any{"health": payload}
				} else if req.Request["capabilities"] != nil {
					reply["result"] = map[string]any{
						"capabilities": map[string]any{
							"api_id":    "zero.api.v2",
							"schema_id": "zero.event.v2",
							"features":  []string{"maintenance.notify.v1"},
						},
					}
				} else if req.Request["config"] != nil {
					reply["result"] = map[string]any{
						"config": map[string]any{
							"rule_count": len(configListeners),
							"listeners":  configListeners,
						},
					}
				}
			}
			encoded, _ := json.Marshal(reply)
			if kernelConn.WriteMessage(websocket.TextMessage, encoded) != nil {
				return
			}
		}
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h.controlLinkHub().Get(node.ID) != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if h.controlLinkHub().Get(node.ID) == nil {
		close(stopCh)
		_ = kernelConn.Close()
		server.Close()
		t.Fatal("control link session did not register")
	}

	cleanup := func() {
		close(stopCh)
		_ = kernelConn.Close()
		<-doneCh
		server.Close()
	}
	return node, cleanup
}

func TestIssue86PartialForwardListenerLossListDetailAndRecovery(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token

	landingNode := model.Node{Name: "hk-landing", Region: "HK", Address: "198.51.100.20", Config: "{}", IsEnabled: true, LifecycleStatus: "active"}
	if err := h.db.Create(&landingNode).Error; err != nil {
		t.Fatal(err)
	}
	remoteLanding := model.ProtocolEndpoint{NodeID: landingNode.ID, Name: "HK VLESS", RuntimeKey: "rk-86-remote-1", ServiceKind: "listener", Protocol: "vless", Address: "198.51.100.20", Port: 443, IsActive: true}
	if err := h.db.Create(&remoteLanding).Error; err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	entryARecovered := false
	healthFn := func() (map[string]any, time.Duration) {
		mu.Lock()
		recovered := entryARecovered
		mu.Unlock()
		if !recovered {
			return map[string]any{
				"core_instance_id":  "core-86-repro",
				"engine_build_id":   "0.0.3-dev.202612231338",
				"healthy":           false,
				"forwarding_ready":  true,
				"isolated_inbounds": 1,
				"missing_inbounds":  1,
				"degraded_reasons":  []string{"inbound_listener_isolated"},
				"inbound_listeners": []map[string]any{
					{"tag": "entry-701", "protocol": "direct", "transport": "tcp+udp", "listen_port": 24001, "state": "isolated", "ready": false, "isolated": true, "missing": true, "recovery": map[string]any{"phase": "rebuilding", "attempts": 1, "max_attempts": 8}},
					{"tag": "entry-702", "protocol": "direct", "transport": "tcp", "listen_port": 24002, "state": "ready", "ready": true},
					{"tag": "endpoint-local", "protocol": "vless", "transport": "tcp", "listen_port": 24443, "state": "ready", "ready": true},
				},
			}, 0
		}
		return map[string]any{
			"core_instance_id": "core-86-repro",
			"engine_build_id":  "0.0.3-dev.202612231338",
			"healthy":          true,
			"forwarding_ready": true,
			"inbound_listeners": []map[string]any{
				{"tag": "entry-701", "protocol": "direct", "transport": "tcp+udp", "listen_port": 24001, "state": "ready", "ready": true},
				{"tag": "entry-702", "protocol": "direct", "transport": "tcp", "listen_port": 24002, "state": "ready", "ready": true},
				{"tag": "endpoint-local", "protocol": "vless", "transport": "tcp", "listen_port": 24443, "state": "ready", "ready": true},
			},
		}, 0
	}

	node, cleanup := setupIssue86NodeAndWS(t, h, model.Node{
		Name: "ix-sz-01", Region: "SZ", Address: "198.51.100.10", IsEnabled: true, LifecycleStatus: "active",
	}, healthFn, nil)
	defer cleanup()

	legacyA, legacyB := uint(701), uint(702)
	localLanding := model.ProtocolEndpoint{NodeID: node.ID, Name: "本地协议落地", RuntimeKey: "rk-86-local-1", ServiceKind: "listener", Protocol: "vless", Address: "198.51.100.10", Port: 24443, IsActive: true}
	entryA := model.ProtocolEndpoint{NodeID: node.ID, Name: "转发入口 A", RuntimeKey: "rk-86-entry-a", ServiceKind: "forward", DeploymentMode: "managed", ForwardNetwork: "tcp+udp", Port: 24001, Address: "198.51.100.10", ParentProtocolID: &remoteLanding.ID, LegacyEntryID: &legacyA, IsActive: true}
	entryB := model.ProtocolEndpoint{NodeID: node.ID, Name: "转发入口 B", RuntimeKey: "rk-86-entry-b", ServiceKind: "forward", DeploymentMode: "managed", ForwardNetwork: "tcp", Port: 24002, Address: "198.51.100.10", ParentProtocolID: &remoteLanding.ID, LegacyEntryID: &legacyB, IsActive: true}
	externalEntry := model.ProtocolEndpoint{NodeID: node.ID, Name: "远端逻辑转发", RuntimeKey: "rk-86-entry-ext", ServiceKind: "forward", DeploymentMode: "external", ForwardNetwork: "tcp", Port: 24999, Address: "203.0.113.99", ParentProtocolID: &remoteLanding.ID, IsActive: true}
	for _, ep := range []*model.ProtocolEndpoint{&localLanding, &entryA, &entryB, &externalEntry} {
		if err := h.db.Create(ep).Error; err != nil {
			t.Fatal(err)
		}
	}

	// 1. Run diagnostics: must pinpoint 转发入口 A while keeping B & local landing healthy, and exclude external forward.
	diagReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics", node.ID), nil)
	diagReq.Header.Set("Authorization", "Bearer "+token)
	diagRec := httptest.NewRecorder()
	h.NodeRuntimeDiagnosticsHandler(diagRec, diagReq)
	if diagRec.Code != http.StatusOK {
		t.Fatalf("diagnostics status=%d body=%s", diagRec.Code, diagRec.Body.String())
	}
	rawBody := diagRec.Body.String()
	for _, forbidden := range []string{`"port"`, `"address"`, `"pid"`, `"config_path"`, `"actual_listeners"`, `"expected_listeners"`, `"recent_zero_logs"`, `"recent_kernel_logs"`, `"conntrack"`, `"fd_count"`} {
		if strings.Contains(rawBody, forbidden) {
			t.Fatalf("diagnostic response leaked host field %s: %s", forbidden, rawBody)
		}
	}
	var diagEnv struct {
		Data nodeDiagnosticSnapshot `json:"data"`
	}
	if err := json.Unmarshal(diagRec.Body.Bytes(), &diagEnv); err != nil {
		t.Fatal(err)
	}
	snap := diagEnv.Data
	if snap.Status != nodeDiagnosticDegraded || snap.EvidenceSource != "control_health" || snap.IsolatedInbounds != 1 || snap.MissingInbounds != 1 {
		t.Fatalf("expected degraded partial snapshot, got %+v", snap)
	}
	if !strings.Contains(snap.Summary, "控制在线") || !strings.Contains(snap.Summary, "转发入口 A") {
		t.Fatalf("summary must state control online and affected forward A, got %q", snap.Summary)
	}
	if len(snap.Protocols) != 3 {
		t.Fatalf("expected 3 published local listeners (no external forward), got %d: %+v", len(snap.Protocols), snap.Protocols)
	}
	byName := map[string]nodeDiagnosticProtocolResult{}
	for _, p := range snap.Protocols {
		byName[p.Name] = p
	}
	if byName["转发入口 A"].Status != nodeDiagnosticError || byName["转发入口 A"].Reason != "listener_isolated" || byName["转发入口 A"].FaultSegment != "local_listener" {
		t.Fatalf("expected forward A isolated/local_listener, got %+v", byName["转发入口 A"])
	}
	if byName["转发入口 B"].Status != nodeDiagnosticHealthy || byName["本地协议落地"].Status != nodeDiagnosticHealthy {
		t.Fatalf("expected forward B and local landing healthy, got B=%+v local=%+v", byName["转发入口 B"], byName["本地协议落地"])
	}

	// 2. Node List & Node Detail must NOT claim kernel_state=healthy while A is missing!
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/nodes?paged=true&offset=0&limit=20", nil)
	listReq.Header.Set("Authorization", "Bearer "+token)
	listRec := httptest.NewRecorder()
	h.NodeListHandler(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("node list status=%d body=%s", listRec.Code, listRec.Body.String())
	}
	var listEnv struct {
		Data struct {
			Items []nodeListItem `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listEnv); err != nil {
		t.Fatal(err)
	}
	var gotItem *nodeListItem
	for i := range listEnv.Data.Items {
		if listEnv.Data.Items[i].ID == node.ID {
			gotItem = &listEnv.Data.Items[i]
			break
		}
	}
	if gotItem == nil || gotItem.KernelState == nil || gotItem.KernelState.Status != "degraded" {
		t.Fatalf("node list must report kernel_state=degraded when forward A is isolated, got %+v", gotItem)
	}
	if gotItem.RuntimeHealth == nil || gotItem.RuntimeHealth.Status != nodeDiagnosticDegraded || !strings.Contains(gotItem.RuntimeHealth.Summary, "转发入口 A") {
		t.Fatalf("node list runtime_health must surface forward A anomaly, got %+v", gotItem.RuntimeHealth)
	}

	// 3. Recovery: A listener recovers -> next valid diagnostic auto-clears anomaly in diagnostics & node detail!
	mu.Lock()
	entryARecovered = true
	mu.Unlock()

	diagReq2 := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics", node.ID), nil)
	diagReq2.Header.Set("Authorization", "Bearer "+token)
	diagRec2 := httptest.NewRecorder()
	h.NodeRuntimeDiagnosticsHandler(diagRec2, diagReq2)
	if diagRec2.Code != http.StatusOK {
		t.Fatalf("recovery diagnostics status=%d body=%s", diagRec2.Code, diagRec2.Body.String())
	}
	var diagEnv2 struct {
		Data nodeDiagnosticSnapshot `json:"data"`
	}
	if err := json.Unmarshal(diagRec2.Body.Bytes(), &diagEnv2); err != nil {
		t.Fatal(err)
	}
	if diagEnv2.Data.Status != nodeDiagnosticHealthy {
		t.Fatalf("expected recovered diagnostics to be healthy, got %+v", diagEnv2.Data)
	}

	detailReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d", node.ID), nil)
	detailReq.Header.Set("Authorization", "Bearer "+token)
	detailRec := httptest.NewRecorder()
	h.NodeDetailHandler(detailRec, detailReq)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("detail status=%d body=%s", detailRec.Code, detailRec.Body.String())
	}
	var detailEnv struct {
		Data nodeDetailItem `json:"data"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detailEnv); err != nil {
		t.Fatal(err)
	}
	if detailEnv.Data.KernelState == nil || detailEnv.Data.KernelState.Status != "healthy" {
		t.Fatalf("expected node detail kernel_state to auto-clear back to healthy after recovery, got %+v", detailEnv.Data.KernelState)
	}
	if detailEnv.Data.RuntimeHealth == nil || detailEnv.Data.RuntimeHealth.Status != nodeDiagnosticHealthy {
		t.Fatalf("expected node detail runtime_health healthy after recovery, got %+v", detailEnv.Data.RuntimeHealth)
	}
}

func TestIssue86ForwardOnlyNodeAndCapacityAndExternalProbeSeparate(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token

	landingNode := model.Node{Name: "sg-landing", Region: "SG", Address: "198.51.100.30", Config: "{}", IsEnabled: true, LifecycleStatus: "active"}
	if err := h.db.Create(&landingNode).Error; err != nil {
		t.Fatal(err)
	}
	remoteLanding := model.ProtocolEndpoint{NodeID: landingNode.ID, Name: "SG HY2", RuntimeKey: "rk-86-sg-land", ServiceKind: "listener", Protocol: "vless", Address: "198.51.100.30", Port: 443, IsActive: true}
	if err := h.db.Create(&remoteLanding).Error; err != nil {
		t.Fatal(err)
	}

	node, cleanup := setupIssue86NodeAndWS(t, h, model.Node{
		Name: "ix-forward-only", Region: "GZ", Address: "198.51.100.40", IsEnabled: true, LifecycleStatus: "active",
	}, func() (map[string]any, time.Duration) {
		return map[string]any{
			"core_instance_id": "core-fw-only",
			"engine_build_id":  "0.0.3-dev.202612231338",
			"healthy":          true,
			"forwarding_ready": true,
			"inbound_listeners": []map[string]any{
				{"tag": "entry-801", "protocol": "direct", "transport": "tcp+udp", "listen_port": 25001, "state": "ready", "ready": true, "capacity_waiting": true, "capacity_wait_count": 4},
				{"tag": "entry-802", "protocol": "direct", "transport": "tcp", "listen_port": 25002, "state": "ready", "ready": true},
			},
		}, 0
	}, nil)
	defer cleanup()

	legacy1, legacy2 := uint(801), uint(802)
	for _, ep := range []model.ProtocolEndpoint{
		{NodeID: node.ID, Name: "纯转发 A", RuntimeKey: "rk-86-fw-a", ServiceKind: "forward", DeploymentMode: "managed", ForwardNetwork: "tcp+udp", Port: 25001, Address: "198.51.100.40", ParentProtocolID: &remoteLanding.ID, LegacyEntryID: &legacy1, IsActive: true},
		{NodeID: node.ID, Name: "纯转发 B", RuntimeKey: "rk-86-fw-b", ServiceKind: "forward", DeploymentMode: "managed", ForwardNetwork: "tcp", Port: 25002, Address: "198.51.100.40", ParentProtocolID: &remoteLanding.ID, LegacyEntryID: &legacy2, IsActive: true},
	} {
		if err := h.db.Create(&ep).Error; err != nil {
			t.Fatal(err)
		}
	}

	// Simulate external TCP probe failing for 25002 even though local listener is healthy.
	h.externalTCPProbe = func(_ context.Context, _ string, port int) (time.Duration, error) {
		if port == 25002 {
			return 50 * time.Millisecond, errors.New("connection refused")
		}
		return 10 * time.Millisecond, nil
	}

	body := bytes.NewBufferString(`{"include_external_probe":true}`)
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics", node.ID), body)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.NodeRuntimeDiagnosticsHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	var env struct {
		Data nodeDiagnosticSnapshot `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	snap := env.Data
	if len(snap.Protocols) != 2 {
		t.Fatalf("forward-only node must check both managed forward entries, got %+v", snap.Protocols)
	}
	if snap.ExternalProbe == nil || !snap.ExternalProbe.Attempted || snap.ExternalProbe.FailedCount != 1 || snap.ExternalProbe.AutoRestartPolicy != "never" {
		t.Fatalf("external probe must be reported separately with auto_restart_policy=never, got %+v", snap.ExternalProbe)
	}
	byName := map[string]nodeDiagnosticProtocolResult{}
	for _, p := range snap.Protocols {
		byName[p.Name] = p
	}
	if byName["纯转发 A"].Reason != "capacity_waiting" || byName["纯转发 A"].FaultSegment != "admission_capacity" {
		t.Fatalf("expected capacity_waiting / admission_capacity for A, got %+v", byName["纯转发 A"])
	}
	if byName["纯转发 B"].Reason != "external_probe_failed" || byName["纯转发 B"].FaultSegment != "external_reachability" || byName["纯转发 B"].ExternalProbe == nil || byName["纯转发 B"].ExternalProbe.Status != "failed" {
		t.Fatalf("expected external_probe_failed / external_reachability for B, got %+v", byName["纯转发 B"])
	}
}

func TestIssue86LegacyKernelIsolatedCountOnlyAndHealthTimeoutAndConnectorOnly(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token

	// 1. Legacy kernel reporting isolated_inbounds=1 without inbound_listeners (no SSH).
	legacyNode, cleanupLegacy := setupIssue86NodeAndWS(t, h, model.Node{
		Name: "legacy-isolated-node", Region: "HK", Address: "198.51.100.50", IsEnabled: true, LifecycleStatus: "active",
	}, func() (map[string]any, time.Duration) {
		return map[string]any{
			"core_instance_id":  "core-legacy",
			"engine_build_id":   "0.0.2",
			"healthy":           false,
			"isolated_inbounds": 1,
		}, 0
	}, nil)
	defer cleanupLegacy()

	if err := h.db.Create(&model.ProtocolEndpoint{NodeID: legacyNode.ID, Name: "VLESS 入口", RuntimeKey: "rk-86-legacy-1", ServiceKind: "listener", Protocol: "vless", Port: 26001, IsActive: true}).Error; err != nil {
		t.Fatal(err)
	}

	req1 := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics", legacyNode.ID), nil)
	req1.Header.Set("Authorization", "Bearer "+token)
	rec1 := httptest.NewRecorder()
	h.NodeRuntimeDiagnosticsHandler(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("legacy status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	var env1 struct {
		Data nodeDiagnosticSnapshot `json:"data"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &env1); err != nil {
		t.Fatal(err)
	}
	if !env1.Data.LegacyIsolationWithoutDetails || env1.Data.Status == nodeDiagnosticHealthy || !strings.Contains(env1.Data.Summary, "有入口被隔离，具体端口待确认") {
		t.Fatalf("expected legacy isolation prompt without details, got %+v", env1.Data)
	}

	// 2. Connector-only heartbeat online (no control link, no SSH): NEVER report healthy!
	now := time.Now().UTC()
	connOnlyNode := model.Node{
		Name: "connector-only-node", Region: "HK", Address: "198.51.100.51", Config: "{}",
		IsEnabled: true, LifecycleStatus: "active", ConnectorLastSeenAt: &now,
	}
	if err := h.db.Create(&connOnlyNode).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Create(&model.ProtocolEndpoint{NodeID: connOnlyNode.ID, Name: "仅心跳入口", RuntimeKey: "rk-86-conn-only-1", ServiceKind: "listener", Protocol: "vless", Port: 26002, IsActive: true}).Error; err != nil {
		t.Fatal(err)
	}
	req2 := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics", connOnlyNode.ID), nil)
	req2.Header.Set("Authorization", "Bearer "+token)
	rec2 := httptest.NewRecorder()
	h.NodeRuntimeDiagnosticsHandler(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("connector-only status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var env2 struct {
		Data nodeDiagnosticSnapshot `json:"data"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &env2); err != nil {
		t.Fatal(err)
	}
	if env2.Data.Status != nodeDiagnosticUnknown || env2.Data.Reason != "no_runtime_evidence" {
		t.Fatalf("connector-only without SSH or control link must report unknown/no_runtime_evidence, got %+v", env2.Data)
	}

	// 3. Health timeout evaluation (unit-level deterministic check without waiting 5s) + stale evidence check.
	targets := []networkcap.NodeDiagnosticEndpoint{
		{ID: 1, NodeID: 99, Name: "转发入口 A", ServiceKind: "forward", InboundTag: "entry-1", Protocol: "direct", Transport: "tcp+udp", Port: 27001},
		{ID: 2, NodeID: 99, Name: "待发布入口 C", ServiceKind: "forward", InboundTag: "entry-2", Protocol: "direct", Transport: "tcp", Port: 27002, PendingPublish: true},
	}
	timeoutSnap := newNodeDiagnosticSnapshotFromTargets(99, targets, now)
	evaluateNodeDiagnosticControlHealthTimeout(&timeoutSnap, targets, true, now)
	if timeoutSnap.Status != nodeDiagnosticUnknown || timeoutSnap.Reason != "health_timeout" {
		t.Fatalf("health timeout must never report healthy: %+v", timeoutSnap)
	}
	if timeoutSnap.Protocols[0].Reason != "health_timeout" || timeoutSnap.Protocols[1].Reason != "publish_pending" {
		t.Fatalf("unexpected timeout protocol breakdown: %+v", timeoutSnap.Protocols)
	}

	// 4. SSH listener verification covers managed forward entries (TCP+UDP vs TCP) and pinpoints missing A.
	sshSnap := newNodeDiagnosticSnapshotFromTargets(99, targets, now)
	sshSnap.Source = "ssh"
	ssOutput := strings.Join([]string{
		"tcp LISTEN 0 4096 *:27001 *:*", // missing UDP for tcp+udp forward A!
	}, "\n")
	evaluateNodeDiagnosticListenersTargets(&sshSnap, targets, ssOutput, nil, now)
	if sshSnap.Status != nodeDiagnosticError || sshSnap.Protocols[0].Reason != "listener_unavailable" || sshSnap.Protocols[1].Reason != "publish_pending" {
		t.Fatalf("SSH verification must catch missing UDP on forward A and keep pending C as publish_pending: %+v", sshSnap)
	}

	// 5. Stale evidence (> 5 minutes old) is marked stale and never presented as fresh healthy.
	staleTime := now.Add(-10 * time.Minute)
	healthyBool := true
	staleSummary := synthesizeNodeRuntimeHealth(99, targets[:1], zeroControlLinkStatus{
		Online:          true,
		HealthUpdatedAt: &staleTime,
		Health: &zeroadapter.ControlHealth{
			CoreInstanceID: "core-stale",
			Healthy:        &healthyBool,
			InboundListeners: []zeroadapter.ControlInboundListenerHealth{
				{Tag: "entry-1", Protocol: "direct", Transport: "tcp+udp", ListenPort: 27001, State: "ready", Ready: &healthyBool},
			},
		},
	}, nil, now)
	if staleSummary == nil || !staleSummary.Stale || staleSummary.Status != nodeDiagnosticStale {
		t.Fatalf("expected stale runtime health summary for 10m old sample, got %+v", staleSummary)
	}

	// 6. Non-admin permission boundary: regular user must be rejected on diagnostics endpoint.
	nonAdminReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics", legacyNode.ID), nil)
	nonAdminRec := httptest.NewRecorder()
	h.NodeRuntimeDiagnosticsHandler(nonAdminRec, nonAdminReq)
	if nonAdminRec.Code != http.StatusUnauthorized && nonAdminRec.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated/non-admin diagnostics request must be rejected, got %d", nonAdminRec.Code)
	}
}
