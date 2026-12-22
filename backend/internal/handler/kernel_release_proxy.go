package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

const kernelReleaseProxyConfigKey = "kernel_release_download_proxy"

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
	if h == nil || h.db == nil {
		return defaultCfg, nil
	}
	var row model.SystemConfig
	if err := h.db.WithContext(ctx).Where("config_key = ?", kernelReleaseProxyConfigKey).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return defaultCfg, nil
		}
		return defaultCfg, err
	}
	trimmed := strings.TrimSpace(row.Value)
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return defaultCfg, nil
	}
	raw := trimmed
	if h.credentialCipher != nil && !strings.HasPrefix(trimmed, "{") {
		dec, err := h.credentialCipher.Decrypt(trimmed)
		if err != nil {
			return defaultCfg, fmt.Errorf("解密发布源代理配置失败: %w", err)
		}
		raw = dec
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
	stored := string(encoded)
	if h.credentialCipher != nil {
		enc, err := h.credentialCipher.Encrypt(stored)
		if err != nil {
			return zeroadapter.ReleaseProxyConfig{}, err
		}
		stored = enc
	}
	var row model.SystemConfig
	err = h.db.WithContext(ctx).Where("config_key = ?", kernelReleaseProxyConfigKey).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		row = model.SystemConfig{
			ConfigKey:   kernelReleaseProxyConfigKey,
			Name:        "内核发布源下载代理",
			Value:       stored,
			ValueType:   "string",
			Description: "面板服务端拉取 Zero 发布版本、清单、校验文件与安装包时使用的专用 HTTP CONNECT / SOCKS5 出口配置（独立于节点管理连接）。",
			IsPublic:    false,
			IsSecret:    true,
			Revision:    1,
		}
		if createErr := h.db.WithContext(ctx).Create(&row).Error; createErr != nil {
			return zeroadapter.ReleaseProxyConfig{}, createErr
		}
		return normalized, nil
	}
	if err != nil {
		return zeroadapter.ReleaseProxyConfig{}, err
	}
	if updErr := h.db.WithContext(ctx).Model(&row).Updates(map[string]any{
		"value":     stored,
		"is_secret": true,
		"revision":  row.Revision + 1,
	}).Error; updErr != nil {
		return zeroadapter.ReleaseProxyConfig{}, updErr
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
	existing, _ := h.loadKernelReleaseProxyConfig(r.Context())
	next := zeroadapter.ReleaseProxyConfig{
		Mode:           req.Mode,
		Scheme:         req.Scheme,
		Address:        req.Address,
		Username:       req.Username,
		Password:       existing.Password,
		TimeoutSeconds: req.TimeoutSeconds,
	}
	if req.ClearPassword {
		next.Password = ""
	} else if req.Password != nil {
		next.Password = *req.Password
	}
	saved, err := h.saveKernelReleaseProxyConfig(r.Context(), next)
	if err != nil {
		BadRequest(w, zeroadapter.SanitizeDiagnosticError(err.Error()))
		return
	}
	OK(w, saved.PublicView())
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

	saved, _ := h.loadKernelReleaseProxyConfig(r.Context())
	candidate := saved
	if !req.UseSaved && strings.TrimSpace(req.Mode) != "" {
		candidate = zeroadapter.ReleaseProxyConfig{
			Mode:           req.Mode,
			Scheme:         req.Scheme,
			Address:        req.Address,
			Username:       req.Username,
			Password:       saved.Password,
			TimeoutSeconds: req.TimeoutSeconds,
		}
		if req.Password != nil {
			candidate.Password = *req.Password
		}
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

func (h *handlers) loadLocalKernelBinary(ctx context.Context, artifactID, expectedVersion, targetOS, targetArch string) ([]byte, error) {
	if binary, err := h.offlineKernelStore().Load(ctx, artifactID); err == nil {
		return binary, nil
	}
	binary, _, err := h.verifiedReleaseCache().LoadVerifiedBySHA(artifactID, expectedVersion, targetOS, targetArch)
	if err != nil {
		return nil, err
	}
	return binary, nil
}
