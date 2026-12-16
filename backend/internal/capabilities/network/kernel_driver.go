package network

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	// KernelImplementationZero is the default deeply-supported kernel driver.
	KernelImplementationZero = "zero"
)

// KernelVersionOrder represents the outcome of comparing two kernel versions.
// Unparseable or incomparable versions NEVER collapse to KernelVersionEqual.
type KernelVersionOrder int

const (
	KernelVersionOlder        KernelVersionOrder = -1
	KernelVersionEqual        KernelVersionOrder = 0
	KernelVersionNewer        KernelVersionOrder = 1
	KernelVersionIncomparable KernelVersionOrder = 2
)

// KernelCapabilities declares the management and observability surface
// supported by a given kernel implementation. Non-Zero kernels may support only
// file-based configuration and SSH management without Connector or reverse
// control channels.
type KernelCapabilities struct {
	SupportsControlLink       bool `json:"supports_control_link"`
	SupportsMaintenanceNotify bool `json:"supports_maintenance_notify"`
	SupportsConnector         bool `json:"supports_connector"`
	SupportsHotConfigReload   bool `json:"supports_hot_config_reload"`
	SupportsSSHManagement     bool `json:"supports_ssh_management"`
	RequiresControlHealth     bool `json:"requires_control_health"`
}

// KernelPolicy encapsulates implementation-specific version ordering, platform
// compatibility, health assessment, and action classification so generic node
// lifecycle orchestration never forces other kernels to inherit Zero-only rules.
type KernelPolicy interface {
	Implementation() string
	Capabilities() KernelCapabilities
	CompareVersions(left, right string) KernelVersionOrder
	SupportsPlatform(probe KernelProbe) error
	AssessProbe(probe KernelProbe, artifactAvailable bool) KernelAssessment
	ClassifyAction(probe KernelProbe, desiredVersion, desiredBinarySHA, desiredConfigSHA string) string
}

// KernelPolicyProvider may optionally be implemented by a
// PreparedKernelReconciliation or KernelProbeExecutor to supply a custom
// KernelPolicy. When absent, ZeroKernelPolicy is used for backward compatibility.
type KernelPolicyProvider interface {
	KernelPolicy() KernelPolicy
}

// NormalizeKernelImplementation canonicalizes a node's kernel implementation
// identifier, defaulting empty values to Zero.
func NormalizeKernelImplementation(raw string) string {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return KernelImplementationZero
	}
	return trimmed
}

