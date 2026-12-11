package networkstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/credentialstore"
	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/jobstore"
	"github.com/zerodenet/zboard/backend/internal/capabilities/jobs"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const networkEntryReconcileTaskType = "node_group_reconcile"

type NetworkEntryMutations struct{ DB *gorm.DB }

func findForwardEndpoint(tx *gorm.DB, publicID uint, lock bool) (model.ProtocolEndpoint, error) {
	var row model.ProtocolEndpoint
	q := tx.Where("service_kind = ? AND (legacy_entry_id = ? OR id = ?)", "forward", publicID, publicID)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := q.First(&row).Error
	return row, err
}

func (s NetworkEntryMutations) LoadNetworkEntryMutation(ctx context.Context, actor, id uint) (out network.NetworkEntryMutationSnapshot, err error) {
	if s.DB == nil {
		return out, network.ErrNetworkEntryMutationUnavailable
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := networkEntryAdministrator(tx, actor); err != nil {
			return err
		}
		row, err := findForwardEndpoint(tx, id, false)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return network.ErrNetworkEntryNotFound
			}
			return err
		}
		out = forwardEndpointMutationSnapshot(row)
		return nil
	})
	return
}

func (s NetworkEntryMutations) LoadNetworkEntryProxyPool(ctx context.Context, actor, id uint) (out network.NetworkEntryProxyPoolSnapshot, err error) {
	if s.DB == nil {
		return out, network.ErrNetworkEntryMutationUnavailable
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := networkEntryAdministrator(tx, actor); err != nil {
			return err
		}
		var row model.NodeProxyPool
		if err := tx.First(&row, id).Error; err != nil {
			return &network.NetworkEntryMutationValidation{Message: "请选择存在的共享代理池"}
		}
		out = network.NetworkEntryProxyPoolSnapshot{ID: row.ID, NodeID: row.NodeID, Revision: row.Revision, ConfigCiphertext: row.Config}
		return nil
	})
	return
}

func (s NetworkEntryMutations) CommitNetworkEntryMutation(ctx context.Context, actor uint, before *network.NetworkEntryMutationSnapshot, change network.NetworkEntryMutationChange) (out network.NetworkEntryMutationResult, err error) {
	if s.DB == nil {
		return out, network.ErrNetworkEntryMutationUnavailable
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return commitNetworkEntryMutation(tx, actor, before, change, &out)
	})
	return
}

