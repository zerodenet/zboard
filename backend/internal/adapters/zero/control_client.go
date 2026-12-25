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

// ControlLinkSubscription represents Zero's `HealthSnapshot.control_link.active_subscription`,
// accepting null, boolean, string, or string-array encodings without failing unmarshaling.
type ControlLinkSubscription struct {
	Enabled bool     `json:"enabled"`
	Events  []string `json:"events,omitempty"`
}

func (s *ControlLinkSubscription) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*s = ControlLinkSubscription{}
		return nil
	}
	var b bool
	if err := json.Unmarshal(data, &b); err == nil {
		*s = ControlLinkSubscription{Enabled: b}
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err == nil {
		*s = ControlLinkSubscription{Enabled: true, Events: list}
		return nil
	}
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		single = strings.TrimSpace(single)
		if single == "" {
			*s = ControlLinkSubscription{}
		} else {
			*s = ControlLinkSubscription{Enabled: true, Events: []string{single}}
		}
		return nil
	}
	var obj struct {
		Enabled *bool    `json:"enabled"`
		Events  []string `json:"events"`
	}
	if err := json.Unmarshal(data, &obj); err == nil {
		enabled := true
		if obj.Enabled != nil {
			enabled = *obj.Enabled
		}
		*s = ControlLinkSubscription{Enabled: enabled, Events: obj.Events}
		return nil
	}
	*s = ControlLinkSubscription{}
	return nil
}

// ControlLinkSnapshot mirrors Zero's `HealthSnapshot.control_link`.
type ControlLinkSnapshot struct {
	Phase                string                   `json:"phase,omitempty"`
	ConnectedURL         string                   `json:"connected_url,omitempty"`
	ActiveScheme         string                   `json:"active_scheme,omitempty"`
	ConnectAttempts      uint64                   `json:"connect_attempts"`
	SuccessfulConnects   uint64                   `json:"successful_connects"`
	Disconnects          uint64                   `json:"disconnects"`
	ConsecutiveFailures  uint64                   `json:"consecutive_failures"`
	ActiveSubscription   *ControlLinkSubscription `json:"active_subscription,omitempty"`
	ConnectedSinceUnixMS *int64                   `json:"connected_since_unix_ms,omitempty"`
	LastError            string                   `json:"last_error,omitempty"`
	NextBackoffMS        *uint64                  `json:"next_backoff_ms,omitempty"`
}

// ControlInboundListenerFailure mirrors Zero's redacted
// `InboundListenerFailureSnapshot` on `HealthSnapshot.inbound_listeners`.
type ControlInboundListenerFailure struct {
	Operation      string `json:"operation,omitempty"`
	Stage          string `json:"stage,omitempty"`
	Reason         string `json:"reason,omitempty"`
	Impact         string `json:"impact,omitempty"`
	IOKind         string `json:"io_kind,omitempty"`
	OSError        *int32 `json:"os_error,omitempty"`
	Summary        string `json:"summary,omitempty"`
	RecordedAtUnix uint64 `json:"recorded_at_unix_ms,omitempty"`
}

// ControlInboundListenerRecovery mirrors Zero's bounded automatic recovery
// state (`InboundListenerRecoverySnapshot`) for an inbound listener.
type ControlInboundListenerRecovery struct {
	Phase         string  `json:"phase,omitempty"`
	Attempts      uint32  `json:"attempts,omitempty"`
	MaxAttempts   uint32  `json:"max_attempts,omitempty"`
	RecoveryCount uint64  `json:"recovery_count,omitempty"`
	NextRetryUnix *uint64 `json:"next_retry_at_unix_ms,omitempty"`
	RecoveredUnix *uint64 `json:"recovered_at_unix_ms,omitempty"`
	LastError     string  `json:"last_error,omitempty"`
}

