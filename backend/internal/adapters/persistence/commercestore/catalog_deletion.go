package commercestore

import (
	"context"
	"fmt"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/entitlementstore"
	"github.com/zerodenet/zboard/backend/internal/capabilities/commerce"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type CatalogDeletion struct{ DB *gorm.DB }

func (s CatalogDeletion) CheckPlanDeletion(ctx context.Context, actor, id uint) (out commerce.CatalogDeletionCheck, err error) {
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := administrator(tx, actor); err != nil {
			return err
		}
		var plan model.Plan
		if err := tx.First(&plan, id).Error; err != nil {
			return resourceError(err)
		}
		var skuIDs []uint
		if err := tx.Model(&model.PlanSKU{}).Where("plan_id = ?", id).Pluck("id", &skuIDs).Error; err != nil {
			return err
		}
		out, err = buildCatalogDeletionCheck(tx, id, plan.Name, skuIDs, true, false)
		return err
	})
	return
}

func (s CatalogDeletion) CheckSKUDeletion(ctx context.Context, actor, id uint) (out commerce.CatalogDeletionCheck, err error) {
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := administrator(tx, actor); err != nil {
			return err
		}
		var sku model.PlanSKU
		if err := tx.First(&sku, id).Error; err != nil {
			return resourceError(err)
		}
		out, err = buildCatalogDeletionCheck(tx, 0, sku.Name, []uint{sku.ID}, false, false)
		return err
	})
	return
}

func (s CatalogDeletion) DeletePlan(ctx context.Context, actor, id uint) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		user, err := administrator(tx, actor)
		if err != nil {
			return err
		}
		var plan model.Plan
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&plan, id).Error; err != nil {
			return resourceError(err)
		}
		var ids []uint
		if err := tx.Model(&model.PlanSKU{}).Where("plan_id = ?", id).Pluck("id", &ids).Error; err != nil {
			return err
		}
		check, err := buildCatalogDeletionCheck(tx, id, plan.Name, ids, true, true)
		if err != nil {
			return err
		}
		if len(check.Blockers) > 0 {
			return &commerce.CatalogDeletionBlocked{Check: check}
		}
		if err := deleteCatalogSKUs(tx, ids); err != nil {
			return err
		}
		if err := replacePlanExtraGroups(tx, plan.ID, nil); err != nil {
			return err
		}
		if err := tx.Delete(&plan).Error; err != nil {
			return err
		}
		return tx.Create(&model.AuditLog{UserID: &user.ID, Actor: user.Email, Action: "plan.delete", Target: fmt.Sprintf("plan:%d", id)}).Error
	})
}

func (s CatalogDeletion) DeleteSKU(ctx context.Context, actor, id uint) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		user, err := administrator(tx, actor)
		if err != nil {
			return err
		}
		var identity model.PlanSKU
		if err := tx.Select("id", "plan_id").First(&identity, id).Error; err != nil {
			return resourceError(err)
		}
		// All SKU mutations lock their parent before the SKU itself.
		var plan model.Plan
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&plan, identity.PlanID).Error; err != nil {
			return resourceError(err)
		}
		var sku model.PlanSKU
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&sku, id).Error; err != nil {
			return resourceError(err)
		}
		check, err := buildCatalogDeletionCheck(tx, 0, sku.Name, []uint{sku.ID}, false, true)
		if err != nil {
			return err
		}
		if len(check.Blockers) > 0 {
			return &commerce.CatalogDeletionBlocked{Check: check}
		}
		others, err := purchasableSKUs(tx, plan.ID, id)
		if err != nil {
			return err
		}
		if err := deleteCatalogSKUs(tx, []uint{sku.ID}); err != nil {
			return err
		}
		updates := map[string]any{"revision": plan.Revision + 1}
		if len(others) == 0 {
			updates["is_active"] = false
		}
		if err := tx.Model(&plan).Updates(updates).Error; err != nil {
			return err
		}
		return tx.Create(&model.AuditLog{UserID: &user.ID, Actor: user.Email, Action: "plan.sku.delete", Target: fmt.Sprintf("plan_sku:%d", id), Detail: fmt.Sprintf("plan=%d", plan.ID)}).Error
	})
}

