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
			{"tag": "HK IEPL 01", "protocol": {"type": "vless"}},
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
	if !tags[fmt.Sprintf("pool-%d/hk-01", pool.ID)] || !tags[fmt.Sprintf("pool-%d/jp-02", pool.ID)] || !tags[fmt.Sprintf("pool-%d/HK IEPL 01", pool.ID)] || !tags[fmt.Sprintf("endpoint-%d-egress", ep2.ID)] {
		t.Fatalf("expected concrete outbound members (including spaced tags) in options, got %+v", env.Data.Outbounds)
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

	// Validation: empty / whitespace-only or control-character target_tag rejected with 400.
	for _, invalidBody := range []string{
		`{"target_tag":"  "}`,
		`{"target_tag":"pool-1/hk\n01"}`,
		`{"target_tag":"pool-1/hk\t01"}`,
		`{"target_tag":"pool-1/hk\u000001"}`,
	} {
		badReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics/tcp-half-close", node.ID), bytes.NewBufferString(invalidBody))
		badReq.Header.Set("Authorization", "Bearer "+f.token)
		badRec := httptest.NewRecorder()
		h.NodeTCPHalfCloseProbeHandler(badRec, badReq)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid target_tag %s, got %d body=%s", invalidBody, badRec.Code, badRec.Body.String())
		}
	}

	cases := []struct {
		name                 string
		body                 string
		zeroResult           map[string]any
		wantForwardedTarget  string
		wantVerdict          string
		wantVerdictLabel     string
		wantTitleContains    string
		wantTitleNotContains []string
		wantStageLabel       string
	}{
		{
			name:                "passed and strips injected extra caller parameters",
			body:                `{"target_tag":" pool-1/hk-01 ","probe_target":"evil.invalid:80","url":"https://evil.invalid","payload":"custom"}`,
			wantForwardedTarget: "pool-1/hk-01",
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
			name:                "accepts legal outbound member tag containing spaces",
			body:                `{"target_tag":" pool-1/HK IEPL 01 "}`,
			wantForwardedTarget: "pool-1/HK IEPL 01",
			zeroResult: map[string]any{
				"protocol":            zeroadapter.DiagnosticTCPHalfCloseProtocol,
				"target_tag":          "pool-1/HK IEPL 01",
				"actual_outbound_tag": "pool-1/HK IEPL 01",
				"probe_target":        "10.0.0.10:18080",
				"verdict":             "passed",
				"terminal_status":     "succeeded",
				"control":             map[string]any{"status": "passed", "latency_ms": 9, "bytes_sent": 59, "bytes_received": 63},
				"half_close":          map[string]any{"status": "passed", "latency_ms": 14, "bytes_sent": 102, "bytes_received": 124},
			},
			wantVerdict:       "passed",
			wantVerdictLabel:  "通过",
			wantTitleContains: "通过",
			wantStageLabel:    "半关闭回包校验完成",
		},
		{
			name: "failed truncated_response with eof_before_response=true prioritizes stage+code over boolean",
			body: `{"target_tag":"pool-1/hk-trunc"}`,
			zeroResult: map[string]any{
				"target_tag":          "pool-1/hk-trunc",
				"actual_outbound_tag": "pool-1/hk-trunc",
				"probe_target":        "10.0.0.10:18080",
				"verdict":             "failed",
				"terminal_status":     "failed",
				"failure_stage":       "half_close_read",
				"error_code":          "truncated_response",
				"control":             map[string]any{"status": "passed", "latency_ms": 10, "bytes_sent": 59, "bytes_received": 63},
				"half_close": map[string]any{
					"status":              "failed",
					"bytes_sent":          102,
					"bytes_received":      24,
					"eof_before_response": true,
					"stage":               "half_close_read",
					"error_code":          "truncated_response",
				},
			},
			wantVerdict:          "failed",
			wantVerdictLabel:     "未通过",
			wantTitleContains:    "响应被截断",
			wantTitleNotContains: []string{"未收到回包", "提前断流"},
			wantStageLabel:       "半关闭等待回包阶段",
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
			name: "failed premature EOF before FIN keeps pre-FIN stage wording",
			body: `{"target_tag":"pool-1/hk-pre-eof"}`,
			zeroResult: map[string]any{
				"target_tag":          "pool-1/hk-pre-eof",
				"actual_outbound_tag": "pool-1/hk-pre-eof",
				"probe_target":        "10.0.0.10:18080",
				"verdict":             "failed",
				"terminal_status":     "failed",
				"failure_stage":       "half_close_before_fin",
				"error_code":          "premature_eof",
				"control":             map[string]any{"status": "passed", "latency_ms": 10, "bytes_sent": 59, "bytes_received": 63},
				"half_close":          map[string]any{"status": "failed", "eof_before_response": true, "stage": "half_close_before_fin", "error_code": "premature_eof"},
			},
			wantVerdict:          "failed",
			wantVerdictLabel:     "未通过",
			wantTitleContains:    "写端关闭前连接提前断开",
			wantTitleNotContains: []string{"半关闭后"},
			wantStageLabel:       "写端关闭前守卫窗口",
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
			name: "failed shutdown timeout distinguished from read timeout",
			body: `{"target_tag":"pool-1/hk-shutdown-to"}`,
			zeroResult: map[string]any{
				"target_tag":          "pool-1/hk-shutdown-to",
				"actual_outbound_tag": "pool-1/hk-shutdown-to",
				"probe_target":        "10.0.0.10:18080",
				"verdict":             "failed",
				"terminal_status":     "failed",
				"failure_stage":       "half_close_shutdown",
				"error_code":          "probe_timeout",
				"control":             map[string]any{"status": "passed", "latency_ms": 10, "bytes_sent": 59, "bytes_received": 63},
				"half_close":          map[string]any{"status": "failed", "timed_out": true, "stage": "half_close_shutdown", "error_code": "probe_timeout"},
			},
			wantVerdict:          "failed",
			wantVerdictLabel:     "未通过",
			wantTitleContains:    "写端关闭超时",
			wantTitleNotContains: []string{"等待回包超时"},
			wantStageLabel:       "半关闭写端关闭阶段",
		},
		{
			name: "inconclusive half_close_connect timeout distinguished from read timeout",
			body: `{"target_tag":"pool-1/hk-conn-to"}`,
			zeroResult: map[string]any{
				"target_tag":          "pool-1/hk-conn-to",
				"actual_outbound_tag": "pool-1/hk-conn-to",
				"probe_target":        "10.0.0.10:18080",
				"verdict":             "inconclusive",
				"terminal_status":     "inconclusive",
				"failure_stage":       "half_close_connect",
				"error_code":          "probe_timeout",
				"control":             map[string]any{"status": "passed", "latency_ms": 10, "bytes_sent": 59, "bytes_received": 63},
				"half_close":          map[string]any{"status": "failed", "timed_out": true, "stage": "half_close_connect", "error_code": "probe_timeout"},
			},
			wantVerdict:          "inconclusive",
			wantVerdictLabel:     "无法判定",
			wantTitleContains:    "半关闭二次建连超时",
			wantTitleNotContains: []string{"等待回包超时"},
			wantStageLabel:       "半关闭建连阶段",
		},
		{
			name: "inconclusive half_close_write timeout distinguished from read timeout",
			body: `{"target_tag":"pool-1/hk-write-to"}`,
			zeroResult: map[string]any{
				"target_tag":          "pool-1/hk-write-to",
				"actual_outbound_tag": "pool-1/hk-write-to",
				"probe_target":        "10.0.0.10:18080",
				"verdict":             "inconclusive",
				"terminal_status":     "inconclusive",
				"failure_stage":       "half_close_write",
				"error_code":          "probe_timeout",
				"control":             map[string]any{"status": "passed", "latency_ms": 10, "bytes_sent": 59, "bytes_received": 63},
				"half_close":          map[string]any{"status": "failed", "timed_out": true, "stage": "half_close_write", "error_code": "probe_timeout"},
			},
			wantVerdict:          "inconclusive",
			wantVerdictLabel:     "无法判定",
			wantTitleContains:    "半关闭发送请求超时",
			wantTitleNotContains: []string{"等待回包超时"},
			wantStageLabel:       "半关闭发送阶段",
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
			for _, forbidden := range tc.wantTitleNotContains {
				if strings.Contains(env.Data.Presentation.Title, forbidden) {
					t.Fatalf("expected title NOT containing %q, got %q", forbidden, env.Data.Presentation.Title)
				}
			}
			if env.Data.Presentation.StageLabel != tc.wantStageLabel {
				t.Fatalf("expected stage_label %q, got %q", tc.wantStageLabel, env.Data.Presentation.StageLabel)
			}
			if tc.wantForwardedTarget != "" {
				sent := (*capturedParams)[idx]
				if len(sent) != 1 || sent["target_tag"] != tc.wantForwardedTarget {
					t.Fatalf("only sanitized target_tag %q may be forwarded to Zero, got %#v", tc.wantForwardedTarget, sent)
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

func TestNodeTCPHalfCloseRuntimeTargetPersistencePublishAndLegacySuppression(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	if err := h.db.Create(&model.Installation{ID: 1, SiteURL: "https://panel.example.com"}).Error; err != nil {
		t.Fatal(err)
	}

	// Start a controlled WSS mock kernel that simulates Zero's strict config.validate/apply
	// and tracks the active runtime.tcp_half_close_probe_target across publication.
	runPublishAndProbeScenario := func(t *testing.T, name string, supportedKernel bool) {
		t.Helper()
		rawKey := "zero-hc-pub-" + name
		encKey, err := h.credentialCipher.Encrypt(rawKey)
		if err != nil {
			t.Fatal(err)
		}
		node := model.Node{
			Name:                 name,
			Region:               "CN-GD",
			Address:              "198.51.100.95",
			Config:               "{}",
			IsEnabled:            true,
			NodeCredential:       encKey,
			NodeCredentialPrefix: "zero-hc-pub-",
		}
		if err := h.db.Create(&node).Error; err != nil {
			t.Fatal(err)
		}
		h.invalidateZeroEventCredential(node.ID)

		// 1. Deployer rejects unknown runtime keys and invalid probe URLs on NodeUpdateHandler.
		badUpdateReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/nodes/%d", node.ID), bytes.NewBufferString(`{"config":"{\"runtime\":{\"arbitrary_flag\":true}}"}`))
		badUpdateReq.Header.Set("Authorization", "Bearer "+f.token)
		badUpdateRec := httptest.NewRecorder()
		h.NodeUpdateHandler(badUpdateRec, badUpdateReq)
		if badUpdateRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for arbitrary runtime key, got %d body=%s", badUpdateRec.Code, badUpdateRec.Body.String())
		}

		// 2. Deployer persists controlled runtime.tcp_half_close_probe_target via NodeUpdateHandler.
		goodUpdateReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/nodes/%d", node.ID), bytes.NewBufferString(`{"config":"{\"runtime\":{\"tcp_half_close_probe_target\":\"127.0.0.1:18080\"}}"}`))
		goodUpdateReq.Header.Set("Authorization", "Bearer "+f.token)
		goodUpdateRec := httptest.NewRecorder()
		h.NodeUpdateHandler(goodUpdateRec, goodUpdateReq)
		if goodUpdateRec.Code != http.StatusOK {
			t.Fatalf("NodeUpdateHandler failed: status=%d body=%s", goodUpdateRec.Code, goodUpdateRec.Body.String())
		}

		// 3. Updating route_policy must preserve runtime.tcp_half_close_probe_target in Node.Config.
		rpReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/nodes/%d/route-policy", node.ID), bytes.NewBufferString(`{"route_policy":{"rules":[]}}`))
		rpReq.Header.Set("Authorization", "Bearer "+f.token)
		rpRec := httptest.NewRecorder()
		h.NodeRoutePolicyHandler(rpRec, rpReq)
		if rpRec.Code != http.StatusOK {
			t.Fatalf("NodeRoutePolicyHandler failed: status=%d body=%s", rpRec.Code, rpRec.Body.String())
		}
		var reloaded model.Node
		if err := h.db.First(&reloaded, node.ID).Error; err != nil {
			t.Fatal(err)
		}
		parsedCfg, err := zeroadapter.ParseAndValidateNodeZeroConfig(reloaded.Config)
		if err != nil || parsedCfg.Runtime == nil || parsedCfg.Runtime.TCPHalfCloseProbeTarget != "127.0.0.1:18080" {
			t.Fatalf("expected runtime.tcp_half_close_probe_target preserved after route_policy save, got cfg=%+v err=%v", parsedCfg, err)
		}

		// 4. Connect live WSS kernel and run normal publication pipeline.
		server := httptest.NewServer(http.HandlerFunc(h.ZeroControlLinkWSHandler))
		defer server.Close()
		wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/zero/control/ws"
		headers := http.Header{
			"Authorization":    {"Bearer " + rawKey},
			"X-Zero-Source-Id": {fmt.Sprintf("node-%d", node.ID)},
			"X-Zero-Api-Id":    {"zero.api.v2"},
		}
		kernelConn, _, err := websocket.DefaultDialer.Dial(wsURL, headers)
		if err != nil {
			t.Fatalf("dial control link: %v", err)
		}
		defer kernelConn.Close()

		var appliedProbeTarget string
		var mu sync.Mutex
		done := make(chan struct{})
		go func() {
			defer close(done)
			features := []string{"control.connect.v1"}
			if supportedKernel {
				features = append(features, zeroadapter.DiagnosticTCPHalfCloseCapability)
			}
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
							"api_id":    "zero.api.v2",
							"features":  features,
							"protocols": []any{},
						},
					}
				case req.Type == "query" && req.Request["health"] != nil:
					reply["result"] = map[string]any{
						"health": map[string]any{
							"core_instance_id": "core-pub-" + name,
							"engine_build_id":  "0.2.0-dev",
							"healthy":          true,
						},
					}
				case req.Type == "command" && (req.Method == "config.validate" || req.Method == "config.apply"):
					cfgMap, _ := req.Params["config"].(map[string]any)
					rtMap, _ := cfgMap["runtime"].(map[string]any)
					target, _ := rtMap["tcp_half_close_probe_target"].(string)
					if !supportedKernel && target != "" {
						// Legacy Zero rejects unknown runtime.tcp_half_close_probe_target via deny_unknown_fields.
						reply["ok"] = false
						reply["error"] = map[string]any{
							"code":    "invalid_argument",
							"message": "unknown field `tcp_half_close_probe_target`",
						}
					} else if req.Method == "config.apply" {
						mu.Lock()
						appliedProbeTarget = target
						mu.Unlock()
						reply["result"] = map[string]any{"committed": true}
					} else {
						reply["result"] = map[string]any{"valid": true}
					}
				case req.Type == "command" && req.Method == zeroadapter.DiagnosticTCPHalfCloseMethod:
					mu.Lock()
					activeTarget := appliedProbeTarget
					mu.Unlock()
					targetTag, _ := req.Params["target_tag"].(string)
					if activeTarget == "" {
						reply["result"] = map[string]any{
							"target_tag":    targetTag,
							"verdict":       "inconclusive",
							"failure_stage": "configuration",
							"error_code":    "target_not_configured",
						}
					} else {
						reply["result"] = map[string]any{
							"target_tag":                          targetTag,
							"actual_outbound_tag":                 targetTag,
							"probe_target":                        activeTarget,
							"verdict":                             "passed",
							"terminal_status":                     "succeeded",
							"affects_policy_selection":            false,
							"affects_outbound_health":             false,
							"bypasses_outbound_health_quarantine": true,
							"control":                             map[string]any{"status": "passed", "latency_ms": 10, "bytes_sent": 59, "bytes_received": 63},
							"half_close":                          map[string]any{"status": "passed", "latency_ms": 16, "bytes_sent": 102, "bytes_received": 124},
						}
					}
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
		session := h.controlLinkHub().Get(node.ID)
		if session == nil {
			t.Fatal("control link session did not connect")
		}

		// Run the exact publication compilation & apply sequence used by publishNodeConfigWithOwnerLocked.
		probe, err := h.resolvePublicationKernelProbe(context.Background(), reloaded)
		if err != nil {
			t.Fatalf("resolvePublicationKernelProbe: %v", err)
		}
		controlLink, suppressExtended := h.controlLinkForPublication(reloaded, probe)
		suppressDetour := h.controlLinkDetourSuppressed(reloaded, probe)
		suppressHalfClose := h.tcpHalfCloseProbeTargetSuppressed(reloaded, probe)
		runtimeConfig, configSHA, _, err := h.compileNodeRuntimeConfigForCapabilities(
			context.Background(), reloaded, rawKey, false, false, controlLink, suppressExtended, suppressDetour, suppressHalfClose,
		)
		if err != nil {
			t.Fatalf("compileNodeRuntimeConfigForCapabilities: %v", err)
		}
		pubRes, err := publishViaControlLink(context.Background(), h.controlLinkHub(), session, runtimeConfig, configSHA)
		if err != nil || !pubRes.Committed {
			t.Fatalf("publishViaControlLink failed (supported=%v): res=%+v err=%v", supportedKernel, pubRes, err)
		}

		// Verify post-publish behavior!
		probeReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics/tcp-half-close", node.ID), bytes.NewBufferString(`{"target_tag":"pool-7/香港 01"}`))
		probeReq.Header.Set("Authorization", "Bearer "+f.token)
		probeRec := httptest.NewRecorder()
		h.NodeTCPHalfCloseProbeHandler(probeRec, probeReq)
		if probeRec.Code != http.StatusOK {
			t.Fatalf("post-publish probe status=%d body=%s", probeRec.Code, probeRec.Body.String())
		}
		var env struct {
			Data nodeTCPHalfCloseProbeResponse `json:"data"`
		}
		if err := json.Unmarshal(probeRec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		if supportedKernel {
			if env.Data.Result.Verdict != "passed" || env.Data.Result.ProbeTarget != "127.0.0.1:18080" || env.Data.Result.ActualOutboundTag != "pool-7/香港 01" {
				t.Fatalf("expected post-publish probe to pass using persisted target, got %+v", env.Data)
			}
		} else {
			if env.Data.CapabilitySupported || env.Data.Presentation.Title != tcpHalfCloseUnsupportedTitle {
				t.Fatalf("expected legacy kernel post-publish probe to return unsupported title, got %+v", env.Data)
			}
		}

		_ = kernelConn.Close()
		<-done
	}

	t.Run("supported kernel publishes tcp_half_close_probe_target and passes probe", func(t *testing.T) {
		runPublishAndProbeScenario(t, "pub-supported", true)
	})
	t.Run("legacy kernel suppresses tcp_half_close_probe_target during publish without breaking config.apply", func(t *testing.T) {
		runPublishAndProbeScenario(t, "pub-legacy", false)
	})
}

func TestParseKernelProbeAndSSHLegacySuppressionForTCPHalfCloseTarget(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	if err := h.db.Create(&model.Installation{ID: 1, SiteURL: "https://panel.example.com"}).Error; err != nil {
		t.Fatal(err)
	}
	legacySHA := strings.Repeat("a", 64)
	supportedSHA := strings.Repeat("b", 64)
	unknownSHA := strings.Repeat("c", 64)

	node := model.Node{
		Name:      "ssh-publish-node",
		Region:    "CN-GD",
		Address:   "198.51.100.96",
		Config:    `{"runtime":{"tcp_half_close_probe_target":"127.0.0.1:18080"}}`,
		IsEnabled: true,
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}

	baseLines := []string{
		"ZBOARD_OS=debian 12",
		"ZBOARD_ARCH=x86_64",
		"ZBOARD_LIBC=glibc 2.36",
		"ZBOARD_SYSTEMD=1",
		"ZBOARD_INSTALLED=1",
		"ZBOARD_VERSION=0.0.3-dev.202612111711",
		"ZBOARD_BINARY_SHA=" + legacySHA,
		"ZBOARD_CONFIG_SHA=",
		"ZBOARD_SERVICE=active",
		"ZBOARD_CONTROL=healthy",
	}

	// 1. Legacy SSH binary probe (ZBOARD_TCP_HALF_CLOSE_TARGET=0) suppresses target before render/SHA.
	legacyProbe, err := parseKernelProbe(strings.Join(append(append([]string(nil), baseLines...), "ZBOARD_TCP_HALF_CLOSE_TARGET=0"), "\n"))
	if err != nil {
		t.Fatalf("parseKernelProbe legacy: %v", err)
	}
	if !legacyProbe.DiagnosticTCPHalfCloseKnown || legacyProbe.DiagnosticTCPHalfClose {
		t.Fatalf("expected legacy SSH probe to record known=true supported=false, got %+v", legacyProbe)
	}
	suppressLegacy := h.tcpHalfCloseProbeTargetSuppressed(node, legacyProbe)
	if !suppressLegacy {
		t.Fatal("expected SSH legacy probe ZBOARD_TCP_HALF_CLOSE_TARGET=0 to suppress runtime.tcp_half_close_probe_target")
	}
	legacyPayload, legacyConfigSHA, _, err := h.compileNodeRuntimeConfigForCapabilities(
		context.Background(), node, "conn-secret", false, false, false, false, false, suppressLegacy,
	)
	if err != nil {
		t.Fatalf("compile legacy SSH runtime config: %v", err)
	}
	if strings.Contains(string(legacyPayload), "tcp_half_close_probe_target") {
		t.Fatalf("legacy SSH payload must omit runtime.tcp_half_close_probe_target: %s", legacyPayload)
	}
	// Cached by binary SHA so subsequent SSH publication keeps suppressing.
	if !h.tcpHalfCloseProbeTargetSuppressed(node, kernelProbe{BinarySHA256: legacySHA}) {
		t.Fatal("expected cached binary SHA suppression to persist across SSH publications")
	}

	// 2. Supported SSH binary probe (ZBOARD_TCP_HALF_CLOSE_TARGET=1) emits target and updates SHA.
	supportedLines := append([]string(nil), baseLines...)
	supportedLines[5] = "ZBOARD_VERSION=0.0.3-dev.202612290600"
	supportedLines[6] = "ZBOARD_BINARY_SHA=" + supportedSHA
	supportedProbe, err := parseKernelProbe(strings.Join(append(supportedLines, "ZBOARD_TCP_HALF_CLOSE_TARGET=1"), "\n"))
	if err != nil {
		t.Fatalf("parseKernelProbe supported: %v", err)
	}
	if !supportedProbe.DiagnosticTCPHalfCloseKnown || !supportedProbe.DiagnosticTCPHalfClose {
		t.Fatalf("expected supported SSH probe to record known=true supported=true, got %+v", supportedProbe)
	}
	suppressSupported := h.tcpHalfCloseProbeTargetSuppressed(node, supportedProbe)
	if suppressSupported {
		t.Fatal("expected SSH supported probe ZBOARD_TCP_HALF_CLOSE_TARGET=1 to retain runtime.tcp_half_close_probe_target")
	}
	supportedPayload, supportedConfigSHA, _, err := h.compileNodeRuntimeConfigForCapabilities(
		context.Background(), node, "conn-secret", false, false, false, false, false, suppressSupported,
	)
	if err != nil {
		t.Fatalf("compile supported SSH runtime config: %v", err)
	}
	var supportedDoc map[string]any
	if err := json.Unmarshal(supportedPayload, &supportedDoc); err != nil {
		t.Fatal(err)
	}
	rt, ok := supportedDoc["runtime"].(map[string]any)
	if !ok || rt["tcp_half_close_probe_target"] != "127.0.0.1:18080" {
		t.Fatalf("expected supported SSH payload to include runtime.tcp_half_close_probe_target, got %#v", supportedDoc["runtime"])
	}
	if supportedConfigSHA == legacyConfigSHA {
		t.Fatalf("expected rendered config SHA to reflect presence/omission of tcp_half_close_probe_target (both %s)", supportedConfigSHA)
	}

	// 3. Unknown SSH capability (no ZBOARD_TCP_HALF_CLOSE_TARGET line, uncached) conservatively omits target.
	unknownLines := append([]string(nil), baseLines...)
	unknownLines[6] = "ZBOARD_BINARY_SHA=" + unknownSHA
	unknownProbe, err := parseKernelProbe(strings.Join(unknownLines, "\n"))
	if err != nil {
		t.Fatalf("parseKernelProbe unknown: %v", err)
	}
	if unknownProbe.DiagnosticTCPHalfCloseKnown {
		t.Fatalf("expected unknown SSH probe to have DiagnosticTCPHalfCloseKnown=false, got %+v", unknownProbe)
	}
	if !h.tcpHalfCloseProbeTargetSuppressed(node, unknownProbe) {
		t.Fatal("unknown capability must conservatively omit runtime.tcp_half_close_probe_target")
	}

	// 4. Install / bootstrap / downgrade paths conservatively omit target even when node has it configured.
	installPayload, _, err := h.compileNodeRuntimeConfigContext(context.Background(), node, "conn-secret", "0.0.3-dev.202612111711")
	if err != nil {
		t.Fatalf("compileNodeRuntimeConfigContext (install/downgrade): %v", err)
	}
	if strings.Contains(string(installPayload), "tcp_half_close_probe_target") {
		t.Fatalf("install/downgrade default compile path must conservatively omit tcp_half_close_probe_target: %s", installPayload)
	}
	bootstrapPayload, _, _, err := h.compileNodeRuntimeConfigForCapabilities(context.Background(), node, "conn-secret", false, true, true, false)
	if err != nil {
		t.Fatalf("compileNodeRuntimeConfigForCapabilities (bootstrap): %v", err)
	}
	if strings.Contains(string(bootstrapPayload), "tcp_half_close_probe_target") {
		t.Fatalf("bootstrap compile path without explicit half-close confirmation must conservatively omit tcp_half_close_probe_target: %s", bootstrapPayload)
	}

	// 5. Fast-cache path in resolvePublicationKernelProbe respects cached capability and bypasses when uncached.
	now := time.Now().UTC()
	node.ConnectorLastSeenAt = &now
	node.AssetTag = "asset-ssh-fast-cache"
	node.KernelState = &model.NodeKernelState{
		NodeID:           node.ID,
		PlatformOS:       "debian 12",
		Architecture:     "x86_64",
		Libc:             "glibc 2.36",
		InstalledVersion: "0.0.3-dev.202612111711",
		InstalledSHA256:  legacySHA,
		ServiceStatus:    "active",
		ControlStatus:    "healthy",
	}
	h.controlLinkHub().SetCapability(node.ID, legacySHA, false)
	h.controlLinkHub().SetDiagnosticTCPHalfCloseCapability(node.ID, legacySHA, false)
	if err := h.services.NodeDeviceLoad.SetCapability(context.Background(), node, legacySHA, true, now); err != nil {
		t.Fatal(err)
	}
	cachedLegacyProbe, err := h.resolvePublicationKernelProbe(context.Background(), node)
	if err != nil {
		t.Fatalf("resolvePublicationKernelProbe fast-cache legacy: %v", err)
	}
	if !cachedLegacyProbe.DiagnosticTCPHalfCloseKnown || cachedLegacyProbe.DiagnosticTCPHalfClose {
		t.Fatalf("expected fast-cache to preserve cached legacy DiagnosticTCPHalfClose=false, got %+v", cachedLegacyProbe)
	}
	if !h.tcpHalfCloseProbeTargetSuppressed(node, cachedLegacyProbe) {
		t.Fatal("expected fast-cache legacy probe to suppress runtime.tcp_half_close_probe_target")
	}

	// Fast-cache hit for confirmed-supported binary SHA preserves runtime.tcp_half_close_probe_target.
	node.KernelState.InstalledVersion = "0.0.3-dev.202612290600"
	node.KernelState.InstalledSHA256 = supportedSHA
	h.controlLinkHub().SetCapability(node.ID, supportedSHA, false)
	h.controlLinkHub().SetDiagnosticTCPHalfCloseCapability(node.ID, supportedSHA, true)
	if err := h.services.NodeDeviceLoad.SetCapability(context.Background(), node, supportedSHA, true, now); err != nil {
		t.Fatal(err)
	}
	cachedSupportedProbe, err := h.resolvePublicationKernelProbe(context.Background(), node)
	if err != nil {
		t.Fatalf("resolvePublicationKernelProbe fast-cache supported: %v", err)
	}
	if !cachedSupportedProbe.DiagnosticTCPHalfCloseKnown || !cachedSupportedProbe.DiagnosticTCPHalfClose {
		t.Fatalf("expected fast-cache to preserve cached supported DiagnosticTCPHalfClose=true, got %+v", cachedSupportedProbe)
	}
	if h.tcpHalfCloseProbeTargetSuppressed(node, cachedSupportedProbe) {
		t.Fatal("expected fast-cache supported probe to retain runtime.tcp_half_close_probe_target")
	}

	// Switch to uncached binary SHA: fast-cache MUST NOT silently return unknown without probing SSH.
	node.KernelState.InstalledSHA256 = unknownSHA
	h.controlLinkHub().SetCapability(node.ID, unknownSHA, false)
	if err := h.services.NodeDeviceLoad.SetCapability(context.Background(), node, unknownSHA, true, now); err != nil {
		t.Fatal(err)
	}
	if _, err := h.resolvePublicationKernelProbe(context.Background(), node); err == nil {
		t.Fatal("expected uncached binary SHA with configured tcp_half_close_probe_target to bypass fast-cache and attempt SSH probe")
	}
}
