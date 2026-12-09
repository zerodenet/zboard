package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	zeroControlSchemaV1               = "zero.control.v1"
	zeroControlPullActiveWindow       = 45 * time.Second
	zeroControlPullDefaultPollSeconds = 5
)

type zeroControlDesiredResponse struct {
	SchemaID            string          `json:"schema_id"`
	NodeID              uint            `json:"node_id"`
	UpToDate            bool            `json:"up_to_date"`
	DeploymentID        uint            `json:"deployment_id,omitempty"`
	DesiredConfigSHA256 string          `json:"desired_config_sha256,omitempty"`
	RuntimeConfig       json.RawMessage `json:"runtime_config,omitempty"`
	RevokedPrincipals   []string        `json:"revoked_principals,omitempty"`
	PollIntervalSeconds int             `json:"poll_interval_seconds"`
}

type zeroControlAckRequest struct {
	SchemaID            string `json:"schema_id"`
	SourceID            string `json:"source_id"`
	DeploymentID        uint   `json:"deployment_id"`
	AppliedConfigSHA256 string `json:"applied_config_sha256"`
	CoreInstanceID      string `json:"core_instance_id"`
	ConfigRevision      uint64 `json:"config_revision"`
	Status              string `json:"status"`
	Output              string `json:"output"`
	Error               string `json:"error"`
	ConnectionsDrained  bool   `json:"connections_drained"`
	ClosedFlows         int    `json:"closed_flows"`
	KernelVersion       string `json:"kernel_version"`
	BinarySHA256        string `json:"binary_sha256"`
	DeviceLoadSupported *bool  `json:"device_load_supported,omitempty"`
}

type zeroControlAckResponse struct {
	Accepted           bool   `json:"accepted"`
	DeploymentID       uint   `json:"deployment_id"`
	Status             string `json:"status"`
	ConnectionsDrained bool   `json:"connections_drained"`
}

type nodePullBootstrapResponse struct {
	NodeID                uint       `json:"node_id"`
	SourceID              string     `json:"source_id"`
	SchemaID              string     `json:"schema_id"`
	PanelURL              string     `json:"panel_url"`
	DesiredURL            string     `json:"desired_url"`
	AckURL                string     `json:"ack_url"`
	ConnectorKey          string     `json:"connector_key"`
	ConnectorKeyPrefix    string     `json:"connector_key_prefix"`
	ControlPullSupported  bool       `json:"control_pull_supported"`
	CompatibilityNote     string     `json:"compatibility_note,omitempty"`
	PullOnline            bool       `json:"pull_online"`
	ControlPullLastSeenAt *time.Time `json:"control_pull_last_seen_at,omitempty"`
	ControlConfigJSON     string     `json:"control_config_json"`
}

// nodeControlPullSupported reports whether the node's running kernel is known
// to support native outbound control-plane pull. Current Zero releases only
// implement one-way event sinks and passive control listeners, so this stays
// false until a kernel actually checks in over the outbound pull plane (or a
// future release advertises explicit pull capability).
func nodeControlPullSupported(node model.Node) bool {
	return node.ControlPullLastSeenAt != nil
}

func resolveZeroControlSourceID(r *http.Request, bodySourceID string) string {
	if s := strings.TrimSpace(bodySourceID); s != "" {
		return s
	}
	if s := strings.TrimSpace(r.URL.Query().Get("source_id")); s != "" {
		return s
	}
	if s := strings.TrimSpace(r.Header.Get("X-ZBoard-Source-ID")); s != "" {
		return s
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("node_id")); raw != "" {
		if id, err := strconv.ParseUint(raw, 10, 64); err == nil && id > 0 {
			return fmt.Sprintf("node-%d", id)
		}
	}
	return ""
}

func (h *handlers) isNodePullControlActive(node model.Node, now time.Time) bool {
	if node.ControlPullLastSeenAt == nil {
		return false
	}
	return !node.ControlPullLastSeenAt.Before(now.Add(-zeroControlPullActiveWindow))
}

