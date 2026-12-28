package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestValidateAnyTLSConfigsRequiresTLSWithoutManagedCertificate(t *testing.T) {
	cases := []struct {
		name                 string
		server               string
		client               string
		managedCertificateID uint
		wantErr              bool
		wantField            string
	}{
		{
			name:                 "rejects missing tls when no managed certificate",
			server:               `{"type":"anytls","users":[]}`,
			client:               `{"type":"anytls","tls":{"server_name":"edge.example.test","insecure":false}}`,
			managedCertificateID: 0,
			wantErr:              true,
			wantField:            "config",
		},
		{
			name:                 "rejects empty tls paths when no managed certificate",
			server:               `{"type":"anytls","users":[],"tls":{"cert_path":"","key_path":""}}`,
			client:               `{"type":"anytls","tls":{"server_name":"edge.example.test"}}`,
			managedCertificateID: 0,
			wantErr:              true,
			wantField:            "config",
		},
		{
			name:                 "rejects missing key_path when no managed certificate",
			server:               `{"type":"anytls","users":[],"tls":{"cert_path":"/etc/zero/cert.pem"}}`,
			client:               `{"type":"anytls","tls":{"server_name":"edge.example.test"}}`,
			managedCertificateID: 0,
			wantErr:              true,
			wantField:            "config",
		},
		{
			name:                 "accepts manual cert and key paths when no managed certificate",
			server:               `{"type":"anytls","users":[],"tls":{"cert_path":"/etc/zero/cert.pem","key_path":"/etc/zero/key.pem"}}`,
			client:               `{"type":"anytls","tls":{"server_name":"edge.example.test","insecure":false}}`,
			managedCertificateID: 0,
			wantErr:              false,
		},
		{
			name:                 "accepts omitted tls when managed certificate is selected",
			server:               `{"type":"anytls","users":[]}`,
			client:               `{"type":"anytls","tls":{"server_name":"edge.example.test","insecure":false}}`,
			managedCertificateID: 42,
			wantErr:              false,
		},
		{
			name:                 "rejects partial manual tls paths even with managed certificate",
			server:               `{"type":"anytls","users":[],"tls":{"cert_path":"/etc/zero/cert.pem"}}`,
			client:               `{"type":"anytls","tls":{"server_name":"edge.example.test"}}`,
			managedCertificateID: 42,
			wantErr:              true,
			wantField:            "config",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateNodeProtocolConfigsWithCertificate("anytls", tc.server, tc.client, tc.managedCertificateID)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected validation error, got nil")
				}
				if tc.wantField != "" {
					ve, ok := err.(*requestValidationError)
					if !ok || ve.fields[tc.wantField] == "" {
						t.Fatalf("expected field error on %q, got %#v", tc.wantField, err)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected validation error: %v", err)
			}
		})
	}
}