func (s NetworkEntryMutations) CommitNetworkEntryBatch(ctx context.Context, actor uint, changes []network.NetworkEntryMutationChange) ([]network.NetworkEntryMutationResult, error) {
	if s.DB == nil {
		return nil, network.ErrNetworkEntryMutationUnavailable
	}
	results := make([]network.NetworkEntryMutationResult, len(changes))
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for index, change := range changes {
			if err := commitNetworkEntryMutation(tx, actor, nil, change, &results[index]); err != nil {
				return fmt.Errorf("第 %d 行: %w", index+1, err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

func commitNetworkEntryMutation(tx *gorm.DB, actor uint, before *network.NetworkEntryMutationSnapshot, change network.NetworkEntryMutationChange, out *network.NetworkEntryMutationResult) error {
	admin, err := providerAdmin(tx, actor)
	if err != nil {
		if errors.Is(err, network.ErrProviderPermission) {
			return network.ErrNetworkEntryPermission
		}
		return err
	}

	var previous model.ProtocolEndpoint
	if before != nil {
		var err error
		previous, err = findForwardEndpoint(tx, before.Entry.ID, true)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return network.ErrNetworkEntryNotFound
			}
			return err
		}
		if previous.Revision != before.Entry.Revision {
			return network.ErrNetworkEntryConflict
		}
	}

	var endpoint model.ProtocolEndpoint
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND service_kind <> ?", change.Entry.EndpointID, "forward").First(&endpoint).Error; err != nil {
		return &network.NetworkEntryMutationValidation{Message: "请选择存在的落地协议"}
	}
	var nodes []model.Node
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ?", []uint{change.Entry.NodeID, endpoint.NodeID}).Order("id").Find(&nodes).Error; err != nil {
		return err
	}
	if change.Entry.DeploymentMode == "managed" && len(nodes) != 2 || change.Entry.DeploymentMode == "external" && len(nodes) != 1 {
		return &network.NetworkEntryMutationValidation{Message: "A 与 B 必须是两个存在的不同节点"}
	}
	for _, node := range nodes {
		if change.Entry.Enabled && (!node.IsEnabled || network.NodeManagementClosed(node.LifecycleStatus)) {
			return &network.NetworkEntryMutationValidation{Message: "A、B 节点必须启用且未在删除"}
		}
	}
	if change.Pool != nil {
		var pool model.NodeProxyPool
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&pool, change.Pool.ID).Error; err != nil {
			return &network.NetworkEntryMutationValidation{Message: "请选择存在的共享代理池"}
		}
		if pool.Revision != change.Pool.Revision || pool.Config != change.Pool.ConfigCiphertext {
			return network.ErrNetworkEntryConflict
		}
		if e := bindSharedProxyPool(tx, change.Entry.NodeID, pool.ID); e != nil {
			return e
		}
		if change.Entry.Network != "tcp" && change.Entry.ProxyPoolSelector == "" && !change.PoolSupportsDatagram {
			message := strings.TrimSpace(change.PoolDatagramError)
			if message == "" {
				message = "代理池不支持 UDP 转发"
			}
			return &network.NetworkEntryMutationValidation{Message: message}
		}
	}
	if change.Entry.Network == "tcp" && (strings.EqualFold(endpoint.Protocol, "hysteria2") || strings.EqualFold(endpoint.Protocol, "tuic")) {
		return &network.NetworkEntryMutationValidation{Message: "Hysteria2 / TUIC 使用 UDP，请选择 TCP/UDP 转发"}
	}
	if change.Entry.Enabled && !endpoint.IsActive {
		return &network.NetworkEntryMutationValidation{Message: "落地协议必须启用"}
	}
	var legacy int64
	if err := tx.Model(&model.ProtocolCredential{}).Where("protocol_endpoint_id = ? AND status = ? AND listen_port <> ?", endpoint.ID, "active", endpoint.Port).Count(&legacy).Error; err != nil {
		return err
	}
	if legacy > 0 {
		return &network.NetworkEntryMutationValidation{Message: "请先重新发布 B 并将旧凭据迁移到统一协议端口"}
	}
	var duplicateName int64
	if err := tx.Model(&model.ProtocolEndpoint{}).
		Where("service_kind = ? AND parent_protocol_id = ? AND name = ? AND id <> ?", "forward", change.Entry.EndpointID, change.Entry.Name, previous.ID).
		Count(&duplicateName).Error; err != nil {
		return err
	}
	if duplicateName > 0 {
		return &network.NetworkEntryMutationValidation{Message: "同一个落地协议的入口名称不能重复"}
	}
	if err := func() error {
		if change.Entry.DeploymentMode == "external" {
			return nil
		}
		return networkEntryMutationPortAvailable(tx, change.Entry.NodeID, change.Entry.Port, previous.ID)
	}(); err != nil {
		return err
	}

	parentID := change.Entry.EndpointID
	egressProto := ""
	if change.Entry.ProxyPoolID != nil && *change.Entry.ProxyPoolID > 0 {
		egressProto = "proxy_pool"
	}
	row := model.ProtocolEndpoint{
		ID:                 previous.ID,
		NodeID:             change.Entry.NodeID,
		ServiceKind:        "forward",
		DeploymentMode:     change.Entry.DeploymentMode,
		ForwardNetwork:     change.Entry.Network,
		ForwardPathConfig:  change.PathCiphertext,
		DeliveryRequired:   change.Entry.DeploymentMode != "external",
		Name:               change.Entry.Name,
		Protocol:           endpoint.Protocol,
		Address:            change.Entry.Address,
		ListenAddress:      change.Entry.ListenAddress,
		Port:               change.Entry.Port,
		PublicPort:         change.Entry.PublicPort,
		ParentProtocolID:   &parentID,
		MultiplierMilli:    endpoint.MultiplierMilli,
		ServerConfig:       "{}",
		EgressProtocol:     egressProto,
		EgressProxyPoolID:  change.Entry.ProxyPoolID,
		EgressPoolSelector: change.Entry.ProxyPoolSelector,
		ClientConfig:       "{}",
		OptionalConfig:     "{}",
		Tags:               "[]",
		IsActive:           change.Entry.Enabled,
		SortOrder:          endpoint.SortOrder,
	}
	if before == nil {
		row.Revision = 1
		row.RuntimeKey = "forward-" + uuid.NewString()[:28]
		active := row.IsActive
		insert := struct {
			*model.ProtocolEndpoint `gorm:"embedded"`
			Active                  *bool `gorm:"column:is_active"`
		}{ProtocolEndpoint: &row, Active: &active}
		create := tx.Table("protocol_endpoints")
		if row.DeploymentMode == "external" {
			create = create.Omit("node_id")
		}
		if err := create.Create(&insert).Error; err != nil {
			return err
		}
		row.IsActive = active
		legacyID := row.ID
		row.LegacyEntryID = &legacyID
		if err := tx.Model(&model.ProtocolEndpoint{}).Where("id = ?", row.ID).UpdateColumn("legacy_entry_id", legacyID).Error; err != nil {
			return err
		}
		if err := enqueueForwardEndpointPublishes(tx, row, actor); err != nil {
			return err
		}
	} else {
		row.Revision = previous.Revision + 1
		row.RuntimeKey = previous.RuntimeKey
		row.LegacyEntryID = previous.LegacyEntryID
		row.SortOrder = previous.SortOrder
		row.CreatedAt = previous.CreatedAt
		updates := map[string]any{
			"deployment_mode":      row.DeploymentMode,
			"forward_network":      row.ForwardNetwork,
			"forward_path_config":  row.ForwardPathConfig,
			"delivery_required":    row.DeliveryRequired,
			"revision":             row.Revision,
			"name":                 row.Name,
			"protocol":             row.Protocol,
			"address":              row.Address,
			"listen_address":       row.ListenAddress,
			"port":                 row.Port,
			"public_port":          row.PublicPort,
			"parent_protocol_id":   parentID,
			"multiplier_milli":     row.MultiplierMilli,
			"egress_protocol":      row.EgressProtocol,
			"egress_proxy_pool_id": row.EgressProxyPoolID,
			"egress_pool_selector": row.EgressPoolSelector,
			"is_active":            row.IsActive,
		}
		if row.DeploymentMode == "external" {
			updates["node_id"] = nil
			row.NodeID = 0
		} else {
			updates["node_id"] = row.NodeID
		}
		update := tx.Model(&model.ProtocolEndpoint{}).Where("id = ? AND revision = ?", previous.ID, previous.Revision).Updates(updates)
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return network.ErrNetworkEntryConflict
		}
		if previous.ParentProtocolID != nil && *previous.ParentProtocolID != parentID {
			if err := enqueueForwardEndpointPublishes(tx, previous, actor); err != nil {
				return err
			}
		}
		if previous.NodeID != 0 && previous.NodeID != row.NodeID {
			if err := EnqueuePublication(tx, previous.NodeID, 0, actor); err != nil {
				return err
			}
		}
	}

	taskIDs, err := applyForwardMembershipMutations(tx, admin, row, change)
	if err != nil {
		return err
	}
	prevParent := uint(0)
	if previous.ParentProtocolID != nil {
		prevParent = *previous.ParentProtocolID
	}
	if before != nil && (prevParent != parentID || previous.IsActive != row.IsActive) {
		var groupIDs []uint
		if err := tx.Model(&model.NodeGroupEndpoint{}).Where("protocol_endpoint_id = ?", row.ID).Pluck("node_group_id", &groupIDs).Error; err != nil {
			return err
		}
		for _, groupID := range groupIDs {
			var group model.NodeGroup
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&group, groupID).Error; err != nil {
				return err
			}
			group.Revision++
			if err := tx.Model(&group).Update("revision", group.Revision).Error; err != nil {
				return err
			}
			taskID, err := persistNetworkEntryReconcileTask(tx, admin, group, parentID, change.CredentialProtocols, change.Now)
			if err != nil {
				return err
			}
			taskIDs = append(taskIDs, taskID)
		}
	}
	action := "network_entry.create"
	if before != nil {
		action = "network_entry.update"
	}
	if err := tx.Create(&model.AuditLog{UserID: &admin.ID, Actor: admin.Email, Action: action, Target: fmt.Sprintf("network_entry:%d", row.ForwardPublicID()), Detail: fmt.Sprintf("node=%d endpoint=%d", row.NodeID, parentID)}).Error; err != nil {
		return err
	}
	if before != nil {
		if err := enqueueForwardEndpointPublishes(tx, row, actor); err != nil {
			return err
		}
	}
	if err := tx.First(&row, row.ID).Error; err != nil {
		return err
	}
	*out = network.NetworkEntryMutationResult{Entry: forwardEndpointRecordView(row), HasPath: row.ForwardPathConfig != "", ReconcileTaskIDs: taskIDs}
	return nil
}

