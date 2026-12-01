package model

import "time"

type PortForward struct {
	ID            uint      `json:"id" gorm:"primaryKey"`
	NodeID        uint      `json:"node_id" gorm:"not null;uniqueIndex:idx_port_forward_listener"`
	ListenAddress string    `json:"listen_address" gorm:"size:64;not null"`
	Port          int       `json:"port" gorm:"not null;uniqueIndex:idx_port_forward_listener"`
	TargetAddress string    `json:"target_address" gorm:"size:253;not null"`
	TargetPort    int       `json:"target_port" gorm:"not null"`
	Enabled       bool      `json:"enabled" gorm:"not null"`
	CreatedAt     time.Time `json:"created_at"`
}

type PortForwardFlowCursor struct {
	ID        string `gorm:"size:64;primaryKey"`
	BytesUp   int64  `gorm:"not null"`
	BytesDown int64  `gorm:"not null"`
}

type PortForwardHour struct {
	PortForwardID uint  `gorm:"primaryKey;autoIncrement:false"`
	Hour          int64 `gorm:"primaryKey;autoIncrement:false;index:idx_port_forward_hour"`
	BytesUp       int64 `gorm:"not null"`
	BytesDown     int64 `gorm:"not null"`
}
