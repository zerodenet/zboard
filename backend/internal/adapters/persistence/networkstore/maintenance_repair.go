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

func blockingOperation(db *gorm.DB, nodeID uint) (op model.NodeOperation, err error) {
	err = db.Where("node_id = ? AND ((status = ? AND phase = ?) OR status = ?)", nodeID, "failed", "rollback_failed", "succeeded").Order("id DESC").First(&op).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || op.Status == "succeeded" {
		return model.NodeOperation{}, nil
	}
	return
}

func (s Maintenance) BlockingOperation(ctx context.Context, nodeID uint) (model.NodeOperation, error) {
	return blockingOperation(s.db.WithContext(ctx), nodeID)
}

func (s Maintenance) ConfirmRepair(ctx context.Context, nodeID, userID, expected uint, probe network.KernelProbe, now time.Time) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var state model.NodeKernelState
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("node_id = ?", nodeID).First(&state).Error; err != nil {
			return err
		}
		current, err := blockingOperation(tx, nodeID)
		if err != nil {
			return err
		}
		if current.ID != expected || state.ActiveOperationID != nil || expected == 0 {
			return errors.New("repair evidence is no longer current")
		}
		op := model.NodeOperation{
			NodeID:         nodeID,
			OperationType:  "repair",
			Status:         "succeeded",
			Phase:          "completed",
			RequestedBy:    userID,
			DesiredVersion: probe.Version,
			ResultSummary:  fmt.Sprintf("人工修复后已确认 Zero %s 恢复健康并解除 rollback_failed 锁定", probe.Version),
			StartedAt:      &now,
			FinishedAt:     &now,
		}
		if err := tx.Create(&op).Error; err != nil {
			return err
		}
		updates := map[string]any{
			"status":              "healthy",
			"phase":               "idle",
			"recommended_action":  "none",
			"installed_version":   probe.Version,
			"service_status":      "active",
			"control_status":      "healthy",
			"last_detected_at":    now,
			"last_healthy_at":     now,
			"last_error":          "",
			"active_operation_id": nil,
		}
		if probe.BinarySHA256 != "" {
			updates["installed_sha256"] = probe.BinarySHA256
		}
		if probe.ConfigSHA256 != "" {
			updates["applied_config_sha256"] = probe.ConfigSHA256
		}
		if err := tx.Model(&model.NodeKernelState{}).Where("node_id = ?", nodeID).Updates(updates).Error; err != nil {
			return err
		}
		nodeUpdates := map[string]any{"version": probe.Version}
		if probe.SSHVerified {
			nodeUpdates["ssh_verified_at"] = now
		}
		return tx.Model(&model.Node{}).Where("id = ?", nodeID).Updates(nodeUpdates).Error
	})
}
