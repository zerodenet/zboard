package handler

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestZeroStatsProjectionAcceptsIdleNode(t *testing.T) {
	stats, err := parseZeroStatsProjection(json.RawMessage(`{"active_sessions":0,"bytes_up":0,"bytes_down":0}`))
	if err != nil {
		t.Fatalf("idle stats must remain a valid online telemetry sample: %v", err)
	}
	if stats.ActiveSessions != 0 || stats.BytesUp != 0 || stats.BytesDown != 0 {
		t.Fatalf("unexpected idle stats projection: %+v", stats)
	}
}

type connectorWarningPreparerStub struct {
	rollbackCalls int
	installCalls  int
}

func (s *connectorWarningPreparerStub) PrepareKernelReconciliation(context.Context, uint) (network.PreparedKernelReconciliation, error) {
	return s, nil
}

func (s *connectorWarningPreparerStub) KernelPolicy() network.KernelPolicy {
	return network.ZeroKernelPolicy{}
}

func (s *connectorWarningPreparerStub) Probe(context.Context) (network.KernelProbe, error) {
	return network.KernelProbe{
		Implementation:  network.KernelImplementationZero,
		OperatingSystem: "debian 13",
		Architecture:    "x86_64",
		Libc:            "glibc 2.38",
		Systemd:         true,
		Installed:       false,
	}, nil
}

func (s *connectorWarningPreparerStub) ResolveRelease(_ context.Context, _ network.KernelProbe, version string) (network.PreparedKernelRelease, error) {
	return &connectorWarningReleaseStub{parent: s, version: version}, nil
}

type connectorWarningReleaseStub struct {
	parent  *connectorWarningPreparerStub
	version string
}

func (r *connectorWarningReleaseStub) Descriptor() network.KernelRelease {
	return network.KernelRelease{
		Version:        r.version,
		ArtifactURL:    "managed://zero-linux-x86_64-musl.tar.gz",
		ArtifactSHA256: strings.Repeat("a", 64),
		ArtifactSize:   1024,
	}
}

func (r *connectorWarningReleaseStub) PrepareTrafficCredential(context.Context) (*network.KernelEncryptedCredential, error) {
	return nil, nil
}

func (r *connectorWarningReleaseStub) PrepareActivation(context.Context) (network.PreparedKernelActivation, error) {
	return &connectorWarningActivationStub{parent: r.parent, version: r.version}, nil
}

type connectorWarningActivationStub struct {
	parent  *connectorWarningPreparerStub
	version string
}

func (a *connectorWarningActivationStub) ConfigSHA256() string { return strings.Repeat("c", 64) }
func (a *connectorWarningActivationStub) ConnectorCredential() (network.KernelEncryptedCredential, bool) {
	return network.KernelEncryptedCredential{}, false
}
func (a *connectorWarningActivationStub) ConnectorSnapshot() network.KernelConnectorSnapshot {
	return network.KernelConnectorSnapshot{}
}
func (a *connectorWarningActivationStub) Materialize(context.Context) (network.PreparedKernelMaterialization, error) {
	return &connectorWarningMaterializationStub{parent: a.parent}, nil
}
func (a *connectorWarningActivationStub) Verify(context.Context, string) (network.KernelProbe, error) {
	return network.KernelProbe{
		Implementation:  network.KernelImplementationZero,
		OperatingSystem: "debian 13",
		Architecture:    "x86_64",
		Libc:            "glibc 2.38",
		Systemd:         true,
		Installed:       true,
		Version:         a.version,
		BinarySHA256:    strings.Repeat("b", 64),
		ConfigSHA256:    strings.Repeat("c", 64),
		ServiceStatus:   "active",
		ControlStatus:   "healthy",
		SSHVerified:     true,
	}, nil
}
func (a *connectorWarningActivationStub) WaitConnector(context.Context, time.Time) (time.Time, error) {
	return time.Time{}, errors.New("connector activity timed out while systemd and control-socket are healthy")
}
func (a *connectorWarningActivationStub) InvalidateConnectorCredential() {}

type connectorWarningMaterializationStub struct {
	parent *connectorWarningPreparerStub
}

func (m *connectorWarningMaterializationStub) BinarySHA256() string { return strings.Repeat("b", 64) }
func (m *connectorWarningMaterializationStub) Install(context.Context, uint) error {
	m.parent.installCalls++
	return nil
}
func (m *connectorWarningMaterializationStub) Rollback(context.Context, uint) error {
	m.parent.rollbackCalls++
	return nil
}

// TestKernelReadinessDoesNotRollbackForMissingConnectorActivity verifies via
// real KernelReconciliation execution that a locally healthy Zero generation
// is NOT rolled back when Connector activity is not yet observable; instead it
// completes with ConnectorVerified=false and preserves the independent warning.
func TestKernelReadinessDoesNotRollbackForMissingConnectorActivity(t *testing.T) {
	f := newOrderFixture(t)
	h := f.h
	node := model.Node{
		Name:            "connector-readiness-behavioral",
		Region:          "SG",
		Address:         "203.0.113.88",
		Config:          "{}",
		IsEnabled:       true,
		LifecycleStatus: "active",
	}
	if err := h.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}

	stub := &connectorWarningPreparerStub{}
	result, err := h.services.KernelReconciliation(stub).Reconcile(t.Context(), network.KernelReconciliationRequest{
		NodeID:  node.ID,
		ActorID: 1,
		Version: "0.0.3",
	})
	if err != nil {
		t.Fatalf("missing Connector activity must not fail or roll back a healthy Zero generation: %v", err)
	}
	if stub.installCalls != 1 {
		t.Fatalf("expected 1 install call, got %d", stub.installCalls)
	}
	if stub.rollbackCalls != 0 {
		t.Fatalf("Connector observation failure must NEVER trigger rollback (got %d rollback calls)", stub.rollbackCalls)
	}
	if !result.Changed || result.Operation.Status != "succeeded" {
		t.Fatalf("expected succeeded changed reconciliation result, got: %+v", result)
	}
	if result.ConnectorVerified {
		t.Fatal("expected ConnectorVerified=false when WaitConnector returned an error")
	}
	if !strings.Contains(result.ConnectorWarning, "connector activity timed out") {
		t.Fatalf("expected independent ConnectorWarning to be recorded, got %q", result.ConnectorWarning)
	}
}

func TestManagedZeroOnboardingInitializesCompatibilityTrafficCredential(t *testing.T) {
	payload, err := os.ReadFile("kernel_automation.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), `PrepareTrafficCredential`) || !strings.Contains(string(payload), `prepareNodeTrafficReportCredential`) {
		t.Fatal("managed Zero adapter must prepare the node traffic-report credential")
	}
	capabilitySource, err := os.ReadFile("../capabilities/network/kernel_reconciliation.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(capabilitySource), `s.State.EnsureTrafficCredential`) {
		t.Fatal("kernel reconciliation capability must own traffic credential persistence order")
	}
	credentialSource, err := os.ReadFile("kernel_traffic_credential.go")
	if err != nil {
		t.Fatal(err)
	}
	source := string(credentialSource)
	for _, expected := range []string{
		`node.TrafficSecret != "" || node.TrafficSecretRevokedAt != nil`,
		`&network.KernelEncryptedCredential{Ciphertext: encrypted, Prefix: prefix}`,
	} {
		if !strings.Contains(source, expected) {
			t.Fatalf("traffic credential bootstrap policy is incomplete: missing %q", expected)
		}
	}
}
