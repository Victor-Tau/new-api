package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type MigrationIdentityFields struct {
	ID        int    `gorm:"primaryKey"`
	Name      string `gorm:"size:64;unique"`
	Reference string `gorm:"size:64;uniqueIndex"`
	Provider  string `gorm:"size:32;uniqueIndex:,composite:provider_subject"`
	Subject   string `gorm:"size:64;uniqueIndex:,composite:provider_subject"`
}

type migrationIdentityV1 struct {
	MigrationIdentityFields
	Digest string `gorm:"type:char(32)"`
}

type migrationIdentityV2 struct {
	MigrationIdentityFields
	Digest string `gorm:"type:char(64)"`
	Note   string `gorm:"size:128"`
}

type migrationConstraintV1 struct {
	ID   int    `gorm:"primaryKey"`
	Name string `gorm:"size:64"`
}

type migrationConstraintV2 struct {
	ID   int    `gorm:"primaryKey"`
	Name string `gorm:"size:64;unique"`
}

type migrationDecimalV1 struct {
	ID    int     `gorm:"primaryKey"`
	Price float64 `gorm:"type:numeric(10,6);precision:10;scale:6;default:0"`
}

type migrationDecimalV2 struct {
	ID    int     `gorm:"primaryKey"`
	Price float64 `gorm:"type:numeric(12,6);precision:12;scale:6;not null;default:0"`
}

type migrationDecimalV3 struct {
	ID    int     `gorm:"primaryKey"`
	Price float64 `gorm:"type:numeric(12,6);precision:12;scale:6;not null;default:1.25"`
}

