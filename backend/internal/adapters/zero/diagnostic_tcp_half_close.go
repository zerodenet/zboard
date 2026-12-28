package zero

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const (
	// DiagnosticTCPHalfCloseCapability is the stable zero.api.v2 capability
	// feature advertised strictly in `result.capabilities.features` when the
	// Zero kernel provides `diagnostics.probe_tcp_half_close` (Core #164).
	DiagnosticTCPHalfCloseCapability = "diagnostic_tcp_half_close_v1"

	// DiagnosticTCPHalfCloseMethod is the Zero control-API command method for
	// on-demand single-outbound TCP half-close diagnostics.
	DiagnosticTCPHalfCloseMethod = "diagnostics.probe_tcp_half_close"

	// DiagnosticTCPHalfCloseProtocol identifies the fixed synthetic wire
	// protocol spoken with the deployer's controlled echo target.
	DiagnosticTCPHalfCloseProtocol = "zero-tcp-half-close/v1"

	// DiagnosticTCPHalfCloseRequestTimeout bounds a single diagnostic RPC call
	// across control-link or SSH stream-local transport.
	DiagnosticTCPHalfCloseRequestTimeout = 15 * time.Second
)

// TCPHalfCloseTargetProbe validates a minimal temporary document containing
// `runtime.tcp_half_close_probe_target` with the node's Zero binary so SSH-only
// publication never emits the field to legacy kernels that reject unknown
// runtime fields under `deny_unknown_fields`. Runs after DeviceLoadProbe so
// `$load_binary` is already resolved.
const TCPHalfCloseTargetProbe = `
if [ -n "$load_binary" ]; then
  hc_probe=$(mktemp "${TMPDIR:-/tmp}/zboard-hc.XXXXXXXX") || hc_probe=""
  if [ -n "$hc_probe" ]; then
    cat > "$hc_probe" <<'ZBOARD_TCP_HALF_CLOSE_TARGET'
{"inbounds":[{"tag":"probe","listen":{"address":"127.0.0.1","port":0},"protocol":{"type":"direct"}}],"outbounds":[],"route":{"final":{"type":"direct"},"rules":[]},"runtime":{"tcp_half_close_probe_target":"127.0.0.1:18080"}}
ZBOARD_TCP_HALF_CLOSE_TARGET
    if hc_result=$("$load_binary" validate "$hc_probe" 2>&1); then
      printf 'ZBOARD_TCP_HALF_CLOSE_TARGET=1\n'
    else
      case "$hc_result" in
        *"unknown field"*tcp_half_close_probe_target*|*"unknown field"*runtime*) printf 'ZBOARD_TCP_HALF_CLOSE_TARGET=0\n' ;;
      esac
    fi
    rm -f "$hc_probe"
  fi
fi
`

// SupportsDiagnosticTCPHalfClose reports whether Zero's `capabilities.features`
// strictly advertises `diagnostic_tcp_half_close_v1`. Build features and kernel
// version strings are intentionally ignored so legacy kernels are never assumed
// to support half-close diagnostics.
func (c ControlCapabilities) SupportsDiagnosticTCPHalfClose() bool {
	for _, feature := range c.Features {
		if feature == DiagnosticTCPHalfCloseCapability {
			return true
		}
	}
	return false
}

// TCPHalfCloseProbeParams is the strict wire request for
// `diagnostics.probe_tcp_half_close`. Callers can only pick a target outbound
// tag (and optional correlation operation_id); probe target and synthetic
// payloads are exclusively controlled by the Zero runtime.
type TCPHalfCloseProbeParams struct {
	TargetTag   string `json:"target_tag"`
	OperationID string `json:"operation_id,omitempty"`
}

func (p TCPHalfCloseProbeParams) command() (map[string]any, error) {
	targetTag := strings.TrimSpace(p.TargetTag)
	if targetTag == "" {
		return nil, errors.New("target_tag must not be empty")
	}
	cmd := map[string]any{
		"target_tag": targetTag,
	}
	if opID := strings.TrimSpace(p.OperationID); opID != "" {
		cmd["operation_id"] = opID
	}
	return cmd, nil
}

// TCPHalfCloseStepOutcome mirrors Zero's step-1 control connection summary.
type TCPHalfCloseStepOutcome struct {
	Status        string  `json:"status"`
	LatencyMS     *uint64 `json:"latency_ms,omitempty"`
	BytesSent     uint64  `json:"bytes_sent"`
	BytesReceived uint64  `json:"bytes_received"`
	Stage         string  `json:"stage,omitempty"`
	ErrorCode     string  `json:"error_code,omitempty"`
	Reason        string  `json:"reason,omitempty"`
}

