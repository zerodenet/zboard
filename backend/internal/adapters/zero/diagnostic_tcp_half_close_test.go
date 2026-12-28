package zero

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

func TestControlCapabilitiesSupportsDiagnosticTCPHalfClose(t *testing.T) {
	if (ControlCapabilities{}).SupportsDiagnosticTCPHalfClose() {
		t.Fatal("empty capabilities must not advertise diagnostic_tcp_half_close_v1")
	}
	if (ControlCapabilities{BuildFeatures: []string{DiagnosticTCPHalfCloseCapability}}).SupportsDiagnosticTCPHalfClose() {
		t.Fatal("build_features must never be treated as runtime capabilities.features")
	}
	if (ControlCapabilities{Features: []string{MaintenanceNotifyCapability, "control.connect.v1"}}).SupportsDiagnosticTCPHalfClose() {
		t.Fatal("unrelated features must not match diagnostic_tcp_half_close_v1")
	}
	if !(ControlCapabilities{Features: []string{"control.connect.v1", DiagnosticTCPHalfCloseCapability}}).SupportsDiagnosticTCPHalfClose() {
		t.Fatal("expected exact diagnostic_tcp_half_close_v1 feature to be recognized")
	}
}

func TestControlClientProbeTCPHalfCloseContract(t *testing.T) {
	var capturedMethod string
	var capturedParams map[string]any

	client := NewFrameControlClient(func(ctx context.Context, req map[string]any) ([]byte, error) {
		capturedMethod, _ = req["method"].(string)
		capturedParams, _ = req["params"].(map[string]any)
		resp := map[string]any{
			"api_id":  "zero.api.v2",
			"version": "0.2.0-dev",
			"id":      req["id"],
			"ok":      true,
			"result": map[string]any{
				"operation_id":                        "op-hc-1",
				"core_instance_id":                    "core-1",
				"operation_kind":                      "diagnostic_tcp_half_close",
				"protocol":                            DiagnosticTCPHalfCloseProtocol,
				"target_tag":                          "pool-1/hk-01",
				"actual_outbound_tag":                 "pool-1/hk-01",
				"probe_target":                        "127.0.0.1:18080",
				"verdict":                             "passed",
				"terminal_status":                     "succeeded",
				"affects_policy_selection":            false,
				"affects_outbound_health":             false,
				"bypasses_outbound_health_quarantine": true,
				"timeout_ms":                          5000,
				"started_at_unix_ms":                  1798470000000,
				"completed_at_unix_ms":                1798470000045,
				"duration_ms":                         45,
				"control": map[string]any{
					"status":         "passed",
					"latency_ms":     12,
					"bytes_sent":     59,
					"bytes_received": 63,
				},
				"half_close": map[string]any{
					"status":                  "passed",
					"latency_ms":              18,
					"bytes_sent":              102,
					"bytes_received":          124,
					"early_response_detected": false,
					"eof_before_response":     false,
					"timed_out":               false,
				},
			},
		}
		return json.Marshal(resp)
	})

	if _, err := client.ProbeTCPHalfCloseContext(context.Background(), TCPHalfCloseProbeParams{TargetTag: "   "}); err == nil {
		t.Fatal("expected empty target_tag to fail before transport")
	}

	res, err := client.ProbeTCPHalfCloseContext(context.Background(), TCPHalfCloseProbeParams{
		TargetTag:   " pool-1/hk-01 ",
		OperationID: "op-hc-1",
	})
	if err != nil {
		t.Fatalf("ProbeTCPHalfCloseContext failed: %v", err)
	}
	if capturedMethod != DiagnosticTCPHalfCloseMethod {
		t.Fatalf("unexpected method: got %q want %q", capturedMethod, DiagnosticTCPHalfCloseMethod)
	}
	if len(capturedParams) != 2 || capturedParams["target_tag"] != "pool-1/hk-01" || capturedParams["operation_id"] != "op-hc-1" {
		t.Fatalf("unexpected params sent to Zero: %#v", capturedParams)
	}
	if res.Verdict != "passed" || res.ActualOutboundTag != "pool-1/hk-01" || res.ProbeTarget != "127.0.0.1:18080" {
		t.Fatalf("unexpected probe result: %+v", res)
	}
	if res.Control == nil || res.Control.Status != "passed" || res.HalfClose == nil || res.HalfClose.Status != "passed" {
		t.Fatalf("expected both step outcomes decoded, got control=%+v half_close=%+v", res.Control, res.HalfClose)
	}
	if res.AffectsPolicySelection || res.AffectsOutboundHealth || !res.BypassesOutboundHealthQuarantine {
		t.Fatalf("unexpected isolation flags: %+v", res)
	}
}

