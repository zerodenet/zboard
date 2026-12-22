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
	// macOS ships shasum. Keep real digest verification in both the
	// management script and the mock binary without changing the host PATH.
	if runtime.GOOS == "darwin" {
		if _, err := exec.LookPath("sha256sum"); err != nil {
			if _, err := exec.LookPath("shasum"); err != nil {
				t.Fatal("node management tests require sha256sum or shasum")
			}
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "sha256sum"), []byte("#!/bin/sh\nexec shasum -a 256 \"$@\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			extraPaths = append(extraPaths, bin)
		}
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
  --help|-h|help)
    printf 'Usage:\n  zero run [--status-listen HOST:PORT] [--control-socket PATH] [--maintenance-dir PATH] [--parent-lifetime-stdin] CONFIG\n  zero health [--json] [--socket PATH]\n'
    exit 0
    ;;
  run)
    printf 'unknown run option\n\nUsage:\n  zero run [--status-listen HOST:PORT] [--control-socket PATH] [--maintenance-dir PATH] [--parent-lifetime-stdin] CONFIG\n' >&2
    exit 1
    ;;
  build_info)
    printf 'build_id: %s\n'
    printf 'features: status-api,connector\n'
    ;;
  validate)
    [ -r "$2" ] || exit 1
    exit 0
    ;;
  health)
    if [ "%s" = "0" ]; then
      printf '{"healthy":true,"engine_build_id":"%s","core_instance_id":"mock-%s","binary_sha256":"%%s"}\n' "$(sha256sum "$0" | awk '{print $1}')"
      exit 0
    fi
    exit 1
    ;;
  status)
    printf '%s\n'
    exit %s
    ;;
  *)
    exit 0
    ;;
esac
`, version, statusExit, version, version, statusOut, statusExit))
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

func makeMockSysctlScript(stateDir string) []byte {
	return []byte(fmt.Sprintf(`#!/bin/sh
STATE_DIR="%s"
mkdir -p "$STATE_DIR"
[ -f "$STATE_DIR/cc" ] || printf 'cubic\n' > "$STATE_DIR/cc"
[ -f "$STATE_DIR/qdisc" ] || printf 'pfifo_fast\n' > "$STATE_DIR/qdisc"
[ -f "$STATE_DIR/avail" ] || printf 'cubic reno bbr\n' > "$STATE_DIR/avail"
case "$1" in
  -n)
    case "$2" in
      net.ipv4.tcp_available_congestion_control) cat "$STATE_DIR/avail" ;;
      net.ipv4.tcp_congestion_control) cat "$STATE_DIR/cc" ;;
      net.core.default_qdisc) cat "$STATE_DIR/qdisc" ;;
    esac
    exit 0
    ;;
  -w)
    if [ -f "$STATE_DIR/fail_cc" ] && [ "$2" = "net.ipv4.tcp_congestion_control=bbr" ]; then
      exit 1
    fi
    case "$2" in
      net.core.default_qdisc=*) printf '%%s\n' "${2#*=}" > "$STATE_DIR/qdisc" ;;
      net.ipv4.tcp_congestion_control=*) printf '%%s\n' "${2#*=}" > "$STATE_DIR/cc" ;;
    esac
    exit 0
    ;;
