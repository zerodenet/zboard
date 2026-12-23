package handler

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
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
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func setupTestNativeArtifact(t *testing.T, h *handlers, version string, payload []byte) string {
	t.Helper()
	dir := t.TempDir()
	h.zeroArtifactDir = dir
	h.zeroNativeAccess = true
	h.zeroLocalVersion = version
	if err := os.MkdirAll(filepath.Join(dir, "kernel-uploads"), 0o700); err != nil {
		t.Fatal(err)
	}
	archiveName := fmt.Sprintf("zero-v%s-linux-x86_64-musl.tar.gz", version)
	archiveBytes := buildTestTarGz(t, "zero", payload)
	archivePath := filepath.Join(dir, archiveName)
	if err := os.WriteFile(archivePath, archiveBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archiveBytes)
	checksumLine := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), archiveName)
	if err := os.WriteFile(archivePath+".sha256", []byte(checksumLine), 0o600); err != nil {
		t.Fatal(err)
	}
	binSum := sha256.Sum256(payload)
	return hex.EncodeToString(binSum[:])
}

func startMockZeroWSClient(t *testing.T, wsURL, bearerKey, sourceID, version, coreInstanceID string, maintEnabled bool, notifiedOpCh chan string, digest ...string) (func(), *atomic.Value) {
	t.Helper()
	var sha string
	if len(digest) > 0 {
		sha = digest[0]
	}
	verVal := &atomic.Value{}
	verVal.Store(version)
	headers := http.Header{
		"Authorization":           {"Bearer " + bearerKey},
		"X-Zero-Source-Id":        {sourceID},
		"X-Zero-Api-Id":           {"zero.api.v2"},
		"X-Zero-Version":          {version},
		"X-Zero-Core-Instance-Id": {coreInstanceID},
	}
	dialer := *websocket.DefaultDialer
	if strings.HasPrefix(wsURL, "wss://") {
		dialer.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	conn, _, err := dialer.Dial(wsURL, headers)
	if err != nil {
		t.Fatalf("dial control ws failed: %v", err)
	}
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
			curVer := verVal.Load().(string)
			switch req["type"] {
			case "query":
				q, _ := req["request"].(map[string]any)
				if _, ok := q["health"]; ok {
					_ = conn.WriteJSON(map[string]any{
						"api_id":  "zero.api.v2",
						"version": curVer,
						"id":      id,
						"ok":      true,
						"result": map[string]any{
							"health": map[string]any{
								"core_instance_id": coreInstanceID,
								"engine_build_id":  curVer,
								"binary_sha256":    sha,
								"healthy":          true,
							},
						},
					})
				} else if _, ok := q["capabilities"]; ok {
					features := []string{"control.connect.v1"}
					if maintEnabled {
						features = append(features, zeroadapter.MaintenanceNotifyCapability)
					}
					_ = conn.WriteJSON(map[string]any{
						"api_id":  "zero.api.v2",
						"version": curVer,
						"id":      id,
						"ok":      true,
						"result": map[string]any{
							"capabilities": map[string]any{
								"api_id":   "zero.api.v2",
								"features": features,
							},
						},
					})
				} else if qParams, ok := q[zeroadapter.MaintenanceStatusMethod].(map[string]any); ok {
					opID, _ := qParams["operation_id"].(string)
					_ = conn.WriteJSON(map[string]any{
						"api_id":  "zero.api.v2",
						"version": curVer,
						"id":      id,
						"ok":      false,
						"error": map[string]any{
							"code":    zeroadapter.MaintenanceErrNotFound,
							"message": "not found " + opID,
						},
					})
				}
			case "command":
				method, _ := req["method"].(string)
				switch method {
				case "config.validate":
					_ = conn.WriteJSON(map[string]any{
						"api_id": "zero.api.v2", "version": curVer, "id": id, "ok": true, "result": map[string]any{"valid": true},
					})
				case "config.apply":
					_ = conn.WriteJSON(map[string]any{
						"api_id": "zero.api.v2", "version": curVer, "id": id, "ok": true,
						"result": map[string]any{"accepted": true, "result": map[string]any{"applied": true}},
					})
				case zeroadapter.MaintenanceNotifyMethod:
					params, _ := req["params"].(map[string]any)
					opID, _ := params["operation_id"].(string)
					kind, _ := params["kind"].(string)
					_ = conn.WriteJSON(map[string]any{
						"api_id": "zero.api.v2", "version": curVer, "id": id, "ok": true,
						"result": map[string]any{
							"accepted": true,
							"result": map[string]any{
								"operation_id": opID,
								"kind":         kind,
								"state":        "accepted",
								"duplicate":    false,
							},
						},
					})
					if notifiedOpCh != nil {
						select {
						case notifiedOpCh <- opID:
						default:
						}
					}
				}
			}
		}
	}()
	return func() { _ = conn.Close() }, verVal
}

