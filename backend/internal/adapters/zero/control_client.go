package zero

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
)

const MaxSupportedControlAPIVersion uint32 = 2

var (
	ErrControlUnavailable          = errors.New("native Zero control API is unavailable")
	ErrControlContractIncompatible = fmt.Errorf("%w: control API contract version is incompatible", ErrControlUnavailable)
	ErrControlEvidence             = errors.New("native Zero control API evidence is incomplete or changed")
	ErrControlTransport            = errors.New("native Zero control API request did not complete")
)

// ControlSocketOpener is optionally implemented by SSH sessions that support
// standard OpenSSH stream-local Unix socket forwarding to Zero's control socket.
type ControlSocketOpener interface {
	OpenControlSocket(ctx context.Context, path string) (net.Conn, error)
}

// ControlFrameRoundTripper executes one correlated JSON control frame request
// over a bidirectional message transport (such as Zero's outbound WebSocket
// reverse control link `api.control.connect`) and returns the raw response JSON.
type ControlFrameRoundTripper func(ctx context.Context, request map[string]any) ([]byte, error)

// ControlHealth holds the structured result of Zero's native `health` query
// across both zero.api.v1 and zero.api.v2.
type ControlHealth struct {
	APIID          string `json:"-"`
	Version        string `json:"-"`
	CoreInstanceID string `json:"core_instance_id"`
	EngineBuildID  string `json:"engine_build_id"`
	// ConfigRevision is populated on zero.api.v1 and intentionally omitted on zero.api.v2.
	ConfigRevision uint64 `json:"config_revision"`
	Healthy        *bool  `json:"healthy,omitempty"`
}

func (h ControlHealth) IsHealthy() bool {
	if h.CoreInstanceID == "" {
		return false
	}
	if h.Healthy != nil {
		return *h.Healthy
	}
	return true
}

type ControlContractRange struct {
	Current          uint32 `json:"current"`
	MinimumSupported uint32 `json:"minimum_supported"`
}

type ControlContractVersions struct {
	Capabilities ControlContractRange `json:"capabilities"`
	ControlAPI   ControlContractRange `json:"control_api"`
	ConfigSchema ControlContractRange `json:"config_schema"`
	ErrorCodes   ControlContractRange `json:"error_codes"`
}

type ControlCapabilityState struct {
	Supported bool     `json:"supported"`
	Level     string   `json:"level"`
	Notes     []string `json:"notes,omitempty"`
}

type ControlProtocolNetworkCapability struct {
	TCP ControlCapabilityState `json:"tcp"`
	UDP ControlCapabilityState `json:"udp"`
}

type ControlProtocolCapability struct {
	Protocol string                           `json:"protocol"`
	Feature  string                           `json:"feature"`
	Compiled bool                             `json:"compiled"`
	Status   string                           `json:"status"`
	Inbound  ControlProtocolNetworkCapability `json:"inbound"`
	Outbound ControlProtocolNetworkCapability `json:"outbound"`
}

// ControlCapabilities holds Zero's machine-readable `capabilities` response.
type ControlCapabilities struct {
	APIID         string                      `json:"api_id"`
	SchemaID      string                      `json:"schema_id"`
	Contracts     *ControlContractVersions    `json:"contracts,omitempty"`
	Features      []string                    `json:"features"`
	BuildFeatures []string                    `json:"build_features"`
	Protocols     []ControlProtocolCapability `json:"protocols"`
}

// ControlListenerSnapshot represents one active inbound listener reported by
// Zero's `config` query (`ConfigSnapshot.listeners`).
type ControlListenerSnapshot struct {
	Tag           string `json:"tag"`
	Protocol      string `json:"protocol"`
	ListenAddress string `json:"listen_address"`
	ListenPort    uint16 `json:"listen_port"`
	UDPEnabled    bool   `json:"udp_enabled"`
}

// ControlConfigSnapshot holds the read-only active configuration summary
// returned by Zero's `config` query.
type ControlConfigSnapshot struct {
	RuleCount int                       `json:"rule_count"`
	Listeners []ControlListenerSnapshot `json:"listeners"`
}

// ControlCommandError preserves structured Zero `EnvelopeError` diagnostics
// from mutating commands such as `config.validate` and `config.apply`.
type ControlCommandError struct {
	Code    string
	Message string
}

