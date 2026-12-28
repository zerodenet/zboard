package handler

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/application"
	"github.com/zerodenet/zboard/backend/internal/capabilities/jobs"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/capabilities/observability"
	"github.com/zerodenet/zboard/backend/internal/model"
	"github.com/zerodenet/zboard/backend/internal/nodeinstall"
	"gorm.io/gorm"
)

const (
	taskTypeNodeRollback = "node_kernel_rollback"

	zeroMaintenanceAwaitTimeout      = 6 * time.Minute
	zeroMaintenancePollInterval      = 2 * time.Second
	zeroMaintenanceReconnectTimeout  = 45 * time.Second
	zeroMaintenanceOrphanLeaseWindow = 15 * time.Minute
)

var errMaintenanceOutcomeUnknown = errors.New("maintenance outcome unknown pending reconciliation")

type nodeRollbackRequest struct {
	TargetOperationID  uint   `json:"target_operation_id,omitempty"`
	TargetVersion      string `json:"target_version,omitempty"`
	TargetSHA256       string `json:"target_sha256,omitempty"`
	TargetConfigSHA256 string `json:"target_config_sha256,omitempty"`
	IdempotencyKey     string `json:"idempotency_key,omitempty"`
}

type nodeRollbackTaskContent struct {
	RequestedBy        uint   `json:"requested_by"`
	Actor              string `json:"actor"`
	TargetOperationID  uint   `json:"target_operation_id,omitempty"`
	TargetVersion      string `json:"target_version,omitempty"`
	TargetSHA256       string `json:"target_sha256,omitempty"`
	TargetConfigSHA256 string `json:"target_config_sha256,omitempty"`
}

type nodeMaintenanceReconcileRequest struct {
	Renotify bool `json:"renotify,omitempty"`
}

func (h *handlers) maintenanceReports() *maintenanceReportHub {
	h.maintenanceOnce.Do(func() {
		if h.maintenanceHub == nil {
			h.maintenanceHub = newMaintenanceReportHub(h.maintenancePlanDir())
		}
	})
	return h.maintenanceHub
}

func (h *handlers) maintenanceBlobPath(sha string) string {
	return filepath.Join(h.maintenancePlanDir(), "blobs", strings.ToLower(strings.TrimSpace(sha))+".bin")
}

func (h *handlers) storeMaintenanceBlob(binary []byte) (string, error) {
	if len(binary) == 0 {
		return "", errors.New("empty Zero binary")
	}
	sum := sha256.Sum256(binary)
	sha := hex.EncodeToString(sum[:])
	target := h.maintenanceBlobPath(sha)
	if info, err := os.Stat(target); err == nil && info.Size() == int64(len(binary)) {
		return sha, nil
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".blob-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(binary); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	_ = os.Chmod(tmpName, 0o600)
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	return sha, nil
}

func (h *handlers) loadMaintenanceBlob(ctx context.Context, sha string) ([]byte, error) {
	sha = strings.ToLower(strings.TrimSpace(sha))
	if !isHexSHA256(sha) {
		return nil, errors.New("invalid binary sha256")
	}
	if data, err := os.ReadFile(h.maintenanceBlobPath(sha)); err == nil {
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) == sha {
			return data, nil
		}
		return nil, errors.New("cached maintenance artifact digest mismatch")
	}
	if data, err := h.offlineKernelStore().Load(ctx, sha); err == nil {
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) == sha {
			return data, nil
		}
		return nil, errors.New("offline kernel artifact digest mismatch")
	}
	return nil, os.ErrNotExist
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (h *handlers) authenticateZeroMaintenanceNode(r *http.Request) (network.EventNode, error) {
	sourceID := strings.TrimSpace(r.Header.Get("X-Zero-Source-Id"))
	if sourceID == "" {
		return network.EventNode{}, errors.New("X-Zero-Source-Id header is required")
	}
	return h.authenticateZeroEvent(r, sourceID)
}

// loadExecutableMaintenancePlan enforces authorization, operation liveness,
// expiration, and target immutability BEFORE serving a maintenance plan or
// binary artifact. Historical/finalized or expired operations are rejected.
func (h *handlers) loadExecutableMaintenancePlan(ctx context.Context, opID, nodeID uint) (nodeMaintenancePlan, model.NodeOperation, int, string) {
	var op model.NodeOperation
	if err := h.services.NodeMaintenance.Operation(ctx, opID, &op); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nodeMaintenancePlan{}, model.NodeOperation{}, http.StatusNotFound, "maintenance operation not found"
		}
		return nodeMaintenancePlan{}, model.NodeOperation{}, http.StatusInternalServerError, err.Error()
	}
	if op.NodeID != nodeID {
		return nodeMaintenancePlan{}, model.NodeOperation{}, http.StatusForbidden, "maintenance operation belongs to another node"
	}
	if committed, isTerminal := committedOperationStatus(op); isTerminal {
		// Clean up any stale residual plan file so it cannot be claimed again.
		h.deleteMaintenancePlan(op.ID)
		return nodeMaintenancePlan{}, model.NodeOperation{}, http.StatusGone, fmt.Sprintf("maintenance operation %d is already finalized (%s) and no longer executable", op.ID, committed)
	}
	if op.Status != "running" && op.Status != "unknown" {
		return nodeMaintenancePlan{}, model.NodeOperation{}, http.StatusGone, fmt.Sprintf("maintenance operation %d is in non-executable status %q", op.ID, op.Status)
	}
	plan, err := h.loadMaintenancePlan(opID)
	if err != nil {
		return nodeMaintenancePlan{}, model.NodeOperation{}, http.StatusNotFound, "maintenance plan not found"
	}
	if plan.NodeID != nodeID {
		return nodeMaintenancePlan{}, model.NodeOperation{}, http.StatusForbidden, "maintenance operation belongs to another node"
	}
	if !plan.ExpiresAt.IsZero() && time.Now().UTC().After(plan.ExpiresAt) {
		return nodeMaintenancePlan{}, model.NodeOperation{}, http.StatusGone, "maintenance plan has expired"
	}
	// Verify locked target immutability against DB record for ALL operations, including rollbacks.
	if op.DesiredVersion != "" && plan.DesiredVersion != "" && strings.TrimPrefix(strings.TrimSpace(op.DesiredVersion), "v") != strings.TrimPrefix(strings.TrimSpace(plan.DesiredVersion), "v") {
		return nodeMaintenancePlan{}, model.NodeOperation{}, http.StatusConflict, "maintenance plan target version drifted from locked operation"
	}
	if op.DesiredSHA256 != "" && plan.DesiredSHA256 != "" && strings.ToLower(strings.TrimSpace(op.DesiredSHA256)) != strings.ToLower(strings.TrimSpace(plan.DesiredSHA256)) {
		return nodeMaintenancePlan{}, model.NodeOperation{}, http.StatusConflict, "maintenance plan target binary sha256 drifted from locked operation"
	}
	return plan, op, http.StatusOK, ""
}

// ZeroMaintenancePlanHandler serves the locked, per-node isolated maintenance
// plan for an active operation to the authenticated target node.
// GET /api/zero/maintenance/operations/:id/plan
func (h *handlers) ZeroMaintenancePlanHandler(w http.ResponseWriter, r *http.Request) {
	eventNode, err := h.authenticateZeroMaintenanceNode(r)
	if err != nil {
		Unauthorized(w, err.Error())
		return
	}
	opID, err := parseMaintenanceOperationPathID(r.URL.Path)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	plan, _, statusCode, msg := h.loadExecutableMaintenancePlan(r.Context(), opID, eventNode.ID)
	if statusCode != http.StatusOK {
		writeJSON(w, statusCode, msg, nil)
		return
	}

	panelURL, urlErr := h.resolveTrustedPanelURL()
	if urlErr != nil {
		panelURL = strings.TrimRight(h.resolvePanelPublicURL(r), "/")
	}
	opIDStr := zeroadapter.CanonicalMaintenanceOperationID(plan.OperationID)
	artifactURL := ""
	if plan.DesiredSHA256 != "" && panelURL != "" {
		artifactURL = fmt.Sprintf("%s/api/zero/maintenance/operations/%s/artifact", panelURL, opIDStr)
	}
	rollbackTarget := ""
	if plan.RollbackTargetOpID > 0 {
		rollbackTarget = zeroadapter.CanonicalMaintenanceOperationID(plan.RollbackTargetOpID)
	}

	if wantsEnvFormat(r) {
		writeEnvKV(w, [][2]string{
			{"OPERATION_ID", opIDStr},
			{"KIND", plan.Kind},
			{"ACTION", plan.Action},
			{"DESIRED_VERSION", plan.DesiredVersion},
			{"DESIRED_SHA256", plan.DesiredSHA256},
			{"CONFIG_SHA256", plan.ConfigSHA256},
			{"ARTIFACT_URL", artifactURL},
			{"ROLLBACK_TARGET_OPERATION_ID", rollbackTarget},
			{"RUNTIME_CONFIG_B64", base64.StdEncoding.EncodeToString(plan.RuntimeConfig)},
			{"MANAGE_SCRIPT_B64", base64.StdEncoding.EncodeToString(nodeinstall.Script)},
		})
		return
	}

	OK(w, map[string]any{
		"operation_id":                 opIDStr,
		"kind":                         plan.Kind,
		"action":                       plan.Action,
		"desired_version":              plan.DesiredVersion,
		"desired_sha256":               plan.DesiredSHA256,
		"config_sha256":                plan.ConfigSHA256,
		"artifact_url":                 artifactURL,
		"rollback_target_operation_id": rollbackTarget,
		"runtime_config":               json.RawMessage(plan.RuntimeConfig),
	})
}

