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
		// Control-link connection or heartbeat proves the control channel is online,
		// NOT that published local listeners are bound and healthy. Keep Status as
		// "unknown" (awaiting verification) and leave LastHealthyAt nil until valid
		// per-inbound/SSH listener evidence confirms health.
		row := model.NodeKernelState{
			NodeID:            nodeID,
			Status:            "unknown",
			Phase:             "idle",
			RecommendedAction: "detect",
			InstalledVersion:  ver,
			ServiceStatus:     "active",
			ControlStatus:     "healthy",
			LastDetectedAt:    &at,
		}
		return s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
	}
	if err != nil {
		return err
	}
	if state.ActiveOperationID != nil ||
		state.Status == "degraded" ||
		state.Status == "failed" ||
		state.Status == "reconciling" ||
		state.Status == "publishing" ||
		state.Status == "rollback_failed" ||
		state.Status == "apply_failed" ||
		(state.Status == "unknown" && state.Phase == "outcome_unknown") {
		updates := map[string]any{"last_detected_at": at}
		if ver != "" && state.InstalledVersion == "" {
			updates["installed_version"] = ver
		}
		return s.DB.WithContext(ctx).Model(&state).Updates(updates).Error
	}
	// Never promote status to "healthy", clear last_error, or bump last_healthy_at
	// solely on a control-link heartbeat or connection touch.
	stateUpdates := map[string]any{
		"service_status":   "active",
		"control_status":   "healthy",
		"last_detected_at": at,
	}
	if state.Status == "" || state.Status == "not_installed" {
		stateUpdates["status"] = "unknown"
		stateUpdates["phase"] = "idle"
		stateUpdates["recommended_action"] = "detect"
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

// ConfirmedPublicationTime excludes heartbeats, SSH checks and deployments of
// other configurations, all of which can be newer than the active connection.
func (s ConnectorActivity) ConfirmedPublicationTime(ctx context.Context, nodeID uint, digest string) (*time.Time, error) {
	var deployment model.ProtocolDeployment
	err := s.DB.WithContext(ctx).Select("finished_at").
		Where("node_id = ? AND status = ? AND desired_config_sha256 = ? AND applied_config_sha256 = ?", nodeID, "succeeded", digest, digest).
		Order("id DESC").Limit(1).Find(&deployment).Error
	return deployment.FinishedAt, err
}
