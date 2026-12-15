package zero

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

func TestControlLinkConnectOptionsRenderAndValidation(t *testing.T) {
	renderer := RuntimeConfigurationRenderer{Cipher: noopTestCipher{}}
	timeout := uint64(20000)
	announce := true
	allEvents := []string{}
	selectiveEvents := []string{"config.changed", "flow.completed"}

	t.Run("renders new api.control.connect fields from NodeConfig", func(t *testing.T) {
		raw, _, err := renderer.Render(RuntimeConfigurationRenderRequest{
			NodeID:      12,
			APIKey:      "k-secret",
			ControlLink: true,
			Now:         time.Date(2026, time.December, 14, 0, 0, 0, 0, time.UTC),
			Snapshot: network.RuntimeConfigurationSnapshot{
				SiteURL:    "https://panel.example.com",
				NodeConfig: `{"control_link":{"connect_timeout_ms":20000,"announce_health_on_connect":true,"auto_subscribe_events":["config.changed","flow.completed"]}}`,
			},
		})
		if err != nil {
			t.Fatalf("render failed: %v", err)
		}
		var doc struct {
			API struct {
				Control struct {
					Connect struct {
						URLs                    []string `json:"urls"`
						ConnectTimeoutMS        uint64   `json:"connect_timeout_ms"`
						AnnounceHealthOnConnect bool     `json:"announce_health_on_connect"`
						AutoSubscribeEvents     []string `json:"auto_subscribe_events"`
					} `json:"connect"`
				} `json:"control"`
			} `json:"api"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		c := doc.API.Control.Connect
		if c.ConnectTimeoutMS != timeout || !c.AnnounceHealthOnConnect || len(c.AutoSubscribeEvents) != 2 || c.AutoSubscribeEvents[0] != selectiveEvents[0] {
			t.Fatalf("unexpected api.control.connect: %+v", c)
		}
	})

	t.Run("preserves empty array for auto_subscribe_events (subscribe all)", func(t *testing.T) {
		raw, _, err := renderer.Render(RuntimeConfigurationRenderRequest{
			NodeID:      12,
			APIKey:      "k-secret",
			ControlLink: true,
			ControlLinkOptions: &ControlLinkConnectOptions{
				ConnectTimeoutMS:        &timeout,
				AnnounceHealthOnConnect: &announce,
				AutoSubscribeEvents:     &allEvents,
			},
			Now:      time.Date(2026, time.December, 14, 0, 0, 0, 0, time.UTC),
			Snapshot: network.RuntimeConfigurationSnapshot{SiteURL: "https://panel.example.com"},
		})
		if err != nil {
			t.Fatalf("render failed: %v", err)
		}
		if !strings.Contains(string(raw), `"auto_subscribe_events": []`) {
			t.Fatalf("expected explicit empty auto_subscribe_events array, got: %s", raw)
		}
	})

	t.Run("rejects connect_timeout_ms <= 0", func(t *testing.T) {
		zeroTimeout := uint64(0)
		if err := ValidateControlLinkConnectOptions(&ControlLinkConnectOptions{ConnectTimeoutMS: &zeroTimeout}); err == nil {
			t.Fatal("expected error for connect_timeout_ms=0")
		}
	})

	t.Run("suppresses extended fields when legacy probe reports unsupported", func(t *testing.T) {
		raw, _, err := renderer.Render(RuntimeConfigurationRenderRequest{
			NodeID:                      12,
			APIKey:                      "k-secret",
			ControlLink:                 true,
			SuppressControlLinkExtended: true,
			Now:                         time.Date(2026, time.December, 14, 0, 0, 0, 0, time.UTC),
			Snapshot: network.RuntimeConfigurationSnapshot{
				SiteURL:    "https://panel.example.com",
				NodeConfig: `{"control_link":{"connect_timeout_ms":20000,"announce_health_on_connect":true,"auto_subscribe_events":[]}}`,
			},
		})
		if err != nil {
			t.Fatalf("render failed: %v", err)
		}
		text := string(raw)
		if strings.Contains(text, "announce_health_on_connect") || strings.Contains(text, "connect_timeout_ms") {
			t.Fatalf("expected legacy compatibility mode to omit extended connect fields: %s", text)
		}
	})
}

func TestParseControlHealthAnnouncementWithControlLinkTelemetry(t *testing.T) {
	frame := []byte(`{
		"api_id": "zero.api.v2",
		"version": "0.2.0-dev",
		"id": null,
		"ok": true,
		"result": {
			"health": {
				"core_instance_id": "core-99",
				"engine_build_id": "0.2.0-dev+2c223ebb3",
				"healthy": true,
				"control_link": {
					"phase": "connected",
					"connected_url": "wss://panel.example.com/api/zero/control/ws",
					"active_scheme": "wss",
					"connect_attempts": 4,
					"successful_connects": 3,
					"disconnects": 2,
					"consecutive_failures": 0,
					"active_subscription": ["config.changed", "flow.completed"],
					"connected_since_unix_ms": 1765700000000,
					"last_error": "",
					"next_backoff_ms": 0
				}
			}
		}
	}`)
	health, ok := ParseControlHealthAnnouncement(frame)
	if !ok {
		t.Fatal("expected id:null Health ApiResponse frame to be recognized")
	}
	if health.CoreInstanceID != "core-99" || health.EngineBuildID != "0.2.0-dev+2c223ebb3" || !health.IsHealthy() {
		t.Fatalf("unexpected health metadata: %+v", health)
	}
	if health.ControlLink == nil || health.ControlLink.Phase != "connected" || health.ControlLink.ActiveScheme != "wss" ||
		health.ControlLink.ConnectAttempts != 4 || health.ControlLink.SuccessfulConnects != 3 || health.ControlLink.Disconnects != 2 ||
		health.ControlLink.ActiveSubscription == nil || !health.ControlLink.ActiveSubscription.Enabled || len(health.ControlLink.ActiveSubscription.Events) != 2 ||
		health.ControlLink.ConnectedSinceUnixMS == nil || *health.ControlLink.ConnectedSinceUnixMS != 1765700000000 {
		t.Fatalf("unexpected control_link snapshot: %+v", health.ControlLink)
	}

	// Non-null id frame is a normal RPC response, not an announcement.
	nonNull := strings.Replace(string(frame), `"id": null`, `"id": 1`, 1)
	if _, ok := ParseControlHealthAnnouncement([]byte(nonNull)); ok {
		t.Fatal("non-null id frame must not be parsed as proactive announcement")
	}
}

func TestValidateServerTLSOptionsMTLSAndCRL(t *testing.T) {
	valid := map[string]any{
		"cert_path":                    "/etc/zero/server.pem",
		"key_path":                     "/etc/zero/server.key",
		"client_ca_paths":              []any{"/etc/zero/ca.pem"},
		"client_crl_paths":             []any{"/etc/zero/revoked.crl.pem"},
		"require_client_cert":          true,
		"allowed_spiffe_trust_domains": []any{"prod.internal"},
		"allowed_client_sans":          []any{"spiffe://prod.internal/ns/payments/sa/gw"},
		"reload_interval_secs":         float64(60),
	}
	if err := ValidateServerTLSOptions(valid); err != nil {
		t.Fatalf("expected valid ServerTlsOptionsConfig to pass, got %v", err)
	}

	// CRL without client_ca_paths must be rejected.
	missingCA := map[string]any{
		"client_crl_paths": []any{"/etc/zero/revoked.crl.pem"},
	}
	if err := ValidateServerTLSOptions(missingCA); err == nil {
		t.Fatal("expected CRL without client_ca_paths to fail validation")
	}

	// Invalid SPIFFE trust domain (with scheme) must be rejected.
	badSpiffe := map[string]any{
		"client_ca_paths":              []any{"/etc/zero/ca.pem"},
		"allowed_spiffe_trust_domains": []any{"spiffe://prod.internal"},
	}
	if err := ValidateServerTLSOptions(badSpiffe); err == nil {
		t.Fatal("expected SPIFFE trust domain with scheme to fail validation")
	}
}

func TestValidateZeroRouteConditionsAndDNSDispatchConstraints(t *testing.T) {
	validConditions := []map[string]any{
		{"type": "principal", "values": []any{"spiffe://prod.internal/ns/payments/*", "spiffe://prod.internal/ns/api/sa/web"}},
		{"type": "spiffe_trust_domain", "values": []any{"prod.internal"}},
		{"type": "source_mac", "values": []any{"AA:BB:CC:DD:EE:FF", "11-22-33-44-55-66"}},
		{"type": "process_name", "values": []any{"curl"}},
		{"type": "process_path", "values": []any{"/usr/bin/curl"}},
		{"type": "process_path_regex", "values": []any{"^/opt/services/.*$"}},
		{"type": "process_uid", "values": []any{float64(0), float64(1000)}},
		{"type": "domain_exact", "values": []any{"api.example.com"}},
		{"type": "ip_version", "value": float64(4)},
		{"type": "ip_version", "value": float64(6)},
		{"type": "ip_is_private", "value": true},
		{"type": "source_ip_is_private", "value": true},
		{"type": "source_geoip", "values": []any{"cn"}},
		{"type": "asn", "values": []any{float64(13335)}},
	}
	for _, cond := range validConditions {
		if err := ValidateZeroRouteCondition(cond, RouteConditionValidationOptions{}); err != nil {
			t.Fatalf("expected valid condition %#v to pass, got %v", cond, err)
		}
	}

	invalidConditions := []map[string]any{
		{"type": "principal", "values": []any{"spiffe://prod.internal/*bad"}},
		{"type": "spiffe_trust_domain", "values": []any{"prod/internal"}},
		{"type": "source_mac", "values": []any{"aa:bb-cc:dd:ee:ff"}},
		{"type": "source_mac", "values": []any{"gg:bb:cc:dd:ee:ff"}},
		{"type": "ip_version", "value": float64(5)},
		{"type": "asn", "values": []any{float64(0)}},
		{"type": "process_path_regex", "values": []any{"[invalid"}},
	}
	for _, cond := range invalidConditions {
		if err := ValidateZeroRouteCondition(cond, RouteConditionValidationOptions{}); err == nil {
			t.Fatalf("expected invalid condition %#v to fail", cond)
		}
	}

	// dns.dispatch strict allowlist + non-pure-CIDR rule_set guard
	cidrRuleSets := map[string]bool{"cn-ip": true}
	for _, allowed := range []map[string]any{
		{"type": "domain", "values": []any{"example.com"}},
		{"type": "domain_exact", "values": []any{"api.example.com"}},
		{"type": "domain_keyword", "values": []any{"internal"}},
		{"type": "domain_regex", "values": []any{"^corp\\..*"}},
		{"type": "rule_set", "tag": "cn-domains"},
	} {
		if err := ValidateZeroRouteCondition(allowed, RouteConditionValidationOptions{DNSDispatch: true, CIDROnlyRuleSets: cidrRuleSets}); err != nil {
			t.Fatalf("expected dns.dispatch condition %#v to pass, got %v", allowed, err)
		}
	}
	for _, forbidden := range []map[string]any{
		{"type": "ip_cidr", "values": []any{"10.0.0.0/8"}},
		{"type": "source_mac", "values": []any{"aa:bb:cc:dd:ee:ff"}},
		{"type": "principal", "values": []any{"spiffe://prod.internal/ns/a/*"}},
		{"type": "asn", "values": []any{float64(13335)}},
		{"type": "rule_set", "tag": "cn-ip"},
	} {
		if err := ValidateZeroRouteCondition(forbidden, RouteConditionValidationOptions{DNSDispatch: true, CIDROnlyRuleSets: cidrRuleSets}); err == nil {
			t.Fatalf("expected dns.dispatch condition %#v to be rejected", forbidden)
		}
	}
}

func TestRuntimeConfigurationRendersRoutePolicyAndASNDatabase(t *testing.T) {
	renderer := RuntimeConfigurationRenderer{Cipher: noopTestCipher{}}
	raw, _, err := renderer.Render(RuntimeConfigurationRenderRequest{
		NodeID: 3,
		APIKey: "secret",
		Now:    time.Date(2026, time.December, 14, 0, 0, 0, 0, time.UTC),
		Snapshot: network.RuntimeConfigurationSnapshot{
			SiteURL: "https://panel.example.com",
			NodeConfig: `{
				"route_policy": {
					"asn_database": "/var/lib/zerodenet/GeoLite2-ASN.mmdb",
					"rules": [
						{"name": "block-iot", "condition": {"type": "source_mac", "values": ["aa:bb:cc:dd:ee:ff"]}, "action": {"type": "reject"}},
						{"name": "allow-payments", "condition": {"type": "principal", "values": ["spiffe://prod.internal/ns/payments/*"]}, "action": {"type": "direct"}}
					],
					"dns_servers":{"internal":{"type":"udp","host":"192.0.2.53"}},"dns_default_server":"internal",
					"dns_dispatch": [
						{"name": "corp-dns", "condition": {"type": "domain_exact", "values": ["corp.internal"]}, "server": "internal"}
					]
				}
			}`,
		},
	})
	if err != nil {
		t.Fatalf("render failed: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	route := doc["route"].(map[string]any)
	if route["asn_database"] != "/var/lib/zerodenet/GeoLite2-ASN.mmdb" {
		t.Fatalf("expected route.asn_database, got %#v", route["asn_database"])
	}
	rules := route["rules"].([]any)
	if len(rules) != 2 {
		t.Fatalf("expected 2 route rules, got %d", len(rules))
	}
	firstRule := rules[0].(map[string]any)
	if _, hasName := firstRule["name"]; hasName {
		t.Fatalf("control-plane rule metadata `name` must be stripped before emitting to Zero: %#v", firstRule)
	}
	dns := doc["runtime"].(map[string]any)["dns"].(map[string]any)
	if dns["default_server"] != "internal" || dns["servers"] == nil || doc["dns"] != nil {
		t.Fatalf("invalid runtime DNS: %#v", dns)
	}
	dispatch := dns["dispatch"].([]any)
	if len(dispatch) != 1 {
		t.Fatalf("expected 1 dns.dispatch rule, got %d", len(dispatch))
	}
}

func TestControlClientTraceRouteAndFlowsDecodeNewFields(t *testing.T) {
	port := uint16(443)
	srcPort := uint16(55123)
	uid := uint32(1000)

	var capturedTrace map[string]any
	client := NewFrameControlClient(func(_ context.Context, req map[string]any) ([]byte, error) {
		switch req["type"] {
		case "command":
			if req["method"] == "diagnostics.trace_route" {
				capturedTrace = req
				return json.Marshal(map[string]any{
					"api_id":  "zero.api.v2",
					"version": "0.2.0",
					"id":      req["id"],
					"ok":      true,
					"result": map[string]any{
						"route_mode":         "rule",
						"action":             "reject",
						"matched_rule_index": 0,
						"bypassed":           false,
					},
				})
			}
		case "query":
			q := req["request"].(map[string]any)
			if q["active_flows"] != nil {
				return json.Marshal(map[string]any{
					"api_id": "zero.api.v2",
					"id":     req["id"],
					"ok":     true,
					"result": map[string]any{
						"active_flows": []map[string]any{{
							"record": map[string]any{
								"flow_id":     "fl-1",
								"state":       "active",
								"inbound_tag": "endpoint-1",
								"source": map[string]any{
									"ip":           "192.168.1.42",
									"port":         55123,
									"mac":          "aa:bb:cc:dd:ee:ff",
									"process_name": "curl",
									"process_uid":  1000,
								},
								"traffic": map[string]any{"bytes_up": 1200, "bytes_down": 3400},
							},
						}},
					},
				})
			}
		}
		return nil, ErrControlTransport
	})

	traceRes, err := client.TraceRouteContext(context.Background(), TraceRouteParams{
		Host:        "api.example.com",
		Port:        &port,
		Network:     "tcp",
		SNI:         "api.example.com",
		SourceIP:    "192.168.1.42",
		SourcePort:  &srcPort,
		SourceMAC:   "aa:bb:cc:dd:ee:ff",
		AppProtocol: "tls",
		ProcessName: "curl",
		ProcessPath: "/usr/bin/curl",
		ProcessUID:  &uid,
		User:        "alice",
		Principal:   "spiffe://prod.internal/ns/payments/sa/web",
		ResolvedIPs: []string{"1.1.1.1"},
	})
	if err != nil {
		t.Fatalf("trace_route failed: %v", err)
	}
	if traceRes.RouteMode != "rule" || traceRes.Action != "reject" || traceRes.Bypassed == nil || *traceRes.Bypassed {
		t.Fatalf("unexpected trace_route result: %+v", traceRes)
	}
	rawParams, _ := json.Marshal(capturedTrace["params"])
	for _, key := range []string{"sni", "source_ip", "source_port", "source_mac", "app_protocol", "process_name", "process_path", "process_uid", "user", "principal", "resolved_ips"} {
		if !strings.Contains(string(rawParams), `"`+key+`"`) {
			t.Fatalf("expected trace_route params to contain %q, got %s", key, rawParams)
		}
	}

	flows, err := client.ActiveFlowsContext(context.Background(), 50, nil)
	if err != nil || len(flows) != 1 || flows[0].Source == nil || flows[0].Source.MAC != "aa:bb:cc:dd:ee:ff" || flows[0].Source.ProcessUID == nil || *flows[0].Source.ProcessUID != 1000 {
		t.Fatalf("unexpected active_flows decoding: flows=%+v err=%v", flows, err)
	}
}
