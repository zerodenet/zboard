package handler

import (
	"context"
	"errors"
	"testing"
	"time"

	networkcap "github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestPublicationDoesNotInferControlLinkFromOtherCapabilities(t *testing.T) {
	h := &handlers{}
	hub := h.controlLinkHub()
	node := model.Node{ID: 1}
	probe, err := parseKernelProbe("ZBOARD_OS=linux\nZBOARD_ARCH=amd64\nZBOARD_LIBC=gnu\nZBOARD_SYSTEMD=1\nZBOARD_INSTALLED=1\nZBOARD_VERSION=0.0.2\nZBOARD_BINARY_SHA=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\nZBOARD_TCP_HALF_CLOSE_TARGET=0\n")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if enabled, _ := h.controlLinkForPublication(node, probe); enabled {
			t.Error("publication inferred a control link from a half-close probe")
		}
		if !h.tcpHalfCloseProbeTargetSuppressed(node, probe) {
			t.Fatal("unsupported target was enabled")
		}
	}
	sha := probe.BinarySHA256
	if _, known := hub.Capability(1, sha); known {
		t.Fatal("unknown control link became known")
	}
	hub.SetCapability(1, sha, false)
	hub.SetDiagnosticTCPHalfCloseCapability(1, sha, true)
	if yes, known := hub.Capability(1, sha); !known || yes {
		t.Fatal("lost explicit negative")
	}
	hub.SetDetourCapability(1, "new", true)
	if _, known := hub.Capability(1, "new"); known {
		t.Fatal("detour implied control link")
	}
	if _, known := hub.DiagnosticTCPHalfCloseCapability(1, "new"); known {
		t.Fatal("stale binary capabilities")
	}
	hub.SetDiagnosticTCPHalfCloseCapability(1, "new", true)
	hub.SetCapability(1, "new", true)
	if yes, known := hub.DiagnosticTCPHalfCloseCapability(1, "new"); !known || !yes {
		t.Fatal("lost same-binary half-close capability")
	}
	if yes, known := hub.Capability(1, "new"); !known || !yes {
		t.Fatal("lost explicit positive")
	}
}

func TestExternalProbeInterruptedBatchPreservesEvidence(t *testing.T) {
	h := &handlers{}
	hub := h.controlLinkHub()
	node := model.Node{ID: 1, Address: "node.example"}
	targets := []networkcap.NodeDiagnosticEndpoint{{NodeID: 1, Port: 443, Transport: "tcp"}, {NodeID: 1, Port: 444, Transport: "tcp"}, {NodeID: 1, Port: 445, Transport: "tcp"}}
	now := time.Now().UTC()
	fresh := func(at time.Time) nodeDiagnosticSnapshot {
		s := newNodeDiagnosticSnapshotFromTargets(1, targets, at)
		s.host = node.Address
		for i := range s.Protocols {
			s.Protocols[i].Status = nodeDiagnosticHealthy
		}
		return s
	}
	prior := fresh(now.Add(-time.Minute))
	for i, status := range []string{"failed", "reachable", "failed"} {
		prior.Protocols[i].ExternalProbe = &nodeExternalProbeResult{Status: status, CheckedAt: prior.CheckedAt}
	}
	hub.RecordDiagnostic(&prior, zeroControlLinkStatus{}, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	h.externalTCPProbe = func(ctx context.Context, _ string, _ int) (time.Duration, error) {
		calls++
		if calls == 1 {
			return time.Millisecond, nil
		}
		cancel()
		return 0, ctx.Err()
	}
	s := fresh(now)
	h.runNodeDiagnosticExternalProbes(ctx, node, targets, &s, now)
	if calls != 2 || s.ExternalProbe.ReachableCount != 1 || s.ExternalProbe.SkippedCount != 2 || s.ExternalProbe.FailedCount != 0 {
		t.Fatalf("calls=%d summary=%+v", calls, s.ExternalProbe)
	}
	for _, p := range s.Protocols[1:] {
		if p.Status != nodeDiagnosticHealthy || p.ExternalProbe.Status != nodeDiagnosticSkipped || p.ExternalProbe.Reason != "request_canceled" {
			t.Fatalf("%+v", p)
		}
	}
	hub.RecordDiagnostic(&s, zeroControlLinkStatus{}, true)
	cached, cache := hub.diagnosticEvidence(1, node.Address)
	// A new request reports its own skips. The persistent node view must
	// still show a known failure until a new measurement supersedes it.
	health := synthesizeNodeRuntimeHealthWithContext(1, targets, zeroControlLinkStatus{}, cached, cache, now)
	if health == nil || health.ExternalProbe == nil || health.ExternalProbe.FailedCount != 1 || health.ExternalProbe.ReachableCount != 2 || s.ExternalProbe.SkippedCount != 2 {
		t.Fatalf("lost evidence in node view: %+v", health)
	}
	for i, status := range []string{"reachable", "reachable", "failed"} {
		got := cache.byTarget[probeTarget(targets[i])]
		if got.Status != status || got.CheckedAt == nil || (i > 0 && !got.CheckedAt.Equal(*prior.CheckedAt)) {
			t.Fatalf("target %d: %+v", i, got)
		}
	}
	expired, stop := context.WithDeadline(context.Background(), now.Add(-time.Second))
	defer stop()
	s = fresh(now)
	h.runNodeDiagnosticExternalProbes(expired, node, targets, &s, now)
	if calls != 2 || s.ExternalProbe.SkippedCount != 3 || s.ExternalProbe.Status != nodeDiagnosticSkipped || s.Protocols[0].ExternalProbe.Reason != "budget_exhausted" {
		t.Fatalf("expired: %+v", s.ExternalProbe)
	}
	for _, err := range []error{context.DeadlineExceeded, errors.New("refused")} {
		h.externalTCPProbe = func(context.Context, string, int) (time.Duration, error) { return 0, err }
		s = fresh(now)
		h.runNodeDiagnosticExternalProbes(context.Background(), node, targets, &s, now)
		if s.ExternalProbe.FailedCount != 3 || s.Protocols[0].Reason != "external_probe_failed" {
			t.Fatalf("lost actual dial failure: %+v", s.ExternalProbe)
		}
	}
}
