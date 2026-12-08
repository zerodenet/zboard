package datastore

import (
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const nodePullControlPlaneVersion = "0109_node_pull_control_plane.up.sql"

func reconcileNodePullControlPlaneSchema(db *gorm.DB) error {
	if !db.Migrator().HasTable("nodes") {
		return nil
	}
	if !db.Migrator().HasColumn("nodes", "control_pull_last_seen_at") {
		if IsSQLite(db) {
			if err := db.Exec("ALTER TABLE nodes ADD COLUMN control_pull_last_seen_at datetime NULL").Error; err != nil {
				return err
			}
		} else {
			if err := nativeSettlementDDL(db, "ALTER TABLE `nodes` ADD COLUMN `control_pull_last_seen_at` DATETIME(3) NULL AFTER `connector_last_seen_at`"); err != nil {
				return err
			}
		}
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{
		Version:   nodePullControlPlaneVersion,
		AppliedAt: time.Now().UTC(),
	}).Error
}