func TestMigrationSchemaStability(t *testing.T) {
	t.Run(DB.Dialector.Name(), func(t *testing.T) {
		db := openMigrationDatabase(t)
		recorder := &migrationSQLRecorder{}
		db = db.Session(&gorm.Session{Logger: recorder})

		t.Run("identity_and_indexes", func(t *testing.T) {
			const table = "migration_identity_test"
			t.Cleanup(func() { _ = db.Migrator().DropTable(table) })
			require.NoError(t, db.Table(table).AutoMigrate(&migrationIdentityV1{}))
			row := migrationIdentityV1{
				MigrationIdentityFields: MigrationIdentityFields{ID: 1, Name: "root", Reference: "token-reference", Provider: "oidc", Subject: "subject"},
				Digest:                  "old-digest",
			}
			require.NoError(t, db.Table(table).Create(&row).Error)
			recorder.reset()
			require.NoError(t, db.Table(table).AutoMigrate(&migrationIdentityV1{}))
			assert.Empty(t, recorder.schemaMutations())

			require.NoError(t, db.Table(table).AutoMigrate(&migrationIdentityV2{}))
			columns, err := db.Table(table).Migrator().ColumnTypes(&migrationIdentityV2{})
			require.NoError(t, err)
			for _, column := range columns {
				if column.Name() == "digest" {
					length, ok := column.Length()
					require.True(t, ok)
					assert.EqualValues(t, 64, length)
				}
			}
			assert.True(t, db.Table(table).Migrator().HasColumn(&migrationIdentityV2{}, "note"))
			recorder.reset()
			require.NoError(t, db.Table(table).AutoMigrate(&migrationIdentityV2{}))
			assert.Empty(t, recorder.schemaMutations())
			var saved migrationIdentityV2
			require.NoError(t, db.Table(table).First(&saved, 1).Error)
			assert.Equal(t, row.MigrationIdentityFields, saved.MigrationIdentityFields)
			expectedDigest := row.Digest + strings.Repeat(" ", 64-len(row.Digest))
			if db.Dialector.Name() == "sqlite" {
				expectedDigest = row.Digest
			}
			assert.Equal(t, expectedDigest, saved.Digest)
			for _, duplicate := range []migrationIdentityV2{
				{MigrationIdentityFields: MigrationIdentityFields{Name: "root", Reference: "other-1", Provider: "other", Subject: "1"}},
				{MigrationIdentityFields: MigrationIdentityFields{Name: "other-2", Reference: "token-reference", Provider: "other", Subject: "2"}},
				{MigrationIdentityFields: MigrationIdentityFields{Name: "other-3", Reference: "other-3", Provider: "oidc", Subject: "subject"}},
			} {
				assert.Error(t, db.Table(table).Create(&duplicate).Error)
			}
		})

		t.Run("unique_constraint_changes", func(t *testing.T) {
			const table = "migration_constraint_test"
			t.Cleanup(func() { _ = db.Migrator().DropTable(table) })
			require.NoError(t, db.Table(table).AutoMigrate(&migrationConstraintV1{}))
			require.NoError(t, db.Table(table).Create(&migrationConstraintV1{Name: "existing"}).Error)
			require.NoError(t, db.Table(table).AutoMigrate(&migrationConstraintV2{}))
			assert.Error(t, db.Table(table).Create(&migrationConstraintV2{Name: "existing"}).Error)
			recorder.reset()
			require.NoError(t, db.Table(table).AutoMigrate(&migrationConstraintV2{}))
			assert.Empty(t, recorder.schemaMutations())
			require.NoError(t, db.Table(table).AutoMigrate(&migrationConstraintV1{}))
			require.NoError(t, db.Table(table).Create(&migrationConstraintV1{Name: "existing"}).Error)
		})

		t.Run("renamed_unique_constraints", func(t *testing.T) {
			if db.Dialector.Name() == "sqlite" {
				exerciseSQLiteImportedIndexes(t, db, recorder)
				return
			}
			const table = "migration_renamed_unique"
			t.Cleanup(func() { _ = db.Migrator().DropTable(table) })
			tableDB := db.Table(table).Session(&gorm.Session{})
			require.NoError(t, tableDB.AutoMigrate(&migrationConstraintV1{}))
			original := migrationConstraintV1{Name: "existing"}
			require.NoError(t, tableDB.Create(&original).Error)
			for _, name := range []string{"models_model_name_key", `imported "model" name`} {
				require.NoError(t, db.Exec("ALTER TABLE ? ADD CONSTRAINT ? UNIQUE (name)", clause.Table{Name: table}, clause.Column{Name: name}).Error)
			}
			require.NoError(t, db.Exec("ALTER TABLE ? ADD CONSTRAINT keep_composite UNIQUE (id, name)", clause.Table{Name: table}).Error)
			require.NoError(t, db.Exec("CREATE INDEX keep_name_lookup ON ? (name)", clause.Table{Name: table}).Error)
			// A unique field must keep the old names and still reject duplicates.
			require.NoError(t, tableDB.AutoMigrate(&migrationConstraintV2{}))
			require.Error(t, tableDB.Create(&migrationConstraintV2{Name: "existing"}).Error)
			require.NoError(t, db.Exec("CREATE TABLE migration_unique_reference (name varchar(64) REFERENCES migration_renamed_unique(name))").Error)
			t.Cleanup(func() { _ = db.Migrator().DropTable("migration_unique_reference") })
			require.NoError(t, db.Exec("INSERT INTO migration_unique_reference (name) VALUES (?)", "existing").Error)
			require.Error(t, tableDB.AutoMigrate(&migrationConstraintV1{}), "dependent foreign keys must not be cascaded away")
			for _, name := range []string{"models_model_name_key", `imported "model" name`} {
				assert.True(t, tableDB.Migrator().HasConstraint(&migrationConstraintV1{}, name), "all old constraints must survive rollback")
			}
			var references int64
			require.NoError(t, db.Table("migration_unique_reference").Count(&references).Error)
			assert.EqualValues(t, 1, references)
			require.NoError(t, db.Migrator().DropTable("migration_unique_reference"))
			// Removing column uniqueness must resolve both actual constraint names.
			require.NoError(t, tableDB.AutoMigrate(&migrationConstraintV1{}))
			recorder.reset()
			require.NoError(t, tableDB.AutoMigrate(&migrationConstraintV1{}))
			assert.Empty(t, recorder.schemaMutations())
			require.NoError(t, tableDB.Create(&migrationConstraintV1{Name: "existing"}).Error)
			assert.True(t, tableDB.Migrator().HasConstraint(&migrationConstraintV1{}, "keep_composite"))
			assert.True(t, tableDB.Migrator().HasIndex(&migrationConstraintV1{}, "keep_name_lookup"))
			var rows []migrationConstraintV1
			require.NoError(t, tableDB.Order("id").Find(&rows).Error)
			require.Len(t, rows, 2)
			assert.Equal(t, original, rows[0])
		})

		t.Run("decimal_default_and_real_changes", func(t *testing.T) {
			const table = "migration_decimal_test"
			t.Cleanup(func() { _ = db.Migrator().DropTable(table) })
			targets := []any{&migrationDecimalV1{}, &migrationDecimalV2{}, &migrationDecimalV3{}}
			if db.Dialector.Name() == "sqlite" {
				targets = []any{&sqliteDecimalV1{}, &sqliteDecimalV2{}, &sqliteDecimalV3{}}
			}
			require.NoError(t, db.Table(table).AutoMigrate(targets[0]))
			require.NoError(t, db.Table(table).Create(&migrationDecimalV1{ID: 1, Price: 12.345678}).Error)
			for _, target := range targets {
				require.NoError(t, db.Table(table).AutoMigrate(target))
				recorder.reset()
				require.NoError(t, db.Table(table).AutoMigrate(target))
				assert.Empty(t, recorder.schemaMutations())
			}
			columns, err := db.Table(table).Migrator().ColumnTypes(targets[2])
			require.NoError(t, err)
			for _, column := range columns {
				if column.Name() == "price" {
					if db.Dialector.Name() == "sqlite" {
						// SQLite reports the declared precision only through table_info.
						var declaration string
						var required bool
						require.NoError(t, db.Raw(`SELECT type, "notnull" FROM pragma_table_info(?) WHERE name='price'`, table).Row().Scan(&declaration, &required))
						assert.Equal(t, "numeric(12,6)", strings.ToLower(declaration))
						assert.True(t, required)
						continue
					}
					precision, scale, ok := column.DecimalSize()
					require.True(t, ok)
					assert.EqualValues(t, 12, precision)
					assert.EqualValues(t, 6, scale)
					nullable, ok := column.Nullable()
					require.True(t, ok)
					assert.False(t, nullable)
				}
			}
			require.NoError(t, db.Table(table).Create(&map[string]any{"id": 2}).Error)
			var prices []float64
			require.NoError(t, db.Table(table).Order("id").Pluck("price", &prices).Error)
			assert.Equal(t, []float64{12.345678, 1.25}, prices)
		})
	})
}