// ControlInboundListenerHealth mirrors Zero's per-inbound listener health
// snapshot (`HealthSnapshot.inbound_listeners`, introduced in Core #149).
type ControlInboundListenerHealth struct {
	Tag                     string                          `json:"tag"`
	Protocol                string                          `json:"protocol,omitempty"`
	Transport               string                          `json:"transport,omitempty"`
	ListenAddress           string                          `json:"listen_address,omitempty"`
	ListenPort              uint16                          `json:"listen_port,omitempty"`
	State                   string                          `json:"state,omitempty"`
	Ready                   *bool                           `json:"ready,omitempty"`
	Isolated                bool                            `json:"isolated,omitempty"`
	Missing                 bool                            `json:"missing,omitempty"`
	InstanceComponent       *uint64                         `json:"instance_component,omitempty"`
	InstanceGeneration      *uint64                         `json:"instance_generation,omitempty"`
	LastFailure             *ControlInboundListenerFailure  `json:"last_failure,omitempty"`
	Recovery                *ControlInboundListenerRecovery `json:"recovery,omitempty"`
	CapacityWaiting         bool                            `json:"capacity_waiting,omitempty"`
	CapacityWaitCount       uint64                          `json:"capacity_wait_count,omitempty"`
	CapacityWaitSinceUnixMS *uint64                         `json:"capacity_wait_since_unix_ms,omitempty"`
	RetainedFailures        int                             `json:"retained_failures,omitempty"`
	UnhandedOffFailures     int                             `json:"unhanded_off_failures,omitempty"`
}

// ControlHealth holds the structured result of Zero's native `health` query
// across both zero.api.v1 and zero.api.v2.
type ControlHealth struct {
	APIID          string `json:"-"`
	Version        string `json:"-"`
	CoreInstanceID string `json:"core_instance_id"`
	EngineBuildID  string `json:"engine_build_id"`
	BinarySHA256   string `json:"binary_sha256,omitempty"`
	// ConfigRevision is populated on zero.api.v1 and intentionally omitted on zero.api.v2.
	ConfigRevision     uint64                         `json:"config_revision"`
	ConfigGeneration   *uint64                        `json:"config_generation,omitempty"`
	Healthy            *bool                          `json:"healthy,omitempty"`
	ProcessAlive       *bool                          `json:"process_alive,omitempty"`
	ForwardingReady    *bool                          `json:"forwarding_ready,omitempty"`
	DegradedReasons    []string                       `json:"degraded_reasons,omitempty"`
	IsolatedComponents int                            `json:"isolated_components,omitempty"`
	IsolatedInbounds   int                            `json:"isolated_inbounds,omitempty"`
	MissingInbounds    int                            `json:"missing_inbounds,omitempty"`
	PendingCleanup     bool                           `json:"pending_cleanup,omitempty"`
	InboundListeners   []ControlInboundListenerHealth `json:"inbound_listeners,omitempty"`
	ControlLink        *ControlLinkSnapshot           `json:"control_link,omitempty"`
}

func (l ControlInboundListenerHealth) NormalizedState() string {
	return strings.ToLower(strings.TrimSpace(l.State))
}

func (l ControlInboundListenerHealth) IsListeningReady() bool {
	if l.Isolated || l.Missing {
		return false
	}
	state := l.NormalizedState()
	if state != "" {
		if state != "ready" {
			return false
		}
		if l.Ready != nil {
			return *l.Ready
		}
		return true
	}
	return l.Ready != nil && *l.Ready
}

