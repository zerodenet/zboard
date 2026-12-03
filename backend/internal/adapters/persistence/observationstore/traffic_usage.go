package observationstore

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The observation worker holds the node row lock, which also serializes a
// reset with applying samples. Replayed and out-of-order samples are fenced
// by the observation cursor before reaching this function.
func addNodeTrafficSample(tx *gorm.DB, node model.Node, position network.EventPosition, stats network.NodeStats) error {
	digest := sha256.Sum256([]byte(position.CoreInstanceID))
	core := hex.EncodeToString(digest[:])
	var row model.NodeTrafficUsage
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&row, "node_id = ?", node.ID).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if row.AssetTag != node.AssetTag {
		row = model.NodeTrafficUsage{NodeID: node.ID, AssetTag: node.AssetTag}
	}
	if row.CoreHash != core {
		row.CoreHash, row.LastUp, row.LastDown = core, 0, 0
	}
	up, down := max(row.LastUp, stats.BytesUp), max(row.LastDown, stats.BytesDown)
	deltaUp, deltaDown := up-row.LastUp, down-row.LastDown
	// Use the portable signed storage range shared by SQLite and MySQL.
	if deltaUp > math.MaxInt64-row.UsedBytes || deltaDown > math.MaxInt64-row.UsedBytes-deltaUp {
		return errors.New("node traffic usage exceeds counter capacity")
	}
	row.UsedBytes += deltaUp + deltaDown
	row.LastUp, row.LastDown = up, down
	row.SampledAt = position.OccurredAt.UTC().Truncate(time.Millisecond)
	return tx.Save(&row).Error
}
