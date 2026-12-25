//go:build unix

package handler

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	zero "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

// Two independent SQLite panels keep the control and treatment ledgers separate.
// Both use the production authenticated handler, with only the response under
// test control. A SOCKS tunnel may reach only this fixture's TLS listener.
type nativeEdge struct {
	control *httptest.Server
	t       *testing.T
	orderFixture
	cred                         model.ProtocolCredential
	id                           uuid.UUID
	dir, binary, key             string
	echo, ingress                *net.TCPAddr
	panel                        *httptest.Server
	cmd                          *exec.Cmd
	proxy                        [2]net.Listener
	block, lose, offline, reject atomic.Bool
	rejected                     chan string
	paths                        sync.Map
	mu                           sync.Mutex
	posts                        map[string]int
	completions                  map[string]int
	routes                       map[string]int
	lost                         string
	load                         []int64
}

func nativeCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func nativeListen(t *testing.T) net.Listener {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	nativeCheck(t, err)
	t.Cleanup(func() { l.Close() })
	return l
}
func nativeWait(t *testing.T, what string, d time.Duration, f func() bool) {
	t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(80 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatal("timeout waiting for " + what)
}
func newNativeEdge(t *testing.T, binary string) *nativeEdge {
	f := newOrderFixture(t)
	h, c := accountingFixtureFromOrder(t, f)
	e := &nativeEdge{t: t, orderFixture: f, cred: c, id: uuid.New(), binary: binary, key: uuid.NewString(), rejected: make(chan string, 1), posts: map[string]int{}, completions: map[string]int{}, routes: map[string]int{}}
	encrypted, err := h.credentialCipher.Encrypt(e.key)
	nativeCheck(t, err)
	nativeCheck(t, h.db.Model(&model.Node{}).Where("id=?", c.NodeID).Updates(map[string]any{"node_credential": encrypted, "is_enabled": true, "lifecycle_status": "active", "address": "127.0.0.1"}).Error)
	e.dir, err = os.MkdirTemp("/tmp", "edge-")
	nativeCheck(t, err)
	t.Cleanup(func() { os.RemoveAll(e.dir) })
	echo := nativeListen(t)
	e.echo = echo.Addr().(*net.TCPAddr)
	go func() {
		for {
			conn, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); io.Copy(conn, conn) }()
		}
	}()
	l := nativeListen(t)
	e.ingress = l.Addr().(*net.TCPAddr)
	l.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/zero/control/ws", func(w http.ResponseWriter, r *http.Request) {
		if e.offline.Load() {
			w.WriteHeader(503)
			return
		}
		h.ZeroControlLinkWSHandler(w, r)
	})
	e.control = httptest.NewServer(mux)
	t.Cleanup(e.control.Close)
	mux = http.NewServeMux()
	mux.HandleFunc("/api/zero/events", e.receive)
	e.panel = httptest.NewTLSServer(mux)
	t.Cleanup(e.panel.Close)
	for i := range e.proxy {
		l := nativeListen(t)
		e.proxy[i] = l
		go func() {
			for {
				conn, err := l.Accept()
				if err != nil {
					return
				}
				go e.tunnel(i, conn)
			}
		}()
	}
	t.Cleanup(e.stop)
	return e
}
func (e *nativeEdge) tunnel(i int, conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	var buf [10]byte
	if _, err := io.ReadFull(conn, buf[:3]); err != nil || buf[0] != 5 {
		return
	}
	if i == 0 && e.block.Load() {
		return
	}
	conn.Write([]byte{5, 0})
	if _, err := io.ReadFull(conn, buf[:]); err != nil {
		return
	}
	target := e.panel.Listener.Addr().(*net.TCPAddr)
	if buf[1] != 1 || buf[3] != 1 || !net.IP(buf[4:8]).Equal(target.IP) || int(binary.BigEndian.Uint16(buf[8:])) != target.Port {
		e.t.Error("unexpected tunnel destination")
		return
	}
	upstream, err := net.DialTimeout("tcp", target.String(), time.Second)
	if err != nil {
		return
	}
	defer upstream.Close()
	addr := upstream.LocalAddr().String()
	e.paths.Store(addr, []string{"primary", "reserve"}[i])
	defer e.paths.Delete(addr)
	conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
	go io.Copy(upstream, conn)
	io.Copy(conn, upstream)
}
func (e *nativeEdge) receive(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	var event zeroEventEnvelope
	if err != nil || r.Method != "POST" || r.TLS == nil || r.Header.Get("Authorization") != "Bearer "+e.key || json.Unmarshal(raw, &event) != nil || event.EventID == "" || event.SourceID != fmt.Sprintf("node-%d", e.cred.NodeID) {
		e.t.Error("invalid native event")
		w.WriteHeader(400)
		return
	}
	route := "direct"
	if v, ok := e.paths.Load(r.RemoteAddr); ok {
		route = v.(string)
	}
	if event.EventType == "flow.completed" && e.reject.CompareAndSwap(true, false) {
		e.rejected <- event.EventID
		r.Header.Del("Authorization")
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	rec := httptest.NewRecorder()
	e.h.ZeroEventFairUseTelemetryHandler(rec, r)
	if r.Header.Get("Authorization") == "" {
		if rec.Code != 401 || route != "primary" {
			e.t.Error("missing authentication rejection on tunnel")
		}
		copyRecordedResponse(w, rec)
		return
	}
	if rec.Code/100 != 2 {
		e.t.Errorf("rejected %s: HTTP %d", event.EventType, rec.Code)
		w.WriteHeader(rec.Code)
		return
	}
	e.mu.Lock()
	e.posts[event.EventID]++
	e.routes[route]++
	if event.EventType == zero.DeviceLoadEvent {
		e.load = append(e.load, event.OccurredAtUnixMillis)
	}
	drop := false
	if event.EventType == "flow.completed" {
		e.completions[event.EventID]++
		if e.lose.CompareAndSwap(true, false) {
			e.lost = event.EventID
			drop = true
			e.block.Store(true)
		}
	}
	e.mu.Unlock()
	if drop {
		c, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			e.t.Error(err)
			return
		}
		c.Close()
		return
	}
	w.Header().Set("Connection", "close")
	copyRecordedResponse(w, rec)
}
func (e *nativeEdge) config(route string) []byte {
	t := e.t
	raw := fmt.Sprintf(`{"target":%q,"outbounds":[{"tag":"primary","protocol":{"type":"socks5","server":"127.0.0.1","port":%d}},{"tag":"reserve","protocol":{"type":"socks5","server":"127.0.0.1","port":%d}}]}`, route, e.proxy[0].Addr().(*net.TCPAddr).Port, e.proxy[1].Addr().(*net.TCPAddr).Port)
	pool, err := e.h.credentialCipher.Encrypt(raw)
	nativeCheck(t, err)
	snap := network.RuntimeConfigurationSnapshot{SiteURL: e.panel.URL, NodeConfig: `{"event_egress":{"mode":"direct"}}`}
	if route != "direct" {
		snap.NodeConfig = `{"event_egress":{"mode":"fixed_proxy","pool_id":5}}`
		snap.EventProxyPool = &network.RuntimeConfigurationProxyPool{ID: 5, Config: pool}
	}
	doc, _, err := (zero.RuntimeConfigurationRenderer{Cipher: e.h.credentialCipher}).Render(zero.RuntimeConfigurationRenderRequest{NodeID: e.cred.NodeID, APIKey: e.key, ControlLink: true, DeviceLoad: true, Now: time.Now(), Snapshot: snap})
	nativeCheck(t, err)
	var cfg map[string]any
	nativeCheck(t, json.Unmarshal(doc, &cfg))
	// Loopback only. Retain the rendered event subscription, headers and route.
	api := cfg["api"].(map[string]any)
	api["event_sinks"].([]any)[0].(map[string]any)["allow_insecure"] = true
	connect := api["control"].(map[string]any)["connect"].(map[string]any)
	connect["urls"] = []string{"ws://" + e.control.Listener.Addr().String() + "/api/zero/control/ws"}
	connect["allow_insecure"] = true
	api["outbox_path"] = e.dir + "/out"
	api["dead_letter_path"] = e.dir + "/dead"
	api["dispatcher"] = map[string]any{"retry_initial_delay_ms": 400, "retry_max_delay_ms": 1000, "outbox_min_free_bytes": 1, "outbox_min_free_percent": 1}
	cfg["inbounds"] = []any{map[string]any{"tag": fmt.Sprintf("endpoint-%d", e.cred.ProtocolEndpointID), "listen": map[string]any{"address": "127.0.0.1", "port": e.ingress.Port}, "protocol": map[string]any{"type": "vless", "users": []any{map[string]any{"id": e.id.String(), "principal_key": e.cred.PrincipalKey}}}}}
	doc, err = json.Marshal(cfg)
	nativeCheck(t, err)
	return doc
}
func (e *nativeEdge) start() {
	t := e.t
	nativeCheck(t, os.WriteFile(e.dir+"/config", e.config("primary"), 0600))
	e.cmd = exec.Command(e.binary, "run", "--control-socket", e.dir+"/ipc", e.dir+"/config")
	e.cmd.Dir = e.dir
	nativeCheck(t, e.cmd.Start())
	nativeWait(t, "reverse control", 15*time.Second, func() bool { return e.h.controlLinkHub().Get(e.cred.NodeID) != nil })
}
func (e *nativeEdge) stop() {
	if e.cmd != nil {
		e.cmd.Process.Kill()
		e.cmd.Wait()
		e.cmd = nil
	}
}
func (e *nativeEdge) client() (*zero.ControlClient, net.Conn) {
	conn, err := net.DialTimeout("unix", e.dir+"/ipc", time.Second)
	nativeCheck(e.t, err)
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	return zero.NewControlClient(conn), conn
}
func (e *nativeEdge) apply(target string) {
	cfg := e.config(target)
	client, conn := e.client()
	defer conn.Close()
	nativeCheck(e.t, client.ValidateConfigContext(e.t.Context(), cfg))
	result, err := client.ApplyConfigContext(e.t.Context(), cfg)
	nativeCheck(e.t, err)
	if !result.Committed || result.RetirementUnconfirmed {
		e.t.Fatal("unconfirmed application")
	}
}

