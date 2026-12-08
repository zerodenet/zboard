package networkstore

import (
	"errors"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"sort"
	"time"
)

// Exactly one selector is used by each owning resource transaction.
type TopologySelection struct{ NodeID, EndpointID, EntryID uint }

func RemoveTopologyEntries(tx *gorm.DB, actor uint, selection TopologySelection) (int64, error) {
	selected := 0
	for _, id := range []uint{selection.NodeID, selection.EndpointID, selection.EntryID} {
		if id != 0 {
			selected++
		}
	}
	if selected != 1 {
		return 0, errors.New("exactly one topology removal selector is required")
	}
	query := tx.Model(&model.ProtocolEndpoint{}).Where("service_kind = ?", "forward")
	switch {
	case selection.NodeID != 0:
		query = query.Where("node_id = ? OR parent_protocol_id IN (?)", selection.NodeID, tx.Model(&model.ProtocolEndpoint{}).Select("id").Where("node_id = ? AND service_kind <> ?", selection.NodeID, "forward"))
	case selection.EndpointID != 0:
		query = query.Where("parent_protocol_id = ?", selection.EndpointID)
	default:
		query = query.Where("legacy_entry_id = ? OR id = ?", selection.EntryID, selection.EntryID)
	}
	var entries []model.ProtocolEndpoint
	if err := query.Find(&entries).Error; err != nil {
		return 0, err
	}
	if len(entries) == 0 {
		return 0, nil
	}
	ids := make([]uint, 0, len(entries))
	nodes := map[uint]bool{}
	for _, entry := range entries {
		ids = append(ids, entry.ID)
		if entry.NodeID != 0 && entry.NodeID != selection.NodeID {
			nodes[entry.NodeID] = true
		}
	}
	// Capture affected groups before deleting their entry memberships.
	var groupIDs []uint
	if err := tx.Model(&model.NodeGroupEndpoint{}).Distinct().Where("protocol_endpoint_id IN ?", ids).Pluck("node_group_id", &groupIDs).Error; err != nil {
		return 0, err
	}
	groups := tx.Model(&model.NodeGroupEndpoint{}).Select("node_group_id").Where("protocol_endpoint_id IN ?", ids)
	if err := tx.Model(&model.NodeGroup{}).Where("id IN (?)", groups).Update("revision", gorm.Expr("revision + 1")).Error; err != nil {
		return 0, err
	}
	if err := tx.Where("protocol_endpoint_id IN ?", ids).Delete(&model.NodeGroupEndpoint{}).Error; err != nil {
		return 0, err
	}
	if err := tx.Unscoped().Where("id IN ?", ids).Delete(&model.ProtocolEndpoint{}).Error; err != nil {
		return 0, err
	}
	var admin model.User
	if err := tx.First(&admin, actor).Error; err != nil {
		return 0, err
	}
	// Publish each surviving landing once and reconcile each group once.
	// A removed node must never become a task target.
	var reconcileEndpoint uint
	var reconcileProtocol string
	for _, entry := range entries {
		if entry.ParentProtocolID == nil || *entry.ParentProtocolID == 0 {
			continue
		}
		var endpoint model.ProtocolEndpoint
		if err := tx.First(&endpoint, *entry.ParentProtocolID).Error; err != nil {
			return 0, err
		}
		if endpoint.NodeID != selection.NodeID {
			nodes[endpoint.NodeID] = true
			if reconcileEndpoint == 0 {
				reconcileEndpoint = endpoint.ID
				reconcileProtocol = endpoint.Protocol
			}
		}
	}
	for _, groupID := range groupIDs {
		var group model.NodeGroup
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&group, groupID).Error; err != nil {
			return 0, err
		}
		if _, err := persistNetworkEntryReconcileTask(tx, admin, group, reconcileEndpoint, []string{reconcileProtocol}, time.Now().UTC()); err != nil {
			return 0, err
		}
	}

	surviving := make([]uint, 0, len(nodes))
	for node := range nodes {
		surviving = append(surviving, node)
	}
	sort.Slice(surviving, func(i, j int) bool { return surviving[i] < surviving[j] })
	for _, node := range surviving {
		if err := EnqueuePublication(tx, node, 0, actor); err != nil {
			return 0, err
		}
	}
	return int64(len(entries)), nil
}
func TouchEndpointGroups(tx *gorm.DB, endpointIDs []uint) error {
	if len(endpointIDs) == 0 {
		return nil
	}
	groups := tx.Model(&model.NodeGroupEndpoint{}).Select("node_group_id").Where("protocol_endpoint_id IN ?", endpointIDs)
	return tx.Model(&model.NodeGroup{}).Where("id IN (?)", groups).Update("revision", gorm.Expr("revision + 1")).Error
}
