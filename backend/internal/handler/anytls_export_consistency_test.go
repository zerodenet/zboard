package handler

import (
	"net/url"
	"testing"
)

func TestAnyTLSExportUsesOneTLSConfiguration(t *testing.T) {
	for _, tt := range []struct {
		name     string
		config   map[string]any
		sni      string
		insecure bool
	}{
		{"legacy", map[string]any{"sni": "old.example", "insecure": true}, "old.example", true},
		{"legacy server name", map[string]any{"server_name": "legacy.example", "insecure": false}, "legacy.example", false},
		{"nested", map[string]any{"tls": map[string]any{"server_name": "new.example", "insecure": true}}, "new.example", true},
		{"partial", map[string]any{"sni": "old.example", "insecure": true, "tls": map[string]any{"insecure": false}}, "old.example", false},
		{"conflict", map[string]any{"sni": "old.example", "server_name": "older.example", "insecure": true, "tls": map[string]any{"server_name": "new.example", "insecure": false}}, "new.example", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := tt.config
			c["password"] = "test"
			ep := subscriptionTemplateEndpoint{Name: "demo", Protocol: "anytls", Address: "edge.example", Port: 443, Config: c}
			z, e := zeroOutboundProtocol(ep)
			cl, e2 := clashProxy(ep)
			sb, e3 := singBoxOutbound(ep)
			link, ok, e4 := standardSubscriptionShareLink(ep)
			u, e5 := url.Parse(link)
			if !ok || e != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil {
				t.Fatalf("export: %v %v %v %v %v", e, e2, e3, e4, e5)
			}
			for name, tls := range map[string]map[string]any{"zero": configMap(z, "tls"), "sing-box": configMap(sb, "tls")} {
				if tls["server_name"] != tt.sni || tls["insecure"] != tt.insecure {
					t.Errorf("%s tls=%v", name, tls)
				}
			}
			if cl["servername"] != tt.sni || cl["sni"] != tt.sni || cl["skip-cert-verify"] != tt.insecure {
				t.Errorf("clash sni=%v, verify bypass=%v", cl["sni"], cl["skip-cert-verify"])
			}
			if u.Query().Get("sni") != tt.sni || (u.Query().Get("insecure") == "1") != tt.insecure {
				t.Errorf("share link query=%v", u.Query())
			}
			if tt.name == "partial" && configMap(c, "tls")["server_name"] != nil {
				t.Fatal("export mutated stored config")
			}
		})
	}
}
