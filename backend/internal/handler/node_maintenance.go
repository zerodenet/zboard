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

type nodeRollbackRequest struct {
	TargetOperationID uint   `json:"target_operation_id,omitempty"`
	IdempotencyKey    string `json:"idempotency_key,omitempty"`
}

type nodeRollbackTaskContent struct {
	RequestedBy       uint   `json:"requested_by"`
	Actor             string `json:"actor"`
	TargetOperationID uint   `json:"target_operation_id,omitempty"`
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
		return "", errors.New("empty maintenance binary")
	}
	sum := sha256.Sum256(binary)
	sha := hex.EncodeToString(sum[:])
	dir := filepath.Join(h.maintenancePlanDir(), "blobs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	target := h.maintenanceBlobPath(sha)
	if existing, err := os.ReadFile(target); err == nil {
		exSum := sha256.Sum256(existing)
		if hex.EncodeToString(exSum[:]) == sha {
			return sha, nil
		}
	}
	tmp, err := os.CreateTemp(dir, "."+sha+"-*.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if _, err := tmp.Write(binary); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return sha, nil
}

func (h *handlers) loadMaintenanceBlob(ctx context.Context, sha string) ([]byte, error) {
	sha = strings.ToLower(strings.TrimSpace(sha))
	if !sha256Pattern.MatchString(sha) {
		return nil, errors.New("invalid artifact sha256")
	}
	if data, err := h.offlineKernelStore().Load(ctx, sha); err == nil && len(data) > 0 {
		return data, nil
	}
	data, err := os.ReadFile(h.maintenanceBlobPath(sha))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != sha {
		return nil, errors.New("cached maintenance artifact checksum mismatch")
	}
	return data, nil
}

func (h *handlers) authenticateZeroMaintenanceNode(r *http.Request) (network.EventNode, error) {
	sourceID := strings.TrimSpace(r.Header.Get("X-Zero-Source-Id"))
	if sourceID == "" {
		sourceID = strings.TrimSpace(r.URL.Query().Get("source_id"))
	}
	if sourceID == "" {
		return network.EventNode{}, errors.New("missing X-Zero-Source-Id")
	}
	return h.authenticateZeroEvent(r, sourceID)
}

// ZeroMaintenancePlanHandler serves the authenticated node's execution plan for
// a given operation_id (supports JSON and `?format=env` for minimal POSIX sh).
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
	plan, err := h.loadMaintenancePlan(opID)
	if err != nil {
		NotFound(w)
		return
	}
	if plan.NodeID != eventNode.ID {
		Forbidden(w, "maintenance operation belongs to another node")
		return
	}
	if !plan.ExpiresAt.IsZero() && time.Now().UTC().After(plan.ExpiresAt) {
		writeJSON(w, http.StatusGone, "maintenance plan expired", nil)
		return
	}

	panelURL := strings.TrimRight(h.resolvePanelPublicURL(r), "/")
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
			{"RUNTIME_CONFIG_COMPAT_B64", base64.StdEncoding.EncodeToString(plan.CompatRuntimeConfig)},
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
	plan, err := h.loadMaintenancePlan(opID)
	if err != nil {
		NotFound(w)
		return
	}
	if plan.NodeID != eventNode.ID {
		Forbidden(w, "maintenance artifact belongs to another node")
		return
	}
	if !plan.ExpiresAt.IsZero() && time.Now().UTC().After(plan.ExpiresAt) {
		writeJSON(w, http.StatusGone, "maintenance plan expired", nil)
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
	w.Header().Set("Content-Length", strconv.Itoa(len(binary)))
	w.Header().Set("X-Zero-Artifact-Sha256", plan.DesiredSHA256)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(binary)
}

// ZeroMaintenanceReportHandler receives idempotent maintenance lifecycle
// callbacks (`accepted`, `running`, `succeeded`, `rolled_back`, `failed`,
// `rollback_failed`) from the decoupled node maintenance executor.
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
	status := zeroadapter.MaintenanceStatus(fields["status"]).Normalized()
	if !status.IsValid() {
		BadRequest(w, "invalid maintenance status")
		return
	}

	var op model.NodeOperation
	if err := h.db.WithContext(r.Context()).First(&op, opID).Error; err != nil {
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

	hasWaiters := h.maintenanceReports().Record(report)
	if err := h.applyMaintenanceReportToState(r.Context(), op, report, op.OperationType == "install" || !hasWaiters); err != nil {
		ServerError(w, err)
		return
	}
	OK(w, map[string]any{
		"accepted":     true,
		"operation_id": zeroadapter.CanonicalMaintenanceOperationID(op.ID),
		"status":       string(report.Status),
	})
}

func (h *handlers) applyMaintenanceReportToState(ctx context.Context, op model.NodeOperation, report nodeMaintenanceReport, finalizeTerminal bool) error {
	now := report.ReportedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	// Already finalized -> idempotent no-op.
	if op.Status != "running" {
		return nil
	}

	switch report.Status {
	case zeroadapter.MaintenanceStatusAccepted:
		return h.updateMaintenancePhase(ctx, op.ID, op.NodeID, "maintenance_accepted")
	case zeroadapter.MaintenanceStatusRunning:
		return h.updateMaintenancePhase(ctx, op.ID, op.NodeID, "maintenance_running")
	}

	// For non-install operations managed by an active worker goroutine, only
	// advance phase unless caller explicitly requests terminal finalization
	// (e.g., bootstrap install or periodic recovery after ZBoard restart).
	if !finalizeTerminal {
		if report.Status == zeroadapter.MaintenanceStatusSucceeded {
			return h.updateMaintenancePhase(ctx, op.ID, op.NodeID, "verifying")
		}
		return nil
	}

	return h.finalizeMaintenanceOperation(ctx, op, report)
}

func (h *handlers) updateMaintenancePhase(ctx context.Context, opID, nodeID uint, phase string) error {
	return h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.NodeOperation{}).Where("id = ? AND status = ?", opID, "running").Update("phase", phase).Error; err != nil {
			return err
		}
		return tx.Model(&model.NodeKernelState{}).Where("node_id = ? AND active_operation_id = ?", nodeID, opID).Update("phase", phase).Error
	})
}