// ZeroMaintenanceArtifactHandler streams the SHA-256-verified Zero binary for
// an active bootstrap or maintenance operation to the authenticated target node.
// GET /api/zero/maintenance/operations/:id/artifact
func (h *handlers) ZeroMaintenanceArtifactHandler(w http.ResponseWriter, r *http.Request) {
	eventNode, err := h.authenticateZeroMaintenanceNode(r)
	if err != nil {
		Unauthorized(w, err.Error())
		return
	}
	opID, err := parseMaintenanceOperationPathID(r.URL.Path)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	plan, _, statusCode, msg := h.loadExecutableMaintenancePlan(r.Context(), opID, eventNode.ID)
	if statusCode != http.StatusOK {
		writeJSON(w, statusCode, msg, nil)
		return
	}
	if plan.DesiredSHA256 == "" {
		NotFound(w)
		return
	}
	binary, err := h.loadMaintenanceBlob(r.Context(), plan.DesiredSHA256)
	if err != nil {
		NotFound(w)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Zero-Artifact-SHA256", plan.DesiredSHA256)
	w.Header().Set("Content-Length", strconv.Itoa(len(binary)))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(binary)
}

func committedOperationStatus(op model.NodeOperation) (zeroadapter.MaintenanceStatus, bool) {
	switch op.Status {
	case "succeeded":
		return zeroadapter.MaintenanceStatusSucceeded, true
	case "failed":
		switch op.Phase {
		case "rolled_back":
			return zeroadapter.MaintenanceStatusRolledBack, true
		case "rollback_failed":
			return zeroadapter.MaintenanceStatusRollbackFailed, true
		default:
			return zeroadapter.MaintenanceStatusFailed, true
		}
	default:
		return "", false
	}
}

func validateMaintenanceSuccessEvidence(op model.NodeOperation, plan *nodeMaintenancePlan, report nodeMaintenanceReport) error {
	if strings.TrimSpace(report.InstalledVersion) == "" {
		return errors.New("succeeded receipt missing actual installed_version")
	}
	if !isHexSHA256(report.InstalledSHA256) {
		return errors.New("succeeded receipt missing valid actual installed_sha256")
	}
	if !isHexSHA256(report.AppliedConfigSHA256) {
		return errors.New("succeeded receipt missing valid actual applied_config_sha256")
	}
	expectedVersion := strings.TrimPrefix(strings.TrimSpace(op.DesiredVersion), "v")
	if expectedVersion == "" && plan != nil {
		expectedVersion = strings.TrimPrefix(strings.TrimSpace(plan.DesiredVersion), "v")
	}
	if expectedVersion != "" && strings.TrimPrefix(strings.TrimSpace(report.InstalledVersion), "v") != expectedVersion {
		return fmt.Errorf("actual installed_version %q does not match locked desired_version %q", report.InstalledVersion, expectedVersion)
	}
	expectedBinarySHA := strings.ToLower(strings.TrimSpace(op.DesiredSHA256))
	if plan != nil && strings.TrimSpace(plan.DesiredSHA256) != "" {
		planSHA := strings.ToLower(strings.TrimSpace(plan.DesiredSHA256))
		if expectedBinarySHA != "" && expectedBinarySHA != planSHA {
			return errors.New("operation and plan disagree on desired_sha256")
		}
		expectedBinarySHA = planSHA
	}
	if expectedBinarySHA != "" && strings.ToLower(strings.TrimSpace(report.InstalledSHA256)) != expectedBinarySHA {
		return fmt.Errorf("actual installed_sha256 %q does not match locked desired_sha256 %q", report.InstalledSHA256, expectedBinarySHA)
	}
	if plan != nil && strings.TrimSpace(plan.ConfigSHA256) != "" && strings.ToLower(strings.TrimSpace(report.AppliedConfigSHA256)) != strings.ToLower(strings.TrimSpace(plan.ConfigSHA256)) {
		return fmt.Errorf("actual applied_config_sha256 %q does not match locked config_sha256 %q", report.AppliedConfigSHA256, plan.ConfigSHA256)
	}
	return nil
}

// ZeroMaintenanceReportHandler receives status callbacks from the node-side
// executor (`zboard-zero-manage`).
//
// Security & correctness invariants:
//   - Authenticated by per-node Connector Bearer + X-Zero-Source-Id (403 cross-node).
//   - Executor may never report `accepted`.
//   - Conflicting late terminal states return 409 Conflict without mutation.
//   - `succeeded` MUST include complete actual evidence (version, binary SHA, config SHA)
//     matching locked targets; missing/contradictory evidence returns 422 and marks `unknown`.
//   - An HTTP callback alone NEVER marks a node `healthy`/`succeeded` without live
//     post-activation control-link health evidence!
//
// POST /api/zero/maintenance/operations/:id/report
func (h *handlers) ZeroMaintenanceReportHandler(w http.ResponseWriter, r *http.Request) {
	eventNode, err := h.authenticateZeroMaintenanceNode(r)
	if err != nil {
		Unauthorized(w, err.Error())
		return
	}
	opID, err := parseMaintenanceOperationPathID(r.URL.Path)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	fields, err := decodeKeyValueOrJSON(r, 32<<10)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	status := zeroadapter.MaintenanceStatus(strings.ToLower(strings.TrimSpace(fields["status"])))
	if !status.IsValid() || status == zeroadapter.MaintenanceStatusAccepted {
		BadRequest(w, "invalid executor maintenance status (accepted is reserved for Zero handoff)")
		return
	}

	// Serialize concurrent report callbacks for the same operation so receipt
	// immutability and conflict checks cannot race.
	unlockOp := h.maintenanceReports().LockOperation(opID)
	defer unlockOp()

	var op model.NodeOperation
	if err := h.services.NodeMaintenance.Operation(r.Context(), opID, &op); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			NotFound(w)
			return
		}
		ServerError(w, err)
		return
	}
	if op.NodeID != eventNode.ID {
		Forbidden(w, "maintenance operation belongs to another node")
		return
	}

	now := time.Now().UTC()
	report := nodeMaintenanceReport{
		OperationID:         op.ID,
		NodeID:              eventNode.ID,
		Status:              status,
		Message:             truncateKernelError(fields["message"]),
		Error:               truncateKernelError(fields["error"]),
		PlatformOS:          strings.TrimSpace(fields["platform_os"]),
		Architecture:        strings.TrimSpace(fields["architecture"]),
		Libc:                strings.TrimSpace(fields["libc"]),
		InstalledVersion:    strings.TrimPrefix(strings.TrimSpace(fields["installed_version"]), "v"),
		InstalledSHA256:     strings.ToLower(strings.TrimSpace(fields["installed_sha256"])),
		AppliedConfigSHA256: strings.ToLower(strings.TrimSpace(fields["applied_config_sha256"])),
		ReportedAt:          now,
	}

	// Enforce terminal immutability & strict evidence consistency across BOTH
	// committed DB state AND any previously persisted terminal executor receipt.
	// Same terminal status with different artifact/version/config evidence MUST
	// be rejected with 409 Conflict instead of treated as idempotent!
	existingReceipt, hasExisting := h.loadMaintenanceReceipt(op.ID)
	if committed, isTerminal := committedOperationStatus(op); isTerminal {
		if status != committed {
			writeJSON(w, http.StatusConflict, fmt.Sprintf("operation %d already finalized as %s; conflicting status %s rejected", op.ID, committed, status), nil)
			return
		}
		if hasExisting && existingReceipt.Status.IsTerminal() {
			if reason, conflict := maintenanceReceiptEvidenceConflict(existingReceipt, report); conflict {
				writeJSON(w, http.StatusConflict, fmt.Sprintf("operation %d already finalized with different evidence (%s)", op.ID, reason), nil)
				return
			}
		} else if committed == zeroadapter.MaintenanceStatusSucceeded {
			if op.DesiredVersion != "" && report.InstalledVersion != "" && report.InstalledVersion != strings.TrimPrefix(strings.TrimSpace(op.DesiredVersion), "v") {
				writeJSON(w, http.StatusConflict, fmt.Sprintf("operation %d already finalized for version %q; conflicting version %q rejected", op.ID, op.DesiredVersion, report.InstalledVersion), nil)
				return
			}
			if op.DesiredSHA256 != "" && report.InstalledSHA256 != "" && report.InstalledSHA256 != strings.ToLower(strings.TrimSpace(op.DesiredSHA256)) {
				writeJSON(w, http.StatusConflict, fmt.Sprintf("operation %d already finalized for sha256 %q; conflicting sha256 %q rejected", op.ID, op.DesiredSHA256, report.InstalledSHA256), nil)
				return
			}
		}
		OK(w, map[string]any{
			"accepted":     true,
			"verified":     committed == zeroadapter.MaintenanceStatusSucceeded,
			"operation_id": zeroadapter.CanonicalMaintenanceOperationID(op.ID),
			"status":       string(committed),
			"idempotent":   true,
		})
		return
	}
	if hasExisting && existingReceipt.Status.IsTerminal() {
		if reason, conflict := maintenanceReceiptEvidenceConflict(existingReceipt, report); conflict {
			writeJSON(w, http.StatusConflict, fmt.Sprintf("operation %d already recorded terminal receipt %s with different evidence (%s)", op.ID, existingReceipt.Status, reason), nil)
			return
		}
		// Idempotent replay of the exact same terminal status and evidence:
		// re-attempt live verification for `succeeded` using preserved evidence.
		if existingReceipt.Status == zeroadapter.MaintenanceStatusSucceeded {
			if h.maintenanceReports().HasWaiter(op.ID) {
				writeJSON(w, http.StatusAccepted, "executor receipt recorded; verification in progress", map[string]any{
					"accepted": true, "verified": false, "idempotent": true,
					"operation_id": zeroadapter.CanonicalMaintenanceOperationID(op.ID), "status": "awaiting_verification",
				})
				return
			}
			var existingPlan *nodeMaintenancePlan
			if loaded, loadErr := h.loadMaintenancePlan(op.ID); loadErr == nil {
				existingPlan = &loaded
			}
			if node, loadErr := h.loadNodeContext(r.Context(), op.NodeID); loadErr == nil {
				verifyCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
				probe, vErr := h.tryVerifyLivePostActivationEvidence(verifyCtx, node, op, existingPlan, existingReceipt)
				cancel()
				if vErr == nil {
					if err := h.finalizeMaintenanceOperation(r.Context(), op, existingReceipt, &probe); err == nil {
						OK(w, map[string]any{
							"accepted":     true,
							"verified":     true,
							"operation_id": zeroadapter.CanonicalMaintenanceOperationID(op.ID),
							"status":       string(zeroadapter.MaintenanceStatusSucceeded),
							"idempotent":   true,
						})
						return
					}
				}
			}
			writeJSON(w, http.StatusAccepted, "executor succeeded receipt already recorded; still awaiting fresh post-activation verification", map[string]any{
				"accepted":     true,
				"verified":     false,
				"operation_id": zeroadapter.CanonicalMaintenanceOperationID(op.ID),
				"status":       "awaiting_verification",
				"idempotent":   true,
			})
			return
		}
		OK(w, map[string]any{
			"accepted":     true,
			"verified":     true,
			"operation_id": zeroadapter.CanonicalMaintenanceOperationID(op.ID),
			"status":       string(existingReceipt.Status),
			"idempotent":   true,
		})
		return
	}

	var planPtr *nodeMaintenancePlan
	if loaded, loadErr := h.loadMaintenancePlan(op.ID); loadErr == nil {
		planPtr = &loaded
	}

	if status == zeroadapter.MaintenanceStatusSucceeded {
		if evErr := validateMaintenanceSuccessEvidence(op, planPtr, report); evErr != nil {
			_ = h.markMaintenanceUnknown(r.Context(), op, fmt.Sprintf("执行器回传 succeeded 但缺少或矛盾实际证据：%v", evErr))
			writeJSON(w, http.StatusUnprocessableEntity, evErr.Error(), map[string]any{
				"accepted":     false,
				"verified":     false,
				"operation_id": zeroadapter.CanonicalMaintenanceOperationID(op.ID),
				"status":       "unknown",
			})
			return
		}
	}

	// Persist durable receipt before acknowledging so panel restart never loses it.
	if status.IsTerminal() {
		if err := h.saveMaintenanceReceipt(report); err != nil {
			if errors.Is(err, errMaintenanceReceiptConflict) {
				writeJSON(w, http.StatusConflict, err.Error(), nil)
				return
			}
			ServerError(w, fmt.Errorf("persist maintenance receipt: %w", err))
			return
		}
	}

	hasWaiters := h.maintenanceReports().Record(report)

	if status == zeroadapter.MaintenanceStatusRunning {
		if err := h.updateMaintenancePhase(r.Context(), op.ID, op.NodeID, "maintenance_running"); err != nil {
			ServerError(w, err)
			return
		}
		OK(w, map[string]any{
			"accepted":     true,
			"verified":     false,
			"operation_id": zeroadapter.CanonicalMaintenanceOperationID(op.ID),
			"status":       string(status),
		})
		return
	}

	// Failure terminal states (rolled_back / failed / rollback_failed):
	// When no in-process waiter is listening, finalize immediately.
	if status != zeroadapter.MaintenanceStatusSucceeded {
		if !hasWaiters {
			if err := h.finalizeMaintenanceOperation(r.Context(), op, report, nil); err != nil {
				ServerError(w, err)
				return
			}
		}
		OK(w, map[string]any{
			"accepted":     true,
			"verified":     true,
			"operation_id": zeroadapter.CanonicalMaintenanceOperationID(op.ID),
			"status":       string(status),
		})
		return
	}

	// status == succeeded:
	// An HTTP callback alone NEVER proves the upgraded/installed Zero is live and
	// healthy! Advance to awaiting_verification; if no in-process waiter is active,
	// attempt immediate live post-activation control-link verification.
	if err := h.updateMaintenancePhase(r.Context(), op.ID, op.NodeID, "awaiting_verification"); err != nil {
		ServerError(w, err)
		return
	}
	if !hasWaiters {
		node, loadErr := h.loadNodeContext(r.Context(), op.NodeID)
		if loadErr == nil {
			verifyCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			probe, vErr := h.tryVerifyLivePostActivationEvidence(verifyCtx, node, op, planPtr, report)
			cancel()
			if vErr == nil {
				if err := h.finalizeMaintenanceOperation(r.Context(), op, report, &probe); err != nil {
					ServerError(w, err)
					return
				}
				OK(w, map[string]any{
					"accepted":     true,
					"verified":     true,
					"operation_id": zeroadapter.CanonicalMaintenanceOperationID(op.ID),
					"status":       string(zeroadapter.MaintenanceStatusSucceeded),
				})
				return
			}
		}
		writeJSON(w, http.StatusAccepted, "executor receipt recorded; awaiting fresh post-activation control-link health verification", map[string]any{
			"accepted":     true,
			"verified":     false,
			"operation_id": zeroadapter.CanonicalMaintenanceOperationID(op.ID),
			"status":       "awaiting_verification",
		})
		return
	}

	OK(w, map[string]any{
		"accepted":     true,
		"verified":     false,
		"operation_id": zeroadapter.CanonicalMaintenanceOperationID(op.ID),
		"status":       "awaiting_verification",
	})
}

