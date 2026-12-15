package zero

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	// MaintenanceNotifyCapability is the cross-repo zero.api.v2 capability
	// identifier advertised by Zero kernels that support decoupled maintenance
	// handoff (`maintenance.notify` + `maintenance.status`).
	MaintenanceNotifyCapability = "maintenance.notify.v1"

	MaintenanceNotifyMethod = "maintenance.notify"
	MaintenanceStatusMethod = "maintenance.status"

	MaintenanceKindKernelUpdate = "kernel_update"
)

// MaintenanceStatus enumerates the canonical cross-repo lifecycle states shared
// between Zero (`maintenance.notify` / `maintenance.status`) and ZBoard.
type MaintenanceStatus string

const (
	MaintenanceStatusAccepted       MaintenanceStatus = "accepted"
	MaintenanceStatusRunning        MaintenanceStatus = "running"
	MaintenanceStatusSucceeded      MaintenanceStatus = "succeeded"
	MaintenanceStatusRolledBack     MaintenanceStatus = "rolled_back"
	MaintenanceStatusFailed         MaintenanceStatus = "failed"
	MaintenanceStatusRollbackFailed MaintenanceStatus = "rollback_failed"
)

func (s MaintenanceStatus) Normalized() MaintenanceStatus {
	return MaintenanceStatus(strings.ToLower(strings.TrimSpace(string(s))))
}

func (s MaintenanceStatus) IsValid() bool {
	switch s.Normalized() {
	case MaintenanceStatusAccepted,
		MaintenanceStatusRunning,
		MaintenanceStatusSucceeded,
		MaintenanceStatusRolledBack,
		MaintenanceStatusFailed,
		MaintenanceStatusRollbackFailed:
		return true
	default:
		return false
	}
}

func (s MaintenanceStatus) IsTerminal() bool {
	switch s.Normalized() {
	case MaintenanceStatusSucceeded,
		MaintenanceStatusRolledBack,
		MaintenanceStatusFailed,
		MaintenanceStatusRollbackFailed:
		return true
	default:
		return false
	}
}

func (s MaintenanceStatus) IsSuccess() bool {
	return s.Normalized() == MaintenanceStatusSucceeded
}

// CanonicalMaintenanceOperationID formats a NodeOperation.ID as the canonical
// decimal string required by the cross-repo maintenance contract.
func CanonicalMaintenanceOperationID(operationID uint) string {
	if operationID == 0 {
		return ""
	}
	return strconv.FormatUint(uint64(operationID), 10)
}

// ParseCanonicalMaintenanceOperationID validates and parses a canonical decimal
// operation_id string back to NodeOperation.ID.
func ParseCanonicalMaintenanceOperationID(raw string) (uint, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, errors.New("operation_id is required")
	}
	parsed, err := strconv.ParseUint(trimmed, 10, 64)
	if err != nil || parsed == 0 || strconv.FormatUint(parsed, 10) != trimmed {
		return 0, fmt.Errorf("invalid canonical decimal operation_id %q", raw)
	}
	return uint(parsed), nil
}

// MaintenanceNotifyParams is the exact wire payload sent to `maintenance.notify`.
type MaintenanceNotifyParams struct {
	OperationID string `json:"operation_id"`
	Kind        string `json:"kind"`
}

// MaintenanceStatusSnapshot holds the normalized result of `maintenance.notify`
// ACK or `maintenance.status` query.
type MaintenanceStatusSnapshot struct {
	OperationID string            `json:"operation_id,omitempty"`
	Kind        string            `json:"kind,omitempty"`
	Status      MaintenanceStatus `json:"status,omitempty"`
	Message     string            `json:"message,omitempty"`
	Error       string            `json:"error,omitempty"`
	UpdatedAt   string            `json:"updated_at,omitempty"`
	Raw         map[string]any    `json:"raw,omitempty"`
}

// SupportsMaintenanceNotify reports whether the Zero kernel advertises the
// `maintenance.notify.v1` capability.
func (c ControlCapabilities) SupportsMaintenanceNotify() bool {
	for _, f := range c.Features {
		if strings.TrimSpace(f) == MaintenanceNotifyCapability {
			return true
		}
	}
	for _, f := range c.BuildFeatures {
		if strings.TrimSpace(f) == MaintenanceNotifyCapability {
			return true
		}
	}
	return false
}

