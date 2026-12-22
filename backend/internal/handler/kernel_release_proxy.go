package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
)

var (
	// Test hooks allowing deterministic fault injection without contacting GitHub.
	zeroReleaseAPIOverride      string
	zeroReleasesAPIOverride     string
	zeroReleaseByTagAPIOverride string
	zeroReleaseURLValidator     func(*url.URL) error
	zeroReleaseRetryOverride    *zeroadapter.ReleaseRetryPolicy
)

func activeZeroReleaseAPI() string {
	if strings.TrimSpace(zeroReleaseAPIOverride) != "" {
		return zeroReleaseAPIOverride
	}
	return zeroReleaseAPI
}

func activeZeroReleasesAPI() string {
	if strings.TrimSpace(zeroReleasesAPIOverride) != "" {
		return zeroReleasesAPIOverride
	}
	return zeroReleasesAPI
}

func activeZeroReleaseByTagAPI() string {
	if strings.TrimSpace(zeroReleaseByTagAPIOverride) != "" {
		return zeroReleaseByTagAPIOverride
	}
	return zeroReleaseByTagAPI
}

func activeZeroReleaseURLValidator() func(*url.URL) error {
	if zeroReleaseURLValidator != nil {
		return zeroReleaseURLValidator
	}
	return zeroadapter.ValidateReleaseURL
}

func activeZeroReleaseRetryPolicy(totalBudget time.Duration) zeroadapter.ReleaseRetryPolicy {
	if zeroReleaseRetryOverride != nil {
		p := *zeroReleaseRetryOverride
		if p.TotalBudget <= 0 && totalBudget > 0 {
			p.TotalBudget = totalBudget
		}
		return p
	}
	p := zeroadapter.DefaultReleaseRetryPolicy()
	if totalBudget > 0 {
		p.TotalBudget = totalBudget
	}
	return p
}

func (h *handlers) verifiedReleaseCache() *zeroadapter.VerifiedReleaseCache {
	h.releaseCacheOnce.Do(func() {
		if h.releaseCache == nil {
			root := ""
			if strings.TrimSpace(h.zeroArtifactDir) != "" {
				root = filepath.Join(h.zeroArtifactDir, "release-cache")
			} else if planDir := strings.TrimSpace(h.maintenancePlanDir()); planDir != "" {
				root = filepath.Join(planDir, "release-cache")
			}
			h.releaseCache = zeroadapter.NewVerifiedReleaseCache(root, zeroadapter.DefaultReleaseCacheMaxBytes)
		}
	})
	return h.releaseCache
}

func (h *handlers) loadKernelReleaseProxyConfig(ctx context.Context) (zeroadapter.ReleaseProxyConfig, error) {
	defaultCfg := zeroadapter.ReleaseProxyConfig{
		Mode:           zeroadapter.ReleaseProxyModeDirect,
		TimeoutSeconds: zeroadapter.DefaultReleaseProxyTimeoutSeconds,
	}
	if h == nil || h.services == nil {
		return defaultCfg, nil
	}
	raw, found, err := h.services.KernelReleaseProxy(h.credentialCipher).Load(ctx)
	if err != nil {
		return defaultCfg, err
	}
	if !found || strings.TrimSpace(raw) == "" {
		return defaultCfg, nil
	}
	var cfg zeroadapter.ReleaseProxyConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return defaultCfg, fmt.Errorf("解析发布源代理配置失败: %w", err)
	}
	normalized, err := zeroadapter.NormalizeAndValidateReleaseProxyConfig(cfg)
	if err != nil {
		return defaultCfg, err
	}
	return normalized, nil
}