func (h *handlers) updateMaintenancePhase(ctx context.Context, opID, nodeID uint, phase string) error {
	return h.services.NodeMaintenance.UpdatePhase(ctx, opID, nodeID, phase)
}

// markMaintenanceUnknown records an uncertain outcome (`unknown`) without
// deleting the maintenance plan or falsely marking the operation succeeded or
// failed. Recovery continues reconciling the exact same operation_id.
func (h *handlers) markMaintenanceUnknown(ctx context.Context, op model.NodeOperation, reason string) error {
	reason = truncateKernelError(strings.TrimSpace(reason))
	if reason == "" {
		reason = "维护结果待核对（ACK 丢失、连接中断或验收未完成），将沿用原操作号持续核对"
	}
	return h.services.NodeMaintenance.MarkUnknown(ctx, op, reason)
}

// checkNodeMaintenanceBlocked enforces the frozen state machine rule that no
// newer operation_id may be initiated while a prior operation is in-flight,
// uncertain (`unknown`), or in `rollback_failed` (which requires explicit
// operator repair & acknowledgment).
func (h *handlers) checkNodeMaintenanceBlocked(ctx context.Context, nodeID uint) error {
	return h.services.NodeMaintenance.CheckBlocked(ctx, nodeID)
}

// finalizeMaintenanceOperation commits a terminal maintenance state to DB.
// For `succeeded`, `verifiedProbe` MUST be non-nil (proving live post-activation
// control-link health or verified SSH probe) and actual evidence MUST be present.
func (h *handlers) finalizeMaintenanceOperation(ctx context.Context, op model.NodeOperation, report nodeMaintenanceReport, verifiedProbe *kernelProbe) error {
	now := report.ReportedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if report.Status == zeroadapter.MaintenanceStatusSucceeded {
		if verifiedProbe == nil || !verifiedProbe.Installed || strings.TrimSpace(verifiedProbe.Version) == "" {
			return h.markMaintenanceUnknown(ctx, op, "缺少激活后新连接或实时健康验收证据，拒绝直接判定成功")
		}
	}

	var live network.KernelProbe
	if verifiedProbe != nil {
		live = kernelProbeCapability(*verifiedProbe)
	}
	err := h.services.NodeMaintenance.Finalize(ctx, op, network.KernelMaintenanceResult{
		Status: string(report.Status), Message: report.Message, Error: report.Error, InstalledVersion: report.InstalledVersion, InstalledSHA256: report.InstalledSHA256, AppliedConfigSHA256: report.AppliedConfigSHA256, PlatformOS: report.PlatformOS, Architecture: report.Architecture, Libc: report.Libc,
	}, live, now)
	if err == nil && report.Status.IsTerminal() {
		h.deleteMaintenancePlan(op.ID)
	}
	return err
}

// isDefinitePreHandoffRejection reports whether a `maintenance.notify` error
// came from an explicit structured Zero rejection before handoff could happen.
// Transport drops, timeouts, and malformed ACKs return false -> `unknown`.
func isDefinitePreHandoffRejection(err error) bool {
	switch zeroadapter.MaintenanceErrorCode(err) {
	case zeroadapter.MaintenanceErrInvalidArgument,
		zeroadapter.MaintenanceErrPermissionDenied,
		zeroadapter.MaintenanceErrFeatureDisabled,
		zeroadapter.MaintenanceErrUnsupported,
		zeroadapter.MaintenanceErrConflict:
		return true
	default:
		return false
	}
}

