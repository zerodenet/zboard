package networkstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/credentialstore"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

type Inventory struct {
	DB           *gorm.DB
	ReadDatabase func() *gorm.DB
}

func nodeKernelRecord(row model.NodeKernelState) network.NodeKernelRecord {
	return network.NodeKernelRecord{NodeID: row.NodeID, Status: row.Status, Phase: row.Phase, RecommendedAction: row.RecommendedAction,
		PlatformOS: row.PlatformOS, Architecture: row.Architecture, Libc: row.Libc, DesiredVersion: row.DesiredVersion, InstalledVersion: row.InstalledVersion,
		DesiredSHA256: row.DesiredSHA256, InstalledSHA256: row.InstalledSHA256, DesiredConfigSHA256: row.DesiredConfigSHA256, AppliedConfigSHA256: row.AppliedConfigSHA256,
		ServiceStatus: row.ServiceStatus, ControlStatus: row.ControlStatus, LastError: row.LastError, ActiveOperationID: row.ActiveOperationID,
		LastDetectedAt: row.LastDetectedAt, LastHealthyAt: row.LastHealthyAt, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
}

func (s Inventory) ListNodes(ctx context.Context, input network.NodeInventoryQuery) (network.NodeInventoryPage, error) {
	query := withObservationEvidence(s.DB.WithContext(ctx).Model(&model.Node{}))
	if input.LifecycleStatus == "" && input.ID == 0 {
		query = query.Where("nodes.lifecycle_status <> ?", "archived")
	}
	if input.ID != 0 {
		query = query.Where("nodes.id = ?", input.ID)
	}
	if input.Search != "" {
		p := "%" + input.Search + "%"
		query = query.Where("LOWER(nodes.name) LIKE ? OR LOWER(nodes.address) LIKE ? OR LOWER(nodes.region) LIKE ?", p, p, p)
	}
	if input.Region != "" {
		query = query.Where("nodes.region = ?", input.Region)
	}
	if input.LifecycleStatus != "" {
		query = query.Where("nodes.lifecycle_status = ?", input.LifecycleStatus)
	}
	if input.SSHJumpForNodeID != 0 {
		query = query.Where("nodes.id <> ? AND nodes.lifecycle_status IN ? AND nodes.ssh_jump_node_id IS NULL AND nodes.ssh_verified_at IS NOT NULL",
			input.SSHJumpForNodeID, []string{"active", "maintenance"}).
			Where("nodes.ssh_host_key_fingerprint <> '' AND nodes.ssh_host <> '' AND nodes.ssh_user <> '' AND nodes.ssh_pwd <> '' AND nodes.ssh_port BETWEEN 1 AND 65535")
	}
	if input.Enabled != nil {
		query = query.Where("nodes.is_enabled = ?", *input.Enabled)
	}
	if input.ConnectorOnline != nil {
		if *input.ConnectorOnline {
			query = query.Where("nodes.connector_last_seen_at >= ?", input.OnlineCutoff)
		} else {
			query = query.Where("nodes.connector_last_seen_at IS NULL OR nodes.connector_last_seen_at < ?", input.OnlineCutoff)
		}
	}
	joinedKernelState := false
	if input.KernelStatus != "" {
		query = query.Joins("JOIN node_kernel_states ON node_kernel_states.node_id = nodes.id").Where("node_kernel_states.status = ?", input.KernelStatus)
		joinedKernelState = true
	}
	if versionNeedle := strings.TrimSpace(input.KernelVersion); versionNeedle != "" {
		if !joinedKernelState {
			query = query.Joins("LEFT JOIN node_kernel_states ON node_kernel_states.node_id = nodes.id")
		}
		normalized := strings.TrimPrefix(strings.ToLower(versionNeedle), "v")
		pattern := "%" + normalized + "%"
		if len(input.KernelVersionMatchNodeIDs) > 0 {
			query = query.Where(
				"(LOWER(COALESCE(node_kernel_states.installed_version, '')) LIKE ? OR LOWER(COALESCE(node_kernel_states.desired_version, '')) LIKE ? OR LOWER(COALESCE(nodes.version, '')) LIKE ? OR nodes.id IN ?)",
				pattern, pattern, pattern, input.KernelVersionMatchNodeIDs,
			)
		} else {
			query = query.Where(
				"(LOWER(COALESCE(node_kernel_states.installed_version, '')) LIKE ? OR LOWER(COALESCE(node_kernel_states.desired_version, '')) LIKE ? OR LOWER(COALESCE(nodes.version, '')) LIKE ?)",
				pattern, pattern, pattern,
			)
		}
	}
	page := network.NodeInventoryPage{}
	if input.Paged {
		if err := query.Count(&page.Total).Error; err != nil {
			return page, err
		}
	}
	sortColumn := map[string]string{"id": "nodes.id", "name": "nodes.name", "region": "nodes.region", "updated_at": "nodes.updated_at", "last_seen_at": "nodes.connector_last_seen_at"}[input.Sort]
	if sortColumn == "" {
		sortColumn = "nodes.id"
	}
	direction := "desc"
	if input.Direction == "asc" {
		direction = "asc"
	}
	query = query.Order(sortColumn + " " + direction)
	if input.Paged {
		query = query.Offset(input.Offset).Limit(input.Limit)
	}
	var rows []model.Node
	if err := query.Find(&rows).Error; err != nil {
		return page, err
	}
	if !input.Paged {
		page.Total = int64(len(rows))
	}
	var err error
	page.Items, err = s.decorateNodes(ctx, rows, input.Paged)
	if err != nil {
		return page, err
	}
	return page, nil
}

func (s Inventory) decorateNodes(ctx context.Context, rows []model.Node, counts bool) ([]network.NodeInventoryItem, error) {
	items := make([]network.NodeInventoryItem, 0, len(rows))
	if len(rows) == 0 {
		return items, nil
	}
	ids := make([]uint, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	var states []model.NodeKernelState
	if err := s.DB.WithContext(ctx).Where("node_id IN ?", ids).Find(&states).Error; err != nil {
		return nil, err
	}
	stateByID := map[uint]network.NodeKernelRecord{}
	for _, r := range states {
		stateByID[r.NodeID] = nodeKernelRecord(r)
	}
	countByID := map[uint]int64{}
	trafficByID := map[uint]model.NodeTrafficUsage{}
	if counts {
		var traffic []model.NodeTrafficUsage
		if err := s.DB.WithContext(ctx).Where("node_id IN ?", ids).Find(&traffic).Error; err != nil {
			return nil, err
		}
		for _, row := range traffic {
			trafficByID[row.NodeID] = row
		}
		type countRow struct {
			NodeID uint
			Count  int64
		}
		var endpointValues []countRow
		if err := s.DB.WithContext(ctx).Model(&model.ProtocolEndpoint{}).Select("node_id, COUNT(*) AS count").Where("node_id IN ? AND is_active = ?", ids, true).Group("node_id").Scan(&endpointValues).Error; err != nil {
			return nil, err
		}
		for _, r := range endpointValues {
			countByID[r.NodeID] += r.Count
		}
	}
	for _, r := range rows {
		item := network.NodeInventoryItem{Node: nodeAdministrationRecord(r), EnabledProtocolCount: countByID[r.ID]}
		if traffic, ok := trafficByID[r.ID]; ok && traffic.AssetTag == r.AssetTag {
			usage := nodeTrafficUsage(traffic)
			item.TrafficUsage = &usage
		}
		if state, ok := stateByID[r.ID]; ok {
			copy := state
			item.KernelState = &copy
		}
		items = append(items, item)
	}
	return items, nil
}

func (s Inventory) Node(ctx context.Context, id uint) (network.NodeInventoryItem, error) {
	var row model.Node
	if err := withObservationEvidence(s.DB.WithContext(ctx).Model(&model.Node{})).Where("nodes.id = ?", id).First(&row).Error; err != nil {
		return network.NodeInventoryItem{}, inventoryError(err)
	}
	items, err := s.decorateNodes(ctx, []model.Node{row}, true)
	if err != nil {
		return network.NodeInventoryItem{}, err
	}
	return items[0], nil
}

func (s Inventory) runtimeNodeQuery(ctx context.Context) *gorm.DB {
	// Keep the installed binary identity for control-link publications. Selecting
	// nodes.* excludes the observation fields populated only by inventory queries.
	return s.DB.WithContext(ctx).Select("nodes.*").Joins("KernelState")
}

func (s Inventory) RuntimeNode(ctx context.Context, id uint) (network.NodeRuntimeRecord, error) {
	var row model.Node
	if err := s.runtimeNodeQuery(ctx).First(&row, id).Error; err != nil {
		return network.NodeRuntimeRecord{}, inventoryError(err)
	}
	return runtimeNodeRecord(row), nil
}

func (s Inventory) RuntimeNodes(ctx context.Context, ids []uint) (map[uint]network.NodeRuntimeRecord, error) {
	result := make(map[uint]network.NodeRuntimeRecord, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	var rows []model.Node
	if err := s.runtimeNodeQuery(ctx).Where("nodes.id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		result[row.ID] = runtimeNodeRecord(row)
	}
	return result, nil
}

func (s Inventory) Endpoint(ctx context.Context, id uint) (network.ProtocolEndpointRecord, error) {
	var row model.ProtocolEndpoint
	if err := s.DB.WithContext(ctx).First(&row, id).Error; err != nil {
		return network.ProtocolEndpointRecord{}, inventoryError(err)
	}
	return protocolEndpointMutationRecord(row), nil
}

func (s Inventory) NodeDiagnosticEndpoints(ctx context.Context, nodeID uint) ([]network.NodeDiagnosticEndpoint, error) {
	byNode, err := s.NodeDiagnosticEndpointsByNodes(ctx, []uint{nodeID})
	if err != nil {
		return nil, err
	}
	rows := byNode[nodeID]
	if rows == nil {
		return []network.NodeDiagnosticEndpoint{}, nil
	}
	return rows, nil
}

func (s Inventory) NodeDiagnosticEndpointsByNodes(ctx context.Context, nodeIDs []uint) (map[uint][]network.NodeDiagnosticEndpoint, error) {
	result := make(map[uint][]network.NodeDiagnosticEndpoint, len(nodeIDs))
	if len(nodeIDs) == 0 {
		return result, nil
	}

	// Track per-node pending publication state and latest confirmed publish timestamp
	// so newly created/edited unpublished changes are not misreported as missing local
	// listeners while already-published entries on the same node remain strictly checked.
	pendingNode := make(map[uint]bool, len(nodeIDs))
	if s.DB.Migrator().HasTable(&model.NodeConfigPublish{}) {
		var pendingIDs []uint
		if err := s.DB.WithContext(ctx).Model(&model.NodeConfigPublish{}).
			Where("node_id IN ? AND phase <> ?", nodeIDs, "connections").
			Distinct("node_id").Pluck("node_id", &pendingIDs).Error; err != nil {
			return nil, err
		}
		for _, id := range pendingIDs {
			pendingNode[id] = true
		}
	}
	if s.DB.Migrator().HasTable(&model.NodeKernelState{}) {
		var states []struct {
			NodeID              uint
			DesiredConfigSHA256 string
			AppliedConfigSHA256 string
		}
		if err := s.DB.WithContext(ctx).Model(&model.NodeKernelState{}).
			Select("node_id, desired_config_sha256, applied_config_sha256").
			Where("node_id IN ?", nodeIDs).Scan(&states).Error; err != nil {
			return nil, err
		}
		for _, st := range states {
			desired := strings.TrimSpace(st.DesiredConfigSHA256)
			applied := strings.TrimSpace(st.AppliedConfigSHA256)
			if desired != "" && desired != applied {
				pendingNode[st.NodeID] = true
			}
		}
	}
	lastPublishedAt := make(map[uint]time.Time, len(nodeIDs))
	if s.DB.Migrator().HasTable(&model.ProtocolDeployment{}) {
		var depRows []struct {
			NodeID     uint
			FinishedAt *time.Time
		}
		if err := s.DB.WithContext(ctx).Model(&model.ProtocolDeployment{}).
			Select("node_id, MAX(COALESCE(finished_at, updated_at)) AS finished_at").
			Where("node_id IN ? AND status = ?", nodeIDs, "succeeded").
			Group("node_id").Scan(&depRows).Error; err != nil {
			return nil, err
		}
		for _, dep := range depRows {
			if dep.FinishedAt != nil && !dep.FinishedAt.IsZero() {
				lastPublishedAt[dep.NodeID] = dep.FinishedAt.UTC()
			}
		}
	}

	isItemPending := func(nodeID uint, createdAt, updatedAt time.Time) bool {
		if !pendingNode[nodeID] {
			return false
		}
		publishedAt, ok := lastPublishedAt[nodeID]
		if !ok {
			return true
		}
		return updatedAt.UTC().After(publishedAt) || createdAt.UTC().After(publishedAt)
	}

	// 1. Active protocol landing endpoints hosted on these nodes.
	var listeners []model.ProtocolEndpoint
	if err := s.DB.WithContext(ctx).Model(&model.ProtocolEndpoint{}).
		Select("id, node_id, name, protocol, port, public_port, created_at, updated_at").
		Where("node_id IN ? AND is_active = ? AND service_kind <> ?", nodeIDs, true, "forward").
		Order("sort_order asc, id asc").Find(&listeners).Error; err != nil {
		return nil, err
	}
	for _, row := range listeners {
		proto := strings.ToLower(strings.TrimSpace(row.Protocol))
		result[row.NodeID] = append(result[row.NodeID], network.NodeDiagnosticEndpoint{
			ID:             row.ID,
			NodeID:         row.NodeID,
			Name:           strings.TrimSpace(row.Name),
			ServiceKind:    "listener",
			InboundTag:     fmt.Sprintf("endpoint-%d", row.ID),
			Protocol:       proto,
			Transport:      diagnosticProtocolTransport(proto),
			Port:           row.Port,
			PublicPort:     row.PublicPort,
			PendingPublish: isItemPending(row.NodeID, row.CreatedAt, row.UpdatedAt),
		})
	}

	// 2. Active managed forward entries whose landing endpoint and landing node are
	// active/enabled (matching runtime_configuration.go's appendNetworkEntries rules).
	// Disabled entries, external/remote logical forwards, and entries whose landing is
	// inactive or closed do not bind a local Zero listener and are intentionally excluded.
	type forwardRow struct {
		ID              uint
		LegacyEntryID   *uint
		NodeID          uint
		Name            string
		ForwardNetwork  string
		Port            int
		PublicPort      int
		CreatedAt       time.Time
		UpdatedAt       time.Time
		LandingProtocol string
		LandingName     string
	}
	var forwards []forwardRow
	if err := s.DB.WithContext(ctx).Table("protocol_endpoints AS entry").
		Select(`entry.id, entry.legacy_entry_id, entry.node_id, entry.name, entry.forward_network,
			entry.port, entry.public_port, entry.created_at, entry.updated_at,
			landing.protocol AS landing_protocol, landing.name AS landing_name`).
		Joins("JOIN protocol_endpoints AS landing ON landing.id = entry.parent_protocol_id AND landing.deleted_at IS NULL").
		Joins("JOIN nodes AS landing_node ON landing_node.id = landing.node_id").
		Where("entry.node_id IN ? AND entry.deleted_at IS NULL AND entry.is_active = ? AND entry.service_kind = ? AND entry.deployment_mode = ?", nodeIDs, true, "forward", "managed").
		Where("landing.is_active = ? AND landing_node.is_enabled = ? AND landing_node.lifecycle_status NOT IN ?", true, true, []string{"retired", "deleting", "archived"}).
		Order("entry.sort_order asc, COALESCE(entry.legacy_entry_id, entry.id) asc").
		Scan(&forwards).Error; err != nil {
		return nil, err
	}
	for _, row := range forwards {
		publicID := row.ID
		if row.LegacyEntryID != nil && *row.LegacyEntryID != 0 {
			publicID = *row.LegacyEntryID
		}
		transport := "tcp+udp"
		if strings.EqualFold(strings.TrimSpace(row.ForwardNetwork), "tcp") {
			transport = "tcp"
		}
		result[row.NodeID] = append(result[row.NodeID], network.NodeDiagnosticEndpoint{
			ID:              publicID,
			NodeID:          row.NodeID,
			Name:            strings.TrimSpace(row.Name),
			ServiceKind:     "forward",
			InboundTag:      fmt.Sprintf("entry-%d", publicID),
			Protocol:        "direct",
			LandingProtocol: strings.ToLower(strings.TrimSpace(row.LandingProtocol)),
			LandingName:     strings.TrimSpace(row.LandingName),
			Transport:       transport,
			Port:            row.Port,
			PublicPort:      row.PublicPort,
			PendingPublish:  isItemPending(row.NodeID, row.CreatedAt, row.UpdatedAt),
		})
	}

	// 3. Enabled L4 port forwards hosted on these nodes.
	if s.DB.Migrator().HasTable(&model.PortForward{}) {
		var portForwards []model.PortForward
		if err := s.DB.WithContext(ctx).Model(&model.PortForward{}).
			Select("id, node_id, port, created_at").
			Where("node_id IN ? AND enabled = ?", nodeIDs, true).
			Order("id asc").Find(&portForwards).Error; err != nil {
			return nil, err
		}
		for _, pf := range portForwards {
			result[pf.NodeID] = append(result[pf.NodeID], network.NodeDiagnosticEndpoint{
				ID:             pf.ID,
				NodeID:         pf.NodeID,
				Name:           fmt.Sprintf("端口转发 #%d", pf.ID),
				ServiceKind:    "port_forward",
				InboundTag:     network.PortForwardTag(pf.ID),
				Protocol:       "direct",
				Transport:      "tcp+udp",
				Port:           pf.Port,
				PendingPublish: isItemPending(pf.NodeID, pf.CreatedAt, pf.CreatedAt),
			})
		}
	}

	return result, nil
}

func diagnosticProtocolTransport(protocol string) string {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "shadowsocks":
		return "tcp+udp"
	case "hysteria2", "hysteria", "tuic", "quic":
		return "udp"
	default:
		return "tcp"
	}
}

func (s Inventory) AuthorizedProtocolEndpoints(ctx context.Context, userID uint, now time.Time) ([]network.ProtocolEndpointRecord, error) {
	// Entitlement survives delayed Connector receipts, just as subscription delivery
	// does. Freshness is response metadata, not a reason to hide a provisioned route.
	var rows []model.ProtocolEndpoint
	err := s.DB.WithContext(ctx).Model(&model.ProtocolEndpoint{}).
		Select("DISTINCT protocol_endpoints.*").
		Joins(CredentialMembershipJoin("node_group_endpoints.protocol_endpoint_id = protocol_endpoints.id")).
		Joins("JOIN subscriptions ON "+credentialstore.SubscriptionGroupMatch("subscriptions", "node_group_endpoints.node_group_id")).
		Joins("JOIN nodes ON nodes.id = protocol_endpoints.node_id").
		Where("subscriptions.user_id = ? AND subscriptions.status = ? AND subscriptions.end_at > ? AND subscriptions.flow_used < subscriptions.flow_total", userID, "active", now).
		Where("protocol_endpoints.service_kind <> ? AND protocol_endpoints.is_active = ? AND nodes.is_enabled = ? AND nodes.last_seen_at IS NOT NULL", "forward", true, true).
		Order("protocol_endpoints.sort_order asc, protocol_endpoints.id asc").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]network.ProtocolEndpointRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, protocolEndpointMutationRecord(row))
	}
	return out, nil
}