func TestBootstrapTokenScriptRedeemArtifactAndSelfRegistration(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token

	fakeBinary := []byte("#!/bin/sh\necho fake-zero-0.0.4\n")
	expectedBinSHA := setupTestNativeArtifact(t, h, "0.0.4", fakeBinary)

	node := model.Node{
		Name:            "bootstrap-edge-01",
		Region:          "JP",
		Address:         "198.51.100.41",
		Config:          "{}",
		IsEnabled:       true,
		LifecycleStatus: "active",
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}

	// 0. Missing or non-HTTPS remote site_url MUST be rejected (never fall back to Host header).
	if err := h.db.Save(&model.Installation{ID: 1, SiteName: "Insecure Panel", SiteURL: "http://panel.example.test"}).Error; err != nil {
		t.Fatal(err)
	}
	badURLReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/bootstrap-token", node.ID),
		bytes.NewBufferString(`{"ttl_minutes":30,"version":"0.0.4"}`))
	badURLReq.Host = "evil.attacker.test"
	badURLReq.Header.Set("Authorization", "Bearer "+token)
	badURLRec := httptest.NewRecorder()
	h.NodeBootstrapTokenHandler(badURLRec, badURLReq)
	if badURLRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when site_url is non-HTTPS remote host, got %d %s", badURLRec.Code, badURLRec.Body.String())
	}

	// Configure trusted HTTPS panel URL.
	if err := h.db.Save(&model.Installation{ID: 1, SiteName: "Test Panel", SiteURL: "https://panel.example.test"}).Error; err != nil {
		t.Fatal(err)
	}

	// Multi-use bootstrap tokens (>1) MUST be rejected.
	multiReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/bootstrap-token", node.ID),
		bytes.NewBufferString(`{"ttl_minutes":30,"max_uses":3,"version":"0.0.4"}`))
	multiReq.Header.Set("Authorization", "Bearer "+token)
	multiRec := httptest.NewRecorder()
	h.NodeBootstrapTokenHandler(multiRec, multiReq)
	if multiRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for multi-use bootstrap token, got %d %s", multiRec.Code, multiRec.Body.String())
	}

	// 1. Issue a single-use bootstrap token with BBR enabled.
	issueReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/bootstrap-token", node.ID),
		bytes.NewBufferString(`{"ttl_minutes":30,"max_uses":1,"version":"0.0.4","enable_bbr":true,"control_link":true,"announce_health_on_connect":true}`))
	issueReq.Header.Set("Authorization", "Bearer "+token)
	issueRec := httptest.NewRecorder()
	h.NodeBootstrapTokenHandler(issueRec, issueReq)
	if issueRec.Code != http.StatusOK {
		t.Fatalf("issue bootstrap token failed: %d %s", issueRec.Code, issueRec.Body.String())
	}
	var issueEnv struct {
		Data bootstrapTokenView `json:"data"`
	}
	if err := json.Unmarshal(issueRec.Body.Bytes(), &issueEnv); err != nil {
		t.Fatal(err)
	}
	rawToken := issueEnv.Data.Token
	if !issueEnv.Data.Active || !strings.HasPrefix(rawToken, "zbt_") || strings.Contains(issueEnv.Data.ScriptURL, rawToken) || !strings.Contains(issueEnv.Data.InstallCommand, "Authorization: Bearer ") {
		t.Fatalf("unexpected bootstrap token view (token must be in header, not URL): %+v", issueEnv.Data)
	}

	// 2. Passing token in URL query string MUST be rejected; Authorization: Bearer succeeds without consuming.
	queryLeakReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/zero/bootstrap/script?node_id=%d&token=%s", node.ID, rawToken), nil)
	queryLeakRec := httptest.NewRecorder()
	h.ZeroBootstrapScriptHandler(queryLeakRec, queryLeakReq)
	if queryLeakRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when bootstrap token passed in query string, got %d", queryLeakRec.Code)
	}
	for i := 0; i < 2; i++ {
		scriptReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/zero/bootstrap/script?node_id=%d", node.ID), nil)
		scriptReq.Header.Set("Authorization", "Bearer "+rawToken)
		scriptRec := httptest.NewRecorder()
		h.ZeroBootstrapScriptHandler(scriptRec, scriptReq)
		if scriptRec.Code != http.StatusOK {
			t.Fatalf("fetch bootstrap script #%d failed: %d %s", i, scriptRec.Code, scriptRec.Body.String())
		}
		scriptBody := scriptRec.Body.String()
		eofMarker := "__ZBOARD_ZERO_MANAGE_EOF__\n"
		lastEOF := strings.LastIndex(scriptBody, eofMarker)
		wrapperTail := ""
		if lastEOF >= 0 {
			wrapperTail = scriptBody[lastEOF+len(eofMarker):]
		}
		if !strings.Contains(scriptBody, "#!/bin/sh") || lastEOF < 0 || !strings.Contains(wrapperTail, "--enable-bbr") || !strings.Contains(scriptBody, "export ZBOARD_BOOTSTRAP_TOKEN") || strings.Contains(wrapperTail, "--bootstrap-token") {
			t.Fatalf("unexpected bootstrap script body (token must pass via env, not CLI flag)")
		}
	}

	// 3. Redeem token in ?format=env mode.
	redeemReq := httptest.NewRequest(http.MethodPost, "/api/zero/bootstrap/redeem?format=env",
		strings.NewReader(fmt.Sprintf("node_id=%d\nplatform_os=debian 12\narchitecture=x86_64\nlibc=glibc 2.36\nsystemd=1\n", node.ID)))
	redeemReq.Header.Set("Authorization", "Bearer "+rawToken)
	redeemRec := httptest.NewRecorder()
	h.ZeroBootstrapRedeemHandler(redeemRec, redeemReq)
	if redeemRec.Code != http.StatusOK {
		t.Fatalf("redeem bootstrap token failed: %d %s", redeemRec.Code, redeemRec.Body.String())
	}
	kv := parseEnvKVForTest(redeemRec.Body.String())
	if kv["OPERATION_ID"] == "" || kv["CONNECTOR_KEY"] == "" || kv["ARTIFACT_SHA256"] != expectedBinSHA || kv["ENABLE_BBR"] != "1" {
		t.Fatalf("unexpected redeem bundle: %+v", kv)
	}

	// 4. Second redeem must fail (single-use enforced).
	redeemAgain := httptest.NewRequest(http.MethodPost, "/api/zero/bootstrap/redeem?format=env",
		strings.NewReader(fmt.Sprintf("node_id=%d\narchitecture=x86_64\nsystemd=1\n", node.ID)))
	redeemAgain.Header.Set("Authorization", "Bearer "+rawToken)
	redeemAgainRec := httptest.NewRecorder()
	h.ZeroBootstrapRedeemHandler(redeemAgainRec, redeemAgain)
	if redeemAgainRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on reused single-use bootstrap token, got %d", redeemAgainRec.Code)
	}

	// 5. Download cached artifact using the newly issued Connector credential.
	artReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/zero/maintenance/operations/%s/artifact", kv["OPERATION_ID"]), nil)
	artReq.Header.Set("Authorization", "Bearer "+kv["CONNECTOR_KEY"])
	artReq.Header.Set("X-Zero-Source-Id", kv["SOURCE_ID"])
	artRec := httptest.NewRecorder()
	h.ZeroMaintenanceArtifactHandler(artRec, artReq)
	if artRec.Code != http.StatusOK || !bytes.Equal(artRec.Body.Bytes(), fakeBinary) {
		t.Fatalf("artifact download failed: status=%d len=%d", artRec.Code, artRec.Body.Len())
	}

	// 6a. CRITICAL REGRESSION (Issue #1): Bare `status=succeeded` without actual
	// version/SHA/config digest or live control link MUST be rejected (422) and
	// NEVER mark NodeKernelState healthy or NodeOperation succeeded!
	bareReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/zero/maintenance/operations/%s/report", kv["OPERATION_ID"]),
		strings.NewReader("status=succeeded\n"))
	bareReq.Header.Set("Authorization", "Bearer "+kv["CONNECTOR_KEY"])
	bareReq.Header.Set("X-Zero-Source-Id", kv["SOURCE_ID"])
	bareRec := httptest.NewRecorder()
	h.ZeroMaintenanceReportHandler(bareRec, bareReq)
	if bareRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for bare status=succeeded without actual evidence, got %d %s", bareRec.Code, bareRec.Body.String())
	}
	var ksAfterBare model.NodeKernelState
	if err := h.db.Where("node_id = ?", node.ID).First(&ksAfterBare).Error; err != nil {
		t.Fatal(err)
	}
	if ksAfterBare.Status == "healthy" || ksAfterBare.ControlStatus == "healthy" {
		t.Fatalf("bare status=succeeded falsely marked kernel healthy: %+v", ksAfterBare)
	}

	// 6b. Complete evidence callback STILL without a live post-activation control
	// link MUST return 202 awaiting_verification — NEVER healthy/succeeded yet!
	reportReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/zero/maintenance/operations/%s/report", kv["OPERATION_ID"]),
		strings.NewReader(fmt.Sprintf("status=succeeded\nmessage=installed cleanly\nplatform_os=debian 12\narchitecture=x86_64\nlibc=glibc 2.36\ninstalled_version=0.0.4\ninstalled_sha256=%s\napplied_config_sha256=%s\n", expectedBinSHA, kv["CONFIG_SHA256"])))
	reportReq.Header.Set("Authorization", "Bearer "+kv["CONNECTOR_KEY"])
	reportReq.Header.Set("X-Zero-Source-Id", kv["SOURCE_ID"])
	reportRec := httptest.NewRecorder()
	h.ZeroMaintenanceReportHandler(reportRec, reportReq)
	if reportRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 awaiting_verification before new Zero connects, got %d %s", reportRec.Code, reportRec.Body.String())
	}
	var ksAwaiting model.NodeKernelState
	if err := h.db.Where("node_id = ?", node.ID).First(&ksAwaiting).Error; err != nil {
		t.Fatal(err)
	}
	if ksAwaiting.Status == "healthy" {
		t.Fatalf("HTTP callback alone falsely marked kernel healthy before live control link connected: %+v", ksAwaiting)
	}

	// 6c. Now connect a real fresh post-activation Zero WSS control link reporting
	// healthy v0.0.4 -> ZBoard verifies live evidence and finalizes succeeded!
	wsSrv := httptest.NewServer(http.HandlerFunc(h.ZeroControlLinkWSHandler))
	defer wsSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http") + "/api/zero/control/ws"
	closeWS, _ := startMockZeroWSClient(t, wsURL, kv["CONNECTOR_KEY"], kv["SOURCE_ID"], "0.0.4", "core-boot-004", true, nil, expectedBinSHA)
	defer closeWS()

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		var ks model.NodeKernelState
		if h.db.Where("node_id = ?", node.ID).First(&ks).Error == nil && ks.Status == "healthy" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	var persistedNode model.Node
	if err := h.db.First(&persistedNode, node.ID).Error; err != nil {
		t.Fatal(err)
	}
	if persistedNode.Version != "0.0.4" || persistedNode.SSHVerifiedAt != nil {
		t.Fatalf("expected version=0.0.4 and ssh_verified_at=nil, got ver=%q ssh=%v", persistedNode.Version, persistedNode.SSHVerifiedAt)
	}
	var ks model.NodeKernelState
	if err := h.db.Where("node_id = ?", node.ID).First(&ks).Error; err != nil {
		t.Fatal(err)
	}
	if ks.Status != "healthy" || ks.InstalledVersion != "0.0.4" || ks.InstalledSHA256 != expectedBinSHA || ks.ActiveOperationID != nil {
		t.Fatalf("unexpected kernel state after verified bootstrap: %+v", ks)
	}

	// 7. Conflicting late terminal report (`status=failed` after `succeeded`) MUST return 409 Conflict.
	conflictReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/zero/maintenance/operations/%s/report", kv["OPERATION_ID"]),
		strings.NewReader("status=failed\nerror=late noise\n"))
	conflictReq.Header.Set("Authorization", "Bearer "+kv["CONNECTOR_KEY"])
	conflictReq.Header.Set("X-Zero-Source-Id", kv["SOURCE_ID"])
	conflictRec := httptest.NewRecorder()
	h.ZeroMaintenanceReportHandler(conflictRec, conflictReq)
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for conflicting terminal status, got %d %s", conflictRec.Code, conflictRec.Body.String())
	}
}