// NormalizeKernelArch maps common CPU architecture aliases to canonical names
// matching the release-manifest.json v1 contract (`amd64`, `arm64`, etc.).
func NormalizeKernelArch(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "x86_64", "amd64", "x64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	case "armv7l", "armv7", "arm":
		return "arm"
	case "386", "i386", "i686", "x86":
		return "386"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

// PolicyForKernelImplementation returns the default KernelPolicy for an
// implementation identifier. Unknown/external implementations receive a
// standards-compliant GenericFileSSHPolicy without Zero-specific rules.
func PolicyForKernelImplementation(impl string) KernelPolicy {
	normalized := NormalizeKernelImplementation(impl)
	if normalized == KernelImplementationZero {
		return ZeroKernelPolicy{}
	}
	return GenericFileSSHPolicy{Name: normalized}
}

func kernelPolicyFor(candidate any) KernelPolicy {
	if provider, ok := candidate.(KernelPolicyProvider); ok {
		if policy := provider.KernelPolicy(); policy != nil {
			return policy
		}
	}
	return ZeroKernelPolicy{}
}

// ZeroKernelPolicy implements the lifecycle policy for the Zero kernel,
// preserving its historical 0.0.4..0.0.16 -> 0.0.3 line migration rule while
// rejecting unparseable versions as incomparable rather than equal.
type ZeroKernelPolicy struct{}

func (ZeroKernelPolicy) Implementation() string { return KernelImplementationZero }

func (ZeroKernelPolicy) Capabilities() KernelCapabilities {
	return KernelCapabilities{
		SupportsControlLink:       true,
		SupportsMaintenanceNotify: true,
		SupportsConnector:         true,
		SupportsHotConfigReload:   true,
		SupportsSSHManagement:     true,
		RequiresControlHealth:     true,
	}
}

func (ZeroKernelPolicy) SupportsPlatform(probe KernelProbe) error {
	if probe.OperatingSystem != "" && !strings.Contains(strings.ToLower(probe.OperatingSystem), "linux") &&
		!strings.Contains(strings.ToLower(probe.OperatingSystem), "debian") &&
		!strings.Contains(strings.ToLower(probe.OperatingSystem), "ubuntu") &&
		!strings.Contains(strings.ToLower(probe.OperatingSystem), "centos") &&
		!strings.Contains(strings.ToLower(probe.OperatingSystem), "rocky") &&
		!strings.Contains(strings.ToLower(probe.OperatingSystem), "alma") &&
		!strings.Contains(strings.ToLower(probe.OperatingSystem), "fedora") &&
		!strings.Contains(strings.ToLower(probe.OperatingSystem), "alpine") &&
		!strings.Contains(strings.ToLower(probe.OperatingSystem), "arch") &&
		!strings.Contains(strings.ToLower(probe.OperatingSystem), "suse") &&
		!strings.Contains(strings.ToLower(probe.OperatingSystem), "rhel") &&
		!strings.Contains(strings.ToLower(probe.OperatingSystem), "oracle") &&
		!strings.Contains(strings.ToLower(probe.OperatingSystem), "amzn") {
		return fmt.Errorf("%w: automatic Zero installation requires Linux (os=%s arch=%s systemd=%t)", ErrKernelPlatformUnsupported, probe.OperatingSystem, probe.Architecture, probe.Systemd)
	}
	if NormalizeKernelArch(probe.Architecture) != "amd64" || !probe.Systemd {
		return fmt.Errorf("%w: automatic installation requires Linux x86_64/amd64 with systemd (os=%s arch=%s systemd=%t)", ErrKernelPlatformUnsupported, probe.OperatingSystem, probe.Architecture, probe.Systemd)
	}
	return nil
}

func (ZeroKernelPolicy) CompareVersions(left, right string) KernelVersionOrder {
	// Zero-only historical rule: the native Rust rewrite reset numbering to 0.0.3,
	// so migrating from legacy 0.0.4..0.0.16 to 0.0.3 is an upgrade, not a downgrade.
	oldLine := func(v string) bool {
		parts := strings.SplitN(strings.TrimPrefix(strings.TrimSpace(v), "v"), "-", 2)
		core := strings.Split(parts[0], ".")
		if len(core) != 3 || core[0] != "0" || core[1] != "0" {
			return false
		}
		patch, err := strconv.Atoi(core[2])
		return err == nil && patch >= 4 && patch <= 16
	}
	nativeLine := func(v string) bool {
		clean := strings.TrimPrefix(strings.TrimSpace(v), "v")
		return clean == "0.0.3" || strings.HasPrefix(clean, "0.0.3-")
	}
	if oldLine(left) && nativeLine(right) {
		return KernelVersionOlder
	}
	if nativeLine(left) && oldLine(right) {
		return KernelVersionNewer
	}
	return CompareStandardSemver(left, right)
}

func (p ZeroKernelPolicy) AssessProbe(probe KernelProbe, artifactAvailable bool) KernelAssessment {
	if !probe.Installed {
		if p.SupportsPlatform(probe) != nil || !artifactAvailable {
			return KernelAssessment{Status: "unsupported", RecommendedAction: "manual_review"}
		}
		return KernelAssessment{Status: "not_installed", RecommendedAction: "install"}
	}
	if probe.ServiceStatus == "active" && probe.ControlStatus == "healthy" {
		return KernelAssessment{Status: "healthy", RecommendedAction: "check_release"}
	}
	return KernelAssessment{Status: "degraded", RecommendedAction: "repair"}
}

func (p ZeroKernelPolicy) ClassifyAction(probe KernelProbe, desiredVersion, desiredBinarySHA, desiredConfigSHA string) string {
	if !probe.Installed {
		return "install"
	}
	switch p.CompareVersions(probe.Version, desiredVersion) {
	case KernelVersionOlder:
		return "upgrade"
	case KernelVersionNewer, KernelVersionIncomparable:
		return "manual_review"
	}
	if probe.BinarySHA256 != desiredBinarySHA {
		return "repair"
	}
	if probe.ConfigSHA256 != desiredConfigSHA {
		return "configure"
	}
	if probe.ServiceStatus != "active" || probe.ControlStatus != "healthy" {
		return "repair"
	}
	return "none"
}

// GenericFileSSHPolicy implements a kernel-neutral policy suitable for external
// kernels (such as Xray, sing-box, Mihomo) that use standard semantic versioning,
// file-based configuration, and SSH management without requiring Zero Connector,
// reverse control links, or a Zero control socket.
type GenericFileSSHPolicy struct {
	Name            string
	SupportedArches []string // Canonical arch names (e.g. "amd64", "arm64"); empty allows any non-empty arch.
	RequireSystemd  bool
}

func (p GenericFileSSHPolicy) Implementation() string {
	if strings.TrimSpace(p.Name) == "" {
		return "generic"
	}
	return strings.ToLower(strings.TrimSpace(p.Name))
}

func (p GenericFileSSHPolicy) Capabilities() KernelCapabilities {
	return KernelCapabilities{
		SupportsControlLink:       false,
		SupportsMaintenanceNotify: false,
		SupportsConnector:         false,
		SupportsHotConfigReload:   false,
		SupportsSSHManagement:     true,
		RequiresControlHealth:     false,
	}
}

func (p GenericFileSSHPolicy) SupportsPlatform(probe KernelProbe) error {
	arch := NormalizeKernelArch(probe.Architecture)
	if arch == "" {
		return fmt.Errorf("%w: unknown host architecture for %s", ErrKernelPlatformUnsupported, p.Implementation())
	}
	if len(p.SupportedArches) > 0 {
		matched := false
		for _, allowed := range p.SupportedArches {
			if NormalizeKernelArch(allowed) == arch {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("%w: %s does not support architecture %s", ErrKernelPlatformUnsupported, p.Implementation(), probe.Architecture)
		}
	}
	if p.RequireSystemd && !probe.Systemd {
		return fmt.Errorf("%w: %s requires systemd on this host", ErrKernelPlatformUnsupported, p.Implementation())
	}
	return nil
}

func (GenericFileSSHPolicy) CompareVersions(left, right string) KernelVersionOrder {
	return CompareStandardSemver(left, right)
}

func (p GenericFileSSHPolicy) AssessProbe(probe KernelProbe, artifactAvailable bool) KernelAssessment {
	if !probe.Installed {
		if p.SupportsPlatform(probe) != nil || !artifactAvailable {
			return KernelAssessment{Status: "unsupported", RecommendedAction: "manual_review"}
		}
		return KernelAssessment{Status: "not_installed", RecommendedAction: "install"}
	}
	svc := strings.ToLower(strings.TrimSpace(probe.ServiceStatus))
	ctrl := strings.ToLower(strings.TrimSpace(probe.ControlStatus))
	if svc == "" && (ctrl == "" || ctrl == "not_observed") {
		return KernelAssessment{Status: "unknown", RecommendedAction: "detect"}
	}
	if svc != "active" {
		return KernelAssessment{Status: "degraded", RecommendedAction: "repair"}
	}
	// Missing / unsupported / not_provided control status is NOT an error for
	// kernels that do not expose a control plane; only explicit failures degrade.
	if ctrl == "unhealthy" || ctrl == "failed" || ctrl == "error" {
		return KernelAssessment{Status: "degraded", RecommendedAction: "repair"}
	}
	return KernelAssessment{Status: "healthy", RecommendedAction: "check_release"}
}

func (p GenericFileSSHPolicy) ClassifyAction(probe KernelProbe, desiredVersion, desiredBinarySHA, desiredConfigSHA string) string {
	if !probe.Installed {
		return "install"
	}
	switch p.CompareVersions(probe.Version, desiredVersion) {
	case KernelVersionOlder:
		return "upgrade"
	case KernelVersionNewer, KernelVersionIncomparable:
		return "manual_review"
	}
	if desiredBinarySHA != "" && probe.BinarySHA256 != desiredBinarySHA {
		return "repair"
	}
	if desiredConfigSHA != "" && probe.ConfigSHA256 != desiredConfigSHA {
		return "configure"
	}
	svc := strings.ToLower(strings.TrimSpace(probe.ServiceStatus))
	ctrl := strings.ToLower(strings.TrimSpace(probe.ControlStatus))
	if svc != "active" || ctrl == "unhealthy" || ctrl == "failed" || ctrl == "error" {
		return "repair"
	}
	return "none"
}

// CompareStandardSemver compares two semantic versions (`major.minor.patch[-pre][+build]`)
// without any kernel-specific migration overrides. If either version cannot be
// parsed, returns KernelVersionIncomparable (never KernelVersionEqual).
func CompareStandardSemver(left, right string) KernelVersionOrder {
	type parsedVersion struct {
		core       [3]int
		prerelease []string
	}
	parse := func(raw string) (parsedVersion, bool) {
		var result parsedVersion
		trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "v")
		if trimmed == "" {
			return result, false
		}
		// Strip build metadata (+...) before comparing precedence per SemVer 2.0.0.
		if plusIdx := strings.IndexByte(trimmed, '+'); plusIdx >= 0 {
			trimmed = trimmed[:plusIdx]
		}
		versionParts := strings.SplitN(trimmed, "-", 2)
		parts := strings.Split(versionParts[0], ".")
		if len(parts) != 3 {
			return result, false
		}
		for index, part := range parts {
			if part == "" {
				return result, false
			}
			value, err := strconv.Atoi(part)
			if err != nil || value < 0 {
				return result, false
			}
			result.core[index] = value
		}
		if len(versionParts) == 2 {
			if strings.TrimSpace(versionParts[1]) == "" {
				return result, false
			}
			result.prerelease = strings.Split(versionParts[1], ".")
			for _, id := range result.prerelease {
				if id == "" {
					return result, false
				}
			}
		}
		return result, true
	}
	l, lok := parse(left)
	r, rok := parse(right)
	if !lok || !rok {
		return KernelVersionIncomparable
	}
	for index := range l.core {
		if l.core[index] < r.core[index] {
			return KernelVersionOlder
		}
		if l.core[index] > r.core[index] {
			return KernelVersionNewer
		}
	}
	if len(l.prerelease) == 0 && len(r.prerelease) == 0 {
		return KernelVersionEqual
	}
	if len(l.prerelease) == 0 {
		return KernelVersionNewer
	}
	if len(r.prerelease) == 0 {
		return KernelVersionOlder
	}
	for index := 0; index < len(l.prerelease) && index < len(r.prerelease); index++ {
		if l.prerelease[index] == r.prerelease[index] {
			continue
		}
		leftNumber, leftErr := strconv.Atoi(l.prerelease[index])
		rightNumber, rightErr := strconv.Atoi(r.prerelease[index])
		switch {
		case leftErr == nil && rightErr == nil:
			if leftNumber < rightNumber {
				return KernelVersionOlder
			}
			return KernelVersionNewer
		case leftErr == nil:
			return KernelVersionOlder
		case rightErr == nil:
			return KernelVersionNewer
		case l.prerelease[index] < r.prerelease[index]:
			return KernelVersionOlder
		default:
			return KernelVersionNewer
		}
	}
	if len(l.prerelease) < len(r.prerelease) {
		return KernelVersionOlder
	}
	if len(l.prerelease) > len(r.prerelease) {
		return KernelVersionNewer
	}
	return KernelVersionEqual
}
