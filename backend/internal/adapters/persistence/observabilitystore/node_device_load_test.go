package observabilitystore

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/libtnb/sqlite"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestNodeDeviceLoadRefreshConfirmedCapabilityPreventsRedundantSSHProbe(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "device_load.sqlite")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&model.Node{}, &model.NodeDeviceLoadCapability{}, &model.NodeDeviceLoadMinute{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	staleChecked := now.Add(-25 * time.Hour)
	node1 := model.Node{ID: 1, Name: "pushing-node", LifecycleStatus: "active", IsEnabled: true, SSHVerifiedAt: &now, NodeCredentialPrefix: "pref-1", ConnectorLastSeenAt: &now}
	node2 := model.Node{ID: 2, Name: "legacy-node", LifecycleStatus: "active", IsEnabled: true, SSHVerifiedAt: &now, NodeCredentialPrefix: "pref-2", ConnectorLastSeenAt: &now}
	for _, row := range []any{&node1, &node2} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []any{
		&model.NodeDeviceLoadCapability{NodeID: 1, AssetTag: node1.AssetTag, BinarySHA256: "sha-1", Supported: true, CheckedAt: staleChecked},
		&model.NodeDeviceLoadCapability{NodeID: 2, AssetTag: node2.AssetTag, BinarySHA256: "sha-2", Supported: false, CheckedAt: staleChecked},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	store := NodeDeviceLoad{DB: db}

	// Refreshing confirmed capability extends checked_at for supported nodes only.
	if err := store.RefreshConfirmedCapability(t.Context(), 1, node1.AssetTag, now, now.Add(-6*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := store.RefreshConfirmedCapability(t.Context(), 2, node2.AssetTag, now, now.Add(-6*time.Hour)); err != nil {
		t.Fatal(err)
	}

	cap1, err := store.Capability(t.Context(), 1, node1.AssetTag)
	if err != nil || !cap1.CheckedAt.After(now.Add(-time.Minute)) {
		t.Fatalf("supported node checked_at should refresh on push: %+v %v", cap1, err)
	}
	cap2, err := store.Capability(t.Context(), 2, node2.AssetTag)
	if err != nil || cap2.CheckedAt.After(now.Add(-24*time.Hour)) {
		t.Fatalf("unsupported node checked_at must not be falsely promoted: %+v %v", cap2, err)
	}

	// NextProbe must skip node 1 (freshly refreshed by push) and only select node 2.
	next, found, err := store.NextProbe(t.Context(), now.Add(-5*time.Minute), now.Add(-24*time.Hour))
	if err != nil || !found || next.ID != 2 {
		t.Fatalf("expected NextProbe to skip actively pushing node 1 and return node 2, got id=%d found=%t err=%v", next.ID, found, err)
	}
}
