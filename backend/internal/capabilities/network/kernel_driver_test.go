package network

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestKernelVersionOrderingZeroVsGenericAndUnparseable(t *testing.T) {
	zeroPolicy := ZeroKernelPolicy{}
	if got := zeroPolicy.CompareVersions("0.0.4", "0.0.3"); got != KernelVersionOlder {
		t.Fatalf("Zero must preserve 0.0.4 -> 0.0.3 historical migration as older/upgrade, got %v", got)
	}
	if got := zeroPolicy.CompareVersions("custom-build", "0.0.3"); got != KernelVersionIncomparable {
		t.Fatalf("unparseable Zero version must be incomparable (not equal), got %v", got)
	}
	if action := zeroPolicy.ClassifyAction(KernelProbe{
		Installed: true, Version: "custom-build", BinarySHA256: "sha", ConfigSHA256: "cfg", ServiceStatus: "active", ControlStatus: "healthy",
	}, "0.0.3", "sha", "cfg"); action != "manual_review" {
		t.Fatalf("unparseable installed version must classify as manual_review, got %q", action)
	}

	generic := GenericFileSSHPolicy{Name: "sing-box"}
	if got := generic.CompareVersions("0.0.4", "0.0.3"); got != KernelVersionNewer {
		t.Fatalf("non-Zero kernel must NOT apply Zero 0.0.4 -> 0.0.3 override; expected newer/downgrade, got %v", got)
	}
	if got := generic.CompareVersions("1.11.0-beta.2", "1.11.0"); got != KernelVersionOlder {
		t.Fatalf("expected prerelease older than release, got %v", got)
	}
	if got := generic.CompareVersions("1.11.0", "bad-ver"); got != KernelVersionIncomparable {
		t.Fatalf("expected incomparable for unparseable target, got %v", got)
	}
}

func TestGenericFileSSHProbeDistinguishesControlNotSupportedVsDegraded(t *testing.T) {
	policy := GenericFileSSHPolicy{Name: "xray", SupportedArches: []string{"amd64", "arm64"}, RequireSystemd: false}

	// arm64 without systemd is supported for this external kernel.
	if got := policy.AssessProbe(KernelProbe{Implementation: "xray", Architecture: "aarch64", Systemd: false, Installed: false}, true); got.Status != "not_installed" || got.RecommendedAction != "install" {
		t.Fatalf("expected not_installed/install for arm64 non-systemd xray, got %+v", got)
	}
	// Unsupported architecture is flagged unsupported.
	if got := policy.AssessProbe(KernelProbe{Implementation: "xray", Architecture: "mips", Installed: false}, true); got.Status != "unsupported" {
		t.Fatalf("expected unsupported for mips, got %+v", got)
	}
	// Active service with no control plane (not_supported / empty) is HEALTHY, not degraded!
	if got := policy.AssessProbe(KernelProbe{Implementation: "xray", Installed: true, ServiceStatus: "active", ControlStatus: "not_supported"}, true); got.Status != "healthy" {
		t.Fatalf("expected healthy for active file+SSH kernel without control socket, got %+v", got)
	}
	// Explicit control failure IS degraded.
	if got := policy.AssessProbe(KernelProbe{Implementation: "xray", Installed: true, ServiceStatus: "active", ControlStatus: "unhealthy"}, true); got.Status != "degraded" || got.RecommendedAction != "repair" {
		t.Fatalf("expected degraded/repair on explicit unhealthy control status, got %+v", got)
	}
	// Never observed (empty service + empty control) is unknown/detect, not degraded.
	if got := policy.AssessProbe(KernelProbe{Implementation: "xray", Installed: true}, true); got.Status != "unknown" || got.RecommendedAction != "detect" {
		t.Fatalf("expected unknown/detect when unobserved, got %+v", got)
	}
}

type policyAwarePreparedReconciliation struct {
	*preparedKernelReconciliationStub
	policy KernelPolicy
}

func (p policyAwarePreparedReconciliation) KernelPolicy() KernelPolicy { return p.policy }

type connectorForbiddingActivation struct {
	*preparedKernelActivationStub
	t *testing.T
}