func (s Inventory) SubscriptionDeliveryRelations(ctx context.Context, groupIDs []uint) ([]network.SubscriptionDeliveryRelation, error) {
	relations := make([]network.SubscriptionDeliveryRelation, 0)
	if err := s.DB.WithContext(ctx).Table("node_group_endpoints AS membership").
		Select(`membership.node_group_id,
			CASE WHEN pe.service_kind = 'forward' THEN COALESCE(pe.parent_protocol_id, 0) ELSE pe.id END AS protocol_endpoint_id,
			CASE WHEN pe.service_kind = 'forward' THEN COALESCE(pe.legacy_entry_id, pe.id) ELSE 0 END AS network_entry_id,
			membership.sort_order AS group_sort_order,
			pe.sort_order AS global_sort_order`).
		Joins("JOIN protocol_endpoints AS pe ON pe.id = membership.protocol_endpoint_id").
		Where("membership.node_group_id IN ? AND pe.deleted_at IS NULL", groupIDs).
		Scan(&relations).Error; err != nil {
		return nil, err
	}
	return relations, nil
}

func runtimeNodeRecord(row model.Node) network.NodeRuntimeRecord {
	snapshot := nodeAdministrationSnapshot(row)
	record := network.NodeRuntimeRecord{
		AssetTag:                          row.AssetTag,
		Node:                              snapshot.Node,
		NodeCredentialCiphertext:          snapshot.NodeCredentialCiphertext,
		SSHPwdCiphertext:                  snapshot.SSHPwdCiphertext,
		SSHPrivateKeyPassphraseCiphertext: snapshot.SSHPassphraseCiphertext,
		SSHPrivilegePasswordCiphertext:    snapshot.SSHPrivilegeCiphertext,
		TrafficSecretCiphertext:           snapshot.TrafficSecretCiphertext,
	}
	if row.KernelState != nil {
		state := nodeKernelRecord(*row.KernelState)
		record.KernelState = &state
	}
	return record
}

