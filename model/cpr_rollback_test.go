package model

import (
	"net/url"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/require"
)

// The hosted workflow copies only this test into the exported v0.3.2 tree.
// Separate processes share the disposable PostgreSQL database across all three phases.
func TestChannelCPRRollback(t *testing.T) {
	phase := os.Getenv("CPR_ROLLBACK_PHASE")
	if phase == "" {
		t.Skip("requires the hosted cross-version database fixture")
	}
	require.Contains(t, []string{"seed", "current", "verify"}, phase)
	require.Equal(t, phase == "current", constant.IsAdvancedCustomChannel(65))
	dsn := os.Getenv("CPR_ROLLBACK_POSTGRES")
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") ||
		(u.Hostname() != "127.0.0.1" && u.Hostname() != "::1") ||
		(u.Path != "/cpr_rollback" && u.Path != "/cpr_rollback_test") {
		t.Fatal("CPR_ROLLBACK_POSTGRES must name the disposable loopback rollback database")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) > 0 && (len(q) != 1 || !q.Has("sslmode")) {
		t.Fatal("only sslmode is supported in CPR_ROLLBACK_POSTGRES")
	}
	previousDB, previousLog := DB, LOG_DB
	cache, redis := common.MemoryCacheEnabled, common.RedisEnabled
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLog
		common.MemoryCacheEnabled, common.RedisEnabled = cache, redis
	})
	common.MemoryCacheEnabled, common.RedisEnabled = false, false
	t.Setenv("SQL_DSN", dsn)
	t.Setenv("LOG_SQL_DSN", "")
	t.Run(phase+"/postgres", func(t *testing.T) {
		// Run the full startup path twice against the same persisted schema.
		// The second startup must retain application data and indexes.
		for i := range 2 {
			require.NoError(t, InitDB())
			require.NoError(t, InitLogDB())
			require.Equal(t, "postgres", DB.Dialector.Name())
			require.True(t, DB.Migrator().HasIndex(&Channel{}, "Name"))
			require.True(t, DB.Migrator().HasIndex(&Ability{}, "ChannelId"))
			require.True(t, LOG_DB.Migrator().HasIndex(&AuditLog{}, "idx_audit_time_event"))
			if i == 0 {
				require.NoError(t, CloseDB())
			} else {
				t.Cleanup(func() { require.NoError(t, CloseDB()) })
			}
		}
		checkCPRRollback(t, phase)
	})
}

func checkCPRRollback(t *testing.T, phase string) {
	t.Helper()
	// The same source runs against both versions. Use the shared model
	// fields and column names to verify that a historical log remains intact.
	const oldRequestID = "legacy-request"
	if phase == "seed" {
		require.NoError(t, LOG_DB.Create(&Log{RequestId: oldRequestID, Type: LogTypeConsume, UserId: 1, Quota: 17}).Error)
	}
	var historical Log
	require.NoError(t, LOG_DB.First(&historical, "request_id = ?", oldRequestID).Error)
	require.Equal(t, 17, historical.Quota)
	if phase != "seed" {
		var count int64
		require.NoError(t, LOG_DB.Model(&Log{}).Where("request_id = ? AND inbound_session_id IS NULL", oldRequestID).Count(&count).Error)
		require.EqualValues(t, 1, count)
		for _, table := range []string{"risk_rules", "risk_events", "cpr_gateways"} {
			require.True(t, DB.Migrator().HasTable(table), table)
		}
		require.True(t, DB.Migrator().HasIndex("risk_events", "idx_risk_active"))
	}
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
