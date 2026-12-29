package model

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// SQLite keeps table constraints in autoindexes. Only standalone indexes
// can be replaced without rebuilding the table and losing unrelated objects.
type sqliteIndex struct {
	Name       string
	Origin     string
	Unique     bool
	Partial    bool
	Width      int
	ColumnName string
	Collation  string
	Definition string
}

func sqliteTableIndexes(tx *gorm.DB, table string) ([]sqliteIndex, error) {
	var indexes []sqliteIndex
	// Count expression keys too. A composite index on (name, lower(name))
	// must never be mistaken for a single-column name constraint.
	err := tx.Raw(`
SELECT i.name, i.origin, i."unique" AS "unique", i.partial,
       count(*) AS width, coalesce(min(x.name),'') AS column_name,
       coalesce(min(x.coll),'') AS collation, coalesce(s.sql,'') AS definition
FROM pragma_index_list(?) i
CROSS JOIN pragma_index_xinfo(i.name) x
LEFT JOIN sqlite_master s ON s.type = 'index' AND s.name = i.name
WHERE x."key" = 1
GROUP BY i.name, i.origin, i."unique", i.partial, s.sql
ORDER BY i.name`, table).Scan(&indexes).Error
	return indexes, err
}

func (idx sqliteIndex) uniqueColumn(column string) bool {
	return idx.Unique && idx.Width == 1 && strings.EqualFold(idx.ColumnName, column)
}

func (idx sqliteIndex) activePrefillName() bool {
	if !idx.uniqueColumn("name") || !idx.Partial || !strings.EqualFold(idx.Collation, "binary") {
		return false
	}
	sql := strings.Join(strings.Fields(strings.ToLower(idx.Definition)), " ")
	_, predicate, found := strings.Cut(sql, " where ")
	if !found {
		return false
	}
	predicate = strings.TrimSpace(predicate)
	if strings.HasPrefix(predicate, "(") && strings.HasSuffix(predicate, ")") {
		predicate = strings.TrimSpace(predicate[1 : len(predicate)-1])
	}
	return predicate == "deleted_at is null" || predicate == `"deleted_at" is null` || predicate == "`deleted_at` is null"
}

func migrateSQLiteTokenKey(db *gorm.DB, table string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		m := tx.Migrator()
		if !m.HasTable(&Token{}) {
			return nil
		}
		indexes, err := sqliteTableIndexes(tx, table)
		if err != nil {
			return err
		}
		for _, index := range indexes {
			if !strings.EqualFold(index.Name, tokenKeyIndex) {
				continue
			}
			if !index.uniqueColumn("key") || index.Partial || !strings.EqualFold(index.Collation, "binary") {
				return fmt.Errorf("token key index %q has an unexpected definition", index.Name)
			}
			return nil
		}
		return m.CreateIndex(&Token{}, tokenKeyIndex)
	})
}

func migrateSQLitePrefillName(db *gorm.DB, table string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		m := tx.Migrator()
		if !m.HasTable(&PrefillGroup{}) {
			return nil
		}
		indexes, err := sqliteTableIndexes(tx, table)
		if err != nil {
			return err
		}
		haveTarget := false
		var obsolete []string
		for _, index := range indexes {
			if index.uniqueColumn("name") && !index.Partial {
				if index.Origin != "c" {
					return fmt.Errorf("prefill group name has an inline unique constraint")
				}
				obsolete = append(obsolete, index.Name)
			} else if strings.EqualFold(index.Name, prefillGroupNameIndex) {
				if !index.activePrefillName() {
					return fmt.Errorf("prefill group index %q has an unexpected definition", index.Name)
				}
				haveTarget = true
			}
		}
		if len(obsolete) > 0 {
			var referenced bool
			if err := tx.Raw(`SELECT EXISTS (
SELECT 1 FROM sqlite_master t CROSS JOIN pragma_foreign_key_list(t.name) fk
WHERE t.type = 'table' AND lower(fk."table") = lower(?) AND lower(fk."to") = 'name'
)`, table).Scan(&referenced).Error; err != nil {
				return err
			}
			if referenced {
				return fmt.Errorf("cannot drop referenced prefill group name index")
			}
		}
		if !m.HasColumn(&PrefillGroup{}, "DeletedAt") {
			if err := m.AddColumn(&PrefillGroup{}, "DeletedAt"); err != nil {
				return err
			}
		}
		for _, name := range obsolete {
			// Quote the entire catalog name, including any dots or double quotes.
			if err := tx.Exec(`DROP INDEX "` + strings.ReplaceAll(name, `"`, `""`) + `"`).Error; err != nil {
				return err
			}
		}
		if !haveTarget {
			return m.CreateIndex(&PrefillGroup{}, prefillGroupNameIndex)
		}
		return nil
	})
}