func TestValidateAnyTLSConfigsPaddingSchemeAndIdleSessionParams(t *testing.T) {
	validTLSServer := func(extra string) string {
		if extra == "" {
			return `{"type":"anytls","users":[],"tls":{"cert_path":"/etc/zero/cert.pem","key_path":"/etc/zero/key.pem"}}`
		}
		return `{"type":"anytls","users":[],"tls":{"cert_path":"/etc/zero/cert.pem","key_path":"/etc/zero/key.pem"},` + extra + `}`
	}

	cases := []struct {
		name      string
		server    string
		client    string
		wantErr   bool
		wantField string
	}{
		{
			name:    "accepts valid padding_scheme and idle session params",
			server:  validTLSServer(`"padding_scheme":["stop=8","0=30-30","1=100-400","2=400-500,c,500-1000"]`),
			client:  `{"type":"anytls","idle_session_check_interval_secs":45,"idle_session_timeout_secs":120,"min_idle_session":2,"tls":{"server_name":"edge.example.test","insecure":false}}`,
			wantErr: false,
		},
		{
			name:      "rejects padding_scheme without stop",
			server:    validTLSServer(`"padding_scheme":["0=30-30"]`),
			client:    `{"type":"anytls"}`,
			wantErr:   true,
			wantField: "config",
		},
		{
			name:      "rejects padding_scheme packet 0 starting with c",
			server:    validTLSServer(`"padding_scheme":["stop=4","0=c,30-30"]`),
			client:    `{"type":"anytls"}`,
			wantErr:   true,
			wantField: "config",
		},
		{
			name:      "rejects padding_scheme non-positive range",
			server:    validTLSServer(`"padding_scheme":["stop=4","0=0-30"]`),
			client:    `{"type":"anytls"}`,
			wantErr:   true,
			wantField: "config",
		},
		{
			name:      "rejects padding_scheme placed in client config",
			server:    validTLSServer(""),
			client:    `{"type":"anytls","padding_scheme":["stop=8","0=30-30"]}`,
			wantErr:   true,
			wantField: "client_config",
		},
		{
			name:      "rejects client idle session param placed in server config",
			server:    validTLSServer(`"idle_session_timeout_secs":60`),
			client:    `{"type":"anytls"}`,
			wantErr:   true,
			wantField: "config",
		},
		{
			name:      "rejects zero idle_session_check_interval_secs",
			server:    validTLSServer(""),
			client:    `{"type":"anytls","idle_session_check_interval_secs":0}`,
			wantErr:   true,
			wantField: "client_config",
		},
		{
			name:      "rejects min_idle_session above 4096",
			server:    validTLSServer(""),
			client:    `{"type":"anytls","min_idle_session":4097}`,
			wantErr:   true,
			wantField: "client_config",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateNodeProtocolConfigsWithCertificate("anytls", tc.server, tc.client, 0)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected validation error, got nil")
				}
				ve, ok := err.(*requestValidationError)
				if !ok || ve.fields[tc.wantField] == "" {
					t.Fatalf("expected field error on %q, got %#v", tc.wantField, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected validation error: %v", err)
			}
		})
	}
}

