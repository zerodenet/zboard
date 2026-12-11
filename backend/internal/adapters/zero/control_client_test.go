package zero

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
)

type streamLocalSessionStub struct {
	*kernelRemoteSessionStub
	openSocket func(ctx context.Context, path string) (net.Conn, error)
}

func (s *streamLocalSessionStub) OpenControlSocket(ctx context.Context, path string) (net.Conn, error) {
	return s.openSocket(ctx, path)
}

type streamLocalDialerStub struct {
	session KernelRemoteSession
}

func (d streamLocalDialerStub) Dial(context.Context) (KernelRemoteSession, error) {
	return d.session, nil
}

func startFakeZeroControlServer(t *testing.T, handler func(req map[string]json.RawMessage) map[string]any) (net.Conn, func()) {
	t.Helper()
	client, server := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		dec := json.NewDecoder(server)
		enc := json.NewEncoder(server)
		for {
			var req map[string]json.RawMessage
			if dec.Decode(&req) != nil {
				return
			}
			resp := handler(req)
			if resp == nil {
				return
			}
			if enc.Encode(resp) != nil {
				return
			}
		}
	}()
	return client, func() {
		_ = client.Close()
		<-done
	}
}

func TestControlClientSupportsZeroV1AndV2Handshake(t *testing.T) {
	for _, tc := range []struct {
		name           string
		apiID          string
		schemaID       string
		healthPayload  map[string]any
		expectRevision uint64
	}{
		{
			name:     "zero.api.v2 omits config_revision",
			apiID:    "zero.api.v2",
			schemaID: "zero.event.v2",
			healthPayload: map[string]any{
				"core_instance_id": "core-v2-1",
				"engine_build_id":  "0.1.0-dev.1",
				"healthy":          true,
			},
			expectRevision: 0,
		},
		{
			name:     "zero.api.v1 includes config_revision",
			apiID:    "zero.api.v1",
			schemaID: "zero.event.v1",
			healthPayload: map[string]any{
				"core_instance_id": "core-v1-1",
				"engine_build_id":  "0.0.3-dev.202610102233",
				"config_revision":  4,
			},
			expectRevision: 4,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, cleanup := startFakeZeroControlServer(t, func(req map[string]json.RawMessage) map[string]any {
				var id uint64
				_ = json.Unmarshal(req["id"], &id)
				var q map[string]json.RawMessage
				_ = json.Unmarshal(req["request"], &q)
				resp := map[string]any{"api_id": tc.apiID, "version": "0.1.0", "id": id, "ok": true}
				if q["health"] != nil {
					resp["result"] = map[string]any{"health": tc.healthPayload}
				} else if q["capabilities"] != nil {
					resp["result"] = map[string]any{
						"capabilities": map[string]any{
							"api_id":         tc.apiID,
							"schema_id":      tc.schemaID,
							"build_features": []string{"status-api", "connector"},
							"protocols": []map[string]any{
								{
									"protocol": "direct",
									"compiled": true,
									"inbound":  map[string]any{"udp": map[string]any{"supported": true}},
								},
								{
									"protocol": "vless",
									"compiled": true,
								},
							},
						},
					}
				}
				return resp
			})
			defer cleanup()

			client := NewControlClient(conn)
			health, err := client.Health()
			if err != nil {
				t.Fatalf("Health() error=%v", err)
			}
			if !health.IsHealthy() || health.APIID != tc.apiID || health.ConfigRevision != tc.expectRevision {
				t.Fatalf("unexpected health=%+v", health)
			}
			caps, err := client.Capabilities()
			if err != nil {
				t.Fatalf("Capabilities() error=%v", err)
			}
			if caps.SchemaID != tc.schemaID || !caps.SupportsDirectInboundUDP() {
				t.Fatalf("unexpected caps=%+v", caps)
			}
			info := caps.ToNativeBuildInfo(health.EngineBuildID)
			if !info.Features["status-api"] || !info.Features["connector"] || !info.Protocols["vless"] {
				t.Fatalf("unexpected build info=%+v", info)
			}
		})
	}
}