func (s Inventory) endpointQuery(ctx context.Context, input network.ProtocolEndpointInventoryQuery) *gorm.DB {
	q := s.DB.WithContext(ctx).Model(&model.ProtocolEndpoint{}).Where("protocol_endpoints.service_kind <> ?", "forward")
	q = q.Where("protocol_endpoints.node_id NOT IN (?)", s.DB.Model(&model.Node{}).Select("id").Where("lifecycle_status = ?", "archived"))
	if len(input.IDs) > 0 {
		q = q.Where("protocol_endpoints.id IN ?", input.IDs)
	}
	if input.NodeID != 0 {
		q = q.Where("protocol_endpoints.node_id = ?", input.NodeID)
	}
	if input.GroupID != 0 {
		q = q.Where("EXISTS (SELECT 1 FROM node_group_endpoints membership WHERE membership.protocol_endpoint_id = protocol_endpoints.id AND membership.node_group_id = ?)", input.GroupID)
	}
	if input.Search != "" {
		p := "%" + input.Search + "%"
		q = q.Where("LOWER(protocol_endpoints.name) LIKE ? OR LOWER(protocol_endpoints.address) LIKE ?", p, p)
	}
	if input.Protocol != "" {
		q = q.Where("protocol_endpoints.protocol = ?", input.Protocol)
	}
	if input.Active != nil {
		q = q.Where("protocol_endpoints.is_active = ?", *input.Active)
	}
	if input.DeploymentStatus != "" {
		q = s.withPublicationStatus(ctx, q, "protocol_endpoints.id", "protocol_endpoints.node_id").
			Where(publicationStatusSQL+" = ?", publicationObservationTime(input.Now), publicationObservationTime(input.Now), input.DeploymentStatus)
	}
	return q
}