func TestSubscriptionExportAnyTLSCustomIdleSessionAndNoServerLeak(t *testing.T) {
	endpoint := subscriptionTemplateEndpoint{
		ID:         90,
		Name:       "IP AnyTLS Edge",
		Protocol:   "anytls",
		Address:    "198.51.100.20",
		Port:       8443,
		PublicPort: 443,
		Config: map[string]interface{}{
			"password":                         "secret-password",
			"padding_scheme":                   []string{"stop=8", "0=30-30"},
			"idle_session_check_interval_secs": float64(45),
			"idle_session_timeout_secs":        float64(120),
			"min_idle_session":                 float64(3),
			"tls": map[string]interface{}{
				"server_name": "edge.example.test",
				"cert_path":   "/etc/zero/tls/cert.pem",
				"key_path":    "/etc/zero/tls/key.pem",
				"insecure":    false,
			},
		},
	}

	// Zero outbound export
	zAny, err := zeroOutboundProtocol(endpoint)
	if err != nil {
		t.Fatalf("zeroOutboundProtocol error: %v", err)
	}
	if zAny["server"] != "198.51.100.20" || zAny["idle_session_check_interval_secs"] != float64(45) ||
		zAny["idle_session_timeout_secs"] != float64(120) || zAny["min_idle_session"] != float64(3) {
		t.Fatalf("zero anytls outbound fields mismatch: %#v", zAny)
	}
	if _, leaked := zAny["padding_scheme"]; leaked {
		t.Fatalf("zero outbound leaked server-only padding_scheme: %#v", zAny)
	}
	zTLS := zAny["tls"].(map[string]interface{})
	if zTLS["server_name"] != "edge.example.test" || zTLS["insecure"] != false {
		t.Fatalf("zero anytls tls mismatch: %#v", zTLS)
	}
	if _, leaked := zTLS["cert_path"]; leaked {
		t.Fatalf("zero outbound leaked cert_path: %#v", zTLS)
	}
	if _, leaked := zTLS["key_path"]; leaked {
		t.Fatalf("zero outbound leaked key_path: %#v", zTLS)
	}

	// Clash export
	cAny, err := clashProxy(endpoint)
	if err != nil {
		t.Fatalf("clashProxy error: %v", err)
	}
	if cAny["server"] != "198.51.100.20" || cAny["sni"] != "edge.example.test" ||
		cAny["idle-session-check-interval"] != float64(45) ||
		cAny["idle-session-timeout"] != float64(120) ||
		cAny["min-idle-session"] != float64(3) {
		t.Fatalf("clash anytls mismatch: %#v", cAny)
	}
	if _, leaked := cAny["padding_scheme"]; leaked {
		t.Fatalf("clash proxy leaked server-only padding_scheme: %#v", cAny)
	}

	// sing-box export
	sAny, err := singBoxOutbound(endpoint)
	if err != nil {
		t.Fatalf("singBoxOutbound error: %v", err)
	}
	if sAny["server"] != "198.51.100.20" ||
		sAny["idle_session_check_interval"] != "45s" ||
		sAny["idle_session_timeout"] != "120s" ||
		sAny["min_idle_session"] != uint64(3) {
		t.Fatalf("sing-box anytls mismatch: %#v", sAny)
	}
	sTLS := sAny["tls"].(map[string]interface{})
	if sTLS["server_name"] != "edge.example.test" || sTLS["insecure"] != false {
		t.Fatalf("sing-box anytls tls mismatch: %#v", sTLS)
	}
	if _, leaked := sAny["padding_scheme"]; leaked {
		t.Fatalf("sing-box outbound leaked server-only padding_scheme: %#v", sAny)
	}

	// Share link export
	link, ok, err := standardSubscriptionShareLink(endpoint)
	if err != nil || !ok {
		t.Fatalf("share link failed: %q %v %v", link, ok, err)
	}
	if !strings.HasPrefix(link, "anytls://secret-password@198.51.100.20:443?") || !strings.Contains(link, "sni=edge.example.test") {
		t.Fatalf("unexpected share link: %q", link)
	}
	if strings.Contains(link, "padding_scheme") || strings.Contains(link, "cert_path") || strings.Contains(link, "key_path") {
		t.Fatalf("share link leaked server fields: %q", link)
	}

	// Omitted idle session fields should stay omitted (use kernel defaults)
	defaultEndpoint := subscriptionTemplateEndpoint{
		ID: 91, Name: "Default AnyTLS", Protocol: "anytls", Address: "edge.example.test", Port: 443, PublicPort: 443,
		Config: map[string]interface{}{
			"password": "secret-password",
			"tls":      map[string]interface{}{"server_name": "edge.example.test", "insecure": false},
		},
	}
	sDefault, err := singBoxOutbound(defaultEndpoint)
	if err != nil {
		t.Fatalf("singBoxOutbound default error: %v", err)
	}
	for _, key := range []string{"idle_session_check_interval", "idle_session_timeout", "min_idle_session"} {
		if _, exists := sDefault[key]; exists {
			t.Fatalf("expected %q omitted when not configured, got %#v", key, sDefault)
		}
	}

	// Ensure normalizeManagedProtocolTemplates preserves padding_scheme and idle session params
	normServer, normClient, err := normalizeManagedProtocolTemplates(
		"anytls",
		`{"type":"anytls","password":"old","padding_scheme":["stop=8","0=30-30"],"tls":{"cert_path":"/a.crt","key_path":"/a.key"}}`,
		`{"type":"anytls","password":"old","idle_session_check_interval_secs":45,"idle_session_timeout_secs":120,"min_idle_session":3,"tls":{"server_name":"edge.example.test","insecure":false}}`,
	)
	if err != nil {
		t.Fatalf("normalizeManagedProtocolTemplates error: %v", err)
	}
	var srvObj, cliObj map[string]interface{}
	if err := json.Unmarshal([]byte(normServer), &srvObj); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(normClient), &cliObj); err != nil {
		t.Fatal(err)
	}
	if _, ok := srvObj["padding_scheme"].([]interface{}); !ok {
		t.Fatalf("normalizeManagedProtocolTemplates dropped server padding_scheme: %#v", srvObj)
	}
	if cliObj["idle_session_check_interval_secs"] != float64(45) || cliObj["min_idle_session"] != float64(3) {
		t.Fatalf("normalizeManagedProtocolTemplates dropped client idle params: %#v", cliObj)
	}
}

