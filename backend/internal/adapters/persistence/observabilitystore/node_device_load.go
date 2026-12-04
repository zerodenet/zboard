package observabilitystore

import (
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func SetNodeDeviceLoadCapability(db *gorm.DB, node model.Node, binarySHA string, supported bool, now time.Time) error {
	value := model.NodeDeviceLoadCapability{NodeID: node.ID, AssetTag: node.AssetTag, BinarySHA256: binarySHA, Supported: supported, CheckedAt: now}
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "node_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"asset_tag", "binary_sha256", "supported", "checked_at"}),
	}).Create(&value).Error
}

func RecordNodeDeviceLoad(db *gorm.DB, row model.NodeDeviceLoadMinute) error {
	return db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "node_id"}, {Name: "asset_tag"}, {Name: "minute"}},
		// MySQL evaluates assignments in order. Advance the timestamp last.
		DoUpdates: clause.Set{
			{Column: clause.Column{Name: "payload"}, Value: gorm.Expr("CASE WHEN sampled_at_ms < ? THEN ? ELSE payload END", row.SampledAtMS, row.Payload)},
			{Column: clause.Column{Name: "sampled_at_ms"}, Value: gorm.Expr("CASE WHEN sampled_at_ms < ? THEN ? ELSE sampled_at_ms END", row.SampledAtMS, row.SampledAtMS)},
		},
	}).Create(&row).Error
}

func InvalidateNodeDeviceLoadCapability(db *gorm.DB, id uint) error {
	return db.Delete(&model.NodeDeviceLoadCapability{NodeID: id}).Error
}

func PruneNodeDeviceLoad(db *gorm.DB, cutoff int64) error {
	var rows []model.NodeDeviceLoadMinute
	if err := db.Select("node_id", "asset_tag", "minute").Where("minute < ?", cutoff).Order("minute").Limit(500).Find(&rows).Error; err != nil || len(rows) == 0 {
		return err
	}
	keys := make([][]interface{}, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, []interface{}{row.NodeID, row.AssetTag, row.Minute})
	}
	return db.Where("(node_id, asset_tag, minute) IN ?", keys).Delete(&model.NodeDeviceLoadMinute{}).Error
}
