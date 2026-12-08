package networkstore

import (
	"context"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

// Single-table unified query over protocol_endpoints (both listener and forward
// service kinds) and node_group_endpoints, with zero UNION across legacy tables.
func (s Inventory) serviceQuery(ctx context.Context, input network.ProtocolEndpointInventoryQuery) *gorm.DB {
	membershipJoin := ""
	var identityArgs []any
	if input.GroupID != 0 {
		membershipJoin = " JOIN node_group_endpoints AS membership ON membership.protocol_endpoint_id = pe.id AND membership.node_group_id = ?"
		identityArgs = []any{input.GroupID}
	}
	identitySQL := `(SELECT
		CASE WHEN pe.service_kind = 'forward' THEN 'forward' ELSE 'listener' END AS service_kind,
		CASE WHEN pe.service_kind = 'forward' THEN COALESCE(pe.legacy_entry_id, pe.id) ELSE pe.id END AS id,
		CASE WHEN pe.service_kind = 'forward' THEN COALESCE(pe.parent_protocol_id, 0) ELSE pe.id END AS endpoint_id,
		CASE WHEN pe.service_kind = 'forward' THEN COALESCE(pe.node_id, landing.node_id) ELSE pe.node_id END AS node_id,
		CASE WHEN pe.service_kind = 'forward' THEN landing.node_id ELSE pe.node_id END AS landing_node_id,
		pe.name,
		CASE WHEN pe.service_kind = 'forward' THEN landing.protocol ELSE pe.protocol END AS protocol,
		pe.address,
		pe.port,
		pe.public_port,
		pe.is_active,
		CASE WHEN pe.service_kind = 'forward' THEN landing.multiplier_milli ELSE pe.multiplier_milli END AS multiplier_milli,
		pe.sort_order,
		pe.updated_at
	FROM protocol_endpoints AS pe
	LEFT JOIN protocol_endpoints AS landing ON pe.service_kind = 'forward' AND landing.id = pe.parent_protocol_id` + membershipJoin + `
	WHERE pe.deleted_at IS NULL
	  AND (pe.service_kind <> 'forward' OR (landing.id IS NOT NULL AND landing.deleted_at IS NULL))
	  AND NOT EXISTS (SELECT 1 FROM nodes AS host WHERE host.id = pe.node_id AND host.lifecycle_status = 'archived')
	  AND (pe.service_kind <> 'forward' OR NOT EXISTS (SELECT 1 FROM nodes AS ln WHERE ln.id = landing.node_id AND ln.lifecycle_status = 'archived')))`
	q := s.DB.WithContext(ctx).Table(identitySQL+" AS service", identityArgs...)
	if input.ServiceKind != "all" {
		q = q.Where("service.service_kind = ?", input.ServiceKind)
	}
	if len(input.IDs) > 0 {
		q = q.Where("service.id IN ?", input.IDs)
	}
	if input.NodeID != 0 {
		q = q.Where("service.node_id = ?", input.NodeID)
	}
	if input.Search != "" {
		p := "%" + input.Search + "%"
		q = q.Where("LOWER(service.name) LIKE ? OR LOWER(service.address) LIKE ?", p, p)
	}
	if input.Protocol != "" {
		q = q.Where("service.protocol = ?", input.Protocol)
	}
	if input.Active != nil {
		q = q.Where("service.is_active = ?", *input.Active)
	}

	return q
}

func (s Inventory) listProtocolServices(ctx context.Context, input network.ProtocolEndpointInventoryQuery) (network.ProtocolEndpointInventoryPage, error) {
	q := s.serviceQuery(ctx, input)
	withDeployment := func(base *gorm.DB) *gorm.DB {
		return s.withServicePublicationStatus(ctx, base)
	}
	var page network.ProtocolEndpointInventoryPage
	var facets struct{ All, Succeeded, Queued, Running, Failed, Never int64 }
	if input.IncludeStatusFacets {
		now := publicationObservationTime(input.Now)
		statusRows := withDeployment(q).Select(servicePublicationStatusSQL+" AS publication_status", now, now, now, now)
		if err := s.DB.WithContext(ctx).Table("(?) AS status_rows", statusRows).
			Select(`COUNT(*) AS ` + "`all`" + `,
 COALESCE(SUM(CASE WHEN publication_status = 'succeeded' THEN 1 ELSE 0 END),0) AS succeeded,
 COALESCE(SUM(CASE WHEN publication_status = 'queued' THEN 1 ELSE 0 END),0) AS queued,
 COALESCE(SUM(CASE WHEN publication_status = 'running' THEN 1 ELSE 0 END),0) AS running,
 COALESCE(SUM(CASE WHEN publication_status = 'failed' THEN 1 ELSE 0 END),0) AS failed,
 COALESCE(SUM(CASE WHEN publication_status = 'never' THEN 1 ELSE 0 END),0) AS never`).Scan(&facets).Error; err != nil {
			return page, err
		}
		page.Facets = network.ProtocolEndpointStatusFacets{All: facets.All, Succeeded: facets.Succeeded, Queued: facets.Queued, Running: facets.Running, Failed: facets.Failed, Never: facets.Never}
	}
	if input.DeploymentStatus != "" {
		now := publicationObservationTime(input.Now)
		q = withDeployment(q).Where(servicePublicationStatusSQL+" = ?", now, now, now, now, input.DeploymentStatus)
	}
	if input.IncludeStatusFacets {
		page.Total = map[string]int64{"": facets.All, "succeeded": facets.Succeeded, "queued": facets.Queued, "running": facets.Running, "failed": facets.Failed, "never": facets.Never}[input.DeploymentStatus]
	} else if err := q.Session(&gorm.Session{}).Count(&page.Total).Error; err != nil {
		return page, err
	}
	column := map[string]string{"id": "id", "name": "name", "protocol": "protocol", "node_id": "node_id", "multiplier": "multiplier_milli", "updated_at": "updated_at", "sort_order": "sort_order"}[input.Sort]
	if column == "" {
		column = "sort_order"
	}
	direction := "asc"
	if input.Direction == "desc" {
		direction = "desc"
	}
	q = q.Session(&gorm.Session{}).Select("service.*").Order("service." + column + " " + direction + ", service.service_kind asc, service.id asc")
	if input.Paged {
		q = q.Offset(input.Offset).Limit(input.Limit)
	}
	var identitiesPage []struct {
		ID, EndpointID uint
		ServiceKind    string
	}
	if err := q.Scan(&identitiesPage).Error; err != nil {
		return page, err
	}
	page.Items = []network.ProtocolEndpointInventoryItem{}
	if len(identitiesPage) == 0 {
		return page, nil
	}
	var endpointIDs, entryIDs []uint
	for _, row := range identitiesPage {
		endpointIDs = append(endpointIDs, row.EndpointID)
		if row.ServiceKind == "forward" {
			entryIDs = append(entryIDs, row.ID)
		}
	}
	var endpoints []model.ProtocolEndpoint
	if err := s.DB.WithContext(ctx).Where("id IN ?", endpointIDs).Find(&endpoints).Error; err != nil {
		return page, err
	}
	decorated, err := s.decorateEndpoints(ctx, endpoints, input.Now, true)
	if err != nil {
		return page, err
	}
	byEndpoint := map[uint]network.ProtocolEndpointInventoryItem{}
	for _, item := range decorated {
		byEndpoint[item.Endpoint.ID] = item
	}
	byEntry := map[uint]network.NetworkEntryListItem{}
	if len(entryIDs) > 0 {
		entries, err := (NetworkEntryQueries{DB: s.DB}).loadEntries(ctx, entryIDs)
		if err != nil {
			return page, err
		}
		for _, entry := range entries {
			byEntry[entry.ID] = entry
		}
	}
	for _, identity := range identitiesPage {
		item := byEndpoint[identity.EndpointID]
		if identity.ServiceKind == "forward" {
			entry := byEntry[identity.ID]
			item.Forward = &entry
		}
		page.Items = append(page.Items, item)
	}
	return page, nil
}
