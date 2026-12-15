package zero

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	// MaintenanceNotifyCapability is the frozen zero.api.v2 capability feature
	// advertised strictly in `result.capabilities.features` when Zero is started
	// with host flag `--maintenance-dir /var/lib/zerodenet/maintenance/v1` and
	// bound to the active authenticated Admin reverse WSS session.
	MaintenanceNotifyCapability = "maintenance.notify.v1"

	MaintenanceNotifyMethod = "maintenance.notify"
	MaintenanceStatusMethod = "maintenance.status"

	MaintenanceKindKernelUpdate = "kernel_update"

	// DefaultMaintenanceHandoffDir is the frozen host-owned handoff directory
	// passed to Zero via `--maintenance-dir /var/lib/zerodenet/maintenance/v1`.
	DefaultMaintenanceHandoffDir = "/var/lib/zerodenet/maintenance/v1"

	// MaintenanceRequestTimeout is the frozen per-request timeout for
	// `maintenance.notify` and `maintenance.status`.
	MaintenanceRequestTimeout = 10 * time.Second

	// MaintenanceMaxRequestBytes is the maximum serialized UTF-8 frame size for
	// maintenance commands and queries.
	MaintenanceMaxRequestBytes = 1024

	// MaintenanceMaxHandoffFileBytes is the maximum size of each handoff JSON
	// file (`binding.json`, `request.json`, `receipt.json`).
	MaintenanceMaxHandoffFileBytes = 4096
)

// Frozen `maintenance.notify.v1` error codes. Business logic MUST branch on
// these structured codes and NEVER inspect human-readable error messages.
const (
	MaintenanceErrInvalidArgument   = "invalid_argument"
	MaintenanceErrPermissionDenied  = "permission_denied"
	MaintenanceErrFeatureDisabled   = "feature_disabled"
	MaintenanceErrUnsupported       = "unsupported"
	MaintenanceErrConflict          = "conflict"
	MaintenanceErrNotFound          = "not_found"
	MaintenanceErrInternal          = "internal"
	MaintenanceErrResourceExhausted = "resource_exhausted"
)

// MaintenanceErrorCode extracts the structured zero.api.v2 error code from err,
// or returns "" when err is not a ControlCommandError.
func MaintenanceErrorCode(err error) string {
	var cmdErr *ControlCommandError
	if errors.As(err, &cmdErr) {
		return strings.TrimSpace(cmdErr.Code)
	}
	return ""
}

// MaintenanceStatus enumerates the 6 canonical states shared across Zero and
// ZBoard. Note that `unknown` is strictly a ZBoard-side reconciliation status
// and is NEVER a valid Zero wire `state`.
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
	return MaintenanceStatus(strings.TrimSpace(string(s)))
}

