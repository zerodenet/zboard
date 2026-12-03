package networkstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type NodeTraffic struct{ DB *gorm.DB }

func (s NodeTraffic) Reset(ctx context.Context, actorID, nodeID uint) (network.NodeTrafficUsage, error) {
	var usage network.NodeTrafficUsage
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		actor, err := providerAdmin(tx, actorID)
		if err != nil {
			return err
		}
		var node model.Node
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "asset_tag").
			Where("lifecycle_status NOT IN ?", []string{"archived", "deleting"}).First(&node, nodeID).Error; err != nil {
			return inventoryError(err)
		}
		var row model.NodeTrafficUsage
		match := tx.Where("node_id = ? AND asset_tag = ?", node.ID, node.AssetTag).Session(&gorm.Session{})
		err = match.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return network.ErrNodeTrafficNotSampled
		}
		if err != nil {
			return err
		}
		now := tx.NowFunc().UTC().Truncate(time.Millisecond)
		if err := match.Model(&model.NodeTrafficUsage{}).Updates(map[string]any{"used_bytes": 0, "reset_at": now}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.AuditLog{
			UserID: &actor.ID, Actor: actor.Email, Action: "node.traffic_reset",
			Target: fmt.Sprintf("node:%d", node.ID), Detail: fmt.Sprintf("previous_used_bytes=%d", row.UsedBytes),
		}).Error; err != nil {
			return err
		}
		row.UsedBytes = 0
		row.ResetAt = &now
		usage = nodeTrafficUsage(row)
		return nil
	})
	return usage, err
}

func nodeTrafficUsage(row model.NodeTrafficUsage) network.NodeTrafficUsage {
	return network.NodeTrafficUsage{UsedBytes: row.UsedBytes, SampledAt: row.SampledAt, ResetAt: row.ResetAt}
}