func (a connectorForbiddingActivation) ConnectorCredential() (KernelEncryptedCredential, bool) {
	a.t.Fatal("non-Connector kernel must not activate Zero Connector credentials")
	return KernelEncryptedCredential{}, false
}

func (a connectorForbiddingActivation) WaitConnector(context.Context, time.Time) (time.Time, error) {
	a.t.Fatal("non-Connector kernel must not wait for Zero Connector activity")
	return time.Time{}, errors.New("unexpected connector wait")
}

func TestExternalFileSSHKernelReconcilesWithoutZeroConnectorOrSystemd(t *testing.T) {
	singBoxPolicy := GenericFileSSHPolicy{
		Name:            "sing-box",
		SupportedArches: []string{"amd64", "arm64"},
		RequireSystemd:  false,
	}

	// 1. Upgrade arm64 non-systemd sing-box 1.10.0 -> 1.11.0 with zero Connector involvement.
	repo := &kernelReconciliationRepositoryStub{operation: KernelOperation{ID: 11, NodeID: 9}}
	mat := &preparedKernelMaterializationStub{sha: "bin-1-11-0"}
	probe := KernelProbe{
		Implementation:  "sing-box",
		OperatingSystem: "alpine 3.20",
		Architecture:    "aarch64",
		Systemd:         false,
		Installed:       true,
		Version:         "1.10.0",
		BinarySHA256:    "bin-1-10-0",
		ConfigSHA256:    "cfg-old",
		ServiceStatus:   "active",
		ControlStatus:   "not_supported",
	}
	verified := probe
	verified.Version = "1.11.0"
	verified.BinarySHA256 = "bin-1-11-0"
	verified.ConfigSHA256 = "cfg-new"

	activation := connectorForbiddingActivation{
		preparedKernelActivationStub: &preparedKernelActivationStub{
			configSHA:       "cfg-new",
			materialization: mat,
			verified:        verified,
		},
		t: t,
	}
	prepared := policyAwarePreparedReconciliation{
		preparedKernelReconciliationStub: &preparedKernelReconciliationStub{
			probe: probe,
			release: &preparedKernelReleaseStub{
				descriptor: KernelRelease{Version: "1.11.0", ArtifactURL: "https://example.test/sing-box.tar.gz"},
				activation: activation,
			},
		},
		policy: singBoxPolicy,
	}

	service := KernelReconciliation{
		State:    KernelReconciliationState{Repository: repo},
		Preparer: &kernelReconciliationPreparerStub{prepared: prepared},
	}
	_, err := service.Reconcile(context.Background(), KernelReconciliationRequest{
		NodeID:  9,
		ActorID: 1,
		Version: "1.11.0",
	})
	if err != nil {
		t.Fatalf("external kernel reconcile failed: %v", err)
	}
	if !mat.installed || !repo.completed || !repo.changed || repo.action != "upgrade" || repo.connectorVerified || repo.trafficCredential || repo.connectorActive {
		t.Fatalf("expected clean non-Connector upgrade, installed=%t repo=%+v", mat.installed, repo)
	}

	// 2. Verify 0.0.4 -> 0.0.3 is BLOCKED as downgrade for sing-box (not Zero!).
	repo2 := &kernelReconciliationRepositoryStub{operation: KernelOperation{ID: 12, NodeID: 9}}
	probe2 := probe
	probe2.Version = "0.0.4"
	prepared2 := policyAwarePreparedReconciliation{
		preparedKernelReconciliationStub: &preparedKernelReconciliationStub{
			probe: probe2,
			release: &preparedKernelReleaseStub{
				descriptor: KernelRelease{Version: "0.0.3"},
				activation: activation,
			},
		},
		policy: singBoxPolicy,
	}
	service2 := KernelReconciliation{
		State:    KernelReconciliationState{Repository: repo2},
		Preparer: &kernelReconciliationPreparerStub{prepared: prepared2},
	}
	_, err = service2.Reconcile(context.Background(), KernelReconciliationRequest{
		NodeID:  9,
		ActorID: 1,
		Version: "0.0.3",
	})
	if !errors.Is(err, ErrKernelOperationFinalized) {
		t.Fatalf("expected downgrade block for sing-box 0.0.4 -> 0.0.3, got %v", err)
	}
}