func (s MaintenanceStatus) IsValid() bool {
	switch s {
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
	switch s {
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
	return s == MaintenanceStatusSucceeded
}

// AllowsNextOperation reports whether the frozen v1 state machine permits a
// strictly larger operation_id to replace the current request.
// Only succeeded, rolled_back, and failed permit replacement; accepted,
// running, and rollback_failed MUST reject larger operation IDs.
func (s MaintenanceStatus) AllowsNextOperation() bool {
	switch s {
	case MaintenanceStatusSucceeded,
		MaintenanceStatusRolledBack,
		MaintenanceStatusFailed:
		return true
	default:
		return false
	}
}

// CanonicalMaintenanceOperationID formats a NodeOperation.ID as the canonical
// unsigned base-10 decimal string required by maintenance.notify.v1.
func CanonicalMaintenanceOperationID(operationID uint) string {
	if operationID == 0 {
		return ""
	}
	return strconv.FormatUint(uint64(operationID), 10)
}

// CanonicalMaintenanceOperationIDUint64 formats a uint64 operation ID (`1..=uint64max`).
func CanonicalMaintenanceOperationIDUint64(operationID uint64) string {
	if operationID == 0 {
		return ""
	}
	return strconv.FormatUint(operationID, 10)
}

// ParseCanonicalMaintenanceOperationIDUint64 strictly validates a canonical
// decimal string in range `1..=18446744073709551615`. Signs, whitespace,
// leading zeros, zero, and overflow are all rejected.
func ParseCanonicalMaintenanceOperationIDUint64(raw string) (uint64, error) {
	if raw == "" {
		return 0, errors.New("operation_id is required")
	}
	if len(raw) > 20 {
		return 0, fmt.Errorf("invalid canonical decimal operation_id %q", raw)
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, fmt.Errorf("invalid canonical decimal operation_id %q", raw)
		}
	}
	if raw[0] == '0' {
		return 0, fmt.Errorf("invalid canonical decimal operation_id %q", raw)
	}
	parsed, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || parsed == 0 || strconv.FormatUint(parsed, 10) != raw {
		return 0, fmt.Errorf("invalid canonical decimal operation_id %q", raw)
	}
	return parsed, nil
}

// ParseCanonicalMaintenanceOperationID parses a canonical decimal operation_id
// into a Go `uint` (for ZBoard `NodeOperation.ID`).
func ParseCanonicalMaintenanceOperationID(raw string) (uint, error) {
	parsed, err := ParseCanonicalMaintenanceOperationIDUint64(raw)
	if err != nil {
		return 0, err
	}
	if parsed > uint64(math.MaxUint) {
		return 0, fmt.Errorf("operation_id %q exceeds platform uint range", raw)
	}
	return uint(parsed), nil
}

// ValidateMaintenanceKind enforces the frozen v1 allowlist (`kernel_update` only).
func ValidateMaintenanceKind(kind string) error {
	if kind != MaintenanceKindKernelUpdate {
		return fmt.Errorf("unsupported maintenance kind %q", kind)
	}
	return nil
}

// MaintenanceNotifyParams is the exact wire payload sent to `maintenance.notify`.
type MaintenanceNotifyParams struct {
	OperationID string `json:"operation_id"`
	Kind        string `json:"kind"`
}

// MaintenanceStatusSnapshot holds the strictly validated response of
// `maintenance.notify` or `maintenance.status`.
type MaintenanceStatusSnapshot struct {
	OperationID      string            `json:"operation_id"`
	Kind             string            `json:"kind"`
	Status           MaintenanceStatus `json:"state"`
	Duplicate        bool              `json:"duplicate,omitempty"`
	AcceptedAtUnixMS *uint64           `json:"accepted_at_unix_ms,omitempty"`
	UpdatedAtUnixMS  *uint64           `json:"updated_at_unix_ms,omitempty"`
	Message          string            `json:"message,omitempty"`
	Error            string            `json:"error,omitempty"`
	TargetVersion    string            `json:"target_version,omitempty"`
	CurrentVersion   string            `json:"current_version,omitempty"`
	Raw              map[string]any    `json:"raw,omitempty"`
}

// SupportsMaintenanceNotify reports whether the current session's
// `result.capabilities.features` strictly advertises `maintenance.notify.v1`.
// Per frozen contract, build_features, version, and prior sessions are NEVER used.
func (c ControlCapabilities) SupportsMaintenanceNotify() bool {
	for _, f := range c.Features {
		if f == MaintenanceNotifyCapability {
			return true
		}
	}
	return false
}

func withMaintenanceTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		return context.WithTimeout(context.Background(), MaintenanceRequestTimeout)
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= MaintenanceRequestTimeout {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, MaintenanceRequestTimeout)
}

