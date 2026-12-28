package model

import (
	"testing"

	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestLockForUpdateEmitsRowLock(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&Redemption{}))
	var rows []Redemption
	result := lockForUpdate(db).Where("id = ?", 1).Find(&rows)
	require.NoError(t, result.Error)
	dryRun := lockForUpdate(db.Session(&gorm.Session{DryRun: true})).Where("id = ?", 1).Find(&rows)
	assert.Contains(t, dryRun.Statement.SQL.String(), "FOR UPDATE")
}
