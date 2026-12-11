package handler

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/capabilities/entitlements"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestValidateProtocolTransportConfigsVLESSExtendedTransports(t *testing.T) {
	for _, tc := range []struct {
		name      string
		protocol  string
		server    string
		client    string
		wantError bool
	}{
		{
			name:     "vless h2 valid",
			protocol: "vless",
			server:   `{"type":"vless","sniff":true,"h2":{"path":"/h2","host":"cdn.example.test"}}`,
			client:   `{"type":"vless","h2":{"path":"/h2","host":"cdn.example.test"}}`,
		},
		{
			name:     "vless http_upgrade valid",
			protocol: "vless",
			server:   `{"type":"vless","http_upgrade":{"path":"/up","host":"cdn.example.test"}}`,
			client:   `{"type":"vless","http_upgrade":{"path":"/up","host":"cdn.example.test"}}`,
		},
		{
			name:     "vless split_http valid",
			protocol: "vless",
			server:   `{"type":"vless","split_http":{"path":"/xhttp","host":"cdn.example.test","mode":"auto"}}`,
			client:   `{"type":"vless","split_http":{"path":"/xhttp","host":"cdn.example.test","mode":"auto"}}`,
		},
		{
			name:      "vless multiple transports rejected",
			protocol:  "vless",
			server:    `{"type":"vless","ws":{"path":"/ws"},"h2":{"path":"/h2"}}`,
			client:    `{"type":"vless","ws":{"path":"/ws"}}`,
			wantError: true,
		},
		{
			name:      "vmess h2 rejected",
			protocol:  "vmess",
			server:    `{"type":"vmess","h2":{"path":"/h2"}}`,
			client:    `{"type":"vmess","h2":{"path":"/h2"}}`,
			wantError: true,
		},
		{
			name:      "vless split_http mismatch rejected",
			protocol:  "vless",
			server:    `{"type":"vless","split_http":{"path":"/x1","mode":"packet-up"}}`,
			client:    `{"type":"vless","split_http":{"path":"/x1","mode":"stream-up"}}`,
			wantError: true,
		},
		{
			name:      "invalid sniff non-bool rejected",
			protocol:  "anytls",
			server:    `{"type":"anytls","sniff":"yes"}`,
			client:    `{"type":"anytls"}`,
			wantError: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateNodeProtocolConfigs(tc.protocol, tc.server, tc.client)
			if tc.wantError && err == nil {
				t.Fatalf("expected validation error")
			}
			if !tc.wantError && err != nil {
				t.Fatalf("unexpected validation error: %v", err)
			}
		})
	}
}