// reconcileNodeViaControlLink performs an SSH-free Zero kernel upgrade,
// downgrade, or repair using the frozen `maintenance.notify.v1` contract.
func (h *handlers) reconcileNodeViaControlLink(ctx context.Context, node model.Node, session *zeroControlLinkSession, action network.BatchResourceAction) error {
	if blockErr := h.checkNodeMaintenanceBlocked(ctx, node.ID); blockErr != nil {
		return blockErr
	}
	state := h.services.KernelReconciliationState()
	operation, err := state.Begin(ctx, network.KernelDetectionRequest{NodeID: node.ID, ActorID: action.ActorID})
	if err != nil {
		return err
	}

	// Own callbacks before notify can arrive, through reconnect verification
	// and the final database commit. Recovery takes over only after we exit.
	reports, unsubscribe := h.maintenanceReports().Subscribe(operation.ID)
	defer unsubscribe()

	failPreHandoff := func(cause error) error {
		h.deleteMaintenancePlan(operation.ID)
		finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), network.KernelDetectionFinalizeTimeout)
		defer cancel()
		_ = state.Fail(finalizeCtx, operation, cause)
		return cause
	}
	markUnknown := func(cause error) error {
		// NEVER delete the maintenance plan on uncertain outcomes!
		markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), network.KernelDetectionFinalizeTimeout)
		defer cancel()
		_ = h.markMaintenanceUnknown(markCtx, model.NodeOperation{ID: operation.ID, NodeID: node.ID}, cause.Error())
		return fmt.Errorf("%w: %v", errMaintenanceOutcomeUnknown, cause)
	}

	setPhase := func(phase string) error {
		next, err := state.SetPhase(ctx, operation, phase)
		if err == nil {
			operation = next
		}
		return err
	}

	if err := setPhase("detecting"); err != nil {
		return failPreHandoff(err)
	}
	probe, err := h.probeNodeKernelViaControlLink(ctx, node, session)
	if err != nil {
		return failPreHandoff(err)
	}
	if probe.OperatingSystem == "" {
		probe.OperatingSystem = "linux unknown"
	}
	if probe.Architecture == "" {
		probe.Architecture = "x86_64"
	}
	if probe.Libc == "" {
		probe.Libc = "musl"
	}
	if err := state.RecordProbe(ctx, operation, kernelProbeCapability(probe)); err != nil {
		return failPreHandoff(err)
	}

	if err := setPhase("resolving_release"); err != nil {
		return failPreHandoff(err)
	}
	var release zeroRelease
	var binary []byte
	var binarySHA string
	if action.KernelArtifactID != "" {
		targetOS, targetArch, targetABI := targetPlatformForKernelProbe(probe, node)
		binary, err = h.loadLocalKernelBinary(ctx, action.KernelArtifactID, action.KernelVersion, targetOS, targetArch, targetABI)
		if err != nil {
			return failPreHandoff(fmt.Errorf("load verified local kernel artifact: %w", err))
		}
		binarySHA = action.KernelArtifactID
		release = zeroRelease{
			Version:        action.KernelVersion,
			Tag:            "v" + action.KernelVersion,
			ArtifactURL:    "local-upload:" + action.KernelArtifactID,
			ArtifactSHA256: action.KernelArtifactID,
			ArtifactSize:   int64(len(binary)),
			OfflineID:      action.KernelArtifactID,
			PlatformOS:     targetOS,
			PlatformArch:   targetArch,
			PlatformABI:    targetABI,
		}
	} else {
		release, err = h.resolveZeroRelease(ctx, probe, action.KernelVersion)
		if err != nil {
			return failPreHandoff(errors.New(zeroadapter.SanitizeDiagnosticError(err.Error())))
		}
	}
	if next, err := state.RecordRelease(ctx, operation, kernelReleaseCapability(release)); err != nil {
		return failPreHandoff(err)
	} else {
		operation = next
	}

	if err := setPhase("preparing_connector_credential"); err != nil {
		return failPreHandoff(err)
	}
	trafficCred, err := h.prepareNodeTrafficReportCredential(ctx, node)
	if err != nil {
		return failPreHandoff(err)
	}
	if trafficCred != nil {
		if err := state.EnsureTrafficCredential(ctx, operation, *trafficCred); err != nil {
			return failPreHandoff(err)
		}
	}
	connectorCred, err := h.nodeConnectorCredential(node)
	if err != nil {
		return failPreHandoff(err)
	}
	if err := h.services.NodeCredentialReconciliation(h.credentialCipher, true).ReconcileNode(ctx, node.ID); err != nil {
		return failPreHandoff(fmt.Errorf("reconcile node subscription credentials: %w", err))
	}
	deviceLoad := h.deviceLoadForPublication(ctx, node, probe)
	controlLink, suppressExtended := h.controlLinkForPublication(node, probe)
	suppressDetour := h.controlLinkDetourSuppressed(node, probe)
	// During maintenance install/upgrade/downgrade to a different release binary,
	// conservatively omit runtime.tcp_half_close_probe_target until the target
	// kernel boots and advertises diagnostic_tcp_half_close_v1.
	suppressHalfCloseTarget := true
	if !action.AllowDowngrade &&
		strings.TrimPrefix(strings.TrimSpace(probe.Version), "v") != "" &&
		strings.TrimPrefix(strings.TrimSpace(probe.Version), "v") == strings.TrimPrefix(strings.TrimSpace(release.Version), "v") {
		suppressHalfCloseTarget = h.tcpHalfCloseProbeTargetSuppressed(node, probe)
	}
	runtimeConfig, configSHA, _, err := h.compileNodeRuntimeConfigForCapabilities(
		ctx, node, connectorCred.Raw, false, deviceLoad, controlLink, suppressExtended, suppressDetour, suppressHalfCloseTarget,
	)
	if err != nil {
		return failPreHandoff(err)
	}

	if network.CompareKernelVersions(probe.Version, release.Version) > 0 && !action.AllowDowngrade {
		cause := fmt.Errorf("installed Zero %s is newer than selected release %s; set allow_downgrade only after explicit operator confirmation", probe.Version, release.Version)
		return state.BlockDowngrade(ctx, operation, kernelProbeCapability(probe), kernelReleaseCapability(release), configSHA, cause)
	}

	if err := setPhase("downloading"); err != nil {
		return failPreHandoff(err)
	}
	if len(binary) == 0 {
		binary, binarySHA, err = h.downloadZeroBinaryWithCache(ctx, release)
		if err != nil {
			return failPreHandoff(errors.New(zeroadapter.SanitizeDiagnosticError(err.Error())))
		}
	}
	releaseCacheGuard := h.verifiedReleaseCache().Acquire(binarySHA)
	defer releaseCacheGuard()
	cachedSHA, err := h.storeMaintenanceBlob(binary)
	if err != nil {
		return failPreHandoff(fmt.Errorf("cache maintenance binary: %w", err))
	}
	binarySHA = cachedSHA
	// Lock node_operations.desired_sha256 to the extracted binary SHA-256 (not the .tar.gz archive SHA-256)
	// so executor receipts and post-restart reconciliation verify the exact executable digest.
	if err := h.services.NodeMaintenance.PinDigest(ctx, operation.ID, binarySHA); err != nil {
		return failPreHandoff(err)
	}

	opAction := network.ClassifyKernelAction(kernelProbeCapability(probe), release.Version, binarySHA, configSHA)
	if opAction == "manual_review" && action.AllowDowngrade {
		opAction = "downgrade"
	}
	if opAction == "none" && probe.BinarySHA256 == "" && probe.Version != release.Version {
		opAction = "upgrade"
	}
	if next, err := state.RecordAction(ctx, operation, opAction); err != nil {
		return failPreHandoff(err)
	} else {
		operation = next
	}
	if opAction == "none" {
		finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), network.KernelDetectionFinalizeTimeout)
		defer cancel()
		_, err := state.Complete(finalizeCtx, operation, kernelProbeCapability(probe), kernelReleaseCapability(release), binarySHA, configSHA, "Zero is already at the desired version and configuration", false, true, "")
		return err
	}

	// Same-binary configuration-only change: apply directly over control link without restart!
	if opAction == "configure" {
		if _, _, err := h.publishNodeConfigWithOwnerLocked(ctx, node.ID, 0, action.ActorID, operation.ID, false, time.Now()); err != nil {
			return failPreHandoff(err)
		}
		finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), network.KernelDetectionFinalizeTimeout)
		defer cancel()
		_, err := state.Complete(finalizeCtx, operation, kernelProbeCapability(probe), kernelReleaseCapability(release), binarySHA, configSHA, "Zero configuration synchronized over reverse control link", true, true, "")
		return err
	}

	// Capture pre-activation session identity so post-activation verification
	// proves a fresh Zero process actually replaced the old one.
	prevCoreID := session.CoreInstanceID()
	now := time.Now().UTC()
	plan := nodeMaintenancePlan{
		OperationID:            operation.ID,
		NodeID:                 node.ID,
		Kind:                   zeroadapter.MaintenanceKindKernelUpdate,
		Action:                 opAction,
		DesiredVersion:         release.Version,
		DesiredSHA256:          binarySHA,
		ArchiveSHA256:          release.ArtifactSHA256,
		ArtifactName:           release.ArtifactName,
		GitCommit:              release.GitCommit,
		TrustSource:            release.TrustSource,
		ConfigSHA256:           configSHA,
		RuntimeConfig:          runtimeConfig,
		PreviousCoreInstanceID: prevCoreID,
		ActivationStartedAt:    now,
		CreatedAt:              now,
		ExpiresAt:              now.Add(maintenancePlanDefaultTTL),
	}
	if err := h.saveMaintenancePlan(plan); err != nil {
		return failPreHandoff(fmt.Errorf("save maintenance plan: %w", err))
	}

	if err := setPhase("notifying_maintenance"); err != nil {
		return failPreHandoff(err)
	}
	opIDStr := zeroadapter.CanonicalMaintenanceOperationID(operation.ID)
	ack, notifyErr := session.Client().MaintenanceNotifyContext(ctx, opIDStr, zeroadapter.MaintenanceKindKernelUpdate)
	if notifyErr != nil {
		if isDefinitePreHandoffRejection(notifyErr) {
			return failPreHandoff(fmt.Errorf("Zero rejected maintenance.notify (%s): %w", zeroadapter.MaintenanceErrorCode(notifyErr), notifyErr))
		}
		// Transport drop, timeout, or malformed ACK: Zero MAY have persisted request.json!
		// Record unknown and retain the durable plan for same-operation_id reconciliation.
		return markUnknown(fmt.Errorf("maintenance.notify 结果不确定（ACK 丢失或连接中断）：%w", notifyErr))
	}

	// ACK only means handoff accepted — NEVER complete the operation here!
	if err := setPhase("maintenance_accepted"); err != nil {
		return markUnknown(err)
	}
	if ack.Status == zeroadapter.MaintenanceStatusRunning {
		_ = setPhase("maintenance_running")
	}

	report, waitErr := h.awaitMaintenanceCompletion(ctx, node.ID, operation.ID, ack, reports)
	if waitErr != nil {
		return markUnknown(waitErr)
	}

	opRow := model.NodeOperation{
		ID:             operation.ID,
		NodeID:         node.ID,
		OperationType:  opAction,
		Status:         "running",
		DesiredVersion: release.Version,
		DesiredSHA256:  binarySHA,
		StartedAt:      &now,
	}

	if report.Status != zeroadapter.MaintenanceStatusSucceeded {
		_ = h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), opRow, report, nil)
		if report.Error != "" {
			return errors.New(report.Error)
		}
		return fmt.Errorf("maintenance ended with status %s", report.Status)
	}

	// If terminal status came only from `maintenance.status` polling without the
	// HTTP callback's detailed SHA evidence yet, check durable receipt on disk.
	if report.InstalledSHA256 == "" || report.AppliedConfigSHA256 == "" || report.InstalledVersion == "" {
		if saved, ok := h.loadMaintenanceReceipt(operation.ID); ok && saved.Status == zeroadapter.MaintenanceStatusSucceeded {
			report = saved
		}
	}
	if evErr := validateMaintenanceSuccessEvidence(opRow, &plan, report); evErr != nil {
		return markUnknown(fmt.Errorf("等待完整执行器回执证据：%w", evErr))
	}

	// Acceptance verification: confirm a fresh post-activation Zero reverse
	// control link is healthy with matching actual version!
	_ = setPhase("awaiting_verification")
	verifiedProbe, verifyErr := h.verifyReverseMaintenanceReconnect(ctx, node, opRow, &plan, report)
	if verifyErr != nil {
		return markUnknown(verifyErr)
	}

	h.deleteMaintenancePlan(operation.ID)
	h.invalidateNodeDeviceLoadCapability(ctx, node.ID)
	summary := fmt.Sprintf("Zero %s %s completed and verified via reverse control link (maintenance.notify.v1)", verifiedProbe.Version, opAction)
	finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), network.KernelDetectionFinalizeTimeout)
	defer cancel()
	_, err = state.Complete(finalizeCtx, operation, kernelProbeCapability(verifiedProbe), kernelReleaseCapability(release), report.InstalledSHA256, report.AppliedConfigSHA256, summary, true, true, "")
	return err
}

