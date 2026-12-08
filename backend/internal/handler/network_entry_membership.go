package handler

import (
	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/networkstore"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

const credentialMembershipSQL = networkstore.CredentialMembershipSQL

func credentialMemberships(db *gorm.DB) *gorm.DB {
	return db.Table(credentialMembershipSQL + " AS node_group_endpoints")
}

func credentialMembershipJoin(condition string) string {
	return "JOIN " + credentialMembershipSQL + " AS node_group_endpoints ON " + condition
}

func loadNodeGroupNetworkEntryIDs(db *gorm.DB, group *model.NodeGroup) error {
	group.NetworkEntryIDs = []uint{}
	var rows []struct {
		ID            uint
		LegacyEntryID *uint
	}
	if err := db.Table("node_group_endpoints AS m").
		Select("pe.id, pe.legacy_entry_id").
		Joins("JOIN protocol_endpoints AS pe ON pe.id = m.protocol_endpoint_id").
		Where("m.node_group_id = ? AND pe.service_kind = ? AND pe.deleted_at IS NULL", group.ID, "forward").
		Order("m.sort_order, m.id").Scan(&rows).Error; err != nil {
		return err
	}
	for _, r := range rows {
		if r.LegacyEntryID != nil && *r.LegacyEntryID != 0 {
			group.NetworkEntryIDs = append(group.NetworkEntryIDs, *r.LegacyEntryID)
		} else {
			group.NetworkEntryIDs = append(group.NetworkEntryIDs, r.ID)
		}
	}
	return nil
}

func loadNetworkEntryMemberships(db *gorm.DB, entryID uint) ([]protocolEndpointNodeGroupMembership, error) {
	rows := []protocolEndpointNodeGroupMembership{}
	err := db.Table("node_group_endpoints membership").
		Select("membership.node_group_id, node_groups.name, node_groups.code, node_groups.description, node_groups.is_enabled, node_groups.revision, membership.sort_order").
		Joins("JOIN node_groups ON node_groups.id = membership.node_group_id").
		Joins("JOIN protocol_endpoints AS pe ON pe.id = membership.protocol_endpoint_id").
		Where("pe.service_kind = ? AND (pe.legacy_entry_id = ? OR pe.id = ?)", "forward", entryID, entryID).
		Order("node_groups.id").Scan(&rows).Error
	return rows, err
}