func (h ControlHealth) Clone() ControlHealth {
	out := h
	if h.ConfigGeneration != nil {
		v := *h.ConfigGeneration
		out.ConfigGeneration = &v
	}
	if h.Healthy != nil {
		v := *h.Healthy
		out.Healthy = &v
	}
	if h.ProcessAlive != nil {
		v := *h.ProcessAlive
		out.ProcessAlive = &v
	}
	if h.ForwardingReady != nil {
		v := *h.ForwardingReady
		out.ForwardingReady = &v
	}
	if len(h.DegradedReasons) > 0 {
		out.DegradedReasons = append([]string(nil), h.DegradedReasons...)
	}
	if len(h.InboundListeners) > 0 {
		out.InboundListeners = make([]ControlInboundListenerHealth, len(h.InboundListeners))
		for i, item := range h.InboundListeners {
			copied := item
			if item.Ready != nil {
				v := *item.Ready
				copied.Ready = &v
			}
			if item.InstanceComponent != nil {
				v := *item.InstanceComponent
				copied.InstanceComponent = &v
			}
			if item.InstanceGeneration != nil {
				v := *item.InstanceGeneration
				copied.InstanceGeneration = &v
			}
			if item.CapacityWaitSinceUnixMS != nil {
				v := *item.CapacityWaitSinceUnixMS
				copied.CapacityWaitSinceUnixMS = &v
			}
			if item.LastFailure != nil {
				f := *item.LastFailure
				if item.LastFailure.OSError != nil {
					v := *item.LastFailure.OSError
					f.OSError = &v
				}
				copied.LastFailure = &f
			}
			if item.Recovery != nil {
				r := *item.Recovery
				if item.Recovery.NextRetryUnix != nil {
					v := *item.Recovery.NextRetryUnix
					r.NextRetryUnix = &v
				}
				if item.Recovery.RecoveredUnix != nil {
					v := *item.Recovery.RecoveredUnix
					r.RecoveredUnix = &v
				}
				copied.Recovery = &r
			}
			out.InboundListeners[i] = copied
		}
	}
	if h.ControlLink != nil {
		copied := *h.ControlLink
		if h.ControlLink.ActiveSubscription != nil {
			subCopy := *h.ControlLink.ActiveSubscription
			if h.ControlLink.ActiveSubscription.Events != nil {
				subCopy.Events = append([]string(nil), h.ControlLink.ActiveSubscription.Events...)
			}
			copied.ActiveSubscription = &subCopy
		}
		if h.ControlLink.ConnectedSinceUnixMS != nil {
			v := *h.ControlLink.ConnectedSinceUnixMS
			copied.ConnectedSinceUnixMS = &v
		}
		if h.ControlLink.NextBackoffMS != nil {
			v := *h.ControlLink.NextBackoffMS
			copied.NextBackoffMS = &v
		}
		out.ControlLink = &copied
	}
	return out
}

func (h ControlHealth) HasInboundListenerDetails() bool {
	return len(h.InboundListeners) > 0
}

func (h ControlHealth) HasLegacyIsolationWithoutDetails() bool {
	return (h.IsolatedInbounds > 0 || h.MissingInbounds > 0) && len(h.InboundListeners) == 0
}

func (h ControlHealth) HasCapacityPressure() bool {
	for _, listener := range h.InboundListeners {
		if listener.CapacityWaiting {
			return true
		}
	}
	return false
}

// ParseControlHealthAnnouncement parses a proactive `id: null` `ApiResponse`
// frame pushed by Zero when `api.control.connect.announce_health_on_connect` is
// enabled. Returns (health, true) when the frame is a valid health announcement.
func ParseControlHealthAnnouncement(raw []byte) (ControlHealth, bool) {
	var envelope struct {
		API     string          `json:"api_id"`
		Version string          `json:"version"`
		ID      *uint64         `json:"id"`
		OK      bool            `json:"ok"`
		Result  json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return ControlHealth{}, false
	}
	if envelope.ID != nil || !envelope.OK {
		return ControlHealth{}, false
	}
	if envelope.API != "zero.api.v1" && envelope.API != "zero.api.v2" {
		return ControlHealth{}, false
	}
	var wrapped map[string]json.RawMessage
	if err := json.Unmarshal(envelope.Result, &wrapped); err != nil {
		return ControlHealth{}, false
	}
	healthRaw, ok := wrapped["health"]
	if !ok || len(healthRaw) == 0 || string(healthRaw) == "null" {
		return ControlHealth{}, false
	}
	var health ControlHealth
	if err := json.Unmarshal(healthRaw, &health); err != nil || health.CoreInstanceID == "" {
		return ControlHealth{}, false
	}
	health.APIID = envelope.API
	health.Version = strings.TrimSpace(envelope.Version)
	return health, true
}

