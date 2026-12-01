package handler

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

func deleteCatalog(t *testing.T, f orderFixture, id uint, plan bool) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	path := fmt.Sprintf("/api/v1/admin/plan-skus/%d", id)
	handler := f.h.PlanSKUDeleteCommerceHandler
	if plan {
		path = fmt.Sprintf("/api/v1/admin/plans/%d", id)
		handler = f.h.PlanDeleteCommerceHandler
	}
	handler(w, announcementRequest(http.MethodDelete, path, f.token, ""))
	return w
}

func TestCatalogDeletionRejectsReferencedCatalogWithoutBreakingFulfillment(t *testing.T) {
	for _, plan := range []bool{false, true} {
		t.Run(fmt.Sprintf("plan=%t", plan), func(t *testing.T) {
			f := newOrderFixture(t)
			existing := f.paid(t, f.create(t, 0).ID)
			pending := f.create(t, 0)
			var before model.Subscription
			if err := f.h.db.First(&before, existing.SubscriptionID).Error; err != nil {
				t.Fatal(err)
			}
			id := f.skuRecord.ID
			if plan {
				id = f.planRecord.ID
			}
			if w := deleteCatalog(t, f, id, plan); w.Code != http.StatusConflict {
				t.Fatal(w.Code, w.Body.String())
			}
			var sku model.PlanSKU
			if err := f.h.db.First(&sku, f.skuRecord.ID).Error; err != nil || sku.ArchivedAt != nil || sku.IsActive != f.skuRecord.IsActive {
				t.Fatal("rejected deletion changed SKU", sku, err)
			}
			var product model.Plan
			if err := f.h.db.First(&product, f.planRecord.ID).Error; err != nil || product.ArchivedAt != nil || product.IsActive != f.planRecord.IsActive {
				t.Fatal("rejected deletion changed product", product, err)
			}
			var after model.Subscription
			if err := f.h.db.First(&after, before.ID).Error; err != nil || before != after {
				t.Fatal("existing service changed", before, after, err)
			}
			settled := f.paid(t, pending.ID)
			var created model.Subscription
			if err := f.h.db.First(&created, settled.SubscriptionID).Error; err != nil || created.FlowTotal != pending.TrafficBytes || created.PlanID != pending.PlanID || created.PlanSKUID != pending.PlanSKUID {
				t.Fatal("order snapshot lost", created, pending, err)
			}
		})
	}
}

func TestCatalogDeletionPhysicallyRemovesUnreferencedRows(t *testing.T) {
	for _, plan := range []bool{false, true} {
		t.Run(fmt.Sprintf("plan=%t", plan), func(t *testing.T) {
			f := newOrderFixture(t)
			id := f.skuRecord.ID
			if plan {
				id = f.planRecord.ID
			}
			if w := deleteCatalog(t, f, id, plan); w.Code != http.StatusOK {
				t.Fatal(w.Code, w.Body.String())
			}
			if err := f.h.db.First(&model.PlanSKU{}, f.skuRecord.ID).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatal("SKU record remains", err)
			}
			var product model.Plan
			err := f.h.db.First(&product, f.planRecord.ID).Error
			if plan && !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatal("plan record remains", err)
			}
			if !plan && (err != nil || product.IsActive) {
				t.Fatal("plan without a purchasable SKU should be draft", product, err)
			}
		})
	}
}

func TestCatalogDeletionAllowsHistoryAndBlocksOrdersThatCanStillSettle(t *testing.T) {
	for _, plan := range []bool{false, true} {
		t.Run(fmt.Sprintf("plan=%t", plan), func(t *testing.T) {
			f := newOrderFixture(t)
			id := f.skuRecord.ID
			if plan {
				id = f.planRecord.ID
			}
			order := f.create(t, 0)
			for _, status := range []string{"pending", "failed"} {
				if err := f.h.db.Model(&model.Order{}).Where("id = ?", order.ID).Update("status", status).Error; err != nil {
					t.Fatal(err)
				}
				if w := deleteCatalog(t, f, id, plan); w.Code != http.StatusConflict {
					t.Fatal(status, w.Code, w.Body.String())
				}
			}
			settled := f.paid(t, order.ID)
			if w := deleteCatalog(t, f, id, plan); w.Code != http.StatusConflict {
				t.Fatal("live subscription did not protect its catalog", w.Code, w.Body.String())
			}
			// Model a historical sale whose subscription has already been removed.
			if err := f.h.db.Where("id = ?", settled.SubscriptionID).Delete(&model.Subscription{}).Error; err != nil {
				t.Fatal(err)
			}
			var before model.Order
			if err := f.h.db.First(&before, order.ID).Error; err != nil || before.FulfilledAt == nil || before.PurchaseSnapshot == "" {
				t.Fatal("expected fulfilled order with its purchase snapshot", err)
			}
			if w := deleteCatalog(t, f, id, plan); w.Code != http.StatusOK {
				t.Fatal(w.Code, w.Body.String())
			}
			var after model.Order
			if err := f.h.db.First(&after, order.ID).Error; err != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("catalog deletion changed the historical order", err)
			}
			if err := f.h.db.First(&model.PlanSKU{}, f.skuRecord.ID).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatal("catalog row remains", err)
			}
		})
	}
}

func TestCatalogDeletionRechecksAdministratorAndAllowsInactiveSKU(t *testing.T) {
	f := newOrderFixture(t)
	f.h.db.Model(&f.skuRecord).Update("is_active", false)
	f.h.db.Model(&model.User{}).Where("id = 1").Update("is_admin", false)
	if w := deleteCatalog(t, f, f.skuRecord.ID, false); w.Code != 403 {
		t.Fatal(w.Code)
	}
	var sku model.PlanSKU
	f.h.db.First(&sku, f.skuRecord.ID)
	if sku.ArchivedAt != nil {
		t.Fatal("unauthorized archive")
	}
	f.h.db.Model(&model.User{}).Where("id = 1").Update("is_admin", true)
	if w := deleteCatalog(t, f, sku.ID, false); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