func TestProtocolEndpointCreateAnyTLSEnforcesTLSAndPreservesCustomParams(t *testing.T) {
	f := newTrafficReadFixture(t)
	prepareTestMaintenanceSource(t, f.h)
	node := model.Node{Name: "anytls-node", Address: "198.51.100.20", Config: "{}"}
	if err := f.h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	notAfter := time.Now().UTC().Add(60 * 24 * time.Hour)
	cert := model.ManagedCertificate{
		NodeID:       node.ID,
		Name:         "anytls-edge",
		Domains:      `["edge.example.test"]`,
		ContactEmail: "ops@example.test",
		Status:       "active",
		CertPath:     "/etc/zero/certs/edge.crt",
		KeyPath:      "/etc/zero/certs/edge.key",
		NotAfter:     &notAfter,
	}
	if err := f.h.db.Create(&cert).Error; err != nil {
		t.Fatal(err)
	}

	// 1. Reject AnyTLS without managed certificate and without manual TLS paths.
	rejectPayload := map[string]interface{}{
		"node_id":          node.ID,
		"name":             "AnyTLS Missing TLS",
		"protocol":         "anytls",
		"address":          "198.51.100.20",
		"port":             8443,
		"public_port":      443,
		"multiplier_milli": 1000,
		"is_active":        true,
		"config":           `{"type":"anytls","users":[]}`,
		"client_config":    `{"type":"anytls","server":"198.51.100.20","port":443,"tls":{"server_name":"edge.example.test","insecure":false}}`,
		"optional_config":  "{}",
		"tags":             "[]",
	}
	body, _ := json.Marshal(rejectPayload)
	w := httptest.NewRecorder()
	f.h.ProtocolEndpointCreateHandler(w, announcementRequest(http.MethodPost, "/api/v1/admin/protocol-endpoints", f.admin, string(body)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for AnyTLS missing TLS, got %d: %s", w.Code, w.Body.String())
	}

	// 2. Accept AnyTLS with managed certificate, IP address + domain SNI, padding_scheme and idle session params.
	validPayload := map[string]interface{}{
		"node_id":                node.ID,
		"name":                   "AnyTLS Managed Cert",
		"protocol":               "anytls",
		"address":                "198.51.100.20",
		"port":                   8443,
		"public_port":            443,
		"managed_certificate_id": cert.ID,
		"multiplier_milli":       1000,
		"is_active":              true,
		"config":                 `{"type":"anytls","users":[],"padding_scheme":["stop=8","0=30-30"]}`,
		"client_config":          `{"type":"anytls","server":"198.51.100.20","port":443,"idle_session_check_interval_secs":45,"idle_session_timeout_secs":90,"min_idle_session":2,"tls":{"server_name":"edge.example.test","insecure":false}}`,
		"optional_config":        "{}",
		"tags":                   "[]",
	}
	body, _ = json.Marshal(validPayload)
	w = httptest.NewRecorder()
	f.h.ProtocolEndpointCreateHandler(w, announcementRequest(http.MethodPost, "/api/v1/admin/protocol-endpoints", f.admin, string(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for AnyTLS with managed cert, got %d: %s", w.Code, w.Body.String())
	}
	var created struct {
		Data protocolEndpointMutationResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	var detail protocolEndpointAdminDetail
	f.get(t, fmt.Sprintf("/api/v1/admin/protocol-endpoints/%d", created.Data.ProtocolEndpoint.ID), true, f.h.ProtocolEndpointDetailHandler, &detail)
	if detail.ManagedCertificateID == nil || *detail.ManagedCertificateID != cert.ID {
		t.Fatalf("expected managed_certificate_id=%d, got %#v", cert.ID, detail.ManagedCertificateID)
	}
	if !strings.Contains(detail.Config, "padding_scheme") || strings.Contains(detail.ClientConfig, "padding_scheme") {
		t.Fatalf("unexpected padding_scheme placement: server=%s client=%s", detail.Config, detail.ClientConfig)
	}
	if !strings.Contains(detail.ClientConfig, `"idle_session_check_interval_secs": 45`) || !strings.Contains(detail.ClientConfig, `"server_name": "edge.example.test"`) {
		t.Fatalf("expected custom client idle params and SNI preserved, got: %s", detail.ClientConfig)
	}
}
