package datastore

import (
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const flexibleCatalogGroupDeletionVersion = "0105_flexible_catalog_group_deletion.up.sql"

func reconcileFlexibleCatalogGroupDeletionSchema(db *gorm.DB) error {
	// Flexible binding: deleting a node group unlinks plans/subscriptions rather
	// than blocking, and deleting a retired catalog SKU preserves terminal
	// historical subscription rows.
	targets := []struct {
		table string
		name  string
	}{
		{table: "plans", name: "fk_plans_node_group"},
		{table: "subscriptions", name: "fk_subscriptions_node_group"},
		{table: "subscriptions", name: "fk_subscriptions_plan_sku"},
	}
	for _, target := range targets {
		if IsSQLite(db) {
			if db.Migrator().HasConstraint(target.table, target.name) {
				if err := db.Migrator().DropConstraint(target.table, target.name); err != nil {
					return err
				}
			}
		} else if err := dropMySQLForeignKey(db, target.table, target.name); err != nil {
			return err
		}
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: flexibleCatalogGroupDeletionVersion, AppliedAt: time.Now().UTC()}).Error
}
