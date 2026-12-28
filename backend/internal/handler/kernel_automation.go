package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"gorm.io/gorm"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

const (
	zeroReleaseAPI       = "https://api.github.com/repos/zerodenet/core/releases/latest"
	zeroReleasesAPI      = "https://api.github.com/repos/zerodenet/core/releases?per_page=30"
	zeroReleaseByTagAPI  = "https://api.github.com/repos/zerodenet/core/releases/tags/"
	zeroLinuxGNUAsset    = "zero-linux-x86_64.tar.gz"
	zeroLinuxMuslAsset   = "zero-linux-x86_64-musl.tar.gz"
	zeroArtifactMaxBytes = 128 << 20
	zeroControlSocket    = "/run/zerodenet/control.sock"
)

var (
	errKernelOperationRunning    = network.ErrKernelOperationRunning
	errKernelPlatformUnsupported = network.ErrKernelPlatformUnsupported
	stableZeroTagPattern         = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
	publishedZeroTagPattern      = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z][0-9A-Za-z.-]*)?$`)
	managedZeroArtifactPattern   = regexp.MustCompile(`^zero-v[0-9]+\.[0-9]+\.[0-9]+-linux-x86_64-musl\.tar\.gz$`)
	localZeroVersionPattern      = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z][0-9A-Za-z.-]*)?$`)
	localZeroArtifactPattern     = regexp.MustCompile(`^zero-v[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z][0-9A-Za-z.-]*)?-linux-x86_64-musl\.tar\.gz$`)
	sha256Pattern                = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type zeroRelease struct {
	Version        string `json:"version"`
	Tag            string `json:"tag"`
	Prerelease     bool   `json:"prerelease"`
	ArtifactName   string `json:"artifact_name,omitempty"`
	ArtifactURL    string `json:"artifact_url"`
	ArtifactSHA256 string `json:"artifact_sha256"`
	BinaryName     string `json:"binary_name,omitempty"`
	BinarySHA256   string `json:"binary_sha256,omitempty"`
	GitCommit      string `json:"git_commit,omitempty"`
	TrustSource    string `json:"trust_source,omitempty"`
	ArtifactSize   int64  `json:"artifact_size"`
	LocalPath      string `json:"-"`
	OfflineID      string `json:"-"`
	PlatformOS     string `json:"-"`
	PlatformArch   string `json:"-"`
	PlatformABI    string `json:"-"`
}