// MaintenanceNotifyContext dispatches `maintenance.notify` over zero.api.v2
// and strictly validates every required response field (`accepted=true`,
// exact `operation_id`, exact `kind`, valid `state`, explicit `duplicate` bool).
// An accepted ACK ONLY proves durable handoff — never upgrade completion.
func (c *ControlClient) MaintenanceNotifyContext(ctx context.Context, operationID, kind string) (MaintenanceStatusSnapshot, error) {
	if _, err := ParseCanonicalMaintenanceOperationIDUint64(operationID); err != nil {
		return MaintenanceStatusSnapshot{}, err
	}
	if err := ValidateMaintenanceKind(kind); err != nil {
		return MaintenanceStatusSnapshot{}, err
	}
	params := MaintenanceNotifyParams{
		OperationID: operationID,
		Kind:        kind,
	}
	if encoded, err := json.Marshal(map[string]any{
		"type":   "command",
		"id":     uint64(1),
		"method": MaintenanceNotifyMethod,
		"params": params,
	}); err != nil || len(encoded) > MaintenanceMaxRequestBytes {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("maintenance.notify request exceeds %d-byte limit", MaintenanceMaxRequestBytes)
	}

	reqCtx, cancel := withMaintenanceTimeout(ctx)
	defer cancel()

	var envelope map[string]any
	if err := c.CommandResultContext(reqCtx, MaintenanceNotifyMethod, params, &envelope); err != nil {
		return MaintenanceStatusSnapshot{}, err
	}
	return decodeMaintenanceNotifyResponse(envelope, operationID, kind)
}

// MaintenanceStatusContext queries `maintenance.status` over zero.api.v2 using
// the exact frozen query key `"maintenance.status"` and strictly validates the
// returned `operation_id`, `kind`, and `state`.
func (c *ControlClient) MaintenanceStatusContext(ctx context.Context, operationID string) (MaintenanceStatusSnapshot, error) {
	if _, err := ParseCanonicalMaintenanceOperationIDUint64(operationID); err != nil {
		return MaintenanceStatusSnapshot{}, err
	}
	params := map[string]any{"operation_id": operationID}
	if encoded, err := json.Marshal(map[string]any{
		"type":    "query",
		"id":      uint64(1),
		"request": map[string]any{MaintenanceStatusMethod: params},
	}); err != nil || len(encoded) > MaintenanceMaxRequestBytes {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("maintenance.status request exceeds %d-byte limit", MaintenanceMaxRequestBytes)
	}

	reqCtx, cancel := withMaintenanceTimeout(ctx)
	defer cancel()

	var raw map[string]any
	if err := c.QueryContext(reqCtx, MaintenanceStatusMethod, params, &raw); err != nil {
		return MaintenanceStatusSnapshot{}, err
	}
	return decodeMaintenanceStatusResponse(raw, operationID)
}

func decodeMaintenanceNotifyResponse(envelope map[string]any, expectedOpID, expectedKind string) (MaintenanceStatusSnapshot, error) {
	if len(envelope) == 0 {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: empty maintenance.notify response", ErrControlEvidence)
	}
	accepted, ok := envelope["accepted"].(bool)
	if !ok || !accepted {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: maintenance.notify response missing accepted=true", ErrControlEvidence)
	}
	inner, ok := envelope["result"].(map[string]any)
	if !ok || len(inner) == 0 {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: maintenance.notify response missing result object", ErrControlEvidence)
	}

	opID, ok := inner["operation_id"].(string)
	if !ok || opID != expectedOpID {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: maintenance.notify operation_id mismatch (got %q, want %q)", ErrControlEvidence, opID, expectedOpID)
	}
	kind, ok := inner["kind"].(string)
	if !ok || kind != expectedKind {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: maintenance.notify kind mismatch (got %q, want %q)", ErrControlEvidence, kind, expectedKind)
	}
	stateRaw, ok := inner["state"].(string)
	if !ok {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: maintenance.notify response missing state", ErrControlEvidence)
	}
	state := MaintenanceStatus(stateRaw)
	if !state.IsValid() {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: invalid maintenance.notify state %q", ErrControlEvidence, stateRaw)
	}

	var duplicate bool
	if dupVal, exists := inner["duplicate"]; exists {
		dupBool, ok := dupVal.(bool)
		if !ok {
			return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: maintenance.notify duplicate must be boolean", ErrControlEvidence)
		}
		duplicate = dupBool
	} else if dedupVal, exists := inner["deduplicated"]; exists {
		// Backward-compatible alias during rollout; still requires explicit boolean.
		dedupBool, ok := dedupVal.(bool)
		if !ok {
			return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: maintenance.notify deduplicated must be boolean", ErrControlEvidence)
		}
		duplicate = dedupBool
	} else {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: maintenance.notify response missing duplicate field", ErrControlEvidence)
	}

	if !duplicate && state != MaintenanceStatusAccepted {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: first maintenance.notify must return state=accepted, got %q", ErrControlEvidence, state)
	}

	snap := MaintenanceStatusSnapshot{
		OperationID: opID,
		Kind:        kind,
		Status:      state,
		Duplicate:   duplicate,
		Raw:         inner,
	}
	populateOptionalMaintenanceFields(&snap, inner)
	return snap, nil
}

