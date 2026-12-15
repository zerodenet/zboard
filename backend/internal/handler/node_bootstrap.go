package handler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	networkcap "github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"github.com/zerodenet/zboard/backend/internal/nodecleanup"
	"github.com/zerodenet/zboard/backend/internal/nodeinstall"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	defaultBootstrapTokenTTLMinutes = 30
	minBootstrapTokenTTLMinutes     = 5
	maxBootstrapTokenTTLMinutes     = 24 * 60
	maxBootstrapTokenUses           = 10
)

type bootstrapTokenIssueRequest struct {
	TTLMinutes          int       `json:"ttl_minutes"`
	MaxUses             int       `json:"max_uses"`
	Version             string    `json:"version"`
	EnableBBR           bool      `json:"enable_bbr"`
	ControlLink         *bool     `json:"control_link"`
	AnnounceHealth      *bool     `json:"announce_health_on_connect"`
	ConnectTimeoutMS    *uint64   `json:"connect_timeout_ms"`
	AutoSubscribeEvents *[]string `json:"auto_subscribe_events"`
}

type bootstrapTokenView struct {
	NodeID          uint   `json:"node_id"`
	Active          bool   `json:"active"`
	Token           string `json:"token,omitempty"`
	TokenPrefix     string `json:"token_prefix,omitempty"`
	ExpiresAt       string `json:"expires_at,omitempty"`
	Expired         bool   `json:"expired,omitempty"`
	Exhausted       bool   `json:"exhausted,omitempty"`
	MaxUses         int    `json:"max_uses,omitempty"`
	UsedCount       int    `json:"used_count,omitempty"`
	Version         string `json:"version,omitempty"`
	EnableBBR       bool   `json:"enable_bbr,omitempty"`
	ControlLink     bool   `json:"control_link,omitempty"`
	CreatedAt       string `json:"created_at,omitempty"`
	PanelURL        string `json:"panel_url,omitempty"`
	ScriptURL       string `json:"script_url,omitempty"`
	InstallCommand  string `json:"install_command,omitempty"`
	DownloadCommand string `json:"download_command,omitempty"`
}

func generateBootstrapToken() (raw, prefix, hash string, err error) {
	buf := make([]byte, 24)
	if _, err = rand.Read(buf); err != nil {
		return "", "", "", err
	}
	raw = "zbt_" + hex.EncodeToString(buf)
	prefix = raw[:12]
	sum := sha256.Sum256([]byte(raw))
	hash = hex.EncodeToString(sum[:])
	return raw, prefix, hash, nil
}

func hashBootstrapToken(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

func (h *handlers) resolvePanelPublicURL(r *http.Request) string {
	if h.db != nil {
		var installation model.Installation
		if err := h.db.Select("site_url").First(&installation, 1).Error; err == nil {
			if trimmed := strings.TrimRight(strings.TrimSpace(installation.SiteURL), "/"); trimmed != "" {
				return trimmed
			}
		}
	}
	if r != nil && strings.TrimSpace(r.Host) != "" {
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
			scheme = "https"
		}
		return scheme + "://" + strings.TrimSpace(r.Host)
	}
	return ""
}