func (h *handlers) awaitMaintenanceCompletion(ctx context.Context, nodeID, opID uint, initialAck zeroadapter.MaintenanceStatusSnapshot, ch <-chan nodeMaintenanceReport) (nodeMaintenanceReport, error) {
	waitCtx, cancel := context.WithTimeout(ctx, zeroMaintenanceAwaitTimeout)
	defer cancel()

	opIDStr := zeroadapter.CanonicalMaintenanceOperationID(opID)

	if initialAck.Status.IsTerminal() {
		if saved, ok := h.loadMaintenanceReceipt(opID); ok && saved.Status == initialAck.Status {
			return saved, nil
		}
		return nodeMaintenanceReport{
			OperationID:      opID,
			NodeID:           nodeID,
			Status:           initialAck.Status,
			Message:          initialAck.Message,
			Error:            initialAck.Error,
			InstalledVersion: initialAck.CurrentVersion,
			ReportedAt:       time.Now().UTC(),
		}, nil
	}

	ticker := time.NewTicker(zeroMaintenancePollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-waitCtx.Done():
			return nodeMaintenanceReport{}, fmt.Errorf("等待节点维护结果超时（operation_id=%s），已标记为 unknown 待核对", opIDStr)

		case report := <-ch:
			if report.Status == zeroadapter.MaintenanceStatusRunning {
				_ = h.updateMaintenancePhase(ctx, opID, nodeID, "maintenance_running")
			}
			if report.Status.IsTerminal() {
				return report, nil
			}

		case <-ticker.C:
			if session := h.controlLinkHub().Get(nodeID); session != nil {
				if !session.SupportsMaintenanceNotify() {
					_, _ = session.RefreshCapabilities(waitCtx)
				}
				if !session.SupportsMaintenanceNotify() {
					continue
				}
				pollCtx, pollCancel := context.WithTimeout(waitCtx, zeroadapter.MaintenanceRequestTimeout)
				snap, err := session.Client().MaintenanceStatusContext(pollCtx, opIDStr)
				pollCancel()
				if err == nil && snap.Status.IsValid() && snap.OperationID == opIDStr {
					if snap.Status == zeroadapter.MaintenanceStatusRunning {
						_ = h.updateMaintenancePhase(ctx, opID, nodeID, "maintenance_running")
					}
					if snap.Status.IsTerminal() {
						// Prefer full persisted executor receipt if already delivered; NEVER fabricate target version!
						if saved, ok := h.loadMaintenanceReceipt(opID); ok && saved.Status == snap.Status {
							return saved, nil
						}
						// If Zero already sees `succeeded` in receipt.json, give the executor's
						// HTTPS callback a brief chance to land if it's still in flight.
						if snap.Status == zeroadapter.MaintenanceStatusSucceeded {
							select {
							case cbReport := <-ch:
								if cbReport.Status.IsTerminal() {
									return cbReport, nil
								}
							case <-time.After(1500 * time.Millisecond):
							case <-waitCtx.Done():
							}
						}
						return nodeMaintenanceReport{
							OperationID:      opID,
							NodeID:           nodeID,
							Status:           snap.Status,
							Message:          snap.Message,
							Error:            snap.Error,
							InstalledVersion: snap.CurrentVersion,
							ReportedAt:       time.Now().UTC(),
						}, nil
					}
				}
			}
		}
	}
}

// tryVerifyLivePostActivationEvidence performs a single live check that:
//  1. A fresh post-activation reverse control link session is online for node.ID.
//  2. Live HealthContext confirms healthy=true and a non-empty core_instance_id
//     (and for updates to an existing node, either a new core_instance_id or a
//     connection established strictly after activation began).
//  3. Live actual version matches report.InstalledVersion (and op.DesiredVersion when locked).
//
// NEVER backfills missing version or digests from desired targets!
func (h *handlers) tryVerifyLivePostActivationEvidence(ctx context.Context, node model.Node, op model.NodeOperation, plan *nodeMaintenancePlan, report nodeMaintenanceReport) (kernelProbe, error) {
	if err := validateMaintenanceSuccessEvidence(op, plan, report); err != nil {
		return kernelProbe{}, err
	}
	session := h.controlLinkHub().Get(node.ID)
	if session == nil {
		return kernelProbe{}, errors.New("新内核尚未建立反向控制连接")
	}

	activationAt := op.CreatedAt
	if op.StartedAt != nil && !op.StartedAt.IsZero() {
		activationAt = *op.StartedAt
	}
	prevCoreID := ""
	if plan != nil {
		if !plan.ActivationStartedAt.IsZero() {
			activationAt = plan.ActivationStartedAt
		}
		prevCoreID = strings.TrimSpace(plan.PreviousCoreInstanceID)
	}

	probeCtx, probeCancel := context.WithTimeout(ctx, 5*time.Second)
	health, err := session.Client().HealthContext(probeCtx)
	probeCancel()
	if err != nil {
		return kernelProbe{}, fmt.Errorf("实时健康探测失败：%w", err)
	}
	if health.Healthy == nil || !health.IsHealthy() || strings.TrimSpace(health.CoreInstanceID) == "" {
		return kernelProbe{}, errors.New("节点控制连接返回非健康状态或缺少 core_instance_id")
	}
	session.RecordHealth(health, false)
	// Refresh live capabilities on the verified post-activation session so that
	// if `binding.json` was written last after `zero.service` started, ZBoard
	// immediately learns `maintenance.notify.v1` without requiring a reconnect.
	if !session.SupportsMaintenanceNotify() {
		_, _ = session.RefreshCapabilities(ctx)
	}

	// Reject stale or merely reconnected pre-activation instances!
	// For process-replacing operations (upgrade/downgrade/repair/rollback), a
	// reconnect of the SAME core_instance_id NEVER proves binary replacement,
	// even if ConnectedAt is after activationAt.
	if prevCoreID != "" {
		if health.CoreInstanceID == prevCoreID {
			return kernelProbe{}, errors.New("当前在线连接仍是激活前旧进程实例（core_instance_id 未变化），拒绝将旧进程重连判定为升级成功")
		}
		if !activationAt.IsZero() && session.ConnectedAt().Before(activationAt.Add(-1*time.Second)) {
			return kernelProbe{}, errors.New("当前在线连接早于本次激活时间，等待新连接建立")
		}
	} else if !activationAt.IsZero() && session.ConnectedAt().Before(activationAt.Add(-1*time.Second)) {
		return kernelProbe{}, errors.New("当前在线连接早于本次激活时间，等待新连接建立")
	}

	liveVer := strings.TrimPrefix(strings.TrimSpace(firstNonEmpty(health.EngineBuildID, health.Version)), "v")
	if liveVer == "" {
		return kernelProbe{}, errors.New("新内核健康响应缺少实际版本号")
	}
	if liveVer != report.InstalledVersion {
		return kernelProbe{}, fmt.Errorf("新连接实际版本 %q 与执行器回执版本 %q 不一致", liveVer, report.InstalledVersion)
	}
	wantVer := strings.TrimPrefix(strings.TrimSpace(op.DesiredVersion), "v")
	if wantVer == "" && plan != nil {
		wantVer = strings.TrimPrefix(strings.TrimSpace(plan.DesiredVersion), "v")
	}
	if wantVer != "" && liveVer != wantVer {
		return kernelProbe{}, fmt.Errorf("新连接实际版本 %q 与锁定目标版本 %q 不一致", liveVer, wantVer)
	}

	liveSHA := strings.ToLower(strings.TrimSpace(health.BinarySHA256))
	if !sha256Pattern.MatchString(liveSHA) {
		return kernelProbe{}, errors.New("在线内核缺少有效的 binary_sha256，无法确认运行制品，请人工核验")
	}
	if !strings.EqualFold(liveSHA, report.InstalledSHA256) {
		return kernelProbe{}, errors.New("在线内核 binary_sha256 与执行器回执不一致")
	}
	if h.controlLinkHub().Get(node.ID) != session {
		return kernelProbe{}, errors.New("核验期间控制连接发生变化，请重新核验")
	}

	probe := kernelProbe{
		OperatingSystem: report.PlatformOS,
		Architecture:    report.Architecture,
		Libc:            report.Libc,
		Systemd:         true,
		Installed:       true,
		Version:         liveVer,
		BinarySHA256:    liveSHA,
		ConfigSHA256:    report.AppliedConfigSHA256,
		ServiceStatus:   "active",
		ControlStatus:   "healthy",
		ControlLink:     true,
		SSHVerified:     false,
	}
	if node.KernelState != nil {
		if probe.OperatingSystem == "" {
			probe.OperatingSystem = node.KernelState.PlatformOS
		}
		if probe.Architecture == "" {
			probe.Architecture = node.KernelState.Architecture
		}
		if probe.Libc == "" {
			probe.Libc = node.KernelState.Libc
		}
	}
	return probe, nil
}

func (h *handlers) verifyReverseMaintenanceReconnect(ctx context.Context, node model.Node, op model.NodeOperation, plan *nodeMaintenancePlan, report nodeMaintenanceReport) (kernelProbe, error) {
	verifyCtx, cancel := context.WithTimeout(ctx, zeroMaintenanceReconnectTimeout)
	defer cancel()

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	var lastErr error
	for {
		probe, err := h.tryVerifyLivePostActivationEvidence(verifyCtx, node, op, plan, report)
		if err == nil {
			return probe, nil
		}
		lastErr = err
		select {
		case <-verifyCtx.Done():
			return kernelProbe{}, fmt.Errorf("已收到执行器成功回执，但 %s 内未通过新反向控制连接健康验收（%v），已标记为 unknown 待核对", zeroMaintenanceReconnectTimeout, lastErr)
		case <-ticker.C:
		}
	}
}