func TestSubscriptionExportAnyTLSTUICAndExtendedTransports(t *testing.T) {
	anytlsEndpoint := subscriptionTemplateEndpoint{
		ID: 1, Name: "HK AnyTLS", Protocol: "anytls", Address: "any.example.test", Port: 443, PublicPort: 443,
		Config: map[string]interface{}{
			"password": "secret-password",
			"tls": map[string]interface{}{
				"server_name":        "any.example.test",
				"insecure":           false,
				"client_fingerprint": "chrome",
			},
		},
	}
	tuicEndpoint := subscriptionTemplateEndpoint{
		ID: 2, Name: "JP TUIC", Protocol: "tuic", Address: "tuic.example.test", Port: 8443, PublicPort: 8443,
		Config: map[string]interface{}{
			"uuid":               "11111111-2222-4333-8444-555555555555",
			"password":           "tuic-pass",
			"congestion_control": "bbr",
			"udp_relay_mode":     "native",
			"zero_rtt_handshake": true,
			"server_name":        "tuic.example.test",
			"alpn":               []interface{}{"h3"},
		},
	}
	vlessH2Endpoint := subscriptionTemplateEndpoint{
		ID: 3, Name: "US VLESS H2", Protocol: "vless", Address: "vless.example.test", Port: 443, PublicPort: 443,
		Config: map[string]interface{}{
			"id":  "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee",
			"tls": map[string]interface{}{"server_name": "vless.example.test"},
			"h2":  map[string]interface{}{"path": "/h2", "host": "cdn.example.test"},
		},
	}

	// Zero outbound protocol export
	zAny, err := zeroOutboundProtocol(anytlsEndpoint)
	if err != nil || zAny["type"] != "anytls" || zAny["password"] != "secret-password" {
		t.Fatalf("zero anytls outbound mismatch: %#v %v", zAny, err)
	}
	zTuic, err := zeroOutboundProtocol(tuicEndpoint)
	if err != nil || zTuic["type"] != "tuic" || zTuic["uuid"] != "11111111-2222-4333-8444-555555555555" || zTuic["password"] != "tuic-pass" {
		t.Fatalf("zero tuic outbound mismatch: %#v %v", zTuic, err)
	}

	// Clash export
	cAny, err := clashProxy(anytlsEndpoint)
	if err != nil || cAny["type"] != "anytls" || cAny["sni"] != "any.example.test" {
		t.Fatalf("clash anytls mismatch: %#v %v", cAny, err)
	}
	cTuic, err := clashProxy(tuicEndpoint)
	if err != nil || cTuic["type"] != "tuic" || cTuic["congestion-controller"] != "bbr" || cTuic["reduce-rtt"] != true {
		t.Fatalf("clash tuic mismatch: %#v %v", cTuic, err)
	}
	cVless, err := clashProxy(vlessH2Endpoint)
	if err != nil || cVless["network"] != "h2" {
		t.Fatalf("clash vless h2 mismatch: %#v %v", cVless, err)
	}

	// Sing-box export
	sAny, err := singBoxOutbound(anytlsEndpoint)
	if err != nil || sAny["type"] != "anytls" || sAny["tls"].(map[string]interface{})["server_name"] != "any.example.test" {
		t.Fatalf("sing-box anytls mismatch: %#v %v", sAny, err)
	}
	sTuic, err := singBoxOutbound(tuicEndpoint)
	if err != nil || sTuic["type"] != "tuic" || sTuic["congestion_control"] != "bbr" || sTuic["zero_rtt_handshake"] != true {
		t.Fatalf("sing-box tuic mismatch: %#v %v", sTuic, err)
	}
	sVless, err := singBoxOutbound(vlessH2Endpoint)
	if err != nil || sVless["transport"].(map[string]interface{})["type"] != "http" {
		t.Fatalf("sing-box vless h2 mismatch: %#v %v", sVless, err)
	}

	// Share links
	linkAny, ok, err := standardSubscriptionShareLink(anytlsEndpoint)
	if err != nil || !ok || !strings.HasPrefix(linkAny, "anytls://secret-password@any.example.test:443") {
		t.Fatalf("anytls share link mismatch: %q %v %v", linkAny, ok, err)
	}
	linkTuic, ok, err := standardSubscriptionShareLink(tuicEndpoint)
	if err != nil || !ok || !strings.HasPrefix(linkTuic, "tuic://11111111-2222-4333-8444-555555555555:tuic-pass@tuic.example.test:8443") {
		t.Fatalf("tuic share link mismatch: %q %v %v", linkTuic, ok, err)
	}
	linkVless, ok, err := standardSubscriptionShareLink(vlessH2Endpoint)
	if err != nil || !ok || !strings.Contains(linkVless, "type=http") {
		t.Fatalf("vless h2 share link mismatch: %q %v %v", linkVless, ok, err)
	}
}

func TestTUICCredentialClientConfigDerivesUUIDAndPassword(t *testing.T) {
	cipher := newTestCredentialCipher(t)
	seed, err := entitlements.NewCredentialMaterial()
	if err != nil {
		t.Fatal(err)
	}
	encSeed, err := cipher.Encrypt(seed)
	if err != nil {
		t.Fatal(err)
	}
	h := &handlers{credentialCipher: cipher}
	raw, err := h.credentialClientConfig(model.ProtocolEndpoint{
		Protocol:     "tuic",
		Address:      "tuic.example.test",
		Port:         8443,
		PublicPort:   8443,
		ClientConfig: `{"type":"tuic","congestion_control":"bbr"}`,
	}, model.ProtocolCredential{
		Secret:          encSeed,
		MaterialVersion: 1,
		PublicPort:      8443,
	})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	wantUUID, _ := entitlements.RenderCredentialMaterial(seed, "tuic", "")
	wantPass, _ := entitlements.RenderCredentialMaterial(seed, "tuic-password", "")
	if got["uuid"] != wantUUID || got["password"] != wantPass {
		t.Fatalf("unexpected tuic client credentials: got=%#v want uuid=%s pass=%s", got, wantUUID, wantPass)
	}
}

