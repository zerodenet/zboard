package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const controlSchemaV1 = "zero.control.v1"

type Config struct {
	PanelURL      string
	NodeID        uint64
	APIKey        string
	ZeroBin       string
	ControlSocket string
	ConfigPath    string
	ReceiptPath   string
	PollInterval  time.Duration
	Once          bool
}

type apiEnvelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type desiredResponse struct {
	SchemaID            string          `json:"schema_id"`
	NodeID              uint64          `json:"node_id"`
	UpToDate            bool            `json:"up_to_date"`
	DeploymentID        uint64          `json:"deployment_id"`
	DesiredConfigSHA256 string          `json:"desired_config_sha256"`
	RuntimeConfig       json.RawMessage `json:"runtime_config"`
	RevokedPrincipals   []string        `json:"revoked_principals"`
	PollIntervalSeconds int             `json:"poll_interval_seconds"`
}

type ackRequest struct {
	SchemaID            string `json:"schema_id"`
	SourceID            string `json:"source_id"`
	DeploymentID        uint64 `json:"deployment_id"`
	AppliedConfigSHA256 string `json:"applied_config_sha256"`
	CoreInstanceID      string `json:"core_instance_id"`
	ConfigRevision      uint64 `json:"config_revision"`
	Status              string `json:"status"`
	Output              string `json:"output"`
	Error               string `json:"error,omitempty"`
	ConnectionsDrained  bool   `json:"connections_drained"`
	ClosedFlows         int    `json:"closed_flows"`
	KernelVersion       string `json:"kernel_version,omitempty"`
	BinarySHA256        string `json:"binary_sha256,omitempty"`
	DeviceLoadSupported *bool  `json:"device_load_supported,omitempty"`
}

type RuntimeIdentity struct {
	CoreInstanceID string
	ConfigRevision uint64
}

type BinaryTelemetry struct {
	Version             string
	BinarySHA256        string
	DeviceLoadSupported *bool
}

// LocalRuntime abstracts Zero CLI & Unix control socket operations so the sync
// engine can be verified cleanly on any platform.
type LocalRuntime interface {
	BinaryTelemetry(ctx context.Context) BinaryTelemetry
	CurrentConfigSHA256() string
	ValidateAndReload(ctx context.Context, runtimeConfig []byte, expectedSHA string) (RuntimeIdentity, string, error)
	DrainRevokedPrincipals(ctx context.Context, principals []string) (int, error)
}

type Agent struct {
	Cfg     Config
	Client  *http.Client
	Runtime LocalRuntime
}

func (a *Agent) sourceID() string {
	return fmt.Sprintf("node-%d", a.Cfg.NodeID)
}

