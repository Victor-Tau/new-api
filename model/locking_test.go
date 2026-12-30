package model

import (
	"testing"

	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A competing transaction must hit a row lock, not an unrelated SQL error.
func assertRowLocked(t *testing.T, db *gorm.DB, write func(*gorm.DB) error) {
	t.Helper()
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL lock_timeout = '250ms'").Error; err != nil {
			return err
		}
		return write(tx)
	})
	var lockErr *pgconn.PgError
	if assert.ErrorAs(t, err, &lockErr) {
		assert.Equal(t, "55P03", lockErr.Code)
	}
}

func TestLockForUpdateEmitsRowLock(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&Redemption{}))
	var rows []Redemption
	result := lockForUpdate(db).Where("id = ?", 1).Find(&rows)
	require.NoError(t, result.Error)
	dryRun := lockForUpdate(db.Session(&gorm.Session{DryRun: true})).Where("id = ?", 1).Find(&rows)
	assert.Contains(t, dryRun.Statement.SQL.String(), "FOR UPDATE")

	row := Redemption{Key: "lock-probe", Quota: 10}
	require.NoError(t, db.Create(&row).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var locked Redemption
		if err := lockForUpdate(tx).First(&locked, row.Id).Error; err != nil {
			return err
		}
		assertRowLocked(t, db, func(writer *gorm.DB) error {
			return writer.Model(&row).Update("quota", 20).Error
		})
		assert.Equal(t, 10, locked.Quota)
		return nil
	}))
	require.NoError(t, db.Model(&row).Update("quota", 20).Error)
	require.NoError(t, db.First(&row, row.Id).Error)
	assert.Equal(t, 20, row.Quota)
}