func (e *ControlCommandError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code == "" {
		return e.Message
	}
	if e.Message == "" {
		return e.Code
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *ControlCommandError) Unwrap() error {
	if e == nil {
		return nil
	}
	switch e.Code {
	case "unsupported", "permission_denied", "unknown_method":
		return ErrControlUnavailable
	default:
		return ErrControlTransport
	}
}

// ControlApplyResult summarizes a native `config.apply` command invocation.
type ControlApplyResult struct {
	Committed             bool
	MayHaveApplied        bool
	RetirementUnconfirmed bool
	Message               string
}

func (c ControlCapabilities) ToNativeBuildInfo(engineBuildID string) NativeBuildInfo {
	version := strings.TrimPrefix(strings.TrimSpace(engineBuildID), "v")
	info := NativeBuildInfo{
		Version:    version,
		Prerelease: strings.Contains(version, "-"),
		Features:   map[string]bool{},
		Protocols:  map[string]bool{},
	}
	if len(c.BuildFeatures) > 0 {
		info.FeaturesDeclared = true
		for _, feature := range c.BuildFeatures {
			if trimmed := strings.TrimSpace(feature); trimmed != "" {
				info.Features[trimmed] = true
			}
		}
	}
	if len(c.Protocols) > 0 {
		info.ProtocolsDeclared = true
		for _, protocol := range c.Protocols {
			info.Protocols[protocol.Protocol] = protocol.Compiled
		}
	}
	return info
}

func (c ControlCapabilities) SupportsDirectInboundUDP() bool {
	for _, protocol := range c.Protocols {
		if protocol.Protocol == "direct" {
			return protocol.Compiled && protocol.Inbound.UDP.Supported
		}
	}
	return false
}

// ControlClient speaks Zero's native JSON-RPC protocol over either:
//  1. a newline-delimited stream (e.g. SSH stream-local to `/run/zerodenet/control.sock`), or
//  2. a framed bidirectional link (e.g. Zero's outbound `api.control.connect` WebSocket).
//
// It transparently supports both zero.api.v1 and zero.api.v2 while enforcing
// single-generation protocol consistency within one connection.
type ControlClient struct {
	conn      io.ReadWriteCloser
	scan      *bufio.Scanner
	roundTrip ControlFrameRoundTripper
	sequence  uint64
	apiID     string
	version   string
}

func NewControlClient(conn io.ReadWriteCloser) *ControlClient {
	scan := bufio.NewScanner(conn)
	scan.Buffer(make([]byte, 4096), 2<<20)
	return &ControlClient{conn: conn, scan: scan}
}

func NewFrameControlClient(roundTrip ControlFrameRoundTripper) *ControlClient {
	return &ControlClient{roundTrip: roundTrip}
}

func (c *ControlClient) APIID() string   { return c.apiID }
func (c *ControlClient) Version() string { return c.version }

func (c *ControlClient) Health() (ControlHealth, error) {
	return c.HealthContext(context.Background())
}

func (c *ControlClient) HealthContext(ctx context.Context) (ControlHealth, error) {
	var health ControlHealth
	if err := c.QueryContext(ctx, "health", struct{}{}, &health); err != nil {
		return health, err
	}
	if health.CoreInstanceID == "" {
		return health, ErrControlEvidence
	}
	if c.apiID == "zero.api.v1" && health.ConfigRevision == 0 {
		return health, ErrControlEvidence
	}
	health.APIID = c.apiID
	health.Version = c.version
	return health, nil
}

func (c *ControlClient) SameHealth(expected ControlHealth) error {
	return c.SameHealthContext(context.Background(), expected)
}

func (c *ControlClient) SameHealthContext(ctx context.Context, expected ControlHealth) error {
	health, err := c.HealthContext(ctx)
	if err != nil {
		return err
	}
	if health.CoreInstanceID != expected.CoreInstanceID {
		return ErrControlEvidence
	}
	if c.apiID == "zero.api.v1" && health.ConfigRevision != expected.ConfigRevision {
		return ErrControlEvidence
	}
	return nil
}

func (c *ControlClient) Capabilities() (ControlCapabilities, error) {
	return c.CapabilitiesContext(context.Background())
}

func (c *ControlClient) CapabilitiesContext(ctx context.Context) (ControlCapabilities, error) {
	var caps ControlCapabilities
	if err := c.QueryContext(ctx, "capabilities", struct{}{}, &caps); err != nil {
		return caps, err
	}
	if caps.APIID == "" {
		caps.APIID = c.apiID
	}
	if caps.Contracts != nil && caps.Contracts.ControlAPI.MinimumSupported > MaxSupportedControlAPIVersion {
		return caps, fmt.Errorf("%w (minimum_supported=%d, max_supported=%d)", ErrControlContractIncompatible, caps.Contracts.ControlAPI.MinimumSupported, MaxSupportedControlAPIVersion)
	}
	return caps, nil
}

func (c *ControlClient) ConfigContext(ctx context.Context) (ControlConfigSnapshot, error) {
	var snapshot ControlConfigSnapshot
	if err := c.QueryContext(ctx, "config", struct{}{}, &snapshot); err != nil {
		return snapshot, err
	}
	return snapshot, nil
}

func (c *ControlClient) ValidateConfigContext(ctx context.Context, rawConfig []byte) error {
	if !json.Valid(rawConfig) {
		return fmt.Errorf("invalid runtime configuration JSON")
	}
	return c.CommandContext(ctx, "config.validate", map[string]any{"config": json.RawMessage(rawConfig)})
}

func (c *ControlClient) ApplyConfigContext(ctx context.Context, rawConfig []byte) (ControlApplyResult, error) {
	if !json.Valid(rawConfig) {
		return ControlApplyResult{}, fmt.Errorf("invalid runtime configuration JSON")
	}
	err := c.CommandContext(ctx, "config.apply", map[string]any{"config": json.RawMessage(rawConfig)})
	if err == nil {
		return ControlApplyResult{Committed: true}, nil
	}
	var cmdErr *ControlCommandError
	if errors.As(err, &cmdErr) {
		msg := cmdErr.Message
		if strings.Contains(msg, "configuration committed") && strings.Contains(msg, "endpoint business termination was not confirmed") {
			return ControlApplyResult{
				Committed:             true,
				RetirementUnconfirmed: true,
				Message:               msg,
			}, nil
		}
		if strings.Contains(msg, "configuration committed") {
			return ControlApplyResult{
				Committed:      true,
				MayHaveApplied: true,
				Message:        msg,
			}, fmt.Errorf("Zero 已提交新配置但收尾未完全确认，请核对节点当前状态：%w", err)
		}
		// Zero explicitly rejected the command (validation, conflict, busy, rollback)
		// without committing a new configuration.
		if cmdErr.Code == "invalid_argument" || cmdErr.Code == "unsupported" || cmdErr.Code == "permission_denied" || cmdErr.Code == "unknown_method" || cmdErr.Code == "resource_exhausted" {
			return ControlApplyResult{Message: msg}, err
		}
		return ControlApplyResult{MayHaveApplied: true, Message: msg}, err
	}
	// Transport drop / context timeout after dispatching config.apply: outcome unknown.
	return ControlApplyResult{MayHaveApplied: true}, err
}

func (c *ControlClient) Query(name string, params any, result any) error {
	return c.QueryContext(context.Background(), name, params, result)
}

func (c *ControlClient) QueryContext(ctx context.Context, name string, params any, result any) error {
	var wrapped map[string]json.RawMessage
	if err := c.call(ctx, map[string]any{"type": "query", "request": map[string]any{name: params}}, &wrapped); err != nil {
		return err
	}
	raw, ok := wrapped[name]
	if !ok || string(raw) == "null" {
		return ErrControlEvidence
	}
	if err := json.Unmarshal(raw, result); err != nil {
		return ErrControlEvidence
	}
	return nil
}

func (c *ControlClient) Command(name string, params any) error {
	return c.CommandContext(context.Background(), name, params)
}

func (c *ControlClient) CommandContext(ctx context.Context, name string, params any) error {
	return c.call(ctx, map[string]any{"type": "command", "method": name, "params": params}, nil)
}

func (c *ControlClient) call(ctx context.Context, request map[string]any, result any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	c.sequence++
	request["id"] = c.sequence
	var rawResponse []byte
	if c.roundTrip != nil {
		var err error
		rawResponse, err = c.roundTrip(ctx, request)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return ErrControlTransport
		}
	} else {
		if c.conn == nil || c.scan == nil {
			return ErrControlUnavailable
		}
		if err := json.NewEncoder(c.conn).Encode(request); err != nil {
			return ErrControlTransport
		}
		if !c.scan.Scan() {
			return ErrControlTransport
		}
		rawResponse = c.scan.Bytes()
	}
	var response struct {
		API     string          `json:"api_id"`
		Version string          `json:"version"`
		ID      uint64          `json:"id"`
		OK      bool            `json:"ok"`
		Result  json.RawMessage `json:"result"`
		Error   *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rawResponse, &response); err != nil {
		return ErrControlEvidence
	}
	if (response.API != "zero.api.v1" && response.API != "zero.api.v2") || response.ID != c.sequence {
		return ErrControlEvidence
	}
	if c.apiID == "" {
		c.apiID = response.API
	} else if c.apiID != response.API {
		return ErrControlEvidence
	}
	if response.Version != "" {
		c.version = response.Version
	}
	if !response.OK {
		if response.Error != nil {
			return &ControlCommandError{Code: response.Error.Code, Message: response.Error.Message}
		}
		return ErrControlTransport
	}
	if result != nil {
		if err := json.Unmarshal(response.Result, result); err != nil {
			return ErrControlEvidence
		}
	}
	return nil
}

// ProbeControlHealth opens Zero's control socket through an SSH session that
// supports stream-local forwarding and performs a native health check.
func ProbeControlHealth(ctx context.Context, opener ControlSocketOpener) (ControlHealth, error) {
	if opener == nil {
		return ControlHealth{}, ErrControlUnavailable
	}
	conn, err := opener.OpenControlSocket(ctx, controlSocket)
	if err != nil {
		return ControlHealth{}, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	client := NewControlClient(conn)
	return client.HealthContext(ctx)
}
