package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
)

const (
	maintenancePlanDefaultTTL = 2 * time.Hour
)

// nodeMaintenancePlan holds the durable, server-authored execution plan for an
// active bootstrap install, reverse-control-link upgrade, or rollback operation.
// Connector credentials are intentionally excluded (nodes already hold
// ZERO_PANEL_API_KEY locally or receive it once during bootstrap redemption).
type nodeMaintenancePlan struct {
	OperationID            uint      `json:"operation_id"`
	NodeID                 uint      `json:"node_id"`
	Kind                   string    `json:"kind"`
	Action                 string    `json:"action"` // install | upgrade | downgrade | repair | rollback
	DesiredVersion         string    `json:"desired_version,omitempty"`
	DesiredSHA256          string    `json:"desired_sha256,omitempty"`
	ArchiveSHA256          string    `json:"archive_sha256,omitempty"`
	ArtifactName           string    `json:"artifact_name,omitempty"`
	GitCommit              string    `json:"git_commit,omitempty"`
	TrustSource            string    `json:"trust_source,omitempty"`
	ConfigSHA256           string    `json:"config_sha256,omitempty"`
	RuntimeConfig          []byte    `json:"runtime_config,omitempty"`
	RollbackTargetOpID     uint      `json:"rollback_target_operation_id,omitempty"`
	PreviousCoreInstanceID string    `json:"previous_core_instance_id,omitempty"`
	ActivationStartedAt    time.Time `json:"activation_started_at,omitempty"`
	EnableBBR              bool      `json:"enable_bbr,omitempty"`
	CreatedAt              time.Time `json:"created_at"`
	ExpiresAt              time.Time `json:"expires_at"`
}

// nodeMaintenanceReport captures the latest node-reported status callback for
// an operation (from `POST /api/zero/maintenance/operations/:id/report`).
type nodeMaintenanceReport struct {
	OperationID         uint                          `json:"operation_id"`
	NodeID              uint                          `json:"node_id"`
	Status              zeroadapter.MaintenanceStatus `json:"status"`
	Message             string                        `json:"message,omitempty"`
	Error               string                        `json:"error,omitempty"`
	PlatformOS          string                        `json:"platform_os,omitempty"`
	Architecture        string                        `json:"architecture,omitempty"`
	Libc                string                        `json:"libc,omitempty"`
	InstalledVersion    string                        `json:"installed_version,omitempty"`
	InstalledSHA256     string                        `json:"installed_sha256,omitempty"`
	AppliedConfigSHA256 string                        `json:"applied_config_sha256,omitempty"`
	ReportedAt          time.Time                     `json:"reported_at"`
}

type maintenanceReportHub struct {
	mu       sync.RWMutex
	opLocks  sync.Map // map[uint]*sync.Mutex for per-operation receipt serialization
	latest   map[uint]nodeMaintenanceReport
	waiters  map[uint][]chan nodeMaintenanceReport
	planRoot string
}