func (h *handlers) recordMaintenanceAudit(ctx context.Context, userID uint, action string, nodeID uint, details map[string]any) {
	if h == nil || h.services == nil {
		return
	}
	encoded, _ := json.Marshal(details)
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = h.services.Audit.RecordAdmin(auditCtx, userID, observability.AuditEvent{
		Action: action,
		Target: fmt.Sprintf("node:%d", nodeID),
		Detail: string(encoded),
	})
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// NodeKernelRollbackAsyncHandler initiates a durable kernel rollback task over
// reverse control link (`maintenance.notify.v1`) or SSH fallback.
// POST /api/v1/nodes/:id/kernel/rollback
func (h *handlers) NodeKernelRollbackAsyncHandler(w http.ResponseWriter, r *http.Request) {
	claims, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	nodeID, err := parsePathID(r.URL.Path, "/api/v1/nodes/")
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	node, err := h.loadNode(nodeID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			NotFound(w)
			return
		}
		ServerError(w, err)
		return
	}
	if err := h.ensureZeroKernelNode(node, "Zero 内核回滚"); err != nil {
		BadRequest(w, err.Error())
		return
	}
	if blockErr := h.checkNodeMaintenanceBlocked(r.Context(), node.ID); blockErr != nil {
		writeJSON(w, http.StatusConflict, blockErr.Error(), nil)
		return
	}
	if !h.controlLinkHub().SupportsMaintenanceNotifyFresh(r.Context(), node.ID) {
		if sshErr := h.validateNodeSSH(node); sshErr != nil {
			BadRequest(w, "节点未支持反向维护通道（maintenance.notify.v1）且 SSH 不可用，无法执行内核回滚。")
			return
		}
	}
	var req nodeRollbackRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeBody(r, &req); err != nil {
			BadRequest(w, err.Error())
			return
		}
	}
	targetOpID := req.TargetOperationID
	if targetOpID == 0 {
		var latestOp model.NodeOperation
		err := h.services.NodeMaintenance.LatestCompleted(r.Context(), node.ID, 0, &latestOp)
		if err != nil {
			BadRequest(w, "未找到可回滚的历史内核操作记录。")
			return
		}
		targetOpID = latestOp.ID
	}

	targetVersion, targetSHA256, targetConfigSHA256 := h.resolveRollbackTargetIdentity(r.Context(), node.ID, targetOpID, req)
	contentBytes, err := json.Marshal(nodeRollbackTaskContent{
		RequestedBy:        claims.UserID,
		Actor:              claims.Email,
		TargetOperationID:  targetOpID,
		TargetVersion:      targetVersion,
		TargetSHA256:       targetSHA256,
		TargetConfigSHA256: targetConfigSHA256,
	})
	if err != nil {
		ServerError(w, err)
		return
	}
	scopeBytes, err := json.Marshal(map[string]any{
		"node_ids":            []uint{node.ID},
		"target_operation_id": targetOpID,
	})
	if err != nil {
		ServerError(w, err)
		return
	}
	idempotencyKey := strings.TrimSpace(req.IdempotencyKey)
	if idempotencyKey == "" {
		idempotencyKey = uuid.NewString()
	}
	now := time.Now().UTC()
	receipt, err := h.services.BatchRequests.Submit(context.WithoutCancel(r.Context()), claims.UserID, jobs.BatchSubmission{
		Type:           taskTypeNodeRollback,
		Scope:          string(scopeBytes),
		Content:        string(contentBytes),
		IdempotencyKey: idempotencyKey,
		MaxAttempts:    1,
		ScheduledAt:    now,
		Targets:        []jobs.BatchSubmissionTarget{{Type: "node", ID: node.ID}},
	})
	if err != nil {
		writeOperationTaskError(w, err)
		return
	}
	task := taskFromBatchReceipt(receipt.BatchReceipt)
	h.recordMaintenanceAudit(r.Context(), claims.UserID, "node.kernel_rollback", node.ID, map[string]any{
		"target_operation_id": targetOpID,
		"task_id":             task.ID,
		"via_control_link":    h.controlLinkHub().SupportsMaintenanceNotify(node.ID),
	})
	h.StartAdminTaskWorker()
	writeJSON(w, http.StatusAccepted, "kernel rollback task accepted", task)
}

func (h *handlers) executeNodeRollbackItem(ctx context.Context, task model.Task, item model.TaskItem) error {
	var content nodeRollbackTaskContent
	if err := json.Unmarshal([]byte(task.Content), &content); err != nil {
		return err
	}
	nodeID, err := strconv.ParseUint(item.TargetID, 10, 64)
	if err != nil || nodeID == 0 {
		return errors.New("invalid node rollback target")
	}
	lock := h.nodePublishLock(uint(nodeID))
	if err := lock.Lock(ctx); err != nil {
		return err
	}
	defer lock.Unlock()

	node, err := h.loadNodeContext(ctx, uint(nodeID))
	if err != nil {
		return err
	}
	if err := h.ensureZeroKernelNode(node, "Zero 内核回滚"); err != nil {
		return err
	}
	if blockErr := h.checkNodeMaintenanceBlocked(ctx, node.ID); blockErr != nil {
		return blockErr
	}
	now := time.Now().UTC()
	targetVer := strings.TrimPrefix(strings.TrimSpace(content.TargetVersion), "v")
	targetSHA := strings.ToLower(strings.TrimSpace(content.TargetSHA256))
	targetCfgSHA := strings.ToLower(strings.TrimSpace(content.TargetConfigSHA256))
	if targetVer == "" && targetSHA == "" && targetCfgSHA == "" && content.TargetOperationID > 0 {
		targetVer, targetSHA, targetCfgSHA = h.resolveRollbackTargetIdentity(ctx, node.ID, content.TargetOperationID, nodeRollbackRequest{})
	}
	op := model.NodeOperation{
		NodeID:         node.ID,
		OperationType:  "rollback",
		Status:         "running",
		Phase:          "notifying_maintenance",
		RequestedBy:    content.RequestedBy,
		DesiredVersion: targetVer,
		DesiredSHA256:  targetSHA,
		StartedAt:      &now,
	}
	if err := h.services.NodeMaintenance.BeginRollback(ctx, &op); err != nil {
		return err
	}

	if session := h.controlLinkHub().Get(node.ID); session != nil && h.controlLinkHub().SupportsMaintenanceNotifyFresh(ctx, node.ID) {
		reports, unsubscribe := h.maintenanceReports().Subscribe(op.ID)
		defer unsubscribe()
		plan := nodeMaintenancePlan{
			OperationID:            op.ID,
			NodeID:                 node.ID,
			Kind:                   zeroadapter.MaintenanceKindKernelUpdate,
			Action:                 "rollback",
			DesiredVersion:         targetVer,
			DesiredSHA256:          targetSHA,
			ConfigSHA256:           targetCfgSHA,
			RollbackTargetOpID:     content.TargetOperationID,
			PreviousCoreInstanceID: session.CoreInstanceID(),
			ActivationStartedAt:    now,
			CreatedAt:              now,
			ExpiresAt:              now.Add(maintenancePlanDefaultTTL),
		}
		if err := h.saveMaintenancePlan(plan); err != nil {
			_ = h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), op, nodeMaintenanceReport{
				OperationID: op.ID, NodeID: node.ID, Status: zeroadapter.MaintenanceStatusFailed, Error: err.Error(), ReportedAt: time.Now().UTC(),
			}, nil)
			return err
		}
		opIDStr := zeroadapter.CanonicalMaintenanceOperationID(op.ID)
		ack, notifyErr := session.Client().MaintenanceNotifyContext(ctx, opIDStr, zeroadapter.MaintenanceKindKernelUpdate)
		if notifyErr != nil {
			if isDefinitePreHandoffRejection(notifyErr) {
				_ = h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), op, nodeMaintenanceReport{
					OperationID: op.ID, NodeID: node.ID, Status: zeroadapter.MaintenanceStatusFailed, Error: notifyErr.Error(), ReportedAt: time.Now().UTC(),
				}, nil)
				return notifyErr
			}
			_ = h.markMaintenanceUnknown(context.WithoutCancel(ctx), op, fmt.Sprintf("回滚通知结果不确定：%v", notifyErr))
			return fmt.Errorf("%w: %v", errMaintenanceOutcomeUnknown, notifyErr)
		}
		_ = h.updateMaintenancePhase(ctx, op.ID, node.ID, "maintenance_accepted")
		report, waitErr := h.awaitMaintenanceCompletion(ctx, node.ID, op.ID, ack, reports)
		if waitErr != nil {
			_ = h.markMaintenanceUnknown(context.WithoutCancel(ctx), op, waitErr.Error())
			return fmt.Errorf("%w: %v", errMaintenanceOutcomeUnknown, waitErr)
		}
		if report.Status != zeroadapter.MaintenanceStatusSucceeded {
			_ = h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), op, report, nil)
			return errors.New(firstNonEmpty(report.Error, "kernel rollback failed"))
		}
		if report.InstalledSHA256 == "" || report.AppliedConfigSHA256 == "" || report.InstalledVersion == "" {
			if saved, ok := h.loadMaintenanceReceipt(op.ID); ok && saved.Status == zeroadapter.MaintenanceStatusSucceeded {
				report = saved
			}
		}
		verified, vErr := h.verifyReverseMaintenanceReconnect(ctx, node, op, &plan, report)
		if vErr != nil {
			_ = h.markMaintenanceUnknown(context.WithoutCancel(ctx), op, vErr.Error())
			return fmt.Errorf("%w: %v", errMaintenanceOutcomeUnknown, vErr)
		}
		h.invalidateNodeDeviceLoadCapability(ctx, node.ID)
		return h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), op, report, &verified)
	}

	// Explicit SSH fallback rollback (only when maintenance.notify.v1 was NOT used).
	if err := h.rollbackNodeKernel(ctx, node, content.TargetOperationID); err != nil {
		_ = h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), op, nodeMaintenanceReport{
			OperationID: op.ID, NodeID: node.ID, Status: zeroadapter.MaintenanceStatusRollbackFailed, Error: err.Error(), ReportedAt: time.Now().UTC(),
		}, nil)
		return err
	}
	probe, probeErr := h.probeNodeKernelContext(ctx, node)
	if probeErr != nil || !probe.Installed || probe.Version == "" || probe.ServiceStatus != "active" || probe.ControlStatus != "healthy" {
		reason := "SSH 回滚执行后未能确认 Zero 处于健康运行状态"
		if probeErr != nil {
			reason = fmt.Sprintf("%s：%v", reason, probeErr)
		}
		_ = h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), op, nodeMaintenanceReport{
			OperationID: op.ID, NodeID: node.ID, Status: zeroadapter.MaintenanceStatusRollbackFailed, Error: reason, ReportedAt: time.Now().UTC(),
		}, nil)
		return errors.New(reason)
	}
	sshReport := nodeMaintenanceReport{
		OperationID:         op.ID,
		NodeID:              node.ID,
		Status:              zeroadapter.MaintenanceStatusSucceeded,
		Message:             fmt.Sprintf("已通过 SSH 回滚至操作 #%d 之前的内核版本并验证健康", content.TargetOperationID),
		PlatformOS:          probe.OperatingSystem,
		Architecture:        probe.Architecture,
		Libc:                probe.Libc,
		InstalledVersion:    strings.TrimPrefix(strings.TrimSpace(probe.Version), "v"),
		InstalledSHA256:     strings.ToLower(strings.TrimSpace(probe.BinarySHA256)),
		AppliedConfigSHA256: strings.ToLower(strings.TrimSpace(probe.ConfigSHA256)),
		ReportedAt:          time.Now().UTC(),
	}
	sshPlan := &nodeMaintenancePlan{
		DesiredVersion: targetVer,
		DesiredSHA256:  targetSHA,
		ConfigSHA256:   targetCfgSHA,
	}
	if evErr := validateMaintenanceSuccessEvidence(op, sshPlan, sshReport); evErr != nil {
		reason := fmt.Sprintf("SSH 回滚后实际版本或制品与锁定回滚目标不一致：%v", evErr)
		_ = h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), op, nodeMaintenanceReport{
			OperationID: op.ID, NodeID: node.ID, Status: zeroadapter.MaintenanceStatusRollbackFailed, Error: reason, ReportedAt: time.Now().UTC(),
		}, nil)
		return errors.New(reason)
	}
	h.invalidateNodeDeviceLoadCapability(ctx, node.ID)
	return h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), op, sshReport, &probe)
}

