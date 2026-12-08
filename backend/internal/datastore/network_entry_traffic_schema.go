package datastore

import (
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const networkEntryTrafficMeteringVersion = "0107_network_entry_traffic_metering.up.sql"

func reconcileNetworkEntryTrafficSchema(db *gorm.DB) error {
	if IsSQLite(db) {
		if err := db.AutoMigrate(&model.NetworkEntryFlowCursor{}, &model.NetworkEntryHour{}); err != nil {
			return err
		}
	} else {
		if !db.Migrator().HasTable("network_entry_flow_cursors") {
			if err := nativeSettlementDDL(db, "CREATE TABLE IF NOT EXISTS `network_entry_flow_cursors` (`id` varchar(64) NOT NULL, `bytes_up` bigint NOT NULL, `bytes_down` bigint NOT NULL, PRIMARY KEY (`id`)) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci"); err != nil {
				return err
			}
		}
		if !db.Migrator().HasTable("network_entry_hours") {
			if err := nativeSettlementDDL(db, "CREATE TABLE IF NOT EXISTS `network_entry_hours` (`network_entry_id` bigint unsigned NOT NULL, `hour` bigint NOT NULL, `bytes_up` bigint NOT NULL, `bytes_down` bigint NOT NULL, PRIMARY KEY (`network_entry_id`, `hour`), KEY `idx_network_entry_hour` (`hour`)) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci"); err != nil {
				return err
			}
		}
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: networkEntryTrafficMeteringVersion, AppliedAt: time.Now().UTC()}).Error
}