func networkEntryAdministrator(tx *gorm.DB, actor uint) error {
	if _, err := providerAdmin(tx, actor); err != nil {
		if errors.Is(err, network.ErrProviderPermission) {
			return network.ErrNetworkEntryPermission
		}
		return err
	}
	return nil
}

func forwardEndpointMutationSnapshot(row model.ProtocolEndpoint) network.NetworkEntryMutationSnapshot {
	return network.NetworkEntryMutationSnapshot{Entry: forwardEndpointRecordView(row), PathCiphertext: row.ForwardPathConfig}
}

func forwardEndpointRecordView(row model.ProtocolEndpoint) network.NetworkEntryRecord {
	var endpointID uint
	if row.ParentProtocolID != nil {
		endpointID = *row.ParentProtocolID
	}
	sortOrder := row.SortOrder
	return network.NetworkEntryRecord{
		DeploymentMode: row.DeploymentMode, ID: row.ForwardPublicID(), ProxyPoolID: row.EgressProxyPoolID, ProxyPoolSelector: row.EgressPoolSelector, DeliverySortOrder: &sortOrder,
		Network: row.ForwardNetwork, Name: row.Name, NodeID: row.NodeID, EndpointID: endpointID,
		Address: row.Address, ListenAddress: row.ListenAddress, Port: row.Port, PublicPort: row.PublicPort, Enabled: row.IsActive,
		Revision: row.Revision, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func networkEntryMutationPortAvailable(tx *gorm.DB, nodeID uint, port int, excludeRowID uint) error {
	for _, query := range []*gorm.DB{
		tx.Model(&model.ProtocolEndpoint{}).Where("node_id = ? AND port = ? AND id <> ?", nodeID, port, excludeRowID),
		tx.Model(&model.PortForward{}).Where("node_id = ? AND port = ?", nodeID, port),
		tx.Model(&model.ProtocolCredential{}).Where("node_id = ? AND listen_port = ?", nodeID, port),
	} {
		var count int64
		if err := query.Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return &network.NetworkEntryMutationValidation{Message: fmt.Sprintf("A 的端口 %d 已被协议、凭据或其他入口占用", port)}
		}
	}
	return nil
}

func enqueueForwardEndpointPublishes(tx *gorm.DB, entry model.ProtocolEndpoint, actor uint) error {
	if entry.ParentProtocolID != nil && *entry.ParentProtocolID != 0 {
		var endpoint model.ProtocolEndpoint
		if err := tx.First(&endpoint, *entry.ParentProtocolID).Error; err != nil {
			return err
		}
		if err := EnqueueNodePublication(tx, endpoint.NodeID, endpoint.ID, actor); err != nil {
			return err
		}
	}
	if entry.NodeID == 0 {
		return nil
	}
	return EnqueuePublication(tx, entry.NodeID, 0, actor)
}

func applyForwardMembershipMutations(tx *gorm.DB, admin model.User, entry model.ProtocolEndpoint, change network.NetworkEntryMutationChange) ([]uint, error) {
	taskIDs := make([]uint, 0, len(change.MembershipChanges))
	var parentID uint
	if entry.ParentProtocolID != nil {
		parentID = *entry.ParentProtocolID
	}
	for _, item := range change.MembershipChanges {
		var group model.NodeGroup
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&group, item.NodeGroupID).Error; err != nil {
			return nil, &network.NetworkEntryMutationValidation{Message: "节点组不存在，请重新选择"}
		}
		if group.Revision != item.ExpectedRevision {
			return nil, network.ErrNetworkEntryConflict
		}
		var existing model.NodeGroupEndpoint
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("node_group_id = ? AND protocol_endpoint_id = ?", group.ID, entry.ID).First(&existing).Error
		exists := err == nil
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if exists == item.Member {
			continue
		}
		if item.Member && !entry.IsActive {
			return nil, &network.NetworkEntryMutationValidation{Message: "请先启用前置服务再加入节点组"}
		}
		if err := replaceForwardGroupMembership(tx, group.ID, entry, item.Member); err != nil {
			return nil, err
		}
		group.Revision++
		if err := tx.Model(&model.NodeGroup{}).Where("id = ? AND revision = ?", group.ID, item.ExpectedRevision).Update("revision", group.Revision).Error; err != nil {
			return nil, err
		}
		taskID, err := persistNetworkEntryReconcileTask(tx, admin, group, parentID, change.CredentialProtocols, change.Now)
		if err != nil {
			return nil, err
		}
		taskIDs = append(taskIDs, taskID)
	}
	return taskIDs, nil
}

