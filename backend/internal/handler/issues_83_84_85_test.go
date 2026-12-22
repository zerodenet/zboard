package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func testHandlerELF(machine uint16, marker string) ([]byte, string) {
	buf := make([]byte, 128+len(marker))
	copy(buf[0:4], []byte{0x7f, 'E', 'L', 'F'})
	buf[4] = 2
	buf[5] = 1
	buf[6] = 1
	binary.LittleEndian.PutUint16(buf[16:18], 2)
	binary.LittleEndian.PutUint16(buf[18:20], machine)
	binary.LittleEndian.PutUint32(buf[20:24], 1)
	binary.LittleEndian.PutUint64(buf[32:40], 64)
	binary.LittleEndian.PutUint16(buf[52:54], 64)
	binary.LittleEndian.PutUint16(buf[54:56], 56)
	binary.LittleEndian.PutUint16(buf[56:58], 1)
	binary.LittleEndian.PutUint32(buf[64:68], 1)
	binary.LittleEndian.PutUint32(buf[68:72], 5)
	binary.LittleEndian.PutUint64(buf[96:104], uint64(len(buf)))
	binary.LittleEndian.PutUint64(buf[104:112], uint64(len(buf)))
	copy(buf[128:], []byte(marker))
	sum := sha256.Sum256(buf)
	return buf, hex.EncodeToString(sum[:])
}

