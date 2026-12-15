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
	// identifier advertised in `ApiCapabilities.features` when Zero host config
	// enables `api.maintenance.enabled`.
	MaintenanceNotifyCapability = "maintenance.notify.v1"

	MaintenanceNotifyMethod = "maintenance.notify"
	MaintenanceStatusMethod = "maintenance.status"

	MaintenanceKindKernelUpdate = "kernel_update"

	// DefaultMaintenanceHandoffDir is the host-owned directory configured in
	// `api.maintenance.handoff_dir` (`requests/<op_id>.json` & `status/<op_id>.json`).
	DefaultMaintenanceHandoffDir = "/var/lib/zerodenet/maintenance"
)

// MaintenanceAPIConfig mirrors `zero_config::MaintenanceConfig` under `api.maintenance`.
// Note that in `zerodenet/core`, `api.maintenance` is host-managed and immutable
// over remote `config.apply` / `config.apply_runtime` calls.
type MaintenanceAPIConfig struct {
	Enabled      bool     `json:"enabled"`
	HandoffDir   string   `json:"handoff_dir,omitempty"`
	AllowedKinds []string `json:"allowed_kinds,omitempty"`
}

// DefaultMaintenanceAPIConfig returns the standard ZBoard host-managed
// `api.maintenance` configuration block.
func DefaultMaintenanceAPIConfig() MaintenanceAPIConfig {
	return MaintenanceAPIConfig{
		Enabled:      true,
		HandoffDir:   DefaultMaintenanceHandoffDir,
		AllowedKinds: []string{MaintenanceKindKernelUpdate},
	}
}

// MaintenanceStatus enumerates the canonical cross-repo lifecycle states shared
// between Zero (`zero_api::MaintenanceOperationState`) and ZBoard.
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
// unsigned base-10 decimal string required by the cross-repo maintenance contract.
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
// (`zero_api::MaintenanceNotifyAck`) or `maintenance.status`
// (`zero_api::MaintenanceStatusSnapshot`).
type MaintenanceStatusSnapshot struct {
	Enabled          *bool             `json:"enabled,omitempty"`
	OperationID      string            `json:"operation_id,omitempty"`
	Kind             string            `json:"kind,omitempty"`
	Status           MaintenanceStatus `json:"state,omitempty"`
	Deduplicated     bool              `json:"deduplicated,omitempty"`
	AcceptedAtUnixMS *uint64           `json:"accepted_at_unix_ms,omitempty"`
	UpdatedAtUnixMS  *uint64           `json:"updated_at_unix_ms,omitempty"`
	Message          string            `json:"message,omitempty"`
	Error            string            `json:"error,omitempty"`
	TargetVersion    string            `json:"target_version,omitempty"`
	CurrentVersion   string            `json:"current_version,omitempty"`
	UpdatedAt        string            `json:"updated_at,omitempty"`
	Raw              map[string]any    `json:"raw,omitempty"`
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
// Per contract, a successful ACK only means the notification was validated and
// durably persisted into `<handoff_dir>/requests/<operation_id>.json` (`accepted`)
// — never that the upgrade itself has completed.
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
		// An OK CommandResponse ACK with minimal body means accepted.
		snap.Status = MaintenanceStatusAccepted
	}
	if !snap.Status.IsValid() {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: unexpected maintenance.notify state %q", ErrControlEvidence, snap.Status)
	}
	return snap, nil
}

// MaintenanceStatusContext queries `maintenance.status` over zero.api.v2 using
// the canonical `QueryRequest::MaintenanceStatus` envelope:
// `{"type":"query","request":{"maintenance.status":{"operation_id":"<id>"}}}`.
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
	if err := c.QueryContext(ctx, MaintenanceStatusMethod, params, &raw); err != nil {
		return MaintenanceStatusSnapshot{}, err
	}
	snap := decodeMaintenanceSnapshot(raw, canonicalID, "")
	if snap.Status != "" && !snap.Status.IsValid() {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: unexpected maintenance.status state %q", ErrControlEvidence, snap.Status)
	}
	return snap, nil
}

func decodeMaintenanceSnapshot(raw map[string]any, fallbackOpID, fallbackKind string) MaintenanceStatusSnapshot {
	target := raw
	for _, key := range []string{"maintenance.status", "maintenance_status", "maintenance", "result"} {
		if nested, ok := target[key].(map[string]any); ok {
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

	// Capture top-level `enabled` from `zero_api::MaintenanceStatusSnapshot`.
	if enabled, ok := target["enabled"].(bool); ok {
		out.Enabled = &enabled
	}

	// Unwrap nested `operation` (exact `zero_api::MaintenanceStatusSnapshot.operation`),
	// or fall back to first entry in `recent_operations` when no operation_id was pinned.
	opObj := target
	if nested, ok := target["operation"].(map[string]any); ok {
		opObj = nested
	} else if recent, ok := target["recent_operations"].([]any); ok && len(recent) > 0 {
		if first, ok := recent[0].(map[string]any); ok {
			opObj = first
		}
	}

	encoded, err := json.Marshal(opObj)
	if err == nil {
		var parsed struct {
			OperationID      string  `json:"operation_id"`
			Kind             string  `json:"kind"`
			State            string  `json:"state"`
			Status           string  `json:"status"`
			Deduplicated     bool    `json:"deduplicated"`
			AcceptedAtUnixMS *uint64 `json:"accepted_at_unix_ms"`
			UpdatedAtUnixMS  *uint64 `json:"updated_at_unix_ms"`
			Message          string  `json:"message"`
			Detail           string  `json:"detail"`
			Error            string  `json:"error"`
			TargetVersion    string  `json:"target_version"`
			CurrentVersion   string  `json:"current_version"`
			UpdatedAt        string  `json:"updated_at"`
		}
		if json.Unmarshal(encoded, &parsed) == nil {
			if strings.TrimSpace(parsed.OperationID) != "" {
				out.OperationID = strings.TrimSpace(parsed.OperationID)
			}
			if strings.TrimSpace(parsed.Kind) != "" {
				out.Kind = strings.TrimSpace(parsed.Kind)
			}
			state := strings.TrimSpace(parsed.State)
			if state == "" {
				state = strings.TrimSpace(parsed.Status)
			}
			out.Status = MaintenanceStatus(state).Normalized()
			out.Deduplicated = parsed.Deduplicated
			out.AcceptedAtUnixMS = parsed.AcceptedAtUnixMS
			out.UpdatedAtUnixMS = parsed.UpdatedAtUnixMS
			if strings.TrimSpace(parsed.Message) != "" {
				out.Message = strings.TrimSpace(parsed.Message)
			} else if strings.TrimSpace(parsed.Detail) != "" {
				out.Message = strings.TrimSpace(parsed.Detail)
			}
			out.Error = strings.TrimSpace(parsed.Error)
			out.TargetVersion = strings.TrimPrefix(strings.TrimSpace(parsed.TargetVersion), "v")
			out.CurrentVersion = strings.TrimPrefix(strings.TrimSpace(parsed.CurrentVersion), "v")
			out.UpdatedAt = strings.TrimSpace(parsed.UpdatedAt)
		}
	}
	return out
}
