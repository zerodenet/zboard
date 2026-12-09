package datastore

import (
	"fmt"
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const unifiedProtocolServicesVersion = "0108_unified_protocol_services.up.sql"

func reconcileUnifiedProtocolServicesSchema(db *gorm.DB) error {
	// 1. Add unified columns to protocol_endpoints idempotently.
	columns := []struct {
		name      string
		sqliteDDL string
		mysqlDDL  string
	}{
		{"service_kind", "ALTER TABLE protocol_endpoints ADD COLUMN service_kind varchar(16) NOT NULL DEFAULT 'listener'", "ALTER TABLE `protocol_endpoints` ADD COLUMN `service_kind` varchar(16) NOT NULL DEFAULT 'listener'"},
		{"deployment_mode", "ALTER TABLE protocol_endpoints ADD COLUMN deployment_mode varchar(16) NOT NULL DEFAULT 'managed'", "ALTER TABLE `protocol_endpoints` ADD COLUMN `deployment_mode` varchar(16) NOT NULL DEFAULT 'managed'"},
		{"forward_network", "ALTER TABLE protocol_endpoints ADD COLUMN forward_network varchar(16) NOT NULL DEFAULT ''", "ALTER TABLE `protocol_endpoints` ADD COLUMN `forward_network` varchar(16) NOT NULL DEFAULT ''"},
		{"forward_path_config", "ALTER TABLE protocol_endpoints ADD COLUMN forward_path_config text NOT NULL DEFAULT ''", "ALTER TABLE `protocol_endpoints` ADD COLUMN `forward_path_config` text NULL"},
		{"delivery_required", "ALTER TABLE protocol_endpoints ADD COLUMN delivery_required integer NOT NULL DEFAULT 0", "ALTER TABLE `protocol_endpoints` ADD COLUMN `delivery_required` tinyint(1) NOT NULL DEFAULT 0"},
		{"revision", "ALTER TABLE protocol_endpoints ADD COLUMN revision integer NOT NULL DEFAULT 1", "ALTER TABLE `protocol_endpoints` ADD COLUMN `revision` bigint unsigned NOT NULL DEFAULT 1"},
		{"legacy_entry_id", "ALTER TABLE protocol_endpoints ADD COLUMN legacy_entry_id integer NULL", "ALTER TABLE `protocol_endpoints` ADD COLUMN `legacy_entry_id` bigint unsigned NULL"},
	}
	var deliveryRecorded int64
	if db.Migrator().HasTable("schema_migrations") {
		_ = db.Table("schema_migrations").Where("version = ?", credentialDeliverySchemaVersion).Count(&deliveryRecorded).Error
	}
	for _, col := range columns {
		if db.Migrator().HasColumn("protocol_endpoints", col.name) {
			continue
		}
		if col.name == "delivery_required" && deliveryRecorded > 0 && !db.Migrator().HasTable("network_entries") {
			// Post-0108 missing delivery_required must be repaired fail-closed (DEFAULT true)
			// by reconcileCredentialDeliverySchema instead of defaulting to false.
			continue
		}
		if IsSQLite(db) {
			if err := db.Exec(col.sqliteDDL).Error; err != nil {
				return err
			}
		} else {
			if err := nativeSettlementDDL(db, col.mysqlDDL); err != nil {
				return err
			}
		}
	}

	if IsSQLite(db) {
		if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_protocol_endpoints_service_kind ON protocol_endpoints(service_kind)").Error; err != nil {
			return err
		}
		if err := db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS ux_protocol_endpoints_legacy_entry_id ON protocol_endpoints(legacy_entry_id)").Error; err != nil {
			return err
		}
		// Ensure protocol_endpoints.node_id is nullable so external forward services
		// can store node_id = NULL without violating NOT NULL.
		type pragmaCol struct {
			Name    string `gorm:"column:name"`
			NotNull int    `gorm:"column:notnull"`
		}
		var cols []pragmaCol
		if err := db.Raw("PRAGMA table_info(protocol_endpoints)").Scan(&cols).Error; err != nil {
			return err
		}
		for _, c := range cols {
			if c.Name == "node_id" && c.NotNull == 1 {
				if err := db.Migrator().AlterColumn(&model.ProtocolEndpoint{}, "NodeID"); err != nil {
					return err
				}
				break
			}
		}
	} else {
		if !db.Migrator().HasIndex("protocol_endpoints", "idx_protocol_endpoints_service_kind") {
			if err := nativeSettlementDDL(db, "ALTER TABLE `protocol_endpoints` ADD INDEX `idx_protocol_endpoints_service_kind` (`service_kind`)"); err != nil {
				return err
			}
		}
		if !db.Migrator().HasIndex("protocol_endpoints", "ux_protocol_endpoints_legacy_entry_id") {
			if err := nativeSettlementDDL(db, "ALTER TABLE `protocol_endpoints` ADD UNIQUE INDEX `ux_protocol_endpoints_legacy_entry_id` (`legacy_entry_id`)"); err != nil {
				return err
			}
		}
		var nullable string
		if err := db.Raw("SELECT IS_NULLABLE FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'protocol_endpoints' AND COLUMN_NAME = 'node_id'").Scan(&nullable).Error; err != nil {
			return err
		}
		if nullable != "YES" {
			if err := nativeSettlementDDL(db, "ALTER TABLE `protocol_endpoints` MODIFY COLUMN `node_id` bigint unsigned NULL"); err != nil {
				return err
			}
		}
	}

	// 2. Migrate any existing rows from legacy network_entries & node_group_network_entries
	// into the single authoritative protocol_endpoints & node_group_endpoints tables, then drop legacy tables.
	if db.Migrator().HasTable("network_entries") {
		if err := db.Transaction(func(tx *gorm.DB) error {
			type legacyEntry struct {
				ID                uint
				NodeID            *uint
				EndpointID        uint
				Name              string
				Address           string
				ListenAddress     string
				Port              int
				PublicPort        int
				Network           string
				DeploymentMode    string
				DeliverySortOrder *int
				ProxyPoolID       *uint
				ProxyPoolSelector string
				PathConfig        string
				Enabled           bool
				DeliveryRequired  bool
				Revision          uint64
				CreatedAt         time.Time
				UpdatedAt         time.Time
			}
			var entries []legacyEntry
			selectCols := "id, node_id, endpoint_id, name, address, port, public_port, network, enabled, created_at, updated_at"
			for _, optionalCol := range []string{
				"listen_address", "deployment_mode", "delivery_sort_order",
				"proxy_pool_id", "path_config", "delivery_required", "revision", "proxy_pool_selector",
			} {
				if tx.Migrator().HasColumn("network_entries", optionalCol) {
					selectCols += ", " + optionalCol
				}
			}
			if err := tx.Table("network_entries").Select(selectCols).Order("id ASC").Scan(&entries).Error; err != nil {
				return err
			}
			var maxLegacyID uint
			for _, entry := range entries {
				if entry.ID > maxLegacyID {
					maxLegacyID = entry.ID
				}
				var existingCount int64
				if err := tx.Unscoped().Model(&model.ProtocolEndpoint{}).Where("legacy_entry_id = ?", entry.ID).Count(&existingCount).Error; err != nil {
					return err
				}
				if existingCount > 0 {
					continue
				}
				var landing model.ProtocolEndpoint
				_ = tx.Unscoped().Select("protocol, multiplier_milli, sort_order").First(&landing, entry.EndpointID).Error
				sortOrder := landing.SortOrder
				if entry.DeliverySortOrder != nil {
					sortOrder = *entry.DeliverySortOrder
				}
				multiplier := landing.MultiplierMilli
				if multiplier <= 0 {
					multiplier = 1000
				}
				egressProto := ""
				if entry.ProxyPoolID != nil && *entry.ProxyPoolID > 0 {
					egressProto = "proxy_pool"
				}
				parentID := entry.EndpointID
				legacyID := entry.ID
				row := model.ProtocolEndpoint{
					ServiceKind:        "forward",
					DeploymentMode:     entry.DeploymentMode,
					ForwardNetwork:     entry.Network,
					ForwardPathConfig:  entry.PathConfig,
					DeliveryRequired:   entry.DeliveryRequired,
					Revision:           entry.Revision,
					LegacyEntryID:      &legacyID,
					Name:               entry.Name,
					RuntimeKey:         fmt.Sprintf("forward-%d", entry.ID),
					Protocol:           landing.Protocol,
					Address:            entry.Address,
					ListenAddress:      entry.ListenAddress,
					Port:               entry.Port,
					PublicPort:         entry.PublicPort,
					ParentProtocolID:   &parentID,
					MultiplierMilli:    multiplier,
					ServerConfig:       "{}",
					EgressProtocol:     egressProto,
					EgressProxyPoolID:  entry.ProxyPoolID,
					EgressPoolSelector: entry.ProxyPoolSelector,
					ClientConfig:       "{}",
					OptionalConfig:     "{}",
					Tags:               "[]",
					IsActive:           entry.Enabled,
					SortOrder:          sortOrder,
					CreatedAt:          entry.CreatedAt,
					UpdatedAt:          entry.UpdatedAt,
				}
				if row.DeploymentMode == "" {
					row.DeploymentMode = "managed"
				}
				if row.ForwardNetwork == "" {
					row.ForwardNetwork = "tcp_udp"
				}
				if row.ListenAddress == "" {
					row.ListenAddress = "0.0.0.0"
				}
				if row.Revision == 0 {
					row.Revision = 1
				}
				active := entry.Enabled
				if entry.NodeID != nil && *entry.NodeID > 0 && row.DeploymentMode != "external" {
					row.NodeID = *entry.NodeID
					insert := struct {
						*model.ProtocolEndpoint `gorm:"embedded"`
						Active                  *bool `gorm:"column:is_active"`
					}{ProtocolEndpoint: &row, Active: &active}
					if err := tx.Table("protocol_endpoints").Create(&insert).Error; err != nil {
						return err
					}
				} else {
					insert := struct {
						*model.ProtocolEndpoint `gorm:"embedded"`
						Active                  *bool `gorm:"column:is_active"`
					}{ProtocolEndpoint: &row, Active: &active}
					if err := tx.Table("protocol_endpoints").Omit("node_id").Create(&insert).Error; err != nil {
						return err
					}
				}
			}

			if tx.Migrator().HasTable("node_group_network_entries") {
				insertSQL := `INSERT INTO node_group_endpoints (node_group_id, protocol_endpoint_id, sort_order, created_at)
					SELECT m.node_group_id, pe.id, m.sort_order, m.created_at
					FROM node_group_network_entries AS m
					JOIN protocol_endpoints AS pe ON pe.legacy_entry_id = m.network_entry_id`
				if IsSQLite(tx) {
					insertSQL = "INSERT OR IGNORE" + insertSQL[len("INSERT"):]
				} else {
					insertSQL = "INSERT IGNORE" + insertSQL[len("INSERT"):]
				}
				if err := tx.Exec(insertSQL).Error; err != nil {
					return err
				}
			}

			// Bump auto-increment past maxLegacyID so newly created forward rows
			// naturally have id == legacy_entry_id with zero collision.
			if maxLegacyID > 0 {
				var maxEndpointID uint
				if err := tx.Unscoped().Model(&model.ProtocolEndpoint{}).Select("COALESCE(MAX(id), 0)").Scan(&maxEndpointID).Error; err != nil {
					return err
				}
				nextID := max(maxEndpointID, maxLegacyID) + 1
				if IsSQLite(tx) {
					var seqTable int64
					if err := tx.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='sqlite_sequence'").Scan(&seqTable).Error; err == nil && seqTable > 0 {
						_ = tx.Exec("UPDATE sqlite_sequence SET seq = MAX(seq, ?) WHERE name = 'protocol_endpoints'", nextID-1).Error
					}
				} else {
					if err := tx.Exec(fmt.Sprintf("ALTER TABLE `protocol_endpoints` AUTO_INCREMENT = %d", nextID)).Error; err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			return err
		}

		if db.Migrator().HasTable("node_group_network_entries") {
			if err := db.Migrator().DropTable("node_group_network_entries"); err != nil {
				return err
			}
		}
		if err := db.Migrator().DropTable("network_entries"); err != nil {
			return err
		}
	}

	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: unifiedProtocolServicesVersion, AppliedAt: time.Now().UTC()}).Error
}
