package handler

import (
	"context"
	"log"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/application"
)

func (h *handlers) deviceLoadJobs() []application.PeriodicJob {
	jobs := []application.PeriodicJob{
		{ID: "node_device_load_discovery", Name: "检查节点负载上报", Interval: 5 * time.Minute, Timeout: 20 * time.Second,
			Immediate: true, ReconcileAfterLoss: true, CompactHistory: true, Run: h.discoverNodeDeviceLoad},
		{ID: "node_device_load_retention", Name: "节点负载数据保留", Interval: time.Minute, Timeout: 15 * time.Second,
			ReconcileAfterLoss: true, CompactHistory: true, RetryFailures: true, Run: h.pruneNodeDeviceLoad},
	}
	return append(jobs, h.nodeMaintenanceJobs()...)
}

func (h *handlers) discoverNodeDeviceLoad(ctx context.Context) error {
	now := time.Now().UTC()
	store := h.services.NodeDeviceLoad
	checkedBefore := now.Add(-24 * time.Hour)
	node, found, err := store.NextProbe(ctx, now.Add(-5*time.Minute), checkedBefore)
	if err != nil || !found {
		return err
	}
	lock := h.nodePublishLock(node.ID)
	if err := lock.Lock(ctx); err != nil {
		return err
	}
	defer lock.Unlock()

	old, err := store.Capability(ctx, node.ID, node.AssetTag)
	if err != nil || old.CheckedAt.After(checkedBefore) {
		return err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// Priority 1: probe over Zero's live outbound reverse control link without SSH.
	if session := h.controlLinkHub().Get(node.ID); session != nil {
		if supported, known := zeroadapter.ProbeDeviceLoadWithClient(probeCtx, session.Client()); known {
			binarySHA := old.BinarySHA256
			if node.KernelState != nil && node.KernelState.InstalledSHA256 != "" {
				binarySHA = node.KernelState.InstalledSHA256
			}
			publish := supported && (!old.Supported || (binarySHA != "" && old.BinarySHA256 != binarySHA))
			return store.CompleteProbe(ctx, node, binarySHA, supported, publish, now)
		}
	}

	// Priority 2: fall back to SSH probe only when SSH is verified.
	node.SSHPrivilegeConfigured = node.SSHPrivilegePassword != ""
	if h.validateNodeSSH(node) != nil {
		return store.SetCapability(ctx, node, old.BinarySHA256, old.Supported, now.Add(-18*time.Hour))
	}
	probe, probeErr := h.probeNodeKernelContext(probeCtx, node)
	if probeErr != nil || !probe.Installed || probe.ControlStatus != "healthy" || !probe.DeviceLoadKnown {
		// Back off unreachable nodes for 6 hours without hiding previously confirmed support.
		return store.SetCapability(ctx, node, old.BinarySHA256, old.Supported, now.Add(-18*time.Hour))
	}
	publish := probe.DeviceLoad && (!old.Supported || old.BinarySHA256 != probe.BinarySHA256)
	return store.CompleteProbe(ctx, node, probe.BinarySHA256, probe.DeviceLoad, publish, now)
}

func (h *handlers) invalidateNodeDeviceLoadCapability(ctx context.Context, id uint) {
	// A kernel upgrade can add or remove support. Take the prior capability
	// out of use until the new running binary passes discovery.
	if err := h.services.NodeDeviceLoad.InvalidateCapability(ctx, id); err != nil {
		log.Printf("invalidate load capability for node %d: %v", id, err)
	}
}

func (h *handlers) pruneNodeDeviceLoad(ctx context.Context) error {
	cutoff := time.Now().UTC().Add(-deviceLoadRetention).UnixMilli() / deviceLoadMinuteMS
	return h.services.NodeDeviceLoad.Prune(ctx, cutoff)
}