func (h *handlers) finalizeMaintenanceOperation(ctx context.Context, op model.NodeOperation, report nodeMaintenanceReport) error {
	now := report.ReportedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	err := h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.NodeOperation
		if err := tx.First(&row, op.ID).Error; err != nil {
			return err
		}
		if row.Status != "running" {
			return nil
		}
		var state model.NodeKernelState
		hasState := tx.Where("node_id = ?", row.NodeID).First(&state).Error == nil

		switch report.Status {
		case zeroadapter.MaintenanceStatusSucceeded:
			summary := report.Message
			if summary == "" {
				summary = fmt.Sprintf("Zero %s %s completed via node maintenance", report.InstalledVersion, row.OperationType)
			}
			if err := tx.Model(&row).Updates(map[string]any{
				"status": "succeeded", "phase": "completed", "result_summary": summary, "error": "", "finished_at": now,
			}).Error; err != nil {
				return err
			}
			stateUpdates := map[string]any{
				"status":              "healthy",
				"phase":               "idle",
				"recommended_action":  "none",
				"service_status":      "active",
				"control_status":      "healthy",
				"last_detected_at":    now,
				"last_healthy_at":     now,
				"last_error":          "",
				"active_operation_id": nil,
			}
			if report.PlatformOS != "" {
				stateUpdates["platform_os"] = report.PlatformOS
			}
			if report.Architecture != "" {
				stateUpdates["architecture"] = report.Architecture
			}
			if report.Libc != "" {
				stateUpdates["libc"] = report.Libc
			}
			if report.InstalledVersion != "" {
				stateUpdates["installed_version"] = report.InstalledVersion
			}
			if report.InstalledSHA256 != "" {
				stateUpdates["installed_sha256"] = report.InstalledSHA256
			}
			if report.AppliedConfigSHA256 != "" {
				stateUpdates["applied_config_sha256"] = report.AppliedConfigSHA256
			}
			if hasState {
				if err := tx.Model(&state).Updates(stateUpdates).Error; err != nil {
					return err
				}
			}
			if report.InstalledVersion != "" {
				if err := tx.Model(&model.Node{}).Where("id = ?", row.NodeID).Updates(map[string]any{
					"version": report.InstalledVersion,
				}).Error; err != nil {
					return err
				}
			}
			return nil

		case zeroadapter.MaintenanceStatusRolledBack:
			msg := report.Error
			if msg == "" {
				msg = report.Message
			}
			if msg == "" {
				msg = "新版本健康检查未通过，节点已自动回滚至原版本并恢复运行"
			} else {
				msg = "升级失败并已自动回滚：" + msg
			}
			if err := tx.Model(&row).Updates(map[string]any{
				"status": "failed", "phase": "rolled_back", "error": truncateKernelError(msg), "result_summary": truncateKernelError(msg), "finished_at": now,
			}).Error; err != nil {
				return err
			}
			if hasState {
				stateUpdates := map[string]any{
					"status":              "healthy",
					"phase":               "idle",
					"recommended_action":  "retry",
					"service_status":      "active",
					"control_status":      "healthy",
					"last_error":          truncateKernelError(msg),
					"active_operation_id": nil,
				}
				if report.InstalledVersion != "" {
					stateUpdates["installed_version"] = report.InstalledVersion
				}
				if report.InstalledSHA256 != "" {
					stateUpdates["installed_sha256"] = report.InstalledSHA256
				}
				if err := tx.Model(&state).Updates(stateUpdates).Error; err != nil {
					return err
				}
			}
			return nil

		case zeroadapter.MaintenanceStatusRollbackFailed:
			msg := report.Error
			if msg == "" {
				msg = "升级失败且自动回滚未能恢复健康状态，请通过 SSH 或本地执行 zboard-zero-manage rollback 进行应急恢复"
			} else {
				msg = "升级失败且自动回滚失败：" + msg
			}
			if err := tx.Model(&row).Updates(map[string]any{
				"status": "failed", "phase": "rollback_failed", "error": truncateKernelError(msg), "finished_at": now,
			}).Error; err != nil {
				return err
			}
			if hasState {
				if err := tx.Model(&state).Updates(map[string]any{
					"status": "degraded", "phase": "idle", "recommended_action": "repair", "last_error": truncateKernelError(msg), "active_operation_id": nil,
				}).Error; err != nil {
					return err
				}
			}
			return nil

		default: // MaintenanceStatusFailed
			msg := report.Error
			if msg == "" {
				msg = report.Message
			}
			if msg == "" {
				msg = "节点维护执行失败"
			}
			if err := tx.Model(&row).Updates(map[string]any{
				"status": "failed", "phase": "failed", "error": truncateKernelError(msg), "finished_at": now,
			}).Error; err != nil {
				return err
			}
			if hasState {
				nextStatus := state.Status
				if nextStatus == "" || nextStatus == "reconciling" || nextStatus == "unknown" {
					nextStatus = "failed"
				}
				if err := tx.Model(&state).Updates(map[string]any{
					"status": nextStatus, "phase": "idle", "recommended_action": "retry", "last_error": truncateKernelError(msg), "active_operation_id": nil,
				}).Error; err != nil {
					return err
				}
			}
			return nil
		}
	})
	if err == nil && report.Status.IsTerminal() {
		h.deleteMaintenancePlan(op.ID)
	}
	return err
}