func TestProxyPoolImportAnyTLSTUICAndHTTP(t *testing.T) {
	// Direct egress parse for http/https/anytls/tuic
	resHTTP, err := parseProtocolEndpointEgress("http://alice:bob@proxy.example.test:8080")
	if err != nil || resHTTP.Protocol != "http" || resHTTP.Config["username"] != "alice" {
		t.Fatalf("http egress parse failed: %#v %v", resHTTP, err)
	}
	resAnyTLS, err := parseProtocolEndpointEgress("anytls://my-pass@any.example.test:443?sni=any.example.test#any")
	if err != nil || resAnyTLS.Protocol != "anytls" || resAnyTLS.Config["password"] != "my-pass" {
		t.Fatalf("anytls egress parse failed: %#v %v", resAnyTLS, err)
	}
	resTUIC, err := parseProtocolEndpointEgress("tuic://11111111-2222-4333-8444-555555555555:tuic-pass@tuic.example.test:8443?congestion_control=bbr&sni=tuic.example.test#tuic")
	if err != nil || resTUIC.Protocol != "tuic" || resTUIC.Config["uuid"] != "11111111-2222-4333-8444-555555555555" {
		t.Fatalf("tuic egress parse failed: %#v %v", resTUIC, err)
	}

	// Clash YAML import with anytls + tuic + http
	clashYAML := `
proxies:
  - name: "node-anytls"
    type: anytls
    server: any.example.test
    port: 443
    password: "p1"
    sni: any.example.test
  - name: "node-tuic"
    type: tuic
    server: tuic.example.test
    port: 8443
    uuid: "11111111-2222-4333-8444-555555555555"
    password: "p2"
    congestion-controller: bbr
    sni: tuic.example.test
  - name: "node-http"
    type: http
    server: http.example.test
    port: 8080
    username: u1
    password: p3
`
	path, count, err := proxyPoolPathFromClash([]byte(clashYAML))
	if err != nil || count != 3 || len(path.Outbounds) != 5 {
		t.Fatalf("clash import failed: count=%d len=%d err=%v", count, len(path.Outbounds), err)
	}
}

func TestNodeDiagnosticsAnyTLSAndTUIC(t *testing.T) {
	endpoints := []model.ProtocolEndpoint{
		{ID: 1, Name: "AnyTLS", Protocol: "anytls", Port: 443},
		{ID: 2, Name: "TUIC", Protocol: "tuic", Port: 8443},
	}
	active := []zero.ControlListenerSnapshot{
		{Tag: "endpoint-1", Protocol: "anytls", ListenPort: 443},
		{Tag: "endpoint-2", Protocol: "tuic", ListenPort: 8443},
	}
	snap := nodeDiagnosticSnapshot{
		Protocols: []nodeDiagnosticProtocolResult{
			{Name: "AnyTLS", Protocol: "anytls"},
			{Name: "TUIC", Protocol: "tuic"},
		},
	}
	evaluateNodeDiagnosticFromControlListeners(&snap, endpoints, active)
	if snap.Status != nodeDiagnosticHealthy {
		t.Fatalf("expected healthy diagnostics for anytls + tuic, got %#v", snap)
	}
	if got := nodeDiagnosticEndpointNetworks("tuic"); len(got) != 1 || got[0] != "udp" {
		t.Fatalf("expected udp-only for tuic, got %v", got)
	}
	if got := nodeDiagnosticEndpointNetworks("anytls"); len(got) != 1 || got[0] != "tcp" {
		t.Fatalf("expected tcp for anytls, got %v", got)
	}
}
