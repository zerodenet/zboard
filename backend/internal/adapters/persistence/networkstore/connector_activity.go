package networkstore

import (
	"context"
	"strings"
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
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
	updates := map[string]any{
		"connector_last_seen_at": at,
		"last_seen_at":           at,
		"is_online":              true,
	}
	if kernelVersion != "" {
		updates["version"] = strings.TrimPrefix(kernelVersion, "v")
	}
	return s.DB.WithContext(ctx).Model(&model.Node{}).Where("id = ?", nodeID).Updates(updates).Error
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
