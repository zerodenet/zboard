package datastore

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

func TestTrafficMonthlyComparisonBackfillsOnlyNewlyRetainedHours(t *testing.T) {
	db, err := OpenWithDriver(DriverSQLite, filepath.Join(t.TempDir(), "monthly.db"))
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	t.Cleanup(func() { _ = pool.Close() })
	now := time.Date(2026, 11, 26, 12, 30, 0, 0, time.UTC)
	db = db.Session(&gorm.Session{NowFunc: func() time.Time { return now }})
	if err := RunMigrations(db); err != nil {
		t.Fatal(err)
	}
	if err := db.Where("version = ?", trafficMonthlyComparisonVersion).Delete(&schemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	old := time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)
	recent := now.Truncate(time.Hour).Add(-time.Hour)
	expired := now.AddDate(0, 0, -70).Truncate(time.Hour)
	for _, record := range []model.TrafficRecord{
		{At: old, UsedBytes: 17, RecordCount: 3, IsAggregate: true, RetentionLevel: 2, ReportID: "day", Nonce: "day"},
		{At: old.Add(time.Hour), UsedBytes: 11, RecordCount: 2, IsAggregate: true, ReportID: "minute", Nonce: "minute"},
		{At: recent, UsedBytes: 8, RecordCount: 1, ReportID: "recent", Nonce: "recent"},
		{At: expired, UsedBytes: 99, RecordCount: 1, ReportID: "expired", Nonce: "expired"},
	} {
		if err := db.Create(&record).Error; err != nil {
			t.Fatal(err)
		}
		if record.ReportID == "minute" {
			at := record.At
			pending := model.MeteringUsageProjectionPending{TrafficRecordID: record.ID, HourlyPending: true, RecordAt: &at, DeltaUsedBytes: 4, DeltaRecordCount: 1}
			if err := db.Create(&pending).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	for at, used := range map[time.Time]int64{old: 999, recent: 8} {
		if err := db.Exec(`INSERT INTO traffic_usage_hourly(record_at,user_id,subscription_id,node_id,protocol_endpoint_id,
			protocol_multiplier_milli,raw_bytes,upload_bytes,download_bytes,used_bytes,record_count)
			VALUES (?,0,0,0,0,0,0,0,0,?,1)`, at.Format("2006-01-02 15:04:05"), used).Error; err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := reconcileTrafficMonthlyComparison(db); err != nil {
			t.Fatal(err)
		}
	}
	var got struct{ Used, Buckets int64 }
	if err := db.Table("traffic_usage_hourly").Select("SUM(used_bytes) AS used, COUNT(*) AS buckets").Scan(&got).Error; err != nil || got.Used != 32 || got.Buckets != 3 {
		t.Fatal("backfill changed the retained sum or projected pending usage twice", got, err)
	}
	var count int64
	if err := db.Model(&model.MeteringUsageProjectionPending{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatal("backfill consumed the worker's pending delta", count, err)
	}
}
