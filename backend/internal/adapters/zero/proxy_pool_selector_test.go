package zero

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

type plainTestCipher struct{}

func (plainTestCipher) Encrypt(plain string) (string, error)   { return plain, nil }
func (plainTestCipher) Decrypt(cipher string) (string, error)  { return cipher, nil }

func TestInspectProxyPoolMembers(t *testing.T) {
	raw := `{
		"outbounds": [
			{"tag": "hk-ss", "protocol": {"type": "shadowsocks", "server": "198.51.100.1", "port": 443, "cipher": "aes-128-gcm", "password": "secret"}},
			{"tag": "hk-http", "protocol": {"type": "http", "server": "198.51.100.2", "port": 8080}},
			{"tag": "jp-vision", "protocol": {"type": "vless", "server": "198.51.100.3", "port": 443, "id": "uuid", "flow": "xtls-rprx-vision"}}
		],
		"outbound_groups": [
			{"tag": "auto", "type": "url_test", "outbounds": ["hk-ss", "jp-vision"]}
		],
		"target": "auto"
	}`
	catalog, err := InspectProxyPoolMembers(7, "HK Pool", raw)
	if err != nil {
		t.Fatalf("InspectProxyPoolMembers: %v", err)
	}
	if catalog.PoolID != 7 || catalog.PoolName != "HK Pool" || catalog.DefaultTarget != "auto" {
		t.Fatalf("unexpected catalog metadata: %+v", catalog)
	}
	if len(catalog.Outbounds) != 3 {
		t.Fatalf("outbounds len = %d, want 3", len(catalog.Outbounds))
	}
	if !catalog.Outbounds[0].SupportsUDP || catalog.Outbounds[1].SupportsUDP || catalog.Outbounds[2].SupportsUDP {
		t.Fatalf("unexpected UDP flags: %+v", catalog.Outbounds)
	}
	if len(catalog.Groups) != 1 || catalog.Groups[0].Tag != "auto" || catalog.Groups[0].MemberCount != 2 {
		t.Fatalf("unexpected groups: %+v", catalog.Groups)
	}
}

func TestRuntimeConfigurationRendererUniversalEgressPoolAndSelectors(t *testing.T) {
	poolID := uint(42)
	poolConfig := `{
		"outbounds": [
			{"tag": "hk-01", "protocol": {"type": "shadowsocks", "server": "198.51.100.1", "port": 443, "cipher": "aes-128-gcm", "password": "s1"}},
			{"tag": "hk-02", "protocol": {"type": "trojan", "server": "198.51.100.2", "port": 443, "password": "s2"}},
			{"tag": "us-http", "protocol": {"type": "http", "server": "198.51.100.3", "port": 8080}}
		],
		"outbound_groups": [
			{"tag": "auto", "type": "url_test", "outbounds": ["hk-01", "hk-02"]}
		],
		"target": "auto"
	}`
	pool := &network.RuntimeConfigurationProxyPool{ID: poolID, Config: poolConfig}
	renderer := RuntimeConfigurationRenderer{Cipher: plainTestCipher{}}
	payload, _, err := renderer.Render(RuntimeConfigurationRenderRequest{
		NodeID: 1,
		APIKey: "test-api-key",
		Now:    time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		Snapshot: network.RuntimeConfigurationSnapshot{
			SiteURL: "https://panel.example.com",
			Endpoints: []network.RuntimeConfigurationEndpoint{
				{
					ID:                 10,
					NodeID:             1,
					Protocol:           "vless",
					Address:            "edge.example.com",
					ListenAddress:      "0.0.0.0",
					Port:               8443,
					PublicPort:         8443,
					ServerConfig:       `{"type":"vless","users":[]}`,
					EgressProxyPoolID:  &poolID,
					EgressPoolSelector: `{"mode":"filter","include_patterns":["hk"],"group_type":"url_test"}`,
					EgressProxyPool:    pool,
				},
			},
			NetworkEntries: []network.RuntimeConfigurationNetworkEntry{
				{
					ID:                20,
					NodeID:            1,
					EndpointID:        99,
					Network:           "tcp_udp",
					Address:           "entry.example.com",
					ListenAddress:     "0.0.0.0",
					Port:              10443,
					PublicPort:        10443,
					ProxyPoolID:       &poolID,
					ProxyPoolSelector: `{"mode":"target","target":"hk-02"}`,
					ProxyPool:         pool,
					Landing: network.RuntimeConfigurationLanding{
						EndpointExists: true,
						NodeExists:     true,
						Protocol:       "vless",
						Address:        "landing.example.com",
						Port:           443,
						PublicPort:     443,
						Active:         true,
						NodeEnabled:    true,
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	var doc struct {
		Outbounds []map[string]interface{} `json:"outbounds"`
		Groups    []map[string]interface{} `json:"outbound_groups"`
		Route     struct {
			Rules []map[string]interface{} `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(payload, &doc); err != nil {
		t.Fatalf("unmarshal rendered config: %v", err)
	}
	// Shared pool outbounds must be deduplicated once across L7 endpoint + L4 entry.
	if len(doc.Outbounds) != 3 {
		t.Fatalf("outbounds count = %d, want 3 (deduplicated)", len(doc.Outbounds))
	}
	// Original pool group "pool-42/auto" + dynamic filter group "pool-42/sel-endpoint-10".
	if len(doc.Groups) != 2 {
		t.Fatalf("outbound_groups count = %d, want 2: %#v", len(doc.Groups), doc.Groups)
	}
	if doc.Groups[1]["tag"] != "pool-42/sel-endpoint-10" || doc.Groups[1]["type"] != "url_test" {
		t.Fatalf("unexpected dynamic filter group: %#v", doc.Groups[1])
	}
	// Route rules: endpoint-10 -> pool-42/sel-endpoint-10, entry-20 -> pool-42/hk-02.
	if len(doc.Route.Rules) != 2 {
		t.Fatalf("route rules count = %d, want 2", len(doc.Route.Rules))
	}
	if action := doc.Route.Rules[0]["action"].(map[string]interface{}); action["outbound"] != "pool-42/sel-endpoint-10" {
		t.Fatalf("endpoint-10 outbound = %v, want pool-42/sel-endpoint-10", action["outbound"])
	}
	if action := doc.Route.Rules[1]["action"].(map[string]interface{}); action["outbound"] != "pool-42/hk-02" {
		t.Fatalf("entry-20 outbound = %v, want pool-42/hk-02", action["outbound"])
	}
}
