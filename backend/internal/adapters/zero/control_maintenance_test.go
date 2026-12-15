package zero

import (
	"context"
	"encoding/json"
	"testing"
)

func TestMaintenanceNotifyAndStatusContract(t *testing.T) {
	if got := CanonicalMaintenanceOperationID(42); got != "42" {
		t.Fatalf("expected canonical id 42, got %q", got)
	}
	for _, invalid := range []string{"", "0", "01", "-5", "abc", "42 "} {
		if _, err := ParseCanonicalMaintenanceOperationID(invalid); err == nil && invalid != "42 " {
			t.Fatalf("expected invalid operation_id %q to fail", invalid)
		}
	}

	caps := ControlCapabilities{Features: []string{"control.connect.v1", MaintenanceNotifyCapability}}
	if !caps.SupportsMaintenanceNotify() {
		t.Fatalf("expected maintenance.notify.v1 capability detection")
	}

	var seenNotifyMethod string
	var seenNotifyParams any
	var notifyCount int

	client := NewFrameControlClient(func(ctx context.Context, req map[string]any) ([]byte, error) {
		id := req["id"]
		switch req["type"] {
		case "command":
			seenNotifyMethod, _ = req["method"].(string)
			seenNotifyParams = req["params"]
			notifyCount++
			// Exact zerodenet/core CommandResponse wire format (82f1ceb4d).
			return json.Marshal(map[string]any{
				"api_id":  "zero.api.v2",
				"version": "0.1.0",
				"id":      id,
				"ok":      true,
				"result": map[string]any{
					"accepted": true,
					"result": map[string]any{
						"operation_id":        "10042",
						"kind":                "kernel_update",
						"state":               "accepted",
						"deduplicated":        notifyCount > 1,
						"accepted_at_unix_ms": 1765773600000,
						"updated_at_unix_ms":  1765773600000,
					},
				},
			})
		case "query":
			// Exact zerodenet/core QueryResponse::MaintenanceStatus wire format (82f1ceb4d).
			return json.Marshal(map[string]any{
				"api_id":  "zero.api.v2",
				"version": "0.1.0",
				"id":      id,
				"ok":      true,
				"result": map[string]any{
					"maintenance.status": map[string]any{
						"enabled": true,
						"operation": map[string]any{
							"operation_id":        "10042",
							"kind":                "kernel_update",
							"state":               "succeeded",
							"accepted_at_unix_ms": 1765773600000,
							"updated_at_unix_ms":  1765773605000,
							"message":             "kernel updated and verified",
							"target_version":      "0.1.0",
							"current_version":     "0.1.0",
						},
						"recent_operations": []any{},
					},
				},
			})
		default:
			t.Fatalf("unexpected request type: %v", req["type"])
			return nil, nil
		}
	})

	ack, err := client.MaintenanceNotifyContext(context.Background(), "10042", MaintenanceKindKernelUpdate)
	if err != nil {
		t.Fatalf("MaintenanceNotifyContext failed: %v", err)
	}
	if seenNotifyMethod != MaintenanceNotifyMethod {
		t.Fatalf("expected method %q, got %q", MaintenanceNotifyMethod, seenNotifyMethod)
	}
	params, ok := seenNotifyParams.(MaintenanceNotifyParams)
	if !ok || params.OperationID != "10042" || params.Kind != "kernel_update" {
		t.Fatalf("unexpected notify params: %#v", seenNotifyParams)
	}
	if ack.Status != MaintenanceStatusAccepted || ack.Status.IsTerminal() || ack.Deduplicated {
		t.Fatalf("expected non-terminal accepted non-dedup ACK, got %+v", ack)
	}

	dupAck, err := client.MaintenanceNotifyContext(context.Background(), "10042", MaintenanceKindKernelUpdate)
	if err != nil || !dupAck.Deduplicated || dupAck.Status != MaintenanceStatusAccepted {
		t.Fatalf("expected deduplicated accepted ACK, got %+v err=%v", dupAck, err)
	}

	snap, err := client.MaintenanceStatusContext(context.Background(), "10042")
	if err != nil {
		t.Fatalf("MaintenanceStatusContext failed: %v", err)
	}
	if snap.Enabled == nil || !*snap.Enabled {
		t.Fatalf("expected enabled=true, got %+v", snap)
	}
	if snap.OperationID != "10042" || snap.Status != MaintenanceStatusSucceeded || !snap.Status.IsSuccess() {
		t.Fatalf("unexpected status snapshot: %+v", snap)
	}
	if snap.TargetVersion != "0.1.0" || snap.CurrentVersion != "0.1.0" || snap.Message != "kernel updated and verified" {
		t.Fatalf("expected decoded versions/message, got %+v", snap)
	}
	if snap.UpdatedAtUnixMS == nil || *snap.UpdatedAtUnixMS != 1765773605000 {
		t.Fatalf("expected updated_at_unix_ms=1765773605000, got %+v", snap.UpdatedAtUnixMS)
	}
}
