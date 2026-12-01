package datastore

import (
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const orderCatalogHistoryVersion = "0097_order_catalog_history.up.sql"

func reconcileOrderCatalogHistorySchema(db *gorm.DB) error {
	// The orders' IDs and snapshots describe the sale at checkout.
	for _, name := range []string{"fk_order_plan", "fk_orders_plan_sku"} {
		if IsSQLite(db) {
			if db.Migrator().HasConstraint("orders", name) {
				if err := db.Migrator().DropConstraint("orders", name); err != nil {
					return err
				}
			}
		} else if err := dropMySQLForeignKey(db, "orders", name); err != nil {
			return err
		}
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: orderCatalogHistoryVersion, AppliedAt: time.Now().UTC()}).Error
}

func dropMySQLForeignKey(db *gorm.DB, table, name string) error {
	var exists int64
	if err := db.Raw(`SELECT COUNT(*) FROM information_schema.REFERENTIAL_CONSTRAINTS
		WHERE CONSTRAINT_SCHEMA = DATABASE() AND TABLE_NAME = ? AND CONSTRAINT_NAME = ?`, table, name).Scan(&exists).Error; err != nil {
		return err
	}
	if exists == 0 {
		return nil
	}
	return nativeSettlementDDL(db, "ALTER TABLE `"+table+"` DROP FOREIGN KEY `"+name+"`, ALGORITHM=INPLACE, LOCK=NONE")
}
