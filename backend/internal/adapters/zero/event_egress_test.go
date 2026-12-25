package zero

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

func eventRequest(policy string) RuntimeConfigurationRenderRequest {
	pool := &network.RuntimeConfigurationProxyPool{ID: 5, Config: `{"outbounds":[{"tag":"hk","protocol":{"type":"socks5","server":"127.0.0.1","port":1080}},{"tag":"us","protocol":{"type":"socks5","server":"127.0.0.1","port":1081}}],"outbound_groups":[{"tag":"pick","type":"selector","outbounds":["hk","us"],"default":"hk"}],"target":"pick"}`}
	return RuntimeConfigurationRenderRequest{NodeID: 7, Now: time.Now(), APIKey: "dummy", Snapshot: network.RuntimeConfigurationSnapshot{NodeConfig: policy, SiteURL: "https://panel.invalid", ControlLinkProxyPool: pool, EventProxyPool: pool}}
}

func TestEventEgressCompile(t *testing.T) {
	render := RuntimeConfigurationRenderer{Cipher: plainTestCipher{}}
	direct, _, err := render.Render(eventRequest("{}"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		cfg, target string
		fallback    bool
	}{
		{`{"event_egress":{"mode":"direct"}}`, "", false},
		{`{"event_egress":{"mode":"follow_control"}}`, "", false},
		{`{"event_egress":{"mode":"fixed_proxy","pool_id":5}}`, "pool-5/pick", false},
		{`{"event_egress":{"mode":"fixed_proxy","pool_id":5,"selector":"{\"mode\":\"target\",\"target\":\"us\"}","fallback_direct":true}}`, "pool-5/us", true},
	} {
		doc, _, err := render.Render(eventRequest(tc.cfg))
		if err != nil || EventTarget(doc) != tc.target {
			t.Fatalf("target %s: %v, %s", tc.target, err, doc)
		}
		if tc.target == "" && string(doc) != string(direct) {
			t.Fatal("legacy wire changed")
		}
		if tc.target != "" {
			var c map[string]any
			json.Unmarshal(doc, &c)
			sink := c["api"].(map[string]any)["event_sinks"].([]any)[0].(map[string]any)
			if sink["fallback_direct"] != tc.fallback {
				t.Fatal("fallback changed")
			}
			delete(sink, "detour")
			delete(sink, "fallback_direct")
			delete(c, "outbound_groups")
			c["outbounds"] = []any{}
			normalized, _ := json.MarshalIndent(c, "", "  ")
			if string(normalized) != strings.TrimSpace(string(direct)) {
				t.Fatal("unrelated settings changed")
			}
		}
	}
	for _, tag := range []string{"hk", "us"} {
		req := eventRequest(fmt.Sprintf(`{"control_link":{"detour_proxy_pool_id":5,"detour_proxy_pool_selector":"{\"mode\":\"target\",\"target\":\"%s\"}"},"event_egress":{"mode":"follow_control"}}`, tag))
		req.ControlLink = true
		doc, _, err := render.Render(req)
		if err != nil || EventTarget(doc) != "pool-5/"+tag || strings.Count(string(doc), `"detour": "pool-5/`+tag+`"`) != 2 {
			t.Fatalf("follow: %v %s", err, doc)
		}
		req.SuppressControlLinkDetour = true
		if _, _, err = render.Render(req); err == nil {
			t.Fatal("suppressed control silently went direct")
		}
	}
	req := eventRequest(`{"event_egress":{"mode":"fixed_proxy","pool_id":5}}`)
	pool := req.Snapshot.EventProxyPool
	req.Snapshot.EventProxyPool = nil
	if _, _, err = render.Render(req); err == nil {
		t.Fatal("unbound")
	}
	req.Snapshot.EventProxyPool = pool
	if _, _, err = render.Render(req); err != nil {
		t.Fatal(err)
	}
	pool.Config = strings.Replace(pool.Config, `["hk","us"]`, `["hk","pick"]`, 1)
	if _, _, err = render.Render(req); err == nil {
		t.Fatal("cycle")
	}
	req = eventRequest(`{"event_egress":{"mode":"fixed_proxy","pool_id":5}}`)
	req.Snapshot.PortForwards = []network.RuntimePortForward{{ID: 1, Port: 1080, ListenAddress: "127.0.0.1", TargetAddress: "127.0.0.1", TargetPort: 443}}
	if _, _, err = render.Render(req); err == nil {
		t.Fatal("local listener loop")
	}
}

func TestEventDeliveryEvidence(t *testing.T) {
	for _, raw := range []string{`{"unacked_count":0,"sampled_at_unix_ms":1000}`, `{"unacked_count":3,"oldest_unacked_at_unix_ms":1,"sampled_at_unix_ms":1000}`, "null"} {
		c := NewFrameControlClient(func(context.Context, map[string]any) ([]byte, error) {
			return []byte(fmt.Sprintf(`{"api_id":"zero.api.v2","id":1,"ok":true,"result":{"sinks":{"sinks":[{"name":"other"},{"name":"zboard","pending":123,"last_error":"webhook returned HTTP 401 Bearer secret","last_delivery_duration_ms":0,"backlog":%s,"egress":{"actual_egress":"https://secret?url","fallback_active":false}}]}}}`, raw)), nil
		})
		d, err := c.EventDelivery(t.Context())
		b, _ := json.Marshal(d)
		if err != nil || strings.Contains(string(b), "secret") || d.Fallback == nil || *d.Fallback || d.Duration == nil || *d.Duration != 0 || d.Reason != "接收端拒绝认证" {
			t.Fatalf("unsafe %s %v", b, err)
		}
		if raw == "null" && d.Count != nil || raw != "null" && (d.Count == nil || *d.Count != 0 && (d.OldestMS == nil || *d.OldestMS != 999)) {
			t.Fatal(string(b))
		}
	}
	c := NewFrameControlClient(func(context.Context, map[string]any) ([]byte, error) {
		return []byte(`{"api_id":"zero.api.v2","id":1,"ok":false,"error":{"code":"invalid_argument","message":"config validation failed","details":[{"message":"unknown field \u0060detour\u0060 secret"}]}}`), nil
	})
	if err := ValidateEventEgress(t.Context(), c, []byte("{}")); err == nil || !strings.Contains(err.Error(), "升级") || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
}

type localProbe struct{ KernelRemoteSession }

func (p localProbe) Dial(context.Context) (KernelRemoteSession, error) { return p, nil }
func (p localProbe) Close() error                                      { return nil }
func (p localProbe) RunWithInput(command string, privileged bool, input string) (string, error) {
	// Keep the binary path out of shell source, including when the test
	// runner's directory contains whitespace or quotes.
	cmd := exec.Command("sh", "-c", strings.Replace(command, `"/usr/local/bin/zero"`, `__import__("os").environ["ZERO_NATIVE_TEST_BINARY"]`, 1))
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestNativeEventEgress(t *testing.T) {
	binary := os.Getenv("ZERO_NATIVE_TEST_BINARY")
	if binary == "" {
		t.Skip("set ZERO_NATIVE_TEST_BINARY to a local Zero build")
	}
	var posts, via atomic.Int32
	var reject atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/zero/events" || r.Header.Get(EventProbeHeader) != "1" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("unexpected request")
			w.WriteHeader(401)
			return
		}
		var e struct {
			Kind   string `json:"event_type"`
			Source string `json:"source_id"`
		}
		if json.NewDecoder(r.Body).Decode(&e) != nil || e.Kind != "engine.started" || e.Source != "node-7" {
			t.Errorf("bad envelope: %+v", e)
		}
		posts.Add(1)
		if reject.Load() {
			w.WriteHeader(401)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	go func() {
		for {
			conn, e := proxy.Accept()
			if e != nil {
				return
			}
			go func() {
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(8 * time.Second))
				var buf [10]byte
				if _, e := io.ReadFull(conn, buf[:3]); e != nil {
					return
				}
				conn.Write([]byte{5, 0})
				if _, e := io.ReadFull(conn, buf[:]); e != nil || buf[3] != 1 {
					return
				}
				upstream, e := net.Dial("tcp", server.Listener.Addr().String())
				if e != nil {
					return
				}
				defer upstream.Close()
				via.Add(1)
				conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
				go io.Copy(upstream, conn)
				io.Copy(conn, upstream)
			}()
		}
	}()
	dir, err := os.MkdirTemp("/tmp", "zb87-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(dir+"/config", DeviceLoadProbeConfig, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "run", "--control-socket", dir+"/s", dir+"/config")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	var conn net.Conn
	for i := 0; i < 100; i++ {
		conn, err = net.Dial("unix", dir+"/s")
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(120 * time.Second))
	client := NewControlClient(conn)
	for _, tc := range []struct {
		mode, path, stage string
		fallback, success bool
	}{
		{"direct", "direct", "", false, true},
		{"fixed_proxy", "pool-5/hk", "", false, true},
		{"fixed_proxy", "pool-5/hk", "tls", true, false},
		{"fixed_proxy", "pool-5/hk", "application", true, false},
		{"fixed_proxy", "", "connect", false, false},
		{"fixed_proxy", "direct", "", true, true},
	} {
		reject.Store(tc.stage == "application")
		if tc.stage == "connect" {
			proxy.Close()
		}
		req := eventRequest(fmt.Sprintf(`{"event_egress":{"mode":%q}}`, tc.mode))
		if tc.mode == "fixed_proxy" {
			req.Snapshot.NodeConfig = fmt.Sprintf(`{"event_egress":{"mode":"fixed_proxy","pool_id":5,"fallback_direct":%t}}`, tc.fallback)
		}
		req.Snapshot.SiteURL = server.URL
		req.Snapshot.EventProxyPool.Config = strings.Replace(req.Snapshot.EventProxyPool.Config, "1080", fmt.Sprint(proxy.Addr().(*net.TCPAddr).Port), 1)
		doc, _, err := (RuntimeConfigurationRenderer{Cipher: plainTestCipher{}}).Render(req)
		if err != nil {
			t.Fatal(err)
		}
		if err = ValidateEventEgress(t.Context(), client, doc); err != nil {
			t.Fatal(err)
		}
		probe, _, err := EventProbeDocument(doc, "test")
		if err != nil {
			t.Fatal(err)
		}
		// Trust only the loopback test server's self-signed fixture in this test.
		if tc.stage != "tls" {
			probe = []byte(strings.Replace(string(probe), `"tag":"zboard"`, `"tag":"zboard","allow_insecure":true`, 1))
		}
		result, err := RunEventProbe(t.Context(), localProbe{}, probe)
		t.Logf("%s path=%q success=%v stage=%q posts=%d proxy=%d", tc.mode, result.Path, result.Success, result.Stage, posts.Load(), via.Load())
		if tc.stage == "tls" && (posts.Load() != 2 || via.Load() < 2) || tc.stage == "application" && posts.Load() != 3 || tc.stage == "connect" && posts.Load() != 3 {
			t.Fatal("unexpected HTTP delivery or proxy bypass")
		}
		if err != nil || result.Success != tc.success || result.Stage != tc.stage || result.Path != tc.path || tc.success && (result.Fallback == nil || *result.Fallback != tc.fallback) {
			t.Fatalf("unexpected probe: %v", err)
		}
	}
	// The TLS failure may use the single configured retry. No TLS
	// failure may post a body or retry outside the proxy.
	if posts.Load() != 4 || via.Load() < 3 || via.Load() > 4 {
		t.Fatal("unexpected POST counts")
	}
}
