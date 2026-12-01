package model

// ProtocolAccountingEndpoint is the immutable billing input for traffic
// delivered before a protocol was deleted. It carries no runtime configuration.
type ProtocolAccountingEndpoint struct {
	ID              uint  `gorm:"primaryKey;autoIncrement:false"`
	Port            int   `gorm:"not null"`
	PublicPort      int   `gorm:"not null"`
	MultiplierMilli int64 `gorm:"not null"`
}
