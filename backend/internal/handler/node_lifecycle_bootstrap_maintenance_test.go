package handler

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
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
	// Wrap payload inside a valid tar.gz named zero-v<version>-linux-x86_64-musl.tar.gz
	// OR seed directly as local managed artifact. Let's build a real .tar.gz!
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

func TestBootstrapTokenScriptRedeemArtifactAndSelfRegistration(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token

	if err := h.db.Save(&model.Installation{ID: 1, SiteName: "Test Panel", SiteURL: "https://panel.example.test"}).Error; err != nil {
		t.Fatal(err)
	}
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
	if !issueEnv.Data.Active || !strings.HasPrefix(rawToken, "zbt_") || !strings.Contains(issueEnv.Data.InstallCommand, "curl -fsSL") {
		t.Fatalf("unexpected bootstrap token view: %+v", issueEnv.Data)
	}

	// 2. Fetching the script must validate token without consuming it.
	for i := 0; i < 2; i++ {
		scriptReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/zero/bootstrap/script?node_id=%d&token=%s", node.ID, rawToken), nil)
		scriptRec := httptest.NewRecorder()
		h.ZeroBootstrapScriptHandler(scriptRec, scriptReq)
		if scriptRec.Code != http.StatusOK {
			t.Fatalf("fetch bootstrap script #%d failed: %d %s", i, scriptRec.Code, scriptRec.Body.String())
		}
		scriptBody := scriptRec.Body.String()
		if !strings.Contains(scriptBody, "#!/bin/sh") || !strings.Contains(scriptBody, "--enable-bbr") || !strings.Contains(scriptBody, "cmd_maintain()") {
			t.Fatalf("unexpected bootstrap script body")
		}
	}

	// 3. Redeem token in ?format=env mode (like zero-node-manage.sh on minimal Linux).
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

	// 6. Report terminal succeeded callback from VPS installer.
	reportReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/zero/maintenance/operations/%s/report", kv["OPERATION_ID"]),
		strings.NewReader(fmt.Sprintf("status=succeeded\nmessage=installed cleanly\nplatform_os=debian 12\narchitecture=x86_64\nlibc=glibc 2.36\ninstalled_version=0.0.4\ninstalled_sha256=%s\napplied_config_sha256=%s\n", expectedBinSHA, kv["CONFIG_SHA256"])))
	reportReq.Header.Set("Authorization", "Bearer "+kv["CONNECTOR_KEY"])
	reportReq.Header.Set("X-Zero-Source-Id", kv["SOURCE_ID"])
	reportRec := httptest.NewRecorder()
	h.ZeroMaintenanceReportHandler(reportRec, reportReq)
	if reportRec.Code != http.StatusOK {
		t.Fatalf("report succeeded failed: %d %s", reportRec.Code, reportRec.Body.String())
	}

	// Verify NodeKernelState became healthy with platform metadata, while ssh_verified_at stays NULL!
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
		t.Fatalf("unexpected kernel state after bootstrap: %+v", ks)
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
	// Create an unrelated node to verify strict cross-node privilege isolation.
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

	headers := http.Header{
		"Authorization":    {"Bearer " + rawKey},
		"X-Zero-Source-Id": {fmt.Sprintf("node-%d", node.ID)},
		"X-Zero-Api-Id":    {"zero.api.v2"},
		"X-Zero-Version":   {"0.0.3"},
	}
	kernelConn, _, err := websocket.DefaultDialer.Dial(wsURL, headers)
	if err != nil {
		t.Fatalf("dial control link: %v", err)
	}
	defer kernelConn.Close()

	var currentVersion atomic.Value
	currentVersion.Store("0.0.3")
	notifiedOpCh := make(chan string, 4)

	go func() {
		for {
			_, raw, err := kernelConn.ReadMessage()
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
					ver := currentVersion.Load().(string)
					_ = kernelConn.WriteJSON(map[string]any{
						"api_id":  "zero.api.v2",
						"version": ver,
						"id":      id,
						"ok":      true,
						"result": map[string]any{
							"health": map[string]any{
								"core_instance_id": "core-maint-" + ver,
								"engine_build_id":  ver,
								"healthy":          true,
							},
						},
					})
				} else if _, ok := q["capabilities"]; ok {
					_ = kernelConn.WriteJSON(map[string]any{
						"api_id":  "zero.api.v2",
						"version": currentVersion.Load().(string),
						"id":      id,
						"ok":      true,
						"result": map[string]any{
							"capabilities": map[string]any{
								"api_id":   "zero.api.v2",
								"features": []string{"control.connect.v1", zeroadapter.MaintenanceNotifyCapability},
							},
						},
					})
				} else if _, ok := q[zeroadapter.MaintenanceStatusMethod]; ok {
					ver := currentVersion.Load().(string)
					_ = kernelConn.WriteJSON(map[string]any{
						"api_id":  "zero.api.v2",
						"version": ver,
						"id":      id,
						"ok":      true,
						"result": map[string]any{
							zeroadapter.MaintenanceStatusMethod: map[string]any{
								"enabled": true,
								"operation": map[string]any{
									"operation_id":    "1",
									"kind":            "kernel_update",
									"state":           "running",
									"current_version": ver,
								},
								"recent_operations": []any{},
							},
						},
					})
				}
			case "command":
				method, _ := req["method"].(string)
				switch method {
				case "config.validate":
					_ = kernelConn.WriteJSON(map[string]any{
						"api_id": "zero.api.v2", "version": "0.0.3", "id": id, "ok": true, "result": map[string]any{"valid": true},
					})
				case "config.apply":
					params, _ := req["params"].(map[string]any)
					cfg, _ := params["config"].(map[string]any)
					apiCfg, _ := cfg["api"].(map[string]any)
					maintCfg, _ := apiCfg["maintenance"].(map[string]any)
					if maintCfg == nil || maintCfg["enabled"] != true || maintCfg["handoff_dir"] != zeroadapter.DefaultMaintenanceHandoffDir {
						_ = kernelConn.WriteJSON(map[string]any{
							"api_id": "zero.api.v2", "version": "0.0.3", "id": id, "ok": false,
							"error": map[string]any{
								"code":    "permission_denied",
								"message": "api.maintenance is host-managed and cannot be modified via control API",
							},
						})
					} else {
						_ = kernelConn.WriteJSON(map[string]any{
							"api_id": "zero.api.v2", "version": "0.0.3", "id": id, "ok": true,
							"result": map[string]any{"accepted": true, "result": map[string]any{"applied": true}},
						})
					}
				case zeroadapter.MaintenanceNotifyMethod:
					params, _ := req["params"].(map[string]any)
					opID, _ := params["operation_id"].(string)
					// Exact zerodenet/core CommandResponse ACK: strictly returns state=accepted.
					_ = kernelConn.WriteJSON(map[string]any{
						"api_id": "zero.api.v2", "version": "0.0.3", "id": id, "ok": true,
						"result": map[string]any{
							"accepted": true,
							"result": map[string]any{
								"operation_id":        opID,
								"kind":                params["kind"],
								"state":               "accepted",
								"deduplicated":        false,
								"accepted_at_unix_ms": time.Now().UnixMilli(),
								"updated_at_unix_ms":  time.Now().UnixMilli(),
							},
						},
					})
					select {
					case notifiedOpCh <- opID:
					default:
					}
				}
			}
		}
	}()

	// Wait until session caches maintenance.notify.v1 capability.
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

	// Verify routine remote config.apply preserves host-managed api.maintenance
	// verbatim (zerodenet/core rejects any config.apply that alters api.maintenance).
	if _, _, err := h.publishNodeConfigWithOwnerLocked(t.Context(), node.ID, 0, 1, 0, false, time.Now()); err != nil {
		t.Fatalf("remote config.apply with maintenance.notify.v1 enabled failed: %v", err)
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

	// Verify cross-node isolation: otherNode MUST get 403 on node's plan & artifact.
	crossReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/zero/maintenance/operations/%s/plan?format=env", opIDStr), nil)
	crossReq.Header.Set("Authorization", "Bearer "+otherKey)
	crossReq.Header.Set("X-Zero-Source-Id", fmt.Sprintf("node-%d", otherNode.ID))
	crossW := httptest.NewRecorder()
	h.ZeroMaintenancePlanHandler(crossW, crossReq)
	if crossW.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-node maintenance plan read, got %d", crossW.Code)
	}

	// Target node pulls its own plan & artifact cleanly.
	planReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/zero/maintenance/operations/%s/plan?format=env", opIDStr), nil)
	planReq.Header.Set("Authorization", "Bearer "+rawKey)
	planReq.Header.Set("X-Zero-Source-Id", fmt.Sprintf("node-%d", node.ID))
	planW := httptest.NewRecorder()
	h.ZeroMaintenancePlanHandler(planW, planReq)
	if planW.Code != http.StatusOK {
		t.Fatalf("plan fetch failed: %d %s", planW.Code, planW.Body.String())
	}
	planKV := parseEnvKVForTest(planW.Body.String())
	if planKV["ACTION"] != "upgrade" || planKV["DESIRED_VERSION"] != "0.1.0" || planKV["DESIRED_SHA256"] != expectedBinSHA {
		t.Fatalf("unexpected maintenance plan: %+v", planKV)
	}

	// Simulate node restarting with v0.1.0 and reporting succeeded.
	currentVersion.Store("0.1.0")
	repReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/zero/maintenance/operations/%s/report", opIDStr),
		strings.NewReader(fmt.Sprintf("status=succeeded\nmessage=Zero 0.1.0 activated\ninstalled_version=0.1.0\ninstalled_sha256=%s\napplied_config_sha256=%s\n", expectedBinSHA, planKV["CONFIG_SHA256"])))
	repReq.Header.Set("Authorization", "Bearer "+rawKey)
	repReq.Header.Set("X-Zero-Source-Id", fmt.Sprintf("node-%d", node.ID))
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

	// 4. Verify periodic maintenance recovery reconciles an orphaned in-flight op
	// when a node reports rolled_back over maintenance.status after disconnect/restart!
	past := time.Now().UTC().Add(-2 * time.Minute)
	orphanOp := model.NodeOperation{
		NodeID:         node.ID,
		OperationType:  "upgrade",
		Status:         "running",
		Phase:          "maintenance_accepted",
		RequestedBy:    1,
		DesiredVersion: "0.0.5",
		StartedAt:      &past,
		UpdatedAt:      past,
	}
	if err := h.db.Create(&orphanOp).Error; err != nil {
		t.Fatal(err)
	}
	_ = h.db.Model(&model.NodeOperation{}).Where("id = ?", orphanOp.ID).Update("updated_at", past).Error
	_ = h.db.Model(&model.NodeKernelState{}).Where("node_id = ?", node.ID).Updates(map[string]any{
		"phase": "maintenance_accepted", "active_operation_id": orphanOp.ID,
	}).Error

	// Also verify expired orphan past lease window cleanly unblocks active_operation_id.
	expiredAt := time.Now().UTC().Add(-20 * time.Minute)
	_ = h.db.Model(&model.NodeOperation{}).Where("id = ?", orphanOp.ID).Updates(map[string]any{
		"started_at": expiredAt, "created_at": expiredAt, "updated_at": expiredAt,
	}).Error
	if err := h.recoverPendingNodeMaintenance(t.Context()); err != nil {
		t.Fatalf("recoverPendingNodeMaintenance failed: %v", err)
	}
	var recoveredOp model.NodeOperation
	if err := h.db.First(&recoveredOp, orphanOp.ID).Error; err != nil {
		t.Fatal(err)
	}
	if recoveredOp.Status != "failed" {
		t.Fatalf("expected expired orphaned maintenance op to converge to failed, got %+v", recoveredOp)
	}
	var ksAfter model.NodeKernelState
	if err := h.db.Where("node_id = ?", node.ID).First(&ksAfter).Error; err != nil {
		t.Fatal(err)
	}
	if ksAfter.ActiveOperationID != nil {
		t.Fatalf("expected active_operation_id cleared after orphan recovery, got %v", *ksAfter.ActiveOperationID)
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