func TestConfigurationPublisherPrefersNativeControlCapabilitiesAndFallsBackToCLI(t *testing.T) {
	sha := strings.Repeat("a", 64)

	t.Run("native capabilities avoids zero build-info CLI invocation", func(t *testing.T) {
		base := &kernelRemoteSessionStub{}
		var cleanups []func()
		defer func() {
			for _, fn := range cleanups {
				fn()
			}
		}()
		session := &streamLocalSessionStub{
			kernelRemoteSessionStub: base,
			openSocket: func(ctx context.Context, path string) (net.Conn, error) {
				if path != controlSocket {
					t.Fatalf("unexpected socket path: %s", path)
				}
				conn, cleanup := startFakeZeroControlServer(t, func(req map[string]json.RawMessage) map[string]any {
					var id uint64
					_ = json.Unmarshal(req["id"], &id)
					var q map[string]json.RawMessage
					_ = json.Unmarshal(req["request"], &q)
					resp := map[string]any{"api_id": "zero.api.v2", "id": id, "ok": true}
					if q["health"] != nil {
						resp["result"] = map[string]any{"health": map[string]any{"core_instance_id": "core-v2", "engine_build_id": "0.1.0", "healthy": true}}
					} else if q["capabilities"] != nil {
						resp["result"] = map[string]any{
							"capabilities": map[string]any{
								"api_id":         "zero.api.v2",
								"schema_id":      "zero.event.v2",
								"build_features": []string{"status-api", "connector"},
								"protocols": []map[string]any{
									{"protocol": "vless", "compiled": true},
									{"protocol": "direct", "compiled": true, "inbound": map[string]any{"udp": map[string]any{"supported": true}}},
								},
							},
						}
					}
					return resp
				})
				cleanups = append(cleanups, cleanup)
				return conn, nil
			},
		}
		result, err := (ConfigurationPublisher{Dialer: streamLocalDialerStub{session: session}}).Publish(context.Background(), ConfigurationPublishRequest{
			DeploymentID:  9,
			RuntimeConfig: []byte(`{"inbounds":[{"protocol":{"type":"vless"}}]}`),
			ConfigSHA256:  sha,
			ConnectorKey:  "secret",
		})
		if err != nil || !result.Committed {
			t.Fatalf("result=%+v err=%v", result, err)
		}
		for _, run := range base.runs {
			if strings.Contains(run.command, "build-info") {
				t.Fatalf("should not invoke CLI build-info when native capabilities succeeded: %+v", base.runs)
			}
		}
	})

	t.Run("native capabilities rejects missing protocol without uploading", func(t *testing.T) {
		base := &kernelRemoteSessionStub{}
		var cleanups []func()
		defer func() {
			for _, fn := range cleanups {
				fn()
			}
		}()
		session := &streamLocalSessionStub{
			kernelRemoteSessionStub: base,
			openSocket: func(ctx context.Context, path string) (net.Conn, error) {
				conn, cleanup := startFakeZeroControlServer(t, func(req map[string]json.RawMessage) map[string]any {
					var id uint64
					_ = json.Unmarshal(req["id"], &id)
					var q map[string]json.RawMessage
					_ = json.Unmarshal(req["request"], &q)
					resp := map[string]any{"api_id": "zero.api.v2", "id": id, "ok": true}
					if q["health"] != nil {
						resp["result"] = map[string]any{"health": map[string]any{"core_instance_id": "core-v2", "healthy": true}}
					} else if q["capabilities"] != nil {
						resp["result"] = map[string]any{
							"capabilities": map[string]any{
								"api_id":         "zero.api.v2",
								"build_features": []string{"status-api", "connector"},
								"protocols": []map[string]any{
									{"protocol": "vless", "compiled": false},
								},
							},
						}
					}
					return resp
				})
				cleanups = append(cleanups, cleanup)
				return conn, nil
			},
		}
		_, err := (ConfigurationPublisher{Dialer: streamLocalDialerStub{session: session}}).Publish(context.Background(), ConfigurationPublishRequest{
			DeploymentID:  9,
			RuntimeConfig: []byte(`{"inbounds":[{"protocol":{"type":"vless"}}]}`),
			ConfigSHA256:  sha,
			ConnectorKey:  "secret",
		})
		if !errors.Is(err, ErrConfigurationCapabilityUnavailable) || len(base.uploads) != 0 || len(base.runs) != 0 {
			t.Fatalf("expected capability deferral without uploads/CLI: err=%v runs=%+v uploads=%+v", err, base.runs, base.uploads)
		}
	})

	t.Run("unsupported native capabilities falls back cleanly to CLI build-info", func(t *testing.T) {
		base := &kernelRemoteSessionStub{}
		var cleanups []func()
		defer func() {
			for _, fn := range cleanups {
				fn()
			}
		}()
		session := &streamLocalSessionStub{
			kernelRemoteSessionStub: base,
			openSocket: func(ctx context.Context, path string) (net.Conn, error) {
				conn, cleanup := startFakeZeroControlServer(t, func(req map[string]json.RawMessage) map[string]any {
					var id uint64
					_ = json.Unmarshal(req["id"], &id)
					var q map[string]json.RawMessage
					_ = json.Unmarshal(req["request"], &q)
					if q["health"] != nil {
						return map[string]any{"api_id": "zero.api.v1", "id": id, "ok": true, "result": map[string]any{"health": map[string]any{"core_instance_id": "core-v1", "config_revision": 2}}}
					}
					return map[string]any{"api_id": "zero.api.v1", "id": id, "ok": false, "error": map[string]any{"code": "unsupported"}}
				})
				cleanups = append(cleanups, cleanup)
				return conn, nil
			},
		}
		result, err := (ConfigurationPublisher{Dialer: streamLocalDialerStub{session: session}}).Publish(context.Background(), ConfigurationPublishRequest{
			DeploymentID:  9,
			RuntimeConfig: []byte(`{"inbounds":[{"protocol":{"type":"vless"}}]}`),
			ConfigSHA256:  sha,
			ConnectorKey:  "secret",
		})
		if err != nil || !result.Committed {
			t.Fatalf("fallback publish failed: result=%+v err=%v", result, err)
		}
		if len(base.runs) == 0 || !strings.Contains(base.runs[0].command, "build-info") {
			t.Fatalf("expected fallback to CLI build-info: runs=%+v", base.runs)
		}
	})

	t.Run("incompatible future control_api contract rejects without CLI fallback", func(t *testing.T) {
		base := &kernelRemoteSessionStub{}
		var cleanups []func()
		defer func() {
			for _, fn := range cleanups {
				fn()
			}
		}()
		session := &streamLocalSessionStub{
			kernelRemoteSessionStub: base,
			openSocket: func(ctx context.Context, path string) (net.Conn, error) {
				conn, cleanup := startFakeZeroControlServer(t, func(req map[string]json.RawMessage) map[string]any {
					var id uint64
					_ = json.Unmarshal(req["id"], &id)
					var q map[string]json.RawMessage
					_ = json.Unmarshal(req["request"], &q)
					resp := map[string]any{"api_id": "zero.api.v2", "id": id, "ok": true}
					if q["health"] != nil {
						resp["result"] = map[string]any{"health": map[string]any{"core_instance_id": "core-v3", "healthy": true}}
					} else if q["capabilities"] != nil {
						resp["result"] = map[string]any{
							"capabilities": map[string]any{
								"api_id": "zero.api.v2",
								"contracts": map[string]any{
									"control_api": map[string]any{"current": 3, "minimum_supported": 3},
								},
								"protocols": []map[string]any{{"protocol": "vless", "compiled": true}},
							},
						}
					}
					return resp
				})
				cleanups = append(cleanups, cleanup)
				return conn, nil
			},
		}
		_, err := (ConfigurationPublisher{Dialer: streamLocalDialerStub{session: session}}).Publish(context.Background(), ConfigurationPublishRequest{
			DeploymentID:  9,
			RuntimeConfig: []byte(`{"inbounds":[{"protocol":{"type":"vless"}}]}`),
			ConfigSHA256:  sha,
			ConnectorKey:  "secret",
		})
		if !errors.Is(err, ErrConfigurationCapabilityUnavailable) || len(base.runs) != 0 || len(base.uploads) != 0 {
			t.Fatalf("expected contract incompatibility deferral without CLI fallback: err=%v runs=%+v uploads=%+v", err, base.runs, base.uploads)
		}
	})
}
