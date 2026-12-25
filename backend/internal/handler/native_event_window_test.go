//go:build unix

package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
)

// Count unique journal IDs, not retry puts, volatile samples or HTTP attempts.
// Keep this bounded run below the kernel's 1024-frame compaction floor.
type nativeWindow struct {
	put, ack map[string]bool
	oldest   int64
}

func (e *nativeEdge) window() nativeWindow {
	raw, err := os.ReadFile(e.dir + "/out")
	nativeCheck(e.t, err)
	w := nativeWindow{put: map[string]bool{}, ack: map[string]bool{}}
	times := map[string]int64{}
	for _, line := range bytes.Split(raw[:bytes.LastIndexByte(raw, '\n')+1], []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var row struct {
			Op       string
			ID       string `json:"event_id"`
			Delivery struct{ Event zeroEventEnvelope }
		}
		nativeCheck(e.t, json.Unmarshal(line, &row))
		switch row.Op {
		case "put":
			ev := row.Delivery.Event
			if ev.EventID == "" {
				e.t.Fatal("missing journal ID")
			}
			w.put[ev.EventID] = true
			times[ev.EventID] = ev.OccurredAtUnixMillis
		case "ack":
			if row.ID == "" || !w.put[row.ID] || w.ack[row.ID] {
				e.t.Fatal("missing or repeated ACK", row.ID)
			}
			w.ack[row.ID] = true
		default:
			e.t.Fatal("unknown journal record")
		}
	}
	for id, at := range times {
		if !w.ack[id] && (w.oldest == 0 || at < w.oldest) {
			w.oldest = at
		}
	}
	return w
}
func (e *nativeEdge) reconcile(n int) {
	t := e.t
	w := e.window()
	if len(w.put) < 2*n || len(w.put) != len(w.ack) {
		t.Fatal("durable accounting gap", len(w.put), len(w.ack))
	}
	if raw, err := os.ReadFile(e.dir + "/dead"); len(raw) > 0 || err != nil && !os.IsNotExist(err) {
		t.Fatal("nonempty or unreadable dead letters")
	}
	var result struct {
		Sinks []struct {
			Gaps uint64 `json:"replay_gaps"`
		}
	}
	client, conn := e.client()
	defer conn.Close()
	nativeCheck(t, client.Query("sinks", struct{}{}, &result))
	if len(result.Sinks) != 1 || result.Sinks[0].Gaps != 0 {
		t.Fatal("sink replay gap")
	}
	var records []model.TrafficRecord
	nativeCheck(t, e.h.db.Find(&records).Error)
	e.mu.Lock()
	defer e.mu.Unlock()
	for id := range w.put {
		if e.posts[id] == 0 {
			t.Fatal("ACK without accepted HTTPS POST", id)
		}
	}
	var receipts []model.MeteringReportReceipt
	nativeCheck(t, e.h.db.Find(&receipts).Error)
	if len(receipts) != n || len(e.completions) != n {
		t.Fatal("unexpected business or management billing", len(receipts), len(e.completions), n)
	}
	var used, raw, reports int64
	ledger := map[uint]bool{}
	for _, r := range records {
		if r.SubscriptionID != e.cred.SubscriptionID {
			t.Fatal("unrelated subscription")
		}
		ledger[r.ID] = true
		used += r.UsedBytes
		raw += r.RawBytes
		reports += r.RecordCount
	}
	for _, r := range receipts {
		if !w.ack[r.ReportID] || e.completions[r.ReportID] == 0 || !ledger[r.TrafficRecordID] || r.ProtocolEndpointID != e.cred.ProtocolEndpointID {
			t.Fatal("receipt mismatch", r.ReportID)
		}
	}
	if reports != int64(n) || raw != int64(n)*2 || used != raw {
		t.Fatalf("unexpected ledger reports=%d raw=%d used=%d", reports, raw, used)
	}
	assertAccountingTotal(t, e.h, e.cred.SubscriptionID, used, subStatusActive)
	t.Logf("durable IDs=%d accepted and ACKed, replay gaps=0 dead=0, routes=%v completed=%d billed=%d", len(w.put), e.routes, n, used)
}
func TestNativeDualIngress(t *testing.T) {
	bin := os.Getenv("ZERO_NATIVE_TEST_BINARY")
	if bin == "" {
		t.Skip("set ZERO_NATIVE_TEST_BINARY")
	}
	edges := []*nativeEdge{newNativeEdge(t, bin), newNativeEdge(t, bin)}
	a, b := edges[0], edges[1]
	for _, e := range edges {
		e.start()
		e.waitEmpty("pool-5/primary", 0)
		e.block.Store(true)
	}
	const burst = 24
	for range burst {
		for _, e := range edges {
			e.open().Close()
		}
	}
	for _, e := range edges {
		nativeWait(t, "blocked durable backlog", 12*time.Second, func() bool {
			w := e.window()
			if len(w.put)-len(w.ack) < burst*2 {
				return false
			}
			d := e.h.controlLinkHub().eventDelivery(t.Context(), e.cred.NodeID)
			return !d.Unknown && d.Count != nil && *d.Count >= burst*2 && d.OldestMS != nil
		})
		if e.flows().Source != "control_link" {
			t.Fatal("missing control")
		}
	}
	previous := []nativeWindow{a.window(), b.window()}
	start := time.Now()
	sample := func(label string) {
		now := time.Now()
		for i, e := range edges {
			w := e.window()
			arrivals, confirmed := len(w.put)-len(previous[i].put), len(w.ack)-len(previous[i].ack)
			elapsed := now.Sub(start).Seconds()
			age := int64(0)
			if w.oldest != 0 {
				age = now.UnixMilli() - w.oldest
			}
			t.Logf("%s %c %.3fs new=%d (%.2f/s) ack=%d (%.2f/s) pending=%d oldest_ms=%d", label, 'A'+i, elapsed, arrivals, float64(arrivals)/elapsed, confirmed, float64(confirmed)/elapsed, len(w.put)-len(w.ack), age)
			if arrivals < 0 || confirmed < 0 {
				t.Fatal("journal changed generation")
			}
			if label == "switch" && i == 1 && confirmed != 0 {
				t.Fatal("blocked control bypass")
			}
			if label == "switch" && i == 0 && len(previous[i].put) > len(previous[i].ack) && confirmed <= arrivals {
				t.Fatal("no net drain")
			}
			previous[i] = w
		}
		start = now
	}
	time.Sleep(time.Second)
	sample("blocked")
	a.apply("reserve")
	count := burst
	for range 3 {
		for _, e := range edges {
			e.open().Close()
		}
		count++
		time.Sleep(time.Second)
		sample("switch")
	}
	a.waitEmpty("pool-5/reserve", count)
	b.block.Store(false)
	b.waitEmpty("pool-5/primary", count)
	sample("recovery")
	for _, e := range edges {
		e.reconcile(count)
	}
	if os.Getenv("ZERO_NATIVE_LOAD_WINDOW") == "1" {
		observeNativeLoads(t, edges)
		a.reconcile(count)
		b.reconcile(count)
	} else {
		t.Log("load observation disabled; set ZERO_NATIVE_LOAD_WINDOW=1")
	}
	a.apply("direct")
	a.open().Close()
	a.waitEmpty("direct", count+1)
	a.reconcile(count + 1)
	a.mu.Lock()
	good := a.routes["reserve"] >= burst*2 && a.routes["direct"] >= 2
	a.mu.Unlock()
	if !good {
		t.Fatal("missing tunnel or direct rollback POST")
	}
}
func observeNativeLoads(t *testing.T, edges []*nativeEdge) {
	// At normal 30-second cadence, sample wall age from persisted rows for
	// longer than the two-minute freshness target, not just at receipt time.
	since := time.Now()
	latest := [2]int64{}
	maxima := [2]int64{}
	samples := [2]int{}
	for time.Since(since) < 135*time.Second {
		for i, e := range edges {
			var row model.NodeDeviceLoadMinute
			err := e.h.db.Where("node_id = ?", e.cred.NodeID).Order("sampled_at_ms desc").Limit(1).Find(&row).Error
			nativeCheck(t, err)
			if row.SampledAtMS <= since.UnixMilli() {
				continue
			}
			age := time.Now().UnixMilli() - row.SampledAtMS
			if age < 0 || age > 120000 {
				t.Fatal("stale load", i, age)
			}
			maxima[i] = max(maxima[i], age)
			if latest[i] != row.SampledAtMS {
				latest[i] = row.SampledAtMS
				samples[i]++
				e.mu.Lock()
				accepted := false
				for _, stamp := range e.load {
					if stamp == latest[i] {
						accepted = true
					}
				}
				e.mu.Unlock()
				if !accepted {
					t.Fatal("load row lacks matching event")
				}
				t.Logf("load %c persisted age=%dms", 'A'+i, age)
			}
		}
		time.Sleep(time.Second)
	}
	t.Logf("135s persisted load samples=%v max age ms=%v", samples, maxima)
	if samples[0] < 4 || samples[1] < 4 {
		t.Fatal("insufficient load evidence")
	}
}
func TestNativeFlowWindow(t *testing.T) {
	bin := os.Getenv("ZERO_NATIVE_TEST_BINARY")
	if bin == "" {
		t.Skip("set ZERO_NATIVE_TEST_BINARY")
	}
	e := newNativeEdge(t, bin)
	e.start()
	e.waitForBusinessListener()
	var conns []net.Conn
	for range 101 {
		conns = append(conns, e.open())
	}
	time.Sleep(1100 * time.Millisecond)
	var principals struct {
		Principals []struct {
			Devices  int `json:"unique_devices"`
			Sessions int `json:"active_sessions"`
		}
	}
	client, conn := e.client()
	defer conn.Close()
	nativeCheck(t, client.Query("principals", struct{}{}, &principals))
	if len(principals.Principals) != 1 || principals.Principals[0].Sessions != 101 || principals.Principals[0].Devices != 1 {
		t.Fatal("source IP accounting", principals)
	}
	view := e.flows()
	if view.Stats == nil || view.Stats.Active == nil || *view.Stats.Active != 101 || len(view.ActiveFlows) != 100 || view.SubscriptionCounts == nil || (*view.SubscriptionCounts)[e.cred.SubscriptionID] != 101 {
		t.Fatalf("bad snapshot source=%s errors=%v stats=%+v details=%d counts=%v unresolved=%d", view.Source, view.Failed, view.Stats, len(view.ActiveFlows), view.SubscriptionCounts, view.Unresolved)
	}
	for _, row := range view.ActiveFlows {
		if row.Identity.SubscriptionID == nil || *row.Identity.SubscriptionID != e.cred.SubscriptionID || row.Throughput == nil || row.Throughput.Upload == nil || row.Throughput.Download == nil {
			t.Fatal("broken identity or rate", row.Identity.Status)
		}
	}
	t.Logf("sessions=101 devices=1 subscription=101 details=100, control=%s", view.Source)
	for _, c := range conns {
		c.Close()
	}
	e.waitEmpty("pool-5/primary", 101)
	e.offline.Store(true)
	hub := e.h.controlLinkHub()
	hub.Disconnect(e.cred.NodeID)
	nativeWait(t, "control offline", 5*time.Second, func() bool { return hub.Get(e.cred.NodeID) == nil })
	after := time.Now().Truncate(time.Millisecond)
	e.open().Close()
	e.waitEmpty("pool-5/primary", 102)
	cached := e.flows()
	if cached.Source != "event_cache" || cached.LastEvent == nil || cached.LastEvent.Before(after) || cached.ControlOnline || cached.Stats != nil || cached.SubscriptionCounts != nil || len(cached.RecentFlows) == 0 {
		t.Fatal(fmt.Sprintf("invalid offline snapshot %s last=%v", cached.Source, cached.LastEvent))
	}
	e.reconcile(102)
}
