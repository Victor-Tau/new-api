package model

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAuditLogSortIndexDatabaseMatrix verifies audit ordering after fresh and upgrade migrations.
func TestAuditLogSortIndexDatabaseMatrix(t *testing.T) {
	t.Run(DB.Dialector.Name(), func(t *testing.T) {
		for _, upgrade := range []bool{false, true} {
			t.Run(fmt.Sprintf("upgrade=%v", upgrade), func(t *testing.T) {
				db := testdb.Open(t)
				previousLogDB := LOG_DB
				LOG_DB = db
				t.Cleanup(func() { LOG_DB = previousLogDB })
				require.NoError(t, MigrateAuditLogs())
				if upgrade {
					require.NoError(t, db.Migrator().DropIndex(&AuditLog{}, "idx_audit_time_event"))
				}
				entries := []AuditLog{
					{EventId: "event-older", CreatedAt: 100, UserId: 1, ActorRole: common.RoleCommonUser},
					{EventId: "event-a", CreatedAt: 200, UserId: 1, ActorRole: common.RoleCommonUser},
					{EventId: "event-z", CreatedAt: 200, UserId: 1, ActorRole: common.RoleCommonUser},
				}
				require.NoError(t, db.Create(&entries).Error)
				// Inspect this schema only. Other packages can migrate the
				// same table name concurrently in their own schemas.
				readIndexes := func() map[string]string {
					t.Helper()
					var rows []struct{ Name, Definition string }
					if db.Dialector.Name() == "sqlite" {
						require.NoError(t, db.Raw("SELECT name, sql AS definition FROM sqlite_master WHERE type = 'index' AND tbl_name = 'audit_logs' AND sql IS NOT NULL").Scan(&rows).Error)
					} else {
						require.NoError(t, db.Raw(`
SELECT indexname AS name, indexdef AS definition
FROM pg_catalog.pg_indexes
WHERE schemaname = current_schema() AND tablename = 'audit_logs'
`).Scan(&rows).Error)
					}
					indexes := make(map[string]string, len(rows))
					for _, row := range rows {
						indexes[row.Name] = row.Definition
					}
					return indexes
				}
				originalIndexes := readIndexes()
				for range 2 {
					require.NoError(t, MigrateAuditLogs())
				}
				byName := readIndexes()
				require.Contains(t, byName, "idx_audit_time_event")
				var columns []string
				if db.Dialector.Name() == "sqlite" {
					require.NoError(t, db.Raw("SELECT name FROM pragma_index_info(?) ORDER BY seqno", "idx_audit_time_event").Scan(&columns).Error)
				} else {
					require.NoError(t, db.Raw(`
SELECT attribute.attname
FROM pg_catalog.pg_index AS index_meta
CROSS JOIN LATERAL unnest(index_meta.indkey) WITH ORDINALITY AS index_column(attnum, ordinal_position)
JOIN pg_catalog.pg_attribute AS attribute
  ON attribute.attrelid = index_meta.indrelid AND attribute.attnum = index_column.attnum
WHERE index_meta.indexrelid = to_regclass(?)
ORDER BY index_column.ordinal_position
`, "idx_audit_time_event").Scan(&columns).Error)
				}
				assert.Equal(t, []string{"created_at", "event_id"}, columns)
				for name, definition := range originalIndexes {
					assert.Equal(t, definition, byName[name], name)
				}
				var stored []AuditLog
				require.NoError(t, db.Order("id").Find(&stored).Error)
				assert.Equal(t, entries, stored, "migration must preserve existing audit records")
				logs, total, err := GetAuditLogs(AuditLogFilter{}, 0, 2, common.RoleRootUser)
				require.NoError(t, err)
				assert.EqualValues(t, 3, total)
				require.Len(t, logs, 2)
				assert.Equal(t, []string{"event-z", "event-a"}, []string{logs[0].EventId, logs[1].EventId})
				logs, total, err = GetAuditLogs(AuditLogFilter{}, 2, 2, common.RoleRootUser)
				require.NoError(t, err)
				assert.EqualValues(t, 3, total)
				require.Len(t, logs, 1)
				assert.Equal(t, "event-older", logs[0].EventId)
				assert.Error(t, db.Create(&AuditLog{EventId: "event-a"}).Error, "event IDs must remain unique")
			})
		}
	})
}