func (s Inventory) ListProtocolEndpoints(ctx context.Context, input network.ProtocolEndpointInventoryQuery) (network.ProtocolEndpointInventoryPage, error) {
	// Reporting uses the existing deferred WAL read pool when available.
	if s.ReadDatabase != nil {
		s.DB = s.ReadDatabase()
	}
	if input.ServiceKind == "all" || input.ServiceKind == "forward" {
		return s.listProtocolServices(ctx, input)
	}
	q := s.endpointQuery(ctx, input)
	page := network.ProtocolEndpointInventoryPage{}
	if input.Paged && input.IncludeStatusFacets {
		facets, err := s.protocolEndpointStatusFacets(ctx, input)
		if err != nil {
			return page, err
		}
		page.Facets = facets
		switch input.DeploymentStatus {
		case "succeeded":
			page.Total = facets.Succeeded
		case "queued":
			page.Total = facets.Queued
		case "running":
			page.Total = facets.Running
		case "failed":
			page.Total = facets.Failed
		case "never":
			page.Total = facets.Never
		case "":
			page.Total = facets.All
		default:
			if err := q.Count(&page.Total).Error; err != nil {
				return page, err
			}
		}
	} else if err := q.Count(&page.Total).Error; err != nil {
		return page, err
	}
	sortColumn := map[string]string{"sort_order": "protocol_endpoints.sort_order", "id": "protocol_endpoints.id", "name": "protocol_endpoints.name", "protocol": "protocol_endpoints.protocol", "node_id": "protocol_endpoints.node_id", "multiplier": "protocol_endpoints.multiplier_milli", "updated_at": "protocol_endpoints.updated_at"}[input.Sort]
	if sortColumn == "" {
		sortColumn = "protocol_endpoints.sort_order"
	}
	direction := "asc"
	if input.Direction == "desc" {
		direction = "desc"
	}
	q = q.Order(sortColumn + " " + direction + ", protocol_endpoints.id asc")
	if input.Paged {
		q = q.Offset(input.Offset).Limit(input.Limit)
	}
	var rows []model.ProtocolEndpoint
	if err := q.Find(&rows).Error; err != nil {
		return page, err
	}
	items, err := s.decorateEndpoints(ctx, rows, input.Now, input.ServiceKind == "listener")
	page.Items = items
	return page, err
}