func TestReverseControlLinkKernelUpgradeRollbackAndIsolation(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token

	if err := h.db.Save(&model.Installation{ID: 1, SiteName: "Test Panel", SiteURL: "https://panel.example.test"}).Error; err != nil {
		t.Fatal(err)
	}
	fakeBinaryV2 := []byte("#!/bin/sh\necho fake-zero-0.1.0\n")
	expectedBinSHA := setupTestNativeArtifact(t, h, "0.1.0", fakeBinaryV2)

	rawKey := "zero-reverse-maint-secret-key"
	encryptedKey, err := h.credentialCipher.Encrypt(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	// Node has NO SSH configured at all!
	node := model.Node{
		Name:                 "reverse-upgrade-node",
		Region:               "SG",
		Address:              "198.51.100.55",
		Config:               "{}",
		IsEnabled:            true,
		LifecycleStatus:      "active",
		Version:              "0.0.3",
		NodeCredential:       encryptedKey,
		NodeCredentialPrefix: "zero-rev-key",
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	otherKey := "other-node-secret-key"
	otherEnc, _ := h.credentialCipher.Encrypt(otherKey)
	otherNode := model.Node{
		Name:                 "other-node",
		Region:               "US",
		Address:              "198.51.100.56",
		Config:               "{}",
		IsEnabled:            true,
		LifecycleStatus:      "active",
		NodeCredential:       otherEnc,
		NodeCredentialPrefix: "other-key-pr",
	}
	if err := h.db.Create(&otherNode).Error; err != nil {
		t.Fatal(err)
	}
	h.invalidateZeroEventCredential(node.ID)
	h.invalidateZeroEventCredential(otherNode.ID)

	server := httptest.NewServer(http.HandlerFunc(h.ZeroControlLinkWSHandler))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/zero/control/ws"
	sourceID := fmt.Sprintf("node-%d", node.ID)

	notifiedOpCh := make(chan string, 4)
	closeV1, _ := startMockZeroWSClient(t, wsURL, rawKey, sourceID, "0.0.3", "core-maint-0.0.3", true, notifiedOpCh)
	defer closeV1()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if h.controlLinkHub().SupportsMaintenanceNotify(node.ID) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !h.controlLinkHub().SupportsMaintenanceNotify(node.ID) {
		t.Fatal("expected control link hub to detect maintenance.notify.v1 capability")
	}

	// Issue #4 regression check: routine reverse config.apply MUST succeed AND NEVER stamp ssh_verified_at!
	if _, _, err := h.publishNodeConfigWithOwnerLocked(t.Context(), node.ID, 0, 1, 0, false, time.Now()); err != nil {
		t.Fatalf("remote config.apply failed: %v", err)
	}
	var afterPubNode model.Node
	if err := h.db.First(&afterPubNode, node.ID).Error; err != nil {
		t.Fatal(err)
	}
	if afterPubNode.SSHVerifiedAt != nil {
		t.Fatalf("reverse control-link config publish falsely set ssh_verified_at=%v", afterPubNode.SSHVerifiedAt)
	}

	// 1. Execute reverse control-link upgrade in background and drive node-side maintenance loop.
	errCh := make(chan error, 1)
	go func() {
		errCh <- h.reconcileBatchNode(t.Context(), network.BatchResourceAction{
			NodeID:        node.ID,
			ActorID:       1,
			KernelVersion: "0.1.0",
		})
	}()

	var opIDStr string
	select {
	case opIDStr = <-notifiedOpCh:
	case err := <-errCh:
		t.Fatalf("reconcileBatchNode returned before maintenance.notify: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for maintenance.notify dispatch")
	}

	// Verify cross-node isolation: otherNode MUST get 403 on node's plan.
	crossReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/zero/maintenance/operations/%s/plan?format=env", opIDStr), nil)
	crossReq.Header.Set("Authorization", "Bearer "+otherKey)
	crossReq.Header.Set("X-Zero-Source-Id", fmt.Sprintf("node-%d", otherNode.ID))
	crossW := httptest.NewRecorder()
	h.ZeroMaintenancePlanHandler(crossW, crossReq)
	if crossW.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-node maintenance plan read, got %d", crossW.Code)
	}

	// Target node pulls its own plan cleanly.
	planReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/zero/maintenance/operations/%s/plan?format=env", opIDStr), nil)
	planReq.Header.Set("Authorization", "Bearer "+rawKey)
	planReq.Header.Set("X-Zero-Source-Id", sourceID)
	planW := httptest.NewRecorder()
	h.ZeroMaintenancePlanHandler(planW, planReq)
	if planW.Code != http.StatusOK {
		t.Fatalf("plan fetch failed: %d %s", planW.Code, planW.Body.String())
	}
	planKV := parseEnvKVForTest(planW.Body.String())
	if planKV["ACTION"] != "upgrade" || planKV["DESIRED_VERSION"] != "0.1.0" || planKV["DESIRED_SHA256"] != expectedBinSHA {
		t.Fatalf("unexpected maintenance plan: %+v", planKV)
	}

	// Wait until the server has actually processed the mock client's
	// maintenance.notify ACK (phase -> maintenance_accepted) before tearing
	// down the v0.0.3 WS socket; otherwise an instant closeV1() can race ahead
	// of the server's read loop under CI load and drop the in-flight ACK frame.
	ackDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(ackDeadline) {
		var op model.NodeOperation
		if err := h.db.Where("node_id = ?", node.ID).Order("id desc").First(&op).Error; err == nil && op.Phase == "maintenance_accepted" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Simulate node stopping v0.0.3, starting new v0.1.0 instance (`core-maint-0.1.0`),
	// reconnecting reverse WSS, and posting verified succeeded receipt.
	closeV1()
	closeV2, _ := startMockZeroWSClient(t, wsURL, rawKey, sourceID, "0.1.0", "core-maint-0.1.0", true, nil, expectedBinSHA)
	defer closeV2()

	repReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/zero/maintenance/operations/%s/report", opIDStr),
		strings.NewReader(fmt.Sprintf("status=succeeded\nmessage=Zero 0.1.0 activated\ninstalled_version=0.1.0\ninstalled_sha256=%s\napplied_config_sha256=%s\n", expectedBinSHA, planKV["CONFIG_SHA256"])))
	repReq.Header.Set("Authorization", "Bearer "+rawKey)
	repReq.Header.Set("X-Zero-Source-Id", sourceID)
	repW := httptest.NewRecorder()
	h.ZeroMaintenanceReportHandler(repW, repReq)
	if repW.Code != http.StatusOK {
		t.Fatalf("report succeeded failed: %d %s", repW.Code, repW.Body.String())
	}

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("reconcileBatchNode via control link failed: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for reconcileBatchNode completion")
	}

	var updatedNode model.Node
	if err := h.db.First(&updatedNode, node.ID).Error; err != nil {
		t.Fatal(err)
	}
	if updatedNode.Version != "0.1.0" || updatedNode.SSHVerifiedAt != nil {
		t.Fatalf("expected upgraded version 0.1.0 without SSH verification, got ver=%q ssh=%v", updatedNode.Version, updatedNode.SSHVerifiedAt)
	}

	// Wait for v2 session to cache maintenance.notify.v1 capability.
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if h.controlLinkHub().SupportsMaintenanceNotify(node.ID) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 2. Verify POST /api/v1/nodes/:id/kernel/reconcile accepts (202) with ZERO SSH!
	recReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/kernel/reconcile", node.ID), bytes.NewBufferString(`{"version":"0.1.0"}`))
	recReq.Header.Set("Authorization", "Bearer "+token)
	recW := httptest.NewRecorder()
	h.NodeKernelReconcileAsyncHandler(recW, recReq)
	if recW.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for SSH-free control-link reconcile, got %d %s", recW.Code, recW.Body.String())
	}

	// 3. Verify POST /api/v1/nodes/:id/kernel/rollback works without SSH!
	rbReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/kernel/rollback", node.ID), bytes.NewBufferString(`{}`))
	rbReq.Header.Set("Authorization", "Bearer "+token)
	rbW := httptest.NewRecorder()
	h.NodeKernelRollbackAsyncHandler(rbW, rbReq)
	if rbW.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for SSH-free rollback, got %d %s", rbW.Code, rbW.Body.String())
	}

	// 4. Verify stalled in-flight op past lease window transitions to `unknown`
	// (NEVER falsely `failed`), retains active lock, and blocks new operations (409)!
	expiredAt := time.Now().UTC().Add(-20 * time.Minute)
	orphanOp := model.NodeOperation{
		NodeID:         node.ID,
		OperationType:  "upgrade",
		Status:         "running",
		Phase:          "maintenance_accepted",
		RequestedBy:    1,
		DesiredVersion: "0.2.0",
		StartedAt:      &expiredAt,
		UpdatedAt:      expiredAt,
	}
	if err := h.db.Create(&orphanOp).Error; err != nil {
		t.Fatal(err)
	}
	_ = h.db.Model(&model.NodeOperation{}).Where("id = ?", orphanOp.ID).Updates(map[string]any{
		"started_at": expiredAt, "created_at": expiredAt, "updated_at": expiredAt,
	}).Error
	_ = h.db.Model(&model.NodeKernelState{}).Where("node_id = ?", node.ID).Updates(map[string]any{
		"status": "reconciling", "phase": "maintenance_accepted", "active_operation_id": orphanOp.ID,
	}).Error

	if err := h.recoverPendingNodeMaintenance(t.Context()); err != nil {
		t.Fatalf("recoverPendingNodeMaintenance failed: %v", err)
	}
	var recoveredOp model.NodeOperation
	if err := h.db.First(&recoveredOp, orphanOp.ID).Error; err != nil {
		t.Fatal(err)
	}
	if recoveredOp.Status != "unknown" || recoveredOp.Phase != "outcome_unknown" {
		t.Fatalf("expected stalled maintenance op to transition to unknown/outcome_unknown, got %+v", recoveredOp)
	}

	// New upgrade attempt while `unknown` is unresolved MUST return 409 Conflict.
	blockedReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/kernel/reconcile", node.ID), bytes.NewBufferString(`{"version":"0.2.0"}`))
	blockedReq.Header.Set("Authorization", "Bearer "+token)
	blockedW := httptest.NewRecorder()
	h.NodeKernelReconcileAsyncHandler(blockedW, blockedReq)
	if blockedW.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict while prior op is unknown, got %d %s", blockedW.Code, blockedW.Body.String())
	}

	// 5. Verify `rollback_failed` blocks new ops until explicit `acknowledge-repair` verifies live health!
	if err := h.finalizeMaintenanceOperation(t.Context(), recoveredOp, nodeMaintenanceReport{
		OperationID: recoveredOp.ID,
		NodeID:      node.ID,
		Status:      zeroadapter.MaintenanceStatusRollbackFailed,
		Error:       "simulated rollback failure",
		ReportedAt:  time.Now().UTC(),
	}, nil); err != nil {
		t.Fatal(err)
	}
	blockedRF := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/kernel/reconcile", node.ID), bytes.NewBufferString(`{"version":"0.2.0"}`))
	blockedRF.Header.Set("Authorization", "Bearer "+token)
	blockedRFW := httptest.NewRecorder()
	h.NodeKernelReconcileAsyncHandler(blockedRFW, blockedRF)
	if blockedRFW.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict while node is in rollback_failed, got %d %s", blockedRFW.Code, blockedRFW.Body.String())
	}

	ackReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/kernel/maintenance/acknowledge-repair", node.ID), nil)
	ackReq.Header.Set("Authorization", "Bearer "+token)
	ackW := httptest.NewRecorder()
	h.NodeMaintenanceAcknowledgeRepairHandler(ackW, ackReq)
	if ackW.Code != http.StatusConflict {
		t.Fatalf("expected 409 when host receipt is missing, got %d %s", ackW.Code, ackW.Body.String())
	}
	var stillLocked model.NodeKernelState
	if err := h.db.Where("node_id = ?", node.ID).First(&stillLocked).Error; err != nil {
		t.Fatal(err)
	}
	if stillLocked.Status != "rollback_failed" {
		t.Fatalf("expected repair lock to survive missing evidence, got %+v", stillLocked)
	}
}

