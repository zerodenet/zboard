package zero

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

const controlSocket = "/run/zerodenet/control.sock"

type ConfigurationPublishRequest struct {
	Namespace              string
	DeploymentID           uint
	RuntimeConfig          []byte
	ConfigSHA256           string
	ConnectorKey           string
	RequireEventStateOwner bool
}

type ConfigurationPublishResult struct {
	Output                string
	ActivatedAt           time.Time
	Committed             bool
	MayHaveApplied        bool
	RetirementUnconfirmed bool
}

type ConfigurationPublisher struct {
	Dialer     KernelRemoteDialer
	NewStageID func() string
	Now        func() time.Time
}

func (p ConfigurationPublisher) Publish(ctx context.Context, request ConfigurationPublishRequest) (ConfigurationPublishResult, error) {
	if p.Dialer == nil || (request.Namespace != "" && request.Namespace != "kernel") || request.DeploymentID == 0 || len(request.RuntimeConfig) == 0 || !kernelSHA256Pattern.MatchString(request.ConfigSHA256) || request.ConnectorKey == "" {
		return ConfigurationPublishResult{}, errors.New("invalid Zero configuration publication request")
	}
	session, err := p.Dialer.Dial(ctx)
	if err != nil {
		return ConfigurationPublishResult{}, err
	}
	defer session.Close()
	stop := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer stop()
	if output, err := verifyPublishCapabilities(ctx, session, request.RuntimeConfig); err != nil {
		return ConfigurationPublishResult{Output: strings.TrimSpace(output)}, err
	}
	stageID := uuid.NewString()
	if p.NewStageID != nil {
		stageID = p.NewStageID()
	}
	if strings.TrimSpace(stageID) == "" {
		return ConfigurationPublishResult{}, errors.New("empty Zero configuration staging identity")
	}
	stage := "/tmp/zboard-zero-config-" + stageID
	if output, err := session.Run("install -d -m 0700 "+shellQuote(stage), false); err != nil {
		return ConfigurationPublishResult{Output: strings.TrimSpace(output)}, operationError(ctx, fmt.Errorf("create Zero config staging directory: %w: %s", err, truncateOutput(output)))
	}
	if err := session.Upload(stage+"/runtime.json", "0600", request.RuntimeConfig); err != nil {
		return ConfigurationPublishResult{}, operationError(ctx, err)
	}
	if err := session.Upload(stage+"/zero.env", "0600", []byte("ZERO_PANEL_API_KEY="+request.ConnectorKey+"\n")); err != nil {
		return ConfigurationPublishResult{}, operationError(ctx, err)
	}
	if err := stageKernelEventStateGuard(session, stage, request.RuntimeConfig, request.RequireEventStateOwner); err != nil {
		return ConfigurationPublishResult{}, operationError(ctx, err)
	}
	activatedAt := time.Now().UTC()
	if p.Now != nil {
		activatedAt = p.Now().UTC()
	}
	script := BuildConfigurationPublishScript(stage, request.ConfigSHA256, request.DeploymentID)
	if request.Namespace == "kernel" {
		script = buildConfigurationPublishScript(stage, request.ConfigSHA256, request.DeploymentID, "kernel-config")
	}
	// This command owns a separate remote process group and a stdin lifeline.
	// Give its watchdog time to stop CLI children and release flock before SSH
	// closes; closing the transport alone leaves remote commands orphaned.
	stop()
	output, err := session.RunWithLifetime(ctx, script, true)
	if err != nil {
		if configurationConfirmedUnapplied(output) && (strings.Contains(output, "ZBOARD_CONFIG_HOT_APPLY_UNAVAILABLE") || unsupportedConfigurationCapability(output)) {
			return ConfigurationPublishResult{Output: strings.TrimSpace(output)}, fmt.Errorf("%w：%s", ErrConfigurationCapabilityUnavailable, truncateOutput(output))
		}
		cause := operationError(ctx, fmt.Errorf("apply Zero config without restarting the service: %w: %s", err, truncateOutput(output)))
		if strings.Contains(output, "ZBOARD_CONFIG_RECONCILE_BLOCKED=") {
			cause = operationError(ctx, configurationReconciliationError(output, err))
		} else if strings.Contains(output, "configuration committed") {
			cause = operationError(ctx, fmt.Errorf("Zero 已提交新配置但收尾未完全确认，请核对节点当前状态：%w: %s", err, truncateOutput(output)))
		}
		if !configurationConfirmedUnapplied(output) {
			cause = network.ConfigurationOutcomeUnknown(cause)
		}
		return ConfigurationPublishResult{Output: strings.TrimSpace(output), ActivatedAt: activatedAt, Committed: strings.Contains(output, "ZBOARD_CONFIG_COMMITTED="+request.ConfigSHA256), MayHaveApplied: !configurationConfirmedUnapplied(output), RetirementUnconfirmed: strings.Contains(output, "ZBOARD_CONFIG_RETIREMENT_UNCONFIRMED=1")}, cause
	}
	if err := operationError(ctx, nil); err != nil {
		return ConfigurationPublishResult{MayHaveApplied: true}, network.ConfigurationOutcomeUnknown(err)
	}
	if !strings.Contains(output, "ZBOARD_CONFIG_APPLIED="+request.ConfigSHA256) {
		return ConfigurationPublishResult{MayHaveApplied: true}, network.ConfigurationOutcomeUnknown(errors.New("Zero configuration apply was not confirmed"))
	}
	return ConfigurationPublishResult{Output: strings.TrimSpace(output), ActivatedAt: activatedAt, Committed: true, RetirementUnconfirmed: strings.Contains(output, "ZBOARD_CONFIG_RETIREMENT_UNCONFIRMED=1")}, nil
}