func (hub *maintenanceReportHub) LockOperation(opID uint) func() {
	v, _ := hub.opLocks.LoadOrStore(opID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// maintenanceReceiptEvidenceConflict detects whether two terminal receipts for
// the same operation report conflicting status or deployment identity evidence
// (installed_version, installed_sha256, applied_config_sha256).
func maintenanceReceiptEvidenceConflict(existing, incoming nodeMaintenanceReport) (string, bool) {
	if existing.Status != incoming.Status {
		return fmt.Sprintf("conflicting status: existing=%s incoming=%s", existing.Status, incoming.Status), true
	}
	if existing.Status == zeroadapter.MaintenanceStatusSucceeded {
		exVer := strings.TrimPrefix(strings.TrimSpace(existing.InstalledVersion), "v")
		inVer := strings.TrimPrefix(strings.TrimSpace(incoming.InstalledVersion), "v")
		if exVer != "" && inVer != exVer {
			return fmt.Sprintf("conflicting installed_version for succeeded receipt: existing=%q incoming=%q", exVer, inVer), true
		}
		exSHA := strings.ToLower(strings.TrimSpace(existing.InstalledSHA256))
		inSHA := strings.ToLower(strings.TrimSpace(incoming.InstalledSHA256))
		if exSHA != "" && inSHA != exSHA {
			return fmt.Sprintf("conflicting installed_sha256 for succeeded receipt: existing=%q incoming=%q", exSHA, inSHA), true
		}
		exCfg := strings.ToLower(strings.TrimSpace(existing.AppliedConfigSHA256))
		inCfg := strings.ToLower(strings.TrimSpace(incoming.AppliedConfigSHA256))
		if exCfg != "" && inCfg != exCfg {
			return fmt.Sprintf("conflicting applied_config_sha256 for succeeded receipt: existing=%q incoming=%q", exCfg, inCfg), true
		}
	}
	return "", false
}

func newMaintenanceReportHub(planRoot string) *maintenanceReportHub {
	return &maintenanceReportHub{
		latest:   make(map[uint]nodeMaintenanceReport),
		waiters:  make(map[uint][]chan nodeMaintenanceReport),
		planRoot: planRoot,
	}
}

func (hub *maintenanceReportHub) Record(report nodeMaintenanceReport) bool {
	hub.mu.Lock()
	if prev, ok := hub.latest[report.OperationID]; ok && prev.Status.IsTerminal() {
		if _, conflict := maintenanceReceiptEvidenceConflict(prev, report); conflict {
			// Never overwrite a previously recorded terminal receipt in memory.
			waiters := len(hub.waiters[report.OperationID])
			hub.mu.Unlock()
			return waiters > 0
		}
		// Identical terminal replay preserves the original timestamped receipt.
		waiters := len(hub.waiters[report.OperationID])
		hub.mu.Unlock()
		return waiters > 0
	}
	hub.latest[report.OperationID] = report
	waiters := append([]chan nodeMaintenanceReport(nil), hub.waiters[report.OperationID]...)
	hub.mu.Unlock()
	for _, ch := range waiters {
		select {
		case ch <- report:
		default:
		}
	}
	return len(waiters) > 0
}

func (hub *maintenanceReportHub) Latest(opID uint) (nodeMaintenanceReport, bool) {
	hub.mu.RLock()
	defer hub.mu.RUnlock()
	r, ok := hub.latest[opID]
	return r, ok
}

func (hub *maintenanceReportHub) HasWaiter(opID uint) bool {
	hub.mu.RLock()
	defer hub.mu.RUnlock()
	return len(hub.waiters[opID]) > 0
}

func (hub *maintenanceReportHub) Subscribe(opID uint) (<-chan nodeMaintenanceReport, func()) {
	ch := make(chan nodeMaintenanceReport, 8)
	hub.mu.Lock()
	hub.waiters[opID] = append(hub.waiters[opID], ch)
	if existing, ok := hub.latest[opID]; ok {
		ch <- existing
	}
	hub.mu.Unlock()
	unsubscribe := func() {
		hub.mu.Lock()
		list := hub.waiters[opID]
		for i, item := range list {
			if item == ch {
				list = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(list) == 0 {
			delete(hub.waiters, opID)
		} else {
			hub.waiters[opID] = list
		}
		hub.mu.Unlock()
	}
	return ch, unsubscribe
}

func (h *handlers) maintenancePlanDir() string {
	if strings.TrimSpace(h.zeroArtifactDir) != "" {
		// /var/lib/zboard/artifacts is mounted read-only in production compose,
		// while /var/lib/zboard/artifacts/kernel-uploads is writable and persistent.
		return filepath.Join(h.zeroArtifactDir, "kernel-uploads", "maintenance-plans")
	}
	return filepath.Join(os.TempDir(), "zboard-maintenance-plans")
}

func (h *handlers) maintenancePlanPath(opID uint) string {
	return filepath.Join(h.maintenancePlanDir(), fmt.Sprintf("op-%d.json", opID))
}

func (h *handlers) saveMaintenancePlan(plan nodeMaintenancePlan) error {
	if plan.OperationID == 0 || plan.NodeID == 0 {
		return errors.New("invalid maintenance plan identity")
	}
	now := time.Now().UTC()
	if plan.CreatedAt.IsZero() {
		plan.CreatedAt = now
	}
	if plan.ExpiresAt.IsZero() {
		plan.ExpiresAt = now.Add(maintenancePlanDefaultTTL)
	}
	if plan.Kind == "" {
		plan.Kind = zeroadapter.MaintenanceKindKernelUpdate
	}
	dir := h.maintenancePlanDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create maintenance plan dir: %w", err)
	}
	encoded, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, fmt.Sprintf(".op-%d-*.tmp", plan.OperationID))
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, h.maintenancePlanPath(plan.OperationID)); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func (h *handlers) loadMaintenancePlan(opID uint) (nodeMaintenancePlan, error) {
	if opID == 0 {
		return nodeMaintenancePlan{}, os.ErrNotExist
	}
	raw, err := os.ReadFile(h.maintenancePlanPath(opID))
	if err != nil {
		return nodeMaintenancePlan{}, err
	}
	var plan nodeMaintenancePlan
	if err := json.Unmarshal(raw, &plan); err != nil {
		return nodeMaintenancePlan{}, err
	}
	return plan, nil
}

func (h *handlers) deleteMaintenancePlan(opID uint) {
	if opID == 0 {
		return
	}
	_ = os.Remove(h.maintenancePlanPath(opID))
	_ = os.Remove(h.maintenanceReceiptPath(opID))
}

func (h *handlers) maintenanceReceiptPath(opID uint) string {
	return filepath.Join(h.maintenancePlanDir(), fmt.Sprintf("receipt-%d.json", opID))
}

var errMaintenanceReceiptConflict = errors.New("conflicting terminal maintenance receipt")

func (h *handlers) saveMaintenanceReceipt(report nodeMaintenanceReport) error {
	if report.OperationID == 0 {
		return errors.New("invalid maintenance receipt operation id")
	}
	// Preserve first valid terminal receipt immutably on disk.
	if existingRaw, err := os.ReadFile(h.maintenanceReceiptPath(report.OperationID)); err == nil {
		var existing nodeMaintenanceReport
		if json.Unmarshal(existingRaw, &existing) == nil && existing.OperationID == report.OperationID && existing.Status.IsTerminal() {
			if reason, conflict := maintenanceReceiptEvidenceConflict(existing, report); conflict {
				return fmt.Errorf("%w: %s", errMaintenanceReceiptConflict, reason)
			}
			// Identical terminal status and evidence replay: preserve original persisted evidence.
			return nil
		}
	}
	dir := h.maintenancePlanDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	payload, err := json.Marshal(report)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".receipt-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	_ = os.Chmod(tmpName, 0o600)
	if err := os.Rename(tmpName, h.maintenanceReceiptPath(report.OperationID)); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func (h *handlers) loadMaintenanceReceipt(opID uint) (nodeMaintenanceReport, bool) {
	if opID == 0 {
		return nodeMaintenanceReport{}, false
	}
	if mem, ok := h.maintenanceReports().Latest(opID); ok {
		return mem, true
	}
	raw, err := os.ReadFile(h.maintenanceReceiptPath(opID))
	if err != nil {
		return nodeMaintenanceReport{}, false
	}
	var report nodeMaintenanceReport
	if err := json.Unmarshal(raw, &report); err != nil || report.OperationID != opID {
		return nodeMaintenanceReport{}, false
	}
	return report, true
}

// decodeKeyValueOrJSON reads either a JSON object or simple `key=value` lines
// (used by POSIX shell clients on minimal VPSes without jq/python).
func decodeKeyValueOrJSON(r *http.Request, limit int64) (map[string]string, error) {
	if limit <= 0 {
		limit = 64 << 10
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errors.New("request body too large")
	}
	trimmed := strings.TrimSpace(string(body))
	out := make(map[string]string)
	if trimmed == "" {
		return out, nil
	}
	if strings.HasPrefix(trimmed, "{") {
		var raw map[string]any
		if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
			return nil, fmt.Errorf("invalid JSON payload: %w", err)
		}
		for k, v := range raw {
			switch tv := v.(type) {
			case string:
				out[k] = strings.TrimSpace(tv)
			case bool:
				if tv {
					out[k] = "1"
				} else {
					out[k] = "0"
				}
			case float64:
				if tv == float64(int64(tv)) {
					out[k] = strconv.FormatInt(int64(tv), 10)
				} else {
					out[k] = strconv.FormatFloat(tv, 'f', -1, 64)
				}
			}
		}
		return out, nil
	}
	for _, line := range strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		val := strings.TrimSpace(line[idx+1:])
		if key != "" {
			out[key] = val
		}
	}
	return out, nil
}

func wantsEnvFormat(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("format")), "env") {
		return true
	}
	accept := strings.ToLower(strings.TrimSpace(r.Header.Get("Accept")))
	return strings.HasPrefix(accept, "text/plain")
}

func sanitizeEnvValue(v string) string {
	return strings.NewReplacer("\r", "", "\n", " ").Replace(strings.TrimSpace(v))
}

func writeEnvKV(w http.ResponseWriter, pairs [][2]string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	var b strings.Builder
	for _, pair := range pairs {
		b.WriteString(pair[0])
		b.WriteByte('=')
		b.WriteString(sanitizeEnvValue(pair[1]))
		b.WriteByte('\n')
	}
	_, _ = io.WriteString(w, b.String())
}

func parseMaintenanceOperationPathID(path string) (uint, error) {
	const prefix = "/api/zero/maintenance/operations/"
	if !strings.HasPrefix(path, prefix) {
		return 0, errors.New("invalid maintenance operation path")
	}
	rest := strings.TrimPrefix(path, prefix)
	slash := strings.IndexByte(rest, '/')
	raw := rest
	if slash >= 0 {
		raw = rest[:slash]
	}
	return zeroadapter.ParseCanonicalMaintenanceOperationID(raw)
}