// TCPHalfCloseSecondStepOutcome mirrors Zero's step-2 half-close summary.
type TCPHalfCloseSecondStepOutcome struct {
	Status                string  `json:"status"`
	LatencyMS             *uint64 `json:"latency_ms,omitempty"`
	BytesSent             uint64  `json:"bytes_sent"`
	BytesReceived         uint64  `json:"bytes_received"`
	EarlyResponseDetected bool    `json:"early_response_detected"`
	EOFBeforeResponse     bool    `json:"eof_before_response"`
	TimedOut              bool    `json:"timed_out"`
	Stage                 string  `json:"stage,omitempty"`
	ErrorCode             string  `json:"error_code,omitempty"`
	Reason                string  `json:"reason,omitempty"`
}

// TCPHalfCloseProbeResult mirrors Zero's structured `diagnostics.probe_tcp_half_close`
// command result (Core #164).
type TCPHalfCloseProbeResult struct {
	OperationID                      string                         `json:"operation_id,omitempty"`
	CoreInstanceID                   string                         `json:"core_instance_id,omitempty"`
	OperationKind                    string                         `json:"operation_kind,omitempty"`
	Protocol                         string                         `json:"protocol,omitempty"`
	TargetTag                        string                         `json:"target_tag"`
	ActualOutboundTag                string                         `json:"actual_outbound_tag,omitempty"`
	ProbeTarget                      string                         `json:"probe_target,omitempty"`
	Verdict                          string                         `json:"verdict"`
	TerminalStatus                   string                         `json:"terminal_status,omitempty"`
	FailureStage                     string                         `json:"failure_stage,omitempty"`
	ErrorCode                        string                         `json:"error_code,omitempty"`
	Reason                           string                         `json:"reason,omitempty"`
	Control                          *TCPHalfCloseStepOutcome       `json:"control,omitempty"`
	HalfClose                        *TCPHalfCloseSecondStepOutcome `json:"half_close,omitempty"`
	AffectsPolicySelection           bool                           `json:"affects_policy_selection"`
	AffectsOutboundHealth            bool                           `json:"affects_outbound_health"`
	BypassesOutboundHealthQuarantine bool                           `json:"bypasses_outbound_health_quarantine"`
	TimeoutMS                        uint64                         `json:"timeout_ms,omitempty"`
	DNSBudgetMS                      uint64                         `json:"dns_budget_ms,omitempty"`
	TransportBudgetMS                uint64                         `json:"transport_budget_ms,omitempty"`
	DeadlineCapped                   bool                           `json:"deadline_capped,omitempty"`
	StartedAtUnixMS                  *int64                         `json:"started_at_unix_ms,omitempty"`
	CompletedAtUnixMS                *int64                         `json:"completed_at_unix_ms,omitempty"`
	DurationMS                       *uint64                        `json:"duration_ms,omitempty"`
}

// ProbeTCPHalfCloseContext invokes Zero's `diagnostics.probe_tcp_half_close`
// command over the current control client with a bounded timeout. Callers MUST
// check `CapabilitiesContext(...).SupportsDiagnosticTCPHalfClose()` first and
// never fall back to ordinary URL speed tests when unsupported.
func (c *ControlClient) ProbeTCPHalfCloseContext(ctx context.Context, params TCPHalfCloseProbeParams) (TCPHalfCloseProbeResult, error) {
	cmdParams, err := params.command()
	if err != nil {
		return TCPHalfCloseProbeResult{}, err
	}
	reqCtx, cancel := withDiagnosticTCPHalfCloseTimeout(ctx)
	defer cancel()

	var raw map[string]any
	if err := c.CommandResultContext(reqCtx, DiagnosticTCPHalfCloseMethod, cmdParams, &raw); err != nil {
		return TCPHalfCloseProbeResult{}, err
	}
	target := raw
	if nested, ok := raw["probe_tcp_half_close"].(map[string]any); ok {
		target = nested
	} else if nested, ok := raw["result"].(map[string]any); ok {
		target = nested
	}
	encoded, err := json.Marshal(target)
	if err != nil {
		return TCPHalfCloseProbeResult{}, ErrControlEvidence
	}
	var out TCPHalfCloseProbeResult
	if err := json.Unmarshal(encoded, &out); err != nil {
		return TCPHalfCloseProbeResult{}, ErrControlEvidence
	}
	out.Verdict = strings.ToLower(strings.TrimSpace(out.Verdict))
	switch out.Verdict {
	case "passed", "failed", "inconclusive":
	default:
		return TCPHalfCloseProbeResult{}, ErrControlEvidence
	}
	if strings.TrimSpace(out.TargetTag) == "" {
		out.TargetTag = strings.TrimSpace(params.TargetTag)
	}
	return out, nil
}

func withDiagnosticTCPHalfCloseTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		return context.WithTimeout(context.Background(), DiagnosticTCPHalfCloseRequestTimeout)
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= DiagnosticTCPHalfCloseRequestTimeout {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, DiagnosticTCPHalfCloseRequestTimeout)
}