func (h *handlers) touchNodePullHeartbeat(ctx context.Context, node model.Node, now time.Time, kernelVersion, binarySHA string, deviceLoad *bool) {
	updates := map[string]any{
		"control_pull_last_seen_at": now,
		"connector_last_seen_at":    now,
		"is_online":                 true,
		"last_seen_at":              now,
	}
	if kernelVersion != "" {
		updates["version"] = kernelVersion
	}
	_ = h.db.WithContext(ctx).Model(&model.Node{}).Where("id = ?", node.ID).Updates(updates).Error

	if kernelVersion != "" || binarySHA != "" {
		stateUpdates := map[string]any{
			"status":         "healthy",
			"service_status": "active",
			"control_status": "healthy",
			"last_detected_at": now,
			"last_healthy_at":  now,
		}
		if kernelVersion != "" {
			stateUpdates["installed_version"] = strings.TrimPrefix(kernelVersion, "v")
		}
		if sha256Pattern.MatchString(strings.ToLower(binarySHA)) {
			stateUpdates["installed_sha256"] = strings.ToLower(binarySHA)
		}
		row := model.NodeKernelState{
			NodeID:           node.ID,
			Status:           "healthy",
			Phase:            "idle",
			ServiceStatus:    "active",
			ControlStatus:    "healthy",
			InstalledVersion: strings.TrimPrefix(kernelVersion, "v"),
			InstalledSHA256:  strings.ToLower(binarySHA),
			LastDetectedAt:   &now,
			LastHealthyAt:    &now,
		}
		_ = h.db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "node_id"}},
			DoUpdates: clause.Assignments(stateUpdates),
		}).Create(&row).Error
	}

	if deviceLoad != nil && sha256Pattern.MatchString(strings.ToLower(binarySHA)) {
		_ = h.services.NodeDeviceLoad.SetCapability(ctx, node, strings.ToLower(binarySHA), *deviceLoad, now)
	}
}

func (h *handlers) listNodeRevokedPrincipals(ctx context.Context, nodeID uint) []string {
	var principals []string
	_ = h.db.WithContext(ctx).Model(&model.ProtocolCredential{}).
		Distinct("principal_key").
		Where("node_id = ? AND status = ? AND principal_key <> ''", nodeID, protocolCredentialStatusRevoked).
		Order("updated_at DESC").
		Limit(512).
		Pluck("principal_key", &principals).Error
	return principals
}

