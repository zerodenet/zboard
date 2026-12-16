package handler

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

// ErrKernelDriverUnsupported is returned when a node declares an external
// `kernel_impl` (e.g. `xray`, `sing-box`, `mihomo`) whose runtime driver is
// not registered. ZBoard NEVER silently falls back to Zero artifacts, Zero
// config compilation, or Zero installation for non-Zero nodes.
var ErrKernelDriverUnsupported = errors.New("kernel implementation is not supported by an installed runtime driver")

// KernelRuntimeDriver binds a node's declared `kernel_impl` to its actual
// runtime lifecycle operations (probe, release resolution, reconciliation).
// Zero is the built-in default driver; external kernels can be registered
// independently without inheriting Zero Connector, control-link, or Zero
// binary artifact logic.
type KernelRuntimeDriver interface {
	Implementation() string
	Policy() network.KernelPolicy
	ValidateProbeTarget(ctx context.Context, node model.Node) error
	Probe(ctx context.Context, node model.Node) (network.KernelProbe, error)
	PrepareReconciliation(ctx context.Context, node model.Node, offlineID string) (network.PreparedKernelReconciliation, error)
}

// KernelConfigPublisher is optionally implemented by external KernelRuntimeDriver
// implementations that support pushing file-based or API-based node configurations.
type KernelConfigPublisher interface {
	PublishNodeConfig(ctx context.Context, node model.Node, triggerEndpointID, requestedBy, operationID uint) (model.ProtocolDeployment, error)
}

// RegisterKernelDriver registers an external runtime driver for a non-Zero
// `kernel_impl` identifier (for example, future Xray / sing-box / Mihomo
// adapters or isolated integration test drivers).
func (h *handlers) RegisterKernelDriver(driver KernelRuntimeDriver) {
	if h == nil || driver == nil {
		return
	}
	impl := network.NormalizeKernelImplementation(driver.Implementation())
	if impl == "" || impl == network.KernelImplementationZero {
		return
	}
	h.kernelDriversMu.Lock()
	defer h.kernelDriversMu.Unlock()
	if h.kernelDrivers == nil {
		h.kernelDrivers = make(map[string]KernelRuntimeDriver)
	}
	h.kernelDrivers[impl] = driver
}

func (h *handlers) lookupKernelRuntimeDriver(impl string) (KernelRuntimeDriver, bool) {
	normalized := network.NormalizeKernelImplementation(impl)
	if normalized == network.KernelImplementationZero {
		return zeroKernelRuntimeDriver{h: h}, true
	}
	if h == nil {
		return nil, false
	}
	h.kernelDriversMu.RLock()
	driver, ok := h.kernelDrivers[normalized]
	h.kernelDriversMu.RUnlock()
	return driver, ok
}

// resolveKernelRuntimeDriver resolves the actual runtime driver for a node.
// Legacy nodes without `kernel_impl` default to Zero; explicitly declared
// non-Zero implementations NEVER silently fall back to Zero!
func (h *handlers) resolveKernelRuntimeDriver(node model.Node) (KernelRuntimeDriver, error) {
	impl := resolveNodeKernelImpl(node.Config)
	if driver, ok := h.lookupKernelRuntimeDriver(impl); ok {
		return driver, nil
	}
	return nil, fmt.Errorf("%w: 节点声明的内核实现 %q 尚未注册运行时驱动，已拒绝回退至 Zero 内核操作", ErrKernelDriverUnsupported, impl)
}

// KernelPolicyForImplementation satisfies KernelDetection's per-implementation
// policy lookup so non-Zero probes are assessed with their own policy.
func (h *handlers) KernelPolicyForImplementation(impl string) network.KernelPolicy {
	if driver, ok := h.lookupKernelRuntimeDriver(impl); ok && driver.Policy() != nil {
		return driver.Policy()
	}
	return network.PolicyForKernelImplementation(impl)
}

func (h *handlers) kernelCapabilitiesForImpl(impl string) network.KernelCapabilities {
	if driver, ok := h.lookupKernelRuntimeDriver(impl); ok && driver.Policy() != nil {
		return driver.Policy().Capabilities()
	}
	return network.PolicyForKernelImplementation(impl).Capabilities()
}

// zeroKernelRuntimeDriver is the built-in deeply integrated runtime driver for Zero.
type zeroKernelRuntimeDriver struct {
	h *handlers
}

func (zeroKernelRuntimeDriver) Implementation() string {
	return network.KernelImplementationZero
}

func (zeroKernelRuntimeDriver) Policy() network.KernelPolicy {
	return network.ZeroKernelPolicy{}
}

func (d zeroKernelRuntimeDriver) ValidateProbeTarget(ctx context.Context, node model.Node) error {
	if d.h.controlLinkHub().Get(node.ID) != nil {
		return nil
	}
	node.SSHPrivilegeConfigured = node.SSHPrivilegePassword != ""
	return d.h.validateNodeSSH(node)
}

func (d zeroKernelRuntimeDriver) Probe(ctx context.Context, node model.Node) (network.KernelProbe, error) {
	node.SSHPrivilegeConfigured = node.SSHPrivilegePassword != ""
	if session := d.h.controlLinkHub().Get(node.ID); session != nil {
		probe, linkErr := d.h.probeNodeKernelViaControlLink(ctx, node, session)
		if linkErr == nil {
			out := kernelProbeCapability(probe)
			out.Implementation = network.KernelImplementationZero
			return out, nil
		}
		if d.h.validateNodeSSH(node) != nil {
			return network.KernelProbe{}, linkErr
		}
	}
	probe, err := d.h.probeNodeKernelContext(ctx, node)
	if err != nil {
		return network.KernelProbe{}, err
	}
	out := kernelProbeCapability(probe)
	out.Implementation = network.KernelImplementationZero
	return out, nil
}

func (d zeroKernelRuntimeDriver) PrepareReconciliation(ctx context.Context, node model.Node, offlineID string) (network.PreparedKernelReconciliation, error) {
	if err := d.h.validateNodeSSH(node); err != nil {
		return nil, err
	}
	if strings.TrimSpace(offlineID) != "" {
		if node.SSHVerifiedAt == nil || node.SSHHostKeyFingerprint == "" {
			return nil, errors.New("verify node SSH identity before offline installation")
		}
	}
	return preparedHandlerKernelReconciliation{h: d.h, node: node, offlineID: strings.TrimSpace(offlineID)}, nil
}

// ensureZeroKernelNode guards Zero-exclusive workflows (such as Zero one-line
// bootstrap, Zero offline binary upload, and Zero rollback) against running on
// nodes explicitly configured for another kernel implementation.
func (h *handlers) ensureZeroKernelNode(node model.Node, feature string) error {
	impl := resolveNodeKernelImpl(node.Config)
	if impl == network.KernelImplementationZero {
		return nil
	}
	return fmt.Errorf("%w: 节点内核实现为 %q，不支持 Zero 专属操作（%s）", ErrKernelDriverUnsupported, impl, feature)
}

func isZeroKernelNode(node model.Node) bool {
	return resolveNodeKernelImpl(node.Config) == network.KernelImplementationZero
}

func (h *handlers) formatUnsupportedKernelMessage(node model.Node, operation string) string {
	impl := resolveNodeKernelImpl(node.Config)
	return fmt.Sprintf("节点内核实现 %q 暂未注册 %s 运行时支持，已禁止静默回退到 Zero 内核", impl, operation)
}
