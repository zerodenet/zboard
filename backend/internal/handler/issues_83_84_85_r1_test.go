package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func setupIssue83RouteFixture(t *testing.T) (*handlers, *orderFixture, model.Node) {
	t.Helper()
	f := newOrderFixture(t)
	h := f.h
	if err := h.db.Create(&model.Installation{ID: 1, SiteURL: "https://panel.example.com"}).Error; err != nil {
		t.Fatal(err)
	}
	node := model.Node{
		Name:            "edge-83",
		Region:          "HK",
		Address:         "198.51.100.83",
		Config:          "{}",
		IsEnabled:       true,
		LifecycleStatus: "active",
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	encServer, err := h.credentialCipher.Encrypt(`{"type":"vless","users":[]}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, port := range []int{443, 8443} {
		ep := model.ProtocolEndpoint{
			NodeID:        node.ID,
			Name:          fmt.Sprintf("VLESS %d", port),
			RuntimeKey:    fmt.Sprintf("issue83-%d", port),
			Protocol:      "vless",
			Address:       "198.51.100.83",
			ListenAddress: "0.0.0.0",
			Port:          port,
			IsActive:      true,
			ServiceKind:   "protocol",
			ServerConfig:  encServer,
		}
		if err := h.db.Create(&ep).Error; err != nil {
			t.Fatal(err)
		}
	}
	// Reload to keep node timestamps consistent with database records.
	if err := h.db.First(&node, node.ID).Error; err != nil {
		t.Fatal(err)
	}
	return h, &f, node
}

func TestIssue83PreviewReportsAllAffectedInboundsAndSaveRejectsInvalidExit(t *testing.T) {
	h, f, node := setupIssue83RouteFixture(t)
	token := f.token

	preview := func(body string) routePolicyPreviewResponse {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/route-policy/preview", node.ID), bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.NodeRoutePolicyPreviewHandler(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("preview status=%d body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data routePolicyPreviewResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		return env.Data
	}

	// Domain-only custom rule can affect every active inbound (both 443 and 8443).
	domainPreview := preview(`{"route_policy":{"rules":[{"name":"domain-direct","condition":{"type":"domain","values":["example.com"]},"action":{"type":"direct"}}],"dns_dispatch":[]}}`)
	if !domainPreview.Valid {
		t.Fatalf("expected valid domain preview, got %+v", domainPreview.ValidationErrors)
	}
	if len(domainPreview.ImpactScope.AffectedInbounds) != 2 ||
		domainPreview.ImpactScope.AffectedInbounds[0] != "endpoint-1" ||
		domainPreview.ImpactScope.AffectedInbounds[1] != "endpoint-2" {
		t.Fatalf("expected both inbounds affected, got %+v", domainPreview.ImpactScope.AffectedInbounds)
	}

	// Composite condition restricted to endpoint-1 only affects endpoint-1.
	compositePreview := preview(`{"route_policy":{"rules":[{"name":"mixed","condition":{"type":"all","conditions":[{"type":"inbound","values":["endpoint-1"]},{"type":"domain","values":["example.com"]}]},"action":{"type":"direct"}}],"dns_dispatch":[]}}`)
	if !compositePreview.Valid {
		t.Fatalf("expected valid composite preview, got %+v", compositePreview.ValidationErrors)
	}
	if len(compositePreview.ImpactScope.AffectedInbounds) != 1 || compositePreview.ImpactScope.AffectedInbounds[0] != "endpoint-1" {
		t.Fatalf("expected only endpoint-1 affected, got %+v", compositePreview.ImpactScope.AffectedInbounds)
	}

	// Deleting all custom rules removes the impact scope instead of keeping stale inbounds.
	emptyPreview := preview(`{"route_policy":{"rules":[],"dns_dispatch":[]}}`)
	if len(emptyPreview.ImpactScope.AffectedInbounds) != 0 {
		t.Fatalf("expected no affected inbounds after deleting rules, got %+v", emptyPreview.ImpactScope.AffectedInbounds)
	}

	// The same invalid outbound must be rejected by save, not persisted or queued.
	invalidRule := `{"route_policy":{"rules":[{"name":"bad","condition":{"type":"domain","values":["example.com"]},"action":{"type":"route","outbound":"missing-exit"}}],"dns_dispatch":[]}}`
	invalidPreview := preview(invalidRule)
	if invalidPreview.Valid || len(invalidPreview.ValidationErrors) == 0 {
		t.Fatalf("expected invalid preview for missing outbound, got %+v", invalidPreview)
	}
	var before model.Node
	if err := h.db.First(&before, node.ID).Error; err != nil {
		t.Fatal(err)
	}
	putReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/nodes/%d/route-policy", node.ID), bytes.NewBufferString(invalidRule))
	putReq.Header.Set("Authorization", "Bearer "+token)
	putRec := httptest.NewRecorder()
	h.NodeRoutePolicyHandler(putRec, putReq)
	if putRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid outbound save, got %d body=%s", putRec.Code, putRec.Body.String())
	}
	if !strings.Contains(putRec.Body.String(), "校验未通过") && !strings.Contains(putRec.Body.String(), "missing-exit") {
		t.Fatalf("expected save error to explain validation failure, got %s", putRec.Body.String())
	}
	var after model.Node
	if err := h.db.First(&after, node.ID).Error; err != nil {
		t.Fatal(err)
	}
	if after.Config != before.Config {
		t.Fatalf("invalid save modified node config: before=%s after=%s", before.Config, after.Config)
	}
	var pending int64
	if err := h.db.Model(&model.NodeConfigPublish{}).Where("node_id = ?", node.ID).Count(&pending).Error; err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("invalid save queued a config publication: %d", pending)
	}

	// Snapshot load failure must be reported as "cannot verify" rather than silently passing.
	if err := h.db.Where("id = ?", 1).Delete(&model.Installation{}).Error; err != nil {
		t.Fatal(err)
	}
	snapshotPreview := preview(`{"route_policy":{"rules":[{"name":"ok","condition":{"type":"domain","values":["example.com"]},"action":{"type":"direct"}}],"dns_dispatch":[]}}`)
	if snapshotPreview.Valid || len(snapshotPreview.ValidationErrors) == 0 ||
		!strings.Contains(snapshotPreview.ValidationErrors[0].Message, "无法加载节点运行时配置快照") {
		t.Fatalf("snapshot failure must surface cannot-verify validation error, got %+v", snapshotPreview)
	}
	validRule := `{"route_policy":{"rules":[{"name":"ok","condition":{"type":"domain","values":["example.com"]},"action":{"type":"direct"}}],"dns_dispatch":[]}}`
	snapshotPut := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/nodes/%d/route-policy", node.ID), bytes.NewBufferString(validRule))
	snapshotPut.Header.Set("Authorization", "Bearer "+token)
	snapshotPutRec := httptest.NewRecorder()
	h.NodeRoutePolicyHandler(snapshotPutRec, snapshotPut)
	if snapshotPutRec.Code != http.StatusBadRequest || !strings.Contains(snapshotPutRec.Body.String(), "无法加载节点运行时配置快照") {
		t.Fatalf("save must refuse when snapshot cannot be verified, got %d body=%s", snapshotPutRec.Code, snapshotPutRec.Body.String())
	}
	var afterFailure model.Node
	if err := h.db.First(&afterFailure, node.ID).Error; err != nil {
		t.Fatal(err)
	}
	if afterFailure.Config != before.Config {
		t.Fatalf("unverifiable save modified node config: %s", afterFailure.Config)
	}
}

func TestIssue84PendingAndLegacyManagementExitAreNotReportedAsActiveProxy(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	now := time.Now().UTC()
	poolID := uint(7)
	cfg := zeroadapter.NodeZeroConfig{
		ControlLink: &zeroadapter.ControlLinkConnectOptions{
			DetourPolicy:      zeroadapter.ControlLinkDetourPolicyFixedProxy,
			DetourProxyPoolID: &poolID,
		},
	}
	binarySHA := strings.Repeat("c", 64)
	node := model.Node{
		ID:              1,
		Name:            "edge-84",
		Config:          `{"control_link":{"detour_policy":"fixed_proxy","detour_proxy_pool_id":7}}`,
		IsEnabled:       true,
		LifecycleStatus: "active",
		KernelState: &model.NodeKernelState{
			NodeID:              1,
			Status:              "healthy",
			DesiredConfigSHA256: strings.Repeat("a", 64),
			AppliedConfigSHA256: strings.Repeat("b", 64),
			InstalledSHA256:     binarySHA,
			LastHealthyAt:       &now,
		},
	}
	poolCatalog := map[uint]routePolicyProxyPoolOption{
		7: {ID: 7, Name: "管理代理池", DefaultTarget: "auto"},
	}
	linkStatus := zeroControlLinkStatus{
		Online:      true,
		ConnectedAt: &now,
		Version:     "0.2.0",
	}

	// Desired != applied, capability unknown, existing online session: must be pending.
	view := h.buildManagementConnectionsView(t.Context(), node, cfg, linkStatus, poolCatalog, h.nodePublishStatus(t.Context(), node))
	reverse := managementChannelByKey(view, "reverse_control")
	if reverse == nil {
		t.Fatal("reverse_control channel missing")
	}
	if reverse.EffectiveExitState != "pending_confirmation" {
		t.Fatalf("expected pending_confirmation, got %q (%s)", reverse.EffectiveExitState, reverse.EffectiveExit)
	}
	if !strings.Contains(reverse.EffectiveExit, "待确认") || strings.HasPrefix(reverse.EffectiveExit, "固定代理 ·") {
		t.Fatalf("pending exit must not be reported as active fixed proxy: %s", reverse.EffectiveExit)
	}
	if !strings.Contains(reverse.ConfiguredExit, "管理代理池") {
		t.Fatalf("configured exit should stay visible for distinction: %q", reverse.ConfiguredExit)
	}

	// Applied config + known supported capability + session after apply => confirmed fixed proxy.
	appliedAt := time.Now().UTC().Add(-1 * time.Minute)
	connectedAt := time.Now().UTC()
	node.KernelState.DesiredConfigSHA256 = strings.Repeat("a", 64)
	node.KernelState.AppliedConfigSHA256 = strings.Repeat("a", 64)
	// A heartbeat is not a publication. Only a matching successful
	// deployment before this session can prove the exit was applied.
	heartbeat := connectedAt.Add(time.Minute)
	node.KernelState.LastHealthyAt = &heartbeat
	if err := h.db.Omit("KernelState").Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	h.controlLinkHub().SetDetourCapability(node.ID, binarySHA, true)
	linkStatus.ConnectedAt = &connectedAt
	assertPending := func() {
		t.Helper()
		view := h.buildManagementConnectionsView(t.Context(), node, cfg, linkStatus, poolCatalog, h.nodePublishStatus(t.Context(), node))
		if actual := managementChannelByKey(view, "reverse_control"); actual == nil || actual.EffectiveExitState != "pending_confirmation" {
			t.Fatalf("expected pending confirmation, got %+v", actual)
		}
	}
	assertPending()
	deployment := model.ProtocolDeployment{NodeID: node.ID, Status: "succeeded", DesiredConfigSHA256: node.KernelState.DesiredConfigSHA256, AppliedConfigSHA256: node.KernelState.AppliedConfigSHA256, FinishedAt: &appliedAt}
	if err := h.db.Create(&deployment).Error; err != nil {
		t.Fatal(err)
	}
	confirmedView := h.buildManagementConnectionsView(t.Context(), node, cfg, linkStatus, poolCatalog, h.nodePublishStatus(t.Context(), node))
	confirmed := managementChannelByKey(confirmedView, "reverse_control")
	if confirmed.EffectiveExitState != "fixed_proxy" || !strings.HasPrefix(confirmed.EffectiveExit, "固定代理 ·") {
		t.Fatalf("expected confirmed fixed proxy, got %q (%s)", confirmed.EffectiveExitState, confirmed.EffectiveExit)
	}

	// An existing session predating the applied config is still pending.
	linkStatus.ConnectedAt = nil
	assertPending()
	predating := appliedAt.Add(-time.Second)
	linkStatus.ConnectedAt = &predating
	oldSessionView := h.buildManagementConnectionsView(t.Context(), node, cfg, linkStatus, poolCatalog, h.nodePublishStatus(t.Context(), node))
	oldSession := managementChannelByKey(oldSessionView, "reverse_control")
	if oldSession.EffectiveExitState != "pending_confirmation" {
		t.Fatalf("session predating apply must be pending, got %q (%s)", oldSession.EffectiveExitState, oldSession.EffectiveExit)
	}

	// A reload after a second save must not reuse the previous deployment.
	linkStatus.ConnectedAt = &connectedAt
	if err := h.db.Create(&model.NodeConfigPublish{NodeID: node.ID, NextAttemptAt: now, LeaseUntil: now}).Error; err != nil {
		t.Fatal(err)
	}
	assertPending()

	// Legacy kernel rejects detour: effective exit must be direct compatibility, not proxy.
	h.controlLinkHub().SetDetourCapability(node.ID, binarySHA, false)
	linkStatus.ConnectedAt = &connectedAt
	legacyView := h.buildManagementConnectionsView(t.Context(), node, cfg, linkStatus, poolCatalog, h.nodePublishStatus(t.Context(), node))
	legacy := managementChannelByKey(legacyView, "reverse_control")
	if legacy.EffectiveExitState != "legacy_direct" || !strings.Contains(legacy.EffectiveExit, "旧版兼容方式直连") {
		t.Fatalf("expected legacy_direct compatibility, got %q (%s)", legacy.EffectiveExitState, legacy.EffectiveExit)
	}
}

func managementChannelByKey(view nodeManagementConnectionsView, channel string) *managementConnectionChannel {
	for i := range view.Channels {
		if view.Channels[i].Channel == channel {
			return &view.Channels[i]
		}
	}
	return nil
}

func TestIssue84ProbeDoesNotClaimCandidateExitConnectivity(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	token := f.token
	if err := h.db.Create(&model.Installation{ID: 1, SiteURL: "https://panel.example.com"}).Error; err != nil {
		t.Fatal(err)
	}
	verifiedAt := time.Now().UTC()
	node := model.Node{
		Name:                  "edge-84-probe",
		Address:               "198.51.100.84",
		Config:                "{}",
		IsEnabled:             true,
		LifecycleStatus:       "active",
		SSHHost:               "198.51.100.84",
		SSHPort:               22,
		SSHUser:               "root",
		SSHAuthMethod:         sshAuthPassword,
		SSHPwd:                "encrypted-placeholder",
		SSHPrivilegeMode:      sshPrivilegeNone,
		SSHHostKeyFingerprint: "SHA256:CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC",
		SSHVerifiedAt:         &verifiedAt,
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	poolRaw := `{"outbounds":[{"tag":"mgmt-relay","protocol":{"type":"socks5","server":"198.51.100.85","port":1080}}],"outbound_groups":[],"target":"mgmt-relay"}`
	encPool, err := h.credentialCipher.Encrypt(poolRaw)
	if err != nil {
		t.Fatal(err)
	}
	pool := model.NodeProxyPool{NodeID: node.ID, Name: "管理代理池", Config: encPool, Revision: 1}
	if err := h.db.Create(&pool).Error; err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"target":"reverse_control","control_link":{"detour_policy":"fixed_proxy","detour_proxy_pool_id":%d}}`, pool.ID)
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/management-connection/test", node.ID), bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.NodeManagementConnectionTestHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("management connection probe status=%d body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct {
			OK    bool                           `json:"ok"`
			Steps []managementConnectionTestStep `json:"steps"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Data.OK {
		t.Fatalf("probe must not claim success when candidate management exit is unconfirmed: %s", rec.Body.String())
	}
	found := false
	for _, step := range env.Data.Steps {
		if step.Key == "new_link_confirmation" {
			found = true
			if step.Status != "warning" || (!strings.Contains(step.Detail, "不能证明") && !strings.Contains(step.Detail, "待确认") && !strings.Contains(step.Detail, "尚未")) {
				t.Fatalf("unexpected new_link_confirmation step: %+v", step)
			}
		}
		if step.Key == "transport_health" && step.Status == "ok" && strings.Contains(step.Detail, "候选") && !strings.Contains(step.Detail, "不等同") && !strings.Contains(step.Detail, "不能证明") {
			t.Fatalf("transport probe must not be presented as candidate exit proof: %+v", step)
		}
	}
	if !found {
		t.Fatalf("expected explicit new_link_confirmation step, got %s", rec.Body.String())
	}
}

func TestIssue85OfflineCachedArtifactsRequireLivePlatformAndABI(t *testing.T) {
	h, _, node := offlineUploadFixture(t)
	ctx := context.Background()

	armBin, armSHA := testHandlerELF(183, "arm64-musl")
	gnuBin, gnuSHA := testHandlerELF(62, "amd64-gnu")
	muslBin, muslSHA := testHandlerELF(62, "amd64-musl")
	cache := h.verifiedReleaseCache()
	if err := cache.Store(zeroadapter.ReleaseCacheKey{
		Version: "0.2.0", Tag: "v0.2.0", OS: "linux", Arch: "arm64", ABI: "musl",
		ArtifactName: "zero-linux-aarch64-musl.tar.gz", BinaryName: "zero",
		TrustSource: zeroadapter.TrustSourceLegacySHA256,
	}, armBin, armSHA); err != nil {
		t.Fatal(err)
	}
	if err := cache.Store(zeroadapter.ReleaseCacheKey{
		Version: "0.2.0", Tag: "v0.2.0", OS: "linux", Arch: "amd64", ABI: "gnu",
		ArtifactName: "zero-linux-x86_64.tar.gz", BinaryName: "zero",
		TrustSource: zeroadapter.TrustSourceLegacySHA256,
	}, gnuBin, gnuSHA); err != nil {
		t.Fatal(err)
	}
	if err := cache.Store(zeroadapter.ReleaseCacheKey{
		Version: "0.2.0", Tag: "v0.2.0", OS: "linux", Arch: "amd64", ABI: "musl",
		ArtifactName: "zero-linux-x86_64-musl.tar.gz", BinaryName: "zero",
		TrustSource: zeroadapter.TrustSourceLegacySHA256,
	}, muslBin, muslSHA); err != nil {
		t.Fatal(err)
	}

	probe := network.KernelProbe{OperatingSystem: "linux", Architecture: "x86_64", Libc: "musl", Systemd: true}
	incompatible := []struct {
		name string
		sha  string
	}{
		{"arm64 cache for x86_64 node", armSHA},
		{"amd64 GNU cache for musl node", gnuSHA},
	}
	for _, tc := range incompatible {
		t.Run(tc.name, func(t *testing.T) {
			prepared, err := (offlineKernelPreparer{h: h, id: tc.sha}).PrepareKernelReconciliation(ctx, node.ID)
			if err != nil {
				t.Fatal(err)
			}
			release, err := prepared.ResolveRelease(ctx, probe, "0.2.0")
			if err == nil {
				activation := preparedHandlerKernelActivation{h: h, release: release.(preparedHandlerKernelRelease).release}
				if materialized, matErr := activation.Materialize(ctx); matErr == nil {
					t.Fatalf("unsuitable cached artifact was materialized: sha=%s", materialized.BinarySHA256())
				}
				t.Fatal("expected live probe platform/ABI mismatch to be rejected at ResolveRelease")
			}
			if !strings.Contains(err.Error(), "不兼容") && !strings.Contains(err.Error(), "不匹配") {
				t.Fatalf("expected mismatch error, got %v", err)
			}
		})
	}

	t.Run("matching amd64 musl cache still materializes", func(t *testing.T) {
		prepared, err := (offlineKernelPreparer{h: h, id: muslSHA}).PrepareKernelReconciliation(ctx, node.ID)
		if err != nil {
			t.Fatal(err)
		}
		release, err := prepared.ResolveRelease(ctx, probe, "0.2.0")
		if err != nil {
			t.Fatal(err)
		}
		preparedRelease := release.(preparedHandlerKernelRelease).release
		if preparedRelease.PlatformABI != "musl" || preparedRelease.PlatformArch != "x86_64" {
			t.Fatalf("unexpected resolved platform: os=%s arch=%s abi=%s", preparedRelease.PlatformOS, preparedRelease.PlatformArch, preparedRelease.PlatformABI)
		}
		activation := preparedHandlerKernelActivation{h: h, release: preparedRelease}
		materialized, err := activation.Materialize(ctx)
		if err != nil || materialized.BinarySHA256() != muslSHA {
			t.Fatalf("matching cached artifact should materialize: %v", err)
		}
	})

	// Reverse-maintenance path shares the same loader and must enforce ABI too.
	if _, err := h.loadLocalKernelBinary(ctx, gnuSHA, "0.2.0", "linux", "x86_64", "musl"); err == nil {
		t.Fatal("expected ABI mismatch to be rejected by local kernel loader")
	}
	if _, err := h.loadLocalKernelBinary(ctx, armSHA, "0.2.0", "linux", "x86_64", "musl"); err == nil {
		t.Fatal("expected architecture mismatch to be rejected by local kernel loader")
	}
}

func TestIssue85ReleaseProxyPasswordInheritsOnlyForSameIdentity(t *testing.T) {
	h, token := newManagedRuleCreateFixture(t)
	doPut := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/kernel/release-proxy", bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.AdminKernelReleaseProxyHandler(rec, req)
		return rec
	}
	first := doPut(`{"mode":"http","scheme":"http","address":"127.0.0.1:7890","username":"panel-ops","password":"secret-one","timeout_seconds":25}`)
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"has_password":true`) {
		t.Fatalf("initial save failed: %d %s", first.Code, first.Body.String())
	}
	// Same identity, password omitted: inherit old password.
	same := doPut(`{"mode":"http","scheme":"http","address":"127.0.0.1:7890","username":"panel-ops","timeout_seconds":30}`)
	if same.Code != http.StatusOK || !strings.Contains(same.Body.String(), `"has_password":true`) {
		t.Fatalf("same identity should keep password: %d %s", same.Code, same.Body.String())
	}
	loaded, err := h.loadKernelReleaseProxyConfig(context.Background())
	if err != nil || loaded.Password != "secret-one" {
		t.Fatalf("expected inherited password, got %+v err=%v", loaded, err)
	}
	// Address changed, password omitted: must clear instead of leaking old password to new host.
	moved := doPut(`{"mode":"http","scheme":"http","address":"127.0.0.1:7891","username":"panel-ops","timeout_seconds":30}`)
	if moved.Code != http.StatusOK || !strings.Contains(moved.Body.String(), `"has_password":false`) {
		t.Fatalf("moved proxy must not inherit password: %d %s", moved.Code, moved.Body.String())
	}
	loaded, err = h.loadKernelReleaseProxyConfig(context.Background())
	if err != nil || loaded.Password != "" {
		t.Fatalf("expected cleared password after address change, got %+v err=%v", loaded, err)
	}
	// Protocol / username changes also break identity.
	withPwd := doPut(`{"mode":"http","scheme":"http","address":"127.0.0.1:7891","username":"panel-ops","password":"secret-two","timeout_seconds":30}`)
	if withPwd.Code != http.StatusOK || !strings.Contains(withPwd.Body.String(), `"has_password":true`) {
		t.Fatalf("saving new password failed: %d %s", withPwd.Code, withPwd.Body.String())
	}
	userChanged := doPut(`{"mode":"http","scheme":"http","address":"127.0.0.1:7891","username":"other-user","timeout_seconds":30}`)
	if userChanged.Code != http.StatusOK || !strings.Contains(userChanged.Body.String(), `"has_password":false`) {
		t.Fatalf("username change must not inherit password: %d %s", userChanged.Code, userChanged.Body.String())
	}
	// Helper used by the test endpoint follows the same identity rule.
	existing := zeroadapter.ReleaseProxyConfig{Mode: "socks5", Scheme: "socks5h", Address: "127.0.0.1:1080", Username: "u", Password: "p"}
	sameIdentity := applyReleaseProxyPasswordInheritance(existing, zeroadapter.ReleaseProxyConfig{Mode: "socks5", Scheme: "socks5h", Address: "127.0.0.1:1080", Username: "u"}, false, false)
	if sameIdentity.Password != "p" {
		t.Fatalf("same identity test candidate should inherit password, got %q", sameIdentity.Password)
	}
	changedIdentity := applyReleaseProxyPasswordInheritance(existing, zeroadapter.ReleaseProxyConfig{Mode: "socks5", Scheme: "socks5h", Address: "127.0.0.1:1081", Username: "u"}, false, false)
	if changedIdentity.Password != "" {
		t.Fatalf("changed identity test candidate must not inherit password, got %q", changedIdentity.Password)
	}
}

func TestIssue84WebhookUsesEventReceiptsNotControlHeartbeats(t *testing.T) {
	h, _, node := setupIssue83RouteFixture(t)
	ctx := t.Context()
	now := time.Now().UTC()
	node.ConnectorLastSeenAt = &now
	read := func() *managementConnectionChannel {
		_, view := h.buildNodePolicyAndManagementView(ctx, 1, node, zeroadapter.NodeZeroConfig{}, false)
		return managementChannelByKey(view, "event_webhook")
	}
	if ch := read(); ch == nil || ch.LastSuccessAt != nil || (ch.Online != nil && *ch.Online) {
		t.Fatalf("heartbeat mistaken for event delivery: %+v", ch)
	}
	event := zeroEventEnvelope{EventType: "engine.started", EventID: "start", Sequence: 1, CoreInstanceID: "node-core"}
	if err := h.observeFairUseEventCoverage(node.ID, event, now); err != nil {
		t.Fatal(err)
	}
	if ch := read(); ch == nil || ch.LastSuccessAt == nil || !ch.LastSuccessAt.Equal(now) || ch.Online == nil || !*ch.Online {
		t.Fatalf("accepted event not displayed: %+v", ch)
	}
}
