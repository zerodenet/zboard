package zero

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

func minimalTestELF(machine uint16, marker string) []byte {
	// Valid 64-byte ELF64 header + 1 PT_LOAD executable program header (56 bytes) + payload.
	buf := make([]byte, 128+len(marker))
	copy(buf[0:4], []byte{0x7f, 'E', 'L', 'F'})
	buf[4] = 2                                         // ELFCLASS64
	buf[5] = 1                                         // ELFDATA2LSB
	buf[6] = 1                                         // EV_CURRENT
	buf[7] = 0                                         // ELFOSABI_NONE
	binary.LittleEndian.PutUint16(buf[16:18], 2)       // ET_EXEC
	binary.LittleEndian.PutUint16(buf[18:20], machine) // EM_X86_64 (62) or EM_AARCH64 (183)
	binary.LittleEndian.PutUint32(buf[20:24], 1)       // EV_CURRENT
	binary.LittleEndian.PutUint64(buf[32:40], 64)      // e_phoff
	binary.LittleEndian.PutUint16(buf[52:54], 64)      // e_ehsize
	binary.LittleEndian.PutUint16(buf[54:56], 56)      // e_phentsize
	binary.LittleEndian.PutUint16(buf[56:58], 1)       // e_phnum
	// Program header at offset 64:
	binary.LittleEndian.PutUint32(buf[64:68], 1)                  // PT_LOAD
	binary.LittleEndian.PutUint32(buf[68:72], 5)                  // PF_R | PF_X
	binary.LittleEndian.PutUint64(buf[72:80], 0)                  // p_offset
	binary.LittleEndian.PutUint64(buf[96:104], uint64(len(buf)))  // p_filesz
	binary.LittleEndian.PutUint64(buf[104:112], uint64(len(buf))) // p_memsz
	copy(buf[128:], []byte(marker))
	return buf
}

