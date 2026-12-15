package zero

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestMaintenanceNotifyAndStatusContract(t *testing.T) {
	caps := ControlCapabilities{Features: []string{"control.connect.v1", MaintenanceNotifyCapability}}
	if !caps.SupportsMaintenanceNotify() {
		t.Fatal("expected SupportsMaintenanceNotify to detect maintenance.notify.v1")
	}
	if (ControlCapabilities{Features: []string{"control.connect.v1"}}).SupportsMaintenanceNotify() {
		t.Fatal("did not expect legacy capabilities to advertise maintenance.notify.v1")
	}

	if got := CanonicalMaintenanceOperationID(42); got != "42" {
		t.Fatalf("expected canonical decimal '42', got %q", got)
	}
	if _, err := ParseCanonicalMaintenanceOperationID("042"); err == nil {
		t.Fatal("expected leading-zero operation_id to be rejected")
	}
	if _, err := ParseCanonicalMaintenanceOperationID("0"); err == nil {
		t.Fatal("expected zero operation_id to be rejected")
	}

	var seenNotifyParams any
	client := NewFrameControlClient(func(ctx context.Context, req map[string]any) ([]byte, error) {
		switch req["type"] {
		case "command":
			if req["method"] == MaintenanceNotifyMethod {
				seenNotifyParams = req["params"]
				return json.Marshal(map[string]any{
					"api_id":  "zero.api.v2",
					"version": "0.0.4",
					"id":      req["id"],
					"ok":      true,
					"result": map[string]any{
						"operation_id": "42",
						"kind":         MaintenanceKindKernelUpdate,
						"status":       "accepted",
					},
				})
			}
		case "query":
			q, _ := req["request"].(map[string]any)
			if _, ok := q[MaintenanceStatusMethod]; ok {
				return json.Marshal(map[string]any{
					"api_id":  "zero.api.v2",
					"version": "0.0.4",
					"id":      req["id"],
					"ok":      true,
					"result": map[string]any{
						MaintenanceStatusMethod: map[string]any{
							"operation_id": "42",
							"kind":         MaintenanceKindKernelUpdate,
							"status":       "running",
							"message":      "staging binary",
						},
					},
				})
			}
		}
		return json.Marshal(map[string]any{
			"api_id":  "zero.api.v2",
			"version": "0.0.4",
			"id":      req["id"],
			"ok":      false,
			"error":   map[string]any{"code": "unknown_method", "message": "not found"},
		})
	})

	ack, err := client.MaintenanceNotifyContext(context.Background(), "42", MaintenanceKindKernelUpdate)
	if err != nil {
		t.Fatalf("maintenance.notify failed: %v", err)
	}
	if ack.Status != MaintenanceStatusAccepted || ack.Status.IsTerminal() {
		t.Fatalf("expected non-terminal accepted ACK, got %+v", ack)
	}
	// Verify exact notify params: operation_id and kind.
	encodedParams, _ := json.Marshal(seenNotifyParams)
	var decodedParams MaintenanceNotifyParams
	if err := json.Unmarshal(encodedParams, &decodedParams); err != nil || decodedParams.OperationID != "42" || decodedParams.Kind != MaintenanceKindKernelUpdate {
		t.Fatalf("unexpected notify params: %s", string(encodedParams))
	}

	status, err := client.MaintenanceStatusContext(context.Background(), "42")
	if err != nil {
		t.Fatalf("maintenance.status failed: %v", err)
	}
	if status.Status != MaintenanceStatusRunning || status.OperationID != "42" || status.Message != "staging binary" {
		t.Fatalf("unexpected maintenance.status snapshot: %+v", status)
	}

	// Verify command fallback if a kernel serves maintenance.status as a command.
	cmdOnlyClient := NewFrameControlClient(func(ctx context.Context, req map[string]any) ([]byte, error) {
		if req["type"] == "command" && req["method"] == MaintenanceStatusMethod {
			return json.Marshal(map[string]any{
				"api_id":  "zero.api.v2",
				"version": "0.0.4",
				"id":      req["id"],
				"ok":      true,
				"result": map[string]any{
					"operation_id": "42",
					"kind":         MaintenanceKindKernelUpdate,
					"status":       "rolled_back",
					"error":        "health check timed out",
				},
			})
		}
		return json.Marshal(map[string]any{
			"api_id":  "zero.api.v2",
			"version": "0.0.4",
			"id":      req["id"],
			"ok":      false,
			"error":   map[string]any{"code": "unknown_method", "message": "use command"},
		})
	})
	fallbackStatus, err := cmdOnlyClient.MaintenanceStatusContext(context.Background(), "42")
	if err != nil {
		t.Fatalf("maintenance.status command fallback failed: %v", err)
	}
	if fallbackStatus.Status != MaintenanceStatusRolledBack || !fallbackStatus.Status.IsTerminal() {
		t.Fatalf("unexpected fallback status: %+v", fallbackStatus)
	}

	// Reject unknown status values.
	badClient := NewFrameControlClient(func(ctx context.Context, req map[string]any) ([]byte, error) {
		return json.Marshal(map[string]any{
			"api_id":  "zero.api.v2",
			"version": "0.0.4",
			"id":      req["id"],
			"ok":      true,
			"result":  map[string]any{"status": "mystery_state"},
		})
	})
	if _, err := badClient.MaintenanceNotifyContext(context.Background(), "42", MaintenanceKindKernelUpdate); !errors.Is(err, ErrControlEvidence) {
		t.Fatalf("expected ErrControlEvidence for unknown status, got %v", err)
	}
}