func TestControlClientProbeTCPHalfCloseRejectsCorruptVerdictAndPropagatesCommandError(t *testing.T) {
	badClient := NewFrameControlClient(func(ctx context.Context, req map[string]any) ([]byte, error) {
		return json.Marshal(map[string]any{
			"api_id":  "zero.api.v2",
			"version": "0.2.0-dev",
			"id":      req["id"],
			"ok":      true,
			"result":  map[string]any{"verdict": "mystery"},
		})
	})
	if _, err := badClient.ProbeTCPHalfCloseContext(context.Background(), TCPHalfCloseProbeParams{TargetTag: "node-a"}); !errors.Is(err, ErrControlEvidence) {
		t.Fatalf("expected ErrControlEvidence for invalid verdict, got %v", err)
	}

	errClient := NewFrameControlClient(func(ctx context.Context, req map[string]any) ([]byte, error) {
		return json.Marshal(map[string]any{
			"api_id":  "zero.api.v2",
			"version": "0.2.0-dev",
			"id":      req["id"],
			"ok":      false,
			"error": map[string]any{
				"code":    "unknown_method",
				"message": "diagnostics.probe_tcp_half_close is not supported",
			},
		})
	})
	_, err := errClient.ProbeTCPHalfCloseContext(context.Background(), TCPHalfCloseProbeParams{TargetTag: "node-a"})
	var cmdErr *ControlCommandError
	if !errors.As(err, &cmdErr) || cmdErr.Code != "unknown_method" {
		t.Fatalf("expected ControlCommandError unknown_method, got %v", err)
	}
}

func TestRuntimeConfigurationRendersControlledTCPHalfCloseProbeTarget(t *testing.T) {
	renderer := RuntimeConfigurationRenderer{Cipher: noopTestCipher{}}
	now := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)

	renderJSON := func(t *testing.T, nodeConfig string, suppress bool) map[string]any {
		t.Helper()
		payload, _, _, err := renderer.RenderWithCredentialTargets(RuntimeConfigurationRenderRequest{
			NodeID:                          7,
			APIKey:                          "connector-secret",
			ControlLink:                     true,
			SuppressTCPHalfCloseProbeTarget: suppress,
			Now:                             now,
			Snapshot: network.RuntimeConfigurationSnapshot{
				SiteURL:    "https://panel.example.com",
				NodeConfig: nodeConfig,
			},
		})
		if err != nil {
			t.Fatalf("RenderWithCredentialTargets failed: %v", err)
		}
		var doc map[string]any
		if err := json.Unmarshal(payload, &doc); err != nil {
			t.Fatalf("unmarshal rendered config: %v", err)
		}
		return doc
	}

	// 1. Default empty NodeConfig omits runtime entirely.
	defaultDoc := renderJSON(t, "{}", false)
	if _, exists := defaultDoc["runtime"]; exists {
		t.Fatalf("default config must not emit runtime section, got %#v", defaultDoc["runtime"])
	}

	// 2. Deployer-configured tcp_half_close_probe_target renders via RenderWithCredentialTargets.
	for _, target := range []string{"127.0.0.1:18080", "[::1]:18080", "tcp://probe.internal:18080"} {
		doc := renderJSON(t, `{"runtime":{"tcp_half_close_probe_target":"`+target+`"}}`, false)
		rt, ok := doc["runtime"].(map[string]any)
		if !ok || rt["tcp_half_close_probe_target"] != target {
			t.Fatalf("expected runtime.tcp_half_close_probe_target=%q, got %#v", target, doc["runtime"])
		}
	}

	// 3. Coexists cleanly with runtime.dns.
	dnsAndProbeDoc := renderJSON(t, `{
		"route_policy": {"dns_servers": {"corp": {"type": "udp", "host": "192.0.2.53"}}, "dns_default_server": "corp"},
		"runtime": {"tcp_half_close_probe_target": "127.0.0.1:18080"}
	}`, false)
	rt, ok := dnsAndProbeDoc["runtime"].(map[string]any)
	if !ok || rt["tcp_half_close_probe_target"] != "127.0.0.1:18080" || rt["dns"] == nil {
		t.Fatalf("expected both runtime.dns and runtime.tcp_half_close_probe_target, got %#v", dnsAndProbeDoc["runtime"])
	}

	// 4. Legacy kernel suppression omits runtime.tcp_half_close_probe_target without touching DNS or failing.
	suppressedDoc := renderJSON(t, `{"runtime":{"tcp_half_close_probe_target":"127.0.0.1:18080"}}`, true)
	if _, exists := suppressedDoc["runtime"]; exists {
		t.Fatalf("legacy suppression must omit runtime when only tcp_half_close_probe_target was set, got %#v", suppressedDoc["runtime"])
	}

	// 5. Rejects arbitrary unknown runtime fields and invalid target formats.
	badConfigs := []string{
		`{"runtime":{"arbitrary_flag":true}}`,
		`{"runtime":{"tcp_half_close_probe_target":"http://127.0.0.1:18080"}}`,
		`{"runtime":{"tcp_half_close_probe_target":"https://probe.invalid:443"}}`,
		`{"runtime":{"tcp_half_close_probe_target":"127.0.0.1:0"}}`,
		`{"runtime":{"tcp_half_close_probe_target":"127.0.0.1:18080/path"}}`,
		`{"runtime":{"tcp_half_close_probe_target":"user@127.0.0.1:18080"}}`,
		`{"runtime":{"tcp_half_close_probe_target":"127.0.0.1 :18080"}}`,
		`{"runtime":{"tcp_half_close_probe_target":"::1:18080"}}`,
	}
	for _, cfg := range badConfigs {
		if _, err := ParseAndValidateNodeZeroConfig(cfg); err == nil {
			t.Fatalf("expected invalid NodeConfig %s to be rejected", cfg)
		}
	}
}