func makeTarGzBinary(t *testing.T, name string, payload []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name:     name,
		Mode:     0o755,
		Size:     int64(len(payload)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	archive := buf.Bytes()
	sum := sha256.Sum256(archive)
	return archive, hex.EncodeToString(sum[:])
}

func TestIssue84ControlLinkDetourLoadsPoolIndependentlyAndProtectsBusinessRouting(t *testing.T) {
	renderer := RuntimeConfigurationRenderer{Cipher: noopTestCipher{}}
	poolID := uint(9)
	poolJSON := `{"outbounds":[{"tag":"hk-1","protocol":{"type":"socks5","server":"198.51.100.10","port":1080}}],"outbound_groups":[{"tag":"auto","type":"urltest","outbounds":["hk-1"]}],"target":"auto"}`

	t.Run("fixed_proxy loads referenced proxy pool without any business endpoints and leaves webhook and routes untouched", func(t *testing.T) {
		raw, _, err := renderer.Render(RuntimeConfigurationRenderRequest{
			NodeID:      5,
			APIKey:      "node-secret-key",
			ControlLink: true,
			Now:         time.Date(2026, time.December, 22, 0, 0, 0, 0, time.UTC),
			Snapshot: network.RuntimeConfigurationSnapshot{
				SiteURL:    "https://panel.example.com",
				NodeConfig: `{"control_link":{"detour_policy":"fixed_proxy","detour_proxy_pool_id":9,"connect_timeout_ms":12000}}`,
				ControlLinkProxyPool: &network.RuntimeConfigurationProxyPool{
					ID:     poolID,
					NodeID: 5,
					Name:   "HK Pool",
					Config: poolJSON,
				},
			},
		})
		if err != nil {
			t.Fatalf("render failed: %v", err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		api := doc["api"].(map[string]any)
		connect := api["control"].(map[string]any)["connect"].(map[string]any)
		if connect["detour"] != "pool-9/auto" {
			t.Fatalf("expected api.control.connect.detour=pool-9/auto, got %#v", connect["detour"])
		}
		// Event webhook sink must NOT be altered with detour (unsupported by Zero webhook sink).
		sinks := api["event_sinks"].([]any)
		sink := sinks[0].(map[string]any)
		if _, hasDetour := sink["detour"]; hasDetour {
			t.Fatalf("webhook event_sink must remain independent from control_link detour: %#v", sink)
		}
		// Business route rules must stay untouched.
		route := doc["route"].(map[string]any)
		if rules := route["rules"].([]any); len(rules) != 0 {
			t.Fatalf("expected management detour not to alter business route.rules, got %#v", rules)
		}
		// Referenced pool must be present in outbounds & outbound_groups.
		if len(doc["outbounds"].([]any)) != 1 || len(doc["outbound_groups"].([]any)) != 1 {
			t.Fatalf("expected referenced pool graph to be independently loaded")
		}
	})

	t.Run("fixed_proxy fails explicitly when referenced pool is missing (never silent direct)", func(t *testing.T) {
		_, _, err := renderer.Render(RuntimeConfigurationRenderRequest{
			NodeID:      5,
			APIKey:      "node-secret-key",
			ControlLink: true,
			Now:         time.Date(2026, time.December, 22, 0, 0, 0, 0, time.UTC),
			Snapshot: network.RuntimeConfigurationSnapshot{
				SiteURL:    "https://panel.example.com",
				NodeConfig: `{"control_link":{"detour_policy":"fixed_proxy","detour_proxy_pool_id":99}}`,
			},
		})
		if err == nil {
			t.Fatal("expected error when fixed_proxy pool is missing; must not silently fall back to direct")
		}
	})

	t.Run("rejects circular detour referencing local inbounds or direct", func(t *testing.T) {
		for _, bad := range []string{"direct", "reject", "zboard-control-bootstrap", "endpoint-1", "entry-2", "forward-3"} {
			err := ValidateControlLinkConnectOptions(&ControlLinkConnectOptions{
				DetourPolicy: ControlLinkDetourPolicyFixedProxy,
				Detour:       bad,
			})
			if err == nil {
				t.Fatalf("expected circular detour %q to be rejected", bad)
			}
		}
	})

	t.Run("suppresses detour cleanly for legacy Zero binaries", func(t *testing.T) {
		raw, _, err := renderer.Render(RuntimeConfigurationRenderRequest{
			NodeID:                    5,
			APIKey:                    "node-secret-key",
			ControlLink:               true,
			SuppressControlLinkDetour: true,
			Now:                       time.Date(2026, time.December, 22, 0, 0, 0, 0, time.UTC),
			Snapshot: network.RuntimeConfigurationSnapshot{
				SiteURL:    "https://panel.example.com",
				NodeConfig: `{"control_link":{"detour_policy":"fixed_proxy","detour_proxy_pool_id":9}}`,
				ControlLinkProxyPool: &network.RuntimeConfigurationProxyPool{
					ID:     poolID,
					NodeID: 5,
					Name:   "HK Pool",
					Config: poolJSON,
				},
			},
		})
		if err != nil {
			t.Fatalf("legacy render failed: %v", err)
		}
		if strings.Contains(string(raw), `"detour"`) {
			t.Fatalf("expected legacy SuppressControlLinkDetour to omit detour: %s", raw)
		}
	})

	t.Run("ProbeControlLinkDetourWithClient detects support vs legacy rejection", func(t *testing.T) {
		okClient := NewFrameControlClient(func(_ context.Context, req map[string]any) ([]byte, error) {
			return json.Marshal(map[string]any{"api_id": "zero.api.v2", "id": req["id"], "ok": true, "result": map[string]any{"valid": true}})
		})
		supported, known := ProbeControlLinkDetourWithClient(context.Background(), okClient)
		if !known || !supported {
			t.Fatalf("expected detour supported=true known=true, got %v/%v", supported, known)
		}

		legacyClient := NewFrameControlClient(func(_ context.Context, req map[string]any) ([]byte, error) {
			return json.Marshal(map[string]any{"api_id": "zero.api.v2", "id": req["id"], "ok": false, "error": map[string]any{"code": "invalid_argument", "message": "unknown field `detour`"}})
		})
		supported, known = ProbeControlLinkDetourWithClient(context.Background(), legacyClient)
		if !known || supported {
			t.Fatalf("expected legacy detour supported=false known=true, got %v/%v", supported, known)
		}
	})
}

func TestIssue85SafeReleaseRetryResetAfter302AndHeaderStripping(t *testing.T) {
	var cdnHits atomic.Int32
	var entryHits atomic.Int32
	var leakedHeader atomic.Bool

	// CDN server: first hit hijacks and abruptly closes TCP (simulates connection reset after 302),
	// second hit returns 200 OK.
	cdnServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Proxy-Authorization") != "" {
			leakedHeader.Store(true)
		}
		hit := cdnHits.Add(1)
		if hit == 1 {
			if hj, ok := w.(http.Hijacker); ok {
				conn, _, err := hj.Hijack()
				if err == nil {
					_ = conn.Close()
					return
				}
			}
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"schema_version":1,"product":"zero"}`))
	}))
	defer cdnServer.Close()

	// Entry server: always issues 302 redirect with a temporary signed query string.
	entryServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entryHits.Add(1)
		http.Redirect(w, r, cdnServer.URL+"/asset?X-Amz-Signature=supersecret&token=abc", http.StatusFound)
	}))
	defer entryServer.Close()

	allowLocal := func(*url.URL) error { return nil }
	client, err := NewReleaseHTTPClient(ReleaseProxyConfig{Mode: ReleaseProxyModeDirect, TimeoutSeconds: 10}, allowLocal)
	if err != nil {
		t.Fatal(err)
	}
	policy := ReleaseRetryPolicy{
		MaxAttempts: 3,
		TotalBudget: 15 * time.Second,
		BaseDelay:   10 * time.Millisecond,
		MaxDelay:    20 * time.Millisecond,
		Sleep:       func(context.Context, time.Duration) error { return nil },
	}
	body, status, err := DoSafeReleaseGet(
		context.Background(),
		client,
		entryServer.URL+"/releases/download/v0.2.0/release-manifest.json",
		map[string]string{"Authorization": "Bearer origin-only-token"},
		1<<20,
		policy,
		allowLocal,
	)
	if err != nil || status != http.StatusOK || !strings.Contains(string(body), `"product":"zero"`) {
		t.Fatalf("expected 302 + reset retry to succeed, status=%d err=%v body=%s", status, err, body)
	}
	if entryHits.Load() != 2 || cdnHits.Load() != 2 {
		t.Fatalf("expected 2 entry hits (re-resolving 302) and 2 cdn hits, got entry=%d cdn=%d", entryHits.Load(), cdnHits.Load())
	}
	if leakedHeader.Load() {
		t.Fatal("Authorization or Proxy-Authorization header leaked across redirected host")
	}

	// Verify 404 is NEVER retried.
	var notFoundHits atomic.Int32
	nfServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		notFoundHits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer nfServer.Close()
	_, status, err = DoSafeReleaseGet(context.Background(), client, nfServer.URL+"/missing", nil, 1024, policy, allowLocal)
	if err == nil || status != http.StatusNotFound || notFoundHits.Load() != 1 {
		t.Fatalf("expected 404 to stop immediately after 1 attempt, status=%d hits=%d err=%v", status, notFoundHits.Load(), err)
	}
}

func TestIssue85HTTPProxyTunnelAndErrorSanitization(t *testing.T) {
	// Verify proxy config validation and error sanitization.
	sanitized := SanitizeDiagnosticError(`Get "https://release-assets.githubusercontent.com/file.tar.gz?X-Amz-Signature=secret123&jwt=abc": proxyconnect tcp http://alice:topsecret@127.0.0.1:7890: Authorization: Bearer tok_999999`)
	for _, forbidden := range []string{"secret123", "jwt=abc", "topsecret", "tok_999999"} {
		if strings.Contains(sanitized, forbidden) {
			t.Fatalf("sanitized error leaked sensitive string %q: %s", forbidden, sanitized)
		}
	}
	if !strings.Contains(sanitized, "?[redacted]") {
		t.Fatalf("expected query string to be replaced with ?[redacted], got: %s", sanitized)
	}

	// Verify HTTP proxy actually receives requests for panel fetches.
	var proxyUsed atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("proxied-ok"))
	}))
	defer upstream.Close()

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyUsed.Store(true)
		resp, err := http.Get(r.URL.String())
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxySrv.Close()

	proxyAddr := strings.TrimPrefix(proxySrv.URL, "http://")
	allowLocal := func(*url.URL) error { return nil }
	client, err := NewReleaseHTTPClient(ReleaseProxyConfig{
		Mode:           ReleaseProxyModeHTTP,
		Scheme:         "http",
		Address:        proxyAddr,
		Username:       "ops",
		Password:       "pw123",
		TimeoutSeconds: 10,
	}, allowLocal)
	if err != nil {
		t.Fatal(err)
	}
	body, _, err := DoSafeReleaseGet(context.Background(), client, upstream.URL+"/manifest.json", nil, 1024, ReleaseRetryPolicy{MaxAttempts: 1}, allowLocal)
	if err != nil || string(body) != "proxied-ok" || !proxyUsed.Load() {
		t.Fatalf("expected HTTP proxy to tunnel request, proxyUsed=%v body=%q err=%v", proxyUsed.Load(), string(body), err)
	}

	// Verify SOCKS5 proxy client construction succeeds cleanly.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if _, err := NewReleaseHTTPClient(ReleaseProxyConfig{
		Mode:    ReleaseProxyModeSOCKS5,
		Scheme:  "socks5h",
		Address: ln.Addr().String(),
	}, allowLocal); err != nil {
		t.Fatalf("expected SOCKS5 client creation to succeed, got %v", err)
	}
}

