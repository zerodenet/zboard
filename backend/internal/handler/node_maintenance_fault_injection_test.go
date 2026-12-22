package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"github.com/zerodenet/zboard/backend/internal/nodeinstall"
)

// TestMaintenanceReportConflictingEvidenceSameTerminalStatus verifies Problem 5:
// a second `succeeded` report for the same operation with a DIFFERENT
// `installed_sha256` (or `installed_version` / `applied_config_sha256`) MUST
// return HTTP 409 Conflict instead of being treated as idempotent 202, while
// preserving the first valid terminal receipt untouched.
func TestMaintenanceReportConflictingEvidenceSameTerminalStatus(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	h.zeroArtifactDir = t.TempDir()
	rawKey := "conflict-evidence-key"
	encKey, err := h.credentialCipher.Encrypt(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	node := model.Node{
		Name:           "conflict-evidence-node",
		Region:         "SG",
		Address:        "203.0.113.71",
		Config:         "{}",
		IsEnabled:      true,
		NodeCredential: encKey,
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	sourceID := fmt.Sprintf("node-%d", node.ID)
	shaA := strings.Repeat("a", 64)
	shaB := strings.Repeat("b", 64)
	cfgA := strings.Repeat("c", 64)
	now := time.Now().UTC()

	op := model.NodeOperation{
		NodeID:         node.ID,
		OperationType:  "upgrade",
		Status:         "running",
		Phase:          "maintenance_running",
		DesiredVersion: "0.0.4",
		DesiredSHA256:  shaA,
		StartedAt:      &now,
	}
	if err := h.db.Create(&op).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.saveMaintenancePlan(nodeMaintenancePlan{
		OperationID:    op.ID,
		NodeID:         node.ID,
		Kind:           zeroadapter.MaintenanceKindKernelUpdate,
		Action:         "upgrade",
		DesiredVersion: "0.0.4",
		DesiredSHA256:  shaA,
		ConfigSHA256:   cfgA,
		CreatedAt:      now,
		ExpiresAt:      now.Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	postReport := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/zero/maintenance/operations/%d/report", op.ID), strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+rawKey)
		req.Header.Set("X-Zero-Source-Id", sourceID)
		w := httptest.NewRecorder()
		h.ZeroMaintenanceReportHandler(w, req)
		return w
	}

	// 1. First valid succeeded receipt -> 202 Accepted (awaiting live verification).
	w1 := postReport(fmt.Sprintf("status=succeeded\ninstalled_version=0.0.4\ninstalled_sha256=%s\napplied_config_sha256=%s\n", shaA, cfgA))
	if w1.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for first valid succeeded receipt, got %d: %s", w1.Code, w1.Body.String())
	}

	// 2. Second succeeded receipt with DIFFERENT installed_sha256 -> MUST return 409 Conflict!
	w2 := postReport(fmt.Sprintf("status=succeeded\ninstalled_version=0.0.4\ninstalled_sha256=%s\napplied_config_sha256=%s\n", shaB, cfgA))
	if w2.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for same terminal status with different installed_sha256, got %d: %s", w2.Code, w2.Body.String())
	}

	// 3. Original persisted receipt MUST remain intact with shaA.
	saved, ok := h.loadMaintenanceReceipt(op.ID)
	if !ok || saved.InstalledSHA256 != shaA || saved.Status != zeroadapter.MaintenanceStatusSucceeded {
		t.Fatalf("expected original succeeded receipt with shaA to be preserved, got ok=%t %+v", ok, saved)
	}

	// 4. Exact identical replay STILL returns 202 idempotent.
	w3 := postReport(fmt.Sprintf("status=succeeded\ninstalled_version=0.0.4\ninstalled_sha256=%s\napplied_config_sha256=%s\n", shaA, cfgA))
	if w3.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for exact identical replay, got %d: %s", w3.Code, w3.Body.String())
	}
}

