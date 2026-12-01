package datastore

import (
	"fmt"
	"gorm.io/gorm"
	"strings"

	"github.com/google/uuid"
)

// ClearCopyDestination removes schema defaults only after the caller has
// established that the destination contains no user data. It must never be
// used to turn an occupied destination into an empty migration target.
func ClearCopyDestination(target *gorm.DB) error {
	tables, err := MigrationTables(target)
	if err != nil {
		return err
	}
	return WithCopyDestination(target.Statement.Context, target, func(tx *gorm.DB) error {
		return ClearCopyDestinationRows(tx, tables)
	})
}

// ClearCopyDestinationRows participates in the caller's pinned transaction.
func ClearCopyDestinationRows(tx *gorm.DB, tables []string) error {
	present, err := migrationTableSet(tx)
	if err != nil {
		return fmt.Errorf("inspect target tables: %w", err)
	}
	for index := len(tables) - 1; index >= 0; index-- {
		if present[tables[index]] {
			if err := tx.Exec("DELETE FROM " + quoteIdentifier(tx, tables[index])).Error; err != nil {
				return fmt.Errorf("clear target table %s: %w", tables[index], err)
			}
		}
	}
	return nil
}

func quoteIdentifier(db *gorm.DB, value string) string {
	if IsSQLite(db) {
		return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
	}
	return "`" + strings.ReplaceAll(value, "`", "``") + "`"
}

// The destination owns an empty copy transaction. Reserve removed IDs using
// explicit inserts instead of auto-increment DDL, which would commit on MySQL.
func preserveCopiedResourceAllocators(tx *gorm.DB, sourceTables map[string]bool) error {
	for _, item := range []struct {
		history, column, live string
		seed                  map[string]any
	}{
		{"orders", "plan_id", "plans", map[string]any{"name": uuid.NewString(), "slug": uuid.NewString(), "node_group_id": 0}},
		{"orders", "plan_sku_id", "plan_skus", map[string]any{
			"plan_id": 0, "name": "", "code": uuid.NewString(), "billing_unit": "", "billing_value": 1,
			"price_cents": 0, "currency": "", "traffic_bytes": 0, "device_limit": 0,
		}},
		{"node_retirements", "node_id", "nodes", map[string]any{"config": "{}"}},
		{"protocol_accounting_endpoints", "id", "protocol_endpoints", map[string]any{
			"node_id": 0, "name": "", "runtime_key": uuid.NewString(), "protocol": "", "address": "", "port": 0, "public_port": 0,
		}},
	} {
		if !sourceTables[item.history] || !sourceTables[item.live] {
			continue
		}
		var retired, current uint
		if err := tx.Table(item.history).Select("COALESCE(MAX(" + item.column + "), 0)").Scan(&retired).Error; err != nil {
			return err
		}
		if err := tx.Table(item.live).Select("COALESCE(MAX(id), 0)").Scan(&current).Error; err != nil {
			return err
		}
		if retired <= current {
			continue
		}
		item.seed["id"] = retired
		if err := tx.Table(item.live).Create(item.seed).Error; err != nil {
			return fmt.Errorf("reserve copied %s IDs: %w", item.live, err)
		}
		if err := tx.Table(item.live).Where("id = ?", retired).Delete(nil).Error; err != nil {
			return err
		}
	}
	return nil
}
