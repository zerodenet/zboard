package handler

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/model"
	"github.com/zerodenet/zboard/backend/internal/nodeinstall"
)

func generateTestWSSCerts(t *testing.T, dir string) (tls.Certificate, string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(-time.Hour)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "zboard-interop-ca"},
		NotBefore:             now,
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	caPath := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caPath, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	srvKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    now,
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	srvKeyDER, err := x509.MarshalECPrivateKey(srvKey)
	if err != nil {
		t.Fatal(err)
	}
	srvPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: srvKeyDER})
	tlsCert, err := tls.X509KeyPair(srvPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return tlsCert, caPath
}

// TestRealZeroBinaryMaintenanceNotifyV1Interop spawns an actual compiled Zero
// binary (passed via ZBOARD_TEST_ZERO_BIN) with `--maintenance-dir` and verifies
// real TLS `wss://` interop directly against ZBoard's ZeroControlLinkWSHandler
// and ControlClient across the frozen `maintenance.notify.v1` contract.
func TestRealZeroBinaryMaintenanceNotifyV1Interop(t *testing.T) {
	zeroBin := strings.TrimSpace(os.Getenv("ZBOARD_TEST_ZERO_BIN"))
	if zeroBin == "" {
		t.Skip("set ZBOARD_TEST_ZERO_BIN to run live cross-repo Zero binary interop test")
	}
	if _, err := os.Stat(zeroBin); err != nil {
		t.Fatalf("ZBOARD_TEST_ZERO_BIN %q not found: %v", zeroBin, err)
	}

	// 1. Verify `zero --help` exits 0 and advertises `--maintenance-dir`.
	helpOut, err := exec.Command(zeroBin, "--help").CombinedOutput()
	if err != nil {
		t.Fatalf("zero --help failed: %v\n%s", err, string(helpOut))
	}
	if !strings.Contains(string(helpOut), "--maintenance-dir") {
		t.Fatalf("expected --maintenance-dir in zero --help output:\n%s", string(helpOut))
	}

	f := newOrderFixture(t)
	h := f.h
	workDir := t.TempDir()
	maintDir := filepath.Join(workDir, "var", "lib", "zerodenet", "maintenance", "v1")
	if err := os.MkdirAll(maintDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(maintDir, 0o700)
	}

	tlsCert, caPath := generateTestWSSCerts(t, workDir)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(h.ZeroControlLinkWSHandler))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{tlsCert}}
	srv.StartTLS()
	defer srv.Close()

	rawKey := "zero-real-interop-connector-key"
	encKey, err := h.credentialCipher.Encrypt(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	node := model.Node{
		Name:                 "real-zero-interop",
		Region:               "LOCAL",
		Address:              "127.0.0.1",
		Config:               "{}",
		IsEnabled:            true,
		LifecycleStatus:      "active",
		NodeCredential:       encKey,
		NodeCredentialPrefix: "zero-real-in",
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	h.invalidateZeroEventCredential(node.ID)

	sourceID := fmt.Sprintf("node-%d", node.ID)
	wssURL := "wss" + strings.TrimPrefix(srv.URL, "https") + "/api/zero/control/ws"

	cfgPayload := map[string]any{
		"inbounds":  []any{},
		"outbounds": []any{},
		"api": map[string]any{
			"control": map[string]any{
				"enabled": false,
				"connect": map[string]any{
					"urls":                       []string{wssURL},
					"source_id":                  sourceID,
					"api_key":                    rawKey,
					"announce_health_on_connect": true,
					"reconnect_initial_delay_ms": 100,
					"reconnect_max_delay_ms":     250,
					"tls": map[string]any{
						"ca_cert_path": caPath,
						"server_name":  "localhost",
					},
				},
			},
		},
		"route": map[string]any{
			"rules": []any{},
			"final": map[string]any{"type": "direct"},
		},
	}
	cfgBytes, err := json.MarshalIndent(cfgPayload, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(workDir, "runtime.json")
	if err := os.WriteFile(cfgPath, cfgBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	ipcSocket := filepath.Join(workDir, "control.sock")
	if runtime.GOOS == "windows" {
		ipcSocket = fmt.Sprintf(`\\.\pipe\zboard-zero-interop-%d-%d`, os.Getpid(), time.Now().UnixNano())
	}

	// Start real Zero process BEFORE writing binding.json (simulates first-install race!).
	cmd := exec.Command(zeroBin, "run", "--parent-lifetime-stdin", "--control-socket", ipcSocket, "--maintenance-dir", maintDir, cfgPath)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderrBuf strings.Builder
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start real zero process: %v", err)
	}
	defer func() {
		_ = stdinPipe.Close()
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}()

	// Wait for real Zero to connect over verified TLS wss:// and announce health.
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		st := h.controlLinkHub().Status(node.ID)
		if st.Online && st.HealthAnnounced && len(st.Features) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	st := h.controlLinkHub().Status(node.ID)
	if !st.Online || !st.HealthAnnounced {
		t.Fatalf("real zero did not connect & announce health in time (status=%+v)\nstderr:\n%s", st, stderrBuf.String())
	}
	if st.MaintenanceNotifySupported {
		t.Fatalf("real zero MUST NOT advertise maintenance.notify.v1 before binding.json exists: %+v", st.Features)
	}

	session := h.controlLinkHub().Get(node.ID)
	ctx := context.Background()

	// Without binding.json, notify MUST return permission_denied.
	if _, err := session.Client().MaintenanceNotifyContext(ctx, "42", zeroadapter.MaintenanceKindKernelUpdate); zeroadapter.MaintenanceErrorCode(err) != zeroadapter.MaintenanceErrPermissionDenied {
		t.Fatalf("expected permission_denied before binding.json, got %v", err)
	}

	// Write binding.json LAST (matching frozen contract & zero-node-manage.sh).
	bindingPath := filepath.Join(maintDir, "binding.json")
	bindingJSON, _ := json.Marshal(map[string]string{"url": wssURL, "source_id": sourceID})
	if err := os.WriteFile(bindingPath, bindingJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	// ZBoard's SupportsMaintenanceNotifyFresh MUST discover maintenance.notify.v1 on the SAME live WSS session!
	if !h.controlLinkHub().SupportsMaintenanceNotifyFresh(ctx, node.ID) {
		t.Fatalf("expected SupportsMaintenanceNotifyFresh=true after binding.json written (stderr:\n%s)", stderrBuf.String())
	}

	// Case 01: First notify 42 -> accepted, duplicate=false, request.json persisted on disk.
	ack, err := session.Client().MaintenanceNotifyContext(ctx, "42", zeroadapter.MaintenanceKindKernelUpdate)
	if err != nil {
		t.Fatalf("case 01 real zero notify 42 failed: %v", err)
	}
	if ack.OperationID != "42" || ack.Kind != zeroadapter.MaintenanceKindKernelUpdate || ack.Status != zeroadapter.MaintenanceStatusAccepted || ack.Duplicate {
		t.Fatalf("case 01 unexpected ack: %+v", ack)
	}
	reqDisk, err := os.ReadFile(filepath.Join(maintDir, "request.json"))
	if err != nil {
		t.Fatalf("expected request.json written by real zero: %v", err)
	}
	if !strings.Contains(string(reqDisk), `"operation_id":"42"`) || !strings.Contains(string(reqDisk), `"kind":"kernel_update"`) {
		t.Fatalf("unexpected request.json written by real zero: %s", string(reqDisk))
	}

	// Case 04: Duplicate notify accepted 42 -> accepted, duplicate=true.
	dupAck, err := session.Client().MaintenanceNotifyContext(ctx, "42", zeroadapter.MaintenanceKindKernelUpdate)
	if err != nil || dupAck.Status != zeroadapter.MaintenanceStatusAccepted || !dupAck.Duplicate {
		t.Fatalf("case 04 expected accepted+duplicate=true, got %+v err=%v", dupAck, err)
	}

	// Simulate executor writing receipt.json -> running (Cases 02, 03, 05).
	writeReceipt := func(opID, state string) {
		raw, _ := json.Marshal(map[string]string{"operation_id": opID, "kind": "kernel_update", "state": state})
		if err := os.WriteFile(filepath.Join(maintDir, "receipt.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeReceipt("42", "running")
	snap, err := session.Client().MaintenanceStatusContext(ctx, "42")
	if err != nil || snap.Status != zeroadapter.MaintenanceStatusRunning {
		t.Fatalf("case 02 expected running, got %+v err=%v", snap, err)
	}
	if _, err := session.Client().MaintenanceNotifyContext(ctx, "43", zeroadapter.MaintenanceKindKernelUpdate); zeroadapter.MaintenanceErrorCode(err) != zeroadapter.MaintenanceErrConflict {
		t.Fatalf("case 03 expected conflict while 42 running, got %v", err)
	}
	dupRun, err := session.Client().MaintenanceNotifyContext(ctx, "42", zeroadapter.MaintenanceKindKernelUpdate)
	if err != nil || dupRun.Status != zeroadapter.MaintenanceStatusRunning || !dupRun.Duplicate {
		t.Fatalf("case 05 expected running+duplicate=true, got %+v err=%v", dupRun, err)
	}

	// Case 20: rollback_failed blocks 43 with conflict.
	writeReceipt("42", "rollback_failed")
	if _, err := session.Client().MaintenanceNotifyContext(ctx, "43", zeroadapter.MaintenanceKindKernelUpdate); zeroadapter.MaintenanceErrorCode(err) != zeroadapter.MaintenanceErrConflict {
		t.Fatalf("case 20 expected conflict on rollback_failed, got %v", err)
	}

	// Real Zero binary + real ZBoard handler closed-loop rollback_failed unlock test (Problem 3):
	// Scenario A (binding.json present) AND Scenario B (binding.json temporarily missing, no SSH)
	// MUST BOTH return 409 Conflict and keep DB locked in rollback_failed!
	now := time.Now().UTC()
	if err := h.db.Create(&model.NodeOperation{
		ID: 42, NodeID: node.ID, OperationType: "upgrade", Status: "failed", Phase: "rollback_failed",
		DesiredVersion: "0.0.4", Error: "rollback failed", StartedAt: &now, FinishedAt: &now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Save(&model.NodeKernelState{
		NodeID: node.ID, Status: "rollback_failed", Phase: "rollback_failed",
		RecommendedAction: "manual_review", InstalledVersion: "0.0.3",
	}).Error; err != nil {
		t.Fatal(err)
	}
	callAckRepair := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/kernel/maintenance/acknowledge-repair", node.ID), nil)
		req.Header.Set("Authorization", "Bearer "+f.token)
		w := httptest.NewRecorder()
		h.NodeMaintenanceAcknowledgeRepairHandler(w, req)
		return w
	}
	// Scenario A: binding.json present -> real Zero reports rollback_failed -> 409 Conflict.
	if wA := callAckRepair(); wA.Code != http.StatusConflict {
		t.Fatalf("Scenario A expected 409 Conflict while real zero reports rollback_failed, got %d: %s", wA.Code, wA.Body.String())
	}
	// Scenario B: temporarily remove binding.json (real Zero drops maintenance.notify.v1), no SSH -> MUST STILL return 409 Conflict!
	if err := os.Remove(bindingPath); err != nil {
		t.Fatal(err)
	}
	if h.controlLinkHub().SupportsMaintenanceNotifyFresh(ctx, node.ID) {
		t.Fatal("Scenario B expected real zero to stop advertising maintenance.notify.v1 after binding.json removal")
	}
	if wB := callAckRepair(); wB.Code != http.StatusConflict {
		t.Fatalf("Scenario B expected 409 Conflict when binding.json temporarily missing and no SSH, got %d: %s", wB.Code, wB.Body.String())
	}
	var ksAfterB model.NodeKernelState
	if err := h.db.First(&ksAfterB, "node_id = ?", node.ID).Error; err != nil || ksAfterB.Status != "rollback_failed" {
		t.Fatalf("Scenario B expected DB to stay rollback_failed, got status=%q err=%v", ksAfterB.Status, err)
	}
	// Restore binding.json and confirm real Zero STILL blocks op 44 until host repair-confirm unlocks receipt.json!
	if err := os.WriteFile(bindingPath, bindingJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	if !h.controlLinkHub().SupportsMaintenanceNotifyFresh(ctx, node.ID) {
		t.Fatal("expected maintenance.notify.v1 to return after binding.json restored")
	}
	if _, err := session.Client().MaintenanceNotifyContext(ctx, "44", zeroadapter.MaintenanceKindKernelUpdate); zeroadapter.MaintenanceErrorCode(err) != zeroadapter.MaintenanceErrConflict {
		t.Fatalf("expected real zero to still reject op 44 with conflict after binding.json restored, got %v", err)
	}
	{
		health, err := session.Client().HealthContext(ctx)
		if err != nil {
			t.Fatal(err)
		}
		wrongSHA := strings.Repeat("9", 64)
		cfgSHA := strings.Repeat("c", 64)
		liveVer := strings.TrimPrefix(health.EngineBuildID, "v")
		activationAt := time.Now().UTC().Add(-time.Minute)
		op := model.NodeOperation{ID: 77, NodeID: node.ID, OperationType: "upgrade", Status: "running", DesiredVersion: liveVer, DesiredSHA256: wrongSHA, StartedAt: &activationAt}
		plan := &nodeMaintenancePlan{OperationID: 77, NodeID: node.ID, Action: "upgrade", DesiredVersion: liveVer, DesiredSHA256: wrongSHA, ConfigSHA256: cfgSHA, PreviousCoreInstanceID: "previous-instance", ActivationStartedAt: activationAt}
		report := nodeMaintenanceReport{OperationID: 77, NodeID: node.ID, Status: zeroadapter.MaintenanceStatusSucceeded, InstalledVersion: liveVer, InstalledSHA256: wrongSHA, AppliedConfigSHA256: cfgSHA}
		_, e := h.tryVerifyLivePostActivationEvidence(ctx, node, op, plan, report)
		if e == nil || !strings.Contains(e.Error(), "binary_sha256") {
			t.Fatalf("expected live digest mismatch, got %v", e)
		}
		op.DesiredSHA256 = health.BinarySHA256
		plan.DesiredSHA256 = health.BinarySHA256
		report.InstalledSHA256 = health.BinarySHA256
		if probe, err := h.tryVerifyLivePostActivationEvidence(ctx, node, op, plan, report); err != nil || probe.BinarySHA256 != health.BinarySHA256 {
			t.Fatalf("matching live digest rejected: %+v %v", probe, err)
		}
		for _, n := range []string{"request.json", "receipt.json"} {
			p := filepath.Join(maintDir, n)
			if e := os.Rename(p, p+".bak"); e != nil {
				t.Fatal(e)
			}
		}
		_, miss := session.Client().MaintenanceStatusContext(ctx, "42")
		w0 := callAckRepair()
		var final model.NodeKernelState
		if e := h.db.First(&final, "node_id = ?", node.ID).Error; e != nil {
			t.Fatal(e)
		}
		for _, n := range []string{"request.json", "receipt.json"} {
			p := filepath.Join(maintDir, n)
			if e := os.Rename(p+".bak", p); e != nil {
				t.Fatal(e)
			}
		}
		status, e0 := session.Client().MaintenanceStatusContext(ctx, "42")
		_, next := session.Client().MaintenanceNotifyContext(ctx, "44", zeroadapter.MaintenanceKindKernelUpdate)
		if zeroadapter.MaintenanceErrorCode(miss) != zeroadapter.MaintenanceErrNotFound || w0.Code != http.StatusConflict || final.Status != "rollback_failed" || e0 != nil || status.Status != zeroadapter.MaintenanceStatusRollbackFailed || zeroadapter.MaintenanceErrorCode(next) != zeroadapter.MaintenanceErrConflict {
			t.Fatalf("missing evidence must keep both locks: %v %d %s %v %v %v", miss, w0.Code, final.Status, status, e0, next)
		}
	}
	// Exercise the actual host script, local IPC and WSS on the same
	// process. Only service management is stubbed on POSIX.
	if runtime.GOOS == "windows" {
		writeReceipt("42", "rolled_back")
	} else {
		absolute, err := filepath.Abs(zeroBin)
		if err != nil {
			t.Fatal(err)
		}
		for dest, source := range map[string]string{"usr/local/bin/zero": absolute, "etc/zerodenet/current.json": cfgPath} {
			path := filepath.Join(workDir, dest)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(source, path); err != nil {
				t.Fatal(err)
			}
		}
		script := filepath.Join(workDir, "manage.sh")
		if err := os.WriteFile(script, nodeinstall.Script, 0700); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"start"}, {"repair-confirm", "42"}} {
			host := exec.Command("sh", append([]string{script}, args...)...)
			host.Env = append(os.Environ(), "ZERO_MANAGE_ROOT="+workDir, "ZERO_SKIP_ROOT_CHECK=1", "ZERO_SKIP_PLATFORM_CHECK=1", "ZERO_SYSTEMCTL_BIN=/usr/bin/true", "ZERO_CONTROL_SOCKET="+ipcSocket, "ZERO_VERIFY_TIMEOUT=2")
			if out, err := host.CombinedOutput(); err != nil {
				t.Fatalf("live host %v: %s %v", args, out, err)
			}
		}
	}
	if wC := callAckRepair(); wC.Code != http.StatusOK {
		t.Fatalf("expected 200 OK after real zero receipt unlocked to rolled_back, got %d: %s", wC.Code, wC.Body.String())
	}
	var ksAfterC model.NodeKernelState
	if err := h.db.First(&ksAfterC, "node_id = ?", node.ID).Error; err != nil || ksAfterC.Status != "healthy" || ksAfterC.Phase != "idle" {
		t.Fatalf("expected DB healthy/idle after verified repair unlock, got %+v err=%v", ksAfterC, err)
	}

	// Cases 06, 18, 19, 22: succeeded allows 43, rejects 41 (conflict), rejects query 99 (not_found).
	writeReceipt("42", "succeeded")
	if dupOk, err := session.Client().MaintenanceNotifyContext(ctx, "42", zeroadapter.MaintenanceKindKernelUpdate); err != nil || dupOk.Status != zeroadapter.MaintenanceStatusSucceeded || !dupOk.Duplicate {
		t.Fatalf("case 06 expected succeeded+duplicate=true, got %+v err=%v", dupOk, err)
	}
	if _, err := session.Client().MaintenanceNotifyContext(ctx, "41", zeroadapter.MaintenanceKindKernelUpdate); zeroadapter.MaintenanceErrorCode(err) != zeroadapter.MaintenanceErrConflict {
		t.Fatalf("case 18 expected conflict for older op 41, got %v", err)
	}
	if _, err := session.Client().MaintenanceStatusContext(ctx, "99"); zeroadapter.MaintenanceErrorCode(err) != zeroadapter.MaintenanceErrNotFound {
		t.Fatalf("case 19 expected not_found for op 99, got %v", err)
	}
	ack43, err := session.Client().MaintenanceNotifyContext(ctx, "43", zeroadapter.MaintenanceKindKernelUpdate)
	if err != nil || ack43.OperationID != "43" || ack43.Status != zeroadapter.MaintenanceStatusAccepted || ack43.Duplicate {
		t.Fatalf("case 22 expected accepted+duplicate=false for op 43, got %+v err=%v", ack43, err)
	}

	// Case 21: executor writing forbidden state `accepted` in receipt.json -> internal.
	writeReceipt("43", "accepted")
	if _, err := session.Client().MaintenanceStatusContext(ctx, "43"); zeroadapter.MaintenanceErrorCode(err) != zeroadapter.MaintenanceErrInternal {
		t.Fatalf("case 21 expected internal for corrupt receipt state=accepted, got %v", err)
	}
}