// reconcileNodeViaControlLink performs an SSH-free Zero kernel upgrade,
// downgrade, or repair using the cross-repo `maintenance.notify.v1` contract.
func (h *handlers) reconcileNodeViaControlLink(ctx context.Context, node model.Node, session *zeroControlLinkSession, action network.BatchResourceAction) error {
	state := h.services.KernelReconciliationState()
	operation, err := state.Begin(ctx, network.KernelDetectionRequest{NodeID: node.ID, ActorID: action.ActorID})
	if err != nil {
		return err
	}

	failOp := func(cause error) error {
		h.deleteMaintenancePlan(operation.ID)
		finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), network.KernelDetectionFinalizeTimeout)
		defer cancel()
		_ = state.Fail(finalizeCtx, operation, cause)
		return cause
	}

	setPhase := func(phase string) error {
		next, err := state.SetPhase(ctx, operation, phase)
		if err == nil {
			operation = next
		}
		return err
	}

	if err := setPhase("detecting"); err != nil {
		return failOp(err)
	}
	probe, err := h.probeNodeKernelViaControlLink(ctx, node, session)
	if err != nil {
		return failOp(err)
	}
	if probe.OperatingSystem == "" {
		probe.OperatingSystem = "linux unknown"
	}
	if probe.Architecture == "" {
		probe.Architecture = "x86_64"
	}
	if probe.Libc == "" {
		// Default to musl when OS/libc was never probed via SSH; static musl
		// binaries run across all Linux x86_64 distributions.
		probe.Libc = "musl"
	}
	if err := state.RecordProbe(ctx, operation, kernelProbeCapability(probe)); err != nil {
		return failOp(err)
	}

	if err := setPhase("resolving_release"); err != nil {
		return failOp(err)
	}
	var release zeroRelease
	var binary []byte
	var binarySHA string
	if action.KernelArtifactID != "" {
		binary, err = h.offlineKernelStore().Load(ctx, action.KernelArtifactID)
		if err != nil {
			return failOp(fmt.Errorf("load offline kernel artifact: %w", err))
		}
		binarySHA = action.KernelArtifactID
		release = zeroRelease{
			Version:        action.KernelVersion,
			Tag:            "v" + action.KernelVersion,
			ArtifactURL:    "local-upload:" + action.KernelArtifactID,
			ArtifactSHA256: action.KernelArtifactID,
			ArtifactSize:   int64(len(binary)),
			OfflineID:      action.KernelArtifactID,
		}
	} else {
		release, err = h.resolveZeroRelease(ctx, probe, action.KernelVersion)
		if err != nil {
			return failOp(fmt.Errorf("resolve Zero release: %w", err))
		}
	}
	if next, err := state.RecordRelease(ctx, operation, kernelReleaseCapability(release)); err != nil {
		return failOp(err)
	} else {
		operation = next
	}

	if err := setPhase("preparing_connector_credential"); err != nil {
		return failOp(err)
	}
	trafficCred, err := h.prepareNodeTrafficReportCredential(ctx, node)
	if err != nil {
		return failOp(err)
	}
	if trafficCred != nil {
		if err := state.EnsureTrafficCredential(ctx, operation, *trafficCred); err != nil {
			return failOp(err)
		}
	}
	connectorCred, err := h.nodeConnectorCredential(node)
	if err != nil {
		return failOp(err)
	}
	if err := h.services.NodeCredentialReconciliation(h.credentialCipher, true).ReconcileNode(ctx, node.ID); err != nil {
		return failOp(fmt.Errorf("reconcile node subscription credentials: %w", err))
	}
	deviceLoad := h.deviceLoadForPublication(ctx, node, probe)
	controlLink, suppressExtended := h.controlLinkForPublication(node, probe)
	runtimeConfig, configSHA, _, err := h.compileNodeRuntimeConfigForCapabilities(
		ctx, node, connectorCred.Raw, false, deviceLoad, controlLink, suppressExtended, true,
	)
	if err != nil {
		return failOp(err)
	}
	compatConfig, _, _, err := h.compileNodeRuntimeConfigForCapabilities(
		ctx, node, connectorCred.Raw, false, deviceLoad, controlLink, suppressExtended, false,
	)
	if err != nil {
		return failOp(err)
	}

	if network.CompareKernelVersions(probe.Version, release.Version) > 0 && !action.AllowDowngrade {
		cause := fmt.Errorf("installed Zero %s is newer than selected release %s; set allow_downgrade only after explicit operator confirmation", probe.Version, release.Version)
		return state.BlockDowngrade(ctx, operation, kernelProbeCapability(probe), kernelReleaseCapability(release), configSHA, cause)
	}

	if err := setPhase("downloading"); err != nil {
		return failOp(err)
	}
	if len(binary) == 0 {
		binary, binarySHA, err = downloadZeroBinary(ctx, release)
		if err != nil {
			return failOp(err)
		}
	}
	cachedSHA, err := h.storeMaintenanceBlob(binary)
	if err != nil {
		return failOp(fmt.Errorf("cache maintenance binary: %w", err))
	}
	binarySHA = cachedSHA

	opAction := network.ClassifyKernelAction(kernelProbeCapability(probe), release.Version, binarySHA, configSHA)
	if opAction == "manual_review" && action.AllowDowngrade {
		opAction = "downgrade"
	}
	if opAction == "none" && probe.BinarySHA256 == "" && probe.Version != release.Version {
		opAction = "upgrade"
	}
	if next, err := state.RecordAction(ctx, operation, opAction); err != nil {
		return failOp(err)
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
			return failOp(err)
		}
		finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), network.KernelDetectionFinalizeTimeout)
		defer cancel()
		_, err := state.Complete(finalizeCtx, operation, kernelProbeCapability(probe), kernelReleaseCapability(release), binarySHA, configSHA, "Zero configuration synchronized over reverse control link", true, true, "")
		return err
	}

	// Persist durable maintenance plan before notifying Zero.
	now := time.Now().UTC()
	plan := nodeMaintenancePlan{
		OperationID:         operation.ID,
		NodeID:              node.ID,
		Kind:                zeroadapter.MaintenanceKindKernelUpdate,
		Action:              opAction,
		DesiredVersion:      release.Version,
		DesiredSHA256:       binarySHA,
		ConfigSHA256:        configSHA,
		RuntimeConfig:       runtimeConfig,
		CompatRuntimeConfig: compatConfig,
		CreatedAt:           now,
		ExpiresAt:           now.Add(maintenancePlanDefaultTTL),
	}
	if err := h.saveMaintenancePlan(plan); err != nil {
		return failOp(fmt.Errorf("save maintenance plan: %w", err))
	}

	if err := setPhase("notifying_maintenance"); err != nil {
		return failOp(err)
	}
	opIDStr := zeroadapter.CanonicalMaintenanceOperationID(operation.ID)
	notifyCtx, notifyCancel := context.WithTimeout(ctx, 15*time.Second)
	ack, notifyErr := session.Client().MaintenanceNotifyContext(notifyCtx, opIDStr, zeroadapter.MaintenanceKindKernelUpdate)
	notifyCancel()
	if notifyErr != nil {
		return failOp(fmt.Errorf("dispatch maintenance.notify over reverse control link: %w", notifyErr))
	}

	// ACK only means handoff accepted — NEVER complete the operation here!
	if err := setPhase("maintenance_accepted"); err != nil {
		return failOp(err)
	}
	if ack.Status == zeroadapter.MaintenanceStatusRunning {
		_ = setPhase("maintenance_running")
	}

	report, waitErr := h.awaitMaintenanceCompletion(ctx, node.ID, operation.ID, release.Version, ack)
	if waitErr != nil {
		return failOp(waitErr)
	}

	if report.Status != zeroadapter.MaintenanceStatusSucceeded {
		_ = h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), model.NodeOperation{ID: operation.ID, NodeID: node.ID, OperationType: opAction, Status: "running"}, report)
		if report.Error != "" {
			return errors.New(report.Error)
		}
		return fmt.Errorf("maintenance ended with status %s", report.Status)
	}

	// Acceptance verification: confirm the upgraded Zero node is healthy over
	// its live reverse control link (or fresh connector telemetry).
	_ = setPhase("verifying")
	verifiedProbe, verifyErr := h.verifyReverseMaintenanceReconnect(ctx, node, report, release.Version, binarySHA, configSHA)
	if verifyErr != nil {
		return failOp(verifyErr)
	}

	h.deleteMaintenancePlan(operation.ID)
	h.invalidateNodeDeviceLoadCapability(ctx, node.ID)
	summary := fmt.Sprintf("Zero %s %s completed via reverse control link (maintenance.notify.v1)", release.Version, opAction)
	finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), network.KernelDetectionFinalizeTimeout)
	defer cancel()
	_, err = state.Complete(finalizeCtx, operation, kernelProbeCapability(verifiedProbe), kernelReleaseCapability(release), binarySHA, configSHA, summary, true, true, "")
	return err
}