// TraceRouteParams is the public HTTP diagnostic request.
type TraceRouteParams struct {
	Host        string   `json:"host,omitempty"`
	Domain      string   `json:"domain,omitempty"`
	IP          string   `json:"ip,omitempty"`
	Port        *uint16  `json:"port,omitempty"`
	Network     string   `json:"network,omitempty"`
	Inbound     string   `json:"inbound,omitempty"`
	SNI         string   `json:"sni,omitempty"`
	SourceIP    string   `json:"source_ip,omitempty"`
	SourcePort  *uint16  `json:"source_port,omitempty"`
	SourceMAC   string   `json:"source_mac,omitempty"`
	AppProtocol string   `json:"app_protocol,omitempty"`
	ProcessName string   `json:"process_name,omitempty"`
	ProcessPath string   `json:"process_path,omitempty"`
	ProcessUID  *uint32  `json:"process_uid,omitempty"`
	User        string   `json:"user,omitempty"`
	Principal   string   `json:"principal,omitempty"`
	ResolvedIPs []string `json:"resolved_ips,omitempty"`
}

// TraceRouteResult holds the structured output of `diagnostics.trace_route`,
// including `route_mode` and preserving any additional kernel fields in Raw.
type TraceRouteResult struct {
	RouteMode        string         `json:"route_mode,omitempty"`
	Action           string         `json:"action,omitempty"`
	Outbound         string         `json:"outbound,omitempty"`
	MatchedRuleIndex *int           `json:"matched_rule_index,omitempty"`
	MatchedRule      any            `json:"matched_rule,omitempty"`
	Bypassed         *bool          `json:"bypassed,omitempty"`
	Reason           string         `json:"reason,omitempty"`
	Raw              map[string]any `json:"raw,omitempty"`
}

// FlowSource mirrors Zero's `FlowRecord.source` including optional MAC & UID.
type FlowSource struct {
	IP          string  `json:"ip,omitempty"`
	Port        uint16  `json:"port,omitempty"`
	MAC         string  `json:"mac,omitempty"`
	ProcessName string  `json:"process_name,omitempty"`
	ProcessPath string  `json:"process_path,omitempty"`
	ProcessUID  *uint32 `json:"process_uid,omitempty"`
}

type FlowDestination struct {
	Host   string `json:"host,omitempty"`
	Domain string `json:"domain,omitempty"`
	IP     string `json:"ip,omitempty"`
	Port   uint16 `json:"port,omitempty"`
}

type FlowTraffic struct {
	BytesUp   int64 `json:"bytes_up"`
	BytesDown int64 `json:"bytes_down"`
}

type FlowAuth struct {
	Scheme       string            `json:"scheme,omitempty"`
	PrincipalKey string            `json:"principal_key,omitempty"`
	Principal    string            `json:"principal,omitempty"`
	User         string            `json:"user,omitempty"`
	Attributes   map[string]string `json:"attributes,omitempty"`
}

type FlowRecord struct {
	Throughput      *FlowThroughput  `json:"throughput,omitempty"`
	FlowID          string           `json:"flow_id"`
	State           string           `json:"state,omitempty"`
	Network         string           `json:"network,omitempty"`
	InboundTag      string           `json:"inbound_tag,omitempty"`
	OutboundTag     string           `json:"outbound_tag,omitempty"`
	RuleAction      string           `json:"rule_action,omitempty"`
	StartedAtUnixMS *int64           `json:"started_at_unix_ms,omitempty"`
	UpdatedAtUnixMS *int64           `json:"updated_at_unix_ms,omitempty"`
	ClosedAtUnixMS  *int64           `json:"closed_at_unix_ms,omitempty"`
	Source          *FlowSource      `json:"source,omitempty"`
	Destination     *FlowDestination `json:"destination,omitempty"`
	Traffic         *FlowTraffic     `json:"traffic,omitempty"`
	Auth            *FlowAuth        `json:"auth,omitempty"`
}

type ControlFlowEntry struct {
	Record *FlowRecord `json:"record,omitempty"`
}