func (s Inventory) protocolEndpointStatusFacets(ctx context.Context, input network.ProtocolEndpointInventoryQuery) (network.ProtocolEndpointStatusFacets, error) {
	input.DeploymentStatus = ""
	var row struct {
		Total, Succeeded, Queued, Running, Failed, Never int64
	}
	statusRows := s.withPublicationStatus(ctx, s.endpointQuery(ctx, input), "protocol_endpoints.id", "protocol_endpoints.node_id").
		Select(publicationStatusSQL+" AS publication_status", publicationObservationTime(input.Now), publicationObservationTime(input.Now))
	err := s.DB.WithContext(ctx).Table("(?) AS status_rows", statusRows).
		Select(`COUNT(*) AS total,
			COALESCE(SUM(CASE WHEN publication_status = 'succeeded' THEN 1 ELSE 0 END), 0) AS succeeded,
			COALESCE(SUM(CASE WHEN publication_status = 'queued' THEN 1 ELSE 0 END), 0) AS queued,
			COALESCE(SUM(CASE WHEN publication_status = 'running' THEN 1 ELSE 0 END), 0) AS running,
			COALESCE(SUM(CASE WHEN publication_status = 'failed' THEN 1 ELSE 0 END), 0) AS failed,
			COALESCE(SUM(CASE WHEN publication_status = 'never' THEN 1 ELSE 0 END), 0) AS never`).Scan(&row).Error
	if err != nil {
		return network.ProtocolEndpointStatusFacets{}, err
	}
	return network.ProtocolEndpointStatusFacets{
		All: row.Total, Succeeded: row.Succeeded, Queued: row.Queued, Running: row.Running, Failed: row.Failed, Never: row.Never,
	}, nil
}

func (s Inventory) ProtocolEndpoint(ctx context.Context, id uint, now time.Time) (network.ProtocolEndpointInventoryItem, error) {
	var row model.ProtocolEndpoint
	if err := s.endpointQuery(ctx, network.ProtocolEndpointInventoryQuery{}).First(&row, id).Error; err != nil {
		return network.ProtocolEndpointInventoryItem{}, inventoryError(err)
	}
	items, err := s.decorateEndpoints(ctx, []model.ProtocolEndpoint{row}, now, true)
	if err != nil {
		return network.ProtocolEndpointInventoryItem{}, err
	}
	return items[0], nil
}

func (s Inventory) decorateEndpoints(ctx context.Context, rows []model.ProtocolEndpoint, now time.Time, detail bool) ([]network.ProtocolEndpointInventoryItem, error) {
	items := make([]network.ProtocolEndpointInventoryItem, 0, len(rows))
	if len(rows) == 0 {
		return items, nil
	}
	ids, nodeIDs := make([]uint, 0, len(rows)), make([]uint, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
		nodeIDs = append(nodeIDs, r.NodeID)
	}
	var usage map[uint]network.ProtocolUsageRecord
	var latest map[uint]network.ProtocolDeploymentRecord
	var publication map[uint]network.PublicationQueueRecord
	var nodes []model.Node
	var bindings []model.CertificateProtocolEndpoint
	var usageErr, latestErr, publicationErr, nodesErr, bindingsErr error
	var wg sync.WaitGroup
	wg.Add(5)
	go func() {
		defer wg.Done()
		usage, usageErr = s.protocolUsage(ctx, ids, now)
	}()
	go func() {
		defer wg.Done()
		latest, latestErr = s.latestDeployments(ctx, ids)
	}()
	go func() {
		defer wg.Done()
		publication, publicationErr = s.publicationQueueStates(ctx, nodeIDs, now)
	}()
	go func() {
		defer wg.Done()
		nodesErr = s.DB.WithContext(ctx).Where("id IN ?", nodeIDs).Find(&nodes).Error
	}()
	go func() {
		defer wg.Done()
		bindingsErr = s.DB.WithContext(ctx).Where("protocol_endpoint_id IN ?", ids).Find(&bindings).Error
	}()
	wg.Wait()
	for _, err := range []error{usageErr, latestErr, publicationErr, nodesErr, bindingsErr} {
		if err != nil {
			return nil, err
		}
	}
	nodeByID := map[uint]network.NodeAdministrationRecord{}
	for _, r := range nodes {
		nodeByID[r.ID] = nodeAdministrationRecord(r)
	}
	certificateByEndpoint := map[uint]uint{}
	for _, r := range bindings {
		certificateByEndpoint[r.ProtocolEndpointID] = r.ManagedCertificateID
	}
	membershipByEndpoint := map[uint][]network.ProtocolEndpointMembership{}
	if detail {
		var links []model.NodeGroupEndpoint
		if err := s.DB.WithContext(ctx).Where("protocol_endpoint_id IN ?", ids).Order("sort_order asc, id asc").Find(&links).Error; err != nil {
			return nil, err
		}
		groupIDs := make([]uint, 0, len(links))
		for _, r := range links {
			groupIDs = append(groupIDs, r.NodeGroupID)
		}
		var groups []model.NodeGroup
		if len(groupIDs) > 0 {
			if err := s.DB.WithContext(ctx).Where("id IN ?", groupIDs).Find(&groups).Error; err != nil {
				return nil, err
			}
		}
		groupByID := map[uint]model.NodeGroup{}
		for _, r := range groups {
			groupByID[r.ID] = r
		}
		for _, r := range links {
			g := groupByID[r.NodeGroupID]
			membershipByEndpoint[r.ProtocolEndpointID] = append(membershipByEndpoint[r.ProtocolEndpointID], network.ProtocolEndpointMembership{NodeGroupID: g.ID, Name: g.Name, Code: g.Code, Description: g.Description, IsEnabled: g.IsEnabled, Revision: g.Revision, SortOrder: r.SortOrder})
		}
	}
	for _, r := range rows {
		item := network.ProtocolEndpointInventoryItem{Endpoint: protocolEndpointMutationRecord(r), Node: nodeByID[r.NodeID], Usage: usage[r.ID], Memberships: membershipByEndpoint[r.ID]}
		if id, ok := certificateByEndpoint[r.ID]; ok {
			copy := id
			item.ManagedCertificateID = &copy
		}
		if dep, ok := latest[r.ID]; ok {
			copy := dep
			item.LatestDeployment = &copy
		}
		if state, ok := publication[r.NodeID]; ok {
			copy := state
			item.Publication = &copy
		}
		items = append(items, item)
	}
	return items, nil
}