// ZeroControlDesiredHandler serves desired runtime configuration and revocation
// hints to a kernel authenticating with the node's ConnectorKey.
// When the node is already running the latest confirmed config and no publication
// is queued, it returns a minimal up_to_date response with zero compilation cost.
func (h *handlers) ZeroControlDesiredHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sourceID := resolveZeroControlSourceID(r, "")
	if sourceID == "" {
		BadRequest(w, "missing source_id or node_id")
		return
	}
	eventNode, err := h.authenticateZeroEvent(r, sourceID)
	if err != nil {
		Unauthorized(w, err.Error())
		return
	}
	node, err := h.loadNodeContext(ctx, eventNode.ID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			NotFound(w)
			return
		}
		ServerError(w, err)
		return
	}
	if network.NodeManagementClosed(node.LifecycleStatus) {
		OK(w, zeroControlDesiredResponse{
			SchemaID:            zeroControlSchemaV1,
			NodeID:              node.ID,
			UpToDate:            true,
			PollIntervalSeconds: zeroControlPullDefaultPollSeconds,
		})
		return
	}

	now := time.Now().UTC()
	currentSHA := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("current_sha256")))
	kernelVersion := strings.TrimSpace(r.URL.Query().Get("kernel_version"))
	binarySHA := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("binary_sha256")))
	var deviceLoadParam *bool
	if rawDL := strings.TrimSpace(r.URL.Query().Get("device_load")); rawDL == "1" || strings.EqualFold(rawDL, "true") {
		v := true
		deviceLoadParam = &v
	} else if rawDL == "0" || strings.EqualFold(rawDL, "false") {
		v := false
		deviceLoadParam = &v
	}

	h.touchNodePullHeartbeat(ctx, node, now, kernelVersion, binarySHA, deviceLoadParam)

	var pendingQueue model.NodeConfigPublish
	queueFound := h.db.WithContext(ctx).Where("node_id = ?", node.ID).Limit(1).Find(&pendingQueue)
	if queueFound.Error != nil {
		ServerError(w, queueFound.Error)
		return
	}
	appliedSHA := ""
	if node.KernelState != nil {
		appliedSHA = strings.ToLower(strings.TrimSpace(node.KernelState.AppliedConfigSHA256))
	}

	// Fast path: no queued work and node already matches the confirmed applied config.
	if queueFound.RowsAffected == 0 && currentSHA != "" && appliedSHA != "" && currentSHA == appliedSHA {
		OK(w, zeroControlDesiredResponse{
			SchemaID:            zeroControlSchemaV1,
			NodeID:              node.ID,
			UpToDate:            true,
			DesiredConfigSHA256: appliedSHA,
			PollIntervalSeconds: zeroControlPullDefaultPollSeconds,
		})
		return
	}

	lock := h.nodePublishLock(node.ID)
	if err := lock.Lock(ctx); err != nil {
		ServerError(w, err)
		return
	}
	defer lock.Unlock()

	// Re-load node under lock to get freshest state.
	node, err = h.loadNodeContext(ctx, node.ID)
	if err != nil {
		ServerError(w, err)
		return
	}
	if err := h.services.NodeCredentialReconciliation(h.credentialCipher, true).ReconcileNode(ctx, node.ID); err != nil && !errors.Is(err, network.ErrResourcesBusy) {
		ServerError(w, err)
		return
	}
	cred, err := h.nodeConnectorCredential(node)
	if err != nil {
		ServerError(w, err)
		return
	}
	deviceLoad := false
	if deviceLoadParam != nil {
		deviceLoad = *deviceLoadParam
	} else if binarySHA != "" {
		if checked, capErr := h.services.NodeDeviceLoad.Capability(ctx, node.ID, node.AssetTag); capErr == nil && checked.BinarySHA256 == binarySHA {
			deviceLoad = checked.Supported
		}
	} else if node.KernelState != nil && node.KernelState.InstalledSHA256 != "" {
		if checked, capErr := h.services.NodeDeviceLoad.Capability(ctx, node.ID, node.AssetTag); capErr == nil && checked.BinarySHA256 == node.KernelState.InstalledSHA256 {
			deviceLoad = checked.Supported
		}
	}

	runtimeConfig, configSHA, targets, err := h.compileNodeRuntimeConfigForCapabilities(ctx, node, cred.Raw, false, deviceLoad)
	if err != nil {
		ServerError(w, err)
		return
	}

	state := h.services.ConfigurationPublicationState()
	// Check if there is an existing running deployment for this exact desired SHA so repeated polls reuse it cleanly.
	var running model.ProtocolDeployment
	runFound := h.db.WithContext(ctx).
		Where("node_id = ? AND status IN ? AND desired_config_sha256 = ?", node.ID, []string{"running", "reconciling"}, configSHA).
		Order("id DESC").Limit(1).Find(&running)
	if runFound.Error != nil {
		ServerError(w, runFound.Error)
		return
	}

	var deploymentID uint
	if runFound.RowsAffected > 0 {
		deploymentID = running.ID
	} else {
		// If a stale running/reconciling deployment exists with a different SHA,
		// resolve it using the node's reported current_sha256 before opening the new intent.
		var stale model.ProtocolDeployment
		staleFound := h.db.WithContext(ctx).
			Where("node_id = ? AND status IN ?", node.ID, []string{"running", "reconciling"}).
			Order("id DESC").Limit(1).Find(&stale)
		if staleFound.Error == nil && staleFound.RowsAffected > 0 {
			staleView := network.ConfigurationDeployment{
				ID:                  stale.ID,
				ProtocolEndpointID:  stale.ProtocolEndpointID,
				NodeID:              stale.NodeID,
				ConfigRevision:      stale.ConfigRevision,
				DesiredConfigSHA256: stale.DesiredConfigSHA256,
				AppliedConfigSHA256: stale.AppliedConfigSHA256,
				Status:              stale.Status,
			}
			if stale.DesiredConfigSHA256 != "" && currentSHA != "" && stale.DesiredConfigSHA256 == currentSHA {
				_ = state.Resolve(ctx, staleView, true, "ZBOARD_PULL_RECONCILED_APPLIED="+currentSHA)
			} else if stale.Status == "reconciling" || (stale.StartedAt != nil && now.Sub(*stale.StartedAt) >= 30*time.Second) {
				_, _ = state.Fail(ctx, staleView, errors.New("superseded by newer pull configuration intent"), "")
			}
		}

		var triggerEndpointID, requestedBy uint
		if queueFound.RowsAffected > 0 {
			triggerEndpointID = pendingQueue.EndpointID
			requestedBy = pendingQueue.RequestedBy
		}
		started, beginErr := state.Begin(ctx, network.ConfigurationPublicationRequest{
			NodeID:            node.ID,
			TriggerEndpointID: triggerEndpointID,
			RequestedBy:       requestedBy,
		})
		if beginErr != nil {
			if errors.Is(beginErr, network.ErrKernelOperationRunning) {
				OK(w, zeroControlDesiredResponse{
					SchemaID:            zeroControlSchemaV1,
					NodeID:              node.ID,
					UpToDate:            true,
					DesiredConfigSHA256: appliedSHA,
					PollIntervalSeconds: zeroControlPullDefaultPollSeconds,
				})
				return
			}
			ServerError(w, beginErr)
			return
		}
		if started.Deployment.Status == "reconciling" {
			applied := currentSHA != "" && currentSHA == started.Deployment.DesiredConfigSHA256
			if err := state.Resolve(ctx, started.Deployment, applied, "ZBOARD_PULL_RECONCILED"); err != nil {
				ServerError(w, err)
				return
			}
			OK(w, zeroControlDesiredResponse{
				SchemaID:            zeroControlSchemaV1,
				NodeID:              node.ID,
				UpToDate:            true,
				DesiredConfigSHA256: appliedSHA,
				PollIntervalSeconds: 2,
			})
			return
		}
		frozen, freezeErr := state.SetDesiredWithTargets(ctx, started.Deployment, configSHA, targets)
		if freezeErr != nil {
			_, _ = state.Fail(ctx, started.Deployment, freezeErr, "")
			ServerError(w, freezeErr)
			return
		}
		deploymentID = frozen.ID
	}

	revokedPrincipals := h.listNodeRevokedPrincipals(ctx, node.ID)
	OK(w, zeroControlDesiredResponse{
		SchemaID:            zeroControlSchemaV1,
		NodeID:              node.ID,
		UpToDate:            false,
		DeploymentID:        deploymentID,
		DesiredConfigSHA256: configSHA,
		RuntimeConfig:       json.RawMessage(runtimeConfig),
		RevokedPrincipals:   revokedPrincipals,
		PollIntervalSeconds: zeroControlPullDefaultPollSeconds,
	})
}