func buildCatalogDeletionCheck(tx *gorm.DB, planID uint, name string, skuIDs []uint, isPlan, lock bool) (commerce.CatalogDeletionCheck, error) {
	id := planID
	if !isPlan && len(skuIDs) > 0 {
		id = skuIDs[0]
	}
	check := commerce.CatalogDeletionCheck{
		ID:       id,
		Name:     name,
		Blockers: []commerce.CatalogDeletionBlocker{},
		Warnings: []commerce.CatalogDeletionBlocker{},
		Effects:  []string{},
	}
	grace, err := entitlementstore.RecoveryGracePeriod(tx)
	if err != nil {
		return check, err
	}
	now := tx.NowFunc().UTC()
	cutoff := now.Add(-grace)

	catalogReference := func(db *gorm.DB) *gorm.DB {
		switch {
		case planID != 0 && len(skuIDs) > 0:
			return db.Where("plan_id = ? OR plan_sku_id IN ?", planID, skuIDs)
		case planID != 0:
			return db.Where("plan_id = ?", planID)
		case len(skuIDs) > 0:
			return db.Where("plan_sku_id IN ?", skuIDs)
		default:
			return db.Where("1 = 0")
		}
	}
	applyLock := func(db *gorm.DB) *gorm.DB {
		if lock {
			return db.Clauses(clause.Locking{Strength: "SHARE"})
		}
		return db
	}

	var pendingOrders int64
	if err := applyLock(catalogReference(tx.Model(&model.Order{}))).Where("status IN ?", []string{"pending", "failed"}).Count(&pendingOrders).Error; err != nil {
		return check, err
	}
	if pendingOrders > 0 {
		check.Blockers = append(check.Blockers, commerce.CatalogDeletionBlocker{
			Code:    "pending_orders",
			Message: fmt.Sprintf("仍有 %d 笔待支付或失败待处理订单引用此项；请先取消或处理相关订单，或先将套餐转为草稿。", pendingOrders),
			Href:    "/admin/orders",
		})
	}

	// Only active subscriptions or expired subscriptions still inside the
	// recovery grace window block catalog deletion. Terminal historical
	// subscriptions keep their order/closed-entitlement snapshots independently.
	var liveSubscriptions int64
	if err := applyLock(catalogReference(tx.Model(&model.Subscription{}))).
		Where("status = ? OR (status = ? AND (ended_at IS NULL OR (lifecycle IN ? AND end_reason <> ? AND COALESCE(ended_at, end_at) > ?)))",
			"active", "expired", []string{"renewable", ""}, "canceled", cutoff).
		Count(&liveSubscriptions).Error; err != nil {
		return check, err
	}
	if liveSubscriptions > 0 {
		check.Blockers = append(check.Blockers, commerce.CatalogDeletionBlocker{
			Code:    "active_subscriptions",
			Message: fmt.Sprintf("仍有 %d 个有效或恢复宽限期内的订阅使用此项；请等待订阅结束或先停用销售。", liveSubscriptions),
			Href:    "/admin/subscriptions",
		})
	}

	if len(skuIDs) > 0 {
		var enabledRenewals int64
		if err := applyLock(tx.Model(&model.SubscriptionAutomaticRenewal{})).
			Where("plan_sku_id IN ? AND enabled = ?", skuIDs, true).
			Count(&enabledRenewals).Error; err != nil {
			return check, err
		}
		if enabledRenewals > 0 {
			check.Blockers = append(check.Blockers, commerce.CatalogDeletionBlocker{
				Code:    "active_automatic_renewals",
				Message: fmt.Sprintf("仍有 %d 条启用中的自动续费协议指向该销售规格；请先停用对应订阅的自动续费。", enabledRenewals),
				Href:    "/admin/subscriptions",
			})
		}
	}

	var historicalSubscriptions int64
	if err := catalogReference(tx.Model(&model.Subscription{})).
		Where("NOT (status = ? OR (status = ? AND (ended_at IS NULL OR (lifecycle IN ? AND end_reason <> ? AND COALESCE(ended_at, end_at) > ?))))",
			"active", "expired", []string{"renewable", ""}, "canceled", cutoff).
		Count(&historicalSubscriptions).Error; err != nil {
		return check, err
	}
	if historicalSubscriptions > 0 {
		check.Warnings = append(check.Warnings, commerce.CatalogDeletionBlocker{
			Code:    "historical_subscriptions",
			Message: fmt.Sprintf("关联的 %d 条已结束历史订阅不受影响，历史订单收据和流量账本完整保留。", historicalSubscriptions),
			Href:    "/admin/subscriptions",
		})
	}

	if isPlan {
		check.Effects = append(check.Effects,
			fmt.Sprintf("删除套餐及其下 %d 个销售规格与权限组绑定关系（权限组本身保留）。", len(skuIDs)),
			"已完成的订单收据、已结束订阅与历史流量账本不受影响。",
		)
	} else {
		check.Effects = append(check.Effects,
			"删除此销售规格及其允许操作配置；若套餐下不再有其他可新购规格，套餐将自动转为草稿。",
			"已完成的订单收据与历史账本不受影响。",
		)
	}
	return check, nil
}

func deleteCatalogSKUs(tx *gorm.DB, ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	// Clear disabled automatic renewal rows left behind by terminal subscriptions
	// before deleting plan_skus so fk_subscription_automatic_renewals_sku stays satisfied.
	if err := tx.Where("plan_sku_id IN ? AND enabled = ?", ids, false).Delete(&model.SubscriptionAutomaticRenewal{}).Error; err != nil {
		return err
	}
	if err := tx.Where("plan_sku_id IN ?", ids).Delete(&model.PlanSKUOperation{}).Error; err != nil {
		return err
	}
	return tx.Delete(&model.PlanSKU{}, ids).Error
}