func (h *handlers) saveKernelReleaseProxyConfig(ctx context.Context, cfg zeroadapter.ReleaseProxyConfig) (zeroadapter.ReleaseProxyConfig, error) {
	normalized, err := zeroadapter.NormalizeAndValidateReleaseProxyConfig(cfg)
	if err != nil {
		return zeroadapter.ReleaseProxyConfig{}, err
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return zeroadapter.ReleaseProxyConfig{}, err
	}
	if h == nil || h.services == nil {
		return normalized, nil
	}
	if err := h.services.KernelReleaseProxy(h.credentialCipher).Save(ctx, string(encoded)); err != nil {
		return zeroadapter.ReleaseProxyConfig{}, err
	}
	return normalized, nil
}

func (h *handlers) kernelReleaseHTTPClient(ctx context.Context) (*http.Client, zeroadapter.ReleaseProxyConfig, error) {
	cfg, err := h.loadKernelReleaseProxyConfig(ctx)
	if err != nil {
		// Fall back safely to direct only if config failed to load; wait — if
		// an admin configured a proxy that fails decryption, surface it clearly.
		return nil, cfg, err
	}
	client, err := zeroadapter.NewReleaseHTTPClient(cfg, activeZeroReleaseURLValidator())
	if err != nil {
		return nil, cfg, err
	}
	return client, cfg, nil
}

type kernelReleaseProxyUpdateRequest struct {
	Mode           string  `json:"mode"`
	Scheme         string  `json:"scheme,omitempty"`
	Address        string  `json:"address,omitempty"`
	Username       string  `json:"username,omitempty"`
	Password       *string `json:"password,omitempty"`
	ClearPassword  bool    `json:"clear_password,omitempty"`
	TimeoutSeconds int     `json:"timeout_seconds,omitempty"`
}

// AdminKernelReleaseProxyHandler reads or updates the panel-side dedicated
// HTTP CONNECT / SOCKS5 proxy used solely for fetching Zero release metadata
// and binary archives (#85). Passwords are encrypted at rest and never returned.
func (h *handlers) AdminKernelReleaseProxyHandler(w http.ResponseWriter, r *http.Request) {
	if _, err := h.requireAdmin(w, r); err != nil {
		return
	}
	if r.Method == http.MethodGet {
		cfg, err := h.loadKernelReleaseProxyConfig(r.Context())
		if err != nil {
			ServerError(w, err)
			return
		}
		OK(w, cfg.PublicView())
		return
	}

	var req kernelReleaseProxyUpdateRequest
	if err := decodeBody(r, &req); err != nil {
		BadRequest(w, err.Error())
		return
	}
	existing, err := h.loadKernelReleaseProxyConfig(r.Context())
	if err != nil {
		ServerError(w, err)
		return
	}
	base := zeroadapter.ReleaseProxyConfig{
		Mode:           req.Mode,
		Scheme:         req.Scheme,
		Address:        req.Address,
		Username:       req.Username,
		TimeoutSeconds: req.TimeoutSeconds,
	}
	if req.Password != nil {
		base.Password = *req.Password
	}
	normalized, err := zeroadapter.NormalizeAndValidateReleaseProxyConfig(base)
	if err != nil {
		BadRequest(w, zeroadapter.SanitizeDiagnosticError(err.Error()))
		return
	}
	normalized = applyReleaseProxyPasswordInheritance(existing, normalized, req.Password != nil, req.ClearPassword)
	saved, err := h.saveKernelReleaseProxyConfig(r.Context(), normalized)
	if err != nil {
		BadRequest(w, zeroadapter.SanitizeDiagnosticError(err.Error()))
		return
	}
	OK(w, saved.PublicView())
}

// applyReleaseProxyPasswordInheritance keeps a saved password only while the
// proxy identity (mode/scheme/address/username) is unchanged and the caller did
// not explicitly provide or clear a password. Moving to a different proxy must
// never silently reuse the previous password.
func applyReleaseProxyPasswordInheritance(existing, next zeroadapter.ReleaseProxyConfig, passwordExplicit, clearPassword bool) zeroadapter.ReleaseProxyConfig {
	if clearPassword {
		next.Password = ""
		return next
	}
	if passwordExplicit || strings.TrimSpace(next.Password) != "" {
		return next
	}
	if sameReleaseProxyIdentity(existing, next) {
		next.Password = existing.Password
	} else {
		next.Password = ""
	}
	return next
}

