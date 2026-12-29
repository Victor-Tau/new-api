package model

import (
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestMigratePrefillGroupUniquenessPostgreSQL(t *testing.T) {
	if DB.Dialector.Name() == "sqlite" {
		t.Run("sqlite", testSQLitePrefillUniqueness)
		return
	}
	type indexDefinition struct {
		Name       string `gorm:"column:indexname"`
		Definition string `gorm:"column:indexdef"`
	}

	tests := []struct {
		name                string
		constraints         []string
		indexes             []string
		replacePartialIndex bool
		withoutDeletedAt    bool
		prepareOld          func(*testing.T, *gorm.DB)
		wantError           string
	}{
		{name: "fresh"},
		{
			name:        "legacy_constraint",
			constraints: []string{"idx_prefill_groups_name"},
		},
		{
			name:                "legacy_standalone_index",
			indexes:             []string{"idx_prefill_groups_name"},
			replacePartialIndex: true,
		},
		{
			name:        "renamed_constraints_and_indexes",
			constraints: []string{"idx_prefill_groups_name", "prefill_groups_name_key"},
			indexes:     []string{"idx_37606_uk_prefill_name", `custom "name" index`},
		},
		{
			name:                "imported_index_without_soft_delete_column",
			indexes:             []string{"idx_37606_uk_prefill_name"},
			replacePartialIndex: true,
			withoutDeletedAt:    true,
		},
		{
			name:                "global_index_uses_target_name",
			indexes:             []string{prefillGroupNameIndex},
			replacePartialIndex: true,
		},
		{
			name:                "global_constraint_uses_target_name",
			constraints:         []string{prefillGroupNameIndex},
			replacePartialIndex: true,
		},
		{
			name:        "non_conflicting_indexes_are_preserved",
			constraints: []string{"prefill_groups_name_key"},
			prepareOld: func(t *testing.T, tx *gorm.DB) {
				t.Helper()
				require.NoError(t, tx.Exec(
					"CREATE INDEX ? ON ? (?)",
					clause.Column{Name: "keep_prefill_name"},
					clause.Table{Name: "prefill_groups"},
					clause.Column{Name: "name"},
				).Error)
				require.NoError(t, tx.Exec(
					"CREATE UNIQUE INDEX ? ON ? (?, ?)",
					clause.Column{Name: "keep_prefill_name_deleted_at"},
					clause.Table{Name: "prefill_groups"},
					clause.Column{Name: "name"},
					clause.Column{Name: "deleted_at"},
				).Error)
				require.NoError(t, tx.Exec(
					"CREATE UNIQUE INDEX ? ON ? (lower(?)) WHERE deleted_at IS NULL",
					clause.Column{Name: "keep_prefill_lower_name"},
					clause.Table{Name: "prefill_groups"},
					clause.Column{Name: "name"},
				).Error)
				require.NoError(t, tx.Exec(
					"CREATE UNIQUE INDEX ? ON ? (?) WHERE deleted_at IS NOT NULL",
					clause.Column{Name: "keep_prefill_deleted_name"},
					clause.Table{Name: "prefill_groups"},
					clause.Column{Name: "name"},
				).Error)
			},
		},
		{
			name:                "unexpected_target_definition_rolls_back",
			constraints:         []string{"prefill_groups_name_key"},
			indexes:             []string{"idx_37606_uk_prefill_name"},
			replacePartialIndex: true,
			prepareOld: func(t *testing.T, tx *gorm.DB) {
				t.Helper()
				require.NoError(t, tx.Exec(
					"CREATE INDEX ? ON ? (?)",
					clause.Column{Name: prefillGroupNameIndex},
					clause.Table{Name: "prefill_groups"},
					clause.Column{Name: "type"},
				).Error)
			},
			wantError: "unexpected definition",
		},
		{
			name:                "target_name_on_other_table_rolls_back",
			indexes:             []string{"idx_37606_uk_prefill_name"},
			replacePartialIndex: true,
			withoutDeletedAt:    true,
			prepareOld: func(t *testing.T, tx *gorm.DB) {
				t.Helper()
				require.NoError(t, tx.Exec("CREATE TABLE other_groups (name varchar(64))").Error)
				require.NoError(t, tx.Exec(
					"CREATE INDEX ? ON other_groups (name)",
					clause.Column{Name: prefillGroupNameIndex},
				).Error)
			},
			wantError: "unexpected definition",
		},
		{
			name:                "foreign_key_dependency_rolls_back",
			constraints:         []string{"prefill_groups_name_key"},
			replacePartialIndex: true,
			withoutDeletedAt:    true,
			prepareOld: func(t *testing.T, tx *gorm.DB) {
				t.Helper()
				require.NoError(t, tx.Exec("CREATE TABLE referenced_groups (name varchar(64) REFERENCES prefill_groups(name))").Error)
				require.NoError(t, tx.Exec("INSERT INTO referenced_groups (name) VALUES (?)", "shared-name").Error)
			},
			wantError: "drop conflicting prefill group constraint",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			tx := testdb.Open(t)
			require.NoError(t, migratePrefillGroupUniqueness(tx))
			require.NoError(t, tx.AutoMigrate(&PrefillGroup{}))
			original := PrefillGroup{
				Name:        "shared-name",
				Type:        "model",
				Items:       JSONValue(`["gpt-test"]`),
				Description: "preserve me",
			}
			require.NoError(t, tx.Create(&original).Error)
			if test.replacePartialIndex {
				require.NoError(t, tx.Migrator().DropIndex(&PrefillGroup{}, prefillGroupNameIndex))
			}
			if test.withoutDeletedAt {
				require.NoError(t, tx.Migrator().DropColumn(&PrefillGroup{}, "DeletedAt"))
			}
			for _, constraintName := range test.constraints {
				require.NoError(t, tx.Exec(
					"ALTER TABLE ? ADD CONSTRAINT ? UNIQUE (?)",
					clause.Table{Name: "prefill_groups"},
					clause.Column{Name: constraintName},
					clause.Column{Name: "name"},
				).Error)
			}
			for _, indexName := range test.indexes {
				require.NoError(t, tx.Exec(
					"CREATE UNIQUE INDEX ? ON ? (?)",
					clause.Column{Name: indexName},
					clause.Table{Name: "prefill_groups"},
					clause.Column{Name: "name"},
				).Error)
			}
			if test.prepareOld != nil {
				test.prepareOld(t, tx)
			}
			var oldIndexes []indexDefinition
			require.NoError(t, tx.Raw(`
SELECT indexname, indexdef FROM pg_catalog.pg_indexes
WHERE schemaname = current_schema() AND tablename = 'prefill_groups'
ORDER BY indexname`).Scan(&oldIndexes).Error)
			if test.wantError != "" {
				err := migratePrefillGroupUniqueness(tx)
				require.ErrorContains(t, err, test.wantError)
				for _, constraintName := range test.constraints {
					assert.True(t, tx.Migrator().HasConstraint(&PrefillGroup{}, constraintName))
				}
				var restoredIndexes []indexDefinition
				require.NoError(t, tx.Raw(`
SELECT indexname, indexdef FROM pg_catalog.pg_indexes
WHERE schemaname = current_schema() AND tablename = 'prefill_groups'
ORDER BY indexname`).Scan(&restoredIndexes).Error)
				assert.Equal(t, oldIndexes, restoredIndexes)
				assert.Equal(t, !test.withoutDeletedAt, tx.Migrator().HasColumn(&PrefillGroup{}, "DeletedAt"))
				var preserved PrefillGroup
				require.NoError(t, tx.Unscoped().First(&preserved, original.Id).Error)
				assert.Equal(t, original, preserved)
				return
			}

			recorder := &migrationSQLRecorder{}
			migrationDB := tx.Session(&gorm.Session{Logger: recorder})
			for pass := range 2 {
				recorder.reset()
				require.NoError(t, migratePrefillGroupUniqueness(migrationDB))
				require.NoError(t, migrationDB.AutoMigrate(&PrefillGroup{}))
				if pass == 1 {
					assert.Empty(t, recorder.schemaMutations(), "repeated startup must not change the schema")
				}
			}
			for _, oldIndex := range oldIndexes {
				if oldIndex.Name == prefillGroupNameIndex || slices.Contains(test.constraints, oldIndex.Name) || slices.Contains(test.indexes, oldIndex.Name) {
					continue
				}
				var definition string
				require.NoError(t, tx.Raw(`
SELECT indexdef FROM pg_catalog.pg_indexes
WHERE schemaname = current_schema() AND indexname = ?`, oldIndex.Name).Scan(&definition).Error)
				assert.Equal(t, oldIndex.Definition, definition)
			}

			var preserved PrefillGroup
			require.NoError(t, tx.First(&preserved, original.Id).Error)
			assert.Equal(t, original, preserved)

			var targetIndexDefinition string
			require.NoError(t, tx.Raw(`
SELECT indexdef
FROM pg_catalog.pg_indexes
WHERE schemaname = current_schema()
  AND tablename = 'prefill_groups'
  AND indexname = ?`, prefillGroupNameIndex).Scan(&targetIndexDefinition).Error)
			assert.Contains(t, strings.ToLower(targetIndexDefinition), "unique index")
			assert.Contains(t, strings.ToLower(targetIndexDefinition), "where (deleted_at is null)")

			duplicateError := tx.Transaction(func(duplicateTx *gorm.DB) error {
				return duplicateTx.Create(&PrefillGroup{
					Name:  original.Name,
					Type:  "model",
					Items: JSONValue(`[]`),
				}).Error
			})
			require.Error(t, duplicateError)

			require.NoError(t, tx.Delete(&original).Error)
			require.NoError(t, tx.Create(&PrefillGroup{
				Name:  original.Name,
				Type:  "model",
				Items: JSONValue(`[]`),
			}).Error)

			var totalRows int64
			require.NoError(t, tx.Unscoped().Model(&PrefillGroup{}).Count(&totalRows).Error)
			assert.EqualValues(t, 2, totalRows)
		})
	}
}

