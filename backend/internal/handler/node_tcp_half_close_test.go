package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func setupNodeWithControlLink(
	t *testing.T,
	f orderFixture,
	name string,
	features []string,
	probeHandler func(params map[string]any) (ok bool, result map[string]any, errObj map[string]any),
) (model.Node, *atomic.Int32, *[]map[string]any, func()) {
	t.Helper()
	h := f.h
	rawKey := "zero-hc-secret-" + name
	encKey, err := h.credentialCipher.Encrypt(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	node := model.Node{
		Name:                 name,
		Region:               "CN-GD",
		Address:              "198.51.100.89",
		Config:               "{}",
		IsEnabled:            true,
		NodeCredential:       encKey,
		NodeCredentialPrefix: "zero-hc-secr",
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	h.invalidateZeroEventCredential(node.ID)

	server := httptest.NewServer(http.HandlerFunc(h.ZeroControlLinkWSHandler))
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/zero/control/ws"
	headers := http.Header{
		"Authorization":    {"Bearer " + rawKey},
		"X-Zero-Source-Id": {fmt.Sprintf("node-%d", node.ID)},
		"X-Zero-Api-Id":    {"zero.api.v2"},
	}
	kernelConn, resp, err := websocket.DefaultDialer.Dial(wsURL, headers)
	if err != nil {
		server.Close()
		t.Fatalf("dial control link failed: resp=%+v err=%v", resp, err)
	}

	var probeCalls atomic.Int32
	var mu sync.Mutex
	var capturedParams []map[string]any
	var capFeatures = append([]string(nil), features...)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_, raw, readErr := kernelConn.ReadMessage()
			if readErr != nil {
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
			switch {
			case req.Type == "query" && req.Request["capabilities"] != nil:
				reply["result"] = map[string]any{
					"capabilities": map[string]any{
						"api_id":         "zero.api.v2",
						"schema_id":      "zero.capabilities.v1",
						"features":       capFeatures,
						"build_features": []string{"diagnostic_tcp_half_close_v1"},
						"protocols":      []any{},
					},
				}
			case req.Type == "query" && req.Request["health"] != nil:
				reply["result"] = map[string]any{
					"health": map[string]any{
						"core_instance_id": "core-hc-" + name,
						"engine_build_id":  "0.2.0-dev",
						"healthy":          true,
					},
				}
			case req.Type == "command" && req.Method == zeroadapter.DiagnosticTCPHalfCloseMethod:
				probeCalls.Add(1)
				mu.Lock()
				copied := map[string]any{}
				for k, v := range req.Params {
					copied[k] = v
				}
				capturedParams = append(capturedParams, copied)
				mu.Unlock()
				if probeHandler != nil {
					ok, res, errObj := probeHandler(req.Params)
					reply["ok"] = ok
					if ok {
						reply["result"] = res
					} else {
						reply["error"] = errObj
					}
				}
			default:
				reply["ok"] = false
				reply["error"] = map[string]any{"code": "unknown_method", "message": "unexpected method"}
			}
			if err := kernelConn.WriteJSON(reply); err != nil {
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
		_ = kernelConn.Close()
		server.Close()
		t.Fatal("control link session did not register in time")
	}

	cleanup := func() {
		_ = kernelConn.Close()
		<-done
		server.Close()
	}
	return node, &probeCalls, &capturedParams, cleanup
}

func TestNodeTCPHalfCloseOverSSHControlSocketChecksCapabilityFirst(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	now := time.Now().UTC()
	encPass, err := h.credentialCipher.Encrypt("ssh-secret")
	if err != nil {
		t.Fatal(err)
	}
	node := model.Node{
		Name:                  "ssh-only-node",
		Region:                "CN",
		Address:               "198.51.100.90",
		Config:                "{}",
		IsEnabled:             true,
		SSHHost:               "198.51.100.90",
		SSHPort:               22,
		SSHUser:               "root",
		SSHPwd:                encPass,
		SSHHostKeyFingerprint: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		SSHVerifiedAt:         &now,
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}

	serverConn, clientConn := net.Pipe()
	probeCalled := false
	go func() {
		defer serverConn.Close()
		dec := json.NewDecoder(serverConn)
		enc := json.NewEncoder(serverConn)
		for {
			var req struct {
				ID      any                        `json:"id"`
				Type    string                     `json:"type"`
				Method  string                     `json:"method"`
				Request map[string]json.RawMessage `json:"request"`
			}
			if err := dec.Decode(&req); err != nil {
				return
			}
			if req.Type == "query" && req.Request["capabilities"] != nil {
				_ = enc.Encode(map[string]any{
					"api_id":  "zero.api.v2",
					"version": "0.1.9",
					"id":      req.ID,
					"ok":      true,
					"result": map[string]any{
						"capabilities": map[string]any{
							"api_id":   "zero.api.v2",
							"features": []string{},
						},
					},
				})
				continue
			}
			if req.Type == "command" && req.Method == zeroadapter.DiagnosticTCPHalfCloseMethod {
				probeCalled = true
				return
			}
		}
	}()

	h.openNodeControlSocket = func(ctx context.Context, n model.Node) (net.Conn, func(), error) {
		return clientConn, func() {
			_ = clientConn.Close()
			_ = serverConn.Close()
		}, nil
	}
	defer func() { h.openNodeControlSocket = nil }()

	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics/tcp-half-close", node.ID), bytes.NewBufferString(`{"target_tag":"endpoint-1-egress"}`))
	req.Header.Set("Authorization", "Bearer "+f.token)
	rec := httptest.NewRecorder()
	h.NodeTCPHalfCloseProbeHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ssh legacy probe status=%d body=%s", rec.Code, rec.Body.String())
	}
	if probeCalled {
		t.Fatal("SSH path must not invoke diagnostics.probe_tcp_half_close when capabilities lacks diagnostic_tcp_half_close_v1")
	}
	var env struct {
		Data nodeTCPHalfCloseProbeResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Data.Source != "ssh_control_socket" || env.Data.CapabilitySupported || env.Data.Presentation.Title != tcpHalfCloseUnsupportedTitle {
		t.Fatalf("unexpected SSH legacy response: %+v", env.Data)
	}
}

func TestNodeTCPHalfCloseOptionsListsConcreteMembersAndChecksCapability(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	if err := h.db.Create(&model.Installation{ID: 1, SiteURL: "https://panel.example.com"}).Error; err != nil {
		t.Fatal(err)
	}

	node, _, _, cleanup := setupNodeWithControlLink(t, f, "ix-04", []string{zeroadapter.DiagnosticTCPHalfCloseCapability}, nil)
	defer cleanup()

	poolJSON := `{
		"outbounds": [
			{"tag": "hk-01", "protocol": {"type": "shadowsocks"}},
			{"tag": "jp-02", "protocol": {"type": "vless"}},
			{"tag": "drop-all", "protocol": {"type": "block"}}
		],
		"outbound_groups": [
			{"tag": "auto", "type": "urltest", "outbounds": ["hk-01", "jp-02"]},
			{"tag": "lb", "type": "load_balance", "outbounds": ["hk-01", "jp-02"]}
		],
		"target": "auto"
	}`
	encPool, err := h.credentialCipher.Encrypt(poolJSON)
	if err != nil {
		t.Fatal(err)
	}
	pool := model.NodeProxyPool{NodeID: node.ID, Name: "粤港专线池", Config: encPool}
	if err := h.db.Create(&pool).Error; err != nil {
		t.Fatal(err)
	}

	encServer, err := h.credentialCipher.Encrypt(`{"type":"vless","users":[]}`)
	if err != nil {
		t.Fatal(err)
	}
	ep1 := model.ProtocolEndpoint{
		NodeID:            node.ID,
		Name:              "VLESS 入口",
		RuntimeKey:        "hc-vless-1",
		Protocol:          "vless",
		Port:              8443,
		IsActive:          true,
		ServerConfig:      encServer,
		ClientConfig:      "{}",
		OptionalConfig:    "{}",
		Tags:              "[]",
		EgressProxyPoolID: &pool.ID,
	}
	if err := h.db.Create(&ep1).Error; err != nil {
		t.Fatal(err)
	}

	encEgress, err := h.credentialCipher.Encrypt(`{"type":"trojan","server":"203.0.113.10","port":443}`)
	if err != nil {
		t.Fatal(err)
	}
	ep2 := model.ProtocolEndpoint{
		NodeID:         node.ID,
		Name:           "Trojan 独立出站",
		RuntimeKey:     "hc-trojan-2",
		Protocol:       "trojan",
		Port:           8444,
		IsActive:       true,
		ServerConfig:   encServer,
		ClientConfig:   "{}",
		OptionalConfig: "{}",
		Tags:           "[]",
		EgressConfig:   encEgress,
	}
	if err := h.db.Create(&ep2).Error; err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d/diagnostics/tcp-half-close/options", node.ID), nil)
	req.Header.Set("Authorization", "Bearer "+f.token)
	rec := httptest.NewRecorder()
	h.NodeTCPHalfCloseOptionsHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("options status=%d body=%s", rec.Code, rec.Body.String())
	}

	var env struct {
		Data nodeTCPHalfCloseOptionsResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if !env.Data.Capability.Supported || env.Data.Capability.Status != "supported" || env.Data.Capability.Source != "control_link" {
		t.Fatalf("unexpected capability: %+v", env.Data.Capability)
	}
	tags := map[string]bool{}
	for _, opt := range env.Data.Outbounds {
		tags[opt.Tag] = true
	}
	if !tags[fmt.Sprintf("pool-%d/hk-01", pool.ID)] || !tags[fmt.Sprintf("pool-%d/jp-02", pool.ID)] || !tags[fmt.Sprintf("endpoint-%d-egress", ep2.ID)] {
		t.Fatalf("expected concrete outbound members in options, got %+v", env.Data.Outbounds)
	}
	if tags[fmt.Sprintf("pool-%d/auto", pool.ID)] || tags[fmt.Sprintf("pool-%d/lb", pool.ID)] || tags[fmt.Sprintf("pool-%d/drop-all", pool.ID)] {
		t.Fatalf("groups and block outbounds must be excluded from concrete outbound options: %+v", env.Data.Outbounds)
	}
}

func TestNodeTCPHalfCloseLegacyKernelNeverProbesOrFallsBack(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	if err := h.db.Create(&model.Installation{ID: 1, SiteURL: "https://panel.example.com"}).Error; err != nil {
		t.Fatal(err)
	}

	// Even when build_features mentions diagnostic_tcp_half_close_v1, missing it
	// from capabilities.features MUST be treated as unsupported without calling
	// diagnostics.probe_tcp_half_close or falling back to external probes.
	externalProbed := false
	h.externalTCPProbe = func(ctx context.Context, address string, port int) (time.Duration, error) {
		externalProbed = true
		return 0, nil
	}

	node, probeCalls, _, cleanup := setupNodeWithControlLink(t, f, "legacy-node", []string{"control.connect.v1"}, nil)
	defer cleanup()

	// Check options endpoint first.
	optReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d/diagnostics/tcp-half-close/options", node.ID), nil)
	optReq.Header.Set("Authorization", "Bearer "+f.token)
	optRec := httptest.NewRecorder()
	h.NodeTCPHalfCloseOptionsHandler(optRec, optReq)
	if optRec.Code != http.StatusOK {
		t.Fatalf("options status=%d body=%s", optRec.Code, optRec.Body.String())
	}
	var optEnv struct {
		Data nodeTCPHalfCloseOptionsResponse `json:"data"`
	}
	if err := json.Unmarshal(optRec.Body.Bytes(), &optEnv); err != nil {
		t.Fatal(err)
	}
	if optEnv.Data.Capability.Supported || optEnv.Data.Capability.Status != "unsupported" || optEnv.Data.Capability.Summary != tcpHalfCloseUnsupportedTitle {
		t.Fatalf("unexpected legacy options capability: %+v", optEnv.Data.Capability)
	}

	// Direct POST must ALSO check capability and refuse to probe or fall back.
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics/tcp-half-close", node.ID), bytes.NewBufferString(`{"target_tag":"pool-1/hk-01"}`))
	req.Header.Set("Authorization", "Bearer "+f.token)
	rec := httptest.NewRecorder()
	h.NodeTCPHalfCloseProbeHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy probe status=%d body=%s", rec.Code, rec.Body.String())
	}
	if probeCalls.Load() != 0 {
		t.Fatalf("legacy kernel must not receive diagnostics.probe_tcp_half_close call, got %d", probeCalls.Load())
	}
	if externalProbed {
		t.Fatal("legacy kernel must never fall back to external TCP/URL speed probes")
	}

	var env struct {
		Data nodeTCPHalfCloseProbeResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Data.CapabilitySupported || env.Data.Result.Verdict != "inconclusive" || env.Data.Result.FailureStage != "capability" || env.Data.Result.ErrorCode != "unsupported_kernel" {
		t.Fatalf("unexpected legacy probe result: %+v", env.Data)
	}
	if env.Data.Presentation.Title != tcpHalfCloseUnsupportedTitle || env.Data.Presentation.VerdictLabel != "无法判定" {
		t.Fatalf("unexpected legacy presentation: %+v", env.Data.Presentation)
	}
}

func TestNodeTCPHalfCloseProbeMatrixAndStrictParameterPassthrough(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	if err := h.db.Create(&model.Installation{ID: 1, SiteURL: "https://panel.example.com"}).Error; err != nil {
		t.Fatal(err)
	}

	var nextResponse map[string]any
	node, _, capturedParams, cleanup := setupNodeWithControlLink(
		t,
		f,
		"matrix-node",
		[]string{zeroadapter.DiagnosticTCPHalfCloseCapability},
		func(params map[string]any) (bool, map[string]any, map[string]any) {
			return true, nextResponse, nil
		},
	)
	defer cleanup()

	// Validation: empty / whitespace target_tag rejected with 400.
	badReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics/tcp-half-close", node.ID), bytes.NewBufferString(`{"target_tag":"  "}`))
	badReq.Header.Set("Authorization", "Bearer "+f.token)
	badRec := httptest.NewRecorder()
	h.NodeTCPHalfCloseProbeHandler(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for blank target_tag, got %d body=%s", badRec.Code, badRec.Body.String())
	}

	cases := []struct {
		name              string
		body              string
		zeroResult        map[string]any
		wantVerdict       string
		wantVerdictLabel  string
		wantTitleContains string
		wantStageLabel    string
	}{
		{
			name: "passed and strips injected extra caller parameters",
			body: `{"target_tag":" pool-1/hk-01 ","probe_target":"evil.invalid:80","url":"https://evil.invalid","payload":"custom"}`,
			zeroResult: map[string]any{
				"protocol":                            zeroadapter.DiagnosticTCPHalfCloseProtocol,
				"target_tag":                          "pool-1/hk-01",
				"actual_outbound_tag":                 "pool-1/hk-01",
				"probe_target":                        "10.0.0.10:18080",
				"verdict":                             "passed",
				"terminal_status":                     "succeeded",
				"affects_policy_selection":            false,
				"affects_outbound_health":             false,
				"bypasses_outbound_health_quarantine": true,
				"completed_at_unix_ms":                1798470000123,
				"duration_ms":                         42,
				"control":                             map[string]any{"status": "passed", "latency_ms": 11, "bytes_sent": 59, "bytes_received": 63},
				"half_close":                          map[string]any{"status": "passed", "latency_ms": 19, "bytes_sent": 102, "bytes_received": 124},
			},
			wantVerdict:       "passed",
			wantVerdictLabel:  "通过",
			wantTitleContains: "通过",
			wantStageLabel:    "半关闭回包校验完成",
		},
		{
			name: "failed premature EOF after half-close FIN",
			body: `{"target_tag":"pool-1/hk-02"}`,
			zeroResult: map[string]any{
				"target_tag":          "pool-1/hk-02",
				"actual_outbound_tag": "pool-1/hk-02",
				"probe_target":        "10.0.0.10:18080",
				"verdict":             "failed",
				"terminal_status":     "failed",
				"failure_stage":       "half_close_read",
				"error_code":          "premature_eof",
				"control":             map[string]any{"status": "passed", "latency_ms": 10, "bytes_sent": 59, "bytes_received": 63},
				"half_close":          map[string]any{"status": "failed", "eof_before_response": true, "stage": "half_close_read", "error_code": "premature_eof"},
			},
			wantVerdict:       "failed",
			wantVerdictLabel:  "未通过",
			wantTitleContains: "提前断流",
			wantStageLabel:    "半关闭等待回包阶段",
		},
		{
			name: "failed timeout after half-close FIN",
			body: `{"target_tag":"pool-1/hk-03"}`,
			zeroResult: map[string]any{
				"target_tag":          "pool-1/hk-03",
				"actual_outbound_tag": "pool-1/hk-03",
				"probe_target":        "10.0.0.10:18080",
				"verdict":             "failed",
				"terminal_status":     "failed",
				"failure_stage":       "half_close_read",
				"error_code":          "probe_timeout",
				"control":             map[string]any{"status": "passed", "latency_ms": 10, "bytes_sent": 59, "bytes_received": 63},
				"half_close":          map[string]any{"status": "failed", "timed_out": true, "stage": "half_close_read", "error_code": "probe_timeout"},
			},
			wantVerdict:       "failed",
			wantVerdictLabel:  "未通过",
			wantTitleContains: "等待回包超时",
			wantStageLabel:    "半关闭等待回包阶段",
		},
		{
			name: "failed early response before FIN",
			body: `{"target_tag":"pool-1/hk-04"}`,
			zeroResult: map[string]any{
				"target_tag":          "pool-1/hk-04",
				"actual_outbound_tag": "pool-1/hk-04",
				"probe_target":        "10.0.0.10:18080",
				"verdict":             "failed",
				"terminal_status":     "failed",
				"failure_stage":       "half_close_before_fin",
				"error_code":          "early_response",
				"control":             map[string]any{"status": "passed", "latency_ms": 12, "bytes_sent": 59, "bytes_received": 63},
				"half_close":          map[string]any{"status": "failed", "early_response_detected": true, "stage": "half_close_before_fin", "error_code": "early_response"},
			},
			wantVerdict:       "failed",
			wantVerdictLabel:  "未通过",
			wantTitleContains: "提前响应",
			wantStageLabel:    "写端关闭前守卫窗口",
		},
		{
			name: "inconclusive ordinary control timeout (distinguished from half_close_read timeout)",
			body: `{"target_tag":"pool-1/hk-05"}`,
			zeroResult: map[string]any{
				"target_tag":          "pool-1/hk-05",
				"actual_outbound_tag": "pool-1/hk-05",
				"probe_target":        "10.0.0.10:18080",
				"verdict":             "inconclusive",
				"terminal_status":     "inconclusive",
				"failure_stage":       "control_read",
				"error_code":          "probe_timeout",
				"control":             map[string]any{"status": "failed", "stage": "control_read", "error_code": "probe_timeout"},
				"half_close":          map[string]any{"status": "skipped"},
			},
			wantVerdict:       "inconclusive",
			wantVerdictLabel:  "无法判定",
			wantTitleContains: "普通对照请求等待回包超时",
			wantStageLabel:    "普通对照回包阶段",
		},
		{
			name: "inconclusive missing controlled target",
			body: `{"target_tag":"pool-1/hk-06"}`,
			zeroResult: map[string]any{
				"target_tag":      "pool-1/hk-06",
				"verdict":         "inconclusive",
				"terminal_status": "inconclusive",
				"failure_stage":   "configuration",
				"error_code":      "target_not_configured",
				"control":         map[string]any{"status": "skipped"},
				"half_close":      map[string]any{"status": "skipped"},
			},
			wantVerdict:       "inconclusive",
			wantVerdictLabel:  "无法判定",
			wantTitleContains: "未配置受控测试目标",
			wantStageLabel:    "受控目标配置检查",
		},
	}

	for idx, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			nextResponse = tc.zeroResult
			req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics/tcp-half-close", node.ID), bytes.NewBufferString(tc.body))
			req.Header.Set("Authorization", "Bearer "+f.token)
			rec := httptest.NewRecorder()
			h.NodeTCPHalfCloseProbeHandler(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			var env struct {
				Data nodeTCPHalfCloseProbeResponse `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatal(err)
			}
			if env.Data.Source != "control_link" || !env.Data.CapabilitySupported {
				t.Fatalf("unexpected source/capability: %+v", env.Data)
			}
			if env.Data.Result.Verdict != tc.wantVerdict || env.Data.Presentation.VerdictLabel != tc.wantVerdictLabel {
				t.Fatalf("verdict mismatch: got %+v", env.Data.Presentation)
			}
			if !strings.Contains(env.Data.Presentation.Title, tc.wantTitleContains) {
				t.Fatalf("expected title containing %q, got %q", tc.wantTitleContains, env.Data.Presentation.Title)
			}
			if env.Data.Presentation.StageLabel != tc.wantStageLabel {
				t.Fatalf("expected stage_label %q, got %q", tc.wantStageLabel, env.Data.Presentation.StageLabel)
			}
			if idx == 0 {
				sent := (*capturedParams)[0]
				if len(sent) != 1 || sent["target_tag"] != "pool-1/hk-01" {
					t.Fatalf("only sanitized target_tag may be forwarded to Zero, got %#v", sent)
				}
			}
		})
	}
}

func TestNodeTCPHalfCloseOverSSHControlSocketSupportedAndAdminGuard(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	now := time.Now().UTC()
	encPass, err := h.credentialCipher.Encrypt("ssh-secret")
	if err != nil {
		t.Fatal(err)
	}
	node := model.Node{
		Name:                  "ssh-supported-node",
		Region:                "CN",
		Address:               "198.51.100.91",
		Config:                "{}",
		IsEnabled:             true,
		SSHHost:               "198.51.100.91",
		SSHPort:               22,
		SSHUser:               "root",
		SSHPwd:                encPass,
		SSHHostKeyFingerprint: "SHA256:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB",
		SSHVerifiedAt:         &now,
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}

	// Unauthenticated request rejected.
	unauthReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics/tcp-half-close", node.ID), bytes.NewBufferString(`{"target_tag":"endpoint-1-egress"}`))
	unauthRec := httptest.NewRecorder()
	h.NodeTCPHalfCloseProbeHandler(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", unauthRec.Code)
	}

	serverConn, clientConn := net.Pipe()
	var forwardedTarget string
	go func() {
		defer serverConn.Close()
		dec := json.NewDecoder(serverConn)
		enc := json.NewEncoder(serverConn)
		for {
			var req struct {
				ID      any                        `json:"id"`
				Type    string                     `json:"type"`
				Method  string                     `json:"method"`
				Params  map[string]any             `json:"params"`
				Request map[string]json.RawMessage `json:"request"`
			}
			if err := dec.Decode(&req); err != nil {
				return
			}
			if req.Type == "query" && req.Request["capabilities"] != nil {
				_ = enc.Encode(map[string]any{
					"api_id":  "zero.api.v2",
					"version": "0.2.0-dev",
					"id":      req.ID,
					"ok":      true,
					"result": map[string]any{
						"capabilities": map[string]any{
							"api_id":   "zero.api.v2",
							"features": []string{zeroadapter.DiagnosticTCPHalfCloseCapability},
						},
					},
				})
				continue
			}
			if req.Type == "command" && req.Method == zeroadapter.DiagnosticTCPHalfCloseMethod {
				forwardedTarget, _ = req.Params["target_tag"].(string)
				_ = enc.Encode(map[string]any{
					"api_id":  "zero.api.v2",
					"version": "0.2.0-dev",
					"id":      req.ID,
					"ok":      true,
					"result": map[string]any{
						"target_tag":                          forwardedTarget,
						"actual_outbound_tag":                 forwardedTarget,
						"probe_target":                        "10.0.0.10:18080",
						"verdict":                             "passed",
						"terminal_status":                     "succeeded",
						"affects_policy_selection":            false,
						"affects_outbound_health":             false,
						"bypasses_outbound_health_quarantine": true,
						"duration_ms":                         35,
					},
				})
				return
			}
		}
	}()

	h.openNodeControlSocket = func(ctx context.Context, n model.Node) (net.Conn, func(), error) {
		return clientConn, func() {
			_ = clientConn.Close()
			_ = serverConn.Close()
		}, nil
	}
	defer func() { h.openNodeControlSocket = nil }()

	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics/tcp-half-close", node.ID), bytes.NewBufferString(`{"target_tag":"endpoint-1-egress"}`))
	req.Header.Set("Authorization", "Bearer "+f.token)
	rec := httptest.NewRecorder()
	h.NodeTCPHalfCloseProbeHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ssh supported probe status=%d body=%s", rec.Code, rec.Body.String())
	}
	if forwardedTarget != "endpoint-1-egress" {
		t.Fatalf("unexpected forwarded target over SSH control socket: %q", forwardedTarget)
	}
	var env struct {
		Data nodeTCPHalfCloseProbeResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Data.Source != "ssh_control_socket" || !env.Data.CapabilitySupported || env.Data.Result.Verdict != "passed" || env.Data.Presentation.VerdictLabel != "通过" {
		t.Fatalf("unexpected SSH supported response: %+v", env.Data)
	}
}