// The reverse link can register before Zero has bound the data listener.
// Do not retry a business operation or create an unaccounted probe flow.
func (e *nativeEdge) waitForBusinessListener() {
	nativeWait(e.t, "VLESS listener", 15*time.Second, func() bool {
		session := e.h.controlLinkHub().Get(e.cred.NodeID)
		if session == nil {
			return false
		}
		health, err := session.Client().HealthContext(e.t.Context())
		return err == nil && len(health.InboundListeners) == 1 && health.InboundListeners[0].IsListeningReady()
	})
}

func (e *nativeEdge) open() net.Conn {
	c, err := net.DialTimeout("tcp", e.ingress.String(), 3*time.Second)
	nativeCheck(e.t, err)
	e.t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(5 * time.Second))
	p := e.echo.Port
	req := append([]byte{0}, e.id[:]...)
	req = append(req, 0, 1, byte(p>>8), byte(p), 1, 127, 0, 0, 1, 'x')
	_, err = c.Write(req)
	nativeCheck(e.t, err)
	var reply [3]byte
	_, err = io.ReadFull(c, reply[:])
	nativeCheck(e.t, err)
	if reply != [3]byte{0, 0, 'x'} {
		e.t.Fatal("incorrect VLESS echo")
	}
	return c
}
func (e *nativeEdge) flows() nodeFlowsResponse {
	req := httptest.NewRequest("GET", fmt.Sprintf("/api/v1/nodes/%d/flows?limit=100&no_ssh=true", e.cred.NodeID), nil)
	req.Header.Set("Authorization", "Bearer "+e.token)
	rec := httptest.NewRecorder()
	e.h.NodeFlowsHandler(rec, req)
	var body struct{ Data nodeFlowsResponse }
	nativeCheck(e.t, json.Unmarshal(rec.Body.Bytes(), &body))
	if rec.Code != 200 || bytes.Contains(rec.Body.Bytes(), []byte(e.cred.PrincipalKey)) {
		e.t.Fatal("flow response status or redaction", rec.Code)
	}
	return body.Data
}
func (e *nativeEdge) delivery() zero.EventDelivery {
	client, conn := e.client()
	defer conn.Close()
	d, err := client.EventDelivery(e.t.Context())
	nativeCheck(e.t, err)
	if d.Count == nil || d.Unknown {
		e.t.Fatal("no queue evidence")
	}
	return d
}
func (e *nativeEdge) waitEmpty(route string, completed int) {
	nativeWait(e.t, "drain "+route, 40*time.Second, func() bool {
		d := e.delivery()
		e.mu.Lock()
		defer e.mu.Unlock()
		return *d.Count == 0 && d.ActualEgress == route && d.LastSuccess != nil && d.Fallback != nil && !*d.Fallback && len(e.completions) == completed
	})
}
func TestNativeEventReplay(t *testing.T) {
	binary := os.Getenv("ZERO_NATIVE_TEST_BINARY")
	if binary == "" {
		t.Skip("set ZERO_NATIVE_TEST_BINARY")
	}
	e := newNativeEdge(t, binary)
	e.start()
	e.waitEmpty("pool-5/primary", 0)
	e.lose.Store(true)
	e.open().Close()
	nativeWait(t, "lost completion acknowledgement", 10*time.Second, func() bool { e.mu.Lock(); defer e.mu.Unlock(); return e.lost != "" })
	nativeWait(t, "durable unacknowledged completion", 5*time.Second, func() bool { return *e.delivery().Count > 0 })
	e.stop()
	nativeWait(t, "closed reverse control", 5*time.Second, func() bool { return e.h.controlLinkHub().Get(e.cred.NodeID) == nil })
	e.start()
	e.block.Store(false)
	e.waitEmpty("pool-5/primary", 1)
	e.reconcile(1)
	e.mu.Lock()
	defer e.mu.Unlock()
	t.Logf("lost ID %s attempts=%d routes=%v", e.lost, e.completions[e.lost], e.routes)
	if e.completions[e.lost] != 2 || len(e.routes) != 1 || e.routes["primary"] == 0 {
		t.Fatal("bad replay or unexpected path")
	}
}

