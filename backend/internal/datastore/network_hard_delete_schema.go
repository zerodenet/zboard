package datastore

import (
	"fmt"
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const networkHardDeleteVersion = "0096_network_hard_delete.up.sql"

func preflightNetworkHardDeleteSchema(db *gorm.DB) error {
	if !db.Migrator().HasTable(&schemaMigration{}) || db.Migrator().HasTable(&model.ProtocolAccountingEndpoint{}) {
		return nil
	}
	var applied int64
	if err := db.Model(&schemaMigration{}).Where("version = ?", networkHardDeleteVersion).Count(&applied).Error; err != nil {
		return err
	}
	if applied != 0 {
		return fmt.Errorf("recorded deleted protocol accounting table is missing")
	}
	return nil
}

func reconcileNetworkHardDeleteSchema(db *gorm.DB) error {
	if !db.Migrator().HasTable(&model.ProtocolAccountingEndpoint{}) {
		if err := db.Migrator().CreateTable(&model.ProtocolAccountingEndpoint{}); err != nil {
			return err
		}
	}
	if !IsSQLite(db) {
		// Only detach history and attribution. Live topology, certificates,
		// DNS and publication state keep their existing ownership constraints.
		constraints := []struct{ table, name string }{
			{"protocol_credentials", "fk_protocol_credentials_endpoint"},
			{"protocol_credentials", "fk_protocol_credentials_node"},
			{"flow_usages", "fk_flow_usages_endpoint"},
			{"flow_usages", "fk_flow_usages_node"},
			{"traffic_records", "fk_traffic_node"},
			{"traffic_records", "fk_traffic_protocol_endpoint"},
			{"protocol_deployments", "fk_protocol_deployments_endpoint"},
			{"protocol_deployments", "fk_protocol_deployments_node"},
			{"node_operations", "fk_node_operations_node"},
			{"certificate_operations", "fk_certificate_operations_certificate"},
			{"certificate_operations", "fk_certificate_operations_node"},
		}
		for _, fk := range constraints {
			if err := dropMySQLForeignKey(db, fk.table, fk.name); err != nil {
				return err
			}
		}
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: networkHardDeleteVersion, AppliedAt: time.Now().UTC()}).Error
}
