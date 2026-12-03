package commercestore

import (
	"context"
	"fmt"
	"slices"

	"github.com/zerodenet/zboard/backend/internal/capabilities/commerce"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type PlanUpdate struct{ DB *gorm.DB }

func (s PlanUpdate) Update(ctx context.Context, actor, id uint, request commerce.PlanUpdateRequest) (commerce.Plan, error) {
	var out commerce.Plan
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		user, err := administrator(tx, actor)
		if err != nil {
			return err
		}
		var current model.Plan
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("archived_at IS NULL").First(&current, id).Error; err != nil {
			return resourceError(err)
		}
		extras, err := planExtraGroups(tx, []uint{id})
		if err != nil {
			return err
		}
		before := withPlanGroups(planView(current), nil, extras[id])
		candidate, fields, err := commerce.ApplyPlanUpdate(before, request)
		if err != nil {
			return err
		}
		if request.NodeGroupID != nil || request.NodeGroupIDs != nil || (candidate.IsActive && request.IsActive != nil) {
			if err := validatePlanAccessGroups(tx, candidate, request); err != nil {
				return err
			}
		}
		if candidate.IsActive {
			rows, err := purchasableSKUs(tx, id, 0)
			if err != nil {
				return err
			}
			if err := commerce.ValidatePublication(true, len(rows)); err != nil {
				return err
			}
		}
		groupsChanged := !slices.Equal(before.AccessGroupIDs(), candidate.AccessGroupIDs())
		syncScope, err := preparePlanSubscriptionSync(tx, before, candidate, groupsChanged, request.SyncTrafficQuota, request.SyncResetPolicy)
		if err != nil {
			return err
		}
		updated := planRow(candidate)
		fields = append(fields, "revision")
		result := tx.Model(&updated).Where("revision = ?", current.Revision).Select(fields).Updates(&updated)
		if result.Error != nil {
			return planWriteError(result.Error)
		}
		if result.RowsAffected != 1 {
			return &commerce.PlanRevisionError{Current: current.Revision}
		}
		if groupsChanged {
			if err := replacePlanExtraGroups(tx, id, candidate.AccessGroupIDs()); err != nil {
				return err
			}
		}
		groupSynced := 0
		if groupsChanged {
			var err error
			groupSynced, err = synchronizePlanGroup(tx, before, candidate, actor, syncScope)
			if err != nil {
				return err
			}
		}
		synced := 0
		if request.SyncTrafficQuota {
			var err error
			synced, err = synchronizePlanTrafficQuota(tx, candidate, actor, syncScope)
			if err != nil {
				return err
			}
		}
		resetSynced := 0
		if request.SyncResetPolicy {
			resetSynced, err = synchronizePlanResetPolicy(tx, candidate, actor, syncScope)
			if err != nil {
				return err
			}
		}
		if err := tx.Create(&model.AuditLog{UserID: &user.ID, Actor: user.Email, Action: "plan.update", Target: fmt.Sprintf("plan:%d", id), Detail: fmt.Sprintf("fields=%d node_group=%d previous_node_group=%d group_subscriptions=%d revision=%d sync_traffic_quota=%t subscriptions=%d sync_reset_policy=%t reset_subscriptions=%d", len(fields)-1, candidate.NodeGroupID, current.NodeGroupID, groupSynced, candidate.Revision, request.SyncTrafficQuota, synced, request.SyncResetPolicy, resetSynced)}).Error; err != nil {
			return err
		}
		if err := tx.Preload("SKUs", "archived_at IS NULL").First(&updated, id).Error; err != nil {
			return err
		}
		out = planView(updated)
		out.NodeGroupIDs = candidate.AccessGroupIDs()
		return nil
	})
	if err != nil {
		return commerce.Plan{}, err
	}
	return out, nil
}