// SQLite exports a named UNIQUE index separately from the underlying table.
// Exercise dependency rejection and preservation through the production migration.
func exerciseSQLiteImportedIndexes(t *testing.T, db *gorm.DB, recorder *migrationSQLRecorder) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&PrefillGroup{}))
	require.NoError(t, db.Migrator().DropIndex(&PrefillGroup{}, prefillGroupNameIndex))
	first := PrefillGroup{Name: "existing", Type: "model"}
	require.NoError(t, db.Create(&first).Error)
	for _, sql := range []string{
		"CREATE UNIQUE INDEX imported_name ON prefill_groups(name)",
		`CREATE UNIQUE INDEX "imported ""second"" name" ON prefill_groups(name)`,
		"CREATE UNIQUE INDEX keep_composite ON prefill_groups(id,name)",
		"CREATE INDEX keep_name_lookup ON prefill_groups(name)",
		"CREATE TABLE migration_unique_reference(name TEXT REFERENCES prefill_groups(name))",
		"INSERT INTO migration_unique_reference(name) VALUES ('existing')",
	} {
		require.NoError(t, db.Exec(sql).Error)
	}
	require.ErrorContains(t, migratePrefillGroupUniqueness(db), "referenced")
	for _, name := range []string{"imported_name", `imported "second" name`} {
		assert.True(t, db.Migrator().HasIndex(&PrefillGroup{}, name))
	}
	var linked int64
	require.NoError(t, db.Table("migration_unique_reference").Count(&linked).Error)
	assert.EqualValues(t, 1, linked)
	require.NoError(t, db.Migrator().DropTable("migration_unique_reference"))
	require.NoError(t, migratePrefillGroupUniqueness(db))
	recorder.reset()
	require.NoError(t, migratePrefillGroupUniqueness(db))
	assert.Empty(t, recorder.schemaMutations())
	for _, name := range []string{"imported_name", `imported "second" name`} {
		assert.False(t, db.Migrator().HasIndex(&PrefillGroup{}, name))
	}
	for _, name := range []string{"keep_composite", "keep_name_lookup", prefillGroupNameIndex} {
		assert.True(t, db.Migrator().HasIndex(&PrefillGroup{}, name))
	}
	var saved PrefillGroup
	require.NoError(t, db.First(&saved, first.Id).Error)
	assert.Equal(t, first, saved)
	require.Error(t, db.Create(&PrefillGroup{Name: first.Name, Type: "tag"}).Error)
	require.NoError(t, db.Delete(&first).Error)
	require.NoError(t, db.Create(&PrefillGroup{Name: first.Name, Type: "tag"}).Error)
}

// glebarez/sqlite reports the first numeric argument via Length rather
// than DecimalSize. Match it explicitly so repeated migrations can detect
// schema changes instead of comparing decimal precision to float64 bits.
type sqliteDecimalV1 struct {
	ID    int     `gorm:"primaryKey"`
	Price float64 `gorm:"type:numeric(10,6);size:10;precision:10;scale:6;default:0"`
}

type sqliteDecimalV2 struct {
	ID    int     `gorm:"primaryKey"`
	Price float64 `gorm:"type:numeric(12,6);size:12;precision:12;scale:6;not null;default:0"`
}

type sqliteDecimalV3 struct {
	ID    int     `gorm:"primaryKey"`
	Price float64 `gorm:"type:numeric(12,6);size:12;precision:12;scale:6;not null;default:1.25"`
}