func sameReleaseProxyIdentity(a, b zeroadapter.ReleaseProxyConfig) bool {
	return strings.EqualFold(strings.TrimSpace(a.Mode), strings.TrimSpace(b.Mode)) &&
		strings.EqualFold(strings.TrimSpace(a.Scheme), strings.TrimSpace(b.Scheme)) &&
		strings.EqualFold(strings.TrimSpace(a.Address), strings.TrimSpace(b.Address)) &&
		strings.TrimSpace(a.Username) == strings.TrimSpace(b.Username)
}

type kernelReleaseProxyTestRequest struct {
	Mode           string  `json:"mode,omitempty"` // direct | http | socks5 | "" (use saved)
	Scheme         string  `json:"scheme,omitempty"`
	Address        string  `json:"address,omitempty"`
	Username       string  `json:"username,omitempty"`
	Password       *string `json:"password,omitempty"`
	TimeoutSeconds int     `json:"timeout_seconds,omitempty"`
	UseSaved       bool    `json:"use_saved,omitempty"`
}

// AdminKernelReleaseProxyTestHandler tests direct or dedicated proxy access from
// the panel to the Zero release source (releases API + manifest/checksum asset
// redirect), returning sanitized latency and stage results without leaking URLs
// or proxy credentials.
func (h *handlers) AdminKernelReleaseProxyTestHandler(w http.ResponseWriter, r *http.Request) {
	if _, err := h.requireAdmin(w, r); err != nil {
		return
	}
	var req kernelReleaseProxyTestRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeBody(r, &req); err != nil {
			BadRequest(w, err.Error())
			return
		}
	}

	saved, err := h.loadKernelReleaseProxyConfig(r.Context())
	if err != nil {
		ServerError(w, err)
		return
	}
	candidate := saved
	if !req.UseSaved && strings.TrimSpace(req.Mode) != "" {
		base := zeroadapter.ReleaseProxyConfig{
			Mode:           req.Mode,
			Scheme:         req.Scheme,
			Address:        req.Address,
			Username:       req.Username,
			TimeoutSeconds: req.TimeoutSeconds,
		}
		if req.Password != nil {
			base.Password = *req.Password
		}
		normalizedBase, normalizeErr := zeroadapter.NormalizeAndValidateReleaseProxyConfig(base)
		if normalizeErr != nil {
			BadRequest(w, zeroadapter.SanitizeDiagnosticError(normalizeErr.Error()))
			return
		}
		candidate = applyReleaseProxyPasswordInheritance(saved, normalizedBase, req.Password != nil, false)
	}
	normalized, err := zeroadapter.NormalizeAndValidateReleaseProxyConfig(candidate)
	if err != nil {
		BadRequest(w, zeroadapter.SanitizeDiagnosticError(err.Error()))
		return
	}
	client, err := zeroadapter.NewReleaseHTTPClient(normalized, activeZeroReleaseURLValidator())
	if err != nil {
		BadRequest(w, zeroadapter.SanitizeDiagnosticError(err.Error()))
		return
	}

	started := time.Now()
	testPolicy := activeZeroReleaseRetryPolicy(time.Duration(normalized.TimeoutSeconds) * time.Second)
	testPolicy.MaxAttempts = 2
	body, _, fetchErr := zeroadapter.DoSafeReleaseGet(
		r.Context(),
		client,
		activeZeroReleasesAPI(),
		map[string]string{"Accept": "application/vnd.github+json"},
		4<<20,
		testPolicy,
		activeZeroReleaseURLValidator(),
	)
	if fetchErr != nil {
		OK(w, map[string]any{
			"ok":         false,
			"mode":       normalized.Mode,
			"stage":      "query_releases",
			"latency_ms": time.Since(started).Milliseconds(),
			"error":      zeroadapter.FormatReleaseStageError("查询 Zero 发布版本列表", fetchErr),
		})
		return
	}

	var releases []githubRelease
	if jsonErr := json.Unmarshal(body, &releases); jsonErr != nil {
		OK(w, map[string]any{
			"ok":         false,
			"mode":       normalized.Mode,
			"stage":      "parse_releases",
			"latency_ms": time.Since(started).Milliseconds(),
			"error":      zeroadapter.FormatReleaseStageError("解析发布版本列表", jsonErr),
		})
		return
	}

	options := installableZeroReleaseOptions(releases)
	latestTag := ""
	manifestTested := false
	var manifestURL string
	for _, rel := range releases {
		if rel.Draft || !publishedZeroTagPattern.MatchString(rel.TagName) {
			continue
		}
		latestTag = rel.TagName
		for _, asset := range rel.Assets {
			if asset.Name == zeroadapter.ReleaseManifestFilename {
				manifestURL = asset.BrowserDownloadURL
				break
			}
		}
		if manifestURL == "" {
			for _, asset := range rel.Assets {
				if strings.HasSuffix(asset.Name, ".sha256") {
					manifestURL = asset.BrowserDownloadURL
					break
				}
			}
		}
		break
	}

	if manifestURL != "" {
		manifestBody, _, mErr := zeroadapter.DoSafeReleaseGet(
			r.Context(),
			client,
			manifestURL,
			nil,
			1<<20,
			testPolicy,
			activeZeroReleaseURLValidator(),
		)
		if mErr != nil {
			OK(w, map[string]any{
				"ok":            false,
				"mode":          normalized.Mode,
				"stage":         "download_manifest_asset",
				"release_tag":   latestTag,
				"release_count": len(options),
				"latency_ms":    time.Since(started).Milliseconds(),
				"error":         zeroadapter.FormatReleaseStageError("下载发布清单或校验文件（含 302 重定向）", mErr),
			})
			return
		}
		if strings.HasSuffix(manifestURL, zeroadapter.ReleaseManifestFilename) {
			if _, parseErr := zeroadapter.ParseAndValidateReleaseManifestV1(manifestBody); parseErr != nil {
				OK(w, map[string]any{
					"ok":            false,
					"mode":          normalized.Mode,
					"stage":         "validate_manifest",
					"release_tag":   latestTag,
					"release_count": len(options),
					"latency_ms":    time.Since(started).Milliseconds(),
					"error":         zeroadapter.FormatReleaseStageError("校验发布清单格式", parseErr),
				})
				return
			}
		}
		manifestTested = true
	}

	OK(w, map[string]any{
		"ok":              true,
		"mode":            normalized.Mode,
		"stage":           "completed",
		"release_tag":     latestTag,
		"release_count":   len(options),
		"manifest_tested": manifestTested,
		"latency_ms":      time.Since(started).Milliseconds(),
	})
}

// AdminKernelCachedArtifactsHandler lists locally verified release binaries
// cached on the panel host so operators can explicitly reuse them when the
// upstream release source is unreachable.
func (h *handlers) AdminKernelCachedArtifactsHandler(w http.ResponseWriter, r *http.Request) {
	if _, err := h.requireAdmin(w, r); err != nil {
		return
	}
	items, err := h.verifiedReleaseCache().List()
	if err != nil {
		ServerError(w, err)
		return
	}
	OK(w, items)
}

func (h *handlers) loadLocalKernelBinary(ctx context.Context, artifactID, expectedVersion, targetOS, targetArch, targetABI string) ([]byte, error) {
	if binary, err := h.offlineKernelStore().Load(ctx, artifactID); err == nil {
		if err := zeroadapter.ValidateKernelBinaryForPlatform(binary, targetOS, targetArch); err != nil {
			return nil, err
		}
		return binary, nil
	}
	binary, _, err := h.verifiedReleaseCache().LoadVerifiedBySHA(artifactID, expectedVersion, targetOS, targetArch, targetABI)
	if err != nil {
		return nil, err
	}
	return binary, nil
}