func (h *handlers) awaitMaintenanceCompletion(ctx context.Context, nodeID, opID uint, targetVersion string, initialAck zeroadapter.MaintenanceStatusSnapshot) (nodeMaintenanceReport, error) {
	waitCtx, cancel := context.WithTimeout(ctx, zeroMaintenanceAwaitTimeout)
	defer cancel()

	opIDStr := zeroadapter.CanonicalMaintenanceOperationID(opID)
	ch, unsubscribe := h.maintenanceReports().Subscribe(opID)
	defer unsubscribe()

	if initialAck.Status.IsTerminal() {
		return nodeMaintenanceReport{
			OperationID: opID,
			NodeID:      nodeID,
			Status:      initialAck.Status,
			Message:     initialAck.Message,
			Error:       initialAck.Error,
			ReportedAt:  time.Now().UTC(),
		}, nil
	}

	ticker := time.NewTicker(zeroMaintenancePollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-waitCtx.Done():
			return nodeMaintenanceReport{}, fmt.Errorf("等待节点维护结果超时（operation_id=%s），后台恢复任务将继续追踪", opIDStr)

		case report := <-ch:
			if report.Status == zeroadapter.MaintenanceStatusRunning {
				_ = h.updateMaintenancePhase(ctx, opID, nodeID, "maintenance_running")
			}
			if report.Status.IsTerminal() {
				return report, nil
			}

		case <-ticker.C:
			// Also poll `maintenance.status` over live reverse control link in case
			// the node's HTTP callback was lost during a transient disconnect.
			if session := h.controlLinkHub().Get(nodeID); session != nil {
				pollCtx, pollCancel := context.WithTimeout(waitCtx, 5*time.Second)
				snap, err := session.Client().MaintenanceStatusContext(pollCtx, opIDStr)
				pollCancel()
				if err == nil && snap.Status.IsValid() {
					if snap.OperationID == "" || snap.OperationID == opIDStr {
						if snap.Status == zeroadapter.MaintenanceStatusRunning {
							_ = h.updateMaintenancePhase(ctx, opID, nodeID, "maintenance_running")
						}
						if snap.Status.IsTerminal() {
							installedVer := firstNonEmpty(snap.CurrentVersion, snap.TargetVersion, targetVersion)
							return nodeMaintenanceReport{
								OperationID:      opID,
								NodeID:           nodeID,
								Status:           snap.Status,
								Message:          snap.Message,
								Error:            snap.Error,
								InstalledVersion: installedVer,
								ReportedAt:       time.Now().UTC(),
							}, nil
						}
					}
				}
			}
		}
	}
}