func testSQLitePrefillUniqueness(t *testing.T) {
	for _, scenario := range []string{"fresh", "legacy", "target_name", "missing_column", "wrong_definition", "other_table", "referenced"} {
		t.Run(scenario, func(t *testing.T) {
			db := testdb.Open(t)
			require.NoError(t, migratePrefillGroupUniqueness(db))
			require.NoError(t, db.AutoMigrate(&PrefillGroup{}))
			row := PrefillGroup{Name: "shared", Type: "model", Items: JSONValue(`["m"]`), Description: "original"}
			require.NoError(t, db.Create(&row).Error)
			m := db.Migrator()
			if scenario != "fresh" {
				require.NoError(t, m.DropIndex(&PrefillGroup{}, prefillGroupNameIndex))
				require.NoError(t, db.Exec(`CREATE UNIQUE INDEX "old ""custom"" name" ON prefill_groups(name)`).Error)
			}
			missing := scenario == "missing_column" || scenario == "other_table"
			if missing {
				require.NoError(t, m.DropIndex(&PrefillGroup{}, "idx_prefill_groups_deleted_at"))
				require.NoError(t, db.Exec("ALTER TABLE prefill_groups DROP COLUMN deleted_at").Error)
			}
			for _, sql := range []string{
				"CREATE INDEX keep_name_lookup ON prefill_groups(name)",
				"CREATE UNIQUE INDEX keep_name_type ON prefill_groups(name,type)",
				"CREATE UNIQUE INDEX keep_name_expression ON prefill_groups(name,lower(type))",
				"CREATE UNIQUE INDEX keep_lower_name ON prefill_groups(lower(name)) WHERE id < 0",
			} {
				require.NoError(t, db.Exec(sql).Error)
			}
			switch scenario {
			case "target_name":
				require.NoError(t, db.Exec("CREATE UNIQUE INDEX uk_prefill_name ON prefill_groups(name)").Error)
			case "wrong_definition":
				require.NoError(t, db.Exec("CREATE UNIQUE INDEX uk_prefill_name ON prefill_groups(name) WHERE deleted_at IS NOT NULL").Error)
			case "other_table":
				require.NoError(t, db.Exec("CREATE TABLE other_groups (name TEXT)").Error)
				require.NoError(t, db.Exec("CREATE INDEX uk_prefill_name ON other_groups(name)").Error)
			case "referenced":
				require.NoError(t, db.Exec("CREATE TABLE dependencies (name TEXT REFERENCES prefill_groups(name))").Error)
				require.NoError(t, db.Exec("INSERT INTO dependencies (name) VALUES ('shared')").Error)
			}
			indexes := func() []string {
				t.Helper()
				var sql []string
				require.NoError(t, db.Raw(`SELECT sql FROM sqlite_master WHERE type='index'
					AND tbl_name='prefill_groups' AND sql IS NOT NULL ORDER BY name`).Scan(&sql).Error)
				return sql
			}
			before := indexes()
			if scenario == "wrong_definition" || scenario == "other_table" || scenario == "referenced" {
				require.Error(t, migratePrefillGroupUniqueness(db))
				assert.Equal(t, before, indexes())
				assert.Equal(t, !missing, m.HasColumn(&PrefillGroup{}, "DeletedAt"))
				var name string
				require.NoError(t, db.Raw("SELECT name FROM prefill_groups WHERE id=?", row.Id).Row().Scan(&name))
				assert.Equal(t, row.Name, name)
				return
			}
			recorder := &migrationSQLRecorder{}
			migration := db.Session(&gorm.Session{Logger: recorder})
			for i := range 2 {
				recorder.reset()
				require.NoError(t, migratePrefillGroupUniqueness(migration))
				require.NoError(t, migration.AutoMigrate(&PrefillGroup{}))
				if i == 1 {
					assert.Empty(t, recorder.schemaMutations())
				}
			}
			for _, name := range []string{"keep_name_lookup", "keep_name_type", "keep_name_expression", "keep_lower_name"} {
				assert.True(t, m.HasIndex(&PrefillGroup{}, name), name)
			}
			var columns []string
			require.NoError(t, db.Raw("SELECT name FROM pragma_index_info(?) ORDER BY seqno", prefillGroupNameIndex).Scan(&columns).Error)
			assert.Equal(t, []string{"name"}, columns)
			var original PrefillGroup
			require.NoError(t, db.First(&original, row.Id).Error)
			assert.Equal(t, row, original)
			require.Error(t, db.Create(&PrefillGroup{Name: row.Name, Type: "tag", Items: JSONValue(`[]`)}).Error)
			require.NoError(t, db.Delete(&row).Error)
			require.NoError(t, db.Create(&PrefillGroup{Name: row.Name, Type: "tag", Items: JSONValue(`[]`)}).Error)
			var count int64
			require.NoError(t, db.Unscoped().Model(&PrefillGroup{}).Count(&count).Error)
			assert.EqualValues(t, 2, count)
		})
	}
	t.Run("inline_constraint", func(t *testing.T) {
		db := testdb.Open(t)
		require.NoError(t, db.Exec("CREATE TABLE prefill_groups (id INTEGER PRIMARY KEY, name TEXT UNIQUE)").Error)
		require.ErrorContains(t, migratePrefillGroupUniqueness(db), "inline unique constraint")
		assert.False(t, db.Migrator().HasColumn(&PrefillGroup{}, "DeletedAt"))
	})
}
