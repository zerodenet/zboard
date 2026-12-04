package model

import "time"

type NodeDeviceLoadCapability struct {
	NodeID       uint      `gorm:"primaryKey;autoIncrement:false"`
	AssetTag     string    `gorm:"size:64;not null"`
	BinarySHA256 string    `gorm:"column:binary_sha256;size:64;not null"`
	CheckedAt    time.Time `gorm:"not null"`
	Supported    bool      `gorm:"not null"`
}

func (NodeDeviceLoadCapability) TableName() string { return "node_device_load_capabilities" }

type NodeDeviceLoadMinute struct {
	NodeID      uint   `gorm:"primaryKey;autoIncrement:false"`
	AssetTag    string `gorm:"primaryKey;size:64"`
	Minute      int64  `gorm:"primaryKey;autoIncrement:false;index:idx_device_load_expiry"`
	SampledAtMS int64  `gorm:"not null"`
	Payload     []byte `gorm:"not null"`
}

func (NodeDeviceLoadMinute) TableName() string { return "node_device_load_minutes" }
