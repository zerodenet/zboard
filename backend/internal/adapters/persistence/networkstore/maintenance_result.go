package networkstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s Maintenance) Finalize(ctx context.Context, op model.NodeOperation, report network.KernelMaintenanceResult, verifiedProbe network.KernelProbe, now time.Time) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.NodeOperation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&row, op.ID).Error; err != nil {
			return err
		}
		if row.Status == "succeeded" || row.Status == "failed" {
			return nil
		}
		var state model.NodeKernelState
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("node_id = ?", row.NodeID).First(&state).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		hasState := err == nil
		if hasState && state.ActiveOperationID != nil && *state.ActiveOperationID != row.ID {
			return errors.New("node now belongs to a different operation")
		}

		switch report.Status {
		case "succeeded":
			if err := report.CheckActivation(row.DesiredVersion, row.DesiredSHA256, verifiedProbe); err != nil {
				return err
			}
			actualVersion := strings.TrimPrefix(strings.TrimSpace(verifiedProbe.Version), "v")
			actualBinarySHA := strings.ToLower(verifiedProbe.BinarySHA256)
			actualConfigSHA := strings.ToLower(strings.TrimSpace(firstNonEmpty(report.AppliedConfigSHA256, verifiedProbe.ConfigSHA256)))
			summary := report.Message
			if summary == "" {
				summary = fmt.Sprintf("kernel %s %s verified healthy", actualVersion, row.OperationType)
			}
			if err := tx.Model(&row).Updates(map[string]any{
				"status": "succeeded", "phase": "completed", "result_summary": summary, "error": "", "finished_at": now,
			}).Error; err != nil {
				return err
			}
			stateUpdates := map[string]any{
				"status":              "healthy",
				"phase":               "idle",
				"recommended_action":  "none",
				"service_status":      "active",
				"control_status":      "healthy",
				"installed_version":   actualVersion,
				"last_detected_at":    now,
				"last_healthy_at":     now,
				"last_error":          "",
				"active_operation_id": nil,
			}
			if osVal := firstNonEmpty(report.PlatformOS, verifiedProbe.OperatingSystem); osVal != "" {
				stateUpdates["platform_os"] = osVal
			}
			if archVal := firstNonEmpty(report.Architecture, verifiedProbe.Architecture); archVal != "" {
				stateUpdates["architecture"] = archVal
			}
			if libcVal := firstNonEmpty(report.Libc, verifiedProbe.Libc); libcVal != "" {
				stateUpdates["libc"] = libcVal
			}
			if actualBinarySHA != "" {
				stateUpdates["installed_sha256"] = actualBinarySHA
			}
			if actualConfigSHA != "" {
				stateUpdates["applied_config_sha256"] = actualConfigSHA
			}
			if hasState {
				if err := tx.Model(&state).Updates(stateUpdates).Error; err != nil {
					return err
				}
			}
			nodeUpdates := map[string]any{"version": actualVersion}
			if verifiedProbe.SSHVerified {
				nodeUpdates["ssh_verified_at"] = now
			}
			if err := tx.Model(&model.Node{}).Where("id = ?", row.NodeID).Updates(nodeUpdates).Error; err != nil {
				return err
			}
			return nil

		case "rolled_back":
			msg := firstNonEmpty(report.Error, report.Message)
			if msg == "" {
				msg = "新版本健康检查未通过，节点已自动回滚至原版本并恢复运行"
			} else {
				msg = "升级失败并已自动回滚：" + msg
			}
			if err := tx.Model(&row).Updates(map[string]any{
				"status": "failed", "phase": "rolled_back", "error": truncateKernelError(msg), "result_summary": truncateKernelError(msg), "finished_at": now,
			}).Error; err != nil {
				return err
			}
			if hasState {
				stateUpdates := map[string]any{
					"status":              "healthy",
					"phase":               "idle",
					"recommended_action":  "retry",
					"service_status":      "active",
					"control_status":      "healthy",
					"last_error":          truncateKernelError(msg),
					"active_operation_id": nil,
				}
				if report.InstalledVersion != "" {
					stateUpdates["installed_version"] = report.InstalledVersion
				}
				if report.InstalledSHA256 != "" {
					stateUpdates["installed_sha256"] = report.InstalledSHA256
				}
				if report.AppliedConfigSHA256 != "" {
					stateUpdates["applied_config_sha256"] = report.AppliedConfigSHA256
				}
				if err := tx.Model(&state).Updates(stateUpdates).Error; err != nil {
					return err
				}
			}
			return nil

		case "rollback_failed":
			msg := firstNonEmpty(report.Error, report.Message)
			if msg == "" {
				msg = "升级失败且自动回滚未能恢复健康状态，请通过 SSH 或本机执行 zboard-zero-manage rollback 进行人工修复后确认解除锁定"
			} else {
				msg = "升级失败且自动回滚失败：" + msg
			}
			if err := tx.Model(&row).Updates(map[string]any{
				"status": "failed", "phase": "rollback_failed", "error": truncateKernelError(msg), "finished_at": now,
			}).Error; err != nil {
				return err
			}
			if hasState {
				if err := tx.Model(&state).Updates(map[string]any{
					"status":              "rollback_failed",
					"phase":               "rollback_failed",
					"recommended_action":  "manual_review",
					"last_error":          truncateKernelError(msg),
					"active_operation_id": nil,
				}).Error; err != nil {
					return err
				}
			}
			return nil

		default: // MaintenanceStatusFailed
			msg := firstNonEmpty(report.Error, report.Message, "节点维护执行失败（替换前中止，旧现场保持不变）")
			if err := tx.Model(&row).Updates(map[string]any{
				"status": "failed", "phase": "failed", "error": truncateKernelError(msg), "finished_at": now,
			}).Error; err != nil {
				return err
			}
			if hasState {
				nextStatus := state.Status
				if nextStatus == "" || nextStatus == "reconciling" || nextStatus == "unknown" {
					nextStatus = "failed"
				}
				if err := tx.Model(&state).Updates(map[string]any{
					"status": nextStatus, "phase": "idle", "recommended_action": "retry", "last_error": truncateKernelError(msg), "active_operation_id": nil,
				}).Error; err != nil {
					return err
				}
			}
			return nil
		}
	})
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func truncateKernelError(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 2000 {
		return value[:2000] + "…"
	}
	return value
}
