package networkstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/credentialstore"
	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/jobstore"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type NodeGroupRemoval struct{ DB *gorm.DB }

func (s NodeGroupRemoval) CheckNodeGroupDeletion(ctx context.Context, actor, id uint) (out network.DeletionCheck, err error) {
	if s.DB == nil {
		return out, network.ErrNodeGroupRemovalUnavailable
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := nodeGroupRemovalAdministrator(tx, actor); err != nil {
			return err
		}
		var group model.NodeGroup
		if err := tx.First(&group, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return network.ErrNodeGroupNotFound
			}
			return err
		}
		out, err = nodeGroupDeletionCheck(tx, group)
		return err
	})
	return
}

func (s NodeGroupRemoval) RemoveNodeGroup(ctx context.Context, actor, id uint) (out network.NodeGroupRemovalFacts, err error) {
	if s.DB == nil {
		return out, network.ErrNodeGroupRemovalUnavailable
	}
	err = jobstore.New(s.DB).WithLedgerLock(ctx, func(tx *gorm.DB) error {
		admin, err := providerAdmin(tx, actor)
		if err != nil {
			if errors.Is(err, network.ErrProviderPermission) {
				return network.ErrNodeGroupRemovalPermission
			}
			return err
		}
		var group model.NodeGroup
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&group, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				out = network.NodeGroupRemovalFacts{ID: id, AlreadyDeleted: true}
				return nil
			}
			return err
		}

		affectedNodeIDs, err := nodeGroupBoundNodeIDs(tx, group.ID)
		if err != nil {
			return err
		}

		// Lock every plan referencing this group (primary or extra) so multi-group
		// plans promote a remaining extra group and single-group plans transition
		// cleanly to unassigned (node_group_id = 0) without blocking deletion.
		var plans []model.Plan
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where(credentialstore.PlanGroupMatch("plans", "?"), group.ID, group.ID).
			Order("id ASC").Find(&plans).Error; err != nil {
			return err
		}
		if err := tx.Where("node_group_id = ?", group.ID).Delete(&model.PlanNodeGroup{}).Error; err != nil {
			return err
		}
		promotedPlans, unassignedPlans := 0, 0
		for _, plan := range plans {
			nextPrimary := plan.NodeGroupID
			if plan.NodeGroupID == group.ID {
				var remaining []uint
				if err := tx.Model(&model.PlanNodeGroup{}).
					Where("plan_id = ?", plan.ID).
					Order("node_group_id ASC").Limit(1).
					Pluck("node_group_id", &remaining).Error; err != nil {
					return err
				}
				if len(remaining) > 0 {
					nextPrimary = remaining[0]
					if err := tx.Where("plan_id = ? AND node_group_id = ?", plan.ID, nextPrimary).Delete(&model.PlanNodeGroup{}).Error; err != nil {
						return err
					}
					promotedPlans++
				} else {
					nextPrimary = 0
					unassignedPlans++
				}
			}
			if err := tx.Model(&model.Plan{}).Where("id = ?", plan.ID).Updates(map[string]any{
				"node_group_id": nextPrimary,
				"revision":      plan.Revision + 1,
			}).Error; err != nil {
				return err
			}
			if plan.NodeGroupID == group.ID {
				if err := tx.Model(&model.Subscription{}).
					Where("plan_id = ? AND node_group_id = ?", plan.ID, group.ID).
					Update("node_group_id", nextPrimary).Error; err != nil {
					return err
				}
			}
		}

		// Clear any standalone or historical subscriptions that directly pointed
		// to the removed group so no dangling node_group_id remains.
		if err := tx.Model(&model.Subscription{}).
			Where("node_group_id = ?", group.ID).
			Update("node_group_id", 0).Error; err != nil {
			return err
		}

		if err := tx.Where("node_group_id = ?", group.ID).Delete(&model.NodeGroupEndpoint{}).Error; err != nil {
			return err
		}
		if err := tx.Where("node_group_id = ?", group.ID).Delete(&model.NodeGroupNetworkEntry{}).Error; err != nil {
			return err
		}
		if err := tx.Delete(&group).Error; err != nil {
			return err
		}

		for _, nodeID := range affectedNodeIDs {
			if err := EnqueuePublication(tx, nodeID, 0, admin.ID); err != nil {
				return err
			}
		}

		if err := tx.Create(&model.AuditLog{
			UserID: &admin.ID, Actor: admin.Email, Action: "node_group.delete",
			Target: fmt.Sprintf("node_group:%d", group.ID),
			Detail: fmt.Sprintf("name=%s plans=%d promoted_plans=%d unassigned_plans=%d publish_nodes=%d", group.Name, len(plans), promotedPlans, unassignedPlans, len(affectedNodeIDs)),
		}).Error; err != nil {
			return err
		}
		out = network.NodeGroupRemovalFacts{ID: group.ID}
		return nil
	})
	return
}

func nodeGroupRemovalAdministrator(tx *gorm.DB, actor uint) error {
	if _, err := providerAdmin(tx, actor); err != nil {
		if errors.Is(err, network.ErrProviderPermission) {
			return network.ErrNodeGroupRemovalPermission
		}
		return err
	}
	return nil
}