// MaintenanceNotifyContext dispatches `maintenance.notify` over zero.api.v2.
// Per contract, a successful ACK only means the node accepted the handoff
// (`accepted`) and never means the upgrade itself has completed.
func (c *ControlClient) MaintenanceNotifyContext(ctx context.Context, operationID, kind string) (MaintenanceStatusSnapshot, error) {
	opID, err := ParseCanonicalMaintenanceOperationID(operationID)
	if err != nil {
		return MaintenanceStatusSnapshot{}, err
	}
	canonicalID := CanonicalMaintenanceOperationID(opID)
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = MaintenanceKindKernelUpdate
	}
	var raw map[string]any
	params := MaintenanceNotifyParams{
		OperationID: canonicalID,
		Kind:        kind,
	}
	if err := c.CommandResultContext(ctx, MaintenanceNotifyMethod, params, &raw); err != nil {
		return MaintenanceStatusSnapshot{}, err
	}
	snap := decodeMaintenanceSnapshot(raw, canonicalID, kind)
	if snap.Status == "" {
		// An OK command ACK with an empty/minimal result body means accepted.
		snap.Status = MaintenanceStatusAccepted
	}
	if !snap.Status.IsValid() {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: unexpected maintenance.notify status %q", ErrControlEvidence, snap.Status)
	}
	return snap, nil
}

// MaintenanceStatusContext queries `maintenance.status` over zero.api.v2.
// It tries the standard query envelope first (`maintenance.status` /
// `maintenance_status`) and falls back to the command envelope (`maintenance.status`)
// for wire flexibility while keeping a single normalized snapshot.
func (c *ControlClient) MaintenanceStatusContext(ctx context.Context, operationID string) (MaintenanceStatusSnapshot, error) {
	canonicalID := ""
	params := map[string]any{}
	if strings.TrimSpace(operationID) != "" {
		opID, err := ParseCanonicalMaintenanceOperationID(operationID)
		if err != nil {
			return MaintenanceStatusSnapshot{}, err
		}
		canonicalID = CanonicalMaintenanceOperationID(opID)
		params["operation_id"] = canonicalID
	}

	var raw map[string]any
	err := c.QueryContext(ctx, MaintenanceStatusMethod, params, &raw)
	if err != nil && isMaintenanceEnvelopeMismatch(err) {
		var alt map[string]any
		if altErr := c.CommandResultContext(ctx, MaintenanceStatusMethod, params, &alt); altErr == nil {
			raw = alt
			err = nil
		} else if isMaintenanceEnvelopeMismatch(altErr) {
			var snake map[string]any
			if snakeErr := c.QueryContext(ctx, "maintenance_status", params, &snake); snakeErr == nil {
				raw = snake
				err = nil
			}
		}
	}
	if err != nil {
		return MaintenanceStatusSnapshot{}, err
	}
	snap := decodeMaintenanceSnapshot(raw, canonicalID, "")
	if snap.Status != "" && !snap.Status.IsValid() {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: unexpected maintenance.status %q", ErrControlEvidence, snap.Status)
	}
	return snap, nil
}

func isMaintenanceEnvelopeMismatch(err error) bool {
	if errors.Is(err, ErrControlUnavailable) || errors.Is(err, ErrControlEvidence) {
		return true
	}
	var cmdErr *ControlCommandError
	if errors.As(err, &cmdErr) {
		switch cmdErr.Code {
		case "unknown_method", "unsupported", "invalid_argument":
			return true
		}
	}
	return false
}

func decodeMaintenanceSnapshot(raw map[string]any, fallbackOpID, fallbackKind string) MaintenanceStatusSnapshot {
	target := raw
	for _, key := range []string{"maintenance.status", "maintenance_status", "maintenance", "result"} {
		if nested, ok := raw[key].(map[string]any); ok {
			target = nested
			break
		}
	}
	out := MaintenanceStatusSnapshot{
		OperationID: fallbackOpID,
		Kind:        fallbackKind,
		Raw:         target,
	}
	if len(target) == 0 {
		return out
	}
	encoded, err := json.Marshal(target)
	if err == nil {
		var parsed struct {
			OperationID string `json:"operation_id"`
			Kind        string `json:"kind"`
			Status      string `json:"status"`
			State       string `json:"state"`
			Message     string `json:"message"`
			Detail      string `json:"detail"`
			Error       string `json:"error"`
			UpdatedAt   string `json:"updated_at"`
		}
		if json.Unmarshal(encoded, &parsed) == nil {
			if strings.TrimSpace(parsed.OperationID) != "" {
				out.OperationID = strings.TrimSpace(parsed.OperationID)
			}
			if strings.TrimSpace(parsed.Kind) != "" {
				out.Kind = strings.TrimSpace(parsed.Kind)
			}
			status := strings.TrimSpace(parsed.Status)
			if status == "" {
				status = strings.TrimSpace(parsed.State)
			}
			out.Status = MaintenanceStatus(status).Normalized()
			if strings.TrimSpace(parsed.Message) != "" {
				out.Message = strings.TrimSpace(parsed.Message)
			} else if strings.TrimSpace(parsed.Detail) != "" {
				out.Message = strings.TrimSpace(parsed.Detail)
			}
			out.Error = strings.TrimSpace(parsed.Error)
			out.UpdatedAt = strings.TrimSpace(parsed.UpdatedAt)
		}
	}
	return out
}
