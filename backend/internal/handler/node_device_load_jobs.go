package handler

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/observabilitystore"
	"github.com/zerodenet/zboard/backend/internal/application"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

func (h *handlers) deviceLoadJobs() []application.PeriodicJob {
	return []application.PeriodicJob{
		{ID: "node_device_load_discovery", Name: "检查节点负载上报", Interval: 30 * time.Second, Timeout: 20 * time.Second,
			Immediate: true, External: true, CompactHistory: true, Run: h.discoverNodeDeviceLoad},
		{ID: "node_device_load_retention", Name: "节点负载数据保留", Interval: time.Minute, Timeout: 15 * time.Second,
			CompactHistory: true, RetryFailures: true, Run: h.pruneNodeDeviceLoad},
	}
}

func (h *handlers) discoverNodeDeviceLoad(ctx context.Context) error {
	now := time.Now().UTC()
	db := h.db.WithContext(ctx)
	var node model.Node
	err := db.Select("nodes.*").
		Joins("LEFT JOIN node_device_load_capabilities c ON c.node_id = nodes.id AND c.asset_tag = nodes.asset_tag").
		Where("nodes.is_enabled = ? AND nodes.lifecycle_status = ? AND nodes.ssh_verified_at IS NOT NULL AND nodes.node_credential_revoked_at IS NULL AND nodes.node_credential_prefix <> ''", true, "active").
		Where("nodes.connector_last_seen_at >= ?", now.Add(-5*time.Minute)).
		Where("c.node_id IS NULL OR c.checked_at < ?", now.Add(-24*time.Hour)).
		Order("c.checked_at, nodes.id").Take(&node).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	lock := h.nodePublishLock(node.ID)
	if err := lock.Lock(ctx); err != nil {
		return err
	}
	defer lock.Unlock()

	var old model.NodeDeviceLoadCapability
	err = db.Where("node_id = ? AND asset_tag = ?", node.ID, node.AssetTag).Take(&old).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if old.CheckedAt.After(now.Add(-24 * time.Hour)) {
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	probe, probeErr := h.probeNodeKernelContext(probeCtx, node)
	if probeErr != nil || !probe.Installed || probe.ControlStatus != "healthy" || !probe.DeviceLoadKnown {
		// Back off unreachable nodes without hiding previously confirmed support.
		return observabilitystore.SetNodeDeviceLoadCapability(db, node, old.BinarySHA256, old.Supported, now.Add(-23*time.Hour))
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if probe.DeviceLoad && (!old.Supported || old.BinarySHA256 != probe.BinarySHA256) {
			if err := enqueueNodeConfigPublishOnly(tx, node.ID, 0, 0); err != nil {
				return err
			}
		}
		return observabilitystore.SetNodeDeviceLoadCapability(tx, node, probe.BinarySHA256, probe.DeviceLoad, now)
	})
}

func (h *handlers) invalidateNodeDeviceLoadCapability(ctx context.Context, id uint) {
	// A kernel upgrade can add or remove support. Take the prior capability
	// out of use until the new running binary passes discovery.
	if err := observabilitystore.InvalidateNodeDeviceLoadCapability(h.db.WithContext(ctx), id); err != nil {
		log.Printf("invalidate load capability for node %d: %v", id, err)
	}
}

func (h *handlers) pruneNodeDeviceLoad(ctx context.Context) error {
	cutoff := time.Now().UTC().Add(-deviceLoadRetention).UnixMilli() / deviceLoadMinuteMS
	return observabilitystore.PruneNodeDeviceLoad(h.db.WithContext(ctx), cutoff)
}
