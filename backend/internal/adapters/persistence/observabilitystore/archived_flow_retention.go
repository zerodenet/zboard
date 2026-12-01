package observabilitystore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s HistoryRetention) pruneArchivedFlowCursors(ctx context.Context, before time.Time, limit int) (int64, error) {
	candidate, err := nextRetiredCursorNode(s.DB.WithContext(ctx), before)
	if err != nil || candidate.id == 0 {
		return 0, err
	}
	var count int64
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if candidate.deleted {
			var retirement model.NodeRetirement
			err := completedNodeDeletions(tx, before).Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("node_id = ?", candidate.id).Take(&retirement).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
		} else {
			var node model.Node
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&node, candidate.id).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if node.LifecycleStatus != "archived" || node.ArchivedAt == nil || !node.ArchivedAt.Before(before) || node.IsEnabled || node.NodeCredentialRevokedAt == nil || node.TrafficSecretRevokedAt == nil {
				return nil
			}
		}
		nodeID := candidate.id
		var ids []uint
		if err := tx.Model(&model.FlowUsage{}).Where("node_id = ?", nodeID).Order("id").Limit(limit).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			var keys []string
			if err := tx.Model(&model.FlowCursorCheckpoint{}).Where("node_id = ?", nodeID).Order("flow_id").Limit(limit).Pluck("flow_id", &keys).Error; err != nil {
				return err
			}
			if len(keys) == 0 {
				// The node is fenced against new reports. Remove at most
				// eight compressed floor pages, never accepted report claims.
				var pages []model.MeteringColdBlock
				if err := tx.Select("id,entry_count").Where("node_id=? AND kind=3", nodeID).Order("id").Limit(min(limit, 8)).Find(&pages).Error; err != nil {
					return err
				}
				if len(pages) == 0 {
					return nil
				}
				var root model.MeteringColdRoot
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("node_id=? AND kind=3", nodeID).First(&root).Error; err != nil {
					return err
				}
				for _, page := range pages {
					if err := tx.Delete(&model.MeteringColdBlock{}, page.ID).Error; err != nil {
						return err
					}
					root.PageCount--
					root.EntryCount -= int64(page.EntryCount)
					count++
				}
				if root.PageCount < 0 || root.EntryCount < 0 {
					return fmt.Errorf("archived cold floor manifest is inconsistent")
				}
				return tx.Model(&root).Select("page_count", "entry_count").Updates(&root).Error
			}
			res := tx.Where("node_id = ? AND flow_id IN ?", nodeID, keys).Delete(&model.FlowCursorCheckpoint{})
			count = res.RowsAffected
			return res.Error
		}
		res := tx.Where("id IN ? AND node_id = ?", ids, nodeID).Delete(&model.FlowUsage{})
		count = res.RowsAffected
		return res.Error
	})
	return count, err
}

type retiredCursorNode struct {
	id      uint
	deleted bool
}

func nextRetiredCursorNode(db *gorm.DB, before time.Time) (retiredCursorNode, error) {
	var ids []uint
	archived := db.Model(&model.Node{}).Where("lifecycle_status = ? AND archived_at < ? AND is_enabled = false AND node_credential_revoked_at IS NOT NULL AND traffic_secret_revoked_at IS NOT NULL", "archived", before)
	if err := withRetiredCursors(db, archived, "nodes.id").Order("archived_at,id").Limit(1).Pluck("nodes.id", &ids).Error; err != nil {
		return retiredCursorNode{}, err
	}
	if len(ids) > 0 {
		return retiredCursorNode{id: ids[0]}, nil
	}
	deleted := completedNodeDeletions(db, before)
	if err := withRetiredCursors(db, deleted, "node_retirements.node_id").Order("updated_at,node_id").Limit(1).Pluck("node_id", &ids).Error; err != nil {
		return retiredCursorNode{}, err
	}
	if len(ids) > 0 {
		return retiredCursorNode{id: ids[0], deleted: true}, nil
	}
	return retiredCursorNode{}, nil
}

func completedNodeDeletions(db *gorm.DB, before time.Time) *gorm.DB {
	return db.Model(&model.NodeRetirement{}).Where("mode = ? AND state = ? AND updated_at < ?", "delete", "succeeded", before).
		Where("NOT EXISTS (?)", db.Model(&model.Node{}).Select("1").Where("nodes.id = node_retirements.node_id"))
}

func withRetiredCursors(db, owners *gorm.DB, ownerID string) *gorm.DB {
	return owners.Where("EXISTS (?) OR EXISTS (?) OR EXISTS (?)",
		db.Model(&model.FlowUsage{}).Select("1").Where("flow_usages.node_id = "+ownerID),
		db.Model(&model.FlowCursorCheckpoint{}).Select("1").Where("flow_cursor_checkpoints.node_id = "+ownerID),
		db.Model(&model.MeteringColdRoot{}).Select("1").Where("metering_cold_roots.node_id = "+ownerID+" AND kind=3 AND page_count>0"))
}