// verifyPublishCapabilities prefers Zero's official control-plane handshake
// (`health` -> `capabilities`) over SSH stream-local when available, and falls
// back transparently to `zero build-info` for historical kernels, non-root
// sudo SSH accounts without direct socket access, or stopped runtimes.
func verifyPublishCapabilities(ctx context.Context, session KernelRemoteSession, runtimeConfig []byte) (string, error) {
	if opener, ok := session.(ControlSocketOpener); ok {
		if caps, health, err := probePublishControlCapabilities(ctx, opener); err == nil && len(caps.Protocols) > 0 {
			info := caps.ToNativeBuildInfo(health.EngineBuildID)
			if err := ValidateNativeBuildInfoConfig(info, runtimeConfig); err != nil {
				return "", err
			}
			if info.FeaturesDeclared && !info.Features["status-api"] {
				return "", fmt.Errorf("%w：当前内核未编译配置热更新控制接口", ErrConfigurationCapabilityUnavailable)
			}
			if RequiresDirectInboundUDP(runtimeConfig) && !caps.SupportsDirectInboundUDP() {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				return "", fmt.Errorf("%w：未确认 direct 入站 UDP 能力，未应用入口 UDP 设置", ErrConfigurationCapabilityUnavailable)
			}
			return "", nil
		} else if err != nil {
			if errors.Is(err, ErrControlContractIncompatible) {
				return "", fmt.Errorf("%w：当前内核控制面契约版本过高，暂不兼容", ErrConfigurationCapabilityUnavailable)
			}
			if ctx.Err() != nil {
				return "", operationError(ctx, ctx.Err())
			}
		}
	}
	info, err := session.Run("/usr/local/bin/zero build-info", true)
	if err != nil {
		if unsupportedConfigurationCapability(info) {
			return info, fmt.Errorf("%w：%s", ErrConfigurationCapabilityUnavailable, truncateOutput(info))
		}
		return "", operationError(ctx, err)
	}
	capabilities, err := ParseNativeBuildInfo(info, runtimeConfig)
	if err != nil {
		return "", err
	}
	if capabilities.FeaturesDeclared && !capabilities.Features["status-api"] {
		return "", fmt.Errorf("%w：当前内核未编译配置热更新控制接口", ErrConfigurationCapabilityUnavailable)
	}
	if RequiresDirectInboundUDP(runtimeConfig) {
		if !SupportsDirectInboundUDP(info) {
			if err := ctx.Err(); err != nil {
				return info, err
			}
			return info, fmt.Errorf("%w：未确认 direct 入站 UDP 能力，未应用入口 UDP 设置", ErrConfigurationCapabilityUnavailable)
		}
	}
	return "", nil
}