func TestIssue83And84RoutePolicyIsolationPreviewAndManagementConnections(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token

	if err := h.db.Create(&model.Installation{ID: 1, SiteURL: "https://panel.example.com"}).Error; err != nil {
		t.Fatal(err)
	}

	// Create node with initial control_link & SSH verified rescue channel.
	encSSHPwd, err := h.credentialCipher.Encrypt("test-ssh-rescue-pwd")
	if err != nil {
		t.Fatal(err)
	}
	verifiedAt := time.Now().UTC()
	node := model.Node{
		Name:                  "edge-hk-01",
		Region:                "HK",
		Address:               "198.51.100.20",
		Config:                `{"control_link":{"connect_timeout_ms":18000,"announce_health_on_connect":true,"auto_subscribe_events":[]}}`,
		IsEnabled:             true,
		LifecycleStatus:       "active",
		SSHHost:               "198.51.100.20",
		SSHPort:               22,
		SSHUser:               "root",
		SSHAuthMethod:         sshAuthPassword,
		SSHPwd:                encSSHPwd,
		SSHPrivilegeMode:      sshPrivilegeNone,
		SSHHostKeyFingerprint: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		SSHVerifiedAt:         &verifiedAt,
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}

	// Create a shared proxy pool accessible to this node.
	poolRaw := `{"outbounds":[{"tag":"hk-relay","protocol":{"type":"socks5","server":"198.51.100.30","port":1080}}],"outbound_groups":[{"tag":"hk-auto","type":"urltest","outbounds":["hk-relay"]}],"target":"hk-auto"}`
	encPool, err := h.credentialCipher.Encrypt(poolRaw)
	if err != nil {
		t.Fatal(err)
	}
	pool := model.NodeProxyPool{
		NodeID:   node.ID,
		Name:     "香港出口池",
		Config:   encPool,
		Revision: 1,
	}
	if err := h.db.Create(&pool).Error; err != nil {
		t.Fatal(err)
	}

	// Create one active protocol endpoint bound to the proxy pool.
	encServer, err := h.credentialCipher.Encrypt(`{"type":"vless","users":[]}`)
	if err != nil {
		t.Fatal(err)
	}
	ep := model.ProtocolEndpoint{
		NodeID:            node.ID,
		Name:              "VLESS 主入口",
		Protocol:          "vless",
		Address:           "198.51.100.20",
		ListenAddress:     "0.0.0.0",
		Port:              443,
		IsActive:          true,
		ServiceKind:       "protocol",
		ServerConfig:      encServer,
		EgressProxyPoolID: &pool.ID,
	}
	if err := h.db.Create(&ep).Error; err != nil {
		t.Fatal(err)
	}

	// 1. GET route-policy with 0 custom rules must still explain active inbound proxy-pool binding,
	// label offline config_preview, and expose 3 honest management channels.
	getReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d/route-policy", node.ID), nil)
	getReq.Header.Set("Authorization", "Bearer "+token)
	getRec := httptest.NewRecorder()
	h.NodeRoutePolicyHandler(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET route-policy status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	body := getRec.Body.String()
	for _, want := range []string{`"evidence_mode":"config_preview"`, "香港出口池", `"reverse_control"`, `"event_webhook"`, `"maintenance_download"`, `"ssh_rescue_available":true`} {
		if !strings.Contains(body, want) {
			t.Fatalf("GET route-policy missing %q in %s", want, body)
		}
	}

	// 2. Preview catches missing asn_database and invalid outbound tag with exact locations.
	previewBody := `{
		"route_policy": {
			"rules": [
				{"name": "asn-rule", "condition": {"type": "asn", "values": [13335]}, "action": {"type": "route", "outbound": "missing-exit"}}
			],
			"dns_dispatch": []
		}
	}`
	prevReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/route-policy/preview", node.ID), bytes.NewBufferString(previewBody))
	prevReq.Header.Set("Authorization", "Bearer "+token)
	prevRec := httptest.NewRecorder()
	h.NodeRoutePolicyPreviewHandler(prevRec, prevReq)
	if prevRec.Code != http.StatusOK {
		t.Fatalf("preview status=%d body=%s", prevRec.Code, prevRec.Body.String())
	}
	var prevEnv struct {
		Data routePolicyPreviewResponse `json:"data"`
	}
	if err := json.Unmarshal(prevRec.Body.Bytes(), &prevEnv); err != nil {
		t.Fatal(err)
	}
	if prevEnv.Data.Valid || len(prevEnv.Data.ValidationErrors) < 2 {
		t.Fatalf("expected invalid preview with missing asn_database and missing outbound errors, got %+v", prevEnv.Data)
	}
	if prevEnv.Data.ImpactScope.AffectsManagementConnection {
		t.Fatalf("route-only preview must not affect management connection: %+v", prevEnv.Data.ImpactScope)
	}

	// 3. Updating ONLY route_policy must NEVER overwrite or clear control_link (including empty [] auto_subscribe_events).
	routeOnlyPut := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/nodes/%d/route-policy", node.ID), bytes.NewBufferString(`{
		"route_policy": {
			"rules": [{"name": "direct-example", "condition": {"type": "domain", "values": ["example.com"]}, "action": {"type": "direct"}}],
			"dns_dispatch": []
		}
	}`))
	routeOnlyPut.Header.Set("Authorization", "Bearer "+token)
	routeOnlyRec := httptest.NewRecorder()
	h.NodeRoutePolicyHandler(routeOnlyRec, routeOnlyPut)
	if routeOnlyRec.Code != http.StatusOK {
		t.Fatalf("PUT route_policy only status=%d body=%s", routeOnlyRec.Code, routeOnlyRec.Body.String())
	}
	var refreshed model.Node
	if err := h.db.First(&refreshed, node.ID).Error; err != nil {
		t.Fatal(err)
	}
	parsedCfg, err := zeroadapter.ParseAndValidateNodeZeroConfig(refreshed.Config)
	if err != nil {
		t.Fatal(err)
	}
	if parsedCfg.ControlLink == nil || parsedCfg.ControlLink.ConnectTimeoutMS == nil || *parsedCfg.ControlLink.ConnectTimeoutMS != 18000 ||
		parsedCfg.ControlLink.AutoSubscribeEvents == nil || len(*parsedCfg.ControlLink.AutoSubscribeEvents) != 0 {
		t.Fatalf("route-only update unexpectedly altered control_link: %+v", parsedCfg.ControlLink)
	}

	// Removing a saved domain rule can change routing for every active inbound.
	remove := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/route-policy/preview", node.ID),
		strings.NewReader(`{"route_policy":{"rules":[],"dns_dispatch":[]}}`))
	remove.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.NodeRoutePolicyPreviewHandler(rec, remove)
	var removal struct {
		Data routePolicyPreviewResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &removal); err != nil || rec.Code != http.StatusOK || !removal.Data.Valid {
		t.Fatalf("preview removal failed: %d %v %s", rec.Code, err, rec.Body.String())
	}
	if tags := removal.Data.ImpactScope.AffectedInbounds; len(tags) != 1 || tags[0] != fmt.Sprintf("endpoint-%d", ep.ID) {
		t.Fatalf("deleting the saved rule should affect the active inbound, got %v", tags)
	}

	// 4. Updating ONLY control_link with fixed_proxy detour_proxy_pool_id preserves route_policy!
	clOnlyPut := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/nodes/%d/route-policy", node.ID), bytes.NewBufferString(fmt.Sprintf(`{
		"control_link": {
			"connect_timeout_ms": 15000,
			"announce_health_on_connect": true,
			"auto_subscribe_events": null,
			"detour_policy": "fixed_proxy",
			"detour_proxy_pool_id": %d
		}
	}`, pool.ID)))
	clOnlyPut.Header.Set("Authorization", "Bearer "+token)
	clOnlyRec := httptest.NewRecorder()
	h.NodeRoutePolicyHandler(clOnlyRec, clOnlyPut)
	if clOnlyRec.Code != http.StatusOK {
		t.Fatalf("PUT control_link only status=%d body=%s", clOnlyRec.Code, clOnlyRec.Body.String())
	}
	if err := h.db.First(&refreshed, node.ID).Error; err != nil {
		t.Fatal(err)
	}
	parsedCfg, err = zeroadapter.ParseAndValidateNodeZeroConfig(refreshed.Config)
	if err != nil {
		t.Fatal(err)
	}
	if parsedCfg.RoutePolicy == nil || len(parsedCfg.RoutePolicy.Rules) != 1 || parsedCfg.ControlLink == nil ||
		parsedCfg.ControlLink.DetourProxyPoolID == nil || *parsedCfg.ControlLink.DetourProxyPoolID != pool.ID {
		t.Fatalf("control_link-only update did not preserve route_policy or detour pool: %+v", parsedCfg)
	}

	// 5. Management connection test checks pool loading & SSH rescue cleanly.
	testReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/management-connection/test", node.ID), bytes.NewBufferString(`{"target":"ssh_rescue"}`))
	testReq.Header.Set("Authorization", "Bearer "+token)
	testRec := httptest.NewRecorder()
	h.NodeManagementConnectionTestHandler(testRec, testReq)
	if testRec.Code != http.StatusOK || !strings.Contains(testRec.Body.String(), `"ok":true`) {
		t.Fatalf("expected ssh_rescue test ok, status=%d body=%s", testRec.Code, testRec.Body.String())
	}
}

func TestIssue85KernelReleaseProxyAPIAndCachedArtifactReconcile(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token
	h.zeroArtifactDir = t.TempDir()

	// 1. Save panel release proxy config and verify password is encrypted and never returned.
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/admin/kernel/release-proxy", bytes.NewBufferString(`{
		"mode": "http",
		"scheme": "http",
		"address": "127.0.0.1:7890",
		"username": "panel-ops",
		"password": "super-secret-proxy-password",
		"timeout_seconds": 25
	}`))
	putReq.Header.Set("Authorization", "Bearer "+token)
	putRec := httptest.NewRecorder()
	h.AdminKernelReleaseProxyHandler(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT release-proxy status=%d body=%s", putRec.Code, putRec.Body.String())
	}
	if strings.Contains(putRec.Body.String(), "super-secret-proxy-password") || !strings.Contains(putRec.Body.String(), `"has_password":true`) {
		t.Fatalf("release-proxy response must redact password and set has_password=true: %s", putRec.Body.String())
	}

	// 2. Test direct probe with 302 + first-attempt reset recovery + manifest validation.
	var assetHits atomic.Int32
	manifestJSON := `{"schema_version":1,"product":"zero","version":"0.2.0","git_commit":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","artifacts":[{"name":"zero-linux-x86_64.tar.gz","os":"linux","arch":"amd64","abi":"gnu","sha256":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","binary_name":"zero","binary_sha256":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"}]}`
	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if assetHits.Add(1) == 1 {
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
		}
		_, _ = w.Write([]byte(manifestJSON))
	}))
	defer cdnSrv.Close()

	var apiSrv *httptest.Server
	apiSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases" {
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"tag_name": "v0.2.0",
				"assets": []map[string]any{
					{"name": "release-manifest.json", "browser_download_url": apiSrv.URL + "/download/manifest", "size": len(manifestJSON)},
					{"name": "zero-linux-x86_64.tar.gz", "browser_download_url": apiSrv.URL + "/download/bin", "size": 1024},
					{"name": "zero-linux-x86_64.tar.gz.sha256", "browser_download_url": apiSrv.URL + "/download/sha", "size": 100},
				},
			}})
			return
		}
		http.Redirect(w, r, cdnSrv.URL+"/signed-manifest?X-Amz-Signature=leak_check_secret", http.StatusFound)
	}))
	defer apiSrv.Close()

	prevReleases := zeroReleasesAPIOverride
	prevValidator := zeroReleaseURLValidator
	prevRetry := zeroReleaseRetryOverride
	zeroReleasesAPIOverride = apiSrv.URL + "/releases"
	zeroReleaseURLValidator = func(*url.URL) error { return nil }
	zeroReleaseRetryOverride = &zeroadapter.ReleaseRetryPolicy{
		MaxAttempts: 3,
		TotalBudget: 10 * time.Second,
		BaseDelay:   5 * time.Millisecond,
		MaxDelay:    10 * time.Millisecond,
		Sleep:       func(_ context.Context, _ time.Duration) error { return nil },
	}
	t.Cleanup(func() {
		zeroReleasesAPIOverride = prevReleases
		zeroReleaseURLValidator = prevValidator
		zeroReleaseRetryOverride = prevRetry
	})

	testReq := httptest.NewRequest(http.MethodPost, "/api/v1/admin/kernel/release-proxy/test", bytes.NewBufferString(`{"mode":"direct"}`))
	testReq.Header.Set("Authorization", "Bearer "+token)
	testRec := httptest.NewRecorder()
	h.AdminKernelReleaseProxyTestHandler(testRec, testReq)
	if testRec.Code != http.StatusOK || !strings.Contains(testRec.Body.String(), `"ok":true`) || !strings.Contains(testRec.Body.String(), `"manifest_tested":true`) {
		t.Fatalf("expected direct release test to recover from 302+reset and validate manifest, status=%d body=%s", testRec.Code, testRec.Body.String())
	}

	// An unsaved probe against another local proxy must never receive the saved password.
	var contacted, leaked atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contacted.Store(true)
		auth, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(r.Header.Get("Proxy-Authorization"), "Basic "))
		if strings.Contains(string(auth), "super-secret-proxy-password") {
			leaked.Store(true)
		}
		_, _ = w.Write([]byte("[]"))
	}))
	defer proxy.Close()
	changed := fmt.Sprintf(`{"mode":"http","address":"%s","username":"panel-ops"}`, proxy.Listener.Addr())
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		path := "/api/v1/admin/kernel/release-proxy"
		handle := h.AdminKernelReleaseProxyHandler
		if method == http.MethodPost {
			path += "/test"
			handle = h.AdminKernelReleaseProxyTestHandler
		}
		req := httptest.NewRequest(method, path, strings.NewReader(changed))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		handle(rec, req)
		if rec.Code != http.StatusOK || !contacted.Load() || leaked.Load() || (method == http.MethodPut && !strings.Contains(rec.Body.String(), `"has_password":false`)) {
			t.Fatalf("%s proxy identity change failed: status %d contacted %v leaked %v", method, rec.Code, contacted.Load(), leaked.Load())
		}
	}

	// 3. Verified cached artifact listing & explicit reconcile validation (accepts valid, rejects wrong arch/version).
	amd64Bin, amd64SHA := testHandlerELF(62, "zero-cached-0.2.0")
	if err := h.verifiedReleaseCache().Store(zeroadapter.ReleaseCacheKey{
		Version:      "0.2.0",
		Tag:          "v0.2.0",
		OS:           "linux",
		Arch:         "amd64",
		ABI:          "musl",
		ArtifactName: "zero-linux-x86_64-musl.tar.gz",
		TrustSource:  zeroadapter.TrustSourceManifestV1SHA256,
	}, amd64Bin, amd64SHA); err != nil {
		t.Fatal(err)
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/admin/kernel/cached-artifacts", nil)
	listReq.Header.Set("Authorization", "Bearer "+token)
	listRec := httptest.NewRecorder()
	h.AdminKernelCachedArtifactsHandler(listRec, listReq)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), amd64SHA) {
		t.Fatalf("expected cached artifact list to include %s, status=%d body=%s", amd64SHA, listRec.Code, listRec.Body.String())
	}

	// Verify reconcile rejects wrong architecture cached artifact!
	verifiedAt := time.Now().UTC()
	armNode := model.Node{
		Name:                  "arm-node-01",
		Region:                "JP",
		Address:               "198.51.100.55",
		Config:                "{}",
		IsEnabled:             true,
		LifecycleStatus:       "active",
		SSHHost:               "198.51.100.55",
		SSHPort:               22,
		SSHUser:               "root",
		SSHAuthMethod:         sshAuthPassword,
		SSHPwd:                "encrypted-placeholder",
		SSHHostKeyFingerprint: "SHA256:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB",
		SSHVerifiedAt:         &verifiedAt,
	}
	if err := h.db.Create(&armNode).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Create(&model.NodeKernelState{
		NodeID:       armNode.ID,
		PlatformOS:   "linux",
		Architecture: "aarch64",
		Status:       "healthy",
	}).Error; err != nil {
		t.Fatal(err)
	}
	badReconcile := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/kernel/reconcile", armNode.ID), bytes.NewBufferString(fmt.Sprintf(`{"version":"0.2.0","cached_artifact_sha256":"%s"}`, amd64SHA)))
	badReconcile.Header.Set("Authorization", "Bearer "+token)
	badRec := httptest.NewRecorder()
	h.NodeKernelReconcileAsyncHandler(badRec, badReconcile)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when dispatching amd64 cached artifact to aarch64 node, got %d body=%s", badRec.Code, badRec.Body.String())
	}
}

