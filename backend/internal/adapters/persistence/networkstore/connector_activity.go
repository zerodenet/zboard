package networkstore

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ConnectorActivity struct{ DB *gorm.DB }

func (s ConnectorActivity) ReadConnectorLastSeen(ctx context.Context, nodeID uint) (*time.Time, error) {
	var activity struct {
		ConnectorLastSeenAt *time.Time
	}
	if err := s.DB.WithContext(ctx).Model(&model.Node{}).Select("connector_last_seen_at").Where("id = ?", nodeID).Take(&activity).Error; err != nil {
		return nil, err
	}
	return activity.ConnectorLastSeenAt, nil
}

func (s ConnectorActivity) TouchControlLink(ctx context.Context, nodeID uint, at time.Time, kernelVersion string) error {
	if s.DB == nil || nodeID == 0 {
		return nil
	}
	ver := strings.TrimPrefix(strings.TrimSpace(kernelVersion), "v")
	updates := map[string]any{
		"connector_last_seen_at": at,
		"last_seen_at":           at,
		"is_online":              true,
	}
	if ver != "" {
		updates["version"] = ver
	}
	if err := s.DB.WithContext(ctx).Model(&model.Node{}).Where("id = ?", nodeID).Updates(updates).Error; err != nil {
		return err
	}
	if !s.DB.Migrator().HasTable(&model.NodeKernelState{}) {
		return nil
	}
	var state model.NodeKernelState
	err := s.DB.WithContext(ctx).Where("node_id = ?", nodeID).First(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		row := model.NodeKernelState{
			NodeID:            nodeID,
			Status:            "healthy",
			Phase:             "idle",
			RecommendedAction: "check_release",
			InstalledVersion:  ver,
			ServiceStatus:     "active",
			ControlStatus:     "healthy",
			LastDetectedAt:    &at,
			LastHealthyAt:     &at,
		}
		return s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
	}
	if err != nil {
		return err
	}
	if state.ActiveOperationID != nil ||
		state.Status == "reconciling" ||
		state.Status == "publishing" ||
		state.Status == "rollback_failed" ||
		state.Status == "apply_failed" ||
		(state.Status == "unknown" && state.Phase == "outcome_unknown") {
		if ver != "" && state.InstalledVersion == "" {
			return s.DB.WithContext(ctx).Model(&state).Update("installed_version", ver).Error
		}
		return nil
	}
	stateUpdates := map[string]any{
		"status":             "healthy",
		"phase":              "idle",
		"recommended_action": "check_release",
		"service_status":     "active",
		"control_status":     "healthy",
		"last_detected_at":   at,
		"last_healthy_at":    at,
		"last_error":         "",
	}
	if ver != "" {
		stateUpdates["installed_version"] = ver
	}
	return s.DB.WithContext(ctx).Model(&state).Updates(stateUpdates).Error
}

func (s ConnectorActivity) HasPendingNodePublication(ctx context.Context, nodeID uint) (bool, error) {
	if s.DB == nil || nodeID == 0 {
		return false, nil
	}
	var count int64
	if err := s.DB.WithContext(ctx).Model(&model.NodeConfigPublish{}).Where("node_id = ?", nodeID).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}