func decodeMaintenanceStatusResponse(raw map[string]any, expectedOpID string) (MaintenanceStatusSnapshot, error) {
	if len(raw) == 0 {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: empty maintenance.status response", ErrControlEvidence)
	}
	target := raw
	// Support optional compatibility envelope `{"enabled":true,"operation":{...}}`
	// only when top-level direct fields are absent.
	if _, hasTopID := target["operation_id"]; !hasTopID {
		if nested, ok := target["operation"].(map[string]any); ok && len(nested) > 0 {
			target = nested
		}
	}

	opID, ok := target["operation_id"].(string)
	if !ok || opID == "" {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: maintenance.status response missing operation_id", ErrControlEvidence)
	}
	if _, err := ParseCanonicalMaintenanceOperationIDUint64(opID); err != nil {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: invalid maintenance.status operation_id %q", ErrControlEvidence, opID)
	}
	if expectedOpID != "" && opID != expectedOpID {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: maintenance.status operation_id mismatch (got %q, want %q)", ErrControlEvidence, opID, expectedOpID)
	}

	kind, ok := target["kind"].(string)
	if !ok || ValidateMaintenanceKind(kind) != nil {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: invalid or missing maintenance.status kind %q", ErrControlEvidence, kind)
	}

	stateRaw, ok := target["state"].(string)
	if !ok {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: maintenance.status response missing state", ErrControlEvidence)
	}
	state := MaintenanceStatus(stateRaw)
	if !state.IsValid() {
		return MaintenanceStatusSnapshot{}, fmt.Errorf("%w: invalid maintenance.status state %q", ErrControlEvidence, stateRaw)
	}

	snap := MaintenanceStatusSnapshot{
		OperationID: opID,
		Kind:        kind,
		Status:      state,
		Raw:         target,
	}
	populateOptionalMaintenanceFields(&snap, target)
	return snap, nil
}

func populateOptionalMaintenanceFields(snap *MaintenanceStatusSnapshot, obj map[string]any) {
	if v, ok := obj["message"].(string); ok {
		snap.Message = strings.TrimSpace(v)
	}
	if v, ok := obj["error"].(string); ok {
		snap.Error = strings.TrimSpace(v)
	}
	if v, ok := obj["target_version"].(string); ok {
		snap.TargetVersion = strings.TrimPrefix(strings.TrimSpace(v), "v")
	}
	if v, ok := obj["current_version"].(string); ok {
		snap.CurrentVersion = strings.TrimPrefix(strings.TrimSpace(v), "v")
	}
	if v, ok := obj["accepted_at_unix_ms"].(float64); ok && v >= 0 {
		u := uint64(v)
		snap.AcceptedAtUnixMS = &u
	}
	if v, ok := obj["updated_at_unix_ms"].(float64); ok && v >= 0 {
		u := uint64(v)
		snap.UpdatedAtUnixMS = &u
	}
}
