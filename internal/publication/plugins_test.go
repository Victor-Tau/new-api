package publication

import (
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/stretchr/testify/require"
)

func TestPluginPublication(t *testing.T) {
	if domain.Current() == "" {
		domain.Set(domain.Platform)
	}
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&PolicyRelease{}, &PolicyDelivery{}, &model.TaskPlugin{}, &model.Channel{}, &model.Option{}, &model.Model{}, &model.Vendor{}, &model.ModelGroup{}, &model.ModelGroupChannel{}, &model.ModelGroupModel{}))
	source := `export const meta = {apiVersion:1, key:"custom", version:"1.0.0", name:"Custom", author:{name:"Test"}, configSchema:{type:"object", properties:{key:{type:"string",title:"Key",format:"password"}}}};
export function egress(){ return {action:"continue"}; }`
	report := `export const meta = {apiVersion:1, key:"reporter", version:"1.0.0", name:"Reporter", author:{name:"Test"}, configSchema:{type:"object", properties:{key:{type:"string",title:"Key",format:"password"}}}};
export function report(ctx, record){}`
	require.NoError(t, db.Create(&[]model.TaskPlugin{
		{Key: "custom", Version: "1.0.0", APIVersion: 1, Active: true, Enabled: true, Source: model.LongText(source), SourceHash: checksum([]byte(source)), Remark: "not-shipped"},
		{Key: "reporter", Version: "1.0.0", APIVersion: 1, Active: true, Enabled: true, Source: model.LongText(report), SourceHash: checksum([]byte(report))},
		{Key: "custom", Version: "2.0.0", APIVersion: 1, Enabled: true, Source: "not-shipped-draft"},
		{Key: "other", Version: "1.0.0", APIVersion: 1, Active: true, Source: "not-shipped-disabled"},
	}).Error)
	require.NoError(t, db.Create(&[]model.Option{
		{Key: "TaskPluginEnabled", Value: "false"},
		{Key: "TaskPluginDisabledFactoryKeys", Value: `["request-filter"]`},
		{Key: request_plugin_setting.InstancesOption, Value: `[
			{"id":"one","name":"One","plugin":"custom","enabled":true,"groups":["vip"],"config":{"key":"private-request"}},
			{"id":"two","name":"Two","plugin":"reporter","enabled":true,"global":true,"config":{"key":"private-report"}},
			{"id":"three","name":"Three","plugin":"reporter","enabled":false,"config":{"key":"not-shipped-disabled"}},
			{"id":"four","name":"Four","plugin":"request-filter","enabled":true,"config":{"key":"not-shipped-factory"}}
		]`},
	}).Error)
	row := model.Channel{Id: 1, Name: "binding", Key: "private-channel-key", Type: constant.ChannelTypeOpenAI, Group: "vip", Models: "example", Status: common.ChannelStatusEnabled, Setting: new(`{"request_plugins":["one","two"],"proxy":"http://private-proxy"}`)}
	require.NoError(t, db.Create(&row).Error)
	p, err := Inspect(db, 0)
	require.NoError(t, err)
	preview, err := common.Marshal(p)
	require.NoError(t, err)
	require.NotContains(t, string(preview), "private-")
	require.NotContains(t, string(preview), "export function")
	require.Len(t, p.Draft[0].Plugins.Overrides, 2)
	require.Len(t, p.Draft[0].Plugins.Instances, 1)
	require.Len(t, p.Draft[1].Plugins.Instances, 1)
	require.Len(t, p.Draft[2].Plugins.Instances, 1)
	require.Equal(t, []string{"one", "two"}, p.Draft[2].routes()[0].GetSetting().RequestPlugins)
	_, err = Publish(db, 1, "plugins-1", p.Approval)
	require.NoError(t, err)
	var deliveries []PolicyDelivery
	require.NoError(t, db.Order("target").Find(&deliveries).Error)
	require.Len(t, deliveries, 3)
	var worker envelope
	for _, row := range deliveries {
		body := string(row.Body)
		require.NotContains(t, body, "not-shipped")
		require.NotContains(t, body, "private-channel-key")
		if row.Target == domain.Relay {
			require.Contains(t, body, "private-request")
			require.NotContains(t, body, "private-report")
			require.NoError(t, common.Unmarshal(row.Body, &worker))
		} else {
			require.NotContains(t, body, "private-request")
			require.NotContains(t, body, "private-proxy")
			require.Contains(t, body, "private-report")
		}
	}
	previous, err := jsplugin.DefaultRegistry.PreparePolicy(true, nil, nil)
	require.NoError(t, err)
	require.Error(t, previous.Commit(func() error { return errors.New("disk full") }))
	registry := jsplugin.DefaultRegistry
	require.True(t, registry.Enabled())
	old := ValidateRoute
	oldInstances := request_plugin_setting.GetInstances()
	t.Cleanup(func() {
		ValidateRoute = old
		active.Store(nil)
		currentDigest = ""
		p, err := registry.PreparePolicy(true, nil, nil)
		require.NoError(t, err)
		require.NoError(t, p.Commit(func() error { return nil }))
		request_plugin_setting.ApplyPublishedInstances(oldInstances)
	})
	ValidateRoute = func(Channel) error { return nil }
	_, err = installVersion(domain.Relay, worker, true)
	require.NoError(t, err)
	require.False(t, registry.Enabled())
	_, ok := registry.Get("custom")
	require.False(t, ok)
	_, ok = registry.GetIgnoringMasterSwitch("custom")
	require.True(t, ok)
	_, ok = registry.GetIgnoringMasterSwitch("request-filter")
	require.False(t, ok)
	require.Len(t, request_plugin_setting.GetInstances(), 1)
	var next Snapshot
	require.NoError(t, common.Unmarshal(worker.Payload, &next))
	next.Version++
	next.Plugins.Overrides[0].Source += " "
	raw, err := common.Marshal(next)
	require.NoError(t, err)
	_, err = installVersion(domain.Relay, envelope{checksum(raw), raw}, true)
	require.Error(t, err)
	require.False(t, registry.Enabled())
	require.Len(t, request_plugin_setting.GetInstances(), 1)
	reset := Snapshot{Target: domain.Relay, Version: next.Version, ExpiresAt: time.Now().Add(time.Hour).Unix()}
	raw, err = common.Marshal(reset)
	require.NoError(t, err)
	_, err = installVersion(domain.Relay, envelope{checksum(raw), raw}, true)
	require.NoError(t, err)
	require.True(t, registry.Enabled())
	_, ok = registry.GetIgnoringMasterSwitch("custom")
	require.False(t, ok)
	_, ok = registry.GetIgnoringMasterSwitch("request-filter")
	require.True(t, ok)
	require.Empty(t, request_plugin_setting.GetInstances())
}