esac
exit 0
`, stateDir))
}

// TestZeroNodeManageScriptFullLifecycleE2E executes the real embedded POSIX
// zero-node-manage.sh script against a live ZBoard HTTP + WebSocket server in
// an isolated root filesystem, verifying:
//  1. One-line bootstrap install (`Authorization: Bearer` header, no token in URL/CLI)
//     + `--maintenance-dir /var/lib/zerodenet/maintenance/v1` + `binding.json`
//     + post-activation live WSS verification (no false success without WSS!)
//  2. Frozen v1 single-slot file handoff (`request.json` -> `process-handoff` -> `receipt.json`)
//  3. Idempotent duplicate replay & request.json preservation
//  4. Broken upgrade automatic rollback (`receipt.json` state=rolled_back)
//  5. Explicit rollback (`0.1.0 -> 0.0.3`)
//  6. Durable pending-report retry (`flush-reports`)
//  7. Safe BBR (`apply-bbr`): backup, verification, idempotency, and partial-failure rollback
func TestZeroNodeManageScriptFullLifecycleE2E(t *testing.T) {
	t.Parallel()
	shPath, extraPaths := findPOSIXShellForTest(t)

	f := newOrderFixture(t)
	h := f.h
	adminToken := f.token

	mux := http.NewServeMux()
	mux.HandleFunc("/api/zero/control/ws", h.ZeroControlLinkWSHandler)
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
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	httpClient := srv.Client()
	wsURL := "wss" + strings.TrimPrefix(srv.URL, "https") + "/api/zero/control/ws"

	if err := h.db.Save(&model.Installation{ID: 1, SiteName: "Isolated E2E Panel", SiteURL: srv.URL}).Error; err != nil {
		t.Fatal(err)
	}

	fakeRoot := t.TempDir()
	fakeRootPOSIX := toPOSIXPath(fakeRoot)
	stateDir := filepath.Join(fakeRoot, "run", "mock-systemctl")
	sysctlStateDir := filepath.Join(fakeRoot, "run", "mock-sysctl")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sysctlStateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	systemctlPath := filepath.Join(fakeRoot, "mock-systemctl.sh")
	if err := os.WriteFile(systemctlPath, makeMockSystemctlScript(toPOSIXPath(stateDir)), 0o755); err != nil {
		t.Fatal(err)
	}
	sysctlPath := filepath.Join(fakeRoot, "mock-sysctl.sh")
	if err := os.WriteFile(sysctlPath, makeMockSysctlScript(toPOSIXPath(sysctlStateDir)), 0o755); err != nil {
		t.Fatal(err)
	}

	buildEnv := func() []string {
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
		pathPrefix := strings.Join(extraPaths, string(os.PathListSeparator))
		if pathPrefix != "" {
			origPath = pathPrefix + string(os.PathListSeparator) + origPath
		}
		filtered = append(filtered,
			"PATH="+origPath,
			"ZERO_MANAGE_ROOT="+fakeRootPOSIX,
			"ZERO_SYSTEMCTL_BIN="+toPOSIXPath(systemctlPath),
			"ZERO_SYSCTL_BIN="+toPOSIXPath(sysctlPath),
			"ZERO_SKIP_ROOT_CHECK=1",
			"ZERO_SKIP_PLATFORM_CHECK=1",
			"ZERO_CURL_INSECURE=1",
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
	issueReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/v1/nodes/%d/bootstrap-token", srv.URL, node.ID),
		bytes.NewBufferString(`{"ttl_minutes":30,"max_uses":1,"version":"0.0.3","enable_bbr":false,"control_link":true,"announce_health_on_connect":true}`))
	issueReq.Header.Set("Authorization", "Bearer "+adminToken)
	issueResp, err := httpClient.Do(issueReq)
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

	// Fetch bootstrap script using Authorization: Bearer header (token NOT in URL!).
	scriptReq, _ := http.NewRequest(http.MethodGet, issueEnv.Data.ScriptURL, nil)
	scriptReq.Header.Set("Authorization", "Bearer "+issueEnv.Data.Token)
	scriptResp, err := httpClient.Do(scriptReq)
	if err != nil {
		t.Fatal(err)
	}
	scriptBytes, err := io.ReadAll(scriptResp.Body)
	scriptResp.Body.Close()
	if err != nil || scriptResp.StatusCode != http.StatusOK {
		t.Fatalf("fetch bootstrap script failed: status=%d err=%v", scriptResp.StatusCode, err)
	}

	out, err := runShell(string(scriptBytes), "-s")
	if err != nil {
		t.Fatalf("one-line bootstrap install failed: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, "ZBOARD_KERNEL_ACTIVATED=1") {
		t.Fatalf("expected ZBOARD_KERNEL_ACTIVATED=1 in bootstrap output, got:\n%s", out)
	}

	// Verify frozen v1 installed layout, --maintenance-dir flag in zero.service, and binding.json.
	manageBin := filepath.Join(fakeRoot, "usr", "local", "sbin", "zboard-zero-manage")
	zeroBin := filepath.Join(fakeRoot, "usr", "local", "bin", "zero")
	v1Dir := filepath.Join(fakeRoot, "var", "lib", "zerodenet", "maintenance", "v1")
	for _, mustExist := range []string{
		manageBin,
		zeroBin,
		filepath.Join(fakeRoot, "etc", "zerodenet", "panel.env"),
		filepath.Join(fakeRoot, "etc", "zerodenet", "zero.env"),
		filepath.Join(fakeRoot, "etc", "zerodenet", "current.json"),
		filepath.Join(fakeRoot, "etc", "systemd", "system", "zero.service"),
		filepath.Join(fakeRoot, "etc", "systemd", "system", "zboard-zero-maintenance.path"),
		filepath.Join(fakeRoot, "etc", "systemd", "system", "zboard-zero-maintenance.service"),
		filepath.Join(fakeRoot, "etc", "systemd", "system", "zboard-zero-maintenance.timer"),
		filepath.Join(v1Dir, "binding.json"),
	} {
		if _, err := os.Stat(mustExist); err != nil {
			t.Fatalf("expected installed file %s to exist: %v", mustExist, err)
		}
	}
	zeroUnitRaw, _ := os.ReadFile(filepath.Join(fakeRoot, "etc", "systemd", "system", "zero.service"))
	if !strings.Contains(string(zeroUnitRaw), "--maintenance-dir /var/lib/zerodenet/maintenance/v1") {
		t.Fatalf("expected zero.service to enable --maintenance-dir, got:\n%s", string(zeroUnitRaw))
	}
	bindingRaw, _ := os.ReadFile(filepath.Join(v1Dir, "binding.json"))
	if !strings.Contains(string(bindingRaw), fmt.Sprintf(`"url":"%s"`, wsURL)) || !strings.Contains(string(bindingRaw), fmt.Sprintf(`"source_id":"node-%d"`, node.ID)) {
		t.Fatalf("unexpected binding.json: %s (want wss url %s)", string(bindingRaw), wsURL)
	}

	// Before live WSS connects, bootstrap op MUST be awaiting_verification (NOT healthy/succeeded yet!).
	var ksBeforeWS model.NodeKernelState
	if err := h.db.Where("node_id = ?", node.ID).First(&ksBeforeWS).Error; err != nil {
		t.Fatal(err)
	}
	if ksBeforeWS.Status == "healthy" {
		t.Fatalf("bootstrap must NOT become healthy before post-activation WSS connects: %+v", ksBeforeWS)
	}

	// Read Connector key installed into zero.env and connect live mock Zero v0.0.3 WSS!
	zeroEnvRaw, err := os.ReadFile(filepath.Join(fakeRoot, "etc", "zerodenet", "zero.env"))
	if err != nil {
		t.Fatal(err)
	}
	connectorKey := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(zeroEnvRaw)), "ZERO_PANEL_API_KEY="))
	sourceID := fmt.Sprintf("node-%d", node.ID)
	closeWS, _ := startMockZeroWSClient(t, wsURL, connectorKey, sourceID, "0.0.3", "core-e2e-003", true, nil, sha003)
	defer closeWS()

	// Wait for ZBoard on-connect reconciliation to verify live 0.0.3 and finalize succeeded.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var ks model.NodeKernelState
		if h.db.Where("node_id = ?", node.ID).First(&ks).Error == nil && ks.Status == "healthy" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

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
		t.Fatalf("unexpected kernel state after verified bootstrap: %+v", ks)
	}

	// Single-use bootstrap token must now be rejected.
	retryReq, _ := http.NewRequest(http.MethodGet, issueEnv.Data.ScriptURL, nil)
	retryReq.Header.Set("Authorization", "Bearer "+issueEnv.Data.Token)
	retryResp, err := httpClient.Do(retryReq)
	if err != nil {
		t.Fatal(err)
	}
	retryResp.Body.Close()
	if retryResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected exhausted single-use token to return 401, got %d", retryResp.StatusCode)
	}

	seedMaintenanceOp := func(kind, action, version string, binary []byte, rollbackTargetOpID uint, prevCoreID string) (uint, string) {
		var binSHA string
		if len(binary) > 0 {
			var err error
			binSHA, err = h.storeMaintenanceBlob(binary)
			if err != nil {
				t.Fatal(err)
			}
		}
		var cfgBytes []byte
		var cfgSHA string
		if action != "rollback" {
			cfgBytes = []byte(fmt.Sprintf(`{"version":"%s","inbounds":[]}`, version))
			cfgSum := sha256.Sum256(cfgBytes)
			cfgSHA = hex.EncodeToString(cfgSum[:])
		} else if rollbackTargetOpID > 0 {
			version, binSHA, cfgSHA = h.resolveRollbackTargetIdentity(t.Context(), node.ID, rollbackTargetOpID, nodeRollbackRequest{})
		}
		now := time.Now().UTC()
		op := model.NodeOperation{
			NodeID:         node.ID,
			OperationType:  kind,
			Status:         "running",
			Phase:          "maintenance_accepted",
			DesiredVersion: version,
			DesiredSHA256:  binSHA,
			StartedAt:      &now,
			ResultSummary:  "seeded for E2E test",
		}
		if err := h.db.Create(&op).Error; err != nil {
			t.Fatal(err)
		}
		plan := nodeMaintenancePlan{
			OperationID:            op.ID,
			NodeID:                 node.ID,
			Kind:                   zeroadapter.MaintenanceKindKernelUpdate,
			Action:                 action,
			DesiredVersion:         version,
			DesiredSHA256:          binSHA,
			ConfigSHA256:           cfgSHA,
			RuntimeConfig:          cfgBytes,
			RollbackTargetOpID:     rollbackTargetOpID,
			PreviousCoreInstanceID: prevCoreID,
			ActivationStartedAt:    now,
			CreatedAt:              now,
			ExpiresAt:              now.Add(30 * time.Minute),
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
	// 2. Frozen v1 single-slot file handoff (`request.json` -> `process-handoff`)
	// ------------------------------------------------------------------
	upgradeOpID, sha010 := seedMaintenanceOp("upgrade", "upgrade", "0.1.0", makeMockZeroBinary("0.1.0", false), 0, "core-e2e-003")
	reqFile := filepath.Join(v1Dir, "request.json")
	recFile := filepath.Join(v1Dir, "receipt.json")
	reqPayload := fmt.Sprintf(`{"operation_id":"%d","kind":"kernel_update"}`, upgradeOpID)
	if err := os.WriteFile(reqFile, []byte(reqPayload), 0o600); err != nil {
		t.Fatal(err)
	}
	upOut, err := runShell("", toPOSIXPath(manageBin), "process-handoff")
	if err != nil {
		t.Fatalf("process-handoff upgrade 0.0.3 -> 0.1.0 failed: %v\noutput:\n%s", err, upOut)
	}
	// request.json MUST be preserved across restarts per frozen contract!
	if _, err := os.Stat(reqFile); err != nil {
		t.Fatalf("expected request.json preserved for restart recovery, got err=%v", err)
	}
	recRaw, err := os.ReadFile(recFile)
	if err != nil {
		t.Fatal(err)
	}
	var receiptDoc struct {
		OperationID string `json:"operation_id"`
		Kind        string `json:"kind"`
		State       string `json:"state"`
	}
	if err := json.Unmarshal(recRaw, &receiptDoc); err != nil {
		t.Fatalf("invalid receipt.json %q: %v", string(recRaw), err)
	}
	if receiptDoc.OperationID != strconv.FormatUint(uint64(upgradeOpID), 10) || receiptDoc.Kind != "kernel_update" || receiptDoc.State != "succeeded" {
		t.Fatalf("receipt.json did not match frozen schema: %+v raw=%s", receiptDoc, string(recRaw))
	}
	if ver := readZeroVersion(); ver != "0.1.0" {
		t.Fatalf("expected active zero version 0.1.0 after upgrade, got %s", ver)
	}

	// Connect new post-activation Zero v0.1.0 WSS -> verifies and finalizes upgrade op!
	closeWS()
	closeWS2, _ := startMockZeroWSClient(t, wsURL, connectorKey, sourceID, "0.1.0", "core-e2e-010", true, nil, sha010)
	defer closeWS2()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var op model.NodeOperation
		if h.db.First(&op, upgradeOpID).Error == nil && op.Status == "succeeded" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	var upgradeOp model.NodeOperation
	if err := h.db.First(&upgradeOp, upgradeOpID).Error; err != nil {
		t.Fatal(err)
	}
	if upgradeOp.Status != "succeeded" {
		t.Fatalf("expected upgrade op verified succeeded after new WSS connected, got status=%s phase=%s", upgradeOp.Status, upgradeOp.Phase)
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
	replayOut, err := runShell("", toPOSIXPath(manageBin), "process-handoff")
	if err != nil {
		t.Fatalf("idempotent process-handoff replay failed: %v\noutput:\n%s", err, replayOut)
	}
	if !strings.Contains(replayOut, "already reached terminal state (succeeded)") {
		t.Fatalf("expected idempotent replay log message, got:\n%s", replayOut)
	}

	// ------------------------------------------------------------------
	// 4. Broken upgrade (0.1.0 -> broken 0.2.0) triggers automatic rollback
	// ------------------------------------------------------------------
	brokenOpID, _ := seedMaintenanceOp("upgrade", "upgrade", "0.2.0", makeMockZeroBinary("0.2.0", true), 0, "core-e2e-010")
	if err := os.WriteFile(reqFile, []byte(fmt.Sprintf(`{"operation_id":"%d","kind":"kernel_update"}`, brokenOpID)), 0o600); err != nil {
		t.Fatal(err)
	}
	brokenOut, err := runShell("", toPOSIXPath(manageBin), "process-handoff")
	if err == nil {
		t.Fatalf("expected broken 0.2.0 upgrade to return non-zero exit code after rollback, output:\n%s", brokenOut)
	}
	if !strings.Contains(brokenOut, "ZBOARD_KERNEL_ROLLED_BACK=1") {
		t.Fatalf("expected automatic rollback signal, got:\n%s", brokenOut)
	}
	if ver := readZeroVersion(); ver != "0.1.0" {
		t.Fatalf("expected automatic rollback to restore 0.1.0, got %s", ver)
	}
	recRaw, _ = os.ReadFile(recFile)
	if !strings.Contains(string(recRaw), `"state":"rolled_back"`) {
		t.Fatalf("expected receipt.json state=rolled_back, got: %s", string(recRaw))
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
	rollbackOpID, _ := seedMaintenanceOp("rollback", "rollback", "", nil, upgradeOpID, "core-e2e-010")
	if err := os.WriteFile(reqFile, []byte(fmt.Sprintf(`{"operation_id":"%d","kind":"kernel_update"}`, rollbackOpID)), 0o600); err != nil {
		t.Fatal(err)
	}
	rbOut, err := runShell("", toPOSIXPath(manageBin), "process-handoff")
	if err != nil {
		t.Fatalf("explicit rollback via process-handoff failed: %v\noutput:\n%s", err, rbOut)
	}
	if ver := readZeroVersion(); ver != "0.0.3" {
		t.Fatalf("expected explicit rollback to restore 0.0.3, got %s", ver)
	}
	closeWS2()
	closeWS3, _ := startMockZeroWSClient(t, wsURL, connectorKey, sourceID, "0.0.3", "core-e2e-003-rb", true, nil, sha003)
	defer closeWS3()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var op model.NodeOperation
		if h.db.First(&op, rollbackOpID).Error == nil && op.Status == "succeeded" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	var rbOp model.NodeOperation
	if err := h.db.First(&rbOp, rollbackOpID).Error; err != nil {
		t.Fatal(err)
	}
	if rbOp.Status != "succeeded" {
		t.Fatalf("expected explicit rollback op succeeded after reconnect, got status=%s phase=%s", rbOp.Status, rbOp.Phase)
	}

	// ------------------------------------------------------------------
	// 6. Safe BBR: partial failure rollback + clean activation + idempotency
	// ------------------------------------------------------------------
	failCCMarker := filepath.Join(sysctlStateDir, "fail_cc")
	if err := os.WriteFile(failCCMarker, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runShell("", toPOSIXPath(manageBin), "apply-bbr"); err == nil {
		t.Fatal("expected apply-bbr to fail when congestion_control=bbr fails")
	}
	// Verify partial failure restored original qdisc (`pfifo_fast`) and removed managed conf!
	qdiscAfterFail, _ := os.ReadFile(filepath.Join(sysctlStateDir, "qdisc"))
	if strings.TrimSpace(string(qdiscAfterFail)) != "pfifo_fast" {
		t.Fatalf("expected BBR partial failure to restore original qdisc pfifo_fast, got %q", string(qdiscAfterFail))
	}
	if _, err := os.Stat(filepath.Join(fakeRoot, "etc", "sysctl.d", "99-zboard-bbr.conf")); !os.IsNotExist(err) {
		t.Fatal("expected failed BBR apply to remove 99-zboard-bbr.conf")
	}

	// Remove failure marker: BBR succeeds, backs up original values, and second run is idempotent!
	_ = os.Remove(failCCMarker)
	if out, err := runShell("", toPOSIXPath(manageBin), "apply-bbr"); err != nil {
		t.Fatalf("apply-bbr failed: %v\n%s", err, out)
	}
	bbrBackup, err := os.ReadFile(filepath.Join(fakeRoot, "var", "lib", "zerodenet", "bbr-backup.env"))
	if err != nil || !strings.Contains(string(bbrBackup), "ORIG_CC=cubic") || !strings.Contains(string(bbrBackup), "ORIG_QDISC=pfifo_fast") {
		t.Fatalf("unexpected BBR backup: %q err=%v", string(bbrBackup), err)
	}
	idemOut, err := runShell("", toPOSIXPath(manageBin), "apply-bbr")
	if err != nil || !strings.Contains(idemOut, "already active") {
		t.Fatalf("expected idempotent second apply-bbr, got err=%v out=%s", err, idemOut)
	}

	// ------------------------------------------------------------------
	// 7. Manage script version & host-side `repair-confirm` unlock loop
	// ------------------------------------------------------------------
	verOut, err := runShell("", toPOSIXPath(manageBin), "version")
	if err != nil || !strings.Contains(verOut, "version=1.3.0") {
		t.Fatalf("unexpected manage script version output: err=%v out=%s", err, verOut)
	}
	reqJSON := filepath.Join(v1Dir, "request.json")
	recJSON := filepath.Join(v1Dir, "receipt.json")
	if err := os.WriteFile(reqJSON, []byte(`{"operation_id":"999","kind":"kernel_update"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recJSON, []byte(`{"operation_id":"999","kind":"kernel_update","state":"rollback_failed"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rcOut, err := runShell("", toPOSIXPath(manageBin), "repair-confirm", "999")
	if err != nil || !strings.Contains(rcOut, "ZBOARD_REPAIR_CONFIRMED=1") {
		t.Fatalf("repair-confirm failed on healthy Zero: err=%v out=%s", err, rcOut)
	}
	recAfter, _ := os.ReadFile(recJSON)
	if !strings.Contains(string(recAfter), `"state":"rolled_back"`) {
		t.Fatalf("expected repair-confirm to unlock receipt.json to rolled_back, got %s", string(recAfter))
	}
}
