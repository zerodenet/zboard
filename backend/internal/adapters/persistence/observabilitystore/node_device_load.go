package observabilitystore

import (
	"context"
	"errors"
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type NodeDeviceLoad struct {
	DB                 *gorm.DB
	EnqueuePublication func(*gorm.DB, uint, uint, uint) error
}

func (s NodeDeviceLoad) NextProbe(ctx context.Context, onlineSince, checkedBefore time.Time) (model.Node, bool, error) {
	var node model.Node
	err := s.DB.WithContext(ctx).Select("nodes.*").
		Joins("LEFT JOIN node_device_load_capabilities c ON c.node_id = nodes.id AND HEX(c.asset_tag) = HEX(nodes.asset_tag)").
		Where("nodes.is_enabled = ? AND nodes.lifecycle_status = ? AND nodes.ssh_verified_at IS NOT NULL AND nodes.node_credential_revoked_at IS NULL AND nodes.node_credential_prefix <> ''", true, "active").
		Where("nodes.connector_last_seen_at >= ?", onlineSince).
		Where("c.node_id IS NULL OR c.checked_at < ?", checkedBefore).
		Order("c.checked_at, nodes.id").Take(&node).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return node, false, nil
	}
	return node, err == nil, err
}

func (s NodeDeviceLoad) Capability(ctx context.Context, nodeID uint, asset string) (model.NodeDeviceLoadCapability, error) {
	var status model.NodeDeviceLoadCapability
	err := s.DB.WithContext(ctx).Where("node_id = ? AND asset_tag = ?", nodeID, asset).Take(&status).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = nil
	}
	return status, err
}

func (s NodeDeviceLoad) SetCapability(ctx context.Context, node model.Node, sha string, supported bool, at time.Time) error {
	return setNodeDeviceLoadCapability(s.DB.WithContext(ctx), node, sha, supported, at)
}

func (s NodeDeviceLoad) CompleteProbe(ctx context.Context, node model.Node, sha string, supported, publish bool, at time.Time) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if publish {
			if err := s.EnqueuePublication(tx, node.ID, 0, 0); err != nil {
				return err
			}
		}
		return setNodeDeviceLoadCapability(tx, node, sha, supported, at)
	})
}

func setNodeDeviceLoadCapability(db *gorm.DB, node model.Node, binarySHA string, supported bool, now time.Time) error {
	value := model.NodeDeviceLoadCapability{NodeID: node.ID, AssetTag: node.AssetTag, BinarySHA256: binarySHA, Supported: supported, CheckedAt: now}
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "node_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"asset_tag", "binary_sha256", "supported", "checked_at"}),
	}).Create(&value).Error
}

func (s NodeDeviceLoad) Record(ctx context.Context, row model.NodeDeviceLoadMinute) error {
	return s.DB.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "node_id"}, {Name: "asset_tag"}, {Name: "minute"}},
		// MySQL evaluates assignments in order. Advance the timestamp last.
		DoUpdates: clause.Set{
			{Column: clause.Column{Name: "payload"}, Value: gorm.Expr("CASE WHEN sampled_at_ms < ? THEN ? ELSE payload END", row.SampledAtMS, row.Payload)},
			{Column: clause.Column{Name: "sampled_at_ms"}, Value: gorm.Expr("CASE WHEN sampled_at_ms < ? THEN ? ELSE sampled_at_ms END", row.SampledAtMS, row.SampledAtMS)},
		},
	}).Create(&row).Error
}

// RefreshConfirmedCapability extends checked_at for nodes already confirmed to
// push Zero device-load telemetry, avoiding periodic SSH re-discovery.
func (s NodeDeviceLoad) RefreshConfirmedCapability(ctx context.Context, nodeID uint, assetTag string, now, olderThan time.Time) error {
	return s.DB.WithContext(ctx).Model(&model.NodeDeviceLoadCapability{}).
		Where("node_id = ? AND asset_tag = ? AND supported = ? AND checked_at < ?", nodeID, assetTag, true, olderThan).
		Update("checked_at", now).Error
}

func (s NodeDeviceLoad) InvalidateCapability(ctx context.Context, id uint) error {
	return s.DB.WithContext(ctx).Delete(&model.NodeDeviceLoadCapability{NodeID: id}).Error
}

func (s NodeDeviceLoad) Prune(ctx context.Context, cutoff int64) error {
	db := s.DB.WithContext(ctx)
	var rows []model.NodeDeviceLoadMinute
	if err := db.Select("node_id", "asset_tag", "minute").Where("minute < ?", cutoff).Order("minute").Limit(500).Find(&rows).Error; err != nil || len(rows) == 0 {
		return err
	}
	keys := make([][]interface{}, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, []interface{}{row.NodeID, row.AssetTag, row.Minute})
	}
	return db.Where("(node_id, asset_tag, minute) IN ?", keys).Delete(&model.NodeDeviceLoadMinute{}).Error
}

func (s NodeDeviceLoad) Minutes(ctx context.Context, node model.Node, from, until int64, limit int) ([]model.NodeDeviceLoadMinute, error) {
	var rows []model.NodeDeviceLoadMinute
	err := s.DB.WithContext(ctx).Where("node_id = ? AND asset_tag = ? AND minute >= ? AND minute <= ?", node.ID, node.AssetTag, from, until).
		Order("minute").Limit(limit).Find(&rows).Error
	return rows, err
}

func (s NodeDeviceLoad) LatestBefore(ctx context.Context, node model.Node, from, until int64) (*model.NodeDeviceLoadMinute, error) {
	var row model.NodeDeviceLoadMinute
	err := s.DB.WithContext(ctx).Where("node_id = ? AND asset_tag = ? AND minute >= ? AND minute < ?", node.ID, node.AssetTag, from, until).
		Order("minute DESC").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &row, err
}
