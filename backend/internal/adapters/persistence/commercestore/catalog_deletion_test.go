package commercestore

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/commerce"
	"github.com/zerodenet/zboard/backend/internal/datastore"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

func catalogDeletionFixture(t *testing.T) (*gorm.DB, commerce.CatalogDeletion) {
	t.Helper()
	db, err := datastore.OpenWithDriver(datastore.DriverSQLite, filepath.Join(t.TempDir(), "catalog_deletion.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := datastore.RunMigrations(db); err != nil {
		t.Fatal(err)
	}
	for _, row := range []any{
		&model.AccountSubject{ID: 1},
		&model.AccountSubject{ID: 2},
		&model.User{ID: 1, Email: "admin@example.test", Password: "unused", IsAdmin: true, Status: "active"},
		&model.User{ID: 2, Email: "user@example.test", Password: "unused", Status: "active"},
		&model.NodeGroup{ID: 1, Name: "Default", Code: "default", IsEnabled: true, Revision: 1},
		&model.Plan{ID: 10, Name: "Standard", Slug: "standard", NodeGroupID: 1, TrafficBytes: 1024, IsActive: true, IsRenewable: true, DeviceLimit: 1},
		&model.PlanSKU{ID: 20, PlanID: 10, Code: "std-month", Name: "Monthly", SKUType: "new", EntitlementMode: "plan", BillingUnit: "month", BillingValue: 1, RenewalEffect: "extend_only", PriceCents: 1000, Currency: "CNY", IsActive: true},
		&model.PlanSKUOperation{PlanSKUID: 20, Operation: "purchase"},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db, commerce.CatalogDeletion{Repository: CatalogDeletion{DB: db}}
}

func TestCatalogDeletionAllowsTerminalSubscriptionsAndCleansDisabledAutoRenewals(t *testing.T) {
	db, svc := catalogDeletionFixture(t)
	now := time.Now().UTC()
	endedAt := now.Add(-10 * 24 * time.Hour)
	paidOrder := model.Order{ID: 100, UserID: 2, PlanID: 10, PlanSKUID: 20, TradeNo: "DD20260101000001", Status: "paid", PlanName: "Standard", SKUName: "Monthly", BillingUnit: "month", BillingValue: 1, TrafficBytes: 1024, DeviceLimit: 1}
	terminalSub := model.Subscription{ID: 200, UserID: 2, PlanID: 10, PlanSKUID: 20, NodeGroupID: 1, Status: "ended", StartAt: endedAt.Add(-30 * 24 * time.Hour), EndAt: endedAt, EndedAt: &endedAt, EndReason: "expired"}
	pastGraceSub := model.Subscription{ID: 201, UserID: 2, PlanID: 10, PlanSKUID: 20, NodeGroupID: 1, Status: "expired", Lifecycle: "renewable", StartAt: endedAt.Add(-30 * 24 * time.Hour), EndAt: endedAt, EndedAt: &endedAt, EndReason: "expired"}
	disabledRenewal := model.SubscriptionAutomaticRenewal{SubscriptionID: 200, UserID: 2, Enabled: false, PlanSKUID: 20, RootOrderID: 100, AgreementDigest: "digest", Revision: 1, State: "window_closed", NextAttemptAt: endedAt}
	for _, row := range []any{&paidOrder, &terminalSub, &pastGraceSub, &disabledRenewal} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	check, err := svc.CheckPlan(t.Context(), 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(check.Blockers) != 0 {
		t.Fatalf("expected no blockers for terminal historical subscriptions, got: %+v", check.Blockers)
	}
	if len(check.Warnings) == 0 || check.Warnings[0].Code != "historical_subscriptions" {
		t.Fatalf("expected historical_subscriptions warning, got: %+v", check.Warnings)
	}

	if err := svc.DeletePlan(t.Context(), 1, 10); err != nil {
		t.Fatalf("expected plan deletion to succeed: %v", err)
	}
	var planCount, skuCount, renewalCount, orderCount, subCount int64
	db.Model(&model.Plan{}).Count(&planCount)
	db.Model(&model.PlanSKU{}).Count(&skuCount)
	db.Model(&model.SubscriptionAutomaticRenewal{}).Count(&renewalCount)
	db.Model(&model.Order{}).Count(&orderCount)
	db.Model(&model.Subscription{}).Count(&subCount)
	if planCount != 0 || skuCount != 0 || renewalCount != 0 {
		t.Fatalf("catalog rows not cleaned: plans=%d skus=%d renewals=%d", planCount, skuCount, renewalCount)
	}
	if orderCount != 1 || subCount != 2 {
		t.Fatalf("historical records must be preserved: orders=%d subs=%d", orderCount, subCount)
	}
}

func TestCatalogDeletionBlocksActiveOrInGraceSubscriptionsAndPendingOrders(t *testing.T) {
	db, svc := catalogDeletionFixture(t)
	now := time.Now().UTC()
	recentEnd := now.Add(-24 * time.Hour)
	pendingOrder := model.Order{ID: 101, UserID: 2, PlanID: 10, PlanSKUID: 20, TradeNo: "DD20260101000002", Status: "pending", PlanName: "Standard", SKUName: "Monthly", BillingUnit: "month", BillingValue: 1, TrafficBytes: 1024, DeviceLimit: 1}
	graceSub := model.Subscription{ID: 202, UserID: 2, PlanID: 10, PlanSKUID: 20, NodeGroupID: 1, Status: "expired", Lifecycle: "renewable", StartAt: recentEnd.Add(-30 * 24 * time.Hour), EndAt: recentEnd, EndedAt: &recentEnd, EndReason: "expired"}
	enabledRenewal := model.SubscriptionAutomaticRenewal{SubscriptionID: 202, UserID: 2, Enabled: true, PlanSKUID: 20, RootOrderID: 101, AgreementDigest: "digest", Revision: 1, State: "armed", NextAttemptAt: now.Add(time.Hour)}
	for _, row := range []any{&pendingOrder, &graceSub, &enabledRenewal} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	err := svc.DeletePlan(t.Context(), 1, 10)
	var blocked *commerce.CatalogDeletionBlocked
	if !errors.As(err, &blocked) || !errors.Is(err, commerce.ErrCatalogEntryInUse) {
		t.Fatalf("expected CatalogDeletionBlocked wrapping ErrCatalogEntryInUse, got: %v", err)
	}
	if len(blocked.Check.Blockers) != 3 {
		t.Fatalf("expected 3 structured blockers (pending_orders, active_subscriptions, active_automatic_renewals), got: %+v", blocked.Check.Blockers)
	}
}
