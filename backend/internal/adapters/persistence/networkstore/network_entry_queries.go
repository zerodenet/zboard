package networkstore

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

type NetworkEntryQueries struct {
	DB *gorm.DB
}

type networkEntryQueryRow struct {
	RowID             uint
	ListenAddress     string
	DeploymentMode    string
	ID                uint
	ProxyPoolID       *uint
	ProxyPoolSelector string
	DeliverySortOrder *int
	Network           string
	Name              string
	NodeID            uint
	EndpointID        uint
	Address           string
	Port              int
	PublicPort        int
	Enabled           bool
	Revision          uint64
	CreatedAt         time.Time
	UpdatedAt         time.Time
	ServiceKind       string
	ParentProtocolID  uint
	LandingNodeID     uint
	HasPath           bool
	NodeEnabled       bool
	NodeLastSeenAt    *time.Time
	NodeName          string
	EndpointName      string
}

type networkEntryMembershipRow struct {
	NetworkEntryID uint
	NodeGroupID    uint
	Name           string
	Code           string
	Description    string
	IsEnabled      bool
	Revision       uint64
	SortOrder      int
}

func (q NetworkEntryQueries) ListNetworkEntries(ctx context.Context, actor uint) (result []network.NetworkEntryListItem, err error) {
	if q.DB == nil {
		return nil, network.ErrNetworkEntryQueryUnavailable
	}
	if _, err := providerAdmin(q.DB.WithContext(ctx), actor); err != nil {
		if errors.Is(err, network.ErrProviderPermission) {
			return nil, network.ErrNetworkEntryQueryPermission
		}
		return nil, err
	}
	return q.loadEntries(ctx, nil)
}
func (q NetworkEntryQueries) loadEntries(ctx context.Context, ids []uint) (result []network.NetworkEntryListItem, err error) {
	if q.DB == nil {
		return nil, network.ErrNetworkEntryQueryUnavailable
	}
	err = q.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		rows := make([]networkEntryQueryRow, 0)
		rowsQuery := tx.Table("protocol_endpoints AS entry").
			Select(`entry.id AS row_id, entry.deployment_mode, COALESCE(entry.legacy_entry_id, entry.id) AS id,
				entry.egress_proxy_pool_id AS proxy_pool_id, entry.egress_pool_selector AS proxy_pool_selector,
				entry.sort_order AS delivery_sort_order, entry.forward_network AS network, entry.name,
				COALESCE(entry.node_id, 0) AS node_id, COALESCE(entry.parent_protocol_id, 0) AS endpoint_id,
				entry.address, entry.listen_address, entry.port, entry.public_port, entry.is_active AS enabled,
				entry.revision, entry.created_at, entry.updated_at,
				'forward' AS service_kind, COALESCE(entry.parent_protocol_id, 0) AS parent_protocol_id,
				landing.node_id AS landing_node_id,
				CASE WHEN COALESCE(entry.forward_path_config, '') = '' THEN 0 ELSE 1 END AS has_path,
				nodes.is_enabled AS node_enabled, nodes.connector_last_seen_at AS node_last_seen_at, nodes.name AS node_name, landing.name AS endpoint_name`).
			Joins("LEFT JOIN nodes ON nodes.id = entry.node_id").
			Joins("JOIN protocol_endpoints AS landing ON landing.id = entry.parent_protocol_id").
			Where("entry.service_kind = ? AND entry.deleted_at IS NULL", "forward").
			Where("landing.deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM nodes AS ln WHERE ln.id = landing.node_id AND ln.lifecycle_status = ?)", "archived").
			Where("nodes.lifecycle_status IS NULL OR nodes.lifecycle_status <> ?", "archived").
			Order("COALESCE(entry.legacy_entry_id, entry.id) DESC")
		if len(ids) > 0 {
			rowsQuery = rowsQuery.Where("COALESCE(entry.legacy_entry_id, entry.id) IN ?", ids)
		}
		if err := rowsQuery.Scan(&rows).Error; err != nil {
			return err
		}
		result = make([]network.NetworkEntryListItem, 0, len(rows))
		if len(rows) == 0 {
			return nil
		}

		entryIDs := make([]uint, 0, len(rows))
		rowIDs := make([]uint, 0, len(rows))
		publicByRowID := make(map[uint]uint, len(rows))
		nodeIDs := make([]uint, 0, len(rows)*2)
		for _, row := range rows {
			entryIDs = append(entryIDs, row.ID)
			rowIDs = append(rowIDs, row.RowID)
			publicByRowID[row.RowID] = row.ID
			nodeIDs = append(nodeIDs, row.NodeID, row.LandingNodeID)
		}
		nodeIDs = uniqueSortedIDs(nodeIDs)

		publications := make([]model.NodeConfigPublish, 0)
		if err := tx.Select("node_id", "last_error").Where("node_id IN ?", nodeIDs).Find(&publications).Error; err != nil {
			return err
		}
		publicationByNode := make(map[uint]model.NodeConfigPublish, len(publications))
		for _, publication := range publications {
			publicationByNode[publication.NodeID] = publication
		}

		memberships := make([]networkEntryMembershipRow, 0)
		if err := tx.Table("node_group_endpoints AS membership").
			Select("membership.protocol_endpoint_id AS network_entry_id, membership.node_group_id, node_groups.name, node_groups.code, node_groups.description, node_groups.is_enabled, node_groups.revision, membership.sort_order").
			Joins("JOIN node_groups ON node_groups.id = membership.node_group_id").
			Where("membership.protocol_endpoint_id IN ?", rowIDs).
			Order("membership.protocol_endpoint_id, node_groups.id").Scan(&memberships).Error; err != nil {
			return err
		}
		membershipsByEntry := make(map[uint][]network.NetworkEntryMembership, len(rows))
		namesByEntry := make(map[uint][]networkEntryGroupName, len(rows))
		for _, membership := range memberships {
			pubID := publicByRowID[membership.NetworkEntryID]
			membershipsByEntry[pubID] = append(membershipsByEntry[pubID], network.NetworkEntryMembership{
				NodeGroupID: membership.NodeGroupID, Name: membership.Name, Code: membership.Code,
				Description: membership.Description, IsEnabled: membership.IsEnabled,
				Revision: membership.Revision, SortOrder: membership.SortOrder,
			})
			namesByEntry[pubID] = append(namesByEntry[pubID], networkEntryGroupName{ID: membership.NodeGroupID, Name: membership.Name})
		}

		type entryTrafficRow struct {
			NetworkEntryID uint
			BytesUp        int64
			BytesDown      int64
			TodayTotal     int64
		}
		todayStart := time.Now().UTC().Truncate(24 * time.Hour).Unix()
		trafficRows := make([]entryTrafficRow, 0)
		if err := tx.Model(&model.NetworkEntryHour{}).
			Select("network_entry_id, SUM(bytes_up) AS bytes_up, SUM(bytes_down) AS bytes_down, SUM(CASE WHEN hour >= ? THEN bytes_up + bytes_down ELSE 0 END) AS today_total", todayStart).
			Where("network_entry_id IN ?", entryIDs).
			Group("network_entry_id").Scan(&trafficRows).Error; err != nil {
			return err
		}
		trafficByEntry := make(map[uint]entryTrafficRow, len(trafficRows))
		for _, row := range trafficRows {
			trafficByEntry[row.NetworkEntryID] = row
		}

		for _, row := range rows {
			traffic, observed := trafficByEntry[row.ID]
			item := network.NetworkEntryListItem{
				NetworkEntryRecord: network.NetworkEntryRecord{
					DeploymentMode: row.DeploymentMode, ID: row.ID, ProxyPoolID: row.ProxyPoolID, ProxyPoolSelector: row.ProxyPoolSelector, DeliverySortOrder: row.DeliverySortOrder,
					Network: row.Network, Name: row.Name, NodeID: row.NodeID, EndpointID: row.EndpointID,
					Address: row.Address, ListenAddress: row.ListenAddress, Port: row.Port, PublicPort: row.PublicPort, Enabled: row.Enabled,
					Revision: row.Revision, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
				},
				ServiceKind: row.ServiceKind, ParentProtocolID: row.ParentProtocolID,
				LandingNodeID: row.LandingNodeID, HasPath: row.HasPath,
				NodeEnabled: row.NodeEnabled, NodeOnline: row.NodeEnabled && row.NodeLastSeenAt != nil && !row.NodeLastSeenAt.Before(time.Now().UTC().Add(-2*time.Minute)), NodeLastSeenAt: row.NodeLastSeenAt, NodeName: row.NodeName, EndpointName: row.EndpointName,
				Memberships: make([]network.NetworkEntryMembership, 0), NodeGroupNames: make([]string, 0),
				TunnelBytesUp: traffic.BytesUp, TunnelBytesDown: traffic.BytesDown,
				TunnelBytesTotal: traffic.BytesUp + traffic.BytesDown,
				TunnelBytesToday: traffic.TodayTotal,
				TunnelObserved:   observed,
			}
			item.Memberships = append(item.Memberships, membershipsByEntry[row.ID]...)
			names := namesByEntry[row.ID]
			sort.Slice(names, func(i, j int) bool {
				if names[i].Name != names[j].Name {
					return names[i].Name < names[j].Name
				}
				return names[i].ID < names[j].ID
			})
			for _, name := range names {
				item.NodeGroupNames = append(item.NodeGroupNames, name.Name)
			}
			first, firstOK := publicationByNode[row.NodeID]
			second, secondOK := publicationByNode[row.LandingNodeID]
			item.Pending = firstOK || secondOK
			if firstOK {
				item.LastError = first.LastError
			}
			if secondOK && (second.LastError > item.LastError || second.LastError == item.LastError && second.NodeID < first.NodeID) {
				item.LastError = second.LastError
			}
			result = append(result, item)
		}
		return nil
	})
	return
}

type networkEntryGroupName struct {
	ID   uint
	Name string
}

func uniqueSortedIDs(values []uint) []uint {
	set := make(map[uint]struct{}, len(values))
	for _, value := range values {
		if value != 0 {
			set[value] = struct{}{}
		}
	}
	result := make([]uint, 0, len(set))
	for value := range set {
		result = append(result, value)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}