// resolveRollbackTargetIdentity resolves the locked deployment identity
// (version, binary SHA-256, config SHA-256) that rolling back `targetOpID` is
// expected to restore (i.e. the deployment active immediately before `targetOpID`).
func (h *handlers) resolveRollbackTargetIdentity(ctx context.Context, nodeID, targetOpID uint, req nodeRollbackRequest) (version, sha256Hex, configSHA256 string) {
	version = strings.TrimPrefix(strings.TrimSpace(req.TargetVersion), "v")
	sha256Hex = strings.ToLower(strings.TrimSpace(req.TargetSHA256))
	configSHA256 = strings.ToLower(strings.TrimSpace(req.TargetConfigSHA256))
	if h.services == nil || nodeID == 0 || targetOpID == 0 {
		return version, sha256Hex, configSHA256
	}
	var prevOp model.NodeOperation
	err := h.services.NodeMaintenance.LatestCompleted(ctx, nodeID, targetOpID, &prevOp)
	if err != nil {
		return version, sha256Hex, configSHA256
	}
	receipt, hasReceipt := h.loadMaintenanceReceipt(prevOp.ID)
	if version == "" {
		if hasReceipt && receipt.InstalledVersion != "" {
			version = strings.TrimPrefix(strings.TrimSpace(receipt.InstalledVersion), "v")
		} else {
			version = strings.TrimPrefix(strings.TrimSpace(prevOp.DesiredVersion), "v")
		}
	}
	if sha256Hex == "" {
		if hasReceipt && isHexSHA256(receipt.InstalledSHA256) {
			sha256Hex = strings.ToLower(strings.TrimSpace(receipt.InstalledSHA256))
		} else if isHexSHA256(strings.ToLower(strings.TrimSpace(prevOp.DesiredSHA256))) {
			sha256Hex = strings.ToLower(strings.TrimSpace(prevOp.DesiredSHA256))
		}
	}
	if configSHA256 == "" && hasReceipt && isHexSHA256(receipt.AppliedConfigSHA256) {
		configSHA256 = strings.ToLower(strings.TrimSpace(receipt.AppliedConfigSHA256))
	}
	return version, sha256Hex, configSHA256
}

// NodeMaintenanceReconcileHandler allows an administrator to explicitly
// reconcile a `running` or `unknown` maintenance operation using the SAME
// operation_id (optionally re-notifying with the exact same operation_id ONLY
// when Zero explicitly reports `not_found`).
// POST /api/v1/nodes/:id/kernel/maintenance/reconcile
func (h *handlers) NodeMaintenanceReconcileHandler(w http.ResponseWriter, r *http.Request) {
	claims, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	nodeID, err := parsePathID(r.URL.Path, "/api/v1/nodes/")
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	var req nodeMaintenanceReconcileRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeBody(r, &req); err != nil {
			BadRequest(w, err.Error())
			return
		}
	}
	var op model.NodeOperation
	if err := h.services.NodeMaintenance.LatestPending(r.Context(), nodeID, &op); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			OK(w, map[string]any{"reconciled": false, "message": "当前节点没有进行中或待核对的维护操作"})
			return
		}
		ServerError(w, err)
		return
	}

	outcome, rErr := h.reconcileSingleMaintenanceOperation(r.Context(), op, req.Renotify)
	if rErr != nil {
		ServerError(w, rErr)
		return
	}
	h.recordMaintenanceAudit(r.Context(), claims.UserID, "node.maintenance_reconcile", nodeID, map[string]any{
		"operation_id": op.ID,
		"renotify":     req.Renotify,
		"outcome":      outcome,
	})
	OK(w, map[string]any{
		"operation_id": op.ID,
		"outcome":      outcome,
	})
}

// NodeMaintenanceAcknowledgeRepairHandler explicitly clears a `rollback_failed`
// manual-review lock ONLY after verifying that the node is currently healthy
// (via live control link health or verified SSH probe).
// POST /api/v1/nodes/:id/kernel/maintenance/acknowledge-repair
func (h *handlers) NodeMaintenanceAcknowledgeRepairHandler(w http.ResponseWriter, r *http.Request) {
	claims, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	nodeID, err := parsePathID(r.URL.Path, "/api/v1/nodes/")
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	node, err := h.loadNodeContext(r.Context(), nodeID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			NotFound(w)
			return
		}
		ServerError(w, err)
		return
	}

	var probe kernelProbe
	if session := h.controlLinkHub().Get(node.ID); session != nil {
		p, pErr := h.probeNodeKernelViaControlLink(r.Context(), node, session)
		if pErr == nil && p.Installed && p.ControlStatus == "healthy" && p.Version != "" {
			probe = p
		}
	}
	if !probe.Installed {
		if sshErr := h.validateNodeSSH(node); sshErr == nil {
			p, pErr := h.probeNodeKernelContext(r.Context(), node)
			if pErr == nil && p.Installed && p.ServiceStatus == "active" && p.ControlStatus == "healthy" && p.Version != "" {
				probe = p
			}
		}
	}
	if !probe.Installed || probe.Version == "" {
		BadRequest(w, "未能通过实时反向控制连接或 SSH 验证 Zero 已恢复健康运行，无法解除 rollback_failed 锁定")
		return
	}

	// Closed-loop host lock verification: verify that the host's local
	// `maintenance/v1/receipt.json` is NO LONGER in `rollback_failed` before
	// unlocking the panel! Never let a panel-only DB update desync from Zero.
	blockingOp, err := h.services.NodeMaintenance.BlockingOperation(r.Context(), node.ID)
	if err != nil {
		ServerError(w, err)
		return
	}
	verificationSource := ""
	if blockingOp.ID == 0 {
		writeJSON(w, http.StatusConflict, "缺少需要确认修复的原操作记录", nil)
		return
	}
	{
		// Fail-closed closed-loop host lock verification:
		// NEVER unlock `rollback_failed` merely because Zero is online or healthy.
		// We MUST positively prove via live `maintenance.status` OR verified SSH
		// inspection of `/var/lib/zerodenet/maintenance/v1/{request,receipt}.json`
		// that the host is no longer locked in `rollback_failed`.
		opIDStr := zeroadapter.CanonicalMaintenanceOperationID(blockingOp.ID)
		hostLockVerifiedCleared := false
		if session := h.controlLinkHub().Get(node.ID); session != nil && h.controlLinkHub().SupportsMaintenanceNotifyFresh(r.Context(), node.ID) {
			statusCtx, statusCancel := context.WithTimeout(r.Context(), zeroadapter.MaintenanceRequestTimeout)
			snap, stErr := session.Client().MaintenanceStatusContext(statusCtx, opIDStr)
			statusCancel()
			if stErr != nil {
				writeJSON(w, http.StatusConflict, fmt.Sprintf("无法确认宿主机已解除操作 #%s 的 rollback_failed 锁定（Zero 返回 %v）；请先在宿主机完成修复并执行 sudo zboard-zero-manage repair-confirm 后重试", opIDStr, stErr), nil)
				return
			} else if snap.OperationID != opIDStr || snap.Kind != zeroadapter.MaintenanceKindKernelUpdate || snap.Status != zeroadapter.MaintenanceStatusRolledBack {
				writeJSON(w, http.StatusConflict, fmt.Sprintf("宿主机 Zero 仍报告操作 #%s 处于 %s 锁定状态，后续维护会被内核拒绝（conflict）。请先在宿主机完成实际修复并执行 sudo zboard-zero-manage repair-confirm（或 rollback）解除本机锁定后再确认恢复。", opIDStr, snap.Status), nil)
				return
			} else {
				hostLockVerifiedCleared = true
				verificationSource = "maintenance.status:" + string(snap.Status)
			}
		}
		if !hostLockVerifiedCleared && h.validateNodeSSH(node) == nil {
			cleared, detail, inspectErr := h.inspectSSHHostMaintenanceLockCleared(r.Context(), node, opIDStr)
			if inspectErr != nil {
				writeJSON(w, http.StatusConflict, fmt.Sprintf("无法通过 SSH 核验宿主机操作 #%s 的维护锁定状态（%v）；拒绝在缺少本机解除证据时解除 rollback_failed 锁定。", opIDStr, inspectErr), nil)
				return
			}
			if !cleared {
				writeJSON(w, http.StatusConflict, fmt.Sprintf("宿主机维护交接状态仍未解除操作 #%s 的锁定（%s）；请先在宿主机完成修复并执行 sudo zboard-zero-manage repair-confirm 后重试。", opIDStr, detail), nil)
				return
			}
			hostLockVerifiedCleared = true
			verificationSource = "ssh_handoff:" + detail
		}
		if !hostLockVerifiedCleared {
			writeJSON(w, http.StatusConflict, fmt.Sprintf("无法核验宿主机是否已解除操作 #%s 的 rollback_failed 锁定（当前反向会话未宣告 maintenance.notify.v1 能力，例如 binding.json 缺失或未授权，且节点未配置可用 SSH）；禁止仅凭内核在线或健康心跳解除维护锁定。", opIDStr), nil)
			return
		}
	}

	now := time.Now().UTC()
	err = h.services.NodeMaintenance.ConfirmRepair(r.Context(), node.ID, claims.UserID, blockingOp.ID, kernelProbeCapability(probe), now)
	if err != nil {
		ServerError(w, err)
		return
	}
	h.recordMaintenanceAudit(r.Context(), claims.UserID, "node.maintenance_acknowledge_repair", node.ID, map[string]any{
		"verified_version":    probe.Version,
		"ssh_verified":        probe.SSHVerified,
		"verification_source": verificationSource,
	})
	OK(w, map[string]any{
		"cleared":             true,
		"verified_version":    probe.Version,
		"verification_source": verificationSource,
	})
}

