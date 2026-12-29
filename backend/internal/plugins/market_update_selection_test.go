package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestMarketplaceFallbackRespectsInstalledVersionAndNotice(t *testing.T) {
	m, db, _ := testManager(t, nil)
	m.host = "0.0.2"
	m.fetch = func(_ context.Context, target string, _ int64) ([]byte, error) {
		if target == DefaultRegistryURL || target == mirrorRegistryURL {
			return nil, context.DeadlineExceeded
		}
		for _, channel := range []string{"stable", "rc", "dev"} {
			if target == DefaultMarketplaceAPIURL+"/zboard/"+channel+".json" {
				return snapshotFixture(t, channel), nil
			}
		}
		return nil, errors.New("unexpected URL")
	}
	const id = "zboard.oauth"
	const latest = "0.0.2-dev.202609140217"
	if err := db.Create(&model.PluginInstallation{ID: id, VersionID: "v1", State: "enabled"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.PluginVersion{ID: "v1", PluginID: id, Version: latest, Manifest: "{}"}).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ installed, request, want string }{
		{latest, "", latest},
		{"0.0.2-dev.202609111158", "", latest},
		{"0.0.3-dev.1", "", ""},
		{"0.0.2", "", ""},
		{"0.0.3-dev.1", "0.0.1", "0.0.1"},
	} {
		if err := db.Model(&model.PluginVersion{}).Where("id = ?", "v1").Update("version", tc.installed).Error; err != nil {
			t.Fatal(err)
		}
		d, err := m.MarketDetail(t.Context(), id, tc.request)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if d.Release != nil {
			got = d.Release.Version
		}
		if got != tc.want || !strings.Contains(d.Notice, "快照") || (tc.request != "" && !strings.Contains(d.Notice, "低于")) {
			t.Errorf("installed %q, selected %q, want %q, notice=%q", tc.installed, got, tc.want, d.Notice)
		}
	}
}

func TestPublisherSelectionIgnoresUnrelatedChannels(t *testing.T) {
	f := newPublicMarketFixture(t)
	doc, _ := json.Marshal(unifiedManifestFixture(t, f))
	catalog := strings.Replace(string(f.registry()), "\"id\":\"example.welcome\"", "\"product_id\":\"welcome.product\",\"id\":\"example.welcome\"", 1)
	var unrelated atomic.Int32
	f.manager.fetch = func(ctx context.Context, url string, limit int64) ([]byte, error) {
		switch {
		case url == DefaultRegistryURL:
			return []byte(catalog), nil
		case strings.HasSuffix(url, releasePageQuery):
			return f.fetch(ctx, strings.TrimSuffix(url, releasePageQuery), limit)
		case strings.HasSuffix(url, "/v1.0.0/marketplace-entry.json"):
			return doc, nil
		case strings.HasSuffix(url, "/marketplace-entry.json"):
			unrelated.Add(1)
			return nil, context.DeadlineExceeded
		default:
			return f.fetch(ctx, url, limit)
		}
	}
	const id = "example.welcome"
	if _, err := f.manager.PreviewMarket(t.Context(), id, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if unrelated.Load() != 0 {
		t.Errorf("preview waited for %d unrelated releases", unrelated.Load())
	}
	if _, err := f.manager.MarketDetail(t.Context(), id, "9.0.0"); err == nil {
		t.Fatal("accepted missing version")
	}
	if unrelated.Load() != 0 {
		t.Error("unknown version fetched other manifests")
	}
	d, err := f.manager.MarketDetail(t.Context(), id, "")
	if err != nil || d.Release == nil || d.Release.Version != "1.0.0" || d.Notice == "" {
		t.Fatalf("partial listing: %+v %v", d, err)
	}
}

func TestUpdateSelectionHonorsChannelAndPlatform(t *testing.T) {
	release := func(v, channel, platform string) MarketRelease {
		return MarketRelease{Version: v, Channel: channel, Artifacts: []MarketArtifact{{Platform: platform, Size: 20}}}
	}
	d := MarketDetail{
		Platform: "linux-amd64",
		Releases: []MarketRelease{
			release("5.0.0", "stable", "windows-arm64"),
			release("4.0.0-dev.2", "dev", "linux-amd64"),
			release("3.0.0-rc.1", "rc", "linux-amd64"),
			release("2.0.0", "stable", "linux-amd64"),
		},
	}
	for _, tc := range []struct{ installed, expected string }{
		{"", "2.0.0"}, {"1.0.0", "2.0.0"}, {"2.0.0", "2.0.0"}, {"2.1.0", ""},
		{"1.0.0-rc.1", "3.0.0-rc.1"}, {"4.0.0-dev.1", "4.0.0-dev.2"}, {"unknown", ""},
	} {
		if tc.installed != "" {
			d.Installed = &MarketInstalled{Version: tc.installed, State: "enabled"}
		}
		selected, err := d.selectUpdate("")
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if selected.Release != nil {
			got = selected.Release.Version
		}
		if got != tc.expected {
			t.Errorf("installed %s, got %s, expected %s", tc.installed, got, tc.expected)
		}
	}
}