func (s Inventory) publicationQueueStates(ctx context.Context, nodeIDs []uint, now time.Time) (map[uint]network.PublicationQueueRecord, error) {
	var rows []model.NodeConfigPublish
	if err := s.DB.WithContext(ctx).Select("node_id,phase,attempts,deferred,reconciling,suspended,next_attempt_at,lease_until,lease_token,last_error").Where("node_id IN ?", nodeIDs).Find(&rows).Error; err != nil {
		return nil, err
	}
	states := make(map[uint]network.PublicationQueueRecord, len(rows))
	for _, row := range rows {
		status := "queued"
		switch {
		case row.Phase == "connections":
			status = "connections_pending"
		case row.LeaseToken != "" && row.LeaseUntil.After(now):
			status = "running"
		case row.Reconciling:
			status = "reconciling"
		case row.Suspended:
			status = "suspended"
		case row.Deferred:
			status = "deferred"
		case row.LeaseToken != "" || row.LastError != "" && row.NextAttemptAt.After(now):
			status = "failed"
		}
		states[row.NodeID] = network.PublicationQueueRecord{Status: status, Attempts: row.Attempts, NextAttemptAt: row.NextAttemptAt, HasError: row.LastError != ""}
	}
	return states, nil
}

func (s Inventory) protocolUsage(ctx context.Context, ids []uint, now time.Time) (map[uint]network.ProtocolUsageRecord, error) {
	result := map[uint]network.ProtocolUsageRecord{}
	for _, id := range ids {
		result[id] = network.ProtocolUsageRecord{}
	}
	type principalRow struct {
		ProtocolEndpointID                         uint
		ActiveFlows, ActiveUsers, ObservationCount int64
		LastObservedAt                             *time.Time
	}
	var principal []principalRow
	type credentialRow struct {
		ProtocolEndpointID uint
		ActiveCredentials  int64
		LastUsedAt         *time.Time
	}
	var credentials []credentialRow
	type trafficRow struct {
		ProtocolEndpointID             uint
		UsedBytesToday, UsedBytesTotal int64
		BaselineTotalBytes             int64
		ResetAt                        *time.Time
		TrafficProjectionPending       bool
	}
	var traffic []trafficRow
	day := now.UTC().Format("2006-01-02")
	var principalErr, credentialErr, trafficErr error
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		principalErr = s.DB.WithContext(ctx).Table("principal_flow_currents").Select("protocol_endpoint_id, COALESCE(SUM(CASE WHEN observed_at >= ? THEN active_flows ELSE 0 END),0) AS active_flows, COUNT(DISTINCT CASE WHEN observed_at >= ? AND active_flows > 0 AND user_id > 0 THEN user_id END) AS active_users, COUNT(*) AS observation_count, MAX(observed_at) AS last_observed_at", now.Add(-2*time.Minute), now.Add(-2*time.Minute)).Where("protocol_endpoint_id IN ?", ids).Group("protocol_endpoint_id").Scan(&principal).Error
	}()
	go func() {
		defer wg.Done()
		credentialErr = credentialstore.Bindings(s.DB.WithContext(ctx), now).Select("protocol_endpoint_id, COUNT(DISTINCT CASE WHEN status = ? AND revoked_at IS NULL AND expires_at > ? THEN subscription_id ELSE NULL END) AS active_credentials, MAX(CASE WHEN material_version=0 THEN last_used_at ELSE NULL END) AS last_used_at", "active", now).Where("protocol_endpoint_id IN ?", ids).Group("protocol_endpoint_id").Scan(&credentials).Error
	}()
	go func() {
		defer wg.Done()
		// Each selected endpoint needs only one indexed pending EXISTS probe;
		// never enumerate a growing projection backlog to render this page.
		measured := s.DB.WithContext(ctx).Model(&model.ProtocolEndpoint{}).Select("id").Where("id IN ?", ids)
		latest := s.DB.WithContext(ctx).Model(&model.ProtocolEndpointUsageReset{}).Select("protocol_endpoint_id, MAX(id) AS id").Where("protocol_endpoint_id IN ?", ids).Group("protocol_endpoint_id")
		trafficErr = s.DB.WithContext(ctx).Table("(?) AS endpoint", measured).
			Joins("LEFT JOIN protocol_endpoint_usage_daily AS usage_daily ON usage_daily.protocol_endpoint_id = endpoint.id").
			Joins("LEFT JOIN protocol_endpoint_usage_carryover AS carryover ON carryover.protocol_endpoint_id = endpoint.id").
			Joins("LEFT JOIN (?) AS latest ON latest.protocol_endpoint_id = endpoint.id", latest).
			Joins("LEFT JOIN protocol_endpoint_usage_resets AS reset ON reset.id = latest.id").
			Select("endpoint.id AS protocol_endpoint_id, COALESCE(SUM(usage_daily.used_bytes),0) + COALESCE(MAX(carryover.used_bytes),0) AS used_bytes_total, COALESCE(SUM(CASE WHEN usage_daily.usage_date = ? THEN usage_daily.used_bytes ELSE 0 END),0) AS used_bytes_today, MAX(reset.baseline_total_bytes) AS baseline_total_bytes, MAX(reset.reset_at) AS reset_at, EXISTS (SELECT 1 FROM metering_usage_projection_pending pending WHERE pending.protocol_endpoint_id = endpoint.id) AS traffic_projection_pending", day).
			Where("endpoint.id IN ?", ids).Group("endpoint.id").Scan(&traffic).Error
	}()
	wg.Wait()
	for _, err := range []error{principalErr, credentialErr, trafficErr} {
		if err != nil {
			return nil, err
		}
	}
	covered := map[uint]struct{}{}
	for _, r := range principal {
		if r.ObservationCount == 0 {
			continue
		}
		covered[r.ProtocolEndpointID] = struct{}{}
		v := result[r.ProtocolEndpointID]
		v.ActiveFlows = r.ActiveFlows
		v.ActiveUsers = r.ActiveUsers
		v.LastUsedAt = r.LastObservedAt
		v.ObservedAt = r.LastObservedAt
		result[r.ProtocolEndpointID] = v
	}
	legacy := make([]uint, 0)
	for _, id := range ids {
		if _, ok := covered[id]; !ok {
			legacy = append(legacy, id)
		}
	}
	if len(legacy) > 0 {
		type row struct {
			ProtocolEndpointID       uint
			ActiveFlows, ActiveUsers int64
			ObservedAt               *time.Time
		}
		var values []row
		if err := s.DB.WithContext(ctx).Model(&model.FlowUsage{}).Select("flow_usages.protocol_endpoint_id, COUNT(*) AS active_flows, COUNT(DISTINCT subscriptions.user_id) AS active_users, MAX(flow_usages.last_seen_at) AS observed_at").Joins("JOIN subscriptions ON subscriptions.id = flow_usages.subscription_id").Where("flow_usages.protocol_endpoint_id IN ? AND flow_usages.status = ? AND flow_usages.last_seen_at >= ?", legacy, "active", now.Add(-2*time.Minute)).Group("flow_usages.protocol_endpoint_id").Scan(&values).Error; err != nil {
			return nil, err
		}
		for _, r := range values {
			v := result[r.ProtocolEndpointID]
			v.ActiveFlows = r.ActiveFlows
			v.ActiveUsers = r.ActiveUsers
			v.ObservedAt = r.ObservedAt
			result[r.ProtocolEndpointID] = v
		}
	}
	for _, r := range credentials {
		v := result[r.ProtocolEndpointID]
		v.ActiveCredentials = r.ActiveCredentials
		if r.LastUsedAt != nil && (v.LastUsedAt == nil || r.LastUsedAt.After(*v.LastUsedAt)) {
			v.LastUsedAt = r.LastUsedAt
		}
		result[r.ProtocolEndpointID] = v
	}
	for _, r := range traffic {
		v := result[r.ProtocolEndpointID]
		v.ResetAt = r.ResetAt
		v.TrafficProjectionPending = r.TrafficProjectionPending
		v.UsedBytesTotal = r.UsedBytesTotal - r.BaselineTotalBytes
		if v.UsedBytesTotal < 0 {
			v.UsedBytesTotal = 0
		}
		v.UsedBytesToday = max(r.UsedBytesToday, 0)
		result[r.ProtocolEndpointID] = v
	}
	return result, nil
}

