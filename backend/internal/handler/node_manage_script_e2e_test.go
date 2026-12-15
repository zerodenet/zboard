package handler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func findPOSIXShellForTest(t *testing.T) (string, []string) {
	t.Helper()
	var shPath string
	var extraPaths []string
	if runtime.GOOS == "windows" {
		for _, candidate := range []string{
			`C:\Program Files\Git\bin\sh.exe`,
			`C:\Program Files\Git\usr\bin\sh.exe`,
		} {
			if _, err := os.Stat(candidate); err == nil {
				shPath = candidate
				extraPaths = []string{
					`C:\Program Files\Git\mingw64\bin`,
					`C:\Program Files\Git\usr\bin`,
					`C:\Program Files\Git\bin`,
				}
				break
			}
		}
	}
	if shPath == "" {
		if p, err := exec.LookPath("sh"); err == nil {
			shPath = p
		}
	}
	if shPath == "" {
		t.Skip("POSIX sh is not available in this test environment")
	}
	return shPath, extraPaths
}

func toPOSIXPath(p string) string {
	slash := filepath.ToSlash(p)
	if runtime.GOOS == "windows" && len(slash) >= 2 && slash[1] == ':' {
		drive := strings.ToLower(string(slash[0]))
		return "/" + drive + slash[2:]
	}
	return slash
}

func makeMockZeroBinary(version string, failHealth bool) []byte {
	statusExit := "0"
	statusOut := fmt.Sprintf(`{"ok":true,"version":"%s"}`, version)
	if failHealth {
		statusExit = "1"
		statusOut = `{"ok":false,"error":"simulated crash after restart"}`
	}
	return []byte(fmt.Sprintf(`#!/bin/sh
case "$1" in
  build_info)
    printf 'build_id: %s\n'
    printf 'features: status-api,connector\n'
    ;;
  validate)
    [ -r "$2" ] || exit 1
    exit 0
    ;;
  status)
    printf '%s\n'
    exit %s
    ;;
  *)
    exit 0
    ;;
esac
`, version, statusOut, statusExit))
}

func makeMockSystemctlScript(stateDir string) []byte {
	return []byte(fmt.Sprintf(`#!/bin/sh
STATE_DIR="%s"
mkdir -p "$STATE_DIR"
cmd="${1:-}"
shift || true
case "$cmd" in
  daemon-reload)
    printf 'reloaded\n' >> "$STATE_DIR/log"
    exit 0
    ;;
  enable)
    printf '1\n' > "$STATE_DIR/enabled"
    exit 0
    ;;
  disable)
    printf '0\n' > "$STATE_DIR/enabled"
    exit 0
    ;;
  is-enabled)
    [ -f "$STATE_DIR/enabled" ] && [ "$(cat "$STATE_DIR/enabled")" = "1" ]
    exit $?
    ;;
  stop)
    printf '0\n' > "$STATE_DIR/active"
    printf 'stop\n' >> "$STATE_DIR/log"
    exit 0
    ;;
  restart|start)
    # Explicitly simulate zero.service stopping before starting new binary.
    printf '0\n' > "$STATE_DIR/active"
    printf 'restart\n' >> "$STATE_DIR/log"
    printf '1\n' > "$STATE_DIR/active"
    exit 0
    ;;
  is-active)
    [ -f "$STATE_DIR/active" ] && [ "$(cat "$STATE_DIR/active")" = "1" ]
    exit $?
    ;;
  *)
    exit 0
    ;;
esac
`, stateDir))
}