// inspectSSHHostMaintenanceLockCleared strictly verifies over SSH that the host's
// maintenance handoff directory is NOT locked on `opIDStr` (fail-closed on SSH
// error, corrupt JSON, missing receipt for an active request, or blocking state).
func (h *handlers) inspectSSHHostMaintenanceLockCleared(ctx context.Context, node model.Node, opIDStr string) (bool, string, error) {
	inspectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := `set -e
dir=/var/lib/zerodenet/maintenance/v1
[ -f "$dir/handoff.lock" ] && [ ! -L "$dir/handoff.lock" ] || exit 1
exec 9<"$dir/handoff.lock"
flock -s -w 3 9
for file in "$dir/request.json" "$dir/receipt.json"; do
    [ -f "$file" ] && [ ! -L "$file" ] && [ "$(wc -c < "$file")" -le 4096 ] || exit 1
done
printf 'REQ='
tr '\r\n' '  ' < "$dir/request.json"
printf '\nREC='
tr '\r\n' '  ' < "$dir/receipt.json"
printf '\n'`
	out, _, err := h.execSSHCommandWithPrivilegeContext(inspectCtx, node, cmd, true)
	if err != nil {
		return false, "", err
	}
	var reqRaw, recRaw string
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "REQ=") {
			reqRaw = strings.TrimSpace(strings.TrimPrefix(line, "REQ="))
		} else if strings.HasPrefix(line, "REC=") {
			recRaw = strings.TrimSpace(strings.TrimPrefix(line, "REC="))
		}
	}
	if !zeroadapter.ConfirmsHostRepair(opIDStr, reqRaw, recRaw) {
		return false, "missing_or_conflicting_repair_evidence", nil
	}
	return true, "receipt_" + opIDStr + "=rolled_back", nil
}

// nodeMaintenanceJobs returns the periodic recovery job that reconciles
// in-flight and uncertain (`unknown`) maintenance operations after disconnects
// or ZBoard process restarts.
func (h *handlers) nodeMaintenanceJobs() []application.PeriodicJob {
	return []application.PeriodicJob{
		{
			ID:                 "node_kernel_maintenance_recovery",
			Name:               "节点反向维护状态恢复",
			Interval:           30 * time.Second,
			Timeout:            20 * time.Second,
			ReconcileAfterLoss: true,
			CompactHistory:     true,
			Run:                h.recoverPendingNodeMaintenance,
		},
	}
}

func (h *handlers) reconcilePendingMaintenanceForNode(ctx context.Context, nodeID uint) error {
	if h.services == nil || nodeID == 0 {
		return nil
	}
	ops, err := h.services.NodeMaintenance.Pending(ctx, nodeID, time.Now().UTC())
	if err != nil || len(ops) == 0 {
		return err
	}
	for _, op := range ops {
		_, _ = h.reconcileSingleMaintenanceOperation(ctx, op, false)
	}
	return nil
}

func (h *handlers) recoverPendingNodeMaintenance(ctx context.Context) error {
	if h.services == nil {
		return nil
	}
	now := time.Now().UTC()
	ops, err := h.services.NodeMaintenance.Pending(ctx, 0, now)
	if err != nil || len(ops) == 0 {
		return err
	}
	for _, op := range ops {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_, _ = h.reconcileSingleMaintenanceOperation(ctx, op, false)
	}
	return nil
}

func (h *handlers) reconcileSingleMaintenanceOperation(ctx context.Context, op model.NodeOperation, allowRenotify bool) (string, error) {
	if h.maintenanceReports().HasWaiter(op.ID) {
		return op.Status, nil
	}
	now := time.Now().UTC()
	opIDStr := zeroadapter.CanonicalMaintenanceOperationID(op.ID)
	var planPtr *nodeMaintenancePlan
	if loaded, err := h.loadMaintenancePlan(op.ID); err == nil {
		planPtr = &loaded
	}
	receipt, hasReceipt := h.loadMaintenanceReceipt(op.ID)

	// 1. If we already have a durable terminal executor receipt on disk:
	if hasReceipt && receipt.Status.IsTerminal() {
		if receipt.Status != zeroadapter.MaintenanceStatusSucceeded {
			if err := h.finalizeMaintenanceOperation(ctx, op, receipt, nil); err != nil {
				return "", err
			}
			return string(receipt.Status), nil
		}
		node, err := h.loadNodeContext(ctx, op.NodeID)
		if err == nil {
			probe, vErr := h.tryVerifyLivePostActivationEvidence(ctx, node, op, planPtr, receipt)
			if vErr == nil {
				if err := h.finalizeMaintenanceOperation(ctx, op, receipt, &probe); err != nil {
					return "", err
				}
				return string(zeroadapter.MaintenanceStatusSucceeded), nil
			}
		}
	}

	// 2. Poll live Zero `maintenance.status` over reverse control link for the exact same operation_id.
	if session := h.controlLinkHub().Get(op.NodeID); session != nil && h.controlLinkHub().SupportsMaintenanceNotifyFresh(ctx, op.NodeID) {
		pollCtx, cancel := context.WithTimeout(ctx, zeroadapter.MaintenanceRequestTimeout)
		snap, pollErr := session.Client().MaintenanceStatusContext(pollCtx, opIDStr)
		cancel()
		if pollErr == nil && snap.Status.IsValid() && snap.OperationID == opIDStr {
			if snap.Status == zeroadapter.MaintenanceStatusRunning {
				_ = h.updateMaintenancePhase(ctx, op.ID, op.NodeID, "maintenance_running")
				return "running", nil
			}
			if snap.Status.IsTerminal() {
				if snap.Status != zeroadapter.MaintenanceStatusSucceeded {
					rep := nodeMaintenanceReport{
						OperationID:      op.ID,
						NodeID:           op.NodeID,
						Status:           snap.Status,
						Message:          snap.Message,
						Error:            snap.Error,
						InstalledVersion: snap.CurrentVersion,
						ReportedAt:       now,
					}
					if err := h.finalizeMaintenanceOperation(ctx, op, rep, nil); err != nil {
						return "", err
					}
					return string(snap.Status), nil
				}
				// Zero reports `succeeded` in receipt.json, but ZBoard STILL requires
				// actual executor evidence (version, binary SHA, config SHA) + live
				// post-activation control-link health before finalizing `succeeded`.
				if hasReceipt && receipt.Status == zeroadapter.MaintenanceStatusSucceeded {
					node, err := h.loadNodeContext(ctx, op.NodeID)
					if err == nil {
						if probe, vErr := h.tryVerifyLivePostActivationEvidence(ctx, node, op, planPtr, receipt); vErr == nil {
							if err := h.finalizeMaintenanceOperation(ctx, op, receipt, &probe); err != nil {
								return "", err
							}
							return string(zeroadapter.MaintenanceStatusSucceeded), nil
						}
					}
				}
				return "awaiting_verification", nil
			}
			return string(snap.Status), nil
		}

		// If Zero explicitly confirms `not_found`, the original notification never
		// landed on disk. Only when operator explicitly requests `renotify` and the
		// durable plan still exists may we re-send using the EXACT SAME operation_id.
		if zeroadapter.MaintenanceErrorCode(pollErr) == zeroadapter.MaintenanceErrNotFound && allowRenotify && planPtr != nil {
			ack, nErr := session.Client().MaintenanceNotifyContext(ctx, opIDStr, zeroadapter.MaintenanceKindKernelUpdate)
			if nErr == nil {
				if err := h.services.NodeMaintenance.Resume(ctx, op); err != nil {
					return "", err
				}
				return string(ack.Status), nil
			}
		}
	}

	// 3. Lease expiry: transition stalled `running` operations to `unknown` (NEVER `failed`!).
	if op.Status == "running" {
		startedAt := op.CreatedAt
		if op.StartedAt != nil {
			startedAt = *op.StartedAt
		}
		if now.Sub(startedAt) > zeroMaintenanceOrphanLeaseWindow {
			log.Printf("marking stalled node maintenance operation %d for node %d as unknown pending reconciliation", op.ID, op.NodeID)
			_ = h.markMaintenanceUnknown(ctx, op, "维护操作超过租约时间未完成验收，已转为 unknown 待核对（原计划与操作号已保留）")
			return "unknown", nil
		}
	}
	return op.Status, nil
}