// ZeroControlAckHandler receives apply/drain receipts from a kernel control
// client and commits the canonical ConfigurationPublicationState delivery proof atomically.
func (h *handlers) ZeroControlAckHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req zeroControlAckRequest
	if err := decodeBody(r, &req); err != nil {
		BadRequest(w, "invalid Zero control ack payload")
		return
	}
	if req.SchemaID != "" && req.SchemaID != zeroControlSchemaV1 {
		BadRequest(w, "unsupported Zero control schema_id")
		return
	}
	sourceID := resolveZeroControlSourceID(r, req.SourceID)
	if sourceID == "" {
		BadRequest(w, "missing source_id")
		return
	}
	eventNode, err := h.authenticateZeroEvent(r, sourceID)
	if err != nil {
		Unauthorized(w, err.Error())
		return
	}
	if req.DeploymentID == 0 {
		BadRequest(w, "deployment_id is required")
		return
	}
	node, err := h.loadNodeContext(ctx, eventNode.ID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			NotFound(w)
			return
		}
		ServerError(w, err)
		return
	}

	now := time.Now().UTC()
	h.touchNodePullHeartbeat(ctx, node, now, strings.TrimSpace(req.KernelVersion), strings.ToLower(strings.TrimSpace(req.BinarySHA256)), req.DeviceLoadSupported)

	lock := h.nodePublishLock(node.ID)
	if err := lock.Lock(ctx); err != nil {
		ServerError(w, err)
		return
	}
	defer lock.Unlock()

	var row model.ProtocolDeployment
	if err := h.db.WithContext(ctx).Where("id = ? AND node_id = ?", req.DeploymentID, node.ID).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			NotFound(w)
			return
		}
		ServerError(w, err)
		return
	}
	// Idempotent ack for already-succeeded deployment.
	if row.Status == "succeeded" && strings.EqualFold(row.AppliedConfigSHA256, strings.TrimSpace(req.AppliedConfigSHA256)) {
		OK(w, zeroControlAckResponse{
			Accepted:           true,
			DeploymentID:       row.ID,
			Status:             row.Status,
			ConnectionsDrained: req.ConnectionsDrained,
		})
		return
	}

	deploymentState := network.ConfigurationDeployment{
		ID:                  row.ID,
		ProtocolEndpointID:  row.ProtocolEndpointID,
		NodeID:              row.NodeID,
		ConfigRevision:      row.ConfigRevision,
		DesiredConfigSHA256: row.DesiredConfigSHA256,
		AppliedConfigSHA256: row.AppliedConfigSHA256,
		Status:              row.Status,
		RequestedBy:         row.RequestedBy,
		StartedAt:           row.StartedAt,
	}
	state := h.services.ConfigurationPublicationState()
	status := strings.ToLower(strings.TrimSpace(req.Status))

	if status == "applied" {
		appliedSHA := strings.ToLower(strings.TrimSpace(req.AppliedConfigSHA256))
		if appliedSHA == "" || appliedSHA != strings.ToLower(row.DesiredConfigSHA256) {
			BadRequest(w, "applied_config_sha256 does not match deployment desired_config_sha256")
			return
		}
		output := strings.TrimSpace(req.Output)
		receiptLine := fmt.Sprintf("ZBOARD_PULL_APPLIED=%s core=%s closed_flows=%d", appliedSHA, strings.TrimSpace(req.CoreInstanceID), req.ClosedFlows)
		if req.ConfigRevision > 0 {
			receiptLine = fmt.Sprintf("ZBOARD_PULL_APPLIED=%s core=%s revision=%d closed_flows=%d", appliedSHA, strings.TrimSpace(req.CoreInstanceID), req.ConfigRevision, req.ClosedFlows)
		}
		if output == "" {
			output = receiptLine
		} else {
			output = output + "\n" + receiptLine
		}
		completed, completeErr := state.Complete(ctx, deploymentState, network.ConfigurationPublicationCompletion{
			ConfigSHA:              appliedSHA,
			Output:                 output,
			LastHealthyAt:          now,
			MieruAccess:            true,
			ManagedPrincipalAccess: true,
		})
		if completeErr != nil {
			ServerError(w, completeErr)
			return
		}
		// Finalize or advance the NodeConfigPublish queue entry atomically.
		_ = h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var queue model.NodeConfigPublish
			found := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("node_id = ?", node.ID).Limit(1).Find(&queue)
			if found.Error != nil || found.RowsAffected == 0 {
				return found.Error
			}
			if req.ConnectionsDrained {
				detail, _ := json.Marshal(map[string]any{
					"generation":            queue.Generation,
					"applied_config_sha256": appliedSHA,
					"scope":                 "native_managed_principals",
					"confirmation":          "kernel_control_plane_ack",
					"closed_flows":          req.ClosedFlows,
				})
				if err := tx.Create(&model.AuditLog{
					Actor:     "zero_control_plane",
					Action:    "node.connection_revocation_verified",
					Target:    fmt.Sprint(node.ID),
					Detail:    string(detail),
					CreatedAt: now,
				}).Error; err != nil {
					return err
				}
				return tx.Where("node_id = ? AND generation = ?", node.ID, queue.Generation).Delete(&model.NodeConfigPublish{}).Error
			}
			return tx.Model(&model.NodeConfigPublish{}).
				Where("node_id = ? AND generation = ?", node.ID, queue.Generation).
				Updates(map[string]any{
					"phase":                 "connections",
					"applied_config_sha256": appliedSHA,
					"last_error":            "",
					"reconciling":           false,
					"deferred":              false,
				}).Error
		})
		OK(w, zeroControlAckResponse{
			Accepted:           true,
			DeploymentID:       completed.ID,
			Status:             completed.Status,
			ConnectionsDrained: req.ConnectionsDrained,
		})
		return
	}

	errMsg := strings.TrimSpace(req.Error)
	if errMsg == "" {
		errMsg = "Zero control plane reported apply failure"
	}
	failed, _ := state.Fail(ctx, deploymentState, errors.New(errMsg), req.Output)
	_ = h.db.WithContext(ctx).Model(&model.NodeConfigPublish{}).
		Where("node_id = ?", node.ID).
		Updates(map[string]any{"last_error": network.TruncateKernelError(errMsg)}).Error
	OK(w, zeroControlAckResponse{
		Accepted:           true,
		DeploymentID:       failed.ID,
		Status:             failed.Status,
		ConnectionsDrained: false,
	})
}

