package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestDirectoryResolvesPublisherWithoutSnapshotAndRechecksOnConfirm(t *testing.T) {
	f := newPublicMarketFixture(t)
	unavailable, withdrawn := false, false
	doc := unifiedManifestFixture(t, f)
	raw, _ := json.Marshal(doc)
	catalog := strings.Replace(string(f.registry()), `"id":"example.welcome"`, `"product_id":"welcome.product","id":"example.welcome"`, 1)
	catalog = strings.Replace(catalog, `"zboard.ui.page.v1","zboard.config.v1"`, `"zboard.ui.page.v1"`, 1)
	f.manager.fetch = func(ctx context.Context, url string, limit int64) ([]byte, error) {
		if _, err := newMarketRequest(ctx, url); err != nil {
			t.Fatalf("market request denied: %v", err)
		}
		switch {
		case url == DefaultRegistryURL:
			if withdrawn {
				return []byte(`{"schema_version":2,"host":"zboard","plugins":[]}`), nil
			}
			return []byte(catalog), nil
		case strings.HasSuffix(url, "/releases?per_page=100"):
			if unavailable {
				return nil, errors.New("unavailable")
			}
			return f.fetch(ctx, strings.Split(url, "?")[0], limit)
		case strings.Contains(url, "/plugins/api/"):
			t.Fatal("unexpected snapshot", url)
		case strings.HasSuffix(url, "/marketplace-entry.json"):
			if strings.Contains(url, "/v1.0.0/") {
				return raw, nil
			}
			return []byte("{}"), nil
		}
		return f.fetch(ctx, url, limit)
	}
	ctx := context.Background()
	const id = "example.welcome"
	d, err := f.manager.MarketDetail(ctx, id, "")
	if err != nil || d.Release == nil || d.Release.Version != "1.0.0" || len(d.Releases) != 1 || len(d.Entry.Capabilities) != 1 {
		t.Fatal(d, err)
	}
	if _, err = f.manager.MarketDetail(ctx, id, "1.2.0-dev.4"); err == nil {
		t.Fatal("invalid target selected")
	}
	preview, err := f.manager.PreviewMarket(ctx, id, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	unavailable = true
	if d, err = f.manager.MarketDetail(ctx, id, ""); err != nil || d.Release != nil || d.Notice == "" {
		t.Fatal("stale publisher list", d, err)
	}
	unavailable = false
	withdrawn = true
	if _, err = f.manager.InstallMarketConfirmed(ctx, id, "1.0.0", preview.Digest, "", "admin"); err == nil {
		t.Fatal("withdrawal ignored")
	}
}

func TestPublisherCompatibilityFiltersBeforePackageDownload(t *testing.T) {
	f := newPublicMarketFixture(t)
	market, err := parseRegistry(f.registry())
	if err != nil {
		t.Fatal(err)
	}
	entry := market.Entries[0]
	entry.ProductID = "welcome.product"
	for key, value := range map[string]any{"api_version": 2, "ui_bridge": 2, "capabilities": []string{"zboard.unsupported.v9"}, "host_version": map[string]string{"min": "9.0.0"}} {
		doc := unifiedManifestFixture(t, f)
		target := doc["release"].(map[string]any)["targets"].([]any)[1].(map[string]any)
		target[key] = value
		raw, _ := json.Marshal(doc)
		if _, err := parseUnifiedPublisherRelease(raw, entry, "1.0.0", "0.0.3-dev.1"); err == nil {
			t.Fatal(key)
		}
	}
}

func TestLegacyPackageReleaseWithDirectoryIdentity(t *testing.T) {
	f := newPublicMarketFixture(t)
	market, err := parseRegistry(f.registry())
	if err != nil {
		t.Fatal(err)
	}
	entry := market.Entries[0]
	entry.ProductID = "example.product"
	doc := map[string]any{}
	if err = json.Unmarshal(f.releaseDocument("1.0.0"), &doc); err != nil {
		t.Fatal(err)
	}
	release := doc["releases"].([]any)[0].(map[string]any)
	release["requires"] = map[string]any{"zboard": ">=0.0.3 <0.1.0", "plugin_protocol": 1, "ui_bridge": 1}
	raw, _ := json.Marshal(doc)
	if _, err = parsePublisherRelease(raw, entry, "1.0.0", "0.0.3-dev.1"); err != nil {
		t.Fatal(err)
	}
	if _, err = parsePublisherRelease(raw, entry, "1.0.0", "0.0.2"); err == nil {
		t.Fatal("older host selected incompatible legacy release")
	}
}

func TestMarketRequestLimitsQueryToPublisherReleaseList(t *testing.T) {
	ctx := context.Background()
	const base = "https://api.github.com/repos/example/demo/releases"
	const endpoint = base + "?per_page=100"
	req, err := newMarketRequest(ctx, endpoint)
	if err != nil || req.URL.String() != endpoint {
		t.Fatalf("publisher pagination request: %v, %v", req, err)
	}
	if _, err := safeRemoteURL(endpoint); err == nil {
		t.Fatal("external directory URLs must remain query-free")
	}
	for _, raw := range []string{
		base + "?per_page=1", endpoint + "&extra=1", endpoint + "#fragment",
		base + "/download/v1.0.0/plugin.zip?per_page=100",
		"https://api.github.com/repos/example/../releases?per_page=100",
		"https://example.org/repos/example/demo/releases?per_page=100",
		"https://api.github.com@localhost/repos/example/demo/releases?per_page=100",
	} {
		if _, err := newMarketRequest(ctx, raw); err == nil {
			t.Errorf("accepted unexpected request %q", raw)
		}
	}
}