// Fault control: the outbox can ACK a terminal failure. The receipt and
// dead-letter checks must distinguish that from successful settlement.
func TestNativeEventDeadLetter(t *testing.T) {
	bin := os.Getenv("ZERO_NATIVE_TEST_BINARY")
	if bin == "" {
		t.Skip("set ZERO_NATIVE_TEST_BINARY")
	}
	e := newNativeEdge(t, bin)
	e.start()
	e.waitEmpty("pool-5/primary", 0)
	e.reject.Store(true)
	e.open().Close()
	var id string
	select {
	case id = <-e.rejected:
	case <-time.After(10 * time.Second):
		t.Fatal("completion not received")
	}
	nativeWait(t, "dead-letter and terminal ACK", 8*time.Second, func() bool {
		raw, _ := os.ReadFile(e.dir + "/dead")
		var row struct {
			Event zeroEventEnvelope `json:"original_event"`
		}
		return json.Unmarshal(raw, &row) == nil && row.Event.EventID == id && e.window().ack[id] && *e.delivery().Count == 0
	})
	assertAccountingTotal(t, e.h, e.cred.SubscriptionID, 0, subStatusActive)
	var receipts int64
	nativeCheck(t, e.h.db.Model(&model.MeteringReportReceipt{}).Count(&receipts).Error)
	if receipts != 0 {
		t.Fatal("rejected event billed")
	}
	t.Log("HTTP 401 dead-letter matched terminal ACK; receipts=0")
}

