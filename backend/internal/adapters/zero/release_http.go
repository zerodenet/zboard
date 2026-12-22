package zero

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/proxy"
)

const (
	ReleaseProxyModeDirect = "direct"
	ReleaseProxyModeHTTP   = "http"
	ReleaseProxyModeSOCKS5 = "socks5"

	DefaultReleaseProxyTimeoutSeconds = 30
)

// ReleaseProxyConfig configures panel-side release-source egress (HTTP CONNECT
// or SOCKS5) independently from any node-side management detour (#84).
type ReleaseProxyConfig struct {
	Mode           string `json:"mode"`
	Scheme         string `json:"scheme,omitempty"`
	Address        string `json:"address,omitempty"`
	Username       string `json:"username,omitempty"`
	Password       string `json:"password,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

// ReleaseProxyPublicView is the credential-free representation returned to UIs.
type ReleaseProxyPublicView struct {
	Mode           string `json:"mode"`
	Scheme         string `json:"scheme,omitempty"`
	Address        string `json:"address,omitempty"`
	Username       string `json:"username,omitempty"`
	HasPassword    bool   `json:"has_password"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

func (c ReleaseProxyConfig) PublicView() ReleaseProxyPublicView {
	timeout := c.TimeoutSeconds
	if timeout <= 0 {
		timeout = DefaultReleaseProxyTimeoutSeconds
	}
	mode := strings.ToLower(strings.TrimSpace(c.Mode))
	if mode == "" {
		mode = ReleaseProxyModeDirect
	}
	return ReleaseProxyPublicView{
		Mode:           mode,
		Scheme:         strings.ToLower(strings.TrimSpace(c.Scheme)),
		Address:        strings.TrimSpace(c.Address),
		Username:       strings.TrimSpace(c.Username),
		HasPassword:    strings.TrimSpace(c.Password) != "",
		TimeoutSeconds: timeout,
	}
}

// NormalizeAndValidateReleaseProxyConfig validates and normalizes panel-side
// HTTP CONNECT / SOCKS5 proxy settings for Zero release fetching.
func NormalizeAndValidateReleaseProxyConfig(cfg ReleaseProxyConfig) (ReleaseProxyConfig, error) {
	out := cfg
	out.Mode = strings.ToLower(strings.TrimSpace(out.Mode))
	if out.Mode == "" {
		out.Mode = ReleaseProxyModeDirect
	}
	out.Scheme = strings.ToLower(strings.TrimSpace(out.Scheme))
	out.Address = strings.TrimSpace(out.Address)
	out.Username = strings.TrimSpace(out.Username)
	if out.TimeoutSeconds <= 0 {
		out.TimeoutSeconds = DefaultReleaseProxyTimeoutSeconds
	}
	if out.TimeoutSeconds > 300 {
		return ReleaseProxyConfig{}, errors.New("发布源请求超时不能超过 300 秒")
	}
	if strings.ContainsAny(out.Username, "\r\n\x00") || strings.ContainsAny(out.Password, "\r\n\x00") {
		return ReleaseProxyConfig{}, errors.New("代理认证信息包含非法控制字符")
	}

	switch out.Mode {
	case ReleaseProxyModeDirect:
		out.Scheme = ""
		out.Address = ""
		out.Username = ""
		out.Password = ""
		return out, nil

	case ReleaseProxyModeHTTP, ReleaseProxyModeSOCKS5:
		if out.Address == "" {
			return ReleaseProxyConfig{}, errors.New("启用发布源代理时必须填写代理地址（host:port）")
		}
		if strings.ContainsAny(out.Address, " \t\r\n\x00") {
			return ReleaseProxyConfig{}, errors.New("代理地址不能包含空白或控制字符")
		}
		rawAddr := out.Address
		if strings.Contains(rawAddr, "://") {
			parsed, err := url.Parse(rawAddr)
			if err != nil || parsed.Host == "" {
				return ReleaseProxyConfig{}, errors.New("代理地址格式无效，请使用 host:port 或 scheme://host:port")
			}
			if parsed.Path != "" && parsed.Path != "/" {
				return ReleaseProxyConfig{}, errors.New("代理地址不应包含路径")
			}
			if parsed.RawQuery != "" || parsed.Fragment != "" {
				return ReleaseProxyConfig{}, errors.New("代理地址不应包含查询参数或片段")
			}
			if out.Scheme == "" {
				out.Scheme = strings.ToLower(parsed.Scheme)
			}
			if parsed.User != nil {
				if out.Username == "" {
					out.Username = parsed.User.Username()
				}
				if pwd, ok := parsed.User.Password(); ok && out.Password == "" {
					out.Password = pwd
				}
			}
			out.Address = parsed.Host
		}
		host, portStr, err := net.SplitHostPort(out.Address)
		if err != nil || strings.TrimSpace(host) == "" {
			return ReleaseProxyConfig{}, errors.New("代理地址必须包含有效主机和端口（例如 127.0.0.1:7890）")
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return ReleaseProxyConfig{}, errors.New("代理端口必须在 1–65535 之间")
		}
		if out.Mode == ReleaseProxyModeHTTP {
			if out.Scheme == "" {
				out.Scheme = "http"
			}
			if out.Scheme != "http" && out.Scheme != "https" {
				return ReleaseProxyConfig{}, fmt.Errorf("HTTP CONNECT 代理仅支持 http 或 https 协议，收到 %q", out.Scheme)
			}
		} else {
			if out.Scheme == "" {
				out.Scheme = "socks5h"
			}
			if out.Scheme != "socks5" && out.Scheme != "socks5h" {
				return ReleaseProxyConfig{}, fmt.Errorf("SOCKS5 代理仅支持 socks5 或 socks5h 协议，收到 %q", out.Scheme)
			}
		}
		return out, nil

	default:
		return ReleaseProxyConfig{}, fmt.Errorf("不支持的发布源代理模式 %q（仅支持 direct、http 或 socks5）", cfg.Mode)
	}
}

// NewReleaseHTTPClient creates an isolated HTTP client for panel release-source
// requests. It preserves strict TLS verification, validates every redirect host,
// and strips sensitive headers when crossing host boundaries.
func NewReleaseHTTPClient(cfg ReleaseProxyConfig, validateURL func(*url.URL) error) (*http.Client, error) {
	normalized, err := NormalizeAndValidateReleaseProxyConfig(cfg)
	if err != nil {
		return nil, err
	}
	if validateURL == nil {
		validateURL = ValidateReleaseURL
	}

	baseDialer := &net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		DialContext:           baseDialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		IdleConnTimeout:       45 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: time.Duration(normalized.TimeoutSeconds) * time.Second,
		ExpectContinueTimeout: 2 * time.Second,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}

	switch normalized.Mode {
	case ReleaseProxyModeDirect:
		transport.Proxy = nil

	case ReleaseProxyModeHTTP:
		proxyURL := &url.URL{
			Scheme: normalized.Scheme,
			Host:   normalized.Address,
		}
		if normalized.Username != "" || normalized.Password != "" {
			proxyURL.User = url.UserPassword(normalized.Username, normalized.Password)
		}
		transport.Proxy = http.ProxyURL(proxyURL)

	case ReleaseProxyModeSOCKS5:
		transport.Proxy = nil
		var auth *proxy.Auth
		if normalized.Username != "" || normalized.Password != "" {
			auth = &proxy.Auth{
				User:     normalized.Username,
				Password: normalized.Password,
			}
		}
		socksDialer, err := proxy.SOCKS5("tcp", normalized.Address, auth, baseDialer)
		if err != nil {
			return nil, fmt.Errorf("初始化 SOCKS5 代理失败: %w", err)
		}
		if ctxDialer, ok := socksDialer.(proxy.ContextDialer); ok {
			transport.DialContext = ctxDialer.DialContext
		} else {
			transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				type dialRes struct {
					conn net.Conn
					err  error
				}
				ch := make(chan dialRes, 1)
				go func() {
					c, e := socksDialer.Dial(network, addr)
					ch <- dialRes{conn: c, err: e}
				}()
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case res := <-ch:
					return res.conn, res.err
				}
			}
		}
	}

	clientTimeout := time.Duration(normalized.TimeoutSeconds)*time.Second + 90*time.Second
	if clientTimeout < 2*time.Minute {
		clientTimeout = 2 * time.Minute
	}

	return &http.Client{
		Timeout:   clientTimeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return errors.New("发布源重定向次数过多")
			}
			if err := validateURL(req.URL); err != nil {
				return err
			}
			// Never leak proxy or origin credentials across redirected origins (host:port).
			if len(via) > 0 && !strings.EqualFold(via[len(via)-1].URL.Host, req.URL.Host) {
				req.Header.Del("Authorization")
				req.Header.Del("Proxy-Authorization")
				req.Header.Del("Cookie")
			}
			return nil
		},
	}, nil
}

