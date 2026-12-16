package networkstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s Maintenance) Operation(ctx context.Context, id uint, op *model.NodeOperation) error {
	return s.db.WithContext(ctx).First(op, id).Error
}

func (s Maintenance) PinDigest(ctx context.Context, id uint, digest string) error {
	res := s.db.WithContext(ctx).Model(&model.NodeOperation{}).Where("id = ? AND status IN ?", id, []string{"running", "unknown"}).Update("desired_sha256", digest)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return errors.New("maintenance operation no longer active")
	}
	return nil
}

func (s Maintenance) LatestCompleted(ctx context.Context, nodeID, before uint, op *model.NodeOperation) error {
	kinds := []string{"install", "upgrade", "downgrade", "repair"}
	q := s.db.WithContext(ctx).Where("node_id = ? AND status = ?", nodeID, "succeeded")
	if before != 0 {
		q = q.Where("id < ?", before)
		kinds = append(kinds, "rollback")
	}
	return q.Where("operation_type IN ?", kinds).Order("id DESC").First(op).Error
}

func (s Maintenance) LatestPending(ctx context.Context, nodeID uint, op *model.NodeOperation) error {
	return s.db.WithContext(ctx).Where("node_id = ? AND status IN ?", nodeID, []string{"running", "unknown"}).Order("id DESC").First(op).Error
}

func (s Maintenance) Pending(ctx context.Context, nodeID uint, now time.Time) (ops []model.NodeOperation, err error) {
	q := s.db.WithContext(ctx).Order("id ASC")
	if nodeID != 0 {
		err = q.Where("node_id = ? AND status IN ?", nodeID, []string{"running", "unknown"}).Limit(5).Find(&ops).Error
	} else {
		err = q.Where("(status = ? AND phase IN ? AND updated_at < ?) OR status = ?", "running", []string{"notifying_maintenance", "maintenance_accepted", "maintenance_running", "staging", "verifying", "awaiting_verification"}, now.Add(-15*time.Second), "unknown").Limit(20).Find(&ops).Error
	}
	return
}

func (s Maintenance) BeginRollback(ctx context.Context, op *model.NodeOperation) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(op).Error; err != nil {
			return err
		}
		result := tx.Model(&model.NodeKernelState{}).Where("node_id = ? AND active_operation_id IS NULL", op.NodeID).Updates(map[string]any{"phase": "notifying_maintenance", "active_operation_id": op.ID, "last_error": ""})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("cannot claim node for rollback")
		}
		return nil
	})
}

func (s Maintenance) Resume(ctx context.Context, op model.NodeOperation) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.NodeOperation{}).Where("id = ? AND status IN ?", op.ID, []string{"running", "unknown"}).Updates(map[string]any{"status": "running", "phase": "maintenance_accepted", "error": ""})
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		return tx.Model(&model.NodeKernelState{}).Where("node_id = ? AND active_operation_id = ?", op.NodeID, op.ID).Updates(map[string]any{"status": "reconciling", "phase": "maintenance_accepted", "last_error": ""}).Error
	})
}

func (s Maintenance) UpdatePhase(ctx context.Context, opID, nodeID uint, phase string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.NodeOperation{}).Where("id = ? AND status IN ?", opID, []string{"running", "unknown"}).Update("phase", phase).Error; err != nil {
			return err
		}
		return tx.Model(&model.NodeKernelState{}).Where("node_id = ? AND active_operation_id = ?", nodeID, opID).Update("phase", phase).Error
	})
}

func (s Maintenance) MarkUnknown(ctx context.Context, op model.NodeOperation, reason string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.NodeOperation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&row, op.ID).Error; err != nil {
			return err
		}
		if row.Status == "succeeded" || row.Status == "failed" {
			return nil
		}
		if err := tx.Model(&row).Updates(map[string]any{
			"status": "unknown",
			"phase":  "outcome_unknown",
			"error":  reason,
		}).Error; err != nil {
			return err
		}
		var state model.NodeKernelState
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("node_id = ?", row.NodeID).First(&state).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			if state.ActiveOperationID != nil && *state.ActiveOperationID != row.ID {
				return errors.New("node now belongs to a different operation")
			}
			return tx.Model(&state).Updates(map[string]any{
				"status":              "unknown",
				"phase":               "outcome_unknown",
				"recommended_action":  "reconcile",
				"last_error":          reason,
				"active_operation_id": row.ID,
			}).Error
		}
		return nil
	})
}

func (s Maintenance) CheckBlocked(ctx context.Context, nodeID uint) error {
	var state model.NodeKernelState
	if err := s.db.WithContext(ctx).Where("node_id = ?", nodeID).First(&state).Error; err == nil {
		if state.Status == "rollback_failed" {
			return errors.New("节点上次维护处于 rollback_failed 状态，必须先通过人工检查/SSH 修复并显式确认恢复后，才允许发起新操作")
		}
		if state.Status == "unknown" {
			return errors.New("节点存在结果待核对（unknown）的维护任务，请先核对原操作号结果，禁止自动换号重试")
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	var blocking model.NodeOperation
	err := s.db.WithContext(ctx).
		Where("node_id = ? AND (status IN ? OR (status = ? AND phase = ?))",
			nodeID,
			[]string{"running", "unknown"},
			"failed", "rollback_failed",
		).
		Order("id DESC").First(&blocking).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil {
		if blocking.Status == "failed" && blocking.Phase == "rollback_failed" {
			// Check if a newer succeeded operation already cleared it.
			var newer model.NodeOperation
			if s.db.WithContext(ctx).Where("node_id = ? AND id > ? AND status = ?", nodeID, blocking.ID, "succeeded").First(&newer).Error != nil {
				return fmt.Errorf("操作 #%d 处于 rollback_failed 状态，需人工修复并确认后才可发起新维护任务", blocking.ID)
			}
		} else {
			return fmt.Errorf("操作 #%d 仍处于 %s 状态，请先核对原操作号，禁止并发或换号重试", blocking.ID, blocking.Status)
		}
	}
	return nil
}
