package zero

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/entitlements"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

func TestRenderAnyTLSAndTUICInboundsWithManagedCertAndDualCredentials(t *testing.T) {
	now := time.Date(2026, time.December, 11, 1, 0, 0, 0, time.UTC)
	notAfter := now.Add(24 * time.Hour)
	seed, err := entitlements.NewCredentialMaterial()
	if err != nil {
		t.Fatal(err)
	}
	wantAnyTLSPass, err := entitlements.RenderCredentialMaterial(seed, "anytls", "")
	if err != nil {
		t.Fatal(err)
	}
	wantTUICUUID, err := entitlements.RenderCredentialMaterial(seed, "tuic", "")
	if err != nil {
		t.Fatal(err)
	}
	wantTUICPass, err := entitlements.RenderCredentialMaterial(seed, "tuic-password", "")
	if err != nil {
		t.Fatal(err)
	}

	renderer := RuntimeConfigurationRenderer{Cipher: runtimeConfigurationCipher{}}
	payload, _, err := renderer.Render(RuntimeConfigurationRenderRequest{
		NodeID: 3, APIKey: "secret", Now: now,
		Snapshot: network.RuntimeConfigurationSnapshot{
			SiteURL: "https://panel.example.test",
			Endpoints: []network.RuntimeConfigurationEndpoint{
				{
					ID: 101, NodeID: 3, Protocol: "anytls", Address: "edge.example.test", Port: 8443, PublicPort: 8443,
					ServerConfig:            `enc:{"type":"anytls","users":[]}`,
					EgressConfig:            `enc:{"type":"http","server":"egress.example.test","port":8080,"username":"u","password":"p"}`,
					ActiveSubscriptionCount: 1,
					Certificate:             &network.RuntimeConfigurationCertificate{Status: "active", CertPath: "/etc/zero/anytls.crt", KeyPath: "/etc/zero/anytls.key", NotAfter: &notAfter},
					Credentials: []network.RuntimeConfigurationCredential{{
						ID: 1, SubscriptionID: 10, PrincipalKey: "sub:10", Secret: "enc:" + seed, MaterialVersion: 1,
						PolicyRevision: uint64(now.Add(-time.Minute).UnixMilli()),
						ListenPort:     8443, PublicPort: 8443, SoleActiveCredential: true,
					}},
				},
				{
					ID: 102, NodeID: 3, Protocol: "tuic", Address: "edge.example.test", Port: 9443, PublicPort: 9443,
					ServerConfig:            `enc:{"type":"tuic","congestion_control":"bbr","users":[]}`,
					EgressConfig:            `enc:{"type":"anytls","server":"hop.example.test","port":443,"password":"hop-pass"}`,
					ActiveSubscriptionCount: 1,
					Certificate:             &network.RuntimeConfigurationCertificate{Status: "active", CertPath: "/etc/zero/tuic.crt", KeyPath: "/etc/zero/tuic.key", NotAfter: &notAfter},
					Credentials: []network.RuntimeConfigurationCredential{
						{
							ID: 2, SubscriptionID: 10, PrincipalKey: "sub:10", Secret: "enc:" + seed, MaterialVersion: 1,
							PolicyRevision: uint64(now.Add(-time.Minute).UnixMilli()),
							ListenPort:     9443, PublicPort: 9443, SoleActiveCredential: true,
						},
						{
							ID: 3, SubscriptionID: 11, PrincipalKey: "sub:11", Secret: "enc:legacy-uuid-secret", MaterialVersion: 0,
							PolicyRevision: uint64(now.Add(-time.Minute).UnixMilli()),
							ListenPort:     9443, PublicPort: 9443, SoleActiveCredential: true,
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("render failed: %v", err)
	}

	var config struct {
		Inbounds  []map[string]interface{} `json:"inbounds"`
		Outbounds []map[string]interface{} `json:"outbounds"`
	}
	if err := json.Unmarshal(payload, &config); err != nil {
		t.Fatal(err)
	}
	if len(config.Inbounds) != 2 {
		t.Fatalf("expected 2 inbounds, got %d", len(config.Inbounds))
	}

	anytlsProto := config.Inbounds[0]["protocol"].(map[string]interface{})
	if anytlsProto["type"] != "anytls" {
		t.Fatalf("unexpected anytls type: %v", anytlsProto["type"])
	}
	anytlsTLS := anytlsProto["tls"].(map[string]interface{})
	if anytlsTLS["cert_path"] != "/etc/zero/anytls.crt" || anytlsTLS["key_path"] != "/etc/zero/anytls.key" {
		t.Fatalf("unexpected anytls cert binding: %#v", anytlsTLS)
	}
	anytlsUsers := anytlsProto["users"].([]interface{})
	if len(anytlsUsers) != 1 || anytlsUsers[0].(map[string]interface{})["password"] != wantAnyTLSPass {
		t.Fatalf("unexpected anytls users: %#v", anytlsUsers)
	}

	tuicProto := config.Inbounds[1]["protocol"].(map[string]interface{})
	if tuicProto["type"] != "tuic" || tuicProto["cert_path"] != "/etc/zero/tuic.crt" || tuicProto["key_path"] != "/etc/zero/tuic.key" {
		t.Fatalf("unexpected tuic protocol/cert binding: %#v", tuicProto)
	}
	tuicUsers := tuicProto["users"].([]interface{})
	if len(tuicUsers) != 2 {
		t.Fatalf("expected 2 tuic users, got %d", len(tuicUsers))
	}
	u0 := tuicUsers[0].(map[string]interface{})
	if u0["uuid"] != wantTUICUUID || u0["password"] != wantTUICPass {
		t.Fatalf("unexpected tuic v1 user: got uuid=%v pass=%v, want uuid=%s pass=%s", u0["uuid"], u0["password"], wantTUICUUID, wantTUICPass)
	}
	u1 := tuicUsers[1].(map[string]interface{})
	if u1["uuid"] != "legacy-uuid-secret" || u1["password"] != "legacy-uuid-secret" {
		t.Fatalf("unexpected tuic legacy user: %#v", u1)
	}
}

func TestRenderInboundSniffLiftedAndOmittedByDefault(t *testing.T) {
	now := time.Date(2026, time.December, 11, 1, 0, 0, 0, time.UTC)
	renderer := RuntimeConfigurationRenderer{Cipher: runtimeConfigurationCipher{}}
	payload, _, err := renderer.Render(RuntimeConfigurationRenderRequest{
		NodeID: 5, APIKey: "secret", Now: now,
		Snapshot: network.RuntimeConfigurationSnapshot{
			SiteURL: "https://panel.example.test",
			Endpoints: []network.RuntimeConfigurationEndpoint{
				{
					ID: 201, NodeID: 5, Protocol: "vless", Address: "a.example.test", Port: 443, PublicPort: 443,
					ServerConfig:            `enc:{"type":"vless","sniff":true,"sniff_override_destination":false,"users":[]}`,
					ActiveSubscriptionCount: 1,
					Credentials:             []network.RuntimeConfigurationCredential{{ID: 1, SubscriptionID: 1, PrincipalKey: "sub:1", Secret: "enc:u1", PolicyRevision: uint64(now.Add(-time.Minute).UnixMilli()), ListenPort: 443, PublicPort: 443, SoleActiveCredential: true}},
				},
				{
					ID: 202, NodeID: 5, Protocol: "vless", Address: "b.example.test", Port: 8443, PublicPort: 8443,
					ServerConfig:            `enc:{"type":"vless","users":[]}`,
					ActiveSubscriptionCount: 1,
					Credentials:             []network.RuntimeConfigurationCredential{{ID: 2, SubscriptionID: 1, PrincipalKey: "sub:1", Secret: "enc:u2", PolicyRevision: uint64(now.Add(-time.Minute).UnixMilli()), ListenPort: 8443, PublicPort: 8443, SoleActiveCredential: true}},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("render failed: %v", err)
	}

	var config struct {
		Inbounds []map[string]interface{} `json:"inbounds"`
	}
	if err := json.Unmarshal(payload, &config); err != nil {
		t.Fatal(err)
	}
	if len(config.Inbounds) != 2 {
		t.Fatalf("expected 2 inbounds, got %d", len(config.Inbounds))
	}

	in0 := config.Inbounds[0]
	if in0["sniff"] != true || in0["sniff_override_destination"] != false {
		t.Fatalf("expected sniff lifted to inbound top-level, got %#v", in0)
	}
	proto0 := in0["protocol"].(map[string]interface{})
	if _, exists := proto0["sniff"]; exists {
		t.Fatalf("sniff must be stripped from protocol: %#v", proto0)
	}
	if _, exists := proto0["sniff_override_destination"]; exists {
		t.Fatalf("sniff_override_destination must be stripped from protocol: %#v", proto0)
	}

	in1 := config.Inbounds[1]
	if _, exists := in1["sniff"]; exists {
		t.Fatalf("default inbound must omit sniff for old Zero compat: %#v", in1)
	}
	if _, exists := in1["sniff_override_destination"]; exists {
		t.Fatalf("default inbound must omit sniff_override_destination for old Zero compat: %#v", in1)
	}
}

func TestRenderTUICTCPOnlyForwardRejected(t *testing.T) {
	now := time.Date(2026, time.December, 11, 1, 0, 0, 0, time.UTC)
	renderer := RuntimeConfigurationRenderer{Cipher: runtimeConfigurationCipher{}}
	_, _, err := renderer.Render(RuntimeConfigurationRenderRequest{
		NodeID: 5, APIKey: "secret", Now: now,
		Snapshot: network.RuntimeConfigurationSnapshot{
			SiteURL: "https://panel.example.test",
			NetworkEntries: []network.RuntimeConfigurationNetworkEntry{{
				ID: 1, NodeID: 5, EndpointID: 99, Network: "tcp", Port: 10000,
				Landing: network.RuntimeConfigurationLanding{EndpointExists: true, NodeExists: true, Protocol: "tuic", Address: "landing.example.test", Port: 443, PublicPort: 443, Active: true, NodeEnabled: true, NodeLifecycleStatus: "active"},
			}},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "UDP") {
		t.Fatalf("expected UDP rejection for TCP-only TUIC forward, got %v", err)
	}
}