func TestIssue85UnreadableProxyDoesNotOverwriteOrProbeDirectly(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	store := h.services.KernelReleaseProxy(h.credentialCipher)
	const broken = `{"mode":"http","password":"fixture-only",`
	if err := store.Save(context.Background(), broken); err != nil {
		t.Fatal(err)
	}
	var contacted atomic.Bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		contacted.Store(true)
		_, _ = w.Write([]byte("[]"))
	}))
	defer api.Close()
	prevAPI, prevValidator := zeroReleasesAPIOverride, zeroReleaseURLValidator
	zeroReleasesAPIOverride, zeroReleaseURLValidator = api.URL, func(*url.URL) error { return nil }
	t.Cleanup(func() { zeroReleasesAPIOverride, zeroReleaseURLValidator = prevAPI, prevValidator })

	for _, tc := range []struct {
		method, suffix, body string
		handle               http.HandlerFunc
	}{
		{http.MethodPost, "/test", `{"use_saved":true}`, h.AdminKernelReleaseProxyTestHandler},
		{http.MethodPut, "", `{"mode":"http","address":"127.0.0.1:8080"}`, h.AdminKernelReleaseProxyHandler},
	} {
		req := httptest.NewRequest(tc.method, "/api/v1/admin/kernel/release-proxy"+tc.suffix, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+f.token)
		rec := httptest.NewRecorder()
		tc.handle(rec, req)
		if rec.Code != http.StatusInternalServerError || contacted.Load() || strings.Contains(rec.Body.String(), "fixture-only") {
			t.Errorf("%s: status %d, contacted release API: %v", tc.method, rec.Code, contacted.Load())
		}
	}
	if raw, found, err := store.Load(context.Background()); err != nil || !found || raw != broken {
		t.Error("unreadable configuration overwritten")
	}
}

func TestIssue83ImpactedInboundsCompareSavedAndProposedRules(t *testing.T) {
	policy := func(tag string) *zeroadapter.NodeRoutePolicy {
		return &zeroadapter.NodeRoutePolicy{Rules: []zeroadapter.NodeRouteRule{{
			Condition: map[string]any{"type": "inbound", "values": []string{tag}},
		}}}
	}
	before, after := policy("endpoint-1"), policy("endpoint-2")
	if tags, all := changedRouteInbounds(before, policy("endpoint-1")); all || len(tags) != 0 {
		t.Fatalf("unchanged policy reported impact: %v all=%v", tags, all)
	}
	if tags, all := changedRouteInbounds(before, after); all || len(tags) != 2 || !tags["endpoint-1"] || !tags["endpoint-2"] {
		t.Fatalf("moved rule must include both inbounds: %v all=%v", tags, all)
	}
	after.ASNDatabase = "/example/asn.mmdb"
	if _, all := changedRouteInbounds(before, after); !all {
		t.Fatal("shared ASN database change must include all inbounds")
	}
}