// TestControlLinkCapabilityRefreshAfterDelayedBindingWrite verifies that when
// Zero connects on first install BEFORE `binding.json` is written last (so its
// initial `capabilities` omits `maintenance.notify.v1`), ZBoard immediately
// discovers `maintenance.notify.v1` on the same live WSS session once
// `binding.json` exists — without requiring a reconnect.
func TestControlLinkCapabilityRefreshAfterDelayedBindingWrite(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	srv := httptest.NewTLSServer(http.HandlerFunc(h.ZeroControlLinkWSHandler))
	defer srv.Close()

	rawKey := "zero-delayed-binding-secret-key"
	encryptedKey, err := h.credentialCipher.Encrypt(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	node := model.Node{
		Name:                 "delayed-binding-node",
		Region:               "SG",
		Address:              "203.0.113.88",
		Config:               "{}",
		IsEnabled:            true,
		LifecycleStatus:      "active",
		NodeCredential:       encryptedKey,
		NodeCredentialPrefix: "zero-del-key",
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	h.invalidateZeroEventCredential(node.ID)
	sourceID := fmt.Sprintf("node-%d", node.ID)
	wsURL := "wss" + strings.TrimPrefix(srv.URL, "https") + "/api/zero/control/ws"

	var bindingReady atomic.Bool
	dialer := websocket.Dialer{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	conn, _, err := dialer.Dial(wsURL, http.Header{
		"Authorization":           {"Bearer " + rawKey},
		"X-Zero-Source-Id":        {sourceID},
		"X-Zero-Api-Id":           {"zero.api.v2"},
		"X-Zero-Version":          {"0.0.3"},
		"X-Zero-Core-Instance-Id": {"core-delayed-1"},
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
			if req["type"] == "query" {
				q, _ := req["request"].(map[string]any)
				if _, ok := q["capabilities"]; ok {
					features := []string{"control.api.v2"}
					if bindingReady.Load() {
						features = append(features, zeroadapter.MaintenanceNotifyCapability)
					}
					_ = conn.WriteJSON(map[string]any{
						"api_id":  "zero.api.v2",
						"version": "0.0.3",
						"id":      id,
						"ok":      true,
						"result": map[string]any{
							"capabilities": map[string]any{
								"api_id":   "zero.api.v2",
								"features": features,
							},
						},
					})
				}
			}
		}
	}()

	// Wait until session is registered and initial capabilities probe finishes (without binding.json).
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st := h.controlLinkHub().Status(node.ID); st.Online && len(st.Features) > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if h.controlLinkHub().SupportsMaintenanceNotify(node.ID) {
		t.Fatal("expected maintenance.notify.v1 to be false before binding.json is written")
	}

	// Now simulate installer writing binding.json last!
	bindingReady.Store(true)
	if !h.controlLinkHub().SupportsMaintenanceNotifyFresh(t.Context(), node.ID) {
		t.Fatal("expected SupportsMaintenanceNotifyFresh to discover maintenance.notify.v1 on the same live WSS session")
	}
	if !h.controlLinkHub().SupportsMaintenanceNotify(node.ID) {
		t.Fatal("expected refreshed capability to remain cached on session")
	}
}

func buildTestTarGz(t *testing.T, name string, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name: name,
		Mode: 0o755,
		Size: int64(len(payload)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func parseEnvKVForTest(body string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if idx := strings.IndexByte(line, '='); idx > 0 {
			out[line[:idx]] = line[idx+1:]
		}
	}
	return out
}