// TestRollbackEnforcesTargetVersionAndDigests verifies Problem 4:
// rollback verification MUST reject live versions, binary SHA-256, or config
// SHA-256 that do not match the locked rollback target deployment identity.
func TestRollbackEnforcesTargetVersionAndDigests(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	h.zeroArtifactDir = t.TempDir()
	rawKey := "rollback-target-key"
	encKey, err := h.credentialCipher.Encrypt(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	node := model.Node{
		Name:           "rollback-target-node",
		Region:         "SG",
		Address:        "203.0.113.72",
		Config:         "{}",
		IsEnabled:      true,
		NodeCredential: encKey,
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/zero/control/ws", h.ZeroControlLinkWSHandler)
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	wsURL := "wss" + strings.TrimPrefix(srv.URL, "https") + "/api/zero/control/ws"

	sha003 := strings.Repeat("3", 64)
	cfg003 := strings.Repeat("c", 64)
	sha010 := strings.Repeat("1", 64)
	cfg010 := strings.Repeat("d", 64)
	now := time.Now().UTC()

	// Seed prior history: op1 (0.0.3 succeeded) -> op2 (0.1.0 succeeded).
	op1 := model.NodeOperation{NodeID: node.ID, OperationType: "install", Status: "succeeded", Phase: "completed", DesiredVersion: "0.0.3", DesiredSHA256: sha003, StartedAt: &now, FinishedAt: &now}
	if err := h.db.Create(&op1).Error; err != nil {
		t.Fatal(err)
	}
	_ = h.saveMaintenanceReceipt(nodeMaintenanceReport{
		OperationID: op1.ID, NodeID: node.ID, Status: zeroadapter.MaintenanceStatusSucceeded,
		InstalledVersion: "0.0.3", InstalledSHA256: sha003, AppliedConfigSHA256: cfg003, ReportedAt: now,
	})
	op2 := model.NodeOperation{NodeID: node.ID, OperationType: "upgrade", Status: "succeeded", Phase: "completed", DesiredVersion: "0.1.0", DesiredSHA256: sha010, StartedAt: &now, FinishedAt: &now}
	if err := h.db.Create(&op2).Error; err != nil {
		t.Fatal(err)
	}

	// Verify resolveRollbackTargetIdentity resolves op1's identity for rolling back op2.
	wantVer, wantSHA, wantCfg := h.resolveRollbackTargetIdentity(t.Context(), node.ID, op2.ID, nodeRollbackRequest{})
	if wantVer != "0.0.3" || wantSHA != sha003 || wantCfg != cfg003 {
		t.Fatalf("expected rollback target identity (0.0.3, %s, %s), got (%q, %q, %q)", sha003, cfg003, wantVer, wantSHA, wantCfg)
	}

	// Rollback op3 locked to 0.0.3 / sha003 / cfg003.
	rbOp := model.NodeOperation{
		NodeID: node.ID, OperationType: "rollback", Status: "running", Phase: "awaiting_verification",
		DesiredVersion: "0.0.3", DesiredSHA256: sha003, StartedAt: &now,
	}
	if err := h.db.Create(&rbOp).Error; err != nil {
		t.Fatal(err)
	}
	rbPlan := &nodeMaintenancePlan{
		OperationID: rbOp.ID, NodeID: node.ID, Kind: zeroadapter.MaintenanceKindKernelUpdate,
		Action: "rollback", DesiredVersion: "0.0.3", DesiredSHA256: sha003, ConfigSHA256: cfg003,
		RollbackTargetOpID: op2.ID, PreviousCoreInstanceID: "core-before-rb", ActivationStartedAt: now.Add(-2 * time.Second),
	}

	waitOnline := func(wantCore string) {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if s := h.controlLinkHub().Get(node.ID); s != nil && s.CoreInstanceID() == wantCore {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for control link session with core_instance_id=%q", wantCore)
	}

	// Connect a fresh mock Zero reporting 0.1.0 (WRONG version for rollback to 0.0.3!).
	stopWrong, _ := startMockZeroWSClient(t, wsURL, rawKey, fmt.Sprintf("node-%d", node.ID), "0.1.0", "core-after-wrong", true, nil, sha010)
	waitOnline("core-after-wrong")

	wrongReport := nodeMaintenanceReport{
		OperationID: rbOp.ID, NodeID: node.ID, Status: zeroadapter.MaintenanceStatusSucceeded,
		InstalledVersion: "0.1.0", InstalledSHA256: sha010, AppliedConfigSHA256: cfg010, ReportedAt: time.Now().UTC(),
	}
	if _, err := h.tryVerifyLivePostActivationEvidence(t.Context(), node, rbOp, rbPlan, wrongReport); err == nil {
		stopWrong()
		t.Fatal("expected rollback verification to REJECT live version 0.1.0 and mismatched digests when target is 0.0.3")
	}
	stopWrong()

	// Now connect a fresh mock Zero actually running 0.0.3 with matching digests -> MUST PASS!
	stopRight, _ := startMockZeroWSClient(t, wsURL, rawKey, fmt.Sprintf("node-%d", node.ID), "0.0.3", "core-after-right", true, nil, sha003)
	defer stopRight()
	waitOnline("core-after-right")

	rightReport := nodeMaintenanceReport{
		OperationID: rbOp.ID, NodeID: node.ID, Status: zeroadapter.MaintenanceStatusSucceeded,
		InstalledVersion: "0.0.3", InstalledSHA256: sha003, AppliedConfigSHA256: cfg003, ReportedAt: time.Now().UTC(),
	}
	probe, err := h.tryVerifyLivePostActivationEvidence(t.Context(), node, rbOp, rbPlan, rightReport)
	if err != nil {
		t.Fatalf("expected rollback verification to pass when live version & digests match 0.0.3, got: %v", err)
	}
	if probe.Version != "0.0.3" || probe.BinarySHA256 != sha003 || probe.ConfigSHA256 != cfg003 {
		t.Fatalf("unexpected verified rollback probe: %+v", probe)
	}
}

// TestAcknowledgeRepairFailClosedWithoutMaintenanceNotifyOrSSH verifies Problem 3:
// when a node is locked in `rollback_failed`, if `binding.json` is temporarily
// missing (so the live WSS session no longer advertises `maintenance.notify.v1`)
// and SSH is not configured/verified, `acknowledge-repair` MUST fail closed with
// 409 Conflict instead of unlocking the DB merely because Zero is online/healthy!
func TestAcknowledgeRepairFailClosedWithoutMaintenanceNotifyOrSSH(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	rawKey := "ack-fail-closed-key"
	encKey, err := h.credentialCipher.Encrypt(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	node := model.Node{
		Name:           "ack-fail-closed-node",
		Region:         "SG",
		Address:        "203.0.113.73",
		Config:         "{}",
		IsEnabled:      true,
		NodeCredential: encKey,
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	blockingOp := model.NodeOperation{
		NodeID: node.ID, OperationType: "upgrade", Status: "failed", Phase: "rollback_failed",
		DesiredVersion: "0.0.4", Error: "rollback failed", StartedAt: &now, FinishedAt: &now,
	}
	if err := h.db.Create(&blockingOp).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Create(&model.NodeKernelState{
		NodeID: node.ID, Status: "rollback_failed", Phase: "rollback_failed",
		RecommendedAction: "manual_review", InstalledVersion: "0.0.3",
	}).Error; err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/zero/control/ws", h.ZeroControlLinkWSHandler)
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	wsURL := "wss" + strings.TrimPrefix(srv.URL, "https") + "/api/zero/control/ws"

	// Connect healthy Zero session WITHOUT maintenance.notify.v1 (simulates missing binding.json!).
	stopSession, _ := startMockZeroWSClient(t, wsURL, rawKey, fmt.Sprintf("node-%d", node.ID), "0.0.3", "core-no-binding", false, nil)
	defer stopSession()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if s := h.controlLinkHub().Get(node.ID); s != nil && s.CoreInstanceID() == "core-no-binding" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/kernel/maintenance/acknowledge-repair", node.ID), nil)
	req.Header.Set("Authorization", "Bearer "+f.token)
	w := httptest.NewRecorder()
	h.NodeMaintenanceAcknowledgeRepairHandler(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when binding.json/maintenance.notify.v1 missing and no SSH, got %d: %s", w.Code, w.Body.String())
	}
	var ks model.NodeKernelState
	if err := h.db.First(&ks, "node_id = ?", node.ID).Error; err != nil {
		t.Fatal(err)
	}
	if ks.Status != "rollback_failed" {
		t.Fatalf("expected DB to remain locked in rollback_failed, got %q", ks.Status)
	}
}

// TestRealManageScriptFaultInjectionRecoveryAndValidation exercises the real
// POSIX `zero-node-manage.sh` script across Problems 1, 2, 6, and 7:
//   - Problem 1: terminal receipt.json atomic-write failure retains STAGE=activated,
//     does NOT report premature succeeded to panel, and re-trigger finalizes with
//     ZERO duplicate service restarts!
//   - Problem 2: offline recovery from STAGE=switched and STAGE=rolling_back
//     recovers locally without touching remote /plan and NEVER writes `failed`!
//   - Problem 6: corrupt receipt.json and ahead receipt.json (rec_id=44 > req_id=42)
//     are strictly refused with original evidence preserved untouched!
//   - Problem 7: repair-confirm refuses missing receipt.json and unhealthy JSON
//     status (`{"ok":false}` exit 0), and succeeds only with valid rollback_failed
//     receipt + healthy JSON status + valid config!
func TestRealManageScriptFaultInjectionRecoveryAndValidation(t *testing.T) {
	t.Parallel()
	shPath, extraPaths := findPOSIXShellForTest(t)

	setupIsolatedHost := func(t *testing.T, panelURL, sourceID, apiKey string, zeroBin []byte) (root, rootPOSIX, managePath, stateDir string, run func(args ...string) (string, error)) {
		t.Helper()
		root = t.TempDir()
		rootPOSIX = toPOSIXPath(root)
		stateDir = filepath.Join(root, "run", "mock-systemctl")
		_ = os.MkdirAll(stateDir, 0o755)
		systemctlPath := filepath.Join(root, "mock-systemctl.sh")
		if err := os.WriteFile(systemctlPath, makeMockSystemctlScript(toPOSIXPath(stateDir)), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(stateDir, "active"), []byte("1\n"), 0o600)
		_ = os.WriteFile(filepath.Join(stateDir, "enabled"), []byte("1\n"), 0o600)

		managePath = filepath.Join(root, "usr", "local", "sbin", "zboard-zero-manage")
		zeroPath := filepath.Join(root, "usr", "local", "bin", "zero")
		etcDir := filepath.Join(root, "etc", "zerodenet")
		genDir := filepath.Join(etcDir, "generations")
		v1Dir := filepath.Join(root, "var", "lib", "zerodenet", "maintenance", "v1")
		execDir := filepath.Join(root, "var", "lib", "zerodenet", "executor")
		for _, d := range []string{filepath.Dir(managePath), filepath.Dir(zeroPath), genDir, v1Dir, execDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(managePath, nodeinstall.Script, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(zeroPath, zeroBin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(etcDir, "current.json"), []byte(`{"version":"0.0.3"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(etcDir, "panel.env"), []byte(fmt.Sprintf("ZBOARD_PANEL_URL=%s\nZBOARD_SOURCE_ID=%s\n", panelURL, sourceID)), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(etcDir, "zero.env"), []byte(fmt.Sprintf("ZERO_PANEL_API_KEY=%s\n", apiKey)), 0o600); err != nil {
			t.Fatal(err)
		}
		run = func(args ...string) (string, error) {
			cmd := exec.Command(shPath, append([]string{toPOSIXPath(managePath)}, args...)...)
			base := os.Environ()
			filtered := make([]string, 0, len(base)+10)
			var origPath string
			for _, kv := range base {
				if strings.HasPrefix(strings.ToUpper(kv), "PATH=") {
					origPath = kv[5:]
					continue
				}
				filtered = append(filtered, kv)
			}
			if len(extraPaths) > 0 {
				origPath = strings.Join(extraPaths, string(os.PathListSeparator)) + string(os.PathListSeparator) + origPath
			}
			filtered = append(filtered,
				"PATH="+origPath,
				"ZERO_MANAGE_ROOT="+rootPOSIX,
				"ZERO_SYSTEMCTL_BIN="+toPOSIXPath(systemctlPath),
				"ZERO_SKIP_ROOT_CHECK=1",
				"ZERO_SKIP_PLATFORM_CHECK=1",
				"ZERO_CURL_INSECURE=1",
				"ZERO_VERIFY_TIMEOUT=2",
			)
			cmd.Env = filtered
			out, err := cmd.CombinedOutput()
			return string(out), err
		}
		return root, rootPOSIX, managePath, stateDir, run
	}

	countRestarts := func(stateDir string) int {
		raw, err := os.ReadFile(filepath.Join(stateDir, "log"))
		if err != nil {
			return 0
		}
		count := 0
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.TrimSpace(line) == "restart" {
				count++
			}
		}
		return count
	}

	// ------------------------------------------------------------------
	// Problem 1: Terminal receipt.json write failure -> NO premature panel
	// succeeded report, stage retained, retry succeeds with 0 extra restarts!
	// ------------------------------------------------------------------
	for _, fault := range []string{"receipt", "pending", "after_receipt"} {
		t.Run("TerminalWriteRecovery/"+fault, func(t *testing.T) {
			// Each failure uses a private host tree, TLS server and subprocess environment.
			t.Parallel()
			var planCalls atomic.Int32
			var succeededReports atomic.Int32
			var targetBin []byte
			var targetSHA string
			runtimeCfg := []byte(`{"version":"0.0.4"}`)
			cfgSum := sha256.Sum256(runtimeCfg)

			var srv *httptest.Server
			srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/plan"):
					planCalls.Add(1)
					writeEnvKV(w, [][2]string{
						{"OPERATION_ID", "42"},
						{"KIND", "kernel_update"},
						{"ACTION", "upgrade"},
						{"DESIRED_VERSION", "0.0.4"},
						{"DESIRED_SHA256", targetSHA},
						{"CONFIG_SHA256", hex.EncodeToString(cfgSum[:])},
						{"ARTIFACT_URL", srv.URL + "/api/zero/maintenance/operations/42/artifact"},
						{"RUNTIME_CONFIG_B64", encodeBase64ForTest(runtimeCfg)},
					})
				case strings.HasSuffix(r.URL.Path, "/artifact"):
					_, _ = w.Write(targetBin)
				case strings.HasSuffix(r.URL.Path, "/report"):
					body, _ := io.ReadAll(r.Body)
					if strings.Contains(string(body), "status=succeeded") {
						succeededReports.Add(1)
					}
					w.WriteHeader(http.StatusOK)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			root, rootPOSIX, _, stateDir, run := setupIsolatedHost(t, srv.URL, "node-42", "k-42", makeMockZeroBinary("0.0.3", false))
			v1Dir := filepath.Join(root, "var", "lib", "zerodenet", "maintenance", "v1")
			injectFlag := filepath.Join(root, "inject-receipt-fail-once")
			_ = os.WriteFile(injectFlag, []byte(fault), 0o600)

			// Inject a deterministic fault wrapper for `mv` that fails ONLY when
			// replacing `receipt.json` with a terminal state (`succeeded`) while
			// `inject-receipt-fail-once` is present! This cleanly reproduces an
			// atomic rename failure during terminal receipt persistence on both
			// Linux and Windows POSIX shells without modifying production code.
			faultBinDir := filepath.Join(root, "fault-bin")
			_ = os.MkdirAll(faultBinDir, 0o755)
			realMV := "/usr/bin/mv"
			if _, err := os.Stat(`C:\Program Files\Git\usr\bin\mv.exe`); err == nil {
				realMV = "/c/Program Files/Git/usr/bin/mv"
			} else if p, err := exec.LookPath("mv"); err == nil {
				realMV = toPOSIXPath(p)
			}
			mvWrapper := fmt.Sprintf(`#!/bin/sh
flag="%s/inject-receipt-fail-once"
if [ -f "$flag" ]; then
  last=""
  prev=""
  for a in "$@"; do
    prev="$last"
    last="$a"
  done
  case "$last" in
    */pending-report.env)
      if [ "$(cat "$flag")" = pending ]; then
        rm -f "$flag"
        exit 1
      fi
      ;;
    */receipt.json)
      if [ -r "$prev" ] && grep -q '"state":"succeeded"' "$prev" 2>/dev/null; then
        mode="$(cat "$flag")"
        rm -f "$flag"
        if [ "$mode" = after_receipt ]; then
          # Simulate an ambiguous rename result after the terminal file landed.
          "%s" "$@" || exit 1
        fi
        exit 1
      fi
      ;;
  esac
fi
exec "%s" "$@"
`, rootPOSIX, realMV, realMV)
			if err := os.WriteFile(filepath.Join(faultBinDir, "mv"), []byte(mvWrapper), 0o755); err != nil {
				t.Fatal(err)
			}
			runWithFaultMV := func(args ...string) (string, error) {
				quotedArgs := make([]string, 0, len(args))
				for _, a := range args {
					quotedArgs = append(quotedArgs, shellQuote(a))
				}
				inline := fmt.Sprintf("PATH=%s:\"$PATH\" exec sh %s %s",
					shellQuote(toPOSIXPath(faultBinDir)),
					shellQuote(toPOSIXPath(filepath.Join(root, "usr", "local", "sbin", "zboard-zero-manage"))),
					strings.Join(quotedArgs, " "),
				)
				cmd := exec.Command(shPath, "-c", inline)
				base := os.Environ()
				filtered := make([]string, 0, len(base)+10)
				var origPath string
				for _, kv := range base {
					if strings.HasPrefix(strings.ToUpper(kv), "PATH=") {
						origPath = kv[5:]
						continue
					}
					filtered = append(filtered, kv)
				}
				if len(extraPaths) > 0 {
					origPath = strings.Join(extraPaths, string(os.PathListSeparator)) + string(os.PathListSeparator) + origPath
				}
				filtered = append(filtered,
					"PATH="+origPath,
					"ZERO_MANAGE_ROOT="+rootPOSIX,
					"ZERO_SYSTEMCTL_BIN="+toPOSIXPath(filepath.Join(root, "mock-systemctl.sh")),
					"ZERO_SKIP_ROOT_CHECK=1",
					"ZERO_SKIP_PLATFORM_CHECK=1",
					"ZERO_CURL_INSECURE=1",
					"ZERO_VERIFY_TIMEOUT=2",
				)
				cmd.Env = filtered
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			_ = run

			targetBin = makeMockZeroBinary("0.0.4", false)
			sum := sha256.Sum256(targetBin)
			targetSHA = hex.EncodeToString(sum[:])

			_ = os.WriteFile(filepath.Join(v1Dir, "request.json"), []byte(`{"operation_id":"42","kind":"kernel_update"}`+"\n"), 0o600)

			// Attempt 1: binary switches & restarts once, then terminal receipt write fails!
			out1, err1 := runWithFaultMV("process-handoff")
			if err1 == nil {
				t.Fatalf("expected attempt 1 to fail when receipt.json write is blocked; output:\n%s", out1)
			}
			if got := countRestarts(stateDir); got != 1 {
				t.Fatalf("expected exactly 1 restart after attempt 1, got %d", got)
			}
			if got := succeededReports.Load(); got != 0 {
				t.Fatalf("panel MUST NOT receive succeeded before receipt.json is durably persisted (got %d)", got)
			}
			rec1, _ := os.ReadFile(filepath.Join(v1Dir, "receipt.json"))
			wantState := "running"
			if fault == "after_receipt" {
				wantState = "succeeded"
			}
			if !strings.Contains(string(rec1), `"state":"`+wantState+`"`) {
				t.Fatalf("expected receipt.json state %s, got: %s", wantState, string(rec1))
			}
			stageRecPath := filepath.Join(root, "var", "lib", "zerodenet", "executor", "stage-42.env")
			pending, err := os.ReadFile(filepath.Join(filepath.Dir(stageRecPath), "pending-report.env"))
			if fault == "pending" {
				if !os.IsNotExist(err) {
					t.Fatal("failed pending write unexpectedly visible")
				}
			} else if err != nil || !strings.Contains(string(pending), "INSTALLED_SHA256="+targetSHA) || !strings.Contains(string(pending), "STATUS=succeeded") {
				t.Fatalf("expected complete write-ahead report, got %s %v", pending, err)
			}
			stageRaw, err := os.ReadFile(stageRecPath)
			if err != nil || !strings.Contains(string(stageRaw), "STAGE=activated") {
				t.Fatalf("expected stage-42.env to retain STAGE=activated after receipt failure, got err=%v content=%q", err, string(stageRaw))
			}

			// Retry process-handoff (fault flag already consumed -> mv now succeeds!).
			planCallsBeforeRetry := planCalls.Load()

			out2, err2 := runWithFaultMV("process-handoff")
			if err2 != nil {
				t.Fatalf("expected retry to finalize cleanly without re-switching, got err=%v\n%s", err2, out2)
			}
			if got := countRestarts(stateDir); got != 1 {
				t.Fatalf("duplicate trigger MUST NOT restart Zero a second time (got %d restarts)", got)
			}
			if planCalls.Load() != planCallsBeforeRetry {
				t.Fatalf("retry from STAGE=activated MUST NOT re-fetch remote /plan (before=%d after=%d)", planCallsBeforeRetry, planCalls.Load())
			}
			rec2, _ := os.ReadFile(filepath.Join(v1Dir, "receipt.json"))
			if !strings.Contains(string(rec2), `"state":"succeeded"`) {
				t.Fatalf("expected receipt.json to become succeeded on retry, got: %s", string(rec2))
			}
			if _, statErr := os.Stat(stageRecPath); !os.IsNotExist(statErr) {
				t.Fatalf("expected stage-42.env to be removed only after succeeded receipt persisted")
			}
			if got := succeededReports.Load(); got != 1 {
				t.Fatalf("expected exactly 1 succeeded report after receipt persisted, got %d", got)
			}
		})
	}

	// ------------------------------------------------------------------
	// Problem 2: Offline recovery from STAGE=switched and STAGE=rolling_back
	// MUST recover locally without touching panel and NEVER write `failed`!
	// ------------------------------------------------------------------
	t.Run("Problem2_OfflineRecoveryFromSwitchedAndRollingBack", func(t *testing.T) {
		// Case A: STAGE=switched + healthy target binary + panel completely offline!
		bin004 := makeMockZeroBinary("0.0.4", false)
		sum004 := sha256.Sum256(bin004)
		sha004 := hex.EncodeToString(sum004[:])

		rootA, _, _, _, runA := setupIsolatedHost(t, "https://127.0.0.1:1", "node-99", "offline-key", bin004)
		v1DirA := filepath.Join(rootA, "var", "lib", "zerodenet", "maintenance", "v1")
		execDirA := filepath.Join(rootA, "var", "lib", "zerodenet", "executor")
		_ = os.WriteFile(filepath.Join(v1DirA, "request.json"), []byte(`{"operation_id":"42","kind":"kernel_update"}`+"\n"), 0o600)
		_ = os.WriteFile(filepath.Join(v1DirA, "receipt.json"), []byte(`{"operation_id":"42","kind":"kernel_update","state":"running"}`+"\n"), 0o600)
		_ = os.WriteFile(filepath.Join(execDirA, "stage-42.env"), []byte(fmt.Sprintf("STAGE=switched\nACTION=upgrade\nTARGET_SHA=%s\nTARGET_VERSION=0.0.4\n", sha004)), 0o600)

		if out, err := runA("process-handoff"); err != nil {
			t.Fatalf("offline recovery from STAGE=switched should succeed locally, got err=%v\n%s", err, out)
		}
		recA, _ := os.ReadFile(filepath.Join(v1DirA, "receipt.json"))
		if !strings.Contains(string(recA), `"state":"succeeded"`) {
			t.Fatalf("expected offline STAGE=switched recovery to write succeeded (NEVER failed), got: %s", string(recA))
		}
		pendingA, _ := os.ReadFile(filepath.Join(execDirA, "pending-report.env"))
		if !strings.Contains(string(pendingA), "STATUS=succeeded") {
			t.Fatalf("expected pending-report.env to queue STATUS=succeeded while offline, got: %s", string(pendingA))
		}

		// Case B: STAGE=rolling_back + valid backup + panel completely offline!
		for _, stage := range []string{"rolling_back", "switching", "switched"} {
			t.Run(stage, func(t *testing.T) {
				binOld := makeMockZeroBinary("0.0.3", false)
				binBroken := makeMockZeroBinary("0.0.4", false)
				// A healthy process with the wrong build must never confirm the candidate.
				binBroken = []byte(strings.ReplaceAll(string(binBroken), `"engine_build_id":"0.0.4"`, `"engine_build_id":"0.0.3"`))
				rootB, _, _, _, runB := setupIsolatedHost(t, "https://127.0.0.1:1", "node-99", "offline-key", binBroken)
				v1DirB := filepath.Join(rootB, "var", "lib", "zerodenet", "maintenance", "v1")
				execDirB := filepath.Join(rootB, "var", "lib", "zerodenet", "executor")
				backupDirB := filepath.Join(rootB, "var", "lib", "zerodenet", "backups", "43")
				_ = os.MkdirAll(backupDirB, 0o700)
				_ = os.WriteFile(filepath.Join(backupDirB, "zero"), binOld, 0o755)
				_ = os.WriteFile(filepath.Join(backupDirB, "current.json"), []byte(`{"version":"0.0.3"}`), 0o600)
				_ = os.WriteFile(filepath.Join(backupDirB, "old_config_kind"), []byte("file\n"), 0o600)
				_ = os.WriteFile(filepath.Join(backupDirB, "old_link"), []byte("\n"), 0o600)
				_ = os.WriteFile(filepath.Join(backupDirB, "had_bin"), []byte("1\n"), 0o600)
				_ = os.WriteFile(filepath.Join(backupDirB, "had_env"), []byte("0\n"), 0o600)
				_ = os.WriteFile(filepath.Join(backupDirB, "had_service"), []byte("0\n"), 0o600)
				_ = os.WriteFile(filepath.Join(backupDirB, "old_active"), []byte("1\n"), 0o600)
				_ = os.WriteFile(filepath.Join(backupDirB, "old_enabled"), []byte("1\n"), 0o600)
				_ = os.WriteFile(filepath.Join(v1DirB, "request.json"), []byte(`{"operation_id":"43","kind":"kernel_update"}`+"\n"), 0o600)
				_ = os.WriteFile(filepath.Join(v1DirB, "receipt.json"), []byte(`{"operation_id":"43","kind":"kernel_update","state":"running"}`+"\n"), 0o600)
				_ = os.WriteFile(filepath.Join(execDirB, "stage-43.env"), []byte("STAGE="+stage+"\nACTION=upgrade\n"), 0o600)

				// Rollback completes cleanly -> returns non-zero (upgrade rolled back), receipt MUST be `rolled_back` (NEVER `failed`)!
				_, _ = runB("process-handoff")
				recB, _ := os.ReadFile(filepath.Join(v1DirB, "receipt.json"))
				if !strings.Contains(string(recB), `"state":"rolled_back"`) {
					t.Fatalf("expected offline STAGE=rolling_back recovery to write rolled_back (NEVER failed), got: %s", string(recB))
				}
				pendingB, _ := os.ReadFile(filepath.Join(execDirB, "pending-report.env"))
				if !strings.Contains(string(pendingB), "STATUS=rolled_back") {
					t.Fatalf("expected pending-report.env to queue STATUS=rolled_back while offline, got: %s", string(pendingB))
				}
			})
		}
	})

	// ------------------------------------------------------------------
	// Problem 6: Corrupt receipt.json or ahead receipt.json (44 > 42)
	// MUST be strictly refused with original evidence preserved untouched!
	// ------------------------------------------------------------------
	t.Run("Problem6_RefusesCorruptAndAheadReceipt", func(t *testing.T) {
		var planHits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			planHits.Add(1)
			http.Error(w, "should never be called", http.StatusInternalServerError)
		}))
		defer srv.Close()

		root, _, _, _, run := setupIsolatedHost(t, srv.URL, "node-6", "key-6", makeMockZeroBinary("0.0.3", false))
		v1Dir := filepath.Join(root, "var", "lib", "zerodenet", "maintenance", "v1")
		_ = os.WriteFile(filepath.Join(v1Dir, "request.json"), []byte(`{"operation_id":"42","kind":"kernel_update"}`+"\n"), 0o600)

		// Case A: corrupt receipt.json
		corruptContent := `{corrupt-not-valid`
		_ = os.WriteFile(filepath.Join(v1Dir, "receipt.json"), []byte(corruptContent), 0o600)
		if out, err := run("process-handoff"); err == nil {
			t.Fatalf("expected corrupt receipt.json to be refused, got exit 0:\n%s", out)
		}
		gotCorrupt, _ := os.ReadFile(filepath.Join(v1Dir, "receipt.json"))
		if string(gotCorrupt) != corruptContent {
			t.Fatalf("corrupt receipt.json MUST NOT be overwritten; got %q", string(gotCorrupt))
		}

		// Case B: ahead receipt.json (op 44 > request 42)
		aheadContent := `{"operation_id":"44","kind":"kernel_update","state":"succeeded"}` + "\n"
		_ = os.WriteFile(filepath.Join(v1Dir, "receipt.json"), []byte(aheadContent), 0o600)
		if out, err := run("process-handoff"); err == nil {
			t.Fatalf("expected ahead receipt.json (44 > 42) to be refused, got exit 0:\n%s", out)
		}
		gotAhead, _ := os.ReadFile(filepath.Join(v1Dir, "receipt.json"))
		if string(gotAhead) != aheadContent {
			t.Fatalf("ahead receipt.json (44) MUST NOT be overwritten by op 42; got %q", string(gotAhead))
		}
		for _, bad := range []struct{ request, receipt string }{
			{"42", `{"operation_id":"42","kind":"kernel_update","state":"running",}`},
			{"42", `{"operation_id":"42","kind":"kernel_update","state":"rollback_failed","state":"running"}`},
			{"42", `{"operation_id":"42","kind":"kernel_update","state":"running","unknown":true}`},
			{"18446744073709551614", `{"operation_id":"18446744073709551615","kind":"kernel_update","state":"running"}`},
			{"18446744073709551616", `{"operation_id":"42","kind":"kernel_update","state":"succeeded"}`},
		} {
			if err := os.WriteFile(filepath.Join(v1Dir, "request.json"), []byte(fmt.Sprintf(`{"operation_id":"%s","kind":"kernel_update"}`, bad.request)), 0600); err != nil {
				t.Fatal(err)
			}
			receipt := filepath.Join(v1Dir, "receipt.json")
			if err := os.WriteFile(receipt, []byte(bad.receipt), 0600); err != nil {
				t.Fatal(err)
			}
			if out, err := run("process-handoff"); err == nil {
				t.Fatalf("accepted corrupt or ahead receipt %s: %s", bad.receipt, out)
			}
			if got, err := os.ReadFile(receipt); err != nil || string(got) != bad.receipt {
				t.Fatalf("receipt modified: %s %v", got, err)
			}
		}
		if planHits.Load() != 0 {
			t.Fatalf("executor MUST NOT fetch /plan when handoff state is corrupt or ahead (got %d hits)", planHits.Load())
		}
	})

	// ------------------------------------------------------------------
	// Problem 7: repair-confirm refuses missing receipt & false-positive exit-0
	// JSON status, and succeeds only with real rollback_failed + healthy JSON!
	// ------------------------------------------------------------------
	t.Run("Problem7_RepairConfirmRequiresEvidenceAndRealHealthJSON", func(t *testing.T) {
		root, _, _, _, run := setupIsolatedHost(t, "https://127.0.0.1:1", "node-7", "key-7", makeMockZeroBinary("0.0.3", false))
		v1Dir := filepath.Join(root, "var", "lib", "zerodenet", "maintenance", "v1")

		// Case A: missing request.json & receipt.json -> MUST fail!
		outA, errA := run("repair-confirm")
		if errA == nil || strings.Contains(outA, "ZBOARD_REPAIR_CONFIRMED=1") {
			t.Fatalf("repair-confirm MUST fail when request/receipt are missing; err=%v out=%s", errA, outA)
		}

		// Case B: rollback_failed receipt exists, but zero health returns exit 0 with {"ok":false}!
		_ = os.WriteFile(filepath.Join(v1Dir, "request.json"), []byte(`{"operation_id":"42","kind":"kernel_update"}`+"\n"), 0o600)
		_ = os.WriteFile(filepath.Join(v1Dir, "receipt.json"), []byte(`{"operation_id":"42","kind":"kernel_update","state":"rollback_failed"}`+"\n"), 0o600)
		unhealthyExitZero := []byte(`#!/bin/sh
case "$1" in
  build_info) printf 'build_id: 0.0.3\n' ;;
  validate) exit 0 ;;
  health) printf '{"ok":false,"healthy":false}\n'; exit 0 ;;
esac
exit 0
`)
		_ = os.WriteFile(filepath.Join(root, "usr", "local", "bin", "zero"), unhealthyExitZero, 0o755)
		outB, errB := run("repair-confirm", "42")
		if errB == nil || strings.Contains(outB, "ZBOARD_REPAIR_CONFIRMED=1") {
			t.Fatalf("repair-confirm MUST fail when zero health --json reports ok=false despite exit 0; err=%v out=%s", errB, outB)
		}

		// Case C: restore real healthy zero binary -> repair-confirm succeeds, unlocks receipt, writes audit log!
		_ = os.WriteFile(filepath.Join(root, "usr", "local", "bin", "zero"), makeMockZeroBinary("0.0.3", false), 0o755)
		outC, errC := run("repair-confirm", "42")
		if errC != nil || !strings.Contains(outC, "ZBOARD_REPAIR_CONFIRMED=1") {
			t.Fatalf("expected repair-confirm to succeed with valid rollback_failed receipt + healthy Zero; err=%v out=%s", errC, outC)
		}
		recC, _ := os.ReadFile(filepath.Join(v1Dir, "receipt.json"))
		if !strings.Contains(string(recC), `"state":"rolled_back"`) {
			t.Fatalf("expected receipt.json to transition rollback_failed -> rolled_back, got: %s", string(recC))
		}
		auditRaw, err := os.ReadFile(filepath.Join(root, "var", "lib", "zerodenet", "executor", "repair-audit.log"))
		if err != nil || !strings.Contains(string(auditRaw), "binary_sha256=") || !strings.Contains(string(auditRaw), "config_sha256=") {
			t.Fatalf("expected repair-audit.log to record version + binary_sha256 + config_sha256, got err=%v content=%q", err, string(auditRaw))
		}
	})
}

func encodeBase64ForTest(raw []byte) string {
	const table = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var out strings.Builder
	for i := 0; i < len(raw); i += 3 {
		var b [3]byte
		n := copy(b[:], raw[i:])
		out.WriteByte(table[b[0]>>2])
		out.WriteByte(table[((b[0]&0x03)<<4)|(b[1]>>4)])
		if n > 1 {
			out.WriteByte(table[((b[1]&0x0f)<<2)|(b[2]>>6)])
		} else {
			out.WriteByte('=')
		}
		if n > 2 {
			out.WriteByte(table[b[2]&0x3f])
		} else {
			out.WriteByte('=')
		}
	}
	return out.String()
}

// ---------------------------------------------------------------------------
// Multi-Kernel End-to-End Runtime Dispatch Test (Node A zero vs Node B
// mock-file-ssh vs Node C unregistered xray)
// ---------------------------------------------------------------------------

type mockFileSSHDriver struct {
	probeCalls   int
	resolveCalls int
	installCalls int
}

func (d *mockFileSSHDriver) Implementation() string { return "mock-file-ssh" }
func (d *mockFileSSHDriver) Policy() network.KernelPolicy {
	return network.GenericFileSSHPolicy{Name: "mock-file-ssh", SupportedArches: []string{"amd64", "arm64"}, RequireSystemd: false}
}
func (d *mockFileSSHDriver) ValidateProbeTarget(context.Context, model.Node) error { return nil }
func (d *mockFileSSHDriver) Probe(context.Context, model.Node) (network.KernelProbe, error) {
	d.probeCalls++
	return network.KernelProbe{
		Implementation:  "mock-file-ssh",
		OperatingSystem: "alpine 3.20",
		Architecture:    "arm64",
		Libc:            "musl",
		Systemd:         false,
		Installed:       false,
	}, nil
}
func (d *mockFileSSHDriver) PrepareReconciliation(_ context.Context, _ model.Node, _ string) (network.PreparedKernelReconciliation, error) {
	return mockFileSSHPreparedAdapter{driver: d}, nil
}
func (d *mockFileSSHDriver) KernelPolicy() network.KernelPolicy { return d.Policy() }
func (d *mockFileSSHDriver) ProbeReconcile(ctx context.Context) (network.KernelProbe, error) {
	return d.Probe(ctx, model.Node{})
}
func (d *mockFileSSHDriver) ResolveRelease(_ context.Context, _ network.KernelProbe, version string) (network.PreparedKernelRelease, error) {
	d.resolveCalls++
	return &mockFileSSHRelease{driver: d, version: version}, nil
}

type mockFileSSHPreparedAdapter struct {
	driver *mockFileSSHDriver
}

func (a mockFileSSHPreparedAdapter) KernelPolicy() network.KernelPolicy { return a.driver.Policy() }
func (a mockFileSSHPreparedAdapter) Probe(ctx context.Context) (network.KernelProbe, error) {
	return a.driver.Probe(ctx, model.Node{})
}
func (a mockFileSSHPreparedAdapter) ResolveRelease(ctx context.Context, probe network.KernelProbe, version string) (network.PreparedKernelRelease, error) {
	return a.driver.ResolveRelease(ctx, probe, version)
}

type mockFileSSHDriverWrapper struct {
	*mockFileSSHDriver
}

func (w mockFileSSHDriverWrapper) PrepareReconciliation(_ context.Context, _ model.Node, _ string) (network.PreparedKernelReconciliation, error) {
	return mockFileSSHPreparedAdapter{driver: w.mockFileSSHDriver}, nil
}

type mockFileSSHRelease struct {
	driver  *mockFileSSHDriver
	version string
}

func (r *mockFileSSHRelease) Descriptor() network.KernelRelease {
	return network.KernelRelease{
		Version:        r.version,
		ArtifactURL:    fmt.Sprintf("https://artifacts.example/mock-file-ssh-%s-linux-arm64.tar.gz", r.version),
		ArtifactSHA256: strings.Repeat("f", 64),
		ArtifactSize:   2048,
	}
}
func (r *mockFileSSHRelease) PrepareActivation(context.Context) (network.PreparedKernelActivation, error) {
	// Notice: mockFileSSHActivation does NOT implement KernelConnectorActivation!
	return &mockFileSSHActivation{driver: r.driver, version: r.version}, nil
}

type mockFileSSHActivation struct {
	driver  *mockFileSSHDriver
	version string
}

func (a *mockFileSSHActivation) ConfigSHA256() string { return strings.Repeat("e", 64) }
func (a *mockFileSSHActivation) Materialize(context.Context) (network.PreparedKernelMaterialization, error) {
	return &mockFileSSHMaterialization{driver: a.driver}, nil
}
func (a *mockFileSSHActivation) Verify(context.Context, string) (network.KernelProbe, error) {
	return network.KernelProbe{
		Implementation:  "mock-file-ssh",
		OperatingSystem: "alpine 3.20",
		Architecture:    "arm64",
		Libc:            "musl",
		Systemd:         false,
		Installed:       true,
		Version:         a.version,
		BinarySHA256:    strings.Repeat("d", 64),
		ConfigSHA256:    strings.Repeat("e", 64),
		ServiceStatus:   "active",
		ControlStatus:   "unsupported",
		SSHVerified:     true,
	}, nil
}

type mockFileSSHMaterialization struct {
	driver *mockFileSSHDriver
}

func (m *mockFileSSHMaterialization) BinarySHA256() string { return strings.Repeat("d", 64) }
func (m *mockFileSSHMaterialization) Install(context.Context, uint) error {
	m.driver.installCalls++
	return nil
}
func (m *mockFileSSHMaterialization) Rollback(context.Context, uint) error { return nil }

func TestMultiKernelEndToEndRuntimeDispatchAndZeroFallbackGuard(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	setupTestNativeArtifact(t, h, "0.0.3", makeMockZeroBinary("0.0.3", false))

	mockDriver := &mockFileSSHDriver{}
	h.RegisterKernelDriver(mockFileSSHDriverWrapper{mockFileSSHDriver: mockDriver})

	encSSH, _ := h.credentialCipher.Encrypt("ssh-secret")
	now := time.Now().UTC()
	makeNode := func(name, cfg string) model.Node {
		n := model.Node{
			Name: name, Region: "SG", Address: "203.0.113.90", Config: cfg,
			IsEnabled: true, LifecycleStatus: "active",
			SSHHost: "203.0.113.90", SSHPort: 22, SSHUser: "root",
			SSHAuthMethod: sshAuthPassword, SSHPwd: encSSH, SSHPrivilegeMode: sshPrivilegeNone,
			SSHHostKeyFingerprint: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", SSHVerifiedAt: &now,
		}
		if err := h.db.Create(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}

	nodeZero := makeNode("node-a-zero", `{"kernel_impl":"zero"}`)
	nodeMock := makeNode("node-b-mock-file-ssh", `{"kernel_impl":"mock-file-ssh"}`)
	nodeXray := makeNode("node-c-xray-unregistered", `{"kernel_impl":"xray"}`)

	getDetail := func(nodeID uint) nodeDetailItem {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d", nodeID), nil)
		req.Header.Set("Authorization", "Bearer "+f.token)
		w := httptest.NewRecorder()
		h.NodeDetailHandler(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("NodeDetailHandler(%d) returned %d: %s", nodeID, w.Code, w.Body.String())
		}
		var env struct {
			Data nodeDetailItem `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		return env.Data
	}

	// 1. Node A (zero): exposes Zero capabilities and resolves Zero artifact.
	detailA := getDetail(nodeZero.ID)
	if detailA.KernelImpl != "zero" || detailA.ManagementCapabilities == nil ||
		!detailA.ManagementCapabilities.KernelDriverSupported ||
		!detailA.ManagementCapabilities.KernelCapabilities.SupportsConnector {
		t.Fatalf("unexpected Node A detail: %+v", detailA)
	}
	prepA, err := h.PrepareKernelReconciliation(t.Context(), nodeZero.ID)
	if err != nil {
		t.Fatalf("PrepareKernelReconciliation(zero) failed: %v", err)
	}
	relA, err := prepA.ResolveRelease(t.Context(), network.KernelProbe{Architecture: "x86_64", Libc: "musl", Systemd: true}, "0.0.3")
	if err != nil || !strings.Contains(relA.Descriptor().ArtifactURL, "zero-") {
		t.Fatalf("expected Node A to resolve Zero artifact, got rel=%+v err=%v", relA, err)
	}

	// 2. Node B (mock-file-ssh): NO Connector capability, NO Zero artifact, runs FULL real Detect + Reconcile pipeline!
	detailB := getDetail(nodeMock.ID)
	if detailB.KernelImpl != "mock-file-ssh" || detailB.ManagementCapabilities == nil ||
		!detailB.ManagementCapabilities.KernelDriverSupported ||
		detailB.ManagementCapabilities.KernelCapabilities.SupportsConnector {
		t.Fatalf("unexpected Node B detail: %+v", detailB)
	}
	prepB, err := h.PrepareKernelReconciliation(t.Context(), nodeMock.ID)
	if err != nil {
		t.Fatalf("PrepareKernelReconciliation(mock-file-ssh) failed: %v", err)
	}
	relB, err := prepB.ResolveRelease(t.Context(), network.KernelProbe{Architecture: "arm64", Systemd: false}, "1.2.3")
	if err != nil || !strings.Contains(relB.Descriptor().ArtifactURL, "mock-file-ssh-1.2.3") || strings.Contains(relB.Descriptor().ArtifactURL, "zero") {
		t.Fatalf("Node B MUST resolve mock-file-ssh release (NOT Zero!), got desc=%+v err=%v", relB.Descriptor(), err)
	}
	detectB, err := h.services.KernelDetection(h, true).Detect(t.Context(), network.KernelDetectionRequest{NodeID: nodeMock.ID, ActorID: 1})
	if err != nil || detectB.State.Status != "not_installed" {
		t.Fatalf("Node B real Detect failed (arm64 without systemd must be supported by mock-file-ssh): state=%+v err=%v", detectB.State, err)
	}
	reconcileB, err := h.services.KernelReconciliation(h).Reconcile(t.Context(), network.KernelReconciliationRequest{NodeID: nodeMock.ID, ActorID: 1, Version: "1.2.3"})
	if err != nil || !reconcileB.Changed || reconcileB.Operation.Status != "succeeded" || reconcileB.State.InstalledVersion != "1.2.3" {
		t.Fatalf("Node B real Reconcile failed: res=%+v err=%v", reconcileB, err)
	}
	if mockDriver.installCalls != 1 {
		t.Fatalf("expected mock-file-ssh driver Install to be invoked once, got %d", mockDriver.installCalls)
	}

	// 3. Node C (unregistered xray): NEVER silently falls back to Zero anywhere!
	detailC := getDetail(nodeXray.ID)
	if detailC.KernelImpl != "xray" || detailC.ManagementCapabilities == nil ||
		detailC.ManagementCapabilities.KernelDriverSupported ||
		detailC.ManagementCapabilities.KernelCapabilities.SupportsConnector {
		t.Fatalf("unexpected Node C detail: %+v", detailC)
	}
	if _, err := h.PrepareKernelReconciliation(t.Context(), nodeXray.ID); !errors.Is(err, ErrKernelDriverUnsupported) {
		t.Fatalf("expected ErrKernelDriverUnsupported on PrepareKernelReconciliation(xray), got: %v", err)
	}
	if _, err := h.ProbeKernel(t.Context(), nodeXray.ID); !errors.Is(err, ErrKernelDriverUnsupported) {
		t.Fatalf("expected ErrKernelDriverUnsupported on ProbeKernel(xray), got: %v", err)
	}
	if _, _, err := h.publishNodeConfigForNode(t.Context(), nodeXray.ID, 0, 1); !errors.Is(err, ErrKernelDriverUnsupported) {
		t.Fatalf("expected ErrKernelDriverUnsupported on publishNodeConfigForNode(xray), got: %v", err)
	}
	bsReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/bootstrap-token", nodeXray.ID), bytes.NewBufferString(`{"version":"0.0.3"}`))
	bsReq.Header.Set("Authorization", "Bearer "+f.token)
	bsW := httptest.NewRecorder()
	h.NodeBootstrapTokenHandler(bsW, bsReq)
	if bsW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting Zero bootstrap on xray node, got %d: %s", bsW.Code, bsW.Body.String())
	}
	rbReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/kernel/rollback", nodeXray.ID), nil)
	rbReq.Header.Set("Authorization", "Bearer "+f.token)
	rbW := httptest.NewRecorder()
	h.NodeKernelRollbackAsyncHandler(rbW, rbReq)
	if rbW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting Zero rollback on xray node, got %d: %s", rbW.Code, rbW.Body.String())
	}
}

// A reconnect can race the original worker after the HTTP receipt has arrived
// but before that worker has committed its result. Recovery must not take over
// until the worker exits, even when a durable terminal receipt already exists.
func TestMaintenanceReconnectLeavesActiveWorkerInCharge(t *testing.T) {
	h := newOrderFixture(t).h
	h.zeroArtifactDir = t.TempDir()
	node := model.Node{Name: "reconnect", Region: "SG", Address: "192.0.2.8", Config: "{}", IsEnabled: true}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	op := model.NodeOperation{NodeID: node.ID, OperationType: "upgrade", Status: "running", Phase: "maintenance_accepted"}
	if err := h.db.Create(&op).Error; err != nil {
		t.Fatal(err)
	}
	ch, unsubscribe := h.maintenanceReports().Subscribe(op.ID)
	report := nodeMaintenanceReport{OperationID: op.ID, NodeID: node.ID, Status: zeroadapter.MaintenanceStatusFailed, Error: "installer failed", ReportedAt: time.Now().UTC()}
	if err := h.saveMaintenanceReceipt(report); err != nil {
		t.Fatal(err)
	}
	if !h.maintenanceReports().Record(report) || (<-ch).Status != report.Status {
		t.Fatal("receipt did not reach the active worker")
	}
	check := func(want string) {
		t.Helper()
		if err := h.reconcilePendingMaintenanceForNode(t.Context(), node.ID); err != nil {
			t.Fatal(err)
		}
		var stored model.NodeOperation
		if err := h.db.First(&stored, op.ID).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Status != want {
			t.Fatalf("after reconnect got %s, want %s", stored.Status, want)
		}
	}
	check("running")
	unsubscribe()
	check("failed")
}
