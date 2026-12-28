package model

// CPRGateway holds only a reference to an operator-provisioned SSH alias.
// SSH credentials, destinations and transfer settings never enter the database.
type CPRGateway struct {
	Alias      string `gorm:"primaryKey;size:64" json:"alias"`
	LastAction string `gorm:"size:16" json:"last_action"`
	LastResult string `gorm:"size:32" json:"last_result"`
	LastAt     int64  `json:"last_at"`
	Busy       bool   `gorm:"-" json:"busy"`
}
