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
	localTag := "endpoint-local"
	healthFn := func() (map[string]any, time.Duration) {
		mu.Lock()
		recovered := entryARecovered
		tag := localTag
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
					{"tag": tag, "protocol": "vless", "transport": "tcp", "listen_port": 24443, "state": "ready", "ready": true},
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
				{"tag": tag, "protocol": "vless", "transport": "tcp", "listen_port": 24443, "state": "ready", "ready": true},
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
	mu.Lock()
	localTag = fmt.Sprintf("endpoint-%d", localLanding.ID)
	mu.Unlock()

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

	// 6. Non-admin permission boundary: unauthenticated request must be rejected.
	nonAdminReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics", legacyNode.ID), nil)
	nonAdminRec := httptest.NewRecorder()
	h.NodeRuntimeDiagnosticsHandler(nonAdminRec, nonAdminReq)
	if nonAdminRec.Code != http.StatusUnauthorized && nonAdminRec.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated diagnostics request must be rejected, got %d", nonAdminRec.Code)
	}
}

func TestIssue86ListenerOwnershipStrictMatchingPendingAndRecovery(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token

	landingNode := model.Node{Name: "hk-land-audit1", Region: "HK", Address: "198.51.100.60", Config: "{}", IsEnabled: true, LifecycleStatus: "active"}
	if err := h.db.Create(&landingNode).Error; err != nil {
		t.Fatal(err)
	}
	remoteLanding := model.ProtocolEndpoint{NodeID: landingNode.ID, Name: "HK VLESS", RuntimeKey: "rk-audit1-land", ServiceKind: "listener", Protocol: "vless", Address: "198.51.100.60", Port: 443, IsActive: true}
	if err := h.db.Create(&remoteLanding).Error; err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var currentHealth map[string]any
	setHealth := func(p map[string]any) {
		mu.Lock()
		currentHealth = p
		mu.Unlock()
	}

	node, cleanup := setupIssue86NodeAndWS(t, h, model.Node{
		Name: "ix-audit-1", Region: "SZ", Address: "198.51.100.61", IsEnabled: true, LifecycleStatus: "active",
	}, func() (map[string]any, time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		return currentHealth, 0
	}, nil)
	defer cleanup()

	legacyA := uint(801)
	entryA := model.ProtocolEndpoint{
		NodeID: node.ID, Name: "转发入口 A", RuntimeKey: "rk-audit1-a",
		ServiceKind: "forward", DeploymentMode: "managed", ForwardNetwork: "tcp+udp",
		Port: 25001, Address: "198.51.100.61", ParentProtocolID: &remoteLanding.ID,
		LegacyEntryID: &legacyA, IsActive: true,
	}
	if err := h.db.Create(&entryA).Error; err != nil {
		t.Fatal(err)
	}

	postDiag := func() nodeDiagnosticSnapshot {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics", node.ID), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.NodeRuntimeDiagnosticsHandler(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST diagnostics status=%d body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data nodeDiagnosticSnapshot `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		return env.Data
	}
	getDetail := func() nodeDetailItem {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d", node.ID), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.NodeDetailHandler(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET node detail status=%d body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data nodeDetailItem `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		return env.Data
	}

	mismatchCases := []struct {
		name           string
		listener       map[string]any
		wantDiagStatus string
		wantReason     string
	}{
		{
			name:           "tcp_only_for_tcp_udp_target",
			listener:       map[string]any{"tag": "entry-801", "protocol": "direct", "transport": "tcp", "listen_port": 25001, "state": "ready", "ready": true},
			wantDiagStatus: nodeDiagnosticError,
			wantReason:     "listener_unavailable",
		},
		{
			name:           "same_tag_wrong_port",
			listener:       map[string]any{"tag": "entry-801", "protocol": "direct", "transport": "tcp+udp", "listen_port": 25099, "state": "ready", "ready": true},
			wantDiagStatus: nodeDiagnosticError,
			wantReason:     "listener_unavailable",
		},
		{
			name:           "wrong_tag_same_port",
			listener:       map[string]any{"tag": "entry-999", "protocol": "direct", "transport": "tcp+udp", "listen_port": 25001, "state": "ready", "ready": true},
			wantDiagStatus: nodeDiagnosticError,
			wantReason:     "listener_unavailable",
		},
		{
			name:           "tag_only_no_port_transport_state_ready",
			listener:       map[string]any{"tag": "entry-801"},
			wantDiagStatus: nodeDiagnosticUnknown,
			wantReason:     "incomplete_listener_evidence",
		},
		{
			name:           "missing_ready_and_state_defaults_not_healthy",
			listener:       map[string]any{"tag": "entry-801", "protocol": "direct", "transport": "tcp+udp", "listen_port": 25001},
			wantDiagStatus: nodeDiagnosticUnknown,
			wantReason:     "incomplete_listener_evidence",
		},
	}

	for _, tc := range mismatchCases {
		t.Run(tc.name, func(t *testing.T) {
			h.controlLinkHub().ClearDiagnostic(node.ID)
			setHealth(map[string]any{
				"core_instance_id":  "core-audit1",
				"engine_build_id":   "0.0.3-dev.202612231338",
				"healthy":           true,
				"forwarding_ready":  true,
				"inbound_listeners": []map[string]any{tc.listener},
			})
			snap := postDiag()
			if snap.Status != tc.wantDiagStatus || len(snap.Protocols) != 1 || snap.Protocols[0].Reason != tc.wantReason {
				t.Fatalf("%s: expected diag status=%s reason=%s, got snap=%+v", tc.name, tc.wantDiagStatus, tc.wantReason, snap)
			}
			detail := getDetail()
			if detail.RuntimeHealth == nil || detail.RuntimeHealth.Status == nodeDiagnosticHealthy {
				t.Fatalf("%s: GET runtime_health must never report healthy, got %+v", tc.name, detail.RuntimeHealth)
			}
			if detail.KernelState == nil || detail.KernelState.Status == "healthy" || detail.KernelState.LastHealthyAt != nil {
				t.Fatalf("%s: GET kernel_state must never report healthy or set LastHealthyAt, got %+v", tc.name, detail.KernelState)
			}
		})
	}

	// Pending publish new port (25088) encountering same-tag old port (25001) missing must report publish_pending, NOT listener_unavailable.
	h.controlLinkHub().ClearDiagnostic(node.ID)
	t1 := time.Now().UTC().Add(-2 * time.Minute)
	if err := h.db.Create(&model.ProtocolDeployment{
		NodeID: node.ID, ProtocolEndpointID: entryA.ID, Status: "succeeded",
		DesiredConfigSHA256: "sha-old", AppliedConfigSHA256: "sha-old", FinishedAt: &t1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Model(&entryA).Updates(map[string]any{"port": 25088, "updated_at": time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Create(&model.NodeConfigPublish{
		NodeID: node.ID, Phase: "config", Generation: 2, NextAttemptAt: time.Now().UTC(), LeaseUntil: time.Now().UTC(),
	}).Error; err != nil {
		t.Fatal(err)
	}
	setHealth(map[string]any{
		"core_instance_id": "core-audit1",
		"engine_build_id":  "0.0.3-dev.202612231338",
		"healthy":          false,
		"forwarding_ready": true,
		"missing_inbounds": 1,
		"inbound_listeners": []map[string]any{
			{"tag": "entry-801", "protocol": "direct", "transport": "tcp+udp", "listen_port": 25001, "state": "missing", "ready": false, "missing": true},
		},
	})
	pendingSnap := postDiag()
	if len(pendingSnap.Protocols) != 1 || pendingSnap.Protocols[0].Status != nodeDiagnosticPending || pendingSnap.Protocols[0].Reason != "publish_pending" {
		t.Fatalf("pending new port encountering old-port missing must report publish_pending, got %+v", pendingSnap.Protocols)
	}

	// Publish finishes and Core reports exact match on new port 25088 tcp+udp ready -> recovers to healthy!
	if err := h.db.Where("node_id = ?", node.ID).Delete(&model.NodeConfigPublish{}).Error; err != nil {
		t.Fatal(err)
	}
	setHealth(map[string]any{
		"core_instance_id": "core-audit1",
		"engine_build_id":  "0.0.3-dev.202612231338",
		"healthy":          true,
		"forwarding_ready": true,
		"inbound_listeners": []map[string]any{
			{"tag": "entry-801", "protocol": "direct", "transport": "tcp+udp", "listen_port": 25088, "state": "ready", "ready": true},
		},
	})
	recSnap := postDiag()
	if recSnap.Status != nodeDiagnosticHealthy || recSnap.Protocols[0].Status != nodeDiagnosticHealthy {
		t.Fatalf("exact tag+port+transport ready must recover to healthy, got %+v", recSnap)
	}
	recDetail := getDetail()
	if recDetail.RuntimeHealth == nil || recDetail.RuntimeHealth.Status != nodeDiagnosticHealthy ||
		recDetail.KernelState == nil || recDetail.KernelState.Status != "healthy" || recDetail.KernelState.LastHealthyAt == nil {
		t.Fatalf("recovered node detail must be healthy with LastHealthyAt set, got runtime=%+v kernel=%+v", recDetail.RuntimeHealth, recDetail.KernelState)
	}
}

func TestIssue86SequentialMissingTimeoutRecoveryAndNoEvidenceNeverHealthy(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token

	landingNode := model.Node{Name: "hk-land-audit2", Region: "HK", Address: "198.51.100.62", Config: "{}", IsEnabled: true, LifecycleStatus: "active"}
	if err := h.db.Create(&landingNode).Error; err != nil {
		t.Fatal(err)
	}
	remoteLanding := model.ProtocolEndpoint{NodeID: landingNode.ID, Name: "HK VLESS", RuntimeKey: "rk-audit2-land", ServiceKind: "listener", Protocol: "vless", Address: "198.51.100.62", Port: 443, IsActive: true}
	if err := h.db.Create(&remoteLanding).Error; err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	mode := "empty"
	node, cleanup := setupIssue86NodeAndWS(t, h, model.Node{
		Name: "ix-audit-2", Region: "SZ", Address: "198.51.100.63", IsEnabled: true, LifecycleStatus: "active",
	}, func() (map[string]any, time.Duration) {
		mu.Lock()
		m := mode
		mu.Unlock()
		switch m {
		case "empty", "legacy":
			return map[string]any{
				"core_instance_id": "core-audit2",
				"engine_build_id":  "0.0.3-dev.202612231338",
				"healthy":          true,
			}, 0
		case "missing":
			return map[string]any{
				"core_instance_id": "core-audit2",
				"engine_build_id":  "0.0.3-dev.202612231338",
				"healthy":          false,
				"forwarding_ready": true,
				"missing_inbounds": 1,
				"inbound_listeners": []map[string]any{
					{"tag": "entry-801", "protocol": "direct", "transport": "tcp+udp", "listen_port": 25001, "state": "missing", "ready": false, "missing": true},
				},
			}, 0
		case "timeout":
			return nil, 0
		case "ready":
			return map[string]any{
				"core_instance_id": "core-audit2",
				"engine_build_id":  "0.0.3-dev.202612231338",
				"healthy":          true,
				"forwarding_ready": true,
				"inbound_listeners": []map[string]any{
					{"tag": "entry-801", "protocol": "direct", "transport": "tcp+udp", "listen_port": 25001, "state": "ready", "ready": true},
				},
			}, 0
		default:
			return nil, 0
		}
	}, []map[string]any{
		{"tag": "entry-801", "protocol": "direct", "listen_port": 25001, "udp_enabled": true},
	})
	defer cleanup()

	getDetail := func() nodeDetailItem {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d", node.ID), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.NodeDetailHandler(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET detail status=%d body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data nodeDetailItem `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		return env.Data
	}
	postDiag := func() nodeDiagnosticSnapshot {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics", node.ID), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.NodeRuntimeDiagnosticsHandler(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST diag status=%d body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data nodeDiagnosticSnapshot `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		return env.Data
	}

	// 1. Empty endpoint set / heartbeat only: control online, kernel NOT healthy and LastHealthyAt == nil.
	emptySnap := postDiag()
	if emptySnap.Status != nodeDiagnosticUnknown || emptySnap.Reason != "no_diagnostic_endpoints" {
		t.Fatalf("empty endpoint set must be unknown/no_diagnostic_endpoints, got %+v", emptySnap)
	}
	emptyDetail := getDetail()
	if !emptyDetail.ControlLinkOnline || emptyDetail.KernelState == nil || emptyDetail.KernelState.Status == "healthy" || emptyDetail.KernelState.LastHealthyAt != nil {
		t.Fatalf("empty set must not promote kernel to healthy or set LastHealthyAt: detail=%+v kernel=%+v", emptyDetail, emptyDetail.KernelState)
	}

	// Add managed forward A (entry-801, 25001, tcp+udp).
	legacyA := uint(801)
	if err := h.db.Create(&model.ProtocolEndpoint{
		NodeID: node.ID, Name: "转发入口 A", RuntimeKey: "rk-audit2-a",
		ServiceKind: "forward", DeploymentMode: "managed", ForwardNetwork: "tcp+udp",
		Port: 25001, Address: "198.51.100.63", ParentProtocolID: &remoteLanding.ID,
		LegacyEntryID: &legacyA, IsActive: true,
	}).Error; err != nil {
		t.Fatal(err)
	}

	// 2. Legacy kernel without inbound_listeners: must stay unknown, never healthy or LastHealthyAt.
	mu.Lock()
	mode = "legacy"
	mu.Unlock()
	legacySnap := postDiag()
	if legacySnap.Status != nodeDiagnosticUnknown || legacySnap.Reason != "unverified_legacy_kernel" {
		t.Fatalf("legacy kernel without details must be unknown/unverified_legacy_kernel, got %+v", legacySnap)
	}
	legacyDetail := getDetail()
	if legacyDetail.KernelState == nil || legacyDetail.KernelState.Status == "healthy" || legacyDetail.KernelState.LastHealthyAt != nil {
		t.Fatalf("legacy kernel without details must not write healthy/LastHealthyAt: %+v", legacyDetail.KernelState)
	}

	// 3. First real check: A missing -> POST error/listener_unavailable, GET kernel=degraded.
	mu.Lock()
	mode = "missing"
	mu.Unlock()
	missingSnap := postDiag()
	if missingSnap.Status != nodeDiagnosticError || missingSnap.Protocols[0].Reason != "listener_unavailable" {
		t.Fatalf("missing A must report error/listener_unavailable, got %+v", missingSnap)
	}
	missingDetail := getDetail()
	if missingDetail.KernelState == nil || missingDetail.KernelState.Status != "degraded" || missingDetail.KernelState.LastHealthyAt != nil {
		t.Fatalf("missing A must report kernel=degraded with nil LastHealthyAt, got %+v", missingDetail.KernelState)
	}

	// 4. Second check: WS intentionally does not reply -> timeout!
	// POST & GET runtime must be unknown/health_timeout AND preserve last_anomaly + time,
	// while GET kernel MUST stay degraded (NEVER healthy!) and LastHealthyAt MUST stay nil.
	mu.Lock()
	mode = "timeout"
	mu.Unlock()
	timeoutSnap := postDiag()
	if timeoutSnap.Status != nodeDiagnosticUnknown || timeoutSnap.Reason != "health_timeout" || timeoutSnap.LastAnomalySummary == "" || timeoutSnap.LastAnomalyAt == nil {
		t.Fatalf("timeout after missing A must be unknown/health_timeout with preserved last_anomaly, got %+v", timeoutSnap)
	}
	timeoutDetail := getDetail()
	if timeoutDetail.RuntimeHealth == nil || timeoutDetail.RuntimeHealth.Status != nodeDiagnosticUnknown || timeoutDetail.RuntimeHealth.Reason != "health_timeout" ||
		timeoutDetail.RuntimeHealth.LastAnomalySummary == "" || timeoutDetail.RuntimeHealth.LastAnomalyAt == nil {
		t.Fatalf("GET detail runtime_health after timeout must preserve unknown/health_timeout and last anomaly, got %+v", timeoutDetail.RuntimeHealth)
	}
	if timeoutDetail.KernelState == nil || timeoutDetail.KernelState.Status != "degraded" || timeoutDetail.KernelState.LastHealthyAt != nil {
		t.Fatalf("GET detail kernel_state after timeout MUST NOT become healthy or write LastHealthyAt, got %+v", timeoutDetail.KernelState)
	}

	// 5. Third check: A returns ready -> auto-clears anomaly and sets healthy + LastHealthyAt!
	mu.Lock()
	mode = "ready"
	mu.Unlock()
	readySnap := postDiag()
	if readySnap.Status != nodeDiagnosticHealthy || readySnap.LastAnomalySummary != "" {
		t.Fatalf("valid ready evidence must clear anomaly and recover to healthy, got %+v", readySnap)
	}
	readyDetail := getDetail()
	if readyDetail.RuntimeHealth == nil || readyDetail.RuntimeHealth.Status != nodeDiagnosticHealthy ||
		readyDetail.KernelState == nil || readyDetail.KernelState.Status != "healthy" || readyDetail.KernelState.LastHealthyAt == nil {
		t.Fatalf("GET detail after valid recovery must be healthy with LastHealthyAt, got runtime=%+v kernel=%+v", readyDetail.RuntimeHealth, readyDetail.KernelState)
	}
}

func TestIssue86ExternalProbeFailurePersistsAcrossImmediateGETAndClearsOnReprobe(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token

	landingNode := model.Node{Name: "hk-land-audit3", Region: "HK", Address: "198.51.100.64", Config: "{}", IsEnabled: true, LifecycleStatus: "active"}
	if err := h.db.Create(&landingNode).Error; err != nil {
		t.Fatal(err)
	}
	remoteLanding := model.ProtocolEndpoint{NodeID: landingNode.ID, Name: "HK VLESS", RuntimeKey: "rk-audit3-land", ServiceKind: "listener", Protocol: "vless", Address: "198.51.100.64", Port: 443, IsActive: true}
	if err := h.db.Create(&remoteLanding).Error; err != nil {
		t.Fatal(err)
	}

	node, cleanup := setupIssue86NodeAndWS(t, h, model.Node{
		Name: "ix-audit-3", Region: "SZ", Address: "198.51.100.65", IsEnabled: true, LifecycleStatus: "active",
	}, func() (map[string]any, time.Duration) {
		return map[string]any{
			"core_instance_id": "core-audit3",
			"engine_build_id":  "0.0.3-dev.202612231338",
			"healthy":          true,
			"forwarding_ready": true,
			"inbound_listeners": []map[string]any{
				{"tag": "entry-801", "protocol": "direct", "transport": "tcp+udp", "listen_port": 25001, "state": "ready", "ready": true},
			},
		}, 0
	}, nil)
	defer cleanup()

	legacyA := uint(801)
	if err := h.db.Create(&model.ProtocolEndpoint{
		NodeID: node.ID, Name: "转发入口 A", RuntimeKey: "rk-audit3-a",
		ServiceKind: "forward", DeploymentMode: "managed", ForwardNetwork: "tcp+udp",
		Port: 25001, Address: "198.51.100.65", ParentProtocolID: &remoteLanding.ID,
		LegacyEntryID: &legacyA, IsActive: true,
	}).Error; err != nil {
		t.Fatal(err)
	}

	failExternal := true
	h.externalTCPProbe = func(_ context.Context, _ string, _ int) (time.Duration, error) {
		if failExternal {
			return 25 * time.Millisecond, errors.New("connection refused")
		}
		return 8 * time.Millisecond, nil
	}

	// 1. POST with include_external_probe=true -> degraded/external_probe_failed.
	req1 := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics", node.ID), bytes.NewBufferString(`{"include_external_probe":true}`))
	req1.Header.Set("Authorization", "Bearer "+token)
	rec1 := httptest.NewRecorder()
	h.NodeRuntimeDiagnosticsHandler(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("POST diag status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	var diag1 struct {
		Data nodeDiagnosticSnapshot `json:"data"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &diag1); err != nil {
		t.Fatal(err)
	}
	if diag1.Data.Status != nodeDiagnosticDegraded || diag1.Data.ExternalProbe == nil || diag1.Data.ExternalProbe.FailedCount != 1 || diag1.Data.ExternalProbe.AutoRestartPolicy != "never" {
		t.Fatalf("expected degraded external_probe failure on POST, got %+v", diag1.Data)
	}

	// 2. Immediate GET detail & list MUST NOT drop external_probe on same timestamp!
	detailReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d", node.ID), nil)
	detailReq.Header.Set("Authorization", "Bearer "+token)
	detailRec := httptest.NewRecorder()
	h.NodeDetailHandler(detailRec, detailReq)
	var detailEnv struct {
		Data nodeDetailItem `json:"data"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detailEnv); err != nil {
		t.Fatal(err)
	}
	if detailEnv.Data.RuntimeHealth == nil || detailEnv.Data.RuntimeHealth.Status != nodeDiagnosticDegraded ||
		detailEnv.Data.RuntimeHealth.ExternalProbe == nil || detailEnv.Data.RuntimeHealth.ExternalProbe.FailedCount != 1 ||
		detailEnv.Data.RuntimeHealth.ExternalProbe.CheckedAt == nil {
		t.Fatalf("immediate GET detail lost external_probe failure: %+v", detailEnv.Data.RuntimeHealth)
	}
	if detailEnv.Data.KernelState == nil || detailEnv.Data.KernelState.Status != "degraded" {
		t.Fatalf("immediate GET detail kernel_state must be degraded, got %+v", detailEnv.Data.KernelState)
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/nodes?paged=true&offset=0&limit=20", nil)
	listReq.Header.Set("Authorization", "Bearer "+token)
	listRec := httptest.NewRecorder()
	h.NodeListHandler(listRec, listReq)
	var listEnv struct {
		Data struct {
			Items []nodeListItem `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listEnv); err != nil {
		t.Fatal(err)
	}
	var listItem *nodeListItem
	for i := range listEnv.Data.Items {
		if listEnv.Data.Items[i].ID == node.ID {
			listItem = &listEnv.Data.Items[i]
			break
		}
	}
	if listItem == nil || listItem.RuntimeHealth == nil || listItem.RuntimeHealth.Status != nodeDiagnosticDegraded ||
		listItem.RuntimeHealth.ExternalProbe == nil || listItem.RuntimeHealth.ExternalProbe.FailedCount != 1 {
		t.Fatalf("immediate GET list lost external_probe failure: %+v", listItem)
	}

	// 3. Re-probe with include_external_probe=true after external connectivity recovers -> clears cleanly.
	failExternal = false
	req2 := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics", node.ID), bytes.NewBufferString(`{"include_external_probe":true}`))
	req2.Header.Set("Authorization", "Bearer "+token)
	rec2 := httptest.NewRecorder()
	h.NodeRuntimeDiagnosticsHandler(rec2, req2)
	var diag2 struct {
		Data nodeDiagnosticSnapshot `json:"data"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &diag2); err != nil {
		t.Fatal(err)
	}
	if diag2.Data.Status != nodeDiagnosticHealthy || diag2.Data.ExternalProbe == nil || diag2.Data.ExternalProbe.ReachableCount != 1 || diag2.Data.ExternalProbe.FailedCount != 0 {
		t.Fatalf("external re-probe success must recover to healthy, got %+v", diag2.Data)
	}
	detailRec2 := httptest.NewRecorder()
	h.NodeDetailHandler(detailRec2, detailReq)
	var detailEnv2 struct {
		Data nodeDetailItem `json:"data"`
	}
	if err := json.Unmarshal(detailRec2.Body.Bytes(), &detailEnv2); err != nil {
		t.Fatal(err)
	}
	if detailEnv2.Data.RuntimeHealth == nil || detailEnv2.Data.RuntimeHealth.Status != nodeDiagnosticHealthy ||
		detailEnv2.Data.RuntimeHealth.ExternalProbe == nil || detailEnv2.Data.RuntimeHealth.ExternalProbe.ReachableCount != 1 ||
		detailEnv2.Data.KernelState == nil || detailEnv2.Data.KernelState.Status != "healthy" {
		t.Fatalf("GET detail after external re-probe success must reflect healthy external probe, got runtime=%+v kernel=%+v", detailEnv2.Data.RuntimeHealth, detailEnv2.Data.KernelState)
	}
}

func TestIssue86SanitizationValueAssertionsAndAuthenticatedNonAdminForbidden(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token

	landingNode := model.Node{Name: "hk-land-audit4", Region: "HK", Address: "198.51.100.66", Config: "{}", IsEnabled: true, LifecycleStatus: "active"}
	if err := h.db.Create(&landingNode).Error; err != nil {
		t.Fatal(err)
	}
	remoteLanding := model.ProtocolEndpoint{NodeID: landingNode.ID, Name: "HK VLESS", RuntimeKey: "rk-audit4-land", ServiceKind: "listener", Protocol: "vless", Address: "198.51.100.66", Port: 443, IsActive: true}
	if err := h.db.Create(&remoteLanding).Error; err != nil {
		t.Fatal(err)
	}

	const (
		markerURL      = "SYNTH_URL_SECRET_999"
		markerLastErr  = "SYNTH_LAST_ERR_SECRET_888"
		markerDegraded = "SYNTH_DEGRADED_FREE_TEXT_777"
		markerEvent    = "SYNTH_EVENT_SECRET_666"
		markerPhase    = "SYNTH_RECOVERY_PHASE_555"
	)

	node, cleanup := setupIssue86NodeAndWS(t, h, model.Node{
		Name: "ix-audit-4", Region: "SZ", Address: "198.51.100.67", IsEnabled: true, LifecycleStatus: "active",
	}, func() (map[string]any, time.Duration) {
		return map[string]any{
			"core_instance_id":  "core-audit4",
			"engine_build_id":   "0.0.3-dev.202612231338",
			"healthy":           false,
			"forwarding_ready":  true,
			"isolated_inbounds": 1,
			"missing_inbounds":  1,
			"degraded_reasons":  []string{"inbound_listener_isolated", markerDegraded},
			"control_link": map[string]any{
				"phase":                "connected",
				"active_scheme":        "wss",
				"connected_url":        "wss://panel.example.com/api/zero/control/ws?token=" + markerURL,
				"connect_attempts":     5,
				"successful_connects":  4,
				"disconnects":          1,
				"consecutive_failures": 0,
				"last_error":           "dial tcp 10.0.0.8:443: " + markerLastErr,
				"active_subscription":  []string{"config.changed", markerEvent},
			},
			"inbound_listeners": []map[string]any{
				{
					"tag":              "entry-801",
					"protocol":         "direct",
					"transport":        "tcp+udp",
					"listen_port":      25001,
					"state":            "isolated",
					"ready":            false,
					"isolated":         true,
					"capacity_waiting": true,
					"recovery":         map[string]any{"phase": markerPhase, "last_error": markerLastErr},
				},
			},
		}, 0
	}, nil)
	defer cleanup()

	legacyA := uint(801)
	if err := h.db.Create(&model.ProtocolEndpoint{
		NodeID: node.ID, Name: "转发入口 A", RuntimeKey: "rk-audit4-a",
		ServiceKind: "forward", DeploymentMode: "managed", ForwardNetwork: "tcp+udp",
		Port: 25001, Address: "198.51.100.67", ParentProtocolID: &remoteLanding.ID,
		LegacyEntryID: &legacyA, IsActive: true,
	}).Error; err != nil {
		t.Fatal(err)
	}

	// 1. Admin diagnostic response MUST NOT echo any synthetic marker values or raw connected_url.
	diagReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics", node.ID), nil)
	diagReq.Header.Set("Authorization", "Bearer "+token)
	diagRec := httptest.NewRecorder()
	h.NodeRuntimeDiagnosticsHandler(diagRec, diagReq)
	if diagRec.Code != http.StatusOK {
		t.Fatalf("POST diag status=%d body=%s", diagRec.Code, diagRec.Body.String())
	}
	rawDiag := diagRec.Body.String()
	for _, forbidden := range []string{markerURL, markerLastErr, markerDegraded, markerEvent, markerPhase, `"connected_url"`} {
		if strings.Contains(rawDiag, forbidden) {
			t.Fatalf("diagnostic response leaked %q: %s", forbidden, rawDiag)
		}
	}
	var diagEnv struct {
		Data nodeDiagnosticSnapshot `json:"data"`
	}
	if err := json.Unmarshal(diagRec.Body.Bytes(), &diagEnv); err != nil {
		t.Fatal(err)
	}
	snap := diagEnv.Data
	if snap.IsolatedInbounds != 1 || snap.MissingInbounds != 1 || snap.ControlLink == nil ||
		snap.ControlLink.Phase != "connected" || snap.ControlLink.ActiveScheme != "wss" ||
		snap.ControlLink.ConnectAttempts != 5 || snap.ControlLink.LastError != "control_link_error_redacted" {
		t.Fatalf("diagnostic snapshot must retain safe counters/codes while redacting free text, got %+v (cl=%+v)", snap, snap.ControlLink)
	}
	hasCanonical, hasFallback := false, false
	for _, r := range snap.DegradedReasons {
		if r == "inbound_listener_isolated" {
			hasCanonical = true
		}
		if r == "unknown_degraded_reason" {
			hasFallback = true
		}
	}
	if !hasCanonical || !hasFallback {
		t.Fatalf("degraded_reasons must keep canonical code and map unknown text to unknown_degraded_reason, got %+v", snap.DegradedReasons)
	}
	if len(snap.Protocols) != 1 || !snap.Protocols[0].CapacityWaiting || snap.Protocols[0].RecoveryPhase != "unknown" {
		t.Fatalf("protocol capacity/recovery sanitization mismatch: %+v", snap.Protocols)
	}

	// 2. GET /api/v1/nodes/{id} also strips query params and free-text error markers.
	detailReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d", node.ID), nil)
	detailReq.Header.Set("Authorization", "Bearer "+token)
	detailRec := httptest.NewRecorder()
	h.NodeDetailHandler(detailRec, detailReq)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("GET detail status=%d body=%s", detailRec.Code, detailRec.Body.String())
	}
	rawDetail := detailRec.Body.String()
	for _, forbidden := range []string{markerURL, markerLastErr, markerDegraded, markerEvent, markerPhase} {
		if strings.Contains(rawDetail, forbidden) {
			t.Fatalf("node detail response leaked %q: %s", forbidden, rawDetail)
		}
	}

	// 3. Authenticated logged-in NON-ADMIN user MUST be rejected with 403 Forbidden.
	regularUser := model.User{AccountName: "RegularUser", Email: "regular-audit4@example.com", Password: "hashed-password", Status: "active", IsAdmin: false}
	if err := h.db.Create(&regularUser).Error; err != nil {
		t.Fatal(err)
	}
	regularToken, _, err := h.issueToken(authClaims{UserID: regularUser.ID, Email: regularUser.Email})
	if err != nil {
		t.Fatal(err)
	}
	nonAdminReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics", node.ID), nil)
	nonAdminReq.Header.Set("Authorization", "Bearer "+regularToken)
	nonAdminRec := httptest.NewRecorder()
	h.NodeRuntimeDiagnosticsHandler(nonAdminRec, nonAdminReq)
	if nonAdminRec.Code != http.StatusForbidden {
		t.Fatalf("authenticated non-admin diagnostics request must return 403 Forbidden, got %d body=%s", nonAdminRec.Code, nonAdminRec.Body.String())
	}
}

// Exercise transitions through the real reverse control session and both read
// paths. No operator diagnosis precedes the first automatic missing sample.
func TestIssue86EvidenceTransitions(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	land := model.Node{Name: "remote", Address: "198.51.100.70", Region: "HK", Config: "{}", IsEnabled: true, LifecycleStatus: "active"}
	if err := h.db.Create(&land).Error; err != nil {
		t.Fatal(err)
	}
	endpoint := model.ProtocolEndpoint{NodeID: land.ID, Name: "remote", Address: land.Address, RuntimeKey: "remote86", ServiceKind: "listener", Protocol: "vless", Port: 443, IsActive: true}
	if err := h.db.Create(&endpoint).Error; err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	mode := "missing"
	set := func(m string) { mu.Lock(); mode = m; mu.Unlock() }
	node, cleanup := setupIssue86NodeAndWS(t, h, model.Node{Name: "ix-transitions", Address: "198.51.100.71", Region: "SZ", IsEnabled: true, LifecycleStatus: "active"}, func() (map[string]any, time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		if mode == "timeout" {
			return nil, 0
		}
		data := map[string]any{"core_instance_id": "transition", "healthy": mode != "missing", "control_link": map[string]any{"phase": "CUSTOM_PHASE_TEST"}}
		if mode != "legacy" {
			data["inbound_listeners"] = []map[string]any{{"tag": "entry-801", "protocol": "direct", "transport": "tcp+udp", "listen_port": 25001, "ready": mode != "missing", "state": mode}}
		}
		return data, 0
	}, []map[string]any{{"tag": "entry-801", "listen_port": 25001, "protocol": "direct", "udp_enabled": true}})
	defer cleanup()
	id := uint(801)
	entry := model.ProtocolEndpoint{NodeID: node.ID, Name: "A", Address: node.Address, RuntimeKey: "local86", ServiceKind: "forward", DeploymentMode: "managed", ForwardNetwork: "tcp+udp", Port: 25001, ParentProtocolID: &endpoint.ID, LegacyEntryID: &id, IsActive: true}
	if err := h.db.Create(&entry).Error; err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/nodes/%d", node.ID)
	call := func(handler http.HandlerFunc, method, url, body string, out any) {
		t.Helper()
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+f.token)
		rec := httptest.NewRecorder()
		handler(rec, req)
		env := struct {
			Data any `json:"data"`
		}{out}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || rec.Code != 200 {
			t.Fatalf("%s %d: %v", url, rec.Code, err)
		}
	}
	post := func(m string, external bool) nodeDiagnosticSnapshot {
		t.Helper()
		set(m)
		var snap nodeDiagnosticSnapshot
		call(h.NodeRuntimeDiagnosticsHandler, "POST", path+"/diagnostics", fmt.Sprintf(`{"include_external_probe":%t}`, external), &snap)
		return snap
	}
	check := func(step string, valid func(*nodeRuntimeHealthSummary, string) bool) {
		t.Helper()
		var detail nodeDetailItem
		var page struct{ Items []nodeListItem }
		call(h.NodeDetailHandler, "GET", path, "", &detail)
		call(h.NodeListHandler, "GET", "/api/v1/nodes?paged=true&offset=0&limit=20", "", &page)
		rows := []nodeListItem{detail.nodeListItem}
		for _, row := range page.Items {
			if row.ID == node.ID {
				rows = append(rows, row)
			}
		}
		if len(rows) != 2 {
			t.Fatal("node missing from list")
		}
		for i, row := range rows {
			if row.ControlLinkPhase != "unknown" {
				t.Errorf("%s read %d: phase %q", step, i, row.ControlLinkPhase)
			}
			if row.RuntimeHealth == nil || row.KernelState == nil || !valid(row.RuntimeHealth, row.KernelState.Status) {
				t.Errorf("%s read %d: runtime=%+v kernel=%+v", step, i, row.RuntimeHealth, row.KernelState)
			}
		}
	}
	session := h.controlLinkHub().Get(node.ID)
	for deadline := time.Now().Add(4 * time.Second); !session.HasHealth(); {
		if time.Now().After(deadline) {
			t.Fatal("initial health not received")
		}
		time.Sleep(10 * time.Millisecond)
	}
	check("automatic missing", func(r *nodeRuntimeHealthSummary, k string) bool { return r.Status == "error" && k == "degraded" })
	initial := session.Status().HealthUpdatedAt
	if s := post("timeout", false); s.Reason != "health_timeout" || s.LastAnomalyAt == nil || !s.LastAnomalyAt.Equal(*initial) {
		t.Errorf("automatic alarm lost: %+v", s)
	}
	check("timeout after missing", func(r *nodeRuntimeHealthSummary, k string) bool {
		return k == "degraded" && r.LastAnomalyAt != nil && r.LastAnomalyAt.Equal(*initial)
	})
	post("missing", false)
	set("ready")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	health, err := session.Client().HealthContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	session.RecordHealth(health, false)
	check("automatic recovery", func(r *nodeRuntimeHealthSummary, k string) bool { return r.Status == "healthy" && k == "healthy" })
	for _, m := range []string{"timeout", "legacy"} {
		if s := post(m, false); s.Status != "unknown" || s.LastAnomalyAt != nil {
			t.Errorf("recovered alarm returned: %+v", s)
		}
		check(m+" after recovery", func(r *nodeRuntimeHealthSummary, k string) bool {
			return r.Status == "unknown" && k == "unknown" && r.LastAnomalyAt == nil
		})
	}
	calls := 0
	h.externalTCPProbe = func(context.Context, string, int) (time.Duration, error) {
		calls++
		if calls == 1 {
			return time.Millisecond, errors.New("unreachable")
		}
		return time.Millisecond, nil
	}
	failed := post("ready", true)
	if failed.ExternalProbe == nil || failed.ExternalProbe.FailedCount != 1 {
		t.Fatal("expected failed probe")
	}
	skipped := post("missing", true)
	if skipped.ExternalProbe == nil || skipped.ExternalProbe.SkippedCount != 1 {
		t.Fatal("expected skipped probe")
	}
	post("ready", false)
	check("skipped probe", func(r *nodeRuntimeHealthSummary, k string) bool {
		return k == "degraded" && r.ExternalProbe != nil && r.ExternalProbe.FailedCount == 1 && r.ExternalProbe.CheckedAt != nil && r.ExternalProbe.CheckedAt.Equal(*failed.ExternalProbe.CheckedAt)
	})
	if calls != 1 {
		t.Fatalf("unexpected probes: %d", calls)
	}
	post("ready", true)
	check("successful reprobe", func(r *nodeRuntimeHealthSummary, k string) bool {
		return k == "healthy" && r.ExternalProbe != nil && r.ExternalProbe.ReachableCount == 1
	})
	if err := h.db.Model(&entry).Update("port", 25002).Error; err != nil {
		t.Fatal(err)
	}
	check("same tag, different port", func(r *nodeRuntimeHealthSummary, k string) bool {
		return r.TotalCount == 1 && r.Status != "healthy" && k != "healthy" && r.ExternalProbe == nil
	})
	if err := h.db.Model(&entry).Update("port", 25001).Error; err != nil {
		t.Fatal(err)
	}
	post("ready", false)
	if err := h.db.Model(&entry).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	check("disabled", func(r *nodeRuntimeHealthSummary, k string) bool {
		return r.TotalCount == 0 && r.Status != "healthy" && k != "healthy" && r.ExternalProbe == nil
	})
}

func TestIssue86ForwardingNotReady(t *testing.T) {
	targets := []networkcap.NodeDiagnosticEndpoint{{NodeID: 1, InboundTag: "entry-1", ServiceKind: "forward", Transport: "tcp", Port: 25001}}
	yes, no := true, false
	health := zeroadapter.ControlHealth{CoreInstanceID: "core", Healthy: &yes, ForwardingReady: &no, InboundListeners: []zeroadapter.ControlInboundListenerHealth{{Tag: "entry-1", Transport: "tcp", ListenPort: 25001, Ready: &yes, State: "ready"}}}
	for _, reasons := range [][]string{nil, {"metadata_budget_exhausted", "inbound_capacity_waiting:PRIVATE_TAG"}} {
		health.DegradedReasons = reasons
		snap := controlDiagnostic(1, targets, health, time.Now())
		if snap.Status != "degraded" || snap.Protocols[0].Status != "healthy" || !strings.Contains(snap.Summary, "转发未就绪") || snap.NextStep == "" {
			t.Fatalf("listener readiness masked forwarding failure: %+v", snap)
		}
		if reasons != nil && strings.Join(snap.DegradedReasons, ",") != "metadata_budget_exhausted,inbound_capacity_waiting" {
			t.Fatalf("unsafe or lost reason: %v", snap.DegradedReasons)
		}
	}
}

func TestIssue86MixedExternalProbeTargets(t *testing.T) {
	hub := newZeroControlLinkHub()
	now := time.Now().UTC()
	targets := []networkcap.NodeDiagnosticEndpoint{
		{NodeID: 1, InboundTag: "entry-1", Port: 25001, PublicPort: 35001, Transport: "tcp"},
		{NodeID: 1, InboundTag: "entry-2", Port: 25002, Transport: "tcp"},
	}
	const host = "example.test"
	record := func(at time.Time, a, b string) {
		snap := newNodeDiagnosticSnapshotFromTargets(1, targets, at)
		snap.host = host
		for i, status := range []string{a, b} {
			snap.Protocols[i].ExternalProbe = &nodeExternalProbeResult{Status: status, CheckedAt: &at}
		}
		hub.RecordDiagnostic(&snap, zeroControlLinkStatus{}, true)
	}
	record(now, "failed", "failed")
	later := now.Add(time.Second)
	targets[0].Name = "renamed"
	record(later, "skipped", "reachable")
	_, cache := hub.diagnosticEvidence(1, host)
	snap := newNodeDiagnosticSnapshotFromTargets(1, targets, later)
	for i := range snap.Protocols {
		snap.Protocols[i].Status = nodeDiagnosticHealthy
	}
	applyIndependentExternalProbe(&snap, cache, true)
	if snap.ExternalProbe == nil || snap.ExternalProbe.FailedCount != 1 || snap.ExternalProbe.ReachableCount != 1 || snap.Protocols[0].Reason != "external_probe_failed" || !snap.Protocols[0].ExternalProbe.CheckedAt.Equal(now) || !snap.Protocols[1].ExternalProbe.CheckedAt.Equal(later) {
		t.Fatalf("mixed results lost per-target evidence: %+v", snap)
	}
	if cached, other := hub.diagnosticEvidence(1, "changed.example.test"); cached != nil || len(other.byTarget) > 0 {
		t.Fatal("reused probe for different host")
	}
	for _, change := range []func(*networkcap.NodeDiagnosticEndpoint){
		func(t *networkcap.NodeDiagnosticEndpoint) { t.PublicPort++ },
		func(t *networkcap.NodeDiagnosticEndpoint) { t.Transport = "tcp+udp" },
		func(t *networkcap.NodeDiagnosticEndpoint) { t.PendingPublish = true },
	} {
		changed := targets[0]
		change(&changed)
		if _, ok := cache.byTarget[probeTarget(changed)]; ok || snap.matches(1, []networkcap.NodeDiagnosticEndpoint{changed, targets[1]}) {
			t.Fatal("reused evidence for changed target")
		}
	}
}

// Core v0.0.3-dev.202612231338 reports aggregate counts. Later builds
// may name individual tags. Keep one safe code for each operator action.
func TestIssue86CoreDegradedReasonCompatibility(t *testing.T) {
	got := sanitizeDegradedReasons([]string{"missing_inbounds:2", "isolated_inbounds:1", "isolated_components:1", "pending_resource_cleanup", "inbound_capacity_waiting:PRIVATE_TAG"})
	if strings.Join(got, ",") != "inbound_listener_missing,inbound_listener_isolated,isolated_components,pending_cleanup,inbound_capacity_waiting" {
		t.Fatalf("unexpected Core reason mapping: %v", got)
	}
	if got := sanitizeDegradedReasons([]string{"inbound_missing:PRIVATE_TAG", "missing_inbounds:2"}); len(got) != 1 || got[0] != "inbound_listener_missing" {
		t.Fatalf("duplicate or unsafe missing-listener reason: %v", got)
	}
}
