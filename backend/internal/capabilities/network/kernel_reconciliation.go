package network

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const KernelReconciliationTimeout = 10 * time.Minute

type KernelReconciliationRequest struct {
	NodeID, ActorID uint
	Version         string
	AllowDowngrade  bool
}

// PreparedKernelReconciliation exposes only node-specific probe and release
// resolution. The capability owns reconciliation order, state transitions,
// downgrade policy, activation rollback, and completion semantics.
type PreparedKernelReconciliation interface {
	Probe(context.Context) (KernelProbe, error)
	ResolveRelease(context.Context, KernelProbe, string) (PreparedKernelRelease, error)
}

type PreparedKernelRelease interface {
	Descriptor() KernelRelease
	PrepareActivation(context.Context) (PreparedKernelActivation, error)
}

// KernelTrafficCredentialProvider is optionally implemented by
// PreparedKernelRelease implementations that use Connector traffic credentials
// (e.g. Zero). Non-Connector kernels omit this interface.
type KernelTrafficCredentialProvider interface {
	PrepareTrafficCredential(context.Context) (*KernelEncryptedCredential, error)
}

type PreparedKernelActivation interface {
	ConfigSHA256() string
	Materialize(context.Context) (PreparedKernelMaterialization, error)
	Verify(context.Context, string) (KernelProbe, error)
}

// KernelConnectorActivation is optionally implemented by Connector-capable
// kernels (e.g. Zero). File-config + SSH kernels do not need to implement
// Connector credential activation, snapshots, or activity waits.
type KernelConnectorActivation interface {
	ConnectorCredential() (KernelEncryptedCredential, bool)
	ConnectorSnapshot() KernelConnectorSnapshot
	WaitConnector(context.Context, time.Time) (time.Time, error)
	InvalidateConnectorCredential()
}

type PreparedKernelMaterialization interface {
	BinarySHA256() string
	Install(context.Context, uint) error
	Rollback(context.Context, uint) error
}

// Native config transactions own rollback. A lost confirmation must preserve
// acknowledged runtime state rather than undoing a later publication.
type RuntimePreservingMaterialization interface{ PreservesRuntimeOnFailure() bool }

type KernelReconciliationPreparer interface {
	PrepareKernelReconciliation(context.Context, uint) (PreparedKernelReconciliation, error)
}

type KernelReconciliation struct {
	State    KernelReconciliationState
	Preparer KernelReconciliationPreparer
	Timeout  time.Duration
}

func (s KernelReconciliation) Reconcile(ctx context.Context, request KernelReconciliationRequest) (KernelReconciliationResult, error) {
	if request.NodeID == 0 || request.ActorID == 0 || request.Version == "" {
		return KernelReconciliationResult{}, ErrKernelReconciliationUnavailable
	}
	if s.Preparer == nil {
		return KernelReconciliationResult{}, ErrKernelReconciliationUnavailable
	}
	prepared, err := s.Preparer.PrepareKernelReconciliation(ctx, request.NodeID)
	if err != nil {
		return KernelReconciliationResult{}, err
	}
	if prepared == nil {
		return KernelReconciliationResult{}, ErrKernelReconciliationUnavailable
	}
	operation, err := s.State.Begin(ctx, KernelDetectionRequest{NodeID: request.NodeID, ActorID: request.ActorID})
	if err != nil {
		return KernelReconciliationResult{}, err
	}
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = KernelReconciliationTimeout
	}
	executionCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result, err := s.execute(executionCtx, &operation, prepared, request)
	if err == nil || errors.Is(err, ErrKernelOperationFinalized) {
		return result, err
	}
	finalizeCtx, release := context.WithTimeout(context.WithoutCancel(executionCtx), KernelDetectionFinalizeTimeout)
	defer release()
	if finalizeErr := s.State.Fail(finalizeCtx, operation, err); finalizeErr != nil {
		err = errors.Join(err, ErrKernelDetectionCommit, finalizeErr)
	}
	return result, err
}

