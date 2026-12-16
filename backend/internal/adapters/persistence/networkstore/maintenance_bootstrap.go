package networkstore

import (
	"context"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Maintenance owns the transactions shared by bootstrap and host maintenance.
type Maintenance struct{ db *gorm.DB }

func NewMaintenance(db *gorm.DB) Maintenance { return Maintenance{db: db} }

func (s Maintenance) SiteURL(ctx context.Context) (string, error) {
	var site model.Installation
	err := s.db.WithContext(ctx).Select("site_url").First(&site, 1).Error
	return site.SiteURL, err
}

// ConsumeBootstrap serializes token validation and usage updates on the node row.
// The caller supplies the configuration codec, and cannot modify unrelated columns.
func (s Maintenance) ConsumeBootstrap(ctx context.Context, nodeID uint, consume func(model.Node) (string, error)) (node model.Node, err error) {
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&node, nodeID).Error; err != nil {
			return err
		}
		cfg, err := consume(node)
		if err != nil {
			return err
		}
		if err := tx.Model(&node).Update("config", cfg).Error; err != nil {
			return err
		}
		node.Config = cfg
		return nil
	})
	return
}

func (s Maintenance) EnsureTrafficCredential(ctx context.Context, nodeID uint, ciphertext, prefix string) error {
	return s.db.WithContext(ctx).Model(&model.Node{}).Where("id = ? AND traffic_secret = '' AND traffic_secret_revoked_at IS NULL", nodeID).Updates(map[string]any{"traffic_secret": ciphertext, "traffic_secret_prefix": prefix, "traffic_secret_revoked_at": nil}).Error
}

func (s Maintenance) ActivateConnector(ctx context.Context, nodeID uint, ciphertext, prefix string) error {
	return s.db.WithContext(ctx).Model(&model.Node{}).Where("id = ?", nodeID).Updates(map[string]any{"node_credential": ciphertext, "node_credential_prefix": prefix, "node_credential_revoked_at": nil}).Error
}

func (s Maintenance) BeginBootstrap(ctx context.Context, op *model.NodeOperation, probe network.KernelProbe, configSHA string, now time.Time) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Serialize initial installs even before the first kernel state exists.
		var node model.Node
		if err := tx.Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).First(&node, op.NodeID).Error; err != nil {
			return err
		}
		if err := (Maintenance{db: tx}).CheckBlocked(ctx, op.NodeID); err != nil {
			return err
		}
		if err := tx.Create(op).Error; err != nil {
			return err
		}
		nodeID, opID, desiredVersion, desiredSHA := op.NodeID, op.ID, op.DesiredVersion, op.DesiredSHA256
		row := model.NodeKernelState{
			NodeID:              nodeID,
			Status:              "reconciling",
			Phase:               "staging",
			RecommendedAction:   "install",
			PlatformOS:          probe.OperatingSystem,
			Architecture:        probe.Architecture,
			Libc:                probe.Libc,
			DesiredVersion:      desiredVersion,
			DesiredSHA256:       desiredSHA,
			DesiredConfigSHA256: configSHA,
			ServiceStatus:       "unknown",
			ControlStatus:       "unknown",
			ActiveOperationID:   &opID,
			LastDetectedAt:      &now,
		}

		return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "node_id"}}, DoUpdates: clause.AssignmentColumns([]string{"status", "phase", "platform_os", "architecture", "libc", "desired_version", "desired_sha256", "desired_config_sha256", "active_operation_id", "last_error", "last_detected_at"})}).Create(&row).Error
	})
}