func probePublishControlCapabilities(ctx context.Context, opener ControlSocketOpener) (ControlCapabilities, ControlHealth, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := opener.OpenControlSocket(probeCtx, controlSocket)
	if err != nil {
		return ControlCapabilities{}, ControlHealth{}, err
	}
	defer conn.Close()
	stop := context.AfterFunc(probeCtx, func() { _ = conn.Close() })
	defer stop()
	client := NewControlClient(conn)
	health, err := client.Health()
	if err != nil {
		return ControlCapabilities{}, ControlHealth{}, err
	}
	caps, err := client.Capabilities()
	if err != nil {
		return ControlCapabilities{}, health, err
	}
	return caps, health, nil
}

func unsupportedConfigurationCapability(output string) bool {
	message := strings.ToLower(output)
	for _, fact := range []string{"unknown field", "not compiled", "unsupported config schema", "unrecognized subcommand", "unknown command"} {
		if strings.Contains(message, fact) {
			return true
		}
	}
	return false
}

func configurationConfirmedUnapplied(output string) bool {
	if strings.Contains(output, "ZBOARD_CONFIG_COMMITTED=") || strings.Contains(output, "ZBOARD_CONFIG_PHASE=reload") || strings.Contains(output, "ZBOARD_CONFIG_OUTCOME_UNKNOWN=") {
		return false
	}
	for _, marker := range []string{"ZBOARD_CONFIG_SERVICE_UNAVAILABLE", "ZBOARD_CONFIG_CONTROL_UNAVAILABLE", "ZBOARD_CONFIG_HOT_APPLY_UNAVAILABLE", "ZBOARD_CONFIG_VALIDATION_REJECTED_CURRENT_UNCHANGED", "ZBOARD_EVENT_STATE_INITIALIZATION_REQUIRED"} {
		if strings.Contains(output, marker) {
			return true
		}
	}
	return false
}

func RequiresDirectInboundUDP(raw []byte) bool {
	type policy struct {
		Enabled *bool `json:"enabled"`
	}
	var config struct {
		Runtime struct {
			UDP policy `json:"udp"`
		} `json:"runtime"`
		Inbounds []struct {
			UDP      policy `json:"udp"`
			Protocol struct {
				Type string `json:"type"`
			} `json:"protocol"`
		} `json:"inbounds"`
	}
	if json.Unmarshal(raw, &config) != nil {
		return false
	}
	if config.Runtime.UDP.Enabled != nil && !*config.Runtime.UDP.Enabled {
		return false
	}
	for _, inbound := range config.Inbounds {
		if inbound.Protocol.Type == "direct" && (inbound.UDP.Enabled == nil || *inbound.UDP.Enabled) {
			return true
		}
	}
	return false
}

func SupportsDirectInboundUDP(output string) bool {
	for _, line := range strings.Split(output, "\n") {
		raw, found := strings.CutPrefix(strings.TrimSpace(line), "protocol_capabilities:")
		if !found {
			continue
		}
		var protocols []struct {
			Protocol string `json:"protocol"`
			Compiled bool   `json:"compiled"`
			Inbound  struct {
				UDP struct {
					Supported bool `json:"supported"`
				} `json:"udp"`
			} `json:"inbound"`
		}
		if json.Unmarshal([]byte(raw), &protocols) != nil {
			return false
		}
		for _, protocol := range protocols {
			if protocol.Protocol == "direct" {
				return protocol.Compiled && protocol.Inbound.UDP.Supported
			}
		}
	}
	return false
}