func (h *handlers) verifyReverseMaintenanceReconnect(ctx context.Context, node model.Node, report nodeMaintenanceReport, expectedVersion, expectedBinarySHA, expectedConfigSHA string) (kernelProbe, error) {
	verifyCtx, cancel := context.WithTimeout(ctx, zeroMaintenanceReconnectTimeout)
	defer cancel()

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		if session := h.controlLinkHub().Get(node.ID); session != nil {
			probeCtx, probeCancel := context.WithTimeout(verifyCtx, 5*time.Second)
			health, err := session.Client().HealthContext(probeCtx)
			probeCancel()
			if err == nil && health.IsHealthy() {
				session.RecordHealth(health, false)
				ver := strings.TrimPrefix(strings.TrimSpace(health.EngineBuildID), "v")
				if ver == "" {
					ver = strings.TrimPrefix(strings.TrimSpace(health.Version), "v")
				}
				if ver == "" {
					ver = report.InstalledVersion
				}
				if ver == "" {
					ver = expectedVersion
				}
				if expectedVersion != "" && ver != "" && ver != expectedVersion {
					// Keep waiting briefly in case old session hasn't been replaced yet.
				} else {
					probe := kernelProbe{
						OperatingSystem: report.PlatformOS,
						Architecture:    report.Architecture,
						Libc:            report.Libc,
						Systemd:         true,
						Installed:       true,
						Version:         ver,
						BinarySHA256:    firstNonEmpty(report.InstalledSHA256, expectedBinarySHA),
						ConfigSHA256:    firstNonEmpty(report.AppliedConfigSHA256, expectedConfigSHA),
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
			}
		}
		select {
		case <-verifyCtx.Done():
			// If the node already reported succeeded with matching SHA, trust the
			// report if control link reconnect is delayed slightly, otherwise fail.
			if report.Status == zeroadapter.MaintenanceStatusSucceeded && report.InstalledSHA256 != "" && (expectedBinarySHA == "" || report.InstalledSHA256 == expectedBinarySHA) {
				return kernelProbe{
					OperatingSystem: firstNonEmpty(report.PlatformOS, "linux unknown"),
					Architecture:    firstNonEmpty(report.Architecture, "x86_64"),
					Libc:            report.Libc,
					Systemd:         true,
					Installed:       true,
					Version:         firstNonEmpty(report.InstalledVersion, expectedVersion),
					BinarySHA256:    report.InstalledSHA256,
					ConfigSHA256:    firstNonEmpty(report.AppliedConfigSHA256, expectedConfigSHA),
					ServiceStatus:   "active",
					ControlStatus:   "healthy",
					SSHVerified:     false,
				}, nil
			}
			return kernelProbe{}, fmt.Errorf("节点维护报告成功，但 %s 内未在反向控制通道确认新版本健康上线", zeroMaintenanceReconnectTimeout)
		case <-ticker.C:
		}
	}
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
	if !h.controlLinkHub().SupportsMaintenanceNotify(node.ID) {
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
		err := h.db.WithContext(r.Context()).
			Where("node_id = ? AND status = ? AND operation_type IN ?", node.ID, "succeeded", []string{"install", "upgrade", "downgrade", "repair"}).
			Order("id DESC").First(&latestOp).Error
		if err != nil {
			BadRequest(w, "未找到可回滚的历史内核操作记录。")
			return
		}
		targetOpID = latestOp.ID
	}

	contentBytes, err := json.Marshal(nodeRollbackTaskContent{
		RequestedBy:       claims.UserID,
		Actor:             claims.Email,
		TargetOperationID: targetOpID,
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
	h.StartAdminTaskWorker()
	writeJSON(w, http.StatusAccepted, "kernel rollback task accepted", taskFromBatchReceipt(receipt.BatchReceipt))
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
	now := time.Now().UTC()
	op := model.NodeOperation{
		NodeID:        node.ID,
		OperationType: "rollback",
		Status:        "running",
		Phase:         "notifying_maintenance",
		RequestedBy:   content.RequestedBy,
		StartedAt:     &now,
	}
	if err := h.db.WithContext(ctx).Create(&op).Error; err != nil {
		return err
	}
	_ = h.db.WithContext(ctx).Model(&model.NodeKernelState{}).Where("node_id = ?", node.ID).Updates(map[string]any{
		"phase": "notifying_maintenance", "active_operation_id": op.ID, "last_error": "",
	}).Error

	if session := h.controlLinkHub().Get(node.ID); session != nil && session.SupportsMaintenanceNotify() {
		plan := nodeMaintenancePlan{
			OperationID:        op.ID,
			NodeID:             node.ID,
			Kind:               zeroadapter.MaintenanceKindKernelUpdate,
			Action:             "rollback",
			RollbackTargetOpID: content.TargetOperationID,
			CreatedAt:          now,
			ExpiresAt:          now.Add(maintenancePlanDefaultTTL),
		}
		if err := h.saveMaintenancePlan(plan); err != nil {
			_ = h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), op, nodeMaintenanceReport{
				OperationID: op.ID, NodeID: node.ID, Status: zeroadapter.MaintenanceStatusFailed, Error: err.Error(), ReportedAt: time.Now().UTC(),
			})
			return err
		}
		opIDStr := zeroadapter.CanonicalMaintenanceOperationID(op.ID)
		notifyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		ack, notifyErr := session.Client().MaintenanceNotifyContext(notifyCtx, opIDStr, zeroadapter.MaintenanceKindKernelUpdate)
		cancel()
		if notifyErr != nil {
			h.deleteMaintenancePlan(op.ID)
			_ = h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), op, nodeMaintenanceReport{
				OperationID: op.ID, NodeID: node.ID, Status: zeroadapter.MaintenanceStatusFailed, Error: notifyErr.Error(), ReportedAt: time.Now().UTC(),
			})
			return notifyErr
		}
		_ = h.updateMaintenancePhase(ctx, op.ID, node.ID, "maintenance_accepted")
		report, waitErr := h.awaitMaintenanceCompletion(ctx, node.ID, op.ID, "", ack)
		if waitErr != nil {
			_ = h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), op, nodeMaintenanceReport{
				OperationID: op.ID, NodeID: node.ID, Status: zeroadapter.MaintenanceStatusFailed, Error: waitErr.Error(), ReportedAt: time.Now().UTC(),
			})
			return waitErr
		}
		if report.Status == zeroadapter.MaintenanceStatusSucceeded {
			if verified, vErr := h.verifyReverseMaintenanceReconnect(ctx, node, report, "", "", ""); vErr == nil {
				report.InstalledVersion = firstNonEmpty(report.InstalledVersion, verified.Version)
				report.InstalledSHA256 = firstNonEmpty(report.InstalledSHA256, verified.BinarySHA256)
			}
			h.invalidateNodeDeviceLoadCapability(ctx, node.ID)
		}
		_ = h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), op, report)
		if report.Status != zeroadapter.MaintenanceStatusSucceeded {
			return errors.New(firstNonEmpty(report.Error, "kernel rollback failed"))
		}
		return nil
	}

	// SSH fallback rollback
	if err := h.rollbackNodeKernel(ctx, node, content.TargetOperationID); err != nil {
		_ = h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), op, nodeMaintenanceReport{
			OperationID: op.ID, NodeID: node.ID, Status: zeroadapter.MaintenanceStatusRollbackFailed, Error: err.Error(), ReportedAt: time.Now().UTC(),
		})
		return err
	}
	probe, _ := h.probeNodeKernelContext(ctx, node)
	h.invalidateNodeDeviceLoadCapability(ctx, node.ID)
	_ = h.finalizeMaintenanceOperation(context.WithoutCancel(ctx), op, nodeMaintenanceReport{
		OperationID:         op.ID,
		NodeID:              node.ID,
		Status:              zeroadapter.MaintenanceStatusSucceeded,
		Message:             fmt.Sprintf("已通过 SSH 回滚至操作 #%d 之前的内核版本", content.TargetOperationID),
		PlatformOS:          probe.OperatingSystem,
		Architecture:        probe.Architecture,
		Libc:                probe.Libc,
		InstalledVersion:    probe.Version,
		InstalledSHA256:     probe.BinarySHA256,
		AppliedConfigSHA256: probe.ConfigSHA256,
		ReportedAt:          time.Now().UTC(),
	})
	return nil
}

