package publication

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/require"
)

func TestSiteChannelKeepsFiltersWithoutDestinations(t *testing.T) {
	for _, typ := range []int{constant.ChannelTypeAdvancedCustom, constant.ChannelTypeCPR} {
		row := model.Channel{Id: 57, Name: "advanced", Type: typ, Models: "a,b", Group: "VIP0",
			BaseURL: new("https://private-origin.test"), Setting: new(`{"request_types":["sse"],"ua_filter_mode":"allowlist","ua_keywords":["Desktop"],"system_prompt":"private-prompt"}`),
			OtherSettings: `{"advanced_custom":{"advanced_routes":[{"incoming_path":"/v1/chat/completions","upstream_path":"/private-path","models":["a"],"auth":{"type":"header","name":"X-Credential","value":"private-token"}}]}}`}
		if typ == constant.ChannelTypeCPR {
			row.OtherSettings = `{"cpr":{"profile":"private-profile"},"advanced_custom":{"advanced_routes":[{"incoming_path":"/v1/chat/completions","upstream_path":"/private-path","models":["a"]}]}}`
		}
		for _, target := range []string{domain.Retail, domain.Enterprise} {
			site := projectChannel(row, target)
			s := Snapshot{Target: target, Version: 1, ExpiresAt: 1, Channels: []Channel{site}}
			require.NoError(t, s.validate(target))
			raw, err := common.Marshal(site)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "private-")
			local := s.routes()[0]
			require.False(t, local.AllowsRequest(dto.RequestTypeSync, "Desktop"))
			require.False(t, local.AllowsRequest(dto.RequestTypeSSE, "other"))
			require.True(t, local.AllowsRequest(dto.RequestTypeSSE, "Desktop"))
			routes := local.GetOtherSettings().AdvancedCustom
			require.NotNil(t, routes)
			require.True(t, routes.SupportsPathForModel("/v1/chat/completions", "a"))
			require.False(t, routes.SupportsPathForModel("/v1/chat/completions", "b"))
			require.False(t, routes.SupportsPathForModel("/v1/responses", "a"))
			require.Nil(t, routes.Routes[0].Auth)
			require.Empty(t, routes.Routes[0].UpstreamPath)
			s.Channels[0].Execution = &Execution{}
			require.Error(t, s.validate(target))
		}
	}
}

func TestRouteExecutionAndCredentials(t *testing.T) {
	row := model.Channel{Id: 187, Name: "plugin", Type: constant.ChannelTypeTaskPlugin, Models: "chat", Group: "VIP0", Key: "never-publish",
		BaseURL: new("https://test.example"), Setting: new(`{"task_plugin_key":"task","proxy":"http://private.test:1234","system_prompt":"secret-prompt"}`),
		OtherSettings:  `{"plugin_config":{"token":"secret-token"},"plugin_routes":{"post /service":false},"allow_speed":true}`,
		HeaderOverride: new(`{"Foo":"secret-header"}`), ParamOverride: new(`{"temperature":0.5}`), ModelMapping: new(`{"chat":"upstream"}`)}
	for _, target := range []string{domain.Enterprise, domain.Retail} {
		c := projectChannel(row, target)
		raw, err := common.Marshal(c)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "secret")
		require.NotContains(t, string(raw), "private.test")
		require.NotContains(t, string(raw), "never-publish")
		site := c.siteChannel()
		require.True(t, site.GetSetting().BindsTaskPlugin("task"))
		require.Equal(t, map[string]bool{"post /service": false}, site.GetOtherSettings().PluginRoutes)
		require.True(t, site.GetOtherSettings().AllowSpeed)
	}
	route := projectChannel(row, domain.Relay)
	data, err := common.Marshal(route)
	require.NoError(t, err)
	require.NotContains(t, string(data), "never-publish")
	sec := credential{Type: row.Type, BaseURL: row.GetBaseURL(), Keys: []string{"first", "skip", "last"}, Disabled: []int{1}, MultiKeyMode: constant.MultiKeyModePolling}
	for _, key := range []string{"first", "last", "first"} {
		ch, err := resolveCredential(route, sec)
		require.NoError(t, err)
		require.Equal(t, row.GetSetting(), ch.GetSetting())
		require.Equal(t, row.GetOtherSettings(), ch.GetOtherSettings())
		require.Equal(t, row.HeaderOverride, ch.HeaderOverride)
		require.Equal(t, row.GetModelMapping(), ch.GetModelMapping())
		actual, _, keyErr := ch.GetNextEnabledKey()
		require.Nil(t, keyErr)
		require.Equal(t, key, actual)
	}
	sec.BaseURL = "https://changed.example"
	_, err = resolveCredential(route, sec)
	require.Error(t, err)
	sec.BaseURL = row.GetBaseURL()
	sec.Type = constant.ChannelTypeOpenAI
	_, err = resolveCredential(route, sec)
	require.Error(t, err)
}

func TestAllChannelDraftProjection(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&PolicyRelease{}, &PolicyDelivery{}, &model.TaskPlugin{}, &model.Channel{}, &model.Ability{}, &model.Option{}, &model.Model{}, &model.Vendor{}, &model.ModelGroup{}, &model.ModelGroupChannel{}, &model.ModelGroupModel{}))
	var rows []model.Channel
	for kind := range constant.ChannelTypeNames {
		if kind == constant.ChannelTypeUnknown || kind == constant.ChannelTypeCPR {
			continue
		}
		ch := model.Channel{Id: kind, Name: "channel", Type: kind, Group: "VIP0", Models: "chat", BaseURL: new("https://api.example"),
			Setting: new(`{"request_types":["sync"]}`), HeaderOverride: new(`{"X-Example":"sensitive-header"}`), Key: "sensitive-key"}
		if kind == constant.ChannelTypeTaskPlugin {
			ch.Setting = new(`{"task_plugin_key":"provider"}`)
		}
		if kind == constant.ChannelTypeAdvancedCustom {
			ch.OtherSettings = `{"advanced_custom":{"advanced_routes":[{"incoming_path":"/v1/chat/completions","upstream_path":"/v1/chat/completions"}]}}`
		}
		rows = append(rows, ch)
	}
	require.NoError(t, db.Create(&rows).Error)
	p, err := Inspect(db, 0)
	require.NoError(t, err)
	raw, err := common.Marshal(p)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "sensitive-")
	snapshots, err := draft(db)
	require.NoError(t, err)
	for _, s := range snapshots {
		require.Len(t, s.Channels, len(rows))
		s.Version, s.ExpiresAt = 1, 1
		require.NoError(t, s.validate(s.Target))
		data, err := common.Marshal(s)
		require.NoError(t, err)
		require.NotContains(t, string(data), "sensitive-key")
		if s.Target == domain.Relay {
			require.Contains(t, string(data), "sensitive-header")
		} else {
			require.NotContains(t, string(data), "sensitive-header")
		}
	}
}