func (a *Agent) SyncOnce(ctx context.Context) (time.Duration, error) {
	nextPoll := a.Cfg.PollInterval
	if nextPoll <= 0 {
		nextPoll = 5 * time.Second
	}
	tel := a.Runtime.BinaryTelemetry(ctx)
	currentSHA := a.Runtime.CurrentConfigSHA256()

	desired, err := a.fetchDesired(ctx, currentSHA, tel)
	if err != nil {
		return nextPoll, err
	}
	if desired.PollIntervalSeconds >= 2 && desired.PollIntervalSeconds <= 300 {
		nextPoll = time.Duration(desired.PollIntervalSeconds) * time.Second
	}
	if desired.UpToDate {
		return nextPoll, nil
	}
	if desired.DeploymentID == 0 || desired.DesiredConfigSHA256 == "" || len(desired.RuntimeConfig) == 0 {
		return nextPoll, errors.New("incomplete desired configuration payload from panel")
	}
	// Verify SHA-256 of raw config payload matches panel digest (note: panel signs pretty JSON + trailing newline;
	// accept either exact raw bytes or raw + '\n').
	payload := desired.RuntimeConfig
	if !shaMatches(payload, desired.DesiredConfigSHA256) {
		withNewline := append(bytes.TrimRight(payload, "\n"), '\n')
		if shaMatches(withNewline, desired.DesiredConfigSHA256) {
			payload = withNewline
		} else {
			return nextPoll, fmt.Errorf("desired_config_sha256 mismatch from panel")
		}
	}

	var identity RuntimeIdentity
	var applyOutput string
	if !strings.EqualFold(currentSHA, desired.DesiredConfigSHA256) {
		identity, applyOutput, err = a.Runtime.ValidateAndReload(ctx, payload, desired.DesiredConfigSHA256)
		if err != nil {
			_ = a.sendAck(ctx, ackRequest{
				SchemaID:            controlSchemaV1,
				SourceID:            a.sourceID(),
				DeploymentID:        desired.DeploymentID,
				AppliedConfigSHA256: currentSHA,
				Status:              "failed",
				Output:              applyOutput,
				Error:               err.Error(),
				KernelVersion:       tel.Version,
				BinarySHA256:        tel.BinarySHA256,
				DeviceLoadSupported: tel.DeviceLoadSupported,
			})
			return nextPoll, err
		}
	}

	closedFlows := 0
	connectionsDrained := true
	if len(desired.RevokedPrincipals) > 0 {
		closed, drainErr := a.Runtime.DrainRevokedPrincipals(ctx, desired.RevokedPrincipals)
		if drainErr != nil {
			connectionsDrained = false
			log.Printf("zboard-agent: warning: local flow drain incomplete: %v", drainErr)
		} else {
			closedFlows = closed
		}
	}

	if err := a.sendAck(ctx, ackRequest{
		SchemaID:            controlSchemaV1,
		SourceID:            a.sourceID(),
		DeploymentID:        desired.DeploymentID,
		AppliedConfigSHA256: desired.DesiredConfigSHA256,
		CoreInstanceID:      identity.CoreInstanceID,
		ConfigRevision:      identity.ConfigRevision,
		Status:              "applied",
		Output:              applyOutput,
		ConnectionsDrained:  connectionsDrained,
		ClosedFlows:         closedFlows,
		KernelVersion:       tel.Version,
		BinarySHA256:        tel.BinarySHA256,
		DeviceLoadSupported: tel.DeviceLoadSupported,
	}); err != nil {
		return nextPoll, fmt.Errorf("acknowledge applied config: %w", err)
	}
	return nextPoll, nil
}