type githubRelease struct {
	TagName     string    `json:"tag_name"`
	Prerelease  bool      `json:"prerelease"`
	Draft       bool      `json:"draft"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
	} `json:"assets"`
}

type zeroReleaseOption struct {
	Version       string    `json:"version"`
	Tag           string    `json:"tag"`
	PublishedAt   time.Time `json:"published_at"`
	Prerelease    bool      `json:"prerelease"`
	GNUAvailable  bool      `json:"gnu_available"`
	MuslAvailable bool      `json:"musl_available"`
}

type kernelReconcileRequest struct {
	Version              string `json:"version"`
	AllowDowngrade       bool   `json:"allow_downgrade"`
	CachedArtifactSHA256 string `json:"cached_artifact_sha256,omitempty"`
}

type kernelProbe struct {
	OperatingSystem             string
	Architecture                string
	Libc                        string
	Systemd                     bool
	Installed                   bool
	Version                     string
	BinarySHA256                string
	ConfigSHA256                string
	ServiceStatus               string
	ControlStatus               string
	DeviceLoad                  bool
	DeviceLoadKnown             bool
	ControlLink                 bool
	ControlLinkKnown            bool
	ControlLinkExtended         bool
	ControlLinkExtendedKnown    bool
	ControlLinkDetour           bool
	ControlLinkDetourKnown      bool
	DiagnosticTCPHalfClose      bool
	DiagnosticTCPHalfCloseKnown bool
	SSHVerified                 bool
}

type preparedHandlerKernelReconciliation struct {
	h         *handlers
	node      model.Node
	offlineID string
}

func (h *handlers) PrepareKernelReconciliation(ctx context.Context, nodeID uint) (network.PreparedKernelReconciliation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	node, err := h.loadNode(nodeID)
	if err != nil {
		return nil, err
	}
	driver, err := h.resolveKernelRuntimeDriver(node)
	if err != nil {
		return nil, err
	}
	return driver.PrepareReconciliation(ctx, node, "")
}

func (p preparedHandlerKernelReconciliation) KernelPolicy() network.KernelPolicy {
	return network.ZeroKernelPolicy{}
}

func (p preparedHandlerKernelReconciliation) Probe(ctx context.Context) (network.KernelProbe, error) {
	if err := p.h.ensureZeroKernelNode(p.node, "probe"); err != nil {
		return network.KernelProbe{}, err
	}
	probe, err := p.h.probeNodeKernelContext(ctx, p.node)
	if err != nil {
		return network.KernelProbe{}, err
	}
	out := kernelProbeCapability(probe)
	out.Implementation = network.KernelImplementationZero
	return out, nil
}

func (p preparedHandlerKernelReconciliation) ResolveRelease(ctx context.Context, probe network.KernelProbe, version string) (network.PreparedKernelRelease, error) {
	if err := p.h.ensureZeroKernelNode(p.node, "resolve_release"); err != nil {
		return nil, err
	}
	if p.offlineID != "" {
		return p.h.prepareOfflineKernelRelease(ctx, p.node, p.offlineID, version, kernelProbeFromCapability(probe))
	}
	release, err := p.h.resolveZeroRelease(ctx, kernelProbeFromCapability(probe), version)
	if err != nil {
		return nil, err
	}
	return preparedHandlerKernelRelease{h: p.h, node: p.node, release: release}, nil
}

func kernelProbeCapability(probe kernelProbe) network.KernelProbe {
	return network.KernelProbe{
		Implementation:  network.KernelImplementationZero,
		OperatingSystem: probe.OperatingSystem,
		Architecture:    probe.Architecture,
		Libc:            probe.Libc,
		Systemd:         probe.Systemd,
		Installed:       probe.Installed,
		Version:         probe.Version,
		BinarySHA256:    probe.BinarySHA256,
		ConfigSHA256:    probe.ConfigSHA256,
		ServiceStatus:   probe.ServiceStatus,
		ControlStatus:   probe.ControlStatus,
		SSHVerified:     probe.SSHVerified,
	}
}

func kernelProbeFromCapability(probe network.KernelProbe) kernelProbe {
	return kernelProbe{
		OperatingSystem: probe.OperatingSystem,
		Architecture:    probe.Architecture,
		Libc:            probe.Libc,
		Systemd:         probe.Systemd,
		Installed:       probe.Installed,
		Version:         probe.Version,
		BinarySHA256:    probe.BinarySHA256,
		ConfigSHA256:    probe.ConfigSHA256,
		ServiceStatus:   probe.ServiceStatus,
		ControlStatus:   probe.ControlStatus,
		SSHVerified:     probe.SSHVerified,
	}
}

func kernelReleaseCapability(release zeroRelease) network.KernelRelease {
	return network.KernelRelease{
		Version:        release.Version,
		ArtifactURL:    release.ArtifactURL,
		ArtifactSHA256: release.ArtifactSHA256,
		ArtifactSize:   release.ArtifactSize,
	}
}

type pendingNodeCredential struct {
	Raw       string
	Encrypted string
	Prefix    string
	IsNew     bool
}

type preparedHandlerKernelRelease struct {
	h       *handlers
	node    model.Node
	release zeroRelease
}

func (p preparedHandlerKernelRelease) Descriptor() network.KernelRelease {
	return kernelReleaseCapability(p.release)
}

func (p preparedHandlerKernelRelease) PrepareTrafficCredential(ctx context.Context) (*network.KernelEncryptedCredential, error) {
	return p.h.prepareNodeTrafficReportCredential(ctx, p.node)
}

func (p preparedHandlerKernelRelease) PrepareActivation(ctx context.Context) (network.PreparedKernelActivation, error) {
	credential, err := p.h.nodeConnectorCredential(p.node)
	if err != nil {
		return nil, err
	}
	if err := p.h.services.NodeCredentialReconciliation(p.h.credentialCipher, true).ReconcileNode(ctx, p.node.ID); err != nil {
		return nil, fmt.Errorf("reconcile node subscription credentials: %w", err)
	}
	runtimeConfig, configSHA, err := p.h.compileNodeRuntimeConfigContext(ctx, p.node, credential.Raw, p.release.Version)
	if err != nil {
		return nil, err
	}
	return &preparedHandlerKernelActivation{
		h: p.h, node: p.node, release: p.release, runtimeConfig: runtimeConfig,
		configSHA: configSHA, credential: credential,
	}, nil
}

type preparedHandlerKernelActivation struct {
	h             *handlers
	node          model.Node
	release       zeroRelease
	runtimeConfig []byte
	configSHA     string
	credential    pendingNodeCredential
}

func (p *preparedHandlerKernelActivation) ConfigSHA256() string { return p.configSHA }

func (p *preparedHandlerKernelActivation) ConnectorCredential() (network.KernelEncryptedCredential, bool) {
	if !p.credential.IsNew {
		return network.KernelEncryptedCredential{}, false
	}
	return network.KernelEncryptedCredential{Ciphertext: p.credential.Encrypted, Prefix: p.credential.Prefix}, true
}

func (p *preparedHandlerKernelActivation) ConnectorSnapshot() network.KernelConnectorSnapshot {
	return kernelConnectorSnapshot(p.node)
}

func (p *preparedHandlerKernelActivation) Materialize(ctx context.Context) (network.PreparedKernelMaterialization, error) {
	var binary []byte
	var binarySHA string
	var err error
	if p.release.OfflineID != "" {
		binary, err = p.h.loadLocalKernelBinary(ctx, p.release.OfflineID, p.release.Version, p.release.PlatformOS, p.release.PlatformArch, p.release.PlatformABI)
		binarySHA = p.release.OfflineID
	} else {
		binary, binarySHA, err = p.h.downloadZeroBinaryWithCache(ctx, p.release)
	}
	if err != nil {
		return nil, err
	}
	return &preparedHandlerKernelMaterialization{
		h: p.h, node: p.node, binary: binary, binarySHA: binarySHA,
		runtimeConfig: p.runtimeConfig, connectorKey: p.credential.Raw,
		targetVersion: p.release.Version,
		offlineVersion: func() string {
			if p.release.OfflineID != "" {
				return p.release.Version
			}
			return ""
		}(),
	}, nil
}

func (p *preparedHandlerKernelActivation) Verify(ctx context.Context, expectedBinarySHA string) (network.KernelProbe, error) {
	probe, err := p.h.verifyNodeKernelStable(ctx, p.node, expectedBinarySHA)
	if err != nil {
		return network.KernelProbe{}, err
	}
	return kernelProbeCapability(probe), nil
}

func (p *preparedHandlerKernelActivation) WaitConnector(ctx context.Context, activationStartedAt time.Time) (time.Time, error) {
	return p.h.services.ConnectorActivityObserver().Wait(ctx, p.node.ID, activationStartedAt)
}

func (p *preparedHandlerKernelActivation) InvalidateConnectorCredential() {
	p.h.invalidateZeroEventCredential(p.node.ID)
}

type preparedHandlerKernelMaterialization struct {
	h                 *handlers
	node              model.Node
	binary            []byte
	binarySHA         string
	runtimeConfig     []byte
	connectorKey      string
	offlineVersion    string
	targetVersion     string
	configurationOnly bool
	preserveRuntime   bool
}

func (p *preparedHandlerKernelMaterialization) BinarySHA256() string { return p.binarySHA }

func (p *preparedHandlerKernelMaterialization) Install(ctx context.Context, operationID uint) error {
	// An already observed node can reconcile a matching binary without restart.
	// First initialization must establish event-state ownership even on a VPS
	// where an earlier node installed the same kernel binary.
	probe, err := p.h.probeNodeKernelContext(ctx, p.node)
	if err != nil {
		return err
	}
	if p.node.LastSeenAt != nil && probe.Installed && probe.BinarySHA256 == p.binarySHA && probe.Version == p.targetVersion && probe.ServiceStatus == "active" {
		p.configurationOnly = true

		// Share publication ownership, durable unknown outcomes and receipt
		// reconciliation with ordinary configuration delivery.
		deployment, _, err := p.h.publishNodeConfigWithOwnerLocked(ctx, p.node.ID, 0, 0, operationID, false, time.Now())
		p.preserveRuntime = err == nil || errors.Is(err, network.ErrConfigurationOutcomeUnknown)
		if err == nil && deployment.AppliedConfigSHA256 == "" {
			return network.ConfigurationOutcomeUnknown(errors.New("missing applied configuration digest"))
		}
		return err
	}

	if p.offlineVersion != "" {
		return (zeroadapter.KernelInstaller{Dialer: zeroKernelRemoteDialer{h: p.h, node: p.node}}).Install(ctx, zeroadapter.KernelInstallRequest{OperationID: operationID, Binary: p.binary, BinarySHA256: p.binarySHA, RuntimeConfig: p.runtimeConfig, ConnectorKey: p.connectorKey, UseSCP: true, ExpectedVersion: p.offlineVersion, PreserveLegacyEventState: p.node.LastSeenAt != nil})
	}
	return p.h.installNodeKernel(ctx, p.node, operationID, p.binary, p.binarySHA, p.runtimeConfig, p.connectorKey, p.targetVersion)
}

func (p *preparedHandlerKernelMaterialization) Rollback(ctx context.Context, operationID uint) error {
	if p.configurationOnly {
		return errors.New("native configuration rollback belongs to the apply transaction")
	}

	return p.h.rollbackNodeKernel(ctx, p.node, operationID)
}

func (p *preparedHandlerKernelMaterialization) PreservesRuntimeOnFailure() bool {
	return p.configurationOnly && p.preserveRuntime
}

func (h *handlers) LatestKernelReleaseHandler(w http.ResponseWriter, r *http.Request) {
	if _, err := h.requireAdmin(w, r); err != nil {
		return
	}
	var release zeroRelease
	var err error
	if h.zeroNativeAccess {
		release, err = resolveLocalNativeZeroRelease(h.zeroArtifactDir, h.zeroLocalVersion)
	} else {
		client, _, clientErr := h.kernelReleaseHTTPClient(r.Context())
		if clientErr != nil {
			BadRequest(w, zeroadapter.FormatReleaseStageError("初始化发布源代理客户端", clientErr))
			return
		}
		release, err = resolveLatestZeroReleaseWithClient(r.Context(), client)
	}
	if err != nil {
		ServerError(w, errors.New(zeroadapter.SanitizeDiagnosticError(err.Error())))
		return
	}
	OK(w, release)
}

func (h *handlers) KernelReleasesHandler(w http.ResponseWriter, r *http.Request) {
	if _, err := h.requireAdmin(w, r); err != nil {
		return
	}
	if h.zeroNativeAccess {
		release, err := resolveLocalNativeZeroRelease(h.zeroArtifactDir, h.zeroLocalVersion)
		if err != nil {
			ServerError(w, fmt.Errorf("resolve configured Zero release: %w", err))
			return
		}
		OK(w, []zeroReleaseOption{{
			Version: release.Version, Tag: release.Tag, Prerelease: release.Prerelease, GNUAvailable: false, MuslAvailable: true,
		}})
		return
	}
	client, _, clientErr := h.kernelReleaseHTTPClient(r.Context())
	if clientErr != nil {
		BadRequest(w, zeroadapter.FormatReleaseStageError("初始化发布源代理客户端", clientErr))
		return
	}
	releases, err := listInstallableZeroReleasesWithClient(r.Context(), client)
	if err != nil {
		ServerError(w, errors.New(zeroadapter.SanitizeDiagnosticError(err.Error())))
		return
	}
	for index := range releases {
		if releases[index].MuslAvailable {
			continue
		}
		if _, err := resolveManagedZeroRelease(h.zeroArtifactDir, zeroRelease{
			Version: releases[index].Version,
			Tag:     releases[index].Tag,
		}); err == nil {
			releases[index].MuslAvailable = true
		}
	}
	OK(w, releases)
}

func (h *handlers) NodeKernelStateHandler(w http.ResponseWriter, r *http.Request) {
	claims, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	nodeID, err := parsePathID(r.URL.Path, "/api/v1/nodes/")
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	result, err := h.services.KernelHistory().Get(r.Context(), network.KernelDetectionRequest{NodeID: nodeID, ActorID: claims.UserID})
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			NotFound(w)
			return
		}
		if errors.Is(err, network.ErrKernelPermission) {
			Forbidden(w, err.Error())
			return
		}
		ServerError(w, err)
		return
	}
	hub := h.controlLinkHub()
	link := hub.Status(nodeID)
	diagTargets, _ := h.services.NetworkInventory.DiagnosticEndpoints(r.Context(), nodeID)
	runtimeHealth := hub.runtimeHealth(nodeID, result.NodeAddress, diagTargets, link, time.Now().UTC())
	result.State = enrichNetworkKernelStateWithRuntimeHealth(result.State, link, runtimeHealth)
	OK(w, result)
}

func enrichNetworkKernelStateFromControlLink(state network.KernelState, link zeroControlLinkStatus) network.KernelState {
	return enrichNetworkKernelStateWithRuntimeHealth(state, link, nil)
}

func enrichNetworkKernelStateWithRuntimeHealth(state network.KernelState, link zeroControlLinkStatus, runtimeHealth *nodeRuntimeHealthSummary) network.KernelState {
	if !link.Online && runtimeHealth == nil {
		return state
	}
	ver := strings.TrimPrefix(strings.TrimSpace(link.Version), "v")
	if ver != "" && (state.InstalledVersion == "" || state.Status == "" || state.Status == "not_installed" || (state.Status == "unknown" && state.Phase != "outcome_unknown")) {
		state.InstalledVersion = ver
	}
	seenAt := link.HealthUpdatedAt
	if seenAt == nil && runtimeHealth != nil {
		seenAt = runtimeHealth.CheckedAt
	}
	if seenAt == nil {
		seenAt = link.ConnectedAt
	}
	preserveMaintenanceFailure := state.ActiveOperationID != nil ||
		state.Status == "reconciling" ||
		state.Status == "publishing" ||
		state.Status == "rollback_failed" ||
		state.Status == "apply_failed" ||
		(state.Status == "unknown" && state.Phase == "outcome_unknown") ||
		(state.Status == "failed" && (strings.TrimSpace(state.LastError) != "" || state.Phase == "rolled_back" || (state.DesiredVersion != "" && state.DesiredVersion != state.InstalledVersion)))
	if preserveMaintenanceFailure {
		if link.Online {
			state.ServiceStatus = "active"
			state.ControlStatus = "healthy"
		}
		if seenAt != nil && (state.LastDetectedAt == nil || state.LastDetectedAt.Before(*seenAt)) {
			state.LastDetectedAt = seenAt
		}
		return state
	}
	if runtimeHealth != nil && (runtimeHealth.Status == nodeDiagnosticDegraded || runtimeHealth.Status == nodeDiagnosticError) {
		state.Status = "degraded"
		state.Phase = "idle"
		if link.Online {
			state.ServiceStatus = "active"
			state.ControlStatus = "healthy"
		}
		if strings.TrimSpace(runtimeHealth.Summary) != "" {
			state.LastError = runtimeHealth.Summary
		}
		if seenAt != nil && (state.LastDetectedAt == nil || state.LastDetectedAt.Before(*seenAt)) {
			state.LastDetectedAt = seenAt
		}
		return state
	}
	if hasConfirmedHealthyRuntimeEvidence(runtimeHealth) {
		state.Status = "healthy"
		state.Phase = "idle"
		if state.RecommendedAction == "" || state.RecommendedAction == "detect" || state.RecommendedAction == "install" || state.RecommendedAction == "repair" || state.RecommendedAction == "retry" {
			state.RecommendedAction = "check_release"
		}
		state.ServiceStatus = "active"
		state.ControlStatus = "healthy"
		state.LastError = ""
		if seenAt != nil {
			if state.LastDetectedAt == nil || state.LastDetectedAt.Before(*seenAt) {
				state.LastDetectedAt = seenAt
			}
			if state.LastHealthyAt == nil || state.LastHealthyAt.Before(*seenAt) {
				state.LastHealthyAt = seenAt
			}
		}
		return state
	}
	if link.Online {
		state.ServiceStatus = "active"
		state.ControlStatus = "healthy"
	}
	if seenAt != nil && (state.LastDetectedAt == nil || state.LastDetectedAt.Before(*seenAt)) {
		state.LastDetectedAt = seenAt
	}
	if state.Status == "degraded" || (runtimeHealth != nil && strings.TrimSpace(runtimeHealth.LastAnomalySummary) != "") {
		state.Status = "degraded"
		if strings.TrimSpace(state.LastError) == "" && runtimeHealth != nil && strings.TrimSpace(runtimeHealth.LastAnomalySummary) != "" {
			state.LastError = runtimeHealth.LastAnomalySummary
		}
		return state
	}
	if runtimeHealth != nil && (runtimeHealth.Status == nodeDiagnosticUnknown || runtimeHealth.Status == nodeDiagnosticStale || runtimeHealth.Status == nodeDiagnosticPending || runtimeHealth.Stale) {
		if state.Status == "" || state.Status == "healthy" || state.Status == "not_installed" {
			state.Status = "unknown"
		}
		return state
	}
	if state.Status == "" || state.Status == "not_installed" {
		state.Status = "unknown"
	}
	return state
}

func (h *handlers) NodeKernelDetectHandler(w http.ResponseWriter, r *http.Request) {
	claims, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	nodeID, err := parsePathID(r.URL.Path, "/api/v1/nodes/")
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	result, err := h.services.KernelDetection(h, h.hasConfiguredNativeZeroArtifact()).Detect(r.Context(), network.KernelDetectionRequest{NodeID: nodeID, ActorID: claims.UserID})
	if err != nil {
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			NotFound(w)
		case errors.Is(err, network.ErrKernelPermission):
			Forbidden(w, err.Error())
		case errors.Is(err, network.ErrKernelDetectionCommit):
			ServerError(w, err)
		default:
			BadRequest(w, err.Error())
		}
		return
	}
	OK(w, result)
}

func decodeKernelReconcileRequest(r *http.Request) (kernelReconcileRequest, error) {
	var request kernelReconcileRequest
	if r.Body != nil && r.ContentLength != 0 {
		decoder := json.NewDecoder(io.LimitReader(r.Body, 4096))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			return kernelReconcileRequest{}, validationError("invalid kernel reconcile request", map[string]string{"form": "请求内容不是有效 JSON。"})
		}
		if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			return kernelReconcileRequest{}, validationError("invalid kernel reconcile request", map[string]string{"form": "请求只能包含一个 JSON 对象。"})
		}
	}
	request.Version = strings.TrimSpace(strings.TrimPrefix(request.Version, "v"))
	request.CachedArtifactSHA256 = strings.ToLower(strings.TrimSpace(request.CachedArtifactSHA256))
	if request.Version != "" && !localZeroVersionPattern.MatchString(request.Version) {
		return kernelReconcileRequest{}, validationError("invalid kernel reconcile request", map[string]string{"version": "请选择有效的 Zero 版本。"})
	}
	if request.CachedArtifactSHA256 != "" && !sha256Pattern.MatchString(request.CachedArtifactSHA256) {
		return kernelReconcileRequest{}, validationError("invalid kernel reconcile request", map[string]string{"cached_artifact_sha256": "已校验制品摘要必须是 64 位十六进制 SHA-256。"})
	}
	if request.AllowDowngrade && request.Version == "" {
		return kernelReconcileRequest{}, validationError("invalid kernel reconcile request", map[string]string{"allow_downgrade": "允许降级时必须明确指定目标版本。"})
	}
	return request, nil
}

func resolveLatestZeroRelease(parent context.Context) (zeroRelease, error) {
	return resolveLatestZeroReleaseWithClient(parent, zeroHTTPClient())
}

func resolveLatestZeroReleaseWithClient(parent context.Context, client *http.Client) (zeroRelease, error) {
	payload, ctx, activeClient, cancel, err := fetchZeroReleaseWithClient(parent, client, "")
	if cancel != nil {
		defer cancel()
	}
	if err != nil {
		return zeroRelease{}, err
	}
	return resolveGitHubZeroReleaseAsset(ctx, activeClient, payload, zeroLinuxGNUAsset)
}

func fetchZeroRelease(parent context.Context, version string) (githubRelease, context.Context, *http.Client, context.CancelFunc, error) {
	return fetchZeroReleaseWithClient(parent, zeroHTTPClient(), version)
}

func fetchZeroReleaseWithClient(parent context.Context, client *http.Client, version string) (githubRelease, context.Context, *http.Client, context.CancelFunc, error) {
	if version == "" {
		version = zeroadapter.NativeBaselineVersion
	}
	if client == nil {
		client = zeroHTTPClient()
	}
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	endpoint := activeZeroReleaseAPI()
	if version != "" {
		if !localZeroVersionPattern.MatchString(version) {
			cancel()
			return githubRelease{}, nil, nil, nil, errors.New("selected Zero version is not a supported semantic version")
		}
		endpoint = activeZeroReleaseByTagAPI() + url.PathEscape("v"+version)
	}
	body, _, err := zeroadapter.DoSafeReleaseGet(
		ctx,
		client,
		endpoint,
		map[string]string{"Accept": "application/vnd.github+json"},
		2<<20,
		activeZeroReleaseRetryPolicy(45*time.Second),
		activeZeroReleaseURLValidator(),
	)
	if err != nil {
		cancel()
		return githubRelease{}, nil, nil, nil, errors.New(zeroadapter.FormatReleaseStageError("查询 Zero 发布元数据", err))
	}
	var payload githubRelease
	if err := json.Unmarshal(body, &payload); err != nil {
		cancel()
		return githubRelease{}, nil, nil, nil, errors.New(zeroadapter.FormatReleaseStageError("解析 Zero 发布元数据", err))
	}
	if payload.Draft || !publishedZeroTagPattern.MatchString(payload.TagName) {
		cancel()
		return githubRelease{}, nil, nil, nil, errors.New("selected Zero release is not a published semantic version")
	}
	if version != "" && payload.TagName != "v"+version {
		cancel()
		return githubRelease{}, nil, nil, nil, errors.New("GitHub returned a different Zero release than requested")
	}
	return payload, ctx, client, cancel, nil
}

func resolveGitHubZeroReleaseAsset(ctx context.Context, client *http.Client, payload githubRelease, assetName string) (zeroRelease, error) {
	var archiveURL, checksumURL string
	var archiveSize int64
	for _, asset := range payload.Assets {
		switch asset.Name {
		case assetName:
			archiveURL, archiveSize = asset.BrowserDownloadURL, asset.Size
		case assetName + ".sha256":
			checksumURL = asset.BrowserDownloadURL
		}
	}
	if archiveURL == "" || checksumURL == "" || archiveSize <= 0 || archiveSize > zeroArtifactMaxBytes {
		return zeroRelease{}, fmt.Errorf("release is missing %s or its checksum", assetName)
	}
	checksum, err := fetchSmallText(ctx, client, checksumURL, 4096)
	if err != nil {
		return zeroRelease{}, errors.New(zeroadapter.FormatReleaseStageError("下载校验文件（.sha256）", err))
	}
	fields := strings.Fields(checksum)
	if len(fields) < 2 || strings.TrimPrefix(fields[1], "*") != assetName || !sha256Pattern.MatchString(strings.ToLower(fields[0])) {
		return zeroRelease{}, fmt.Errorf("%s checksum file is invalid", assetName)
	}
	abi := "gnu"
	if strings.Contains(assetName, "musl") {
		abi = "musl"
	}
	return zeroRelease{
		Version: strings.TrimPrefix(payload.TagName, "v"), Tag: payload.TagName,
		Prerelease:     zeroReleaseIsPrerelease(payload.TagName, payload.Prerelease),
		ArtifactName:   assetName,
		ArtifactURL:    archiveURL,
		ArtifactSHA256: strings.ToLower(fields[0]),
		BinaryName:     "zero",
		TrustSource:    zeroadapter.TrustSourceLegacySHA256,
		ArtifactSize:   archiveSize,
		PlatformOS:     "linux",
		PlatformArch:   "amd64",
		PlatformABI:    abi,
	}, nil
}

// resolveGitHubZeroManifestRelease resolves a `release-manifest.json` v1 bundle
// when present on the GitHub release. Both archive SHA-256 and extracted binary
// SHA-256 are enforced; SHA-256 integrity never claims publisher signing.
func resolveGitHubZeroManifestRelease(ctx context.Context, client *http.Client, payload githubRelease, probe kernelProbe) (zeroRelease, bool, error) {
	var manifestURL string
	assetMap := make(map[string]struct {
		URL  string
		Size int64
	}, len(payload.Assets))
	for _, asset := range payload.Assets {
		assetMap[asset.Name] = struct {
			URL  string
			Size int64
		}{URL: asset.BrowserDownloadURL, Size: asset.Size}
		if asset.Name == zeroadapter.ReleaseManifestFilename {
			manifestURL = asset.BrowserDownloadURL
		}
	}
	if manifestURL == "" {
		return zeroRelease{}, false, nil
	}
	rawManifest, err := fetchSmallText(ctx, client, manifestURL, 1<<20)
	if err != nil {
		return zeroRelease{}, true, errors.New(zeroadapter.FormatReleaseStageError("下载版本清单（release-manifest.json）", err))
	}
	manifest, err := zeroadapter.ParseAndValidateReleaseManifestV1([]byte(rawManifest))
	if err != nil {
		return zeroRelease{}, true, err
	}
	expectedVersion := strings.TrimPrefix(payload.TagName, "v")
	if expectedVersion != "" && manifest.Version != expectedVersion {
		return zeroRelease{}, true, fmt.Errorf("release-manifest version %q does not match release tag %q", manifest.Version, payload.TagName)
	}
	preferredABI := "musl"
	if supportsOfficialZeroArtifact(probe) {
		preferredABI = "gnu"
	}
	targetArch := probe.Architecture
	if targetArch == "" {
		targetArch = "amd64"
	}
	art, ok := manifest.SelectArtifact("linux", targetArch, preferredABI)
	if !ok {
		return zeroRelease{}, true, fmt.Errorf("%w: release-manifest.json has no Linux %s artifact", errKernelPlatformUnsupported, targetArch)
	}
	ghAsset, exists := assetMap[art.Name]
	if !exists || ghAsset.URL == "" || ghAsset.Size <= 0 || ghAsset.Size > zeroArtifactMaxBytes {
		return zeroRelease{}, true, fmt.Errorf("release is missing manifest-declared artifact %q", art.Name)
	}
	return zeroRelease{
		Version:        manifest.Version,
		Tag:            payload.TagName,
		Prerelease:     zeroReleaseIsPrerelease("v"+manifest.Version, payload.Prerelease),
		ArtifactName:   art.Name,
		ArtifactURL:    ghAsset.URL,
		ArtifactSHA256: art.SHA256,
		BinaryName:     art.BinaryName,
		BinarySHA256:   art.BinarySHA256,
		GitCommit:      manifest.GitCommit,
		TrustSource:    zeroadapter.TrustSourceManifestV1SHA256,
		ArtifactSize:   ghAsset.Size,
		PlatformOS:     art.OS,
		PlatformArch:   art.Arch,
		PlatformABI:    art.ABI,
	}, true, nil
}

func githubZeroMuslAssetNames(payload githubRelease) []string {
	names := []string{zeroLinuxMuslAsset}
	if publishedZeroTagPattern.MatchString(payload.TagName) {
		names = append(names, fmt.Sprintf("zero-%s-linux-x86_64-musl.tar.gz", payload.TagName))
	}
	return names
}

func resolveGitHubZeroMuslRelease(ctx context.Context, client *http.Client, payload githubRelease) (zeroRelease, error) {
	var lastErr error
	for _, name := range githubZeroMuslAssetNames(payload) {
		release, err := resolveGitHubZeroReleaseAsset(ctx, client, payload, name)
		if err == nil {
			return release, nil
		}
		lastErr = err
	}
	return zeroRelease{}, lastErr
}

func listInstallableZeroReleases(parent context.Context) ([]zeroReleaseOption, error) {
	return listInstallableZeroReleasesWithClient(parent, zeroHTTPClient())
}

func listInstallableZeroReleasesWithClient(parent context.Context, client *http.Client) ([]zeroReleaseOption, error) {
	if client == nil {
		client = zeroHTTPClient()
	}
	body, _, err := zeroadapter.DoSafeReleaseGet(
		parent,
		client,
		activeZeroReleasesAPI(),
		map[string]string{"Accept": "application/vnd.github+json"},
		4<<20,
		activeZeroReleaseRetryPolicy(45*time.Second),
		activeZeroReleaseURLValidator(),
	)
	if err != nil {
		return nil, errors.New(zeroadapter.FormatReleaseStageError("查询可用 Zero 发布列表", err))
	}
	var payload []githubRelease
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errors.New(zeroadapter.FormatReleaseStageError("解析 Zero 发布列表", err))
	}
	releases := installableZeroReleaseOptions(payload)
	if len(releases) == 0 {
		return nil, errors.New("no installable published Zero releases were found")
	}
	return releases, nil
}

// A semantic prerelease cannot become stable because registry metadata omitted
// its flag. Conversely, an explicitly marked prerelease remains a prerelease.
func zeroReleaseIsPrerelease(tag string, declared bool) bool {
	return declared || !stableZeroTagPattern.MatchString(tag)
}

func installableZeroReleaseOptions(payload []githubRelease) []zeroReleaseOption {
	releases := make([]zeroReleaseOption, 0, len(payload))
	for _, release := range payload {
		if release.Draft || !publishedZeroTagPattern.MatchString(release.TagName) {
			continue
		}
		option := zeroReleaseOption{
			Version: strings.TrimPrefix(release.TagName, "v"),
			Tag:     release.TagName, PublishedAt: release.PublishedAt, Prerelease: zeroReleaseIsPrerelease(release.TagName, release.Prerelease),
		}
		legacyMuslAsset := fmt.Sprintf("zero-%s-linux-x86_64-musl.tar.gz", release.TagName)
		var gnuArchive, gnuChecksum bool
		muslArchives := map[string]bool{}
		muslChecksums := map[string]bool{}
		for _, asset := range release.Assets {
			switch asset.Name {
			case zeroLinuxGNUAsset:
				gnuArchive = asset.Size > 0 && asset.Size <= zeroArtifactMaxBytes
			case zeroLinuxGNUAsset + ".sha256":
				gnuChecksum = asset.Size > 0 && asset.Size <= 4096
			case zeroLinuxMuslAsset, legacyMuslAsset:
				muslArchives[asset.Name] = asset.Size > 0 && asset.Size <= zeroArtifactMaxBytes
			case zeroLinuxMuslAsset + ".sha256", legacyMuslAsset + ".sha256":
				muslChecksums[strings.TrimSuffix(asset.Name, ".sha256")] = asset.Size > 0 && asset.Size <= 4096
			}
		}
		option.GNUAvailable = gnuArchive && gnuChecksum
		option.MuslAvailable = (muslArchives[zeroLinuxMuslAsset] && muslChecksums[zeroLinuxMuslAsset]) ||
			(muslArchives[legacyMuslAsset] && muslChecksums[legacyMuslAsset])
		if option.GNUAvailable || option.MuslAvailable {
			releases = append(releases, option)
		}
	}
	return releases
}

func (h *handlers) resolveZeroRelease(ctx context.Context, probe kernelProbe, version string) (zeroRelease, error) {
	if h.zeroNativeAccess {
		release, err := resolveLocalNativeZeroReleaseWithProbe(h.zeroArtifactDir, h.zeroLocalVersion, probe)
		if err != nil {
			return zeroRelease{}, err
		}
		if version != "" && version != release.Version {
			return zeroRelease{}, fmt.Errorf("native-local exposes only configured Zero %s", release.Version)
		}
		return release, nil
	}
	client, _, clientErr := h.kernelReleaseHTTPClient(ctx)
	if clientErr != nil {
		return zeroRelease{}, errors.New(zeroadapter.FormatReleaseStageError("初始化发布源代理客户端", clientErr))
	}
	payload, releaseCtx, activeClient, cancel, err := fetchZeroReleaseWithClient(ctx, client, version)
	if cancel != nil {
		defer cancel()
	}
	if err != nil {
		return zeroRelease{}, err
	}
	if manifestRelease, handled, manifestErr := resolveGitHubZeroManifestRelease(releaseCtx, activeClient, payload, probe); handled {
		return manifestRelease, manifestErr
	}
	if supportsOfficialZeroArtifact(probe) {
		return resolveGitHubZeroReleaseAsset(releaseCtx, activeClient, payload, zeroLinuxGNUAsset)
	}
	musl, muslErr := resolveGitHubZeroMuslRelease(releaseCtx, activeClient, payload)
	if muslErr == nil {
		return musl, nil
	}
	official := zeroRelease{Version: strings.TrimPrefix(payload.TagName, "v"), Tag: payload.TagName, Prerelease: zeroReleaseIsPrerelease(payload.TagName, payload.Prerelease)}
	managed, err := resolveManagedZeroRelease(h.zeroArtifactDir, official)
	if err != nil {
		return zeroRelease{}, fmt.Errorf(
			"%w: the GNU artifact requires glibc >= 2.34, the node reports %s, the release musl artifact is unavailable (%v), and the legacy managed fallback is unavailable: %v",
			errKernelPlatformUnsupported,
			probe.Libc,
			muslErr,
			err,
		)
	}
	return managed, nil
}

func resolveManagedZeroRelease(artifactDir string, official zeroRelease) (zeroRelease, error) {
	if strings.TrimSpace(artifactDir) == "" {
		return zeroRelease{}, errors.New("ZBOARD_ZERO_ARTIFACT_DIR is not configured")
	}
	if !stableZeroTagPattern.MatchString(official.Tag) {
		return zeroRelease{}, errors.New("the desired Zero tag is not stable")
	}
	name := fmt.Sprintf("zero-%s-linux-x86_64-musl.tar.gz", official.Tag)
	if !managedZeroArtifactPattern.MatchString(name) {
		return zeroRelease{}, errors.New("the managed artifact name is invalid")
	}
	release, err := resolveManagedZeroArtifact(artifactDir, name, official.Version, official.Tag)
	release.Prerelease = zeroReleaseIsPrerelease(official.Tag, official.Prerelease)
	return release, err
}

func resolveLocalNativeZeroRelease(artifactDir, version string) (zeroRelease, error) {
	return resolveLocalNativeZeroReleaseWithProbe(artifactDir, version, kernelProbe{Architecture: "x86_64", Libc: "musl"})
}

func resolveLocalNativeZeroReleaseWithProbe(artifactDir, version string, probe kernelProbe) (zeroRelease, error) {
	version = strings.TrimSpace(version)
	if !localZeroVersionPattern.MatchString(version) {
		return zeroRelease{}, errors.New("ZBOARD_ZERO_LOCAL_VERSION is not a supported semantic version")
	}
	if strings.TrimSpace(artifactDir) != "" {
		manifestPath := filepath.Join(artifactDir, zeroadapter.ReleaseManifestFilename)
		if _, mErr := os.Lstat(manifestPath); mErr == nil {
			rawManifest, err := os.ReadFile(manifestPath)
			if err != nil {
				return zeroRelease{}, fmt.Errorf("read local release-manifest.json: %w", err)
			}
			manifest, err := zeroadapter.ParseAndValidateReleaseManifestV1(rawManifest)
			if err != nil {
				return zeroRelease{}, err
			}
			if manifest.Version != version {
				return zeroRelease{}, fmt.Errorf("local release-manifest.json version %q does not match configured version %q", manifest.Version, version)
			}
			targetArch := probe.Architecture
			if targetArch == "" {
				targetArch = "amd64"
			}
			preferredABI := "musl"
			if supportsOfficialZeroArtifact(probe) {
				preferredABI = "gnu"
			}
			art, ok := manifest.SelectArtifact("linux", targetArch, preferredABI)
			if !ok {
				return zeroRelease{}, fmt.Errorf("%w: local release-manifest.json has no Linux %s artifact", errKernelPlatformUnsupported, targetArch)
			}
			root, err := filepath.Abs(artifactDir)
			if err != nil {
				return zeroRelease{}, err
			}
			archivePath := filepath.Join(root, art.Name)
			rel, err := filepath.Rel(root, archivePath)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return zeroRelease{}, errors.New("manifest artifact escapes configured directory")
			}
			info, err := os.Lstat(archivePath)
			if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > zeroArtifactMaxBytes {
				return zeroRelease{}, fmt.Errorf("manifest artifact %q is missing or invalid", art.Name)
			}
			return zeroRelease{
				Version:        manifest.Version,
				Tag:            "v" + manifest.Version,
				Prerelease:     zeroReleaseIsPrerelease("v"+manifest.Version, false),
				ArtifactName:   art.Name,
				ArtifactURL:    "managed://" + art.Name,
				ArtifactSHA256: art.SHA256,
				BinaryName:     art.BinaryName,
				BinarySHA256:   art.BinarySHA256,
				GitCommit:      manifest.GitCommit,
				TrustSource:    zeroadapter.TrustSourceManifestV1SHA256,
				ArtifactSize:   info.Size(),
				LocalPath:      archivePath,
			}, nil
		}
	}
	name := fmt.Sprintf("zero-v%s-linux-x86_64-musl.tar.gz", version)
	if !localZeroArtifactPattern.MatchString(name) {
		return zeroRelease{}, errors.New("the local native artifact name is invalid")
	}
	return resolveManagedZeroArtifact(artifactDir, name, version, "v"+version)
}

func resolveManagedZeroArtifact(artifactDir, name, version, tag string) (zeroRelease, error) {
	if strings.TrimSpace(artifactDir) == "" {
		return zeroRelease{}, errors.New("ZBOARD_ZERO_ARTIFACT_DIR is not configured")
	}
	root, err := filepath.Abs(artifactDir)
	if err != nil {
		return zeroRelease{}, fmt.Errorf("resolve managed artifact directory: %w", err)
	}
	archivePath := filepath.Join(root, name)
	relative, err := filepath.Rel(root, archivePath)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return zeroRelease{}, errors.New("managed artifact escapes the configured directory")
	}
	info, err := os.Lstat(archivePath)
	if err != nil {
		return zeroRelease{}, fmt.Errorf("open %s: %w", name, err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > zeroArtifactMaxBytes {
		return zeroRelease{}, fmt.Errorf("%s has an invalid size or file type", name)
	}
	checksumPath := archivePath + ".sha256"
	checksumInfo, err := os.Lstat(checksumPath)
	if err != nil {
		return zeroRelease{}, fmt.Errorf("open %s.sha256: %w", name, err)
	}
	if !checksumInfo.Mode().IsRegular() || checksumInfo.Size() <= 0 || checksumInfo.Size() > 4096 {
		return zeroRelease{}, fmt.Errorf("%s.sha256 has an invalid size or file type", name)
	}
	checksum, err := os.ReadFile(checksumPath)
	if err != nil {
		return zeroRelease{}, fmt.Errorf("read %s.sha256: %w", name, err)
	}
	fields := strings.Fields(string(checksum))
	if len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != name || !sha256Pattern.MatchString(strings.ToLower(fields[0])) {
		return zeroRelease{}, fmt.Errorf("%s.sha256 is invalid", name)
	}
	return zeroRelease{
		Version:        version,
		Tag:            tag,
		Prerelease:     zeroReleaseIsPrerelease(tag, false),
		ArtifactName:   name,
		ArtifactURL:    "managed://" + name,
		ArtifactSHA256: strings.ToLower(fields[0]),
		BinaryName:     "zero",
		TrustSource:    zeroadapter.TrustSourceLegacySHA256,
		ArtifactSize:   info.Size(),
		LocalPath:      archivePath,
	}, nil
}

func (h *handlers) downloadZeroBinaryWithCache(parent context.Context, release zeroRelease) ([]byte, string, error) {
	if release.LocalPath != "" {
		return downloadZeroBinary(parent, release)
	}
	client, _, clientErr := h.kernelReleaseHTTPClient(parent)
	if clientErr != nil {
		return nil, "", errors.New(zeroadapter.FormatReleaseStageError("初始化发布源代理客户端", clientErr))
	}
	policy := activeZeroReleaseRetryPolicy(3 * time.Minute)
	loader := zeroadapter.ArtifactLoader{
		Client:      client,
		RetryPolicy: &policy,
		ValidateURL: activeZeroReleaseURLValidator(),
	}
	cacheKey := zeroadapter.ReleaseCacheKey{
		Version:        release.Version,
		Tag:            release.Tag,
		OS:             defaultString(release.PlatformOS, "linux"),
		Arch:           defaultString(release.PlatformArch, "amd64"),
		ABI:            defaultString(release.PlatformABI, "gnu"),
		ArtifactName:   release.ArtifactName,
		ArtifactSHA256: release.ArtifactSHA256,
		BinaryName:     defaultString(release.BinaryName, "zero"),
		BinarySHA256:   release.BinarySHA256,
		GitCommit:      release.GitCommit,
		TrustSource:    release.TrustSource,
	}
	binary, binarySHA, _, err := h.verifiedReleaseCache().FetchOrReuse(parent, cacheKey, func(fetchCtx context.Context) ([]byte, string, error) {
		b, s, loadErr := loader.LoadBinary(fetchCtx, zeroadapter.ArtifactRelease{
			URL:                  release.ArtifactURL,
			SHA256:               release.ArtifactSHA256,
			ExpectedBinarySHA256: release.BinarySHA256,
			BinaryName:           release.BinaryName,
			Size:                 release.ArtifactSize,
			LocalPath:            release.LocalPath,
		})
		if loadErr != nil {
			return nil, "", errors.New(zeroadapter.FormatReleaseStageError("下载并校验 Zero 安装包", loadErr))
		}
		return b, s, nil
	})
	if err != nil {
		return nil, "", err
	}
	return binary, binarySHA, nil
}

func downloadZeroBinary(parent context.Context, release zeroRelease) ([]byte, string, error) {
	policy := activeZeroReleaseRetryPolicy(3 * time.Minute)
	return (zeroadapter.ArtifactLoader{
		Client:      zeroHTTPClient(),
		RetryPolicy: &policy,
		ValidateURL: activeZeroReleaseURLValidator(),
	}).LoadBinary(parent, zeroadapter.ArtifactRelease{
		URL:                  release.ArtifactURL,
		SHA256:               release.ArtifactSHA256,
		ExpectedBinarySHA256: release.BinarySHA256,
		BinaryName:           release.BinaryName,
		Size:                 release.ArtifactSize,
		LocalPath:            release.LocalPath,
	})
}

var managedZeroSubscriptionValidator = validateSubscriptionWithManagedZero

func (h *handlers) validateZeroSubscriptionPreview(ctx context.Context, renderer, rendered string) error {
	if renderer != subscriptionRendererZnetSink || !h.zeroMieruAccess {
		return nil
	}
	return managedZeroSubscriptionValidator(ctx, h.zeroArtifactDir, h.zeroLocalVersion, []byte(rendered))
}

func validateSubscriptionWithManagedZero(ctx context.Context, artifactDir, version string, config []byte) error {
	release, err := resolveLocalNativeZeroRelease(artifactDir, version)
	if err != nil {
		return fmt.Errorf("resolve Zero preview validator: %w", err)
	}
	binary, _, err := downloadZeroBinary(ctx, release)
	if err != nil {
		return fmt.Errorf("load Zero preview validator: %w", err)
	}
	tempDir, err := os.MkdirTemp("", "zboard-zero-preview-*")
	if err != nil {
		return fmt.Errorf("create Zero preview validator directory: %w", err)
	}
	defer os.RemoveAll(tempDir)
	binaryPath := filepath.Join(tempDir, "zero")
	configPath := filepath.Join(tempDir, "subscription.json")
	if err := os.WriteFile(binaryPath, binary, 0o700); err != nil {
		return fmt.Errorf("write Zero preview validator: %w", err)
	}
	if err := os.WriteFile(configPath, config, 0o600); err != nil {
		return fmt.Errorf("write Zero subscription preview: %w", err)
	}
	validateCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if zeroadapter.RequiresDirectInboundUDP(config) {
		info, infoErr := exec.CommandContext(validateCtx, binaryPath, "build-info").CombinedOutput()
		if infoErr != nil || !zeroadapter.SupportsDirectInboundUDP(string(info)) {
			return fmt.Errorf("Zero validator does not declare direct inbound UDP support; upgrade the validator or disable inbound UDP")
		}
	}
	output, err := exec.CommandContext(validateCtx, binaryPath, "validate", configPath).CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if len(message) > 2048 {
			message = message[:2048]
		}
		if message == "" {
			message = err.Error()
		}
		return fmt.Errorf("Zero rejected subscription preview: %s", message)
	}
	return nil
}

func zeroHTTPClient() *http.Client {
	client, err := zeroadapter.NewReleaseHTTPClient(zeroadapter.ReleaseProxyConfig{Mode: zeroadapter.ReleaseProxyModeDirect}, activeZeroReleaseURLValidator())
	if err == nil {
		return client
	}
	return &http.Client{
		Timeout: 2 * time.Minute,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return errors.New("too many release download redirects")
			}
			return activeZeroReleaseURLValidator()(request.URL)
		},
	}
}

func validateZeroReleaseURL(value *url.URL) error {
	return activeZeroReleaseURLValidator()(value)
}

func fetchSmallText(ctx context.Context, client *http.Client, rawURL string, limit int64) (string, error) {
	payload, _, err := zeroadapter.DoSafeReleaseGet(
		ctx,
		client,
		rawURL,
		nil,
		limit,
		activeZeroReleaseRetryPolicy(45*time.Second),
		activeZeroReleaseURLValidator(),
	)
	if err != nil {
		return "", err
	}
	return string(payload), nil
}

func (h *handlers) compileNodeRuntimeConfig(node model.Node, apiKey, zeroVersion string) ([]byte, string, error) {
	return h.compileNodeRuntimeConfigContext(context.Background(), node, apiKey, zeroVersion)
}

func (h *handlers) compileNodeRuntimeConfigWithOptions(node model.Node, apiKey, zeroVersion string, suppressMieruFallback bool) ([]byte, string, error) {
	return h.compileNodeRuntimeConfigWithOptionsContext(context.Background(), node, apiKey, zeroVersion, suppressMieruFallback)
}

func (h *handlers) compileNodeRuntimeConfigContext(ctx context.Context, node model.Node, apiKey, zeroVersion string) ([]byte, string, error) {
	return h.compileNodeRuntimeConfigWithOptionsContext(ctx, node, apiKey, zeroVersion, false)
}

func (h *handlers) compileNodeRuntimeConfigWithOptionsContext(ctx context.Context, node model.Node, apiKey, zeroVersion string, suppressMieruFallback bool) ([]byte, string, error) {
	payload, sha, _, err := h.compileNodeRuntimeConfigWithCredentialTargets(ctx, node, apiKey, zeroVersion, suppressMieruFallback)
	return payload, sha, err
}

func (h *handlers) compileNodeRuntimeConfigWithCredentialTargets(ctx context.Context, node model.Node, apiKey, zeroVersion string, suppressMieruFallback bool) ([]byte, string, network.ConfigurationDeliveryTargets, error) {
	return h.compileNodeRuntimeConfigForCapabilities(ctx, node, apiKey, suppressMieruFallback, false)
}

func (h *handlers) compileNodeRuntimeConfigForCapabilities(ctx context.Context, node model.Node, apiKey string, suppressMieruFallback, deviceLoad bool, controlLink ...bool) ([]byte, string, network.ConfigurationDeliveryTargets, error) {
	now := time.Now().UTC()
	snapshot, err := h.services.RuntimeConfigurationSource().Load(ctx, node.ID, now, h.runtimeCredentialProtocols())
	if err != nil {
		return nil, "", network.ConfigurationDeliveryTargets{}, fmt.Errorf("load node runtime configuration source: %w", err)
	}
	enableControlLink := len(controlLink) > 0 && controlLink[0]
	suppressExtended := len(controlLink) > 1 && controlLink[1]
	suppressDetour := len(controlLink) > 2 && controlLink[2]
	// Conservatively omit runtime.tcp_half_close_probe_target whenever the caller
	// did not explicitly confirm target kernel support (e.g. install, explicit
	// downgrade, or bootstrap before live capability confirmation).
	suppressHalfCloseTarget := true
	if len(controlLink) > 3 {
		suppressHalfCloseTarget = controlLink[3]
	}
	return (zeroadapter.RuntimeConfigurationRenderer{Cipher: h.credentialCipher}).RenderWithCredentialTargets(zeroadapter.RuntimeConfigurationRenderRequest{
		NodeID: node.ID, APIKey: apiKey,
		SuppressMieruFallback: suppressMieruFallback, Now: now, Snapshot: snapshot,
		DeviceLoad: deviceLoad, ControlLink: enableControlLink, SuppressControlLinkExtended: suppressExtended,
		SuppressControlLinkDetour: suppressDetour, SuppressTCPHalfCloseProbeTarget: suppressHalfCloseTarget,
	})
}

func (h *handlers) nodeConnectorCredential(node model.Node) (pendingNodeCredential, error) {
	if node.NodeCredential != "" && node.NodeCredentialRevokedAt == nil {
		raw, err := h.credentialCipher.Decrypt(node.NodeCredential)
		if err != nil {
			return pendingNodeCredential{}, fmt.Errorf("decrypt existing Zero connector credential: %w", err)
		}
		return pendingNodeCredential{Raw: raw, Prefix: node.NodeCredentialPrefix}, nil
	}
	raw, prefix, err := newNodeReportSecret()
	if err != nil {
		return pendingNodeCredential{}, err
	}
	encrypted, err := h.credentialCipher.Encrypt(raw)
	if err != nil {
		return pendingNodeCredential{}, err
	}
	return pendingNodeCredential{Raw: raw, Encrypted: encrypted, Prefix: prefix, IsNew: true}, nil
}

func (h *handlers) installNodeKernel(ctx context.Context, node model.Node, operationID uint, binary []byte, binarySHA string, runtimeConfig []byte, apiKey, expectedVersion string) error {
	installer := zeroadapter.KernelInstaller{Dialer: zeroKernelRemoteDialer{h: h, node: node}}
	return installer.Install(ctx, zeroadapter.KernelInstallRequest{
		OperationID: operationID, Binary: binary, BinarySHA256: binarySHA, RuntimeConfig: runtimeConfig, ConnectorKey: apiKey, ExpectedVersion: expectedVersion, PreserveLegacyEventState: node.LastSeenAt != nil,
	})
}

func kernelConnectorSnapshot(node model.Node) network.KernelConnectorSnapshot {
	return network.KernelConnectorSnapshot{
		Credential:          network.KernelEncryptedCredential{Ciphertext: node.NodeCredential, Prefix: node.NodeCredentialPrefix},
		RevokedAt:           node.NodeCredentialRevokedAt,
		ConnectorLastSeenAt: node.ConnectorLastSeenAt,
		LastSeenAt:          node.LastSeenAt,
		IsOnline:            node.IsOnline,
		Status:              node.Status,
		Version:             node.Version,
		UptimeSeconds:       node.UptimeSeconds,
		ActiveFlows:         node.ActiveFlows,
		BytesUp:             node.BytesUp,
		BytesDown:           node.BytesDown,
	}
}

func (h *handlers) rollbackNodeKernel(ctx context.Context, node model.Node, operationID uint) error {
	return (zeroadapter.KernelInstaller{Dialer: zeroKernelRemoteDialer{h: h, node: node}}).Rollback(ctx, operationID)
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func (h *handlers) probeNodeKernel(node model.Node) (kernelProbe, error) {
	return h.probeNodeKernelContext(context.Background(), node)
}

// resolvePublicationKernelProbe skips the full 40-line SSH kernel probe on
// routine publications when the node is already known installed/healthy, has
// fresh connector telemetry, and has a cached device-load capability matching
// the installed Zero binary SHA-256.
func (h *handlers) resolvePublicationKernelProbe(ctx context.Context, node model.Node) (kernelProbe, error) {
	if session := h.controlLinkHub().Get(node.ID); session != nil {
		probe := kernelProbe{
			Systemd:          true,
			Installed:        true,
			Version:          strings.TrimPrefix(session.KernelVersion(), "v"),
			ServiceStatus:    "active",
			ControlStatus:    "healthy",
			ControlLink:      true,
			ControlLinkKnown: true,
		}
		if node.KernelState != nil {
			probe.OperatingSystem = node.KernelState.PlatformOS
			probe.Architecture = node.KernelState.Architecture
			probe.Libc = node.KernelState.Libc
			if probe.Version == "" {
				probe.Version = node.KernelState.InstalledVersion
			}
			probe.BinarySHA256 = node.KernelState.InstalledSHA256
			probe.ConfigSHA256 = node.KernelState.AppliedConfigSHA256
		}
		if checked, err := h.services.NodeDeviceLoad.Capability(ctx, node.ID, node.AssetTag); err == nil && !checked.CheckedAt.IsZero() && probe.BinarySHA256 != "" && checked.BinarySHA256 == probe.BinarySHA256 {
			probe.DeviceLoad = checked.Supported
		} else {
			probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			if supported, known := zeroadapter.ProbeDeviceLoadWithClient(probeCtx, session.Client()); known {
				probe.DeviceLoad = supported
				probe.DeviceLoadKnown = true
			}
			cancel()
		}
		if probe.BinarySHA256 == "" {
			probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			if ext, extKnown := zeroadapter.ProbeControlLinkExtendedWithClient(probeCtx, session.Client()); extKnown {
				probe.ControlLinkExtended = ext
				probe.ControlLinkExtendedKnown = true
			}
			if detour, detourKnown := zeroadapter.ProbeControlLinkDetourWithClient(probeCtx, session.Client()); detourKnown {
				probe.ControlLinkDetour = detour
				probe.ControlLinkDetourKnown = true
			}
			cancel()
		} else {
			if _, extKnown := h.controlLinkHub().ExtendedCapability(node.ID, probe.BinarySHA256); !extKnown {
				probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				if ext, ok := zeroadapter.ProbeControlLinkExtendedWithClient(probeCtx, session.Client()); ok {
					probe.ControlLinkExtended = ext
					probe.ControlLinkExtendedKnown = true
				}
				cancel()
			}
			if _, detourKnown := h.controlLinkHub().DetourCapability(node.ID, probe.BinarySHA256); !detourKnown {
				probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				if detour, ok := zeroadapter.ProbeControlLinkDetourWithClient(probeCtx, session.Client()); ok {
					probe.ControlLinkDetour = detour
					probe.ControlLinkDetourKnown = true
				}
				cancel()
			}
		}
		if nodeHasConfiguredTCPHalfCloseProbeTarget(node.Config) {
			if caps, capErr := session.RefreshCapabilities(ctx); capErr == nil {
				probe.DiagnosticTCPHalfClose = caps.SupportsDiagnosticTCPHalfClose()
				probe.DiagnosticTCPHalfCloseKnown = true
				if probe.BinarySHA256 != "" {
					h.controlLinkHub().SetDiagnosticTCPHalfCloseCapability(node.ID, probe.BinarySHA256, probe.DiagnosticTCPHalfClose)
				}
			} else if isUnsupportedControlMethodError(capErr) {
				probe.DiagnosticTCPHalfClose = false
				probe.DiagnosticTCPHalfCloseKnown = true
				if probe.BinarySHA256 != "" {
					h.controlLinkHub().SetDiagnosticTCPHalfCloseCapability(node.ID, probe.BinarySHA256, false)
				}
			}
		}
		return probe, nil
	}
	now := time.Now().UTC()
	freshTelemetry := node.ConnectorLastSeenAt != nil && now.Sub(*node.ConnectorLastSeenAt) <= 5*time.Minute
	if freshTelemetry && node.KernelState != nil &&
		node.KernelState.InstalledVersion != "" &&
		node.KernelState.InstalledSHA256 != "" &&
		node.KernelState.ControlStatus == "healthy" &&
		node.KernelState.ServiceStatus == "active" {
		if controlLinkSupported, controlLinkKnown := h.controlLinkHub().Capability(node.ID, node.KernelState.InstalledSHA256); controlLinkKnown {
			hcSupported, hcKnown := h.controlLinkHub().DiagnosticTCPHalfCloseCapability(node.ID, node.KernelState.InstalledSHA256)
			if hcKnown || !nodeHasConfiguredTCPHalfCloseProbeTarget(node.Config) {
				if checked, err := h.services.NodeDeviceLoad.Capability(ctx, node.ID, node.AssetTag); err == nil && checked.BinarySHA256 == node.KernelState.InstalledSHA256 {
					return kernelProbe{
						OperatingSystem:             node.KernelState.PlatformOS,
						Architecture:                node.KernelState.Architecture,
						Libc:                        node.KernelState.Libc,
						Systemd:                     true,
						Installed:                   true,
						Version:                     node.KernelState.InstalledVersion,
						BinarySHA256:                node.KernelState.InstalledSHA256,
						ConfigSHA256:                node.KernelState.AppliedConfigSHA256,
						ServiceStatus:               node.KernelState.ServiceStatus,
						ControlStatus:               node.KernelState.ControlStatus,
						DeviceLoad:                  checked.Supported,
						DeviceLoadKnown:             false,
						ControlLink:                 controlLinkSupported,
						ControlLinkKnown:            false,
						DiagnosticTCPHalfClose:      hcSupported,
						DiagnosticTCPHalfCloseKnown: hcKnown,
					}, nil
				}
			}
		}
	}
	return h.probeNodeKernelContext(ctx, node)
}

func (h *handlers) probeNodeKernelContext(ctx context.Context, node model.Node) (kernelProbe, error) {
	const command = `set -u
if [ -r /etc/os-release ]; then . /etc/os-release; printf 'ZBOARD_OS=%s %s\n' "${ID:-linux}" "${VERSION_ID:-unknown}"; else printf 'ZBOARD_OS=linux unknown\n'; fi
printf 'ZBOARD_ARCH=%s\n' "$(uname -m 2>/dev/null || printf unknown)"
printf 'ZBOARD_LIBC=%s\n' "$(getconf GNU_LIBC_VERSION 2>/dev/null || ldd --version 2>&1 | head -n 1 || printf unknown)"
if command -v systemctl >/dev/null 2>&1; then printf 'ZBOARD_SYSTEMD=1\n'; else printf 'ZBOARD_SYSTEMD=0\n'; fi
zero_path=""
if [ -x /usr/local/bin/zero ]; then zero_path=/usr/local/bin/zero; elif command -v zero >/dev/null 2>&1; then zero_path="$(command -v zero)"; fi
if [ -z "$zero_path" ]; then
  printf 'ZBOARD_INSTALLED=0\nZBOARD_SERVICE=not_found\nZBOARD_CONTROL=unavailable\n'
  exit 0
fi
printf 'ZBOARD_INSTALLED=1\n'
printf 'ZBOARD_VERSION=%s\n' "$("$zero_path" build_info 2>/dev/null | awk -F': ' '$1 == "build_id" {print $2; exit}')"
printf 'ZBOARD_BINARY_SHA=%s\n' "$(sha256sum "$zero_path" | awk '{print $1}')"
file_sha=""
if [ -f /etc/zerodenet/current.json ]; then file_sha="$(sha256sum /etc/zerodenet/current.json | awk '{print $1}')"; fi
service_status="$(systemctl is-active zero 2>/dev/null || true)"
if [ -z "$service_status" ]; then service_status=unknown; fi
printf 'ZBOARD_SERVICE=%s\n' "$service_status"
if [ "$service_status" = "active" ] && status_json="$("$zero_path" status --json --socket /run/zerodenet/control.sock 2>/dev/null)"; then
  printf 'ZBOARD_CONTROL=healthy\n'
  core=$(printf '%s\n' "$status_json" | sed -n 's/.*"core_instance_id":[[:space:]]*"\([A-Za-z0-9_-]*\)".*/\1/p' | head -n 1)
  revision=$(printf '%s\n' "$status_json" | sed -n 's/.*"config_revision":[[:space:]]*\([0-9][0-9]*\).*/\1/p' | head -n 1)
  if [ -n "$core" ] && [ -f /var/lib/zerodenet/zboard-config.receipt ]; then
    read -r desired applied instance recorded_revision < /var/lib/zerodenet/zboard-config.receipt || true
    if [ "${applied:-}" = "$file_sha" ] && [ "${instance:-}" = "$core" ] && { [ -z "$revision" ] || [ "${recorded_revision:-}" = "$revision" ]; }; then file_sha=$desired; fi
  fi
else printf 'ZBOARD_CONTROL=unavailable\n'; fi
printf 'ZBOARD_CONFIG_SHA=%s\n' "$file_sha"
load_binary=""
if [ "$service_status" = "active" ]; then
  load_pid=$(systemctl show zero --property=MainPID --value 2>/dev/null || true)
  case "$load_pid" in
    ''|*[!0-9]*) ;;
    *) if [ "$zero_path" -ef "/proc/$load_pid/exe" ]; then load_binary="/proc/$load_pid/exe"; fi ;;
  esac
