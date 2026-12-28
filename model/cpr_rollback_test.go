package model

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/require"
)

// The hosted workflow copies only this test into the exported v0.3.2 tree.
// Separate processes share each disposable database across all three phases.
func TestChannelCPRRollback(t *testing.T) {
	phase := os.Getenv("CPR_ROLLBACK_PHASE")
	if phase == "" {
		t.Skip("requires the hosted cross-version database fixture")
	}
	require.Contains(t, []string{"seed", "current", "verify"}, phase)
	require.Equal(t, phase == "current", constant.IsAdvancedCustomChannel(65))
	previousDB, sqlitePath := DB, common.SQLitePath
	mainType, logType := common.MainDatabaseType(), common.LogDatabaseType()
	cache, redis := common.MemoryCacheEnabled, common.RedisEnabled
	t.Cleanup(func() {
		DB, common.SQLitePath = previousDB, sqlitePath
		common.SetDatabaseTypes(mainType, logType)
		common.MemoryCacheEnabled, common.RedisEnabled = cache, redis
		initCol()
	})
	common.RedisEnabled = false
	common.SQLitePath = os.Getenv("CPR_ROLLBACK_SQLITE")
	require.NotEmpty(t, common.SQLitePath)
	t.Setenv("LOG_SQL_DSN", "")
	for _, db := range []struct {
		engine common.DatabaseType
		dsn    string
	}{
		{common.DatabaseTypeSQLite, "local"},
		{common.DatabaseTypeMySQL, os.Getenv("CPR_ROLLBACK_MYSQL")},
		{common.DatabaseTypePostgreSQL, os.Getenv("CPR_ROLLBACK_POSTGRES")},
	} {
		t.Run(phase+"/"+string(db.engine), func(t *testing.T) {
			require.NotEmpty(t, db.dsn)
			t.Setenv("SQL_DSN", db.dsn)
			common.MemoryCacheEnabled = false
			require.NoError(t, OpenPrimaryDatabase())
			require.Equal(t, db.engine, common.MainDatabaseType())
			conn, err := DB.DB()
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, conn.Close()) })
			require.NoError(t, DB.AutoMigrate(&Channel{}, &Ability{}))
			checkCPRRollback(t, phase)
		})
	}
}

func checkCPRRollback(t *testing.T, phase string) {
	t.Helper()
	const group = "rollback"
	const settings = `{"cpr":{"mode":"direct","profile":"fixture"}}`
	cfg := &dto.AdvancedCustomConfig{CPRZstd: true, Routes: []dto.AdvancedCustomRoute{{
		IncomingPath: "/v1/responses", UpstreamPath: "https://origin.test/v1/responses",
		CPRTransport: true, PassThroughBodyEnabled: true,
	}}}
	if phase == "seed" {
		ch := Channel{Name: "rollback-58", Type: 58, Group: group, Models: "shared", Key: "synthetic", Status: common.ChannelStatusEnabled}
		ch.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: cfg})
		require.NoError(t, ch.ValidateSettings())
		require.NoError(t, ch.Insert())
	}
	var legacy Channel
	require.NoError(t, DB.First(&legacy, "name = ?", "rollback-58").Error)
	require.Equal(t, 58, legacy.Type)
	require.NoError(t, legacy.ValidateSettings())
	require.Equal(t, cfg, legacy.GetOtherSettings().AdvancedCustom)

	// Give 65 priority over 58 so selection is deterministic. The second
	// model has no alternative once the administrator disables 65.
	checkRoutes := func(sharedID, exclusiveID int) {
		t.Helper()
		for _, cached := range []bool{false, true} {
			common.MemoryCacheEnabled = cached
			InitChannelCache()
			for name, id := range map[string]int{"shared": sharedID, "only-65": exclusiveID} {
				got, err := GetRandomSatisfiedChannel(group, name, 0, nil)
				require.NoError(t, err)
				if id == 0 {
					require.Nil(t, got, "%s cache=%t", name, cached)
					continue
				}
				require.NotNil(t, got, "%s cache=%t", name, cached)
				require.Equal(t, id, got.Id, "%s cache=%t", name, cached)
			}
		}
	}
	if phase == "current" {
		ch := Channel{Name: "rollback-65", Type: 65, Group: group, Models: "shared,only-65", Key: "synthetic",
			Status: common.ChannelStatusEnabled, Priority: common.GetPointer(int64(10)),
			BaseURL: common.GetPointer("https://origin.test"), OtherSettings: settings}
		require.NotNil(t, ch.GetOtherSettings().AdvancedCustom)
		require.NoError(t, ch.Insert())
		checkRoutes(ch.Id, ch.Id)
		require.True(t, UpdateChannelStatus(ch.Id, "", common.ChannelStatusManuallyDisabled, "rollback"))
	}
	if phase == "verify" {
		// Exercise the old writer and re-read the changed route from storage.
		cfg.CPRZstd = false
		legacy.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: cfg})
		require.NoError(t, legacy.ValidateSettings())
		require.NoError(t, legacy.Update())
		var edited Channel
		require.NoError(t, DB.First(&edited, legacy.Id).Error)
		require.Equal(t, cfg, edited.GetOtherSettings().AdvancedCustom)
	}
	checkRoutes(legacy.Id, 0)
	if phase != "seed" {
		var disabled Channel
		require.NoError(t, DB.First(&disabled, "name = ?", "rollback-65").Error)
		require.Equal(t, 65, disabled.Type)
		require.Equal(t, common.ChannelStatusManuallyDisabled, disabled.Status)
		require.Equal(t, settings, disabled.OtherSettings)
		var enabled int64
		require.NoError(t, DB.Model(&Ability{}).Where("channel_id = ? AND enabled = ?", disabled.Id, true).Count(&enabled).Error)
		require.Zero(t, enabled)
	}
}
