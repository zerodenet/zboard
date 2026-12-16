package handler

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestMaintenancePlanRejectsExpiredAndFinalizedOperations(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	rawKey := "plan-auth-secret-key"
	encKey, err := h.credentialCipher.Encrypt(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	node := model.Node{
		Name: "plan-expiry-node", Region: "SG", Address: "198.51.100.70", Config: "{}",
		IsEnabled: true, LifecycleStatus: "active", NodeCredential: encKey, NodeCredentialPrefix: "plan-auth-ke",
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	h.invalidateZeroEventCredential(node.ID)
	sourceID := fmt.Sprintf("node-%d", node.ID)

	binBytes := []byte("fake-zero-binary-payload")
	binSHA, err := h.storeMaintenanceBlob(binBytes)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Expired plan MUST return 410 Gone for BOTH /plan and /artifact.
	now := time.Now().UTC()
	opExpired := model.NodeOperation{
		NodeID: node.ID, OperationType: "upgrade", Status: "running", Phase: "maintenance_accepted",
		DesiredVersion: "0.1.0", DesiredSHA256: binSHA, StartedAt: &now,
	}
	if err := h.db.Create(&opExpired).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.saveMaintenancePlan(nodeMaintenancePlan{
		OperationID: opExpired.ID, NodeID: node.ID, Kind: zeroadapter.MaintenanceKindKernelUpdate,
		Action: "upgrade", DesiredVersion: "0.1.0", DesiredSHA256: binSHA,
		RuntimeConfig: []byte(`{"inbounds":[]}`), CreatedAt: now.Add(-3 * time.Hour), ExpiresAt: now.Add(-1 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"/plan?format=env", "/artifact"} {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/zero/maintenance/operations/%d%s", opExpired.ID, suffix), nil)
		req.Header.Set("Authorization", "Bearer "+rawKey)
		req.Header.Set("X-Zero-Source-Id", sourceID)
		rec := httptest.NewRecorder()
		if strings.HasPrefix(suffix, "/plan") {
			h.ZeroMaintenancePlanHandler(rec, req)
		} else {
			h.ZeroMaintenanceArtifactHandler(rec, req)
		}
		if rec.Code != http.StatusGone {
			t.Fatalf("expected 410 Gone for expired %s, got %d %s", suffix, rec.Code, rec.Body.String())
		}
	}

	// 2. Finalized (failed) DB operation with residual plan file MUST return 410 Gone and purge stale plan.
	opFailed := model.NodeOperation{
		NodeID: node.ID, OperationType: "upgrade", Status: "failed", Phase: "failed",
		DesiredVersion: "0.1.0", DesiredSHA256: binSHA, StartedAt: &now, FinishedAt: &now,
	}
	if err := h.db.Create(&opFailed).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.saveMaintenancePlan(nodeMaintenancePlan{
		OperationID: opFailed.ID, NodeID: node.ID, Kind: zeroadapter.MaintenanceKindKernelUpdate,
		Action: "upgrade", DesiredVersion: "0.1.0", DesiredSHA256: binSHA,
		RuntimeConfig: []byte(`{"inbounds":[]}`), CreatedAt: now, ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/zero/maintenance/operations/%d/plan?format=env", opFailed.ID), nil)
	req.Header.Set("Authorization", "Bearer "+rawKey)
	req.Header.Set("X-Zero-Source-Id", sourceID)
	rec := httptest.NewRecorder()
	h.ZeroMaintenancePlanHandler(rec, req)
	if rec.Code != http.StatusGone {
		t.Fatalf("expected 410 Gone for failed DB op with residual plan, got %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(h.maintenancePlanPath(opFailed.ID)); !os.IsNotExist(err) {
		t.Fatalf("expected stale plan file to be cleaned up, stat err=%v", err)
	}
}

func TestMaintenanceFirstTerminalReceiptImmutableDuringVerification(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	rawKey := "immutable-receipt-key"
	encKey, err := h.credentialCipher.Encrypt(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	node := model.Node{
		Name: "immutable-receipt-node", Region: "SG", Address: "198.51.100.71", Config: "{}",
		IsEnabled: true, LifecycleStatus: "active", NodeCredential: encKey, NodeCredentialPrefix: "immutable-re",
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	h.invalidateZeroEventCredential(node.ID)
	sourceID := fmt.Sprintf("node-%d", node.ID)

	binSHA := strings.Repeat("a", 64)
	cfgSHA := strings.Repeat("b", 64)
	now := time.Now().UTC()
	op := model.NodeOperation{
		NodeID: node.ID, OperationType: "upgrade", Status: "running", Phase: "maintenance_running",
		DesiredVersion: "0.1.0", DesiredSHA256: binSHA, StartedAt: &now,
	}
	if err := h.db.Create(&op).Error; err != nil {
		t.Fatal(err)
	}
	_ = h.saveMaintenancePlan(nodeMaintenancePlan{
		OperationID: op.ID, NodeID: node.ID, Kind: zeroadapter.MaintenanceKindKernelUpdate,
		Action: "upgrade", DesiredVersion: "0.1.0", DesiredSHA256: binSHA, ConfigSHA256: cfgSHA,
		ActivationStartedAt: now, CreatedAt: now, ExpiresAt: now.Add(time.Hour),
	})

	// 1. Valid succeeded callback -> 202 awaiting_verification (no WSS connected yet).
	req1 := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/zero/maintenance/operations/%d/report", op.ID),
		strings.NewReader(fmt.Sprintf("status=succeeded\ninstalled_version=0.1.0\ninstalled_sha256=%s\napplied_config_sha256=%s\n", binSHA, cfgSHA)))
	req1.Header.Set("Authorization", "Bearer "+rawKey)
	req1.Header.Set("X-Zero-Source-Id", sourceID)
	w1 := httptest.NewRecorder()
	h.ZeroMaintenanceReportHandler(w1, req1)
	if w1.Code != http.StatusAccepted {
		t.Fatalf("expected 202 awaiting_verification for first valid succeeded receipt, got %d %s", w1.Code, w1.Body.String())
	}

	// 2. Subsequent contradictory `failed` report MUST return 409 Conflict and NEVER overwrite succeeded receipt or DB!
	req2 := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/zero/maintenance/operations/%d/report", op.ID),
		strings.NewReader("status=failed\nerror=late bogus failure\n"))
	req2.Header.Set("Authorization", "Bearer "+rawKey)
	req2.Header.Set("X-Zero-Source-Id", sourceID)
	w2 := httptest.NewRecorder()
	h.ZeroMaintenanceReportHandler(w2, req2)
	if w2.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when failed attempts to overwrite awaiting succeeded receipt, got %d %s", w2.Code, w2.Body.String())
	}
	saved, ok := h.loadMaintenanceReceipt(op.ID)
	if !ok || saved.Status != zeroadapter.MaintenanceStatusSucceeded || saved.InstalledSHA256 != binSHA {
		t.Fatalf("original succeeded receipt was corrupted: ok=%t saved=%+v", ok, saved)
	}
	var opAfter model.NodeOperation
	if err := h.db.First(&opAfter, op.ID).Error; err != nil {
		t.Fatal(err)
	}
	if opAfter.Status == "failed" {
		t.Fatalf("operation status must not be overwritten to failed after valid succeeded receipt: %+v", opAfter)
	}
}

func TestMaintenanceRejectsSameCoreInstanceIDReconnect(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	srv := httptest.NewTLSServer(http.HandlerFunc(h.ZeroControlLinkWSHandler))
	defer srv.Close()

	rawKey := "same-core-id-secret-key"
	encKey, err := h.credentialCipher.Encrypt(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	node := model.Node{
		Name: "same-core-id-node", Region: "SG", Address: "198.51.100.72", Config: "{}",
		IsEnabled: true, LifecycleStatus: "active", NodeCredential: encKey, NodeCredentialPrefix: "same-core-id",
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	h.invalidateZeroEventCredential(node.ID)

	sourceID := fmt.Sprintf("node-%d", node.ID)
	wsURL := "wss" + strings.TrimPrefix(srv.URL, "https") + "/api/zero/control/ws"
	binSHA := strings.Repeat("c", 64)
	cfgSHA := strings.Repeat("d", 64)

	activationAt := time.Now().UTC().Add(-2 * time.Second)
	op := model.NodeOperation{
		ID: 77, NodeID: node.ID, OperationType: "upgrade", Status: "running",
		DesiredVersion: "0.1.0", DesiredSHA256: binSHA, StartedAt: &activationAt,
	}
	plan := &nodeMaintenancePlan{
		OperationID: 77, NodeID: node.ID, Action: "upgrade",
		DesiredVersion: "0.1.0", DesiredSHA256: binSHA, ConfigSHA256: cfgSHA,
		PreviousCoreInstanceID: "core-instance-old-1",
		ActivationStartedAt:    activationAt,
	}
	report := nodeMaintenanceReport{
		OperationID: 77, NodeID: node.ID, Status: zeroadapter.MaintenanceStatusSucceeded,
		InstalledVersion: "0.1.0", InstalledSHA256: binSHA, AppliedConfigSHA256: cfgSHA,
	}

	// 1. Old process (`core-instance-old-1`) reconnects AFTER activationAt and lies about version "0.1.0".
	closeOld, _ := startMockZeroWSClient(t, wsURL, rawKey, sourceID, "0.1.0", "core-instance-old-1", true, nil)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if h.controlLinkHub().Get(node.ID) != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := h.tryVerifyLivePostActivationEvidence(t.Context(), node, op, plan, report); err == nil {
		closeOld()
		t.Fatal("expected post-activation verification to REJECT reconnected session with identical core_instance_id")
	}
	closeOld()

	// 2. Genuinely replaced process (`core-instance-new-2`) connects after activationAt -> MUST PASS!
	closeNew, _ := startMockZeroWSClient(t, wsURL, rawKey, sourceID, "0.1.0", "core-instance-new-2", true, nil)
	defer closeNew()
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s := h.controlLinkHub().Get(node.ID); s != nil && s.CoreInstanceID() == "core-instance-new-2" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	probe, err := h.tryVerifyLivePostActivationEvidence(t.Context(), node, op, plan, report)
	if err != nil {
		t.Fatalf("expected verification to succeed for new core_instance_id, got: %v", err)
	}
	if probe.Version != "0.1.0" {
		t.Fatalf("unexpected verified probe: %+v", probe)
	}
}

func TestMaintenanceRollbackFailedClosedLoopAndNoMasking(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	srv := httptest.NewTLSServer(http.HandlerFunc(h.ZeroControlLinkWSHandler))
	defer srv.Close()

	rawKey := "rollback-loop-secret-key"
	encKey, err := h.credentialCipher.Encrypt(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	node := model.Node{
		Name: "rollback-loop-node", Region: "SG", Address: "198.51.100.73", Config: "{}",
		IsEnabled: true, LifecycleStatus: "active", NodeCredential: encKey, NodeCredentialPrefix: "rollback-loo",
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	h.invalidateZeroEventCredential(node.ID)

	now := time.Now().UTC()
	failedOp := model.NodeOperation{
		NodeID: node.ID, OperationType: "upgrade", Status: "failed", Phase: "rollback_failed",
		Error: "rollback did not confirm healthy", StartedAt: &now, FinishedAt: &now,
	}
	if err := h.db.Create(&failedOp).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Create(&model.NodeKernelState{
		NodeID: node.ID, Status: "rollback_failed", Phase: "rollback_failed",
		RecommendedAction: "manual_review", InstalledVersion: "0.0.3",
	}).Error; err != nil {
		t.Fatal(err)
	}

	// Mock Zero whose live `maintenance.status` first reports `rollback_failed`, then `rolled_back` after host repair-confirm.
	var hostState atomic.Value
	hostState.Store("rollback_failed")
	sourceID := fmt.Sprintf("node-%d", node.ID)
	wsURL := "wss" + strings.TrimPrefix(srv.URL, "https") + "/api/zero/control/ws"
	dialer := websocket.Dialer{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	conn, _, err := dialer.Dial(wsURL, http.Header{
		"Authorization":           {"Bearer " + rawKey},
		"X-Zero-Source-Id":        {sourceID},
		"X-Zero-Api-Id":           {"zero.api.v2"},
		"X-Zero-Version":          {"0.0.3"},
		"X-Zero-Core-Instance-Id": {"core-rb-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	go func() {
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req map[string]any
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			id := uint64(req["id"].(float64))
			switch req["type"] {
			case "query":
				q, _ := req["request"].(map[string]any)
				if _, ok := q["health"]; ok {
					_ = conn.WriteJSON(map[string]any{
						"api_id": "zero.api.v2", "version": "0.0.3", "id": id, "ok": true,
						"result": map[string]any{"health": map[string]any{"core_instance_id": "core-rb-1", "engine_build_id": "0.0.3", "healthy": true}},
					})
				} else if _, ok := q["capabilities"]; ok {
					_ = conn.WriteJSON(map[string]any{
						"api_id": "zero.api.v2", "version": "0.0.3", "id": id, "ok": true,
						"result": map[string]any{"capabilities": map[string]any{"api_id": "zero.api.v2", "features": []string{zeroadapter.MaintenanceNotifyCapability}}},
					})
				} else if ms, ok := q["maintenance.status"].(map[string]any); ok {
					_ = conn.WriteJSON(map[string]any{
						"api_id": "zero.api.v2", "version": "0.0.3", "id": id, "ok": true,
						"result": map[string]any{"maintenance.status": map[string]any{
							"operation_id": ms["operation_id"],
							"kind":         "kernel_update",
							"state":        hostState.Load().(string),
						}},
					})
				}
			case "command":
				_ = conn.WriteJSON(map[string]any{
					"api_id": "zero.api.v2", "version": "0.0.3", "id": id, "ok": true,
					"result": map[string]any{"accepted": true},
				})
			}
		}
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if h.controlLinkHub().SupportsMaintenanceNotify(node.ID) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 1. TouchControlLink and NodeDetailHandler MUST NOT mask rollback_failed as healthy!
	if err := h.services.TouchControlLink(t.Context(), node.ID, time.Now().UTC(), "0.0.3"); err != nil {
		t.Fatal(err)
	}
	var ksAfterTouch model.NodeKernelState
	if err := h.db.Where("node_id = ?", node.ID).First(&ksAfterTouch).Error; err != nil {
		t.Fatal(err)
	}
	if ksAfterTouch.Status != "rollback_failed" {
		t.Fatalf("TouchControlLink masked rollback_failed as %q", ksAfterTouch.Status)
	}
	detailReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d", node.ID), nil)
	detailReq.Header.Set("Authorization", "Bearer "+f.token)
	detailW := httptest.NewRecorder()
	h.NodeDetailHandler(detailW, detailReq)
	if !strings.Contains(detailW.Body.String(), `"status":"rollback_failed"`) {
		t.Fatalf("NodeDetailHandler masked rollback_failed: %s", detailW.Body.String())
	}

	// 2. acknowledge-repair MUST fail with 409 Conflict while host Zero still reports rollback_failed!
	ackReq1 := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/kernel/maintenance/acknowledge-repair", node.ID), nil)
	ackReq1.Header.Set("Authorization", "Bearer "+f.token)
	ackW1 := httptest.NewRecorder()
	h.NodeMaintenanceAcknowledgeRepairHandler(ackW1, ackReq1)
	if ackW1.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict while host Zero still reports rollback_failed, got %d %s", ackW1.Code, ackW1.Body.String())
	}

	// 3. Host executes `zboard-zero-manage repair-confirm` -> Zero now reports `rolled_back` -> acknowledge-repair succeeds!
	hostState.Store("rolled_back")
	ackReq2 := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/kernel/maintenance/acknowledge-repair", node.ID), nil)
	ackReq2.Header.Set("Authorization", "Bearer "+f.token)
	ackW2 := httptest.NewRecorder()
	h.NodeMaintenanceAcknowledgeRepairHandler(ackW2, ackReq2)
	if ackW2.Code != http.StatusOK {
		t.Fatalf("expected 200 OK once host unlocked rollback_failed -> rolled_back, got %d %s", ackW2.Code, ackW2.Body.String())
	}
	// Original failed operation audit row MUST remain untouched.
	var origOp model.NodeOperation
	if err := h.db.First(&origOp, failedOp.ID).Error; err != nil || origOp.Phase != "rollback_failed" {
		t.Fatalf("original rollback_failed audit record was altered: %+v err=%v", origOp, err)
	}
}

func TestZeroReleaseManifestMinisignStrictNoDowngrade(t *testing.T) {
	dir := t.TempDir()
	version := "0.0.3-dev.202612161200"
	archiveName := "zero-linux-amd64-musl.tar.gz"
	binPayload := []byte("#!/bin/sh\necho zero-signed-bin\n")
	archiveBytes := buildTestTarGz(t, "zero", binPayload)
	archivePath := filepath.Join(dir, archiveName)
	if err := os.WriteFile(archivePath, archiveBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	// Also write legacy .sha256 to prove verification failure NEVER silently downgrades!
	archiveSum := sha256.Sum256(archiveBytes)
	binSum := sha256.Sum256(binPayload)
	legacyName := fmt.Sprintf("zero-v%s-linux-x86_64-musl.tar.gz", version)
	_ = os.WriteFile(filepath.Join(dir, legacyName), archiveBytes, 0o600)
	_ = os.WriteFile(filepath.Join(dir, legacyName+".sha256"), []byte(fmt.Sprintf("%s  %s\n", hex.EncodeToString(archiveSum[:]), legacyName)), 0o600)

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	manifestJSON, _ := json.MarshalIndent(map[string]any{
		"schema_version": 1,
		"product":        "zero",
		"version":        version,
		"git_commit":     "7dbf6f543fa04cce8e7c5e920b2fba6b75d8f3f1",
		"artifacts": []map[string]any{
			{
				"name":          archiveName,
				"os":            "linux",
				"arch":          "amd64",
				"abi":           "musl",
				"features":      []string{"vless", "connector"},
				"sha256":        hex.EncodeToString(archiveSum[:]),
				"binary_name":   "zero",
				"binary_sha256": hex.EncodeToString(binSum[:]),
			},
		},
	}, "", "  ")
	pubKey, sigBytes := zeroadapter.SignMinisignPrehashed(priv, [8]byte{1, 2, 3, 4, 5, 6, 7, 8}, manifestJSON, "test", "file:release-manifest.json")
	if err := os.WriteFile(filepath.Join(dir, zeroadapter.ReleaseManifestFilename), manifestJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, zeroadapter.ReleaseManifestSignatureFilename), sigBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	probe := kernelProbe{OperatingSystem: "linux", Architecture: "x86_64", Libc: "musl", Systemd: true}

	// 1. Default mode (no trusted pubkey configured): resolves release-manifest.json cleanly
	// without blocking self-hosted/custom builds, enforces both archive & binary SHA-256,
	// and accurately reports ManifestVerified=false.
	unpinnedRel, err := resolveLocalNativeZeroReleaseWithKey(dir, version, probe, "")
	if err != nil {
		t.Fatalf("expected unpinned local manifest resolution to succeed without blocking, got: %v", err)
	}
	if unpinnedRel.ManifestVerified || unpinnedRel.TrustSource != zeroadapter.TrustSourceManifestV1Unverified || unpinnedRel.BinarySHA256 != hex.EncodeToString(binSum[:]) {
		t.Fatalf("unexpected unpinned manifest metadata: %+v", unpinnedRel)
	}

	// 2. Opt-in strict mode (trusted public key configured): verifies Minisign signature and locks digests.
	rel, err := resolveLocalNativeZeroReleaseWithKey(dir, version, probe, pubKey)
	if err != nil {
		t.Fatalf("expected signed local manifest resolution to pass, got: %v", err)
	}
	if !rel.ManifestVerified || rel.TrustSource != zeroadapter.TrustSourceMinisignManifestV1 || rel.BinarySHA256 != hex.EncodeToString(binSum[:]) {
		t.Fatalf("unexpected verified release metadata: %+v", rel)
	}
	gotBin, gotSHA, err := downloadZeroBinary(t.Context(), rel)
	if err != nil || string(gotBin) != string(binPayload) || gotSHA != hex.EncodeToString(binSum[:]) {
		t.Fatalf("downloadZeroBinary failed on verified manifest: sha=%q err=%v", gotSHA, err)
	}

	// 3. When trusted pubkey IS configured, tampered manifest MUST FAIL CLOSED (no silent downgrade!).
	_ = os.WriteFile(filepath.Join(dir, zeroadapter.ReleaseManifestFilename), append(manifestJSON, ' '), 0o600)
	if _, err := resolveLocalNativeZeroReleaseWithKey(dir, version, probe, pubKey); err == nil {
		t.Fatal("expected failure on tampered manifest when trusted pubkey is configured (no silent downgrade)")
	}
}
