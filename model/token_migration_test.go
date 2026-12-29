package model

import (
	"testing"

	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func requireTokenConstraintExists(t *testing.T, db *gorm.DB, constraintName string) {
	t.Helper()
	var count int64
	require.NoError(t, db.Raw(`
SELECT count(*)
FROM pg_catalog.pg_constraint
WHERE conrelid = to_regclass(?)
  AND conname = ?`, "tokens", constraintName).Scan(&count).Error)
	require.EqualValues(t, 1, count)
}

func requireTokenIndexExists(t *testing.T, db *gorm.DB, indexName string) {
	t.Helper()
	var count int64
	require.NoError(t, db.Raw(`
SELECT count(*)
FROM pg_catalog.pg_index AS index_meta
JOIN pg_catalog.pg_class AS index_class
  ON index_class.oid = index_meta.indexrelid
WHERE index_meta.indrelid = to_regclass(?)
  AND index_class.relname = ?`, "tokens", indexName).Scan(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestMigrateTokenKeyUniquenessPostgreSQL(t *testing.T) {
	if DB.Dialector.Name() == "sqlite" {
		t.Run("sqlite", testSQLiteTokenKeyUniqueness)
		return
	}
	tests := []struct {
		name                 string
		prepareOld           func(*testing.T, *gorm.DB)
		expectedError        string
		preservedConstraints []string
		preservedIndexes     []string
	}{
		{name: "fresh"},
		{
			name: "legacy_idx_constraint",
			prepareOld: func(t *testing.T, tx *gorm.DB) {
				t.Helper()
				require.NoError(t, tx.Migrator().DropIndex(&Token{}, tokenKeyIndex))
				require.NoError(t, tx.Exec(
					"ALTER TABLE ? ADD CONSTRAINT ? UNIQUE (?)",
					clause.Table{Name: "tokens"},
					clause.Column{Name: tokenKeyIndex},
					clause.Column{Name: "key"},
				).Error)
			},
		},
		{
			name: "gorm_generated_constraint",
			prepareOld: func(t *testing.T, tx *gorm.DB) {
				t.Helper()
				require.NoError(t, tx.Exec(
					"ALTER TABLE ? ADD CONSTRAINT ? UNIQUE (?)",
					clause.Table{Name: "tokens"},
					clause.Column{Name: gormTokenKeyConstraint},
					clause.Column{Name: "key"},
				).Error)
			},
		},
		{
			name: "postgres_default_constraint_without_target_index",
			prepareOld: func(t *testing.T, tx *gorm.DB) {
				t.Helper()
				require.NoError(t, tx.Migrator().DropIndex(&Token{}, tokenKeyIndex))
				require.NoError(t, tx.Exec(
					"ALTER TABLE ? ADD CONSTRAINT ? UNIQUE (?)",
					clause.Table{Name: "tokens"},
					clause.Column{Name: postgresTokenKeyConstraint},
					clause.Column{Name: "key"},
				).Error)
			},
		},
		{
			name: "non_conflicting_uniqueness_is_preserved",
			prepareOld: func(t *testing.T, tx *gorm.DB) {
				t.Helper()
				require.NoError(t, tx.Exec(
					"ALTER TABLE ? ADD CONSTRAINT ? UNIQUE (?)",
					clause.Table{Name: "tokens"},
					clause.Column{Name: postgresTokenKeyConstraint},
					clause.Column{Name: "key"},
				).Error)
				require.NoError(t, tx.Exec(
					"ALTER TABLE ? ADD CONSTRAINT ? UNIQUE (?, ?)",
					clause.Table{Name: "tokens"},
					clause.Column{Name: "keep_tokens_key_user_id"},
					clause.Column{Name: "key"},
					clause.Column{Name: "user_id"},
				).Error)
				require.NoError(t, tx.Exec(
					"CREATE UNIQUE INDEX ? ON ? (?) WHERE user_id > 0",
					clause.Column{Name: "keep_tokens_partial_key"},
					clause.Table{Name: "tokens"},
					clause.Column{Name: "key"},
				).Error)
			},
			preservedConstraints: []string{"keep_tokens_key_user_id"},
			preservedIndexes:     []string{"keep_tokens_partial_key"},
		},
		{
			name: "arbitrary_constraint_is_rejected",
			prepareOld: func(t *testing.T, tx *gorm.DB) {
				t.Helper()
				require.NoError(t, tx.Exec(
					"ALTER TABLE ? ADD CONSTRAINT ? UNIQUE (?)",
					clause.Table{Name: "tokens"},
					clause.Column{Name: "keep_tokens_key_unique"},
					clause.Column{Name: "key"},
				).Error)
			},
			expectedError:        "unsupported unique constraint",
			preservedConstraints: []string{"keep_tokens_key_unique"},
		},
		{
			name: "deferrable_constraint_is_rejected",
			prepareOld: func(t *testing.T, tx *gorm.DB) {
				t.Helper()
				require.NoError(t, tx.Migrator().DropIndex(&Token{}, tokenKeyIndex))
				require.NoError(t, tx.Exec(
					"ALTER TABLE ? ADD CONSTRAINT ? UNIQUE (?) DEFERRABLE INITIALLY DEFERRED",
					clause.Table{Name: "tokens"},
					clause.Column{Name: postgresTokenKeyConstraint},
					clause.Column{Name: "key"},
				).Error)
			},
			expectedError:        "unsupported definition",
			preservedConstraints: []string{postgresTokenKeyConstraint},
		},
		{
			name: "invalid_target_index_is_rejected",
			prepareOld: func(t *testing.T, tx *gorm.DB) {
				t.Helper()
				require.NoError(t, tx.Migrator().DropIndex(&Token{}, tokenKeyIndex))
				require.NoError(t, tx.Exec(
					"CREATE INDEX ? ON ? (?)",
					clause.Column{Name: tokenKeyIndex},
					clause.Table{Name: "tokens"},
					clause.Column{Name: "key"},
				).Error)
				require.NoError(t, tx.Exec(
					"ALTER TABLE ? ADD CONSTRAINT ? UNIQUE (?)",
					clause.Table{Name: "tokens"},
					clause.Column{Name: postgresTokenKeyConstraint},
					clause.Column{Name: "key"},
				).Error)
			},
			expectedError:        "unexpected definition",
			preservedConstraints: []string{postgresTokenKeyConstraint},
			preservedIndexes:     []string{tokenKeyIndex},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			tx := testdb.Open(t)
			require.NoError(t, migrateTokenKeyUniqueness(tx))
			require.NoError(t, tx.AutoMigrate(&Token{}))
			original := Token{UserId: 1, Key: "preserved-key", Name: "preserve me"}
			require.NoError(t, tx.Create(&original).Error)
			if test.prepareOld != nil {
				test.prepareOld(t, tx)
			}

			if test.expectedError != "" {
				err := migrateTokenKeyUniqueness(tx)
				require.Error(t, err)
				assert.Contains(t, err.Error(), test.expectedError)
				for _, constraintName := range test.preservedConstraints {
					requireTokenConstraintExists(t, tx, constraintName)
				}
				for _, indexName := range test.preservedIndexes {
					requireTokenIndexExists(t, tx, indexName)
				}
				return
			}

			for range 2 {
				require.NoError(t, migrateTokenKeyUniqueness(tx))
				require.NoError(t, tx.AutoMigrate(&Token{}))
			}

			var preserved Token
			require.NoError(t, tx.First(&preserved, original.Id).Error)
			assert.Equal(t, original.Key, preserved.Key)
			assert.Equal(t, original.Name, preserved.Name)

			constraints, err := inspectTokenKeyUniqueConstraints(tx, "tokens")
			require.NoError(t, err)
			assert.Empty(t, constraints)
			targetIndex, err := inspectTokenKeyIndex(tx, "tokens")
			require.NoError(t, err)
			assert.True(t, targetIndex.standaloneValid)
			for _, constraintName := range test.preservedConstraints {
				requireTokenConstraintExists(t, tx, constraintName)
			}
			for _, indexName := range test.preservedIndexes {
				requireTokenIndexExists(t, tx, indexName)
			}

			duplicateError := tx.Transaction(func(duplicateTx *gorm.DB) error {
				return duplicateTx.Create(&Token{UserId: 2, Key: original.Key}).Error
			})
			require.Error(t, duplicateError)

			var totalRows int64
			require.NoError(t, tx.Model(&Token{}).Count(&totalRows).Error)
			assert.EqualValues(t, 1, totalRows)
		})
	}
}

func testSQLiteTokenKeyUniqueness(t *testing.T) {
	for _, tc := range []struct {
		name        string
		replacement string
		invalid     bool
	}{
		{"fresh", "", false},
		{"missing", "DROP INDEX idx_tokens_key", false},
		{"nonunique", `CREATE INDEX idx_tokens_key ON tokens("key")`, true},
		{"wrong_column", "CREATE UNIQUE INDEX idx_tokens_key ON tokens(name)", true},
		{"partial", `CREATE UNIQUE INDEX idx_tokens_key ON tokens("key") WHERE user_id > 0`, true},
		{"expression", `CREATE UNIQUE INDEX idx_tokens_key ON tokens(lower("key"))`, true},
		{"composite", `CREATE UNIQUE INDEX idx_tokens_key ON tokens("key", user_id)`, true},
		{"case_insensitive", `CREATE UNIQUE INDEX idx_tokens_key ON tokens("key" COLLATE NOCASE)`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testdb.Open(t)
			require.NoError(t, migrateTokenKeyUniqueness(db))
			require.NoError(t, db.AutoMigrate(&Token{}))
			key := Token{UserId: 1, Key: "CaseSensitive", Name: "fixture"}
			require.NoError(t, db.Create(&key).Error)
			if tc.invalid {
				require.NoError(t, db.Migrator().DropIndex(&Token{}, tokenKeyIndex))
			}
			if tc.replacement != "" {
				require.NoError(t, db.Exec(tc.replacement).Error)
			}
			require.NoError(t, db.Exec(`CREATE UNIQUE INDEX keep_token_owner ON tokens("key",user_id)`).Error)
			require.NoError(t, db.Exec(`CREATE UNIQUE INDEX keep_inactive ON tokens("key") WHERE user_id < 0`).Error)
			if tc.invalid {
				require.ErrorContains(t, migrateTokenKeyUniqueness(db), "unexpected definition")
				var sql string
				require.NoError(t, db.Raw("SELECT sql FROM sqlite_master WHERE name = ?", tokenKeyIndex).Row().Scan(&sql))
				assert.Equal(t, tc.replacement, sql)
			} else {
				for range 2 {
					require.NoError(t, migrateTokenKeyUniqueness(db))
					require.NoError(t, db.AutoMigrate(&Token{}))
				}
				var unique bool
				require.NoError(t, db.Raw(`SELECT "unique" AND NOT partial FROM pragma_index_list('tokens') WHERE name=?`, tokenKeyIndex).Row().Scan(&unique))
				assert.True(t, unique)
				require.Error(t, db.Create(&Token{UserId: 2, Key: key.Key}).Error)
				require.NoError(t, db.Create(&Token{UserId: 2, Key: "casesensitive"}).Error)
			}
			var original Token
			require.NoError(t, db.First(&original, key.Id).Error)
			assert.Equal(t, key.Name, original.Name)
			assert.Equal(t, key.Key, original.Key)
			for _, name := range []string{"keep_token_owner", "keep_inactive"} {
				assert.True(t, db.Migrator().HasIndex(&Token{}, name), name)
			}
		})
	}

	t.Run("duplicate_import", func(t *testing.T) {
		db := testdb.Open(t)
		require.NoError(t, db.AutoMigrate(&Token{}))
		require.NoError(t, db.Migrator().DropIndex(&Token{}, tokenKeyIndex))
		for _, uid := range []int{1, 2} {
			require.NoError(t, db.Create(&Token{UserId: uid, Key: "duplicate"}).Error)
		}
		require.Error(t, migrateTokenKeyUniqueness(db))
		assert.False(t, db.Migrator().HasIndex(&Token{}, tokenKeyIndex))
		var n int64
		require.NoError(t, db.Model(&Token{}).Count(&n).Error)
		assert.EqualValues(t, 2, n)
	})
}