func TestIssue85VerifiedReleaseCacheCoalescingIntegrityAndArchProtection(t *testing.T) {
	cache := NewVerifiedReleaseCache(t.TempDir(), 1024)
	amd64Bin := minimalTestELF(62, "zero-v0.2.0-amd64")
	sumA := sha256.Sum256(amd64Bin)
	amd64SHA := hex.EncodeToString(sumA[:])
	archive, archiveSHA := makeTarGzBinary(t, "zero", amd64Bin)
	_ = archive

	key := ReleaseCacheKey{
		Version:        "0.2.0",
		Tag:            "v0.2.0",
		OS:             "linux",
		Arch:           "amd64",
		ABI:            "musl",
		ArtifactName:   "zero-linux-x86_64-musl.tar.gz",
		ArtifactSHA256: archiveSHA,
		BinaryName:     "zero",
		BinarySHA256:   amd64SHA,
		TrustSource:    TrustSourceManifestV1SHA256,
	}

	// 1. Two concurrent same-platform nodes coalesce into a single upstream download.
	var downloads atomic.Int32
	gate := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, 2)
	shas := make([]string, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, sha, _, err := cache.FetchOrReuse(context.Background(), key, func(ctx context.Context) ([]byte, string, error) {
				downloads.Add(1)
				<-gate
				return amd64Bin, amd64SHA, nil
			})
			shas[idx] = sha
			errs[idx] = err
		}(i)
	}
	time.Sleep(30 * time.Millisecond)
	close(gate)
	wg.Wait()

	if errs[0] != nil || errs[1] != nil || shas[0] != amd64SHA || shas[1] != amd64SHA {
		t.Fatalf("concurrent coalesced fetch failed: errs=%v shas=%v", errs, shas)
	}
	if downloads.Load() != 1 {
		t.Fatalf("expected exactly 1 upstream download for 2 concurrent nodes, got %d", downloads.Load())
	}

	// 2. Wrong architecture must be rejected!
	if _, _, err := cache.LoadVerifiedBySHA(amd64SHA, "0.2.0", "linux", "arm64"); err == nil {
		t.Fatal("expected arm64 load of amd64 cached artifact to be rejected")
	}

	// 3. Version mismatch must be rejected!
	if _, _, err := cache.LoadVerifiedBySHA(amd64SHA, "0.2.1", "linux", "amd64"); err == nil {
		t.Fatal("expected mismatched version load to be rejected")
	}

	// 4. Corrupted cached binary must fail verification and be purged (never served).
	corrupted := append([]byte(nil), amd64Bin...)
	corrupted[len(corrupted)-1] ^= 0xff
	if err := os.WriteFile(cache.binPath(amd64SHA), corrupted, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cache.LoadVerifiedBySHA(amd64SHA, "0.2.0", "linux", "amd64"); err == nil {
		t.Fatal("expected corrupted cached artifact to be rejected")
	}
	if _, statErr := os.Stat(cache.binPath(amd64SHA)); !os.IsNotExist(statErr) {
		t.Fatal("expected corrupted cached binary to be removed after detection")
	}

	// 5. In-use protection prevents eviction of an active artifact when storage quota is tight.
	bin1 := minimalTestELF(62, strings.Repeat("A", 300))
	s1 := sha256.Sum256(bin1)
	sha1 := hex.EncodeToString(s1[:])
	bin2 := minimalTestELF(62, strings.Repeat("B", 300))
	s2 := sha256.Sum256(bin2)
	sha2 := hex.EncodeToString(s2[:])
	bin3 := minimalTestELF(62, strings.Repeat("C", 300))
	s3 := sha256.Sum256(bin3)
	sha3 := hex.EncodeToString(s3[:])

	tightCache := NewVerifiedReleaseCache(t.TempDir(), int64(len(bin1)*2))
	if err := tightCache.Store(ReleaseCacheKey{Version: "0.2.1", OS: "linux", Arch: "amd64", ABI: "musl"}, bin1, sha1); err != nil {
		t.Fatal(err)
	}
	release1 := tightCache.Acquire(sha1)
	defer release1()
	time.Sleep(10 * time.Millisecond)
	if err := tightCache.Store(ReleaseCacheKey{Version: "0.2.2", OS: "linux", Arch: "amd64", ABI: "musl"}, bin2, sha2); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if err := tightCache.Store(ReleaseCacheKey{Version: "0.2.3", OS: "linux", Arch: "amd64", ABI: "musl"}, bin3, sha3); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tightCache.LoadVerifiedBySHA(sha1, "0.2.1", "linux", "amd64"); err != nil {
		t.Fatalf("in-use artifact sha1 must be protected from eviction: %v", err)
	}
	if _, _, err := tightCache.LoadVerifiedBySHA(sha2, "0.2.2", "linux", "amd64"); err == nil {
		t.Fatal("expected idle older artifact sha2 to be evicted when over quota")
	}
}
