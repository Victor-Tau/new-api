package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// useModelDatabase isolates model functions that read the package-level DB.
func useModelDatabase(t *testing.T, tables ...any) *gorm.DB {
	t.Helper()
	db := testdb.Open(t)
	if len(tables) != 0 {
		require.NoError(t, db.AutoMigrate(tables...))
	}
	previous := DB
	DB = db
	t.Cleanup(func() { DB = previous })
	return db
}

// Exercise the production PostgreSQL error translator and migration code in an isolated schema.
func openMigrationDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	t.Setenv("MIGRATION_TEST_DSN", testdb.DSN(t))
	db, err := openPostgres("MIGRATION_TEST_DSN")
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	return db
}

func TestPostgresConfiguration(t *testing.T) {
	oldDB, oldLog := DB, LOG_DB
	t.Cleanup(func() { DB, LOG_DB = oldDB, oldLog })
	for _, invalid := range []string{"", "local", "postgres://", "other://user:private@db/name", "postgres://user:private@db:bad/name"} {
		t.Setenv("SQL_DSN", invalid)
		err := OpenPrimaryDatabase()
		require.ErrorContains(t, err, "SQL_DSN")
		require.NotContains(t, err.Error(), "private")
		require.Same(t, oldDB, DB)
	}

	t.Setenv("SQL_DSN", testdb.DSN(t))
	require.NoError(t, OpenPrimaryDatabase())
	primary := DB
	t.Cleanup(func() { require.NoError(t, closeDB(primary)) })
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, InitLogDB())
	require.Same(t, primary, LOG_DB)
	require.True(t, primary.Migrator().HasTable(&AuditLog{}))

	t.Setenv("LOG_SQL_DSN", "other://user:private@db/name")
	err := InitLogDB()
	require.ErrorContains(t, err, "LOG_SQL_DSN")
	require.NotContains(t, err.Error(), "private")
	require.Same(t, primary, LOG_DB)

	logDSN := strings.Replace(testdb.DSN(t), "postgres://", "postgresql://", 1)
	t.Setenv("LOG_SQL_DSN", logDSN)
	require.NoError(t, InitLogDB())
	logs := LOG_DB
	t.Cleanup(func() { require.NoError(t, closeDB(logs)) })
	require.NotSame(t, primary, logs)
	require.True(t, logs.Migrator().HasTable(&AuditLog{}))
	require.True(t, logs.Migrator().HasTable(&Log{}))
	require.False(t, primary.Migrator().HasTable(&Log{}))
}

func TestOptionUniquenessUsesCurrentSchema(t *testing.T) {
	other := testdb.Open(t)
	require.NoError(t, other.AutoMigrate(&Option{}))
	db := testdb.Open(t)
	require.NoError(t, db.Exec(`CREATE TABLE options ("key" text, value text)`).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX partial_key ON options ("key") WHERE value IS NOT NULL`).Error)
	unique, err := optionsKeyIsUnique(db)
	require.NoError(t, err)
	require.False(t, unique)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX all_keys ON options ("key")`).Error)
	unique, err = optionsKeyIsUnique(db)
	require.NoError(t, err)
	require.True(t, unique)
}
