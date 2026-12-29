package model

import "github.com/QuantumNous/new-api/common"

// GetDBTimestamp returns a UNIX timestamp from database time.
// Falls back to application time on error.
func GetDBTimestamp() int64 {
	var ts int64
	query := "SELECT EXTRACT(EPOCH FROM NOW())::bigint"
	switch DB.Dialector.Name() {
	case "sqlite":
		query = "SELECT unixepoch()"
	case "mysql":
		query = "SELECT UNIX_TIMESTAMP()"
	}
	err := DB.Raw(query).Scan(&ts).Error
	if err != nil || ts <= 0 {
		return common.GetTimestamp()
	}
	return ts
}