func (e ControlFlowEntry) Normalize() *FlowRecord {
	return e.Record
}

func (h ControlHealth) IsHealthy() bool {
	if h.CoreInstanceID == "" {
		return false
	}
	if h.Healthy != nil && !*h.Healthy {
		return false
	}
	if h.ForwardingReady != nil && !*h.ForwardingReady {
		return false
	}
	if h.IsolatedComponents > 0 || h.IsolatedInbounds > 0 || h.MissingInbounds > 0 || len(h.DegradedReasons) > 0 {
		return false
	}
	for _, listener := range h.InboundListeners {
		if !listener.IsListeningReady() {
			return false
		}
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

func (c *ControlClient) CommandResultContext(ctx context.Context, name string, params any, result any) error {
	return c.call(ctx, map[string]any{"type": "command", "method": name, "params": params}, result)
}

func (c *ControlClient) TraceRouteContext(ctx context.Context, params TraceRouteParams) (TraceRouteResult, error) {
	var raw map[string]any
	if err := c.CommandResultContext(ctx, "diagnostics.trace_route", params.command(), &raw); err != nil {
		return TraceRouteResult{}, err
	}
	// Unwrap if Zero nests result under "trace_route" or "diagnostics.trace_route".
	target := raw
	if nested, ok := raw["trace_route"].(map[string]any); ok {
		target = nested
	} else if nested, ok := raw["result"].(map[string]any); ok {
		target = nested
	}
	encoded, err := json.Marshal(target)
	if err != nil {
		return TraceRouteResult{Raw: target}, nil
	}
	var out TraceRouteResult
	_ = json.Unmarshal(encoded, &out)
	if out.Action == "" {
		if actionObj, ok := target["action"].(map[string]any); ok {
			if t, ok := actionObj["type"].(string); ok {
				out.Action = t
			}
			if ob, ok := actionObj["outbound"].(string); ok && out.Outbound == "" {
				out.Outbound = ob
			}
		}
	}
	if out.Bypassed == nil {
		if b, ok := target["bypass"].(bool); ok {
			out.Bypassed = &b
		}
	}
	out.decodeRoute(target)
	out.Raw = target
	return out, nil
}

func (c *ControlClient) ActiveFlowsContext(ctx context.Context, limit int, filter map[string]any) ([]FlowRecord, error) {
	return c.queryFlowsContext(ctx, "active_flows", limit, filter)
}

func (c *ControlClient) RecentFlowsContext(ctx context.Context, limit int, filter map[string]any) ([]FlowRecord, error) {
	return c.queryFlowsContext(ctx, "recent_flows", limit, filter)
}

func (c *ControlClient) queryFlowsContext(ctx context.Context, queryName string, limit int, filter map[string]any) ([]FlowRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	if filter == nil {
		filter = map[string]any{}
	}
	params := map[string]any{"limit": limit, "filter": filter}
	var entries []ControlFlowEntry
	if err := c.QueryContext(ctx, queryName, params, &entries); err != nil {
		return nil, err
	}
	records := make([]FlowRecord, 0, len(entries))
	for _, entry := range entries {
		rec := entry.Normalize()
		if rec == nil || rec.FlowID == "" {
			return nil, ErrControlEvidence
		}
		records = append(records, *rec)
	}
	return records, nil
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
			Code    string          `json:"code"`
			Message string          `json:"message"`
			Details json.RawMessage `json:"details"`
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
			// Older kernels report unknown fields only in details. Never forward
			// the full parse error, which can contain sensitive configuration.
			if request["method"] == "config.validate" && response.Error.Code == "invalid_argument" {
				var details []struct{ Message string }
				if json.Unmarshal(response.Error.Details, &details) == nil {
					for _, detail := range details {
						if strings.Contains(detail.Message, "unknown field `detour`") || strings.Contains(detail.Message, "unknown field `fallback_direct`") {
							return &ControlCommandError{Code: response.Error.Code, Message: "unknown field in detour configuration"}
						}
					}
				}
			}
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