func (s KernelReconciliation) execute(ctx context.Context, operation *KernelOperation, prepared PreparedKernelReconciliation, request KernelReconciliationRequest) (KernelReconciliationResult, error) {
	policy := kernelPolicyFor(prepared)
	caps := policy.Capabilities()
	kernelLabel := policy.Implementation()
	if kernelLabel == KernelImplementationZero {
		kernelLabel = "Zero"
	}
	setPhase := func(phase string) error {
		next, err := s.State.SetPhase(ctx, *operation, phase)
		if err == nil {
			*operation = next
		}
		return err
	}
	if err := setPhase("detecting"); err != nil {
		return KernelReconciliationResult{}, err
	}
	probe, err := prepared.Probe(ctx)
	if err != nil {
		return KernelReconciliationResult{}, err
	}
	if err := s.State.RecordProbe(ctx, *operation, probe); err != nil {
		return KernelReconciliationResult{}, err
	}
	if err := policy.SupportsPlatform(probe); err != nil {
		return KernelReconciliationResult{}, err
	}
	if err := setPhase("resolving_release"); err != nil {
		return KernelReconciliationResult{}, err
	}
	preparedRelease, err := prepared.ResolveRelease(ctx, probe, request.Version)
	if err != nil {
		return KernelReconciliationResult{}, fmt.Errorf("resolve %s release: %w", kernelLabel, err)
	}
	if preparedRelease == nil {
		return KernelReconciliationResult{}, ErrKernelReconciliationUnavailable
	}
	release := preparedRelease.Descriptor()
	if release.Version == "" {
		return KernelReconciliationResult{}, ErrKernelReconciliationUnavailable
	}
	if next, recordErr := s.State.RecordRelease(ctx, *operation, release); recordErr != nil {
		return KernelReconciliationResult{}, recordErr
	} else {
		*operation = next
	}

	if caps.SupportsConnector {
		if credProvider, ok := preparedRelease.(KernelTrafficCredentialProvider); ok {
			if err := setPhase("preparing_connector_credential"); err != nil {
				return KernelReconciliationResult{}, err
			}
			trafficCredential, err := credProvider.PrepareTrafficCredential(ctx)
			if err != nil {
				return KernelReconciliationResult{}, err
			}
			if trafficCredential != nil {
				if err := s.State.EnsureTrafficCredential(ctx, *operation, *trafficCredential); err != nil {
					return KernelReconciliationResult{}, fmt.Errorf("persist traffic report credential: %w", err)
				}
			}
		}
	}
	activation, err := preparedRelease.PrepareActivation(ctx)
	if err != nil {
		return KernelReconciliationResult{}, err
	}
	if activation == nil || activation.ConfigSHA256() == "" {
		return KernelReconciliationResult{}, ErrKernelReconciliationUnavailable
	}
	connectorActivation, hasConnectorActivation := activation.(KernelConnectorActivation)
	configSHA := activation.ConfigSHA256()

	if probe.Installed {
		switch policy.CompareVersions(probe.Version, release.Version) {
		case KernelVersionNewer:
			if !request.AllowDowngrade {
				cause := fmt.Errorf("installed %s %s is newer than selected release %s; set allow_downgrade only after explicit operator confirmation", kernelLabel, probe.Version, release.Version)
				return KernelReconciliationResult{}, s.State.BlockDowngrade(ctx, *operation, probe, release, configSHA, cause)
			}
		case KernelVersionIncomparable:
			if !request.AllowDowngrade {
				cause := fmt.Errorf("installed %s version %q cannot be safely ordered against target %q; set allow_downgrade only after explicit operator confirmation", kernelLabel, probe.Version, release.Version)
				return KernelReconciliationResult{}, s.State.BlockDowngrade(ctx, *operation, probe, release, configSHA, cause)
			}
		}
	}

	if err := setPhase("downloading"); err != nil {
		return KernelReconciliationResult{}, err
	}
	materialization, err := activation.Materialize(ctx)
	if err != nil {
		return KernelReconciliationResult{}, err
	}
	if materialization == nil || materialization.BinarySHA256() == "" {
		return KernelReconciliationResult{}, ErrKernelReconciliationUnavailable
	}
	binarySHA := materialization.BinarySHA256()
	action := policy.ClassifyAction(probe, release.Version, binarySHA, configSHA)
	// For Connector-managed kernels, a matching runtime can belong to a previous
	// occupant of this machine; first initialization must still establish ownership
	// of persistent queues. Non-Connector kernels skip this check.
	if caps.SupportsConnector && hasConnectorActivation && action == "none" && connectorActivation.ConnectorSnapshot().LastSeenAt == nil {
		action = "repair"
	}
	if action == "manual_review" && request.AllowDowngrade {
		action = "downgrade"
	}
	if next, recordErr := s.State.RecordAction(ctx, *operation, action); recordErr != nil {
		return KernelReconciliationResult{}, recordErr
	} else {
		*operation = next
	}
	if action == "none" {
		finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), KernelDetectionFinalizeTimeout)
		defer cancel()
		return s.State.Complete(finalizeCtx, *operation, probe, release, binarySHA, configSHA, fmt.Sprintf("%s is already at the desired binary and configuration", kernelLabel), false, false, "")
	}

	if err := setPhase("staging"); err != nil {
		return KernelReconciliationResult{}, err
	}
	credentialActivated := false
	if caps.SupportsConnector && hasConnectorActivation {
		if credential, ok := connectorActivation.ConnectorCredential(); ok {
			if err := s.State.ActivateConnectorCredential(ctx, *operation, credential); err != nil {
				return KernelReconciliationResult{}, fmt.Errorf("prepare generated connector credential before %s startup: %w", kernelLabel, err)
			}
			connectorActivation.InvalidateConnectorCredential()
			credentialActivated = true
		}
	}
	restoreCredential := func() error {
		if !credentialActivated || !hasConnectorActivation {
			return nil
		}
		restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), KernelDetectionFinalizeTimeout)
		defer cancel()
		err := s.State.RestoreConnectorCredential(restoreCtx, *operation, connectorActivation.ConnectorSnapshot())
		if err == nil {
			connectorActivation.InvalidateConnectorCredential()
		}
		return err
	}
	activationStartedAt := time.Now().UTC()
	if err := materialization.Install(ctx, operation.ID); err != nil {
		if native, ok := materialization.(RuntimePreservingMaterialization); ok && native.PreservesRuntimeOnFailure() {
			return KernelReconciliationResult{}, fmt.Errorf("%w; configuration outcome requires reconciliation; runtime and connector credential retained", err)
		}
		if credentialErr := restoreCredential(); credentialErr != nil {
			return KernelReconciliationResult{}, fmt.Errorf("%w; generated connector credential rollback failed: %v", err, credentialErr)
		}
		if credentialActivated {
			return KernelReconciliationResult{}, fmt.Errorf("%w; the generated connector credential was rolled back because %s activation did not complete", err, kernelLabel)
		}
		return KernelReconciliationResult{}, err
	}
	rollbackAfterActivation := func(cause error) error {
		if native, ok := materialization.(RuntimePreservingMaterialization); ok && native.PreservesRuntimeOnFailure() {
			return fmt.Errorf("%w; acknowledged configuration retained for reconciliation without restart", cause)
		}
		rollbackErr := materialization.Rollback(context.WithoutCancel(ctx), operation.ID)
		credentialErr := restoreCredential()
		if rollbackErr != nil || credentialErr != nil {
			return fmt.Errorf("%w; automatic rollback incomplete (kernel=%v credential=%v)", cause, rollbackErr, credentialErr)
		}
		if credentialActivated {
			return fmt.Errorf("%w; the activated generation and generated connector credential were rolled back", cause)
		}
		return fmt.Errorf("%w; the activated generation was rolled back", cause)
	}
	if err := setPhase("verifying"); err != nil {
		return KernelReconciliationResult{}, rollbackAfterActivation(err)
	}
	verified, err := activation.Verify(ctx, binarySHA)
	if err != nil {
		return KernelReconciliationResult{}, rollbackAfterActivation(fmt.Errorf("post-install verification failed: %w", err))
	}
	connectorVerified := false
	warning := ""
	summary := fmt.Sprintf("%s %s %s and passed health verification", kernelLabel, release.Version, action)
	if caps.SupportsConnector && hasConnectorActivation {
		if err := setPhase("waiting_connector_event"); err != nil {
			return KernelReconciliationResult{}, rollbackAfterActivation(err)
		}
		connectorEventAt, connectorEventErr := connectorActivation.WaitConnector(ctx, activationStartedAt)
		summary = fmt.Sprintf("%s %s %s and passed systemd and control-socket health checks", kernelLabel, release.Version, action)
		if connectorEventErr == nil {
			connectorVerified = true
			summary += fmt.Sprintf("; Connector activity observed at %s", connectorEventAt.Format(time.RFC3339))
		} else {
			summary += fmt.Sprintf("; Connector activity is not yet observable (%s)", TruncateKernelError(connectorEventErr.Error()))
			warning = TruncateKernelError(connectorEventErr.Error())
		}
	}
	finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), KernelDetectionFinalizeTimeout)
	defer cancel()
	result, err := s.State.Complete(finalizeCtx, *operation, verified, release, binarySHA, configSHA, summary, true, connectorVerified, warning)
	if err != nil {
		return KernelReconciliationResult{}, rollbackAfterActivation(fmt.Errorf("persist successful %s operation: %w", kernelLabel, err))
	}
	return result, nil
}

func ClassifyKernelAction(probe KernelProbe, desiredVersion, desiredBinarySHA, desiredConfigSHA string) string {
	return PolicyForKernelImplementation(probe.Implementation).ClassifyAction(probe, desiredVersion, desiredBinarySHA, desiredConfigSHA)
}

func CompareKernelVersions(left, right string) int {
	return int(ZeroKernelPolicy{}.CompareVersions(left, right))
}