// ReleaseRetryPolicy governs bounded safe-GET retries for panel release fetches.
type ReleaseRetryPolicy struct {
	MaxAttempts int
	TotalBudget time.Duration
	BaseDelay   time.Duration
	MaxDelay    time.Duration
	Sleep       func(context.Context, time.Duration) error
}

func DefaultReleaseRetryPolicy() ReleaseRetryPolicy {
	return ReleaseRetryPolicy{
		MaxAttempts: 3,
		TotalBudget: 90 * time.Second,
		BaseDelay:   400 * time.Millisecond,
		MaxDelay:    4 * time.Second,
	}
}

// IsRetryableReleaseError classifies transient transport/upstream failures that
// are safe to retry for idempotent GET fetches. Integrity, schema, host, or
// version mismatches are never retryable.
func IsRetryableReleaseError(err error, statusCode int, finalHost string) bool {
	if statusCode > 0 {
		switch statusCode {
		case http.StatusRequestTimeout, http.StatusTooManyRequests,
			http.StatusInternalServerError, http.StatusBadGateway,
			http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		case http.StatusForbidden, http.StatusGone:
			// Expired temporary signed URL on GitHub asset CDNs: re-fetching from
			// the trusted release entry URL obtains a fresh 302 signed URL.
			return isSignedReleaseAssetHost(finalHost)
		default:
			return false
		}
	}
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"connection reset by peer",
		"forcibly closed by the remote host",
		"broken pipe",
		"unexpected eof",
		"tls handshake timeout",
		"http2: server sent goaway",
		"server closed idle connection",
		"temporary failure in name resolution",
		"i/o timeout",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

func isSignedReleaseAssetHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "objects.githubusercontent.com", "release-assets.githubusercontent.com":
		return true
	default:
		return false
	}
}

