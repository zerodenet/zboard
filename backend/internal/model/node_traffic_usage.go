package model

import "time"

// NodeTrafficUsage retains Zero's per-runtime high-water marks independently
// from the operator's resettable display counter.
type NodeTrafficUsage struct {
	NodeID    uint      `gorm:"primaryKey;autoIncrement:false"`
	AssetTag  string    `gorm:"size:64;not null"`
	CoreHash  string    `gorm:"size:64;not null"`
	LastUp    uint64    `gorm:"not null"`
	LastDown  uint64    `gorm:"not null"`
	UsedBytes uint64    `gorm:"not null"`
	SampledAt time.Time `gorm:"not null"`
	ResetAt   *time.Time
}

func (NodeTrafficUsage) TableName() string { return "node_traffic_usage" }