// NodePullBootstrapHandler issues or reuses a node's ConnectorKey and returns
// the native kernel control-plane (zero.control.v1) connection parameters.
func (h *handlers) NodePullBootstrapHandler(w http.ResponseWriter, r *http.Request) {
	if _, err := h.requireAdmin(w, r); err != nil {
		return
	}
	nodeID, err := parsePathID(r.URL.Path, "/api/v1/admin/nodes/")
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
	cred, err := h.nodeConnectorCredential(node)
	if err != nil {
		ServerError(w, err)
		return
	}
	if cred.IsNew {
		if err := h.db.WithContext(r.Context()).Model(&model.Node{}).Where("id = ?", node.ID).Updates(map[string]any{
			"node_credential":            cred.Encrypted,
			"node_credential_prefix":     cred.Prefix,
			"node_credential_revoked_at": nil,
		}).Error; err != nil {
			ServerError(w, err)
			return
		}
		h.invalidateZeroEventCredential(node.ID)
	}
	panelURL := ""
	var installation model.Installation
	if err := h.db.WithContext(r.Context()).First(&installation, 1).Error; err == nil {
		panelURL = strings.TrimRight(strings.TrimSpace(installation.SiteURL), "/")
	}
	if panelURL == "" {
		scheme := "https"
		if r.TLS == nil && !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "http"
		}
		panelURL = scheme + "://" + r.Host
	}

	sourceID := fmt.Sprintf("node-%d", node.ID)
	desiredURL := panelURL + "/api/zero/control/desired"
	ackURL := panelURL + "/api/zero/control/ack"
	controlCfg, _ := json.MarshalIndent(map[string]any{
		"schema_id":             zeroControlSchemaV1,
		"source_id":             sourceID,
		"panel_url":             panelURL,
		"desired_url":           desiredURL,
		"ack_url":               ackURL,
		"bearer_token":          cred.Raw,
		"poll_interval_seconds": zeroControlPullDefaultPollSeconds,
	}, "", "  ")

	supported := nodeControlPullSupported(node)
	compatNote := ""
	if !supported {
		compatNote = "当前节点运行的 Zero 内核尚未支持原生出站控制面拉取，日常配置发布和诊断将继续通过 SSH 兼容闭环执行；升级至支持原生出站控制面的内核后自动启用。"
	}

	OK(w, nodePullBootstrapResponse{
		NodeID:                node.ID,
		SourceID:              sourceID,
		SchemaID:              zeroControlSchemaV1,
		PanelURL:              panelURL,
		DesiredURL:            desiredURL,
		AckURL:                ackURL,
		ConnectorKey:          cred.Raw,
		ConnectorKeyPrefix:    cred.Prefix,
		ControlPullSupported:  supported,
		CompatibilityNote:     compatNote,
		PullOnline:            h.isNodePullControlActive(node, time.Now().UTC()),
		ControlPullLastSeenAt: node.ControlPullLastSeenAt,
		ControlConfigJSON:     string(controlCfg),
	})
}