// A deliberately asymmetric transfer catches byte/bit conversion and swapped
// directions. Compare a live UI response with its actual kernel counters.
func TestNativeFlowDirections(t *testing.T) {
	bin := os.Getenv("ZERO_NATIVE_TEST_BINARY")
	if bin == "" {
		t.Skip("set ZERO_NATIVE_TEST_BINARY")
	}
	e := newNativeEdge(t, bin)
	l := nativeListen(t)
	e.echo = l.Addr().(*net.TCPAddr)
	const size = 32768
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(12 * time.Second))
		io.CopyN(c, c, 1)
		if _, err = io.CopyN(io.Discard, c, size); err == nil {
			c.Write(make([]byte, 2*size))
		}
		io.Copy(io.Discard, c)
	}()
	e.start()
	e.waitForBusinessListener()
	c := e.open()
	_, err := c.Write(make([]byte, size))
	nativeCheck(t, err)
	_, err = io.ReadFull(c, make([]byte, 2*size))
	nativeCheck(t, err)
	time.Sleep(1100 * time.Millisecond)
	v := e.flows()
	if len(v.ActiveFlows) != 1 || v.Stats == nil {
		t.Fatal("expected one live connection")
	}
	row := v.ActiveFlows[0]
	rate := row.Throughput
	if rate == nil || rate.Upload == nil || rate.Download == nil || rate.SampledAt == nil || row.StartedAtUnixMS == nil || row.Traffic == nil || row.Traffic.BytesUp != size+1 || row.Traffic.BytesDown != 2*size+1 {
		t.Fatal("missing sample or unexpected byte totals")
	}
	up, down := *rate.Upload, *rate.Download
	if up == 0 || down < 2*up-2 || down > 2*up+2 || up > size+1 {
		t.Fatal("wrong rate units or direction", up, down)
	}
	t.Logf("kernel B/s up=%d down=%d, bytes=%d/%d, observed after %dms", up, down, row.Traffic.BytesUp, row.Traffic.BytesDown, *rate.SampledAt-*row.StartedAtUnixMS)
	c.Close()
	e.waitEmpty("pool-5/primary", 1)
	assertAccountingTotal(t, e.h, e.cred.SubscriptionID, 3*size+2, subStatusActive)
}