func nodeGroupBoundNodeIDs(tx *gorm.DB, groupID uint) ([]uint, error) {
	closed := []string{"deleting", "archived"}
	var directNodes, entryLandingNodes, entryHostNodes []uint
	if err := tx.Table("node_group_endpoints AS link").
		Joins("JOIN protocol_endpoints AS endpoint ON endpoint.id = link.protocol_endpoint_id").
		Joins("JOIN nodes ON nodes.id = endpoint.node_id").
		Where("link.node_group_id = ? AND endpoint.deleted_at IS NULL AND nodes.lifecycle_status NOT IN ?", groupID, closed).
		Distinct().Pluck("endpoint.node_id", &directNodes).Error; err != nil {
		return nil, err
	}
	if err := tx.Table("node_group_network_entries AS link").
		Joins("JOIN network_entries AS entry ON entry.id = link.network_entry_id").
		Joins("JOIN protocol_endpoints AS endpoint ON endpoint.id = entry.endpoint_id").
		Joins("JOIN nodes ON nodes.id = endpoint.node_id").
		Where("link.node_group_id = ? AND endpoint.deleted_at IS NULL AND nodes.lifecycle_status NOT IN ?", groupID, closed).
		Distinct().Pluck("endpoint.node_id", &entryLandingNodes).Error; err != nil {
		return nil, err
	}
	if err := tx.Table("node_group_network_entries AS link").
		Joins("JOIN network_entries AS entry ON entry.id = link.network_entry_id").
		Joins("JOIN nodes ON nodes.id = entry.node_id").
		Where("link.node_group_id = ? AND entry.node_id > 0 AND nodes.lifecycle_status NOT IN ?", groupID, closed).
		Distinct().Pluck("entry.node_id", &entryHostNodes).Error; err != nil {
		return nil, err
	}
	combined := make([]uint, 0, len(directNodes)+len(entryLandingNodes)+len(entryHostNodes))
	combined = append(combined, directNodes...)
	combined = append(combined, entryLandingNodes...)
	combined = append(combined, entryHostNodes...)
	return uniqueSortedIDs(combined), nil
}

func nodeGroupDeletionCheck(tx *gorm.DB, group model.NodeGroup) (network.DeletionCheck, error) {
	check := network.DeletionCheck{
		ID:       group.ID,
		Name:     group.Name,
		Blockers: []network.DeletionBlocker{},
		Warnings: []network.DeletionBlocker{},
		Effects:  []string{},
	}
	var endpointCount, entryCount int64
	if err := tx.Model(&model.NodeGroupEndpoint{}).Where("node_group_id = ?", group.ID).Count(&endpointCount).Error; err != nil {
		return check, err
	}
	if err := tx.Model(&model.NodeGroupNetworkEntry{}).Where("node_group_id = ?", group.ID).Count(&entryCount).Error; err != nil {
		return check, err
	}

	var plans []model.Plan
	if err := tx.Where(credentialstore.PlanGroupMatch("plans", "?"), group.ID, group.ID).Order("id ASC").Find(&plans).Error; err != nil {
		return check, err
	}
	unassignedCount := 0
	for _, plan := range plans {
		if plan.NodeGroupID != group.ID {
			continue
		}
		var extras int64
		if err := tx.Model(&model.PlanNodeGroup{}).Where("plan_id = ? AND node_group_id <> ?", plan.ID, group.ID).Count(&extras).Error; err != nil {
			return check, err
		}
		if extras == 0 {
			unassignedCount++
		}
	}
	if len(plans) > 0 {
		message := fmt.Sprintf("有 %d 个套餐关联了此权限组；删除后将自动解绑（其中 %d 个套餐将变为未分配权限组，可随时重新绑定）。", len(plans), unassignedCount)
		check.Warnings = append(check.Warnings, network.DeletionBlocker{
			Code:    "bound_plans",
			Message: message,
			Href:    "/admin/plans",
		})
	}

	now := time.Now().UTC()
	var activeSubscriptions int64
	if err := tx.Model(&model.Subscription{}).
		Where(credentialstore.SubscriptionGroupMatch("subscriptions", "?")+" AND status = ? AND end_at > ?", group.ID, group.ID, "active", now).
		Count(&activeSubscriptions).Error; err != nil {
		return check, err
	}
	if activeSubscriptions > 0 {
		check.Warnings = append(check.Warnings, network.DeletionBlocker{
			Code:    "active_subscriptions",
			Message: fmt.Sprintf("有 %d 个有效订阅当前通过此权限组获取节点下发；删除后将缩小这些订阅的可用线路范围，不会删除订阅或历史账单。", activeSubscriptions),
			Href:    "/admin/subscriptions",
		})
	}

	check.Effects = append(check.Effects,
		fmt.Sprintf("删除此权限组，并解除 %d 条协议服务与 %d 条前置入口的归属关联（底层服务器、协议和前置入口均保留）。", endpointCount, entryCount),
		"自动解绑关联套餐与订阅对该权限组的引用，保留历史订单和流量账本。",
		"受影响服务器将自动排队更新运行配置并撤回不再授权的访问凭据。",
	)
	return check, nil
}