func replaceForwardGroupMembership(tx *gorm.DB, groupID uint, entry model.ProtocolEndpoint, member bool) error {
	if !member {
		if err := tx.Where("node_group_id = ? AND protocol_endpoint_id = ?", groupID, entry.ID).Delete(&model.NodeGroupEndpoint{}).Error; err != nil {
			return err
		}
	} else {
		var maxSort int
		_ = tx.Model(&model.NodeGroupEndpoint{}).Where("node_group_id = ?", groupID).Select("COALESCE(MAX(sort_order), -1)").Scan(&maxSort).Error
		link := model.NodeGroupEndpoint{NodeGroupID: groupID, ProtocolEndpointID: entry.ID, SortOrder: maxSort + 1}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "node_group_id"}, {Name: "protocol_endpoint_id"}}, DoNothing: true}).Create(&link).Error; err != nil {
			return err
		}
	}
	if entry.ParentProtocolID != nil && *entry.ParentProtocolID != 0 {
		var endpoint model.ProtocolEndpoint
		if err := tx.First(&endpoint, *entry.ParentProtocolID).Error; err != nil {
			return err
		}
		return EnqueueNodePublication(tx, endpoint.NodeID, endpoint.ID, 0)
	}
	return nil
}

func persistNetworkEntryReconcileTask(tx *gorm.DB, admin model.User, group model.NodeGroup, endpointID uint, supported []string, now time.Time) (uint, error) {
	protocolSet := map[string]bool{}
	for _, protocol := range supported {
		protocolSet[strings.ToLower(strings.TrimSpace(protocol))] = true
	}
	var targets []struct {
		NodeID     uint
		EndpointID uint
	}
	var activeSubscriptions int64
	if err := tx.Model(&model.Subscription{}).Where(credentialstore.SubscriptionGroupMatch("subscriptions", "?")+" AND status = ? AND end_at > ? AND flow_used < flow_total", group.ID, group.ID, "active", now).Count(&activeSubscriptions).Error; err != nil {
		return 0, err
	}
	if activeSubscriptions > 0 && endpointID != 0 {
		var endpoint model.ProtocolEndpoint
		if err := tx.First(&endpoint, endpointID).Error; err != nil {
			return 0, err
		}
		if protocolSet[strings.ToLower(strings.TrimSpace(endpoint.Protocol))] {
			targets = append(targets, struct {
				NodeID     uint
				EndpointID uint
			}{endpoint.NodeID, endpoint.ID})
		}
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].NodeID < targets[j].NodeID })
	nodeIDs := make([]uint, 0, len(targets))
	endpointIDsByNode := map[string][]uint{}
	for _, target := range targets {
		nodeIDs = append(nodeIDs, target.NodeID)
		endpointIDsByNode[strconv.FormatUint(uint64(target.NodeID), 10)] = []uint{target.EndpointID}
	}
	scope, err := json.Marshal(struct {
		NodeGroupID uint   `json:"node_group_id"`
		NodeIDs     []uint `json:"node_ids"`
	}{group.ID, nodeIDs})
	if err != nil {
		return 0, err
	}
	content, err := json.Marshal(network.BatchOperationContent{RequestedBy: admin.ID, Actor: admin.Email, NodeGroupID: group.ID, EndpointIDsByNode: endpointIDsByNode})
	if err != nil {
		return 0, err
	}
	batchTargets := make([]jobs.BatchSubmissionTarget, 0, len(nodeIDs)+1)
	batchTargets = append(batchTargets, jobs.BatchSubmissionTarget{Type: "node_group", ID: group.ID})
	for _, nodeID := range nodeIDs {
		batchTargets = append(batchTargets, jobs.BatchSubmissionTarget{Type: "node", ID: nodeID})
	}
	receipt, err := jobstore.PersistBatchSubmission(tx, jobs.BatchSubmissionActor{ID: admin.ID, Email: admin.Email}, jobs.BatchSubmission{
		Type: networkEntryReconcileTaskType, Scope: string(scope), Content: string(content),
		IdempotencyKey: fmt.Sprintf("node-group-reconcile:%d:%d", group.ID, group.Revision), MaxAttempts: 3,
		ScheduledAt: now, Targets: batchTargets,
	})
	return receipt.ID, err
}