func (a *Agent) fetchDesired(ctx context.Context, currentSHA string, tel BinaryTelemetry) (desiredResponse, error) {
	base := strings.TrimRight(strings.TrimSpace(a.Cfg.PanelURL), "/")
	q := url.Values{}
	q.Set("source_id", a.sourceID())
	if currentSHA != "" {
		q.Set("current_sha256", currentSHA)
	}
	if tel.Version != "" {
		q.Set("kernel_version", tel.Version)
	}
	if tel.BinarySHA256 != "" {
		q.Set("binary_sha256", tel.BinarySHA256)
	}
	if tel.DeviceLoadSupported != nil {
		if *tel.DeviceLoadSupported {
			q.Set("device_load", "1")
		} else {
			q.Set("device_load", "0")
		}
	}
	endpoint := base + "/api/zero/control/desired?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return desiredResponse{}, err
	}
	req.Header.Set("Authorization", "Bearer "+a.Cfg.APIKey)
	req.Header.Set("X-ZBoard-Source-ID", a.sourceID())
	resp, err := a.Client.Do(req)
	if err != nil {
		return desiredResponse{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return desiredResponse{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return desiredResponse{}, fmt.Errorf("panel desired endpoint returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return desiredResponse{}, fmt.Errorf("decode panel envelope: %w", err)
	}
	if env.Code != 0 {
		return desiredResponse{}, fmt.Errorf("panel desired error (%d): %s", env.Code, env.Message)
	}
	var out desiredResponse
	if err := json.Unmarshal(env.Data, &out); err != nil {
		return desiredResponse{}, fmt.Errorf("decode desired response: %w", err)
	}
	return out, nil
}

func (a *Agent) sendAck(ctx context.Context, payload ackRequest) error {
	base := strings.TrimRight(strings.TrimSpace(a.Cfg.PanelURL), "/")
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/zero/control/ack", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.Cfg.APIKey)
	req.Header.Set("X-ZBoard-Source-ID", a.sourceID())
	resp, err := a.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("panel ack returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

func shaMatches(data []byte, expected string) bool {
	sum := sha256.Sum256(data)
	return strings.EqualFold(hex.EncodeToString(sum[:]), strings.TrimSpace(expected))
}

type zeroLocalRuntime struct {
	ZeroBin       string
	ControlSocket string
	ConfigPath    string
	ReceiptPath   string

	cachedModTime time.Time
	cachedSize    int64
	cachedTel     BinaryTelemetry
}

func (r *zeroLocalRuntime) BinaryTelemetry(ctx context.Context) BinaryTelemetry {
	stat, err := os.Stat(r.ZeroBin)
	if err != nil {
		return BinaryTelemetry{}
	}
	if !r.cachedModTime.IsZero() && stat.ModTime().Equal(r.cachedModTime) && stat.Size() == r.cachedSize && r.cachedTel.BinarySHA256 != "" {
		return r.cachedTel
	}
	f, err := os.Open(r.ZeroBin)
	if err != nil {
		return BinaryTelemetry{}
	}
	h := sha256.New()
	_, copyErr := io.Copy(h, f)
	_ = f.Close()
	if copyErr != nil {
		return BinaryTelemetry{}
	}
	tel := BinaryTelemetry{BinarySHA256: hex.EncodeToString(h.Sum(nil))}
	cmdCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(cmdCtx, r.ZeroBin, "build-info").CombinedOutput(); err == nil {
		text := string(out)
		for _, line := range strings.Split(text, "\n") {
			k, v, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			if strings.TrimSpace(k) == "build_id" {
				tel.Version = strings.TrimPrefix(strings.TrimSpace(v), "v")
			}
			if strings.TrimSpace(k) == "features" {
				hasLoad := strings.Contains(v, "device-load") || strings.Contains(v, "device_load")
				tel.DeviceLoadSupported = &hasLoad
			}
		}
	}
	r.cachedModTime = stat.ModTime()
	r.cachedSize = stat.Size()
	r.cachedTel = tel
	return tel
}

func (r *zeroLocalRuntime) CurrentConfigSHA256() string {
	fileRaw, err := os.ReadFile(r.ConfigPath)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(fileRaw)
	fileSHA := hex.EncodeToString(sum[:])
	if receiptRaw, err := os.ReadFile(r.ReceiptPath); err == nil {
		fields := strings.Fields(strings.TrimSpace(string(receiptRaw)))
		if len(fields) >= 2 && strings.EqualFold(fields[1], fileSHA) {
			return strings.ToLower(fields[0])
		}
	}
	return fileSHA
}

func (r *zeroLocalRuntime) ValidateAndReload(ctx context.Context, runtimeConfig []byte, expectedSHA string) (RuntimeIdentity, string, error) {
	dir := filepath.Dir(r.ConfigPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return RuntimeIdentity{}, "", fmt.Errorf("prepare config dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".zboard-pull-*.json")
	if err != nil {
		return RuntimeIdentity{}, "", fmt.Errorf("create stage file: %w", err)
	}
	stagePath := tmp.Name()
	defer os.Remove(stagePath)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return RuntimeIdentity{}, "", err
	}
	if _, err := tmp.Write(runtimeConfig); err != nil {
		_ = tmp.Close()
		return RuntimeIdentity{}, "", err
	}
	if err := tmp.Close(); err != nil {
		return RuntimeIdentity{}, "", err
	}

	validateOut, err := exec.CommandContext(ctx, r.ZeroBin, "validate", stagePath).CombinedOutput()
	if err != nil {
		return RuntimeIdentity{}, string(validateOut), fmt.Errorf("zero validate failed: %w: %s", err, strings.TrimSpace(string(validateOut)))
	}
	reloadOut, err := exec.CommandContext(ctx, r.ZeroBin, "reload", stagePath, "--socket", r.ControlSocket).CombinedOutput()
	if err != nil {
		return RuntimeIdentity{}, string(reloadOut), fmt.Errorf("zero reload failed: %w: %s", err, strings.TrimSpace(string(reloadOut)))
	}

	identity, _ := queryLocalHealth(ctx, r.ControlSocket)
	if fileRaw, readErr := os.ReadFile(r.ConfigPath); readErr == nil {
		sum := sha256.Sum256(fileRaw)
		fileSHA := hex.EncodeToString(sum[:])
		_ = writeReceiptAtomically(r.ReceiptPath, expectedSHA, fileSHA, identity)
	}
	return identity, strings.TrimSpace(string(reloadOut)), nil
}

func writeReceiptAtomically(receiptPath, desiredSHA, fileSHA string, id RuntimeIdentity) error {
	if receiptPath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(receiptPath), 0o700); err != nil {
		return err
	}
	content := fmt.Sprintf("%s %s %s %d\n", desiredSHA, fileSHA, id.CoreInstanceID, id.ConfigRevision)
	nextPath := receiptPath + ".next"
	if err := os.WriteFile(nextPath, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(nextPath, receiptPath)
}

func queryLocalHealth(ctx context.Context, socketPath string) (RuntimeIdentity, error) {
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return RuntimeIdentity{}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	req := map[string]any{"id": 1, "method": "health", "params": struct{}{}}
	raw, _ := json.Marshal(req)
	raw = append(raw, '\n')
	if _, err := conn.Write(raw); err != nil {
		return RuntimeIdentity{}, err
	}
	scanner := bufio.NewScanner(conn)
	if !scanner.Scan() {
		return RuntimeIdentity{}, errors.New("empty health response")
	}
	var resp struct {
		Result struct {
			CoreInstanceID string `json:"core_instance_id"`
			ConfigRevision uint64 `json:"config_revision"`
		} `json:"result"`
	}
	if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
		return RuntimeIdentity{}, err
	}
	return RuntimeIdentity{CoreInstanceID: resp.Result.CoreInstanceID, ConfigRevision: resp.Result.ConfigRevision}, nil
}

func (r *zeroLocalRuntime) DrainRevokedPrincipals(ctx context.Context, principals []string) (int, error) {
	if len(principals) == 0 {
		return 0, nil
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", r.ControlSocket)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), 2<<20)

	seq := uint64(0)
	rpc := func(method string, params any) (json.RawMessage, error) {
		seq++
		line, err := json.Marshal(map[string]any{"id": seq, "method": method, "params": params})
		if err != nil {
			return nil, err
		}
		if _, err := conn.Write(append(line, '\n')); err != nil {
			return nil, err
		}
		if !scanner.Scan() {
			if scanErr := scanner.Err(); scanErr != nil {
				return nil, scanErr
			}
			return nil, io.EOF
		}
		var env struct {
			Result json.RawMessage `json:"result"`
			Error  any             `json:"error"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &env); err != nil {
			return nil, err
		}
		if env.Error != nil {
			return nil, fmt.Errorf("control rpc %s error: %v", method, env.Error)
		}
		return env.Result, nil
	}

	closed := 0
	for _, principal := range principals {
		if ctx.Err() != nil {
			return closed, ctx.Err()
		}
		raw, err := rpc("flows", map[string]any{"principal_key": principal, "limit": 128})
		if err != nil {
			return closed, err
		}
		var list struct {
			Flows []struct {
				Record *struct {
					ID    string `json:"flow_id"`
					State string `json:"state"`
				} `json:"record"`
			} `json:"flows"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return closed, err
		}
		for _, flow := range list.Flows {
			if flow.Record == nil || flow.Record.ID == "" {
				continue
			}
			if flow.Record.State != "active" && flow.Record.State != "opening" {
				continue
			}
			if _, err := rpc("flows.close", map[string]string{"flow_id": flow.Record.ID}); err != nil {
				return closed, err
			}
			closed++
		}
	}
	return closed, nil
}

func resolveAPIKey(flagVal, envFile string) string {
	if v := strings.TrimSpace(flagVal); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("ZBOARD_API_KEY")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("ZERO_PANEL_API_KEY")); v != "" {
		return v
	}
	if envFile != "" {
		if raw, err := os.ReadFile(envFile); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "ZERO_PANEL_API_KEY=") {
					return strings.Trim(strings.TrimPrefix(line, "ZERO_PANEL_API_KEY="), "\"'")
				}
			}
		}
	}
	return ""
}

func main() {
	var cfg Config
	var envFile string
	flag.StringVar(&cfg.PanelURL, "panel-url", os.Getenv("ZBOARD_PANEL_URL"), "ZBoard panel base URL (e.g. https://panel.example.com)")
	flag.Uint64Var(&cfg.NodeID, "node-id", 0, "ZBoard node ID")
	flag.StringVar(&cfg.APIKey, "api-key", "", "Zero connector API key (or set ZBOARD_API_KEY / ZERO_PANEL_API_KEY)")
	flag.StringVar(&envFile, "env-file", "/etc/zerodenet/zero.env", "Optional env file containing ZERO_PANEL_API_KEY")
	flag.StringVar(&cfg.ZeroBin, "zero-bin", "/usr/local/bin/zero", "Path to Zero binary")
	flag.StringVar(&cfg.ControlSocket, "control-socket", "/run/zerodenet/control.sock", "Path to Zero control Unix socket")
	flag.StringVar(&cfg.ConfigPath, "config-path", "/etc/zerodenet/current.json", "Path to Zero current runtime config")
	flag.StringVar(&cfg.ReceiptPath, "receipt-path", "/var/lib/zerodenet/zboard-config.receipt", "Path to ZBoard config receipt")
	flag.DurationVar(&cfg.PollInterval, "poll-interval", 5*time.Second, "Default poll interval")
	flag.BoolVar(&cfg.Once, "once", false, "Run one synchronization pass and exit")
	flag.Parse()

	if cfg.NodeID == 0 {
		if raw := strings.TrimSpace(os.Getenv("ZBOARD_NODE_ID")); raw != "" {
			if parsed, err := strconv.ParseUint(raw, 10, 64); err == nil {
				cfg.NodeID = parsed
			}
		}
	}
	cfg.APIKey = resolveAPIKey(cfg.APIKey, envFile)
	if strings.TrimSpace(cfg.PanelURL) == "" || cfg.NodeID == 0 || cfg.APIKey == "" {
		log.Fatal("zboard-agent requires --panel-url, --node-id, and --api-key (or env vars)")
	}

	agent := &Agent{
		Cfg:    cfg,
		Client: &http.Client{Timeout: 25 * time.Second},
		Runtime: &zeroLocalRuntime{
			ZeroBin:       cfg.ZeroBin,
			ControlSocket: cfg.ControlSocket,
			ConfigPath:    cfg.ConfigPath,
			ReceiptPath:   cfg.ReceiptPath,
		},
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cfg.Once {
		if _, err := agent.SyncOnce(ctx); err != nil {
			log.Fatalf("zboard-agent sync failed: %v", err)
		}
		return
	}

	log.Printf("zboard-agent started for node-%d -> %s (poll=%s)", cfg.NodeID, cfg.PanelURL, cfg.PollInterval)
	for {
		wait, err := agent.SyncOnce(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("zboard-agent sync error: %v", err)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			log.Printf("zboard-agent stopped")
			return
		case <-timer.C:
		}
	}
}
