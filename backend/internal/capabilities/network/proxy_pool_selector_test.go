package network

import (
	"slices"
	"testing"
)

func TestNormalizeProxyPoolSelectorJSON(t *testing.T) {
	if sel, raw, err := NormalizeProxyPoolSelectorJSON(""); err != nil || sel != nil || raw != "" {
		t.Fatalf("empty selector = (%v, %q, %v), want nil", sel, raw, err)
	}
	if sel, raw, err := NormalizeProxyPoolSelectorJSON(`{"mode":"default"}`); err != nil || sel != nil || raw != "" {
		t.Fatalf("default selector = (%v, %q, %v), want nil", sel, raw, err)
	}

	sel, raw, err := NormalizeProxyPoolSelectorJSON(`{"mode":"target","target":" hk-01 "}`)
	if err != nil {
		t.Fatalf("target selector error: %v", err)
	}
	if sel == nil || sel.Mode != ProxyPoolSelectorModeTarget || sel.Target != "hk-01" || raw == "" {
		t.Fatalf("unexpected target selector: %+v raw=%q", sel, raw)
	}

	sel, _, err = NormalizeProxyPoolSelectorJSON(`{"mode":"filter","include_patterns":["HK","jp"],"exclude_patterns":["倍"],"protocols":["Shadowsocks","VLESS"],"group_type":"urltest","probe_url":"http://example.com/204"}`)
	if err != nil {
		t.Fatalf("filter selector error: %v", err)
	}
	if sel.GroupType != ProxyPoolGroupTypeURLTest {
		t.Fatalf("group_type = %q, want %q", sel.GroupType, ProxyPoolGroupTypeURLTest)
	}
	if !slices.Equal(sel.Protocols, []string{"shadowsocks", "vless"}) {
		t.Fatalf("protocols = %v, want sorted lowercase", sel.Protocols)
	}
	if sel.IntervalSeconds != ProxyPoolDefaultIntervalSeconds || sel.ToleranceMS != ProxyPoolDefaultToleranceMS {
		t.Fatalf("defaults not applied: interval=%d tolerance=%d", sel.IntervalSeconds, sel.ToleranceMS)
	}

	sel, _, err = NormalizeProxyPoolSelectorJSON(`{"mode":"filter","protocols":["trojan"],"group_type":"select"}`)
	if err != nil {
		t.Fatalf("select alias error: %v", err)
	}
	if sel.GroupType != ProxyPoolGroupTypeSelect || sel.IntervalSeconds != 0 || sel.ToleranceMS != 0 {
		t.Fatalf("unexpected selector group: %+v", sel)
	}

	for _, invalid := range []string{
		`{"mode":"target"}`,
		`{"mode":"filter"}`,
		`{"mode":"filter","include_patterns":["[invalid"]}`,
		`{"mode":"filter","include_patterns":["hk"],"probe_url":"https://example.com/204"}`,
		`{"mode":"filter","include_patterns":["hk"],"group_type":"relay"}`,
		`{"mode":"unknown"}`,
	} {
		if _, _, err := NormalizeProxyPoolSelectorJSON(invalid); err == nil {
			t.Fatalf("expected validation error for %s", invalid)
		}
	}
}

func TestMatchProxyPoolFilter(t *testing.T) {
	nodes := []ProxyPoolMemberNode{
		{Tag: "HK-IPLC-01", Protocol: "shadowsocks", SupportsUDP: true},
		{Tag: "HK-HTTP-02", Protocol: "http", SupportsUDP: false},
		{Tag: "HK-Expired", Protocol: "shadowsocks", SupportsUDP: true},
		{Tag: "JP-Vision-01", Protocol: "vless", SupportsUDP: false},
		{Tag: "JP-Trojan-02", Protocol: "trojan", SupportsUDP: true},
	}

	matched, err := MatchProxyPoolFilter(nodes, ProxyPoolSelector{
		Mode:            ProxyPoolSelectorModeFilter,
		IncludePatterns: []string{"hk", "jp"},
		ExcludePatterns: []string{"expired"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"HK-IPLC-01", "HK-HTTP-02", "JP-Vision-01", "JP-Trojan-02"}; !slices.Equal(matched, want) {
		t.Fatalf("matched (L7) = %v, want %v", matched, want)
	}

	matchedUDP, err := MatchProxyPoolFilter(nodes, ProxyPoolSelector{
		Mode:            ProxyPoolSelectorModeFilter,
		IncludePatterns: []string{"hk", "jp"},
		ExcludePatterns: []string{"expired"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"HK-IPLC-01", "JP-Trojan-02"}; !slices.Equal(matchedUDP, want) {
		t.Fatalf("matched (UDP) = %v, want %v", matchedUDP, want)
	}

	matchedProto, err := MatchProxyPoolFilter(nodes, ProxyPoolSelector{
		Mode:      ProxyPoolSelectorModeFilter,
		Protocols: []string{"trojan"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"JP-Trojan-02"}; !slices.Equal(matchedProto, want) {
		t.Fatalf("matched (proto) = %v, want %v", matchedProto, want)
	}
}
