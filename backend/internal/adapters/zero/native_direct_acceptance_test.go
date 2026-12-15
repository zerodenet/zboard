package zero

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

// Keep both protocols reserved on the same address until the child starts.
// A TCP ephemeral port can already be occupied by an unrelated UDP listener.
func reserveNativeDirectPair(t *testing.T, host string) (net.Listener, net.PacketConn) {
	t.Helper()
	for attempt := 0; attempt < 32; attempt++ {
		tcp, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
		if err != nil {
			if host == "::1" && errors.Is(err, syscall.EAFNOSUPPORT) {
				t.Skipf("IPv6 host unavailable: %v", err)
			}
			t.Fatal(err)
		}
		udp, err := net.ListenPacket("udp", tcp.Addr().String())
		if err == nil {
			return tcp, udp
		}
		tcp.Close()
		if !errors.Is(err, syscall.EADDRINUSE) {
			t.Fatal(err)
		}
	}
	t.Fatal("no paired loopback port available")
	return nil, nil
}

func TestNativeDirectIPv6SourceInterfaceAndListen(t *testing.T) {
	binary := os.Getenv("ZERO_NATIVE_TEST_BINARY")
	if binary == "" {
		t.Skip("explicit verified native binary required")
	}
	for _, scenario := range []struct {
		name, listen, family, iface string
		success                     bool
	}{
		{"IPv4 ingress to IPv6 exit", "127.0.0.1", "only_ipv6", "", true},
		{"shared port forward", "127.0.0.1", "", "", true},
		{"IPv6 ingress and bound loopback", "::1", "only_ipv6", func() string {
			if runtime.GOOS == "darwin" {
				return "lo0"
			}
			return "lo"
		}(), true},
		{"wrong destination family", "127.0.0.1", "only_ipv4", "", false},
		{"missing interface cannot fall back", "127.0.0.1", "only_ipv6", "zb-no-device", false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			echo, udpEcho := reserveNativeDirectPair(t, "::1")
			defer echo.Close()
			go func() {
				for {
					conn, err := echo.Accept()
					if err != nil {
						return
					}
					go func() { defer conn.Close(); io.Copy(conn, conn) }()
				}
			}()
			defer udpEcho.Close()
			go func() {
				buf := make([]byte, 2048)
				for {
					n, peer, err := udpEcho.ReadFrom(buf)
					if err != nil {
						return
					}
					udpEcho.WriteTo(buf[:n], peer)
				}
			}()
			reservation, udpReservation := reserveNativeDirectPair(t, scenario.listen)
			defer reservation.Close()
			defer udpReservation.Close()
			port := reservation.Addr().(*net.TCPAddr).Port
			root, err := os.MkdirTemp("/tmp", "zb-direct-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(root)
			observed := make(chan struct{}, 1)
			reports := make(chan string, 24)
			receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				var event struct {
					EventType    string `json:"event_type"`
					PrincipalKey string `json:"principal_key"`
					Payload      struct {
						Inbound struct{ Tag string }
						Traffic struct {
							Up   int64 `json:"bytes_up"`
							Down int64 `json:"bytes_down"`
						}
					}
				}
				err := json.NewDecoder(request.Body).Decode(&event)
				select {
				case reports <- fmt.Sprintf("%s tag=%q usage=%+v error=%v", event.EventType, event.Payload.Inbound.Tag, event.Payload.Traffic, err):
				default:
				}
				if err == nil && event.EventType == "flow.completed" && event.PrincipalKey == "" &&
					event.Payload.Inbound.Tag == network.PortForwardTag(91) &&
					event.Payload.Traffic.Up > 0 && event.Payload.Traffic.Down > 0 {
					select {
					case observed <- struct{}{}:
					default:
					}
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer receiver.Close()
			source := ",\"source_ip\":\"::1\""
			if !scenario.success {
				source = ""
			}
			iface := ""
			if scenario.iface != "" {
				iface = ",\"interface\":\"" + scenario.iface + "\""
			}
			path := fmt.Sprintf(`enc:{"outbounds":[{"tag":"direct-exit","protocol":{"type":"direct"},"dial":{"address_family":"%s"%s%s}}],"target":"direct-exit"}`, scenario.family, source, iface)
			snapshot := network.RuntimeConfigurationSnapshot{SiteURL: receiver.URL}
			targetPort := echo.Addr().(*net.TCPAddr).Port
			if scenario.name == "shared port forward" {
				snapshot.PortForwards = []network.RuntimePortForward{{ID: 91, Port: port, ListenAddress: scenario.listen, TargetAddress: "::1", TargetPort: targetPort}}
			} else {
				snapshot.NetworkEntries = []network.RuntimeConfigurationNetworkEntry{{ID: 9, Port: port, ListenAddress: scenario.listen, Network: "tcp_udp", PathConfig: path, Landing: network.RuntimeConfigurationLanding{EndpointExists: true, NodeExists: true, Active: true, NodeEnabled: true, Protocol: "vless", Address: "::1", PublicPort: targetPort}}}
			}
			data, _, err := (RuntimeConfigurationRenderer{Cipher: runtimeConfigurationCipher{}}).Render(RuntimeConfigurationRenderRequest{NodeID: 1, APIKey: "local-test", Now: time.Now(), Snapshot: snapshot})
			if err != nil {
				t.Fatal(err)
			}
			// This scenario checks webhook content. Use the in-memory dispatcher
			// so the test host's disk reserve cannot stall synthetic delivery.
			if scenario.name == "shared port forward" {
				var config map[string]any
				if err := json.Unmarshal(data, &config); err != nil {
					t.Fatal(err)
				}
				delete(config["api"].(map[string]any), "outbox_path")
				data, err = json.Marshal(config)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				data = bytes.ReplaceAll(data, []byte("/var/lib/zerodenet/event-outbox.jsonl"), []byte(filepath.Join(root, "outbox.jsonl")))
			}
			config := filepath.Join(root, "config.json")
			socket := filepath.Join(root, "control.sock")
			if err := os.WriteFile(config, data, 0600); err != nil {
				t.Fatal(err)
			}
			if output, err := exec.Command(binary, "validate", config).CombinedOutput(); err != nil {
				t.Fatalf("native rejected panel configuration: %s %v", output, err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			log, err := os.Create(filepath.Join(root, "kernel.log"))
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			kernel := exec.CommandContext(ctx, binary, "run", "--control-socket", socket, config)
			kernel.Stdout = log
			kernel.Stderr = log
			if err := reservation.Close(); err != nil {
				t.Fatal(err)
			}
			if err := udpReservation.Close(); err != nil {
				t.Fatal(err)
			}
			if err := kernel.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { cancel(); kernel.Wait() }()
			deadline := time.Now().Add(5 * time.Second)
			// A successful TCP handshake alone can precede runtime readiness.
			// Check the private child's IPC first and keep the actual data connection.
			var tcp net.Conn
			address := net.JoinHostPort(scenario.listen, fmt.Sprint(port))
			for time.Now().Before(deadline) {
				control, e := net.DialTimeout("unix", socket, 100*time.Millisecond)
				if e == nil {
					control.SetDeadline(deadline)
					health, probeErr := NewControlClient(control).HealthContext(ctx)
					control.Close()
					if probeErr == nil && health.IsHealthy() {
						tcp, err = net.DialTimeout("tcp", address, 100*time.Millisecond)
						if err == nil {
							break
						}
					}
				}
				time.Sleep(20 * time.Millisecond)
			}
			if tcp == nil {
				output, _ := os.ReadFile(filepath.Join(root, "kernel.log"))
				if !scenario.success && scenario.iface != "" && bytes.Contains(bytes.ToLower(output), []byte("interface")) {
					t.Log("missing interface rejected before listener startup")
					return
				}
				t.Fatalf("kernel listener did not start: %s", output)
			}
			for _, transport := range []string{"tcp", "udp"} {
				conn := tcp
				if transport == "udp" {
					conn, err = net.Dial(transport, address)
					if err != nil {
						t.Fatal(err)
					}
				}
				conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))
				payload := []byte("family-constrained")
				_, writeErr := conn.Write(payload)
				response := make([]byte, len(payload))
				_, readErr := io.ReadFull(conn, response)
				conn.Close()
				if scenario.success && (writeErr != nil || readErr != nil || !bytes.Equal(payload, response)) {
					output, _ := os.ReadFile(filepath.Join(root, "kernel.log"))
					t.Fatalf("%s constrained echo failed: %v %v kernel=%s", transport, writeErr, readErr, output)
				}
				if !scenario.success && writeErr == nil && readErr == nil {
					t.Fatalf("%s bypassed hard dial constraint", transport)
				}
			}
			if scenario.name == "shared port forward" {
				select {
				case <-observed:
				case <-time.After(5 * time.Second):
					var evidence []string
					for len(reports) > 0 {
						evidence = append(evidence, <-reports)
					}
					output, _ := os.ReadFile(filepath.Join(root, "kernel.log"))
					t.Fatalf("no bidirectional completion: reports=%v kernel=%s", evidence, output)
				}
			}

		})
	}
}