// DoSafeReleaseGet executes a bounded-retry GET against a validated release URL,
// always starting each retry from rawURL so expired 302 signed asset URLs are
// cleanly re-resolved from the trusted release entry.
func DoSafeReleaseGet(
	parent context.Context,
	client *http.Client,
	rawURL string,
	headers map[string]string,
	maxBytes int64,
	policy ReleaseRetryPolicy,
	validateURL func(*url.URL) error,
) ([]byte, int, error) {
	if validateURL == nil {
		validateURL = ValidateReleaseURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, 0, err
	}
	if err := validateURL(parsed); err != nil {
		return nil, 0, err
	}
	if client == nil {
		var buildErr error
		client, buildErr = NewReleaseHTTPClient(ReleaseProxyConfig{Mode: ReleaseProxyModeDirect}, validateURL)
		if buildErr != nil {
			return nil, 0, buildErr
		}
	}
	if policy.MaxAttempts <= 0 {
		policy.MaxAttempts = DefaultReleaseRetryPolicy().MaxAttempts
	}
	if policy.BaseDelay <= 0 {
		policy.BaseDelay = DefaultReleaseRetryPolicy().BaseDelay
	}
	if policy.MaxDelay <= 0 {
		policy.MaxDelay = DefaultReleaseRetryPolicy().MaxDelay
	}
	ctx := parent
	var cancel context.CancelFunc
	if policy.TotalBudget > 0 {
		ctx, cancel = context.WithTimeout(parent, policy.TotalBudget)
		defer cancel()
	}

	sleepFn := policy.Sleep
	if sleepFn == nil {
		sleepFn = func(c context.Context, d time.Duration) error {
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-c.Done():
				return c.Err()
			case <-timer.C:
				return nil
			}
		}
	}

	var lastErr error
	var lastStatus int
	for attempt := 1; attempt <= policy.MaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, lastStatus, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("User-Agent", "zboard-kernel-automation")
		for k, v := range headers {
			req.Header.Set(k, v)
		}

		resp, err := client.Do(req)
		if err != nil {
			lastErr = errors.New(SanitizeDiagnosticError(err.Error()))
			lastStatus = 0
			if attempt < policy.MaxAttempts && IsRetryableReleaseError(err, 0, "") {
				if sleepErr := sleepFn(ctx, retryBackoffWithJitter(policy.BaseDelay, policy.MaxDelay, attempt)); sleepErr != nil {
					return nil, 0, sleepErr
				}
				continue
			}
			return nil, 0, lastErr
		}

		finalHost := ""
		if resp.Request != nil && resp.Request.URL != nil {
			finalHost = resp.Request.URL.Hostname()
		}
		if resp.StatusCode != http.StatusOK {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8192))
			_ = resp.Body.Close()
			lastStatus = resp.StatusCode
			lastErr = fmt.Errorf("上游返回 HTTP %s", resp.Status)
			if attempt < policy.MaxAttempts && IsRetryableReleaseError(nil, resp.StatusCode, finalHost) {
				if sleepErr := sleepFn(ctx, retryBackoffWithJitter(policy.BaseDelay, policy.MaxDelay, attempt)); sleepErr != nil {
					return nil, lastStatus, sleepErr
				}
				continue
			}
			return nil, lastStatus, lastErr
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = errors.New(SanitizeDiagnosticError(readErr.Error()))
			lastStatus = 0
			if attempt < policy.MaxAttempts && IsRetryableReleaseError(readErr, 0, finalHost) {
				if sleepErr := sleepFn(ctx, retryBackoffWithJitter(policy.BaseDelay, policy.MaxDelay, attempt)); sleepErr != nil {
					return nil, 0, sleepErr
				}
				continue
			}
			return nil, 0, lastErr
		}
		if maxBytes > 0 && int64(len(body)) > maxBytes {
			return nil, http.StatusOK, errors.New("发布源响应超出安全大小上限")
		}
		return body, http.StatusOK, nil
	}
	return nil, lastStatus, lastErr
}

func retryBackoffWithJitter(base, maxDelay time.Duration, attempt int) time.Duration {
	delay := base
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= maxDelay {
			delay = maxDelay
			break
		}
	}
	if delay > maxDelay {
		delay = maxDelay
	}
	// Add 0–25% jitter to prevent thundering herds.
	jitterRange := int64(delay / 4)
	if jitterRange > 0 {
		delay += time.Duration(rand.Int64N(jitterRange))
	}
	return delay
}

// FormatReleaseStageError formats a sanitized, operator-friendly error message
// identifying the initiator, failing stage, impact scope, and recovery steps.
func FormatReleaseStageError(stageLabel string, err error) string {
	reason := ""
	if err != nil {
		reason = SanitizeDiagnosticError(err.Error())
	}
	if reason == "" {
		reason = "未知网络或上游异常"
	}
	return fmt.Sprintf("面板服务端%s失败，节点内核与运行配置尚未改动；请稍后重试、在「内核发布源下载设置」配置专用代理，或改用已校验本地制品 / 离线上传。原因：%s", stageLabel, reason)
}
