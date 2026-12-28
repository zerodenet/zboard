package zero

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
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
