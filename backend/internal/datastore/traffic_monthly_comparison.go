package datastore

import (
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/metering"
	"gorm.io/gorm"
)

const trafficMonthlyComparisonVersion = "0098_traffic_monthly_comparison.up.sql"

func reconcileTrafficMonthlyComparison(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var applied int64
		if err := tx.Model(&schemaMigration{}).Where("version = ?", trafficMonthlyComparisonVersion).Count(&applied).Error; err != nil || applied != 0 {
			return err
		}
		now := tx.NowFunc().UTC()
		from := now.Add(-metering.HourlyHistoryHorizon).Truncate(24 * time.Hour)
		to := now.Add(-30 * 24 * time.Hour).Truncate(24 * time.Hour)
		// The former retention worker may already have pruned all or part of
		// this interval. Rebuild it from retained facts at their stored precision.
		if err := tx.Exec("DELETE FROM traffic_usage_hourly WHERE record_at >= ? AND record_at < ?",
			from.Format("2006-01-02 15:04:05"), to.Format("2006-01-02 15:04:05")).Error; err != nil {
			return err
		}
		if err := insertMinuteAwareHourly(tx, from, to); err != nil {
			return err
		}
		return tx.Create(&schemaMigration{Version: trafficMonthlyComparisonVersion, AppliedAt: now}).Error
	})
}
