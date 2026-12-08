package datastore

import (
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const universalEgressPoolSelectorVersion = "0106_universal_egress_pool_selector.up.sql"

func reconcileUniversalEgressSchema(db *gorm.DB) error {
	if !db.Migrator().HasColumn("protocol_endpoints", "egress_proxy_pool_id") {
		if IsSQLite(db) {
			if err := db.Exec("ALTER TABLE protocol_endpoints ADD COLUMN egress_proxy_pool_id integer").Error; err != nil {
				return err
			}
		} else {
			if err := nativeSettlementDDL(db, "ALTER TABLE `protocol_endpoints` ADD COLUMN `egress_proxy_pool_id` bigint unsigned NULL, ADD INDEX `idx_protocol_endpoints_egress_proxy_pool_id` (`egress_proxy_pool_id`)"); err != nil {
				return err
			}
		}
	}
	if IsSQLite(db) {
		if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_protocol_endpoints_egress_proxy_pool_id ON protocol_endpoints(egress_proxy_pool_id)").Error; err != nil {
			return err
		}
	}
	if !db.Migrator().HasColumn("protocol_endpoints", "egress_pool_selector") {
		if IsSQLite(db) {
			if err := db.Exec("ALTER TABLE protocol_endpoints ADD COLUMN egress_pool_selector text NOT NULL DEFAULT ''").Error; err != nil {
				return err
			}
		} else {
			if err := nativeSettlementDDL(db, "ALTER TABLE `protocol_endpoints` ADD COLUMN `egress_pool_selector` text"); err != nil {
				return err
			}
		}
	}
	if db.Migrator().HasTable("network_entries") && !db.Migrator().HasColumn("network_entries", "proxy_pool_selector") {
		if IsSQLite(db) {
			if err := db.Exec("ALTER TABLE network_entries ADD COLUMN proxy_pool_selector text NOT NULL DEFAULT ''").Error; err != nil {
				return err
			}
		} else {
			if err := nativeSettlementDDL(db, "ALTER TABLE `network_entries` ADD COLUMN `proxy_pool_selector` text"); err != nil {
				return err
			}
		}
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: universalEgressPoolSelectorVersion, AppliedAt: time.Now().UTC()}).Error
}