// nodeMaintenanceJobs returns the periodic recovery job that reconciles
// in-flight reverse-control-link maintenance operations after disconnects or
// ZBoard process restarts.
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

func (h *handlers) recoverPendingNodeMaintenance(ctx context.Context) error {
	if h.db == nil {
		return nil
	}
	now := time.Now().UTC()
	var ops []model.NodeOperation
	err := h.db.WithContext(ctx).
		Where("status = ? AND phase IN ? AND updated_at < ?",
			"running",
			[]string{"notifying_maintenance", "maintenance_accepted", "maintenance_running", "staging", "verifying"},
			now.Add(-20*time.Second),
		).
		Order("id ASC").Limit(20).Find(&ops).Error
	if err != nil || len(ops) == 0 {
		return err
	}
	for _, op := range ops {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		opIDStr := zeroadapter.CanonicalMaintenanceOperationID(op.ID)
		if session := h.controlLinkHub().Get(op.NodeID); session != nil && session.SupportsMaintenanceNotify() {
			pollCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			snap, pollErr := session.Client().MaintenanceStatusContext(pollCtx, opIDStr)
			cancel()
			if pollErr == nil && snap.Status.IsTerminal() && (snap.OperationID == "" || snap.OperationID == opIDStr) {
				healthCtx, hCancel := context.WithTimeout(ctx, 3*time.Second)
				health, _ := session.Client().HealthContext(healthCtx)
				hCancel()
				ver := firstNonEmpty(
					strings.TrimPrefix(strings.TrimSpace(health.EngineBuildID), "v"),
					snap.CurrentVersion,
					strings.TrimPrefix(strings.TrimSpace(session.KernelVersion()), "v"),
				)
				_ = h.finalizeMaintenanceOperation(ctx, op, nodeMaintenanceReport{
					OperationID:      op.ID,
					NodeID:           op.NodeID,
					Status:           snap.Status,
					Message:          snap.Message,
					Error:            snap.Error,
					InstalledVersion: ver,
					ReportedAt:       now,
				})
				continue
			}
		}
		startedAt := op.CreatedAt
		if op.StartedAt != nil {
			startedAt = *op.StartedAt
		}
		if now.Sub(startedAt) > zeroMaintenanceOrphanLeaseWindow {
			log.Printf("expiring orphaned node maintenance operation %d for node %d", op.ID, op.NodeID)
			_ = h.finalizeMaintenanceOperation(ctx, op, nodeMaintenanceReport{
				OperationID: op.ID,
				NodeID:      op.NodeID,
				Status:      zeroadapter.MaintenanceStatusFailed,
				Error:       "维护操作超过租约时间未收到节点终态回执，已自动结束锁定以便重试",
				ReportedAt:  now,
			})
		}
	}
	return nil
}