func mergeNodeBootstrapTokenConfig(existing string, tokenRecord *zeroadapter.NodeBootstrapTokenRecord, cl *zeroadapter.ControlLinkConnectOptions) (string, error) {
	envelope := map[string]any{}
	trimmed := strings.TrimSpace(existing)
	if trimmed != "" && trimmed != "null" {
		if err := json.Unmarshal([]byte(trimmed), &envelope); err != nil || envelope == nil {
			envelope = map[string]any{}
		}
	}
	if tokenRecord == nil {
		delete(envelope, "bootstrap_token")
	} else {
		envelope["bootstrap_token"] = tokenRecord
	}
	if cl != nil {
		envelope["control_link"] = cl
	}
	encoded, err := json.Marshal(envelope)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func buildBootstrapTokenView(nodeID uint, rec *zeroadapter.NodeBootstrapTokenRecord, rawToken, panelURL string, now time.Time) bootstrapTokenView {
	view := bootstrapTokenView{
		NodeID:   nodeID,
		PanelURL: panelURL,
	}
	if rec == nil || strings.TrimSpace(rec.TokenHash) == "" {
		return view
	}
	expiresAt, _ := time.Parse(time.RFC3339, rec.ExpiresAt)
	expired := !expiresAt.IsZero() && now.After(expiresAt)
	exhausted := rec.MaxUses > 0 && rec.UsedCount >= rec.MaxUses
	view.TokenPrefix = rec.TokenPrefix
	view.ExpiresAt = rec.ExpiresAt
	view.Expired = expired
	view.Exhausted = exhausted
	view.MaxUses = rec.MaxUses
	view.UsedCount = rec.UsedCount
	view.Version = rec.Version
	view.EnableBBR = rec.EnableBBR
	view.ControlLink = rec.ControlLink
	view.CreatedAt = rec.CreatedAt
	view.Active = !expired && !exhausted
	if rawToken != "" && panelURL != "" {
		view.Token = rawToken
		scriptURL := fmt.Sprintf("%s/api/zero/bootstrap/script?node_id=%d&token=%s",
			strings.TrimRight(panelURL, "/"), nodeID, url.QueryEscape(rawToken))
		view.ScriptURL = scriptURL
		view.InstallCommand = fmt.Sprintf("curl -fsSL %q | sudo sh", scriptURL)
		view.DownloadCommand = fmt.Sprintf("curl -fsSL %q -o zero-install.sh && sudo sh zero-install.sh", scriptURL)
	}
	return view
}

// NodeInstallScriptHandler serves the standalone, readable POSIX shell node
// installation & maintenance script for inspection or offline customization.
func (h *handlers) NodeInstallScriptHandler(w http.ResponseWriter, r *http.Request) {
	if _, err := h.requireAdmin(w, r); err != nil {
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="zboard-zero-manage.sh"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(nodeinstall.Script)
}

// NodeBootstrapTokenHandler manages short-lived per-node bootstrap tokens for
// SSH-free one-line installation.
//   - GET    /api/v1/nodes/:id/bootstrap-token
//   - POST   /api/v1/nodes/:id/bootstrap-token
//   - DELETE /api/v1/nodes/:id/bootstrap-token
func (h *handlers) NodeBootstrapTokenHandler(w http.ResponseWriter, r *http.Request) {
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
	if networkcap.NodeManagementClosed(node.LifecycleStatus) {
		BadRequest(w, "节点已归档或正在删除，无法签发安装令牌。")
		return
	}
	panelURL := h.resolvePanelPublicURL(r)
	now := time.Now().UTC()

	switch r.Method {
	case http.MethodGet:
		cfg, _ := zeroadapter.ReadNodeZeroConfig(node.Config)
		OK(w, buildBootstrapTokenView(node.ID, cfg.BootstrapToken, "", panelURL, now))
		return

	case http.MethodDelete:
		merged, err := mergeNodeBootstrapTokenConfig(node.Config, nil, nil)
		if err != nil {
			ServerError(w, err)
			return
		}
		if _, err := h.services.NodeAdministration.Update(r.Context(), claims.UserID, networkcap.NodeUpdateRequest{
			ID:     node.ID,
			Config: &merged,
		}); err != nil {
			if writeNodeAdministrationError(w, err) {
				return
			}
			ServerError(w, err)
			return
		}
		OK(w, buildBootstrapTokenView(node.ID, nil, "", panelURL, now))
		return

	case http.MethodPost:
		var req bootstrapTokenIssueRequest
		if r.Body != nil && r.ContentLength != 0 {
			if err := decodeBody(r, &req); err != nil {
				BadRequest(w, err.Error())
				return
			}
		}
		ttl := req.TTLMinutes
		if ttl == 0 {
			ttl = defaultBootstrapTokenTTLMinutes
		}
		if ttl < minBootstrapTokenTTLMinutes || ttl > maxBootstrapTokenTTLMinutes {
			BadRequest(w, fmt.Sprintf("令牌有效期需在 %d 至 %d 分钟之间。", minBootstrapTokenTTLMinutes, maxBootstrapTokenTTLMinutes))
			return
		}
		maxUses := req.MaxUses
		if maxUses == 0 {
			maxUses = 1
		}
		if maxUses < 1 || maxUses > maxBootstrapTokenUses {
			BadRequest(w, fmt.Sprintf("最大使用次数需在 1 至 %d 之间。", maxBootstrapTokenUses))
			return
		}
		version := strings.TrimPrefix(strings.TrimSpace(req.Version), "v")
		if version != "" && !localZeroVersionPattern.MatchString(version) {
			BadRequest(w, "请选择有效的 Zero 版本号。")
			return
		}
		enableControlLink := true
		if req.ControlLink != nil {
			enableControlLink = *req.ControlLink
		}

		// Optionally align node's control_link preferences when provided.
		var clUpdate *zeroadapter.ControlLinkConnectOptions
		if req.AnnounceHealth != nil || req.ConnectTimeoutMS != nil || req.AutoSubscribeEvents != nil {
			existing, _ := zeroadapter.ReadNodeZeroConfig(node.Config)
			nextCL := zeroadapter.ControlLinkConnectOptions{}
			if existing.ControlLink != nil {
				nextCL = *existing.ControlLink
			}
			if req.AnnounceHealth != nil {
				v := *req.AnnounceHealth
				nextCL.AnnounceHealthOnConnect = &v
			}
			if req.ConnectTimeoutMS != nil {
				v := *req.ConnectTimeoutMS
				nextCL.ConnectTimeoutMS = &v
			}
			if req.AutoSubscribeEvents != nil {
				copied := append([]string(nil), (*req.AutoSubscribeEvents)...)
				nextCL.AutoSubscribeEvents = &copied
			}
			if err := zeroadapter.ValidateControlLinkConnectOptions(&nextCL); err != nil {
				BadRequest(w, err.Error())
				return
			}
			clUpdate = &nextCL
		}

		rawToken, prefix, hash, err := generateBootstrapToken()
		if err != nil {
			ServerError(w, err)
			return
		}
		record := &zeroadapter.NodeBootstrapTokenRecord{
			TokenHash:   hash,
			TokenPrefix: prefix,
			ExpiresAt:   now.Add(time.Duration(ttl) * time.Minute).Format(time.RFC3339),
			MaxUses:     maxUses,
			UsedCount:   0,
			Version:     version,
			EnableBBR:   req.EnableBBR,
			ControlLink: enableControlLink,
			CreatedBy:   claims.UserID,
			CreatedAt:   now.Format(time.RFC3339),
		}
		merged, err := mergeNodeBootstrapTokenConfig(node.Config, record, clUpdate)
		if err != nil {
			ServerError(w, err)
			return
		}
		if _, err := h.services.NodeAdministration.Update(r.Context(), claims.UserID, networkcap.NodeUpdateRequest{
			ID:     node.ID,
			Config: &merged,
		}); err != nil {
			if writeNodeAdministrationError(w, err) {
				return
			}
			ServerError(w, err)
			return
		}
		OK(w, buildBootstrapTokenView(node.ID, record, rawToken, panelURL, now))
		return

	default:
		writeJSON(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

func validateBootstrapTokenRecord(rec *zeroadapter.NodeBootstrapTokenRecord, rawToken string, now time.Time) error {
	if rec == nil || strings.TrimSpace(rec.TokenHash) == "" {
		return errors.New("bootstrap token is not active")
	}
	candidate := hashBootstrapToken(rawToken)
	if subtle.ConstantTimeCompare([]byte(candidate), []byte(strings.ToLower(strings.TrimSpace(rec.TokenHash)))) != 1 {
		return errors.New("invalid bootstrap token")
	}
	if rec.ExpiresAt != "" {
		exp, err := time.Parse(time.RFC3339, rec.ExpiresAt)
		if err == nil && now.After(exp) {
			return errors.New("bootstrap token has expired")
		}
	}
	if rec.MaxUses > 0 && rec.UsedCount >= rec.MaxUses {
		return errors.New("bootstrap token has already been used")
	}
	return nil
}

// ZeroBootstrapScriptHandler serves a readable, self-contained POSIX shell
// installer pre-wired with the node's temporary bootstrap token. Fetching the
// script validates the token without consuming it, allowing operators to
// download and inspect the script before running `sudo sh`.
func (h *handlers) ZeroBootstrapScriptHandler(w http.ResponseWriter, r *http.Request) {
	rawNodeID := strings.TrimSpace(r.URL.Query().Get("node_id"))
	rawToken := strings.TrimSpace(r.URL.Query().Get("token"))
	if rawToken == "" {
		rawToken = strings.TrimPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ")
	}
	nodeID64, err := strconv.ParseUint(rawNodeID, 10, 64)
	if err != nil || nodeID64 == 0 || rawToken == "" {
		Unauthorized(w, "missing or invalid node_id / bootstrap token")
		return
	}
	node, err := h.loadNodeContext(r.Context(), uint(nodeID64))
	if err != nil {
		Unauthorized(w, "invalid bootstrap token")
		return
	}
	if networkcap.NodeManagementClosed(node.LifecycleStatus) {
		Unauthorized(w, "node is not accepting bootstrap")
		return
	}
	cfg, _ := zeroadapter.ReadNodeZeroConfig(node.Config)
	if err := validateBootstrapTokenRecord(cfg.BootstrapToken, rawToken, time.Now().UTC()); err != nil {
		Unauthorized(w, err.Error())
		return
	}
	panelURL := h.resolvePanelPublicURL(r)
	if panelURL == "" {
		BadRequest(w, "panel site_url is not configured")
		return
	}

	bbrFlag := ""
	if cfg.BootstrapToken.EnableBBR {
		bbrFlag = " --enable-bbr"
	}
	// Embed the full readable unified script so piping to `sudo sh` OR saving to
	// a file and inspecting/editing works identically with zero second script hop.
	var script strings.Builder
	script.WriteString("#!/bin/sh\n")
	script.WriteString("# ZBoard Zero Node One-Line Installer\n")
	script.WriteString(fmt.Sprintf("# Node: %s (ID=%d) | Panel: %s | Expires: %s\n", node.Name, node.ID, panelURL, cfg.BootstrapToken.ExpiresAt))
	script.WriteString("# Safe to save, inspect, and customize before running with `sudo sh`.\n")
	script.WriteString("set -eu\n\n")
	script.WriteString(fmt.Sprintf("ZBOARD_PANEL_URL=${ZBOARD_PANEL_URL:-%s}\n", shellQuote(panelURL)))
	script.WriteString(fmt.Sprintf("ZBOARD_NODE_ID=${ZBOARD_NODE_ID:-%s}\n", shellQuote(strconv.FormatUint(nodeID64, 10))))
	script.WriteString(fmt.Sprintf("ZBOARD_BOOTSTRAP_TOKEN=${ZBOARD_BOOTSTRAP_TOKEN:-%s}\n", shellQuote(rawToken)))
	script.WriteString("tmp_manage=$(mktemp \"${TMPDIR:-/tmp}/zboard-zero-manage.XXXXXX\")\n")
	script.WriteString("trap 'rm -f \"$tmp_manage\"' EXIT\n")
	script.WriteString("cat > \"$tmp_manage\" <<'__ZBOARD_ZERO_MANAGE_EOF__'\n")
	script.Write(nodeinstall.Script)
	if len(nodeinstall.Script) > 0 && nodeinstall.Script[len(nodeinstall.Script)-1] != '\n' {
		script.WriteByte('\n')
	}
	script.WriteString("__ZBOARD_ZERO_MANAGE_EOF__\n")
	script.WriteString("chmod 0755 \"$tmp_manage\"\n")
	script.WriteString(fmt.Sprintf("sh \"$tmp_manage\" install --panel-url \"$ZBOARD_PANEL_URL\" --node-id \"$ZBOARD_NODE_ID\" --bootstrap-token \"$ZBOARD_BOOTSTRAP_TOKEN\" --self-script \"$tmp_manage\"%s \"$@\"\n", bbrFlag))

	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(script.String()))
}

// ZeroBootstrapRedeemHandler atomically consumes a temporary bootstrap token,
// ensures the node's Connector & traffic credentials, resolves the platform-
// appropriate Zero binary into ZBoard's artifact cache, compiles runtime config
// with reverse control link enabled, creates a durable NodeOperation, and
// returns the bootstrap bundle.
func (h *handlers) ZeroBootstrapRedeemHandler(w http.ResponseWriter, r *http.Request) {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	rawToken := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
	if rawToken == "" || rawToken == authHeader {
		Unauthorized(w, "missing Bearer bootstrap token")
		return
	}
	fields, err := decodeKeyValueOrJSON(r, 16<<10)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	nodeID64, err := strconv.ParseUint(strings.TrimSpace(fields["node_id"]), 10, 64)
	if err != nil || nodeID64 == 0 {
		BadRequest(w, "node_id is required")
		return
	}
	nodeID := uint(nodeID64)
	now := time.Now().UTC()

	// 1. Atomically verify and consume one use of the bootstrap token.
	var (
		node        model.Node
		tokenRecord zeroadapter.NodeBootstrapTokenRecord
	)
	txErr := h.db.WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&node, nodeID).Error; err != nil {
			return err
		}
		if networkcap.NodeManagementClosed(node.LifecycleStatus) {
			return errors.New("node is archived or deleting")
		}
		cfg, _ := zeroadapter.ReadNodeZeroConfig(node.Config)
		if err := validateBootstrapTokenRecord(cfg.BootstrapToken, rawToken, now); err != nil {
			return err
		}
		rec := *cfg.BootstrapToken
		rec.UsedCount++
		tokenRecord = rec
		updatedCfg, err := mergeNodeBootstrapTokenConfig(node.Config, &rec, nil)
		if err != nil {
			return err
		}
		if err := tx.Model(&node).Update("config", updatedCfg).Error; err != nil {
			return err
		}
		node.Config = updatedCfg
		return nil
	})
	if txErr != nil {
		Unauthorized(w, txErr.Error())
		return
	}

	// 2. Build detected host probe & resolve platform-compatible Zero binary.
	probe := kernelProbe{
		OperatingSystem: strings.TrimSpace(fields["platform_os"]),
		Architecture:    strings.TrimSpace(fields["architecture"]),
		Libc:            strings.TrimSpace(fields["libc"]),
		Systemd:         fields["systemd"] != "0",
	}
	if probe.OperatingSystem == "" {
		probe.OperatingSystem = "linux unknown"
	}
	if probe.Architecture == "" {
		probe.Architecture = "x86_64"
	}
	if probe.Architecture != "x86_64" || !probe.Systemd {
		BadRequest(w, "automatic installation requires Linux x86_64 with systemd")
		return
	}

	release, err := h.resolveZeroRelease(r.Context(), probe, tokenRecord.Version)
	if err != nil {
		ServerError(w, fmt.Errorf("resolve Zero release for bootstrap: %w", err))
		return
	}
	binary, binarySHA, err := downloadZeroBinary(r.Context(), release)
	if err != nil {
		ServerError(w, fmt.Errorf("materialize Zero binary for bootstrap: %w", err))
		return
	}
	// Cache the verified binary so the VPS can download directly from ZBoard
	// over Connector auth without needing outbound GitHub access.
	if cachedID, _, importErr := h.offlineKernelStore().Import(r.Context(), binary); importErr == nil {
		binarySHA = cachedID
	} else if blobSHA, blobErr := h.storeMaintenanceBlob(binary); blobErr == nil {
		binarySHA = blobSHA
	} else {
		ServerError(w, fmt.Errorf("cache bootstrap binary: %w", blobErr))
		return
	}

	// 3. Ensure traffic report credential + Connector credential exist and are active.
	if trafficCred, err := h.prepareNodeTrafficReportCredential(r.Context(), node); err == nil && trafficCred != nil {
		_ = h.db.WithContext(r.Context()).Model(&model.Node{}).
			Where("id = ? AND traffic_secret = '' AND traffic_secret_revoked_at IS NULL", node.ID).
			Updates(map[string]any{
				"traffic_secret":            trafficCred.Ciphertext,
				"traffic_secret_prefix":     trafficCred.Prefix,
				"traffic_secret_revoked_at": nil,
			}).Error
	}
	connectorCred, err := h.nodeConnectorCredential(node)
	if err != nil {
		ServerError(w, err)
		return
	}
	if connectorCred.IsNew {
		if err := h.db.WithContext(r.Context()).Model(&model.Node{}).Where("id = ?", node.ID).Updates(map[string]any{
			"node_credential":            connectorCred.Encrypted,
			"node_credential_prefix":     connectorCred.Prefix,
			"node_credential_revoked_at": nil,
		}).Error; err != nil {
			ServerError(w, err)
			return
		}
		h.invalidateZeroEventCredential(node.ID)
	}
	// Reconcile any existing subscription credentials assigned to this node.
	if err := h.services.NodeCredentialReconciliation(h.credentialCipher, true).ReconcileNode(r.Context(), node.ID); err != nil {
		ServerError(w, fmt.Errorf("reconcile node credentials: %w", err))
		return
	}

	// 4. Compile runtime configuration with reverse control link & maintenance handoff enabled,
	// plus a compatibility variant without api.maintenance for pre-maintenance.notify.v1 binaries.
	runtimeConfig, configSHA, _, err := h.compileNodeRuntimeConfigForCapabilities(
		r.Context(), node, connectorCred.Raw, false, true, tokenRecord.ControlLink, false, true,
	)
	if err != nil {
		ServerError(w, fmt.Errorf("compile bootstrap runtime config: %w", err))
		return
	}
	compatConfig, _, _, err := h.compileNodeRuntimeConfigForCapabilities(
		r.Context(), node, connectorCred.Raw, false, true, tokenRecord.ControlLink, false, false,
	)
	if err != nil {
		ServerError(w, fmt.Errorf("compile bootstrap compat runtime config: %w", err))
		return
	}

	// 5. Create durable NodeOperation & update NodeKernelState.
	actorID := tokenRecord.CreatedBy
	if actorID == 0 {
		actorID = 1
	}
	operation := model.NodeOperation{
		NodeID:         node.ID,
		OperationType:  "install",
		Status:         "running",
		Phase:          "staging",
		RequestedBy:    actorID,
		DesiredVersion: release.Version,
		DesiredSHA256:  binarySHA,
		ArtifactURL:    release.ArtifactURL,
		StartedAt:      &now,
	}
	if err := h.db.WithContext(r.Context()).Create(&operation).Error; err != nil {
		ServerError(w, err)
		return
	}
	_ = h.upsertBootstrapKernelState(r.Context(), node.ID, operation.ID, probe, release.Version, binarySHA, configSHA, now)

	// 6. Persist maintenance plan so artifact download + report callback work identically.
	plan := nodeMaintenancePlan{
		OperationID:         operation.ID,
		NodeID:              node.ID,
		Kind:                zeroadapter.MaintenanceKindKernelUpdate,
		Action:              "install",
		DesiredVersion:      release.Version,
		DesiredSHA256:       binarySHA,
		ConfigSHA256:        configSHA,
		RuntimeConfig:       runtimeConfig,
		CompatRuntimeConfig: compatConfig,
		EnableBBR:           tokenRecord.EnableBBR,
		CreatedAt:           now,
		ExpiresAt:           now.Add(maintenancePlanDefaultTTL),
	}
	if err := h.saveMaintenancePlan(plan); err != nil {
		ServerError(w, fmt.Errorf("save bootstrap maintenance plan: %w", err))
		return
	}

	panelURL := strings.TrimRight(h.resolvePanelPublicURL(r), "/")
	opIDStr := zeroadapter.CanonicalMaintenanceOperationID(operation.ID)
	sourceID := fmt.Sprintf("node-%d", node.ID)
	artifactURL := fmt.Sprintf("%s/api/zero/maintenance/operations/%s/artifact", panelURL, opIDStr)

	if wantsEnvFormat(r) {
		bbrVal := "0"
		if tokenRecord.EnableBBR {
			bbrVal = "1"
		}
		writeEnvKV(w, [][2]string{
			{"OPERATION_ID", opIDStr},
			{"NODE_ID", strconv.FormatUint(uint64(node.ID), 10)},
			{"SOURCE_ID", sourceID},
			{"VERSION", release.Version},
			{"ARTIFACT_URL", artifactURL},
			{"ARTIFACT_SHA256", binarySHA},
			{"CONFIG_SHA256", configSHA},
			{"CONNECTOR_KEY", connectorCred.Raw},
			{"ENABLE_BBR", bbrVal},
			{"RUNTIME_CONFIG_B64", base64.StdEncoding.EncodeToString(runtimeConfig)},
			{"RUNTIME_CONFIG_COMPAT_B64", base64.StdEncoding.EncodeToString(compatConfig)},
			{"CLEANUP_SCRIPT_B64", base64.StdEncoding.EncodeToString(nodecleanup.Script)},
			{"MANAGE_SCRIPT_B64", base64.StdEncoding.EncodeToString(nodeinstall.Script)},
		})
		return
	}

	OK(w, map[string]any{
		"operation_id":    opIDStr,
		"node_id":         node.ID,
		"source_id":       sourceID,
		"version":         release.Version,
		"artifact_url":    artifactURL,
		"artifact_sha256": binarySHA,
		"config_sha256":   configSHA,
		"connector_key":   connectorCred.Raw,
		"enable_bbr":      tokenRecord.EnableBBR,
		"runtime_config":  json.RawMessage(runtimeConfig),
	})
}

func (h *handlers) upsertBootstrapKernelState(ctx context.Context, nodeID, opID uint, probe kernelProbe, desiredVersion, desiredSHA, configSHA string, now time.Time) error {
	var state model.NodeKernelState
	err := h.db.WithContext(ctx).Where("node_id = ?", nodeID).First(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		row := model.NodeKernelState{
			NodeID:              nodeID,
			Status:              "reconciling",
			Phase:               "staging",
			RecommendedAction:   "install",
			PlatformOS:          probe.OperatingSystem,
			Architecture:        probe.Architecture,
			Libc:                probe.Libc,
			DesiredVersion:      desiredVersion,
			DesiredSHA256:       desiredSHA,
			DesiredConfigSHA256: configSHA,
			ServiceStatus:       "unknown",
			ControlStatus:       "unknown",
			ActiveOperationID:   &opID,
			LastDetectedAt:      &now,
		}
		return h.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
	}
	if err != nil {
		return err
	}
	return h.db.WithContext(ctx).Model(&state).Updates(map[string]any{
		"phase":                 "staging",
		"platform_os":           probe.OperatingSystem,
		"architecture":          probe.Architecture,
		"libc":                  probe.Libc,
		"desired_version":       desiredVersion,
		"desired_sha256":        desiredSHA,
		"desired_config_sha256": configSHA,
		"active_operation_id":   opID,
		"last_error":            "",
	}).Error
}
