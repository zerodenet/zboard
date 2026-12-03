package commercestore

import (
	"context"
	"fmt"

	"github.com/zerodenet/zboard/backend/internal/capabilities/commerce"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type CatalogDeletion struct{ DB *gorm.DB }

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
		if err := checkCatalogReferences(tx, id, ids); err != nil {
			return err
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
		if err := checkCatalogReferences(tx, 0, []uint{sku.ID}); err != nil {
			return err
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

// The caller holds the parent plan lock used by catalog and checkout writers.
func checkCatalogReferences(tx *gorm.DB, planID uint, skuIDs []uint) error {
	catalogReference := tx.Where("plan_sku_id IN ?", skuIDs)
	if planID != 0 {
		catalogReference = catalogReference.Or("plan_id = ?", planID)
	}
	queries := []*gorm.DB{
		tx.Model(&model.Order{}).Where(catalogReference).Where("status IN ?", []string{"pending", "failed"}),
		tx.Model(&model.Subscription{}).Where(catalogReference),
	}
	if len(skuIDs) > 0 {
		queries = append(queries, tx.Model(&model.SubscriptionAutomaticRenewal{}).Where("plan_sku_id IN ?", skuIDs))
	}
	for _, query := range queries {
		var exists int
		if err := query.Clauses(clause.Locking{Strength: "SHARE"}).Select("1").Limit(1).Scan(&exists).Error; err != nil {
			return err
		}
		if exists != 0 {
			return commerce.ErrCatalogEntryInUse
		}
	}
	return nil
}

func deleteCatalogSKUs(tx *gorm.DB, ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	if err := tx.Where("plan_sku_id IN ?", ids).Delete(&model.PlanSKUOperation{}).Error; err != nil {
		return err
	}
	return tx.Delete(&model.PlanSKU{}, ids).Error
}