fi` + zeroadapter.DeviceLoadProbe + zeroadapter.ControlLinkProbe + zeroadapter.TCPHalfCloseTargetProbe
	output, _, err := h.execSSHCommandWithPrivilegeContext(ctx, node, command, true)
	if err != nil {
		return kernelProbe{}, fmt.Errorf("probe Zero over SSH: %w: %s", err, truncateKernelError(output))
	}
	probe, err := parseKernelProbe(output)
	if err != nil {
		return kernelProbe{}, err
	}
	probe.SSHVerified = true
	return probe, nil
}

func (h *handlers) probeNodeKernelViaControlLink(ctx context.Context, node model.Node, session *zeroControlLinkSession) (kernelProbe, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	client := session.Client()
	health, err := client.HealthContext(probeCtx)
	if err != nil {
		return kernelProbe{}, fmt.Errorf("probe Zero over reverse control link: %w", err)
	}
	session.RecordHealth(health, false)
	ver := strings.TrimPrefix(strings.TrimSpace(health.EngineBuildID), "v")
	if ver == "" {
		ver = strings.TrimPrefix(strings.TrimSpace(health.Version), "v")
	}
	if ver == "" {
		ver = strings.TrimPrefix(strings.TrimSpace(session.KernelVersion()), "v")
	}
	if ver == "" {
		ver = strings.TrimPrefix(strings.TrimSpace(node.Version), "v")
	}
	probe := kernelProbe{
		Systemd:          true,
		Installed:        true,
		Version:          ver,
		ServiceStatus:    "active",
		ControlStatus:    "healthy",
		ControlLink:      true,
		ControlLinkKnown: true,
	}
	if !health.IsHealthy() {
		probe.ControlStatus = "unavailable"
	}
	if node.KernelState != nil {
		probe.OperatingSystem = node.KernelState.PlatformOS
		probe.Architecture = node.KernelState.Architecture
		probe.Libc = node.KernelState.Libc
		if probe.Version == "" {
			probe.Version = node.KernelState.InstalledVersion
		}
		probe.ConfigSHA256 = node.KernelState.AppliedConfigSHA256
	}
	if digest := strings.ToLower(strings.TrimSpace(health.BinarySHA256)); sha256Pattern.MatchString(digest) {
		probe.BinarySHA256 = digest
	}
	if supported, known := zeroadapter.ProbeDeviceLoadWithClient(probeCtx, client); known {
		probe.DeviceLoad = supported
		probe.DeviceLoadKnown = true
		if h.services != nil && h.services.NodeDeviceLoad.DB != nil {
			_ = h.services.NodeDeviceLoad.SetCapability(ctx, node, probe.BinarySHA256, supported, time.Now().UTC())
		}
	}
	if ext, extKnown := zeroadapter.ProbeControlLinkExtendedWithClient(probeCtx, client); extKnown {
		probe.ControlLinkExtended = ext
		probe.ControlLinkExtendedKnown = true
		if probe.BinarySHA256 != "" {
			h.controlLinkHub().SetCapability(node.ID, probe.BinarySHA256, true, ext)
		}
	}
	if detour, detourKnown := zeroadapter.ProbeControlLinkDetourWithClient(probeCtx, client); detourKnown {
		probe.ControlLinkDetour = detour
		probe.ControlLinkDetourKnown = true
		if probe.BinarySHA256 != "" {
			h.controlLinkHub().SetDetourCapability(node.ID, probe.BinarySHA256, detour)
		}
	}
	if caps, capErr := client.CapabilitiesContext(probeCtx); capErr == nil {
		probe.DiagnosticTCPHalfClose = caps.SupportsDiagnosticTCPHalfClose()
		probe.DiagnosticTCPHalfCloseKnown = true
		if probe.BinarySHA256 != "" {
			h.controlLinkHub().SetDiagnosticTCPHalfCloseCapability(node.ID, probe.BinarySHA256, probe.DiagnosticTCPHalfClose)
		}
	} else if isUnsupportedControlMethodError(capErr) {
		probe.DiagnosticTCPHalfClose = false
		probe.DiagnosticTCPHalfCloseKnown = true
		if probe.BinarySHA256 != "" {
			h.controlLinkHub().SetDiagnosticTCPHalfCloseCapability(node.ID, probe.BinarySHA256, false)
		}
	}
	if h.services != nil {
		_ = h.services.TouchControlLink(ctx, node.ID, time.Now().UTC(), probe.Version)
	}
	return probe, nil
}

func (h *handlers) ValidateKernelProbeTarget(ctx context.Context, nodeID uint) error {
	node, err := h.loadNodeContext(ctx, nodeID)
	if err != nil {
		return err
	}
	driver, err := h.resolveKernelRuntimeDriver(node)
	if err != nil {
		return err
	}
	return driver.ValidateProbeTarget(ctx, node)
}

func (h *handlers) ProbeKernel(ctx context.Context, nodeID uint) (network.KernelProbe, error) {
	node, err := h.loadNodeContext(ctx, nodeID)
	if err != nil {
		return network.KernelProbe{}, err
	}
	driver, err := h.resolveKernelRuntimeDriver(node)
	if err != nil {
		return network.KernelProbe{}, err
	}
	probe, err := driver.Probe(ctx, node)
	if err != nil {
		return network.KernelProbe{}, err
	}
	if probe.Implementation == "" {
		probe.Implementation = driver.Implementation()
	}
	return probe, nil
}

func parseKernelProbe(output string) (kernelProbe, error) {
	values := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		if !strings.HasPrefix(line, "ZBOARD_") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			values[parts[0]] = strings.TrimSpace(parts[1])
		}
	}
	if values["ZBOARD_OS"] == "" || values["ZBOARD_ARCH"] == "" || values["ZBOARD_LIBC"] == "" || values["ZBOARD_SYSTEMD"] == "" || values["ZBOARD_INSTALLED"] == "" {
		return kernelProbe{}, errors.New("Zero probe returned an incomplete response")
	}
	probe := kernelProbe{
		OperatingSystem: values["ZBOARD_OS"],
		Architecture:    values["ZBOARD_ARCH"], Systemd: values["ZBOARD_SYSTEMD"] == "1",
		Libc:      values["ZBOARD_LIBC"],
		Installed: values["ZBOARD_INSTALLED"] == "1", Version: strings.TrimPrefix(values["ZBOARD_VERSION"], "v"),
		BinarySHA256: strings.ToLower(values["ZBOARD_BINARY_SHA"]), ConfigSHA256: strings.ToLower(values["ZBOARD_CONFIG_SHA"]),
		ServiceStatus: values["ZBOARD_SERVICE"], ControlStatus: values["ZBOARD_CONTROL"], DeviceLoad: values["ZBOARD_DEVICE_LOAD"] == "1",
		DeviceLoadKnown:             values["ZBOARD_DEVICE_LOAD"] == "1" || values["ZBOARD_DEVICE_LOAD"] == "0",
		ControlLink:                 values["ZBOARD_CONTROL_LINK"] == "1",
		ControlLinkKnown:            values["ZBOARD_CONTROL_LINK"] == "1" || values["ZBOARD_CONTROL_LINK"] == "0",
		ControlLinkExtended:         values["ZBOARD_CONTROL_LINK_EXTENDED"] == "1",
		ControlLinkExtendedKnown:    values["ZBOARD_CONTROL_LINK_EXTENDED"] == "1" || values["ZBOARD_CONTROL_LINK_EXTENDED"] == "0",
		ControlLinkDetour:           values["ZBOARD_CONTROL_LINK_DETOUR"] == "1",
		ControlLinkDetourKnown:      values["ZBOARD_CONTROL_LINK_DETOUR"] == "1" || values["ZBOARD_CONTROL_LINK_DETOUR"] == "0",
		DiagnosticTCPHalfClose:      values["ZBOARD_TCP_HALF_CLOSE_TARGET"] == "1",
		DiagnosticTCPHalfCloseKnown: values["ZBOARD_TCP_HALF_CLOSE_TARGET"] == "1" || values["ZBOARD_TCP_HALF_CLOSE_TARGET"] == "0",
	}
	if probe.Installed && (!sha256Pattern.MatchString(probe.BinarySHA256) || probe.Version == "") {
		return kernelProbe{}, errors.New("installed Zero did not return a valid version or binary SHA-256")
	}
	return probe, nil
}

func nodeHasConfiguredTCPHalfCloseProbeTarget(rawNodeConfig string) bool {
	cfg, err := zeroadapter.ReadNodeZeroConfig(rawNodeConfig)
	return err == nil && cfg.Runtime != nil && strings.TrimSpace(cfg.Runtime.TCPHalfCloseProbeTarget) != ""
}

func classifyKernelAction(probe kernelProbe, desiredVersion, desiredBinarySHA, desiredConfigSHA string) string {
	return network.ClassifyKernelAction(kernelProbeCapability(probe), desiredVersion, desiredBinarySHA, desiredConfigSHA)
}

func compareZeroVersions(left, right string) int {
	return network.CompareKernelVersions(left, right)
}

func (h *handlers) kernelStatus(probe kernelProbe) string {
	if !probe.Installed {
		if probe.Architecture != "x86_64" || !probe.Systemd || !h.hasConfiguredNativeZeroArtifact() {
			return "unsupported"
		}
		return "not_installed"
	}
	if probe.ServiceStatus == "active" && probe.ControlStatus == "healthy" {
		return "healthy"
	}
	return "degraded"
}

func (h *handlers) kernelRecommendedAction(probe kernelProbe) string {
	if !probe.Installed {
		if h.kernelStatus(probe) == "unsupported" {
			return "manual_review"
		}
		return "install"
	}
	if probe.ServiceStatus != "active" || probe.ControlStatus != "healthy" {
		return "repair"
	}
	return "check_release"
}

func (h *handlers) hasConfiguredNativeZeroArtifact() bool {
	if !h.zeroNativeAccess {
		return true
	}
	_, err := resolveLocalNativeZeroRelease(h.zeroArtifactDir, h.zeroLocalVersion)
	return err == nil
}

func truncateKernelError(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 2000 {
		return value[:2000] + "…"
	}
	return value
}

func supportsOfficialZeroArtifact(probe kernelProbe) bool {
	fields := strings.Fields(strings.ToLower(probe.Libc))
	if len(fields) < 2 || fields[0] != "glibc" {
		return false
	}
	parts := strings.Split(fields[1], ".")
	if len(parts) < 2 {
		return false
	}
	major, majorErr := strconv.Atoi(parts[0])
	minor, minorErr := strconv.Atoi(parts[1])
	return majorErr == nil && minorErr == nil && (major > 2 || (major == 2 && minor >= 34))
}

func preferredZeroPlatformABI(probe kernelProbe) string {
	if supportsOfficialZeroArtifact(probe) {
		return "gnu"
	}
	return "musl"
}

// targetPlatformForKernelProbe derives the distribution platform from the live
// probe, falling back to persisted kernel state only for fields the probe could
// not determine (for example an offline node without a live probe).
func targetPlatformForKernelProbe(probe kernelProbe, node model.Node) (targetOS, targetArch, targetABI string) {
	targetOS = "linux"
	targetArch = strings.TrimSpace(probe.Architecture)
	libc := strings.TrimSpace(probe.Libc)
	if targetArch == "" && node.KernelState != nil {
		targetArch = strings.TrimSpace(node.KernelState.Architecture)
	}
	if libc == "" && node.KernelState != nil {
		libc = strings.TrimSpace(node.KernelState.Libc)
	}
	targetABI = preferredZeroPlatformABI(kernelProbe{Libc: libc})
	return targetOS, targetArch, targetABI
}
