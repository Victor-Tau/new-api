package model

import (
	"testing"

	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The SQLite fixture uses BEGIN IMMEDIATE. Keep two connections open while
// setting the per-connection timeout so either can be the competing writer.
// Only use this with a dedicated test database.
func configureSQLiteLockProbe(t *testing.T, db *gorm.DB) {
	t.Helper()
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(2)
	pool.SetMaxIdleConns(2)
	for range 2 {
		conn, err := pool.Conn(t.Context())
		require.NoError(t, err)
		defer conn.Close()
		_, err = conn.ExecContext(t.Context(), "PRAGMA busy_timeout = 0")
		require.NoError(t, err)
	}
}

func assertSQLiteBusy(t *testing.T, err error) {
	t.Helper()
	// The low byte is SQLite's primary result code even with extended codes.
	const sqliteBusy = 5
	var cause interface{ Code() int }
	if assert.ErrorAs(t, err, &cause) {
		assert.Equal(t, sqliteBusy, cause.Code()&0xff)
	}
}

func TestLockForUpdateEmitsRowLock(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&Redemption{}))
	var rows []Redemption
	result := lockForUpdate(db).Where("id = ?", 1).Find(&rows)
	require.NoError(t, result.Error)
	dryRun := lockForUpdate(db.Session(&gorm.Session{DryRun: true})).Where("id = ?", 1).Find(&rows)
	if db.Dialector.Name() != "sqlite" {
		assert.Contains(t, dryRun.Statement.SQL.String(), "FOR UPDATE")
		return
	}

	assert.NotContains(t, dryRun.Statement.SQL.String(), "FOR UPDATE")
	configureSQLiteLockProbe(t, db)
	row := Redemption{Key: "lock-probe", Quota: 10}
	require.NoError(t, db.Create(&row).Error)
	update := func() error { return db.Model(&row).Update("quota", 20).Error }
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var locked Redemption
		if err := lockForUpdate(tx).First(&locked, row.Id).Error; err != nil {
			return err
		}
		assertSQLiteBusy(t, update())
		assert.Equal(t, 10, locked.Quota)
		return nil
	}))
	require.NoError(t, update())
	require.NoError(t, db.First(&row, row.Id).Error)
	assert.Equal(t, 20, row.Quota)
}