func (s Inventory) ProtocolUsage(ctx context.Context, ids []uint, now time.Time) (map[uint]network.ProtocolUsageRecord, error) {
	return s.protocolUsage(ctx, ids, now)
}

func (s Inventory) latestDeployments(ctx context.Context, ids []uint) (map[uint]network.ProtocolDeploymentRecord, error) {
	result := map[uint]network.ProtocolDeploymentRecord{}
	latest := s.DB.WithContext(ctx).Model(&model.ProtocolDeployment{}).Select("MAX(id)").Where("protocol_endpoint_id IN ?", ids).Group("protocol_endpoint_id")
	var rows []model.ProtocolDeployment
	if err := s.DB.WithContext(ctx).Where("id IN (?)", latest).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		result[r.ProtocolEndpointID] = deploymentRecord(r)
	}
	return result, nil
}
func deploymentRecord(r model.ProtocolDeployment) network.ProtocolDeploymentRecord {
	return network.ProtocolDeploymentRecord{ID: r.ID, NodeID: r.NodeID, ProtocolEndpointID: r.ProtocolEndpointID, ConfigRevision: r.ConfigRevision, DesiredConfigSHA256: r.DesiredConfigSHA256, AppliedConfigSHA256: r.AppliedConfigSHA256, Status: r.Status, RequestedBy: r.RequestedBy, Error: r.Error, Output: r.Output, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

func (s Inventory) SelectProtocolEndpointIDs(ctx context.Context, input network.ProtocolEndpointInventoryQuery) ([]uint, int64, error) {
	if s.ReadDatabase != nil {
		s.DB = s.ReadDatabase()
	}
	q := s.endpointQuery(ctx, input)
	column := "protocol_endpoints.id"
	if input.ServiceKind == "forward" {
		q = s.serviceQuery(ctx, input)
		column = "service.id"
		if input.DeploymentStatus != "" {
			now := publicationObservationTime(input.Now)
			q = s.withServicePublicationStatus(ctx, q).
				Where(servicePublicationStatusSQL+" = ?", now, now, now, now, input.DeploymentStatus)
		}
	}
	var total int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	// Bound materialization before the handler reports an over-limit filter.
	ids := []uint{}
	if total > 10000 {
		return ids, total, nil
	}
	if err := q.Order(column+" asc").Limit(10001).Pluck(column, &ids).Error; err != nil {
		return nil, 0, err
	}
	// Concurrent additions between these reads cannot bypass the snapshot cap.
	if int64(len(ids)) > total {
		total = int64(len(ids))
	}
	return ids, total, nil
}
func (s Inventory) ListProtocolDeployments(ctx context.Context, input network.ProtocolDeploymentQuery) (network.ProtocolDeploymentPage, error) {
	q := s.DB.WithContext(ctx).Model(&model.ProtocolDeployment{})
	if input.NodeID != 0 {
		q = q.Where("node_id = ?", input.NodeID)
	}
	if input.ProtocolEndpointID != 0 {
		q = q.Where("protocol_endpoint_id = ?", input.ProtocolEndpointID)
	}
	if input.Status != "" {
		q = q.Where("status = ?", input.Status)
	}
	page := network.ProtocolDeploymentPage{}
	if err := q.Count(&page.Total).Error; err != nil {
		return page, err
	}
	var rows []model.ProtocolDeployment
	if err := q.Order("id desc").Offset(input.Offset).Limit(input.Limit).Find(&rows).Error; err != nil {
		return page, err
	}
	for _, r := range rows {
		page.Items = append(page.Items, deploymentRecord(r))
	}
	return page, nil
}

func (s Inventory) ListNodeGroups(ctx context.Context, input network.NodeGroupInventoryQuery) (network.NodeGroupInventoryPage, error) {
	q := s.DB.WithContext(ctx).Model(&model.NodeGroup{})
	if input.ID != 0 {
		q = q.Where("id = ?", input.ID)
	}
	if input.Search != "" {
		p := "%" + input.Search + "%"
		q = q.Where("LOWER(name) LIKE ? OR LOWER(code) LIKE ? OR LOWER(description) LIKE ?", p, p, p)
	}
	if input.Enabled != nil {
		q = q.Where("is_enabled = ?", *input.Enabled)
	}
	page := network.NodeGroupInventoryPage{}
	if err := q.Count(&page.Total).Error; err != nil {
		return page, err
	}
	q = q.Order("name asc, id asc")
	if input.Paged {
		q = q.Offset(input.Offset).Limit(input.Limit)
	}
	var groups []model.NodeGroup
	if err := q.Find(&groups).Error; err != nil {
		return page, err
	}
	ids := make([]uint, 0, len(groups))
	for _, g := range groups {
		ids = append(ids, g.ID)
	}
	endpointCounts := map[uint]int64{}
	entryCounts := map[uint]int64{}
	type countRow struct {
		NodeGroupID uint
		Count       int64
	}
	if len(ids) > 0 {
		type kindCountRow struct {
			NodeGroupID uint
			ServiceKind string
			Count       int64
		}
		var kindCounts []kindCountRow
		if err := s.DB.WithContext(ctx).Table("node_group_endpoints AS m").
			Select("m.node_group_id, CASE WHEN pe.service_kind = 'forward' THEN 'forward' ELSE 'listener' END AS service_kind, COUNT(*) AS count").
			Joins("JOIN protocol_endpoints AS pe ON pe.id = m.protocol_endpoint_id").
			Where("m.node_group_id IN ? AND pe.deleted_at IS NULL", ids).
			Group("m.node_group_id, CASE WHEN pe.service_kind = 'forward' THEN 'forward' ELSE 'listener' END").
			Scan(&kindCounts).Error; err != nil {
			return page, err
		}
		for _, r := range kindCounts {
			if r.ServiceKind == "forward" {
				entryCounts[r.NodeGroupID] = r.Count
			} else {
				endpointCounts[r.NodeGroupID] = r.Count
			}
		}
		type memberRow struct {
			NodeGroupID        uint
			ProtocolEndpointID uint
			LegacyEntryID      *uint
			ServiceKind        string
		}
		var memberLinks []memberRow
		if !input.Paged {
			if err := s.DB.WithContext(ctx).Table("node_group_endpoints AS m").
				Select("m.node_group_id, m.protocol_endpoint_id, pe.legacy_entry_id, pe.service_kind").
				Joins("JOIN protocol_endpoints AS pe ON pe.id = m.protocol_endpoint_id").
				Where("m.node_group_id IN ? AND pe.deleted_at IS NULL", ids).
				Order("m.node_group_id asc, m.sort_order asc, m.id asc").
				Scan(&memberLinks).Error; err != nil {
				return page, err
			}
		}
		var plans []countRow
		if err := s.DB.WithContext(ctx).Table("(SELECT node_group_id FROM plans WHERE node_group_id IN ? UNION ALL SELECT node_group_id FROM plan_node_groups WHERE node_group_id IN ?) AS plan_groups", ids, ids).Select("node_group_id, COUNT(*) AS count").Group("node_group_id").Scan(&plans).Error; err != nil {
			return page, err
		}
		byID := map[uint]*model.NodeGroup{}
		for i := range groups {
			byID[groups[i].ID] = &groups[i]
		}
		for _, r := range memberLinks {
			if r.ServiceKind == "forward" {
				pubID := r.ProtocolEndpointID
				if r.LegacyEntryID != nil && *r.LegacyEntryID != 0 {
					pubID = *r.LegacyEntryID
				}
				byID[r.NodeGroupID].NetworkEntryIDs = append(byID[r.NodeGroupID].NetworkEntryIDs, pubID)
			} else {
				byID[r.NodeGroupID].ProtocolEndpointIDs = append(byID[r.NodeGroupID].ProtocolEndpointIDs, r.ProtocolEndpointID)
			}
		}
		for _, r := range plans {
			byID[r.NodeGroupID].PlanCount = r.Count
		}
	}
	for _, g := range groups {
		page.Items = append(page.Items, network.NodeGroupInventoryItem{Group: nodeGroupRecord(g), ProtocolEndpointCount: endpointCounts[g.ID], NetworkEntryCount: entryCounts[g.ID]})
	}
	return page, nil
}
func (s Inventory) NodeGroup(ctx context.Context, id uint) (network.NodeGroupRecord, error) {
	var g model.NodeGroup
	if err := s.DB.WithContext(ctx).First(&g, id).Error; err != nil {
		return network.NodeGroupRecord{}, inventoryError(err)
	}
	if err := loadNodeGroupMutationRelations(s.DB.WithContext(ctx), &g); err != nil {
		return network.NodeGroupRecord{}, err
	}
	if err := s.DB.WithContext(ctx).Model(&model.Plan{}).Where(credentialstore.PlanGroupMatch("plans", "?"), id, id).Count(&g.PlanCount).Error; err != nil {
		return network.NodeGroupRecord{}, err
	}
	return nodeGroupRecord(g), nil
}
func inventoryError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return network.ErrInventoryNotFound
	}
	return err
}