// TestZeroNodeManageScriptFullLifecycleE2E executes the real embedded POSIX
// zero-node-manage.sh script against a live ZBoard HTTP server in an isolated
// root filesystem, verifying:
//  1. One-line bootstrap install (`GET /api/zero/bootstrap/script` | sh)
//  2. Single-use token enforcement
//  3. Reverse control-link upgrade (`zboard-zero-manage maintain <op_id>`)
//  4. Idempotent duplicate maintenance replay
//  5. Automatic rollback when the upgraded binary fails health checks
//  6. Explicit rollback via maintenance plan (`action=rollback`)
func TestZeroNodeManageScriptFullLifecycleE2E(t *testing.T) {
	shPath, extraPaths := findPOSIXShellForTest(t)

	f := newOrderFixture(t)
	h := f.h
	adminToken := f.token

	// Wire a real live HTTP server exposing bootstrap + maintenance + admin endpoints.
	mux := http.NewServeMux()
	mux.HandleFunc("/api/zero/bootstrap/script", h.ZeroBootstrapScriptHandler)
	mux.HandleFunc("/api/zero/bootstrap/redeem", h.ZeroBootstrapRedeemHandler)
	mux.HandleFunc("/api/zero/maintenance/operations/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/plan"):
			h.ZeroMaintenancePlanHandler(w, r)
		case strings.HasSuffix(r.URL.Path, "/artifact"):
			h.ZeroMaintenanceArtifactHandler(w, r)
		case strings.HasSuffix(r.URL.Path, "/report"):
			h.ZeroMaintenanceReportHandler(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("/api/v1/nodes/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/bootstrap-token") {
			h.NodeBootstrapTokenHandler(w, r)
			return
		}
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	if err := h.db.Save(&model.Installation{ID: 1, SiteName: "Isolated E2E Panel", SiteURL: srv.URL}).Error; err != nil {
		t.Fatal(err)
	}

	// Prepare isolated virtual Linux root & mock systemctl.
	fakeRoot := t.TempDir()
	fakeRootPOSIX := toPOSIXPath(fakeRoot)
	stateDir := filepath.Join(fakeRoot, "run", "mock-systemctl")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	systemctlPath := filepath.Join(fakeRoot, "mock-systemctl.sh")
	if err := os.WriteFile(systemctlPath, makeMockSystemctlScript(toPOSIXPath(stateDir)), 0o755); err != nil {
		t.Fatal(err)
	}

	buildEnv := func() []string {
		base := os.Environ()
		filtered := make([]string, 0, len(base)+8)
		var origPath string
		for _, kv := range base {
			if strings.HasPrefix(strings.ToUpper(kv), "PATH=") {
				origPath = kv[5:]
				continue
			}
			filtered = append(filtered, kv)
		}
		pathPrefix := strings.Join(extraPaths, string(os.PathListSeparator))
		if pathPrefix != "" {
			origPath = pathPrefix + string(os.PathListSeparator) + origPath
		}
		filtered = append(filtered,
			"PATH="+origPath,
			"ZERO_MANAGE_ROOT="+fakeRootPOSIX,
			"ZERO_SYSTEMCTL_BIN="+toPOSIXPath(systemctlPath),
			"ZERO_SKIP_ROOT_CHECK=1",
			"ZERO_SKIP_PLATFORM_CHECK=1",
			"ZERO_VERIFY_TIMEOUT=2",
		)
		return filtered
	}

	runShell := func(stdin string, args ...string) (string, error) {
		cmd := exec.Command(shPath, args...)
		cmd.Env = buildEnv()
		if stdin != "" {
			cmd.Stdin = strings.NewReader(stdin)
		}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// Seed v0.0.3 mock zero binary as the managed local artifact.
	bin003 := makeMockZeroBinary("0.0.3", false)
	sha003 := setupTestNativeArtifact(t, h, "0.0.3", bin003)

	node := model.Node{
		Name:            "isolated-linux-e2e",
		Region:          "SG",
		Address:         "203.0.113.55",
		Config:          "{}",
		IsEnabled:       true,
		LifecycleStatus: "active",
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}

	// ------------------------------------------------------------------
	// 1. Issue temporary bootstrap token & execute one-line install script
	// ------------------------------------------------------------------
	issueReq, err := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/v1/nodes/%d/bootstrap-token", srv.URL, node.ID),
		bytes.NewBufferString(`{"ttl_minutes":30,"max_uses":1,"version":"0.0.3","enable_bbr":false,"control_link":true,"announce_health_on_connect":true}`))
	if err != nil {
		t.Fatal(err)
	}
	issueReq.Header.Set("Authorization", "Bearer "+adminToken)
	issueResp, err := http.DefaultClient.Do(issueReq)
	if err != nil {
		t.Fatal(err)
	}
	defer issueResp.Body.Close()
	if issueResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(issueResp.Body)
		t.Fatalf("issue token failed: %d %s", issueResp.StatusCode, string(body))
	}
	var issueEnv struct {
		Data bootstrapTokenView `json:"data"`
	}
	if err := json.NewDecoder(issueResp.Body).Decode(&issueEnv); err != nil {
		t.Fatal(err)
	}

	// Download the generated wrapper script (exact URL embedded in one-line install command).
	scriptResp, err := http.Get(issueEnv.Data.ScriptURL)
	if err != nil {
		t.Fatal(err)
	}
	scriptBytes, err := io.ReadAll(scriptResp.Body)
	scriptResp.Body.Close()
	if err != nil || scriptResp.StatusCode != http.StatusOK {
		t.Fatalf("fetch bootstrap script failed: status=%d err=%v", scriptResp.StatusCode, err)
	}

	// Pipe the downloaded script directly into real POSIX sh (simulating `curl -fsSL ... | sudo sh`).
	out, err := runShell(string(scriptBytes), "-s")
	if err != nil {
		t.Fatalf("one-line bootstrap install failed: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, "ZBOARD_KERNEL_ACTIVATED=1") {
		t.Fatalf("expected ZBOARD_KERNEL_ACTIVATED=1 in bootstrap output, got:\n%s", out)
	}

	// Verify installed artifacts inside isolated root.
	manageBin := filepath.Join(fakeRoot, "usr", "local", "sbin", "zboard-zero-manage")
	zeroBin := filepath.Join(fakeRoot, "usr", "local", "bin", "zero")
	for _, mustExist := range []string{
		manageBin,
		zeroBin,
		filepath.Join(fakeRoot, "etc", "zerodenet", "panel.env"),
		filepath.Join(fakeRoot, "etc", "zerodenet", "zero.env"),
		filepath.Join(fakeRoot, "etc", "zerodenet", "current.json"),
		filepath.Join(fakeRoot, "etc", "systemd", "system", "zero.service"),
		filepath.Join(fakeRoot, "etc", "systemd", "system", "zboard-zero-maintenance.path"),
		filepath.Join(fakeRoot, "etc", "systemd", "system", "zboard-zero-maintenance.service"),
		filepath.Join(fakeRoot, "var", "lib", "zerodenet", "maintenance", "requests"),
		filepath.Join(fakeRoot, "var", "lib", "zerodenet", "maintenance", "status", "latest.json"),
	} {
		if _, err := os.Stat(mustExist); err != nil {
			t.Fatalf("expected installed file %s to exist: %v", mustExist, err)
		}
	}
	// Verify installed runtime config enables host-managed api.maintenance handoff.
	installedCfgBytes, err := os.ReadFile(filepath.Join(fakeRoot, "etc", "zerodenet", "current.json"))
	if err != nil {
		t.Fatal(err)
	}
	var installedDoc struct {
		API struct {
			Maintenance *zeroadapter.MaintenanceAPIConfig `json:"maintenance"`
		} `json:"api"`
	}
	if err := json.Unmarshal(installedCfgBytes, &installedDoc); err != nil {
		t.Fatalf("failed to parse installed current.json: %v", err)
	}
	if installedDoc.API.Maintenance == nil || !installedDoc.API.Maintenance.Enabled || installedDoc.API.Maintenance.HandoffDir != zeroadapter.DefaultMaintenanceHandoffDir {
		t.Fatalf("expected bootstrap runtime config to enable api.maintenance handoff, got:\n%s", string(installedCfgBytes))
	}

	// Verify DB state updated by real HTTP report callback without falsely marking SSH verified.
	var refreshedNode model.Node
	if err := h.db.First(&refreshedNode, node.ID).Error; err != nil {
		t.Fatal(err)
	}
	if refreshedNode.Version != "0.0.3" || refreshedNode.SSHVerifiedAt != nil {
		t.Fatalf("expected version=0.0.3 without SSH verification, got ver=%q ssh_verified_at=%v", refreshedNode.Version, refreshedNode.SSHVerifiedAt)
	}
	var ks model.NodeKernelState
	if err := h.db.Where("node_id = ?", node.ID).First(&ks).Error; err != nil {
		t.Fatal(err)
	}
	if ks.Status != "healthy" || ks.InstalledVersion != "0.0.3" || ks.InstalledSHA256 != sha003 {
		t.Fatalf("unexpected kernel state after bootstrap: %+v", ks)
	}
	var bootOp model.NodeOperation
	if err := h.db.Where("node_id = ?", node.ID).Order("id desc").First(&bootOp).Error; err != nil {
		t.Fatal(err)
	}
	if bootOp.Status != "succeeded" {
		t.Fatalf("unexpected bootstrap operation state: status=%s phase=%s", bootOp.Status, bootOp.Phase)
	}

	// Verify single-use bootstrap token is now rejected.
	retryResp, err := http.Get(issueEnv.Data.ScriptURL)
	if err != nil {
		t.Fatal(err)
	}
	retryResp.Body.Close()
	if retryResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected exhausted single-use token to return 401, got %d", retryResp.StatusCode)
	}

	// Helper to seed a maintenance plan + cached binary blob + NodeOperation.
	seedMaintenanceOp := func(kind, action, version string, binary []byte, rollbackTargetOpID uint) (uint, string) {
		var binSHA string
		if len(binary) > 0 {
			var err error
			binSHA, err = h.storeMaintenanceBlob(binary)
			if err != nil {
				t.Fatal(err)
			}
		}
		cfgBytes := []byte(fmt.Sprintf(`{"version":"%s","inbounds":[]}`, version))
		cfgSum := sha256.Sum256(cfgBytes)
		op := model.NodeOperation{
			NodeID:         node.ID,
			OperationType:  kind,
			Status:         "running",
			Phase:          "maintenance_accepted",
			DesiredVersion: version,
			DesiredSHA256:  binSHA,
			ResultSummary:  "seeded for E2E test",
		}
		if err := h.db.Create(&op).Error; err != nil {
			t.Fatal(err)
		}
		plan := nodeMaintenancePlan{
			OperationID:        op.ID,
			NodeID:             node.ID,
			Kind:               zeroadapter.MaintenanceKindKernelUpdate,
			Action:             action,
			DesiredVersion:     version,
			DesiredSHA256:      binSHA,
			ConfigSHA256:       hex.EncodeToString(cfgSum[:]),
			RuntimeConfig:      cfgBytes,
			RollbackTargetOpID: rollbackTargetOpID,
			CreatedAt:          time.Now().UTC(),
			ExpiresAt:          time.Now().UTC().Add(30 * time.Minute),
		}
		if err := h.saveMaintenancePlan(plan); err != nil {
			t.Fatal(err)
		}
		return op.ID, binSHA
	}

	readZeroVersion := func() string {
		out, err := runShell("", toPOSIXPath(zeroBin), "build_info")
		if err != nil {
			t.Fatalf("failed to run installed zero build_info: %v (%s)", err, out)
		}
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "build_id:") {
				return strings.TrimSpace(strings.TrimPrefix(line, "build_id:"))
			}
		}
		t.Fatalf("missing build_id in output: %s", out)
		return ""
	}

	// ------------------------------------------------------------------
	// 2. Reverse control-link upgrade (0.0.3 -> 0.1.0) via zerodenet/core
	//    durable file handoff (`requests/<op_id>.json` + `process-handoff`)
	// ------------------------------------------------------------------
	upgradeOpID, sha010 := seedMaintenanceOp("kernel_upgrade", "upgrade", "0.1.0", makeMockZeroBinary("0.1.0", false), 0)
	reqFile := filepath.Join(fakeRoot, "var", "lib", "zerodenet", "maintenance", "requests", fmt.Sprintf("%d.json", upgradeOpID))
	reqPayload := fmt.Sprintf(`{"schema_id":"zero.maintenance.request.v1","operation_id":"%d","kind":"kernel_update","state":"accepted","accepted_at_unix_ms":1765773600000,"current_version":"0.0.3"}`, upgradeOpID)
	if err := os.WriteFile(reqFile, []byte(reqPayload), 0o640); err != nil {
		t.Fatal(err)
	}
	upOut, err := runShell("", toPOSIXPath(manageBin), "process-handoff")
	if err != nil {
		t.Fatalf("process-handoff upgrade 0.0.3 -> 0.1.0 failed: %v\noutput:\n%s", err, upOut)
	}
	// Request file must be removed so systemd.path DirectoryNotEmpty resets cleanly.
	if _, err := os.Stat(reqFile); !os.IsNotExist(err) {
		t.Fatalf("expected processed handoff request %s to be removed, stat err=%v", reqFile, err)
	}
	// Executor status file must match zerodenet/core ExecutorStatusFile schema exactly.
	upStatusRaw, err := os.ReadFile(filepath.Join(fakeRoot, "var", "lib", "zerodenet", "maintenance", "status", fmt.Sprintf("%d.json", upgradeOpID)))
	if err != nil {
		t.Fatal(err)
	}
	var upStatus struct {
		OperationID     string `json:"operation_id"`
		Kind            string `json:"kind"`
		State           string `json:"state"`
		UpdatedAtUnixMS uint64 `json:"updated_at_unix_ms"`
		Message         string `json:"message"`
		TargetVersion   string `json:"target_version"`
		CurrentVersion  string `json:"current_version"`
	}
	if err := json.Unmarshal(upStatusRaw, &upStatus); err != nil {
		t.Fatalf("invalid executor status JSON %q: %v", string(upStatusRaw), err)
	}
	if upStatus.OperationID != strconv.FormatUint(uint64(upgradeOpID), 10) || upStatus.Kind != "kernel_update" || upStatus.State != "succeeded" || upStatus.UpdatedAtUnixMS == 0 || upStatus.TargetVersion != "0.1.0" || upStatus.CurrentVersion != "0.1.0" {
		t.Fatalf("executor status did not match zerodenet/core schema: %+v raw=%s", upStatus, string(upStatusRaw))
	}
	if ver := readZeroVersion(); ver != "0.1.0" {
		t.Fatalf("expected active zero version 0.1.0 after upgrade, got %s", ver)
	}
	var upgradeOp model.NodeOperation
	if err := h.db.First(&upgradeOp, upgradeOpID).Error; err != nil {
		t.Fatal(err)
	}
	if upgradeOp.Status != "succeeded" {
		t.Fatalf("unexpected upgrade op in DB: status=%s phase=%s", upgradeOp.Status, upgradeOp.Phase)
	}
	if err := h.db.Where("node_id = ?", node.ID).First(&ks).Error; err != nil {
		t.Fatal(err)
	}
	if ks.InstalledVersion != "0.1.0" || ks.InstalledSHA256 != sha010 {
		t.Fatalf("unexpected kernel state after upgrade: %+v", ks)
	}

	// ------------------------------------------------------------------
	// 3. Idempotent duplicate replay of the same operation_id
	// ------------------------------------------------------------------
	replayOut, err := runShell("", toPOSIXPath(manageBin), "maintain", strconv.FormatUint(uint64(upgradeOpID), 10), "kernel_update")
	if err != nil {
		t.Fatalf("idempotent maintain replay failed: %v\noutput:\n%s", err, replayOut)
	}
	if !strings.Contains(replayOut, "already reached terminal state (succeeded)") {
		t.Fatalf("expected idempotent replay log message, got:\n%s", replayOut)
	}

	// ------------------------------------------------------------------
	// 4. Broken upgrade (0.1.0 -> broken 0.2.0) triggers automatic rollback
	// ------------------------------------------------------------------
	brokenOpID, _ := seedMaintenanceOp("kernel_upgrade", "upgrade", "0.2.0", makeMockZeroBinary("0.2.0", true), 0)
	brokenOut, err := runShell("", toPOSIXPath(manageBin), "maintain", strconv.FormatUint(uint64(brokenOpID), 10), "kernel_update")
	if err == nil {
		t.Fatalf("expected broken 0.2.0 upgrade to return non-zero exit code after rollback, output:\n%s", brokenOut)
	}
	if !strings.Contains(brokenOut, "ZBOARD_KERNEL_ROLLED_BACK=1") {
		t.Fatalf("expected automatic rollback signal, got:\n%s", brokenOut)
	}
	// Active binary MUST be restored to healthy 0.1.0!
	if ver := readZeroVersion(); ver != "0.1.0" {
		t.Fatalf("expected automatic rollback to restore 0.1.0, got %s", ver)
	}
	// Verify local maintenance status/<op_id>.json & ZBoard DB both record rolled_back.
	statusJSON, err := os.ReadFile(filepath.Join(fakeRoot, "var", "lib", "zerodenet", "maintenance", "status", fmt.Sprintf("%d.json", brokenOpID)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(statusJSON), `"state":"rolled_back"`) {
		t.Fatalf("expected local status json to record state=rolled_back, got: %s", string(statusJSON))
	}
	var brokenOp model.NodeOperation
	if err := h.db.First(&brokenOp, brokenOpID).Error; err != nil {
		t.Fatal(err)
	}
	if brokenOp.Phase != "rolled_back" || brokenOp.Status != "failed" {
		t.Fatalf("expected DB op to record rolled_back/failed, got status=%s phase=%s", brokenOp.Status, brokenOp.Phase)
	}

	// ------------------------------------------------------------------
	// 5. Explicit rollback via maintenance plan (0.1.0 -> 0.0.3)
	// ------------------------------------------------------------------
	rollbackOpID, _ := seedMaintenanceOp("kernel_rollback", "rollback", "", nil, upgradeOpID)
	rbOut, err := runShell("", toPOSIXPath(manageBin), "maintain", strconv.FormatUint(uint64(rollbackOpID), 10), "kernel_update")
	if err != nil {
		t.Fatalf("explicit rollback via maintain failed: %v\noutput:\n%s", err, rbOut)
	}
	if ver := readZeroVersion(); ver != "0.0.3" {
		t.Fatalf("expected explicit rollback to restore 0.0.3, got %s", ver)
	}
	var rbOp model.NodeOperation
	if err := h.db.First(&rbOp, rollbackOpID).Error; err != nil {
		t.Fatal(err)
	}
	if rbOp.Status != "succeeded" {
		t.Fatalf("expected explicit rollback op succeeded, got status=%s phase=%s", rbOp.Status, rbOp.Phase)
	}
	if err := h.db.Where("node_id = ?", node.ID).First(&ks).Error; err != nil {
		t.Fatal(err)
	}
	if ks.InstalledVersion != "0.0.3" {
		t.Fatalf("expected kernel state after rollback to be 0.0.3, got %+v", ks)
	}
}
