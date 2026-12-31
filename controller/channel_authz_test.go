package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelHasSensitiveChanges(t *testing.T) {
	baseURL := "https://api.example.com"
	headerOverride := `{"Authorization":"Bearer {api_key}"}`
	origin := &model.Channel{
		Type:           1,
		Key:            "old-key",
		BaseURL:        &baseURL,
		HeaderOverride: &headerOverride,
		Models:         "gpt-4o",
		Group:          "default",
	}

	t.Run("non-sensitive routing fields", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		updated.Models = "gpt-4o,gpt-4o-mini"
		updated.Group = "vip"

		assert.False(t, channelHasSensitiveChanges(&updated, origin, map[string]any{
			"models": updated.Models,
			"group":  updated.Group,
		}))
	})

	t.Run("key change", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		updated.Key = "new-key"

		assert.True(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"key": updated.Key}))
	})

	t.Run("base url change", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		newBaseURL := "https://leak.example.com"
		updated.BaseURL = &newBaseURL

		assert.True(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"base_url": newBaseURL}))
	})

	t.Run("header override change", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		newHeaderOverride := `{"X-Key":"{api_key}"}`
		updated.HeaderOverride = &newHeaderOverride

		assert.True(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"header_override": newHeaderOverride}))
	})

	t.Run("omitted sensitive fields do not use zero values", func(t *testing.T) {
		updated := PatchChannel{}
		updated.Id = origin.Id
		updated.Priority = origin.Priority

		assert.False(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"priority": 10}))
	})

	t.Run("unknown field fails closed", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}

		assert.True(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"future_secret_field": "x"}))
	})

	t.Run("status is operational", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		updated.Status = common.ChannelStatusManuallyDisabled

		assert.False(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"status": updated.Status}))
	})

	t.Run("read-only fields are ignored by sensitivity check", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		updated.Balance = 99
		updated.UsedQuota = 100
		updated.ResponseTime = 200

		assert.False(t, channelHasSensitiveChanges(&updated, origin, map[string]any{
			"balance":       updated.Balance,
			"used_quota":    updated.UsedQuota,
			"response_time": updated.ResponseTime,
		}))
	})
}

func TestClearChannelReadOnlyFields(t *testing.T) {
	channel := PatchChannel{Channel: model.Channel{
		CreatedTime:        11,
		TestTime:           22,
		ResponseTime:       33,
		Balance:            44.5,
		BalanceUpdatedTime: 55,
		UsedQuota:          66,
		Models:             "gpt-4o",
		Group:              "default",
	}}

	clearChannelReadOnlyFields(&channel, map[string]any{
		"created_time":         channel.CreatedTime,
		"test_time":            channel.TestTime,
		"response_time":        channel.ResponseTime,
		"balance":              channel.Balance,
		"balance_updated_time": channel.BalanceUpdatedTime,
		"used_quota":           channel.UsedQuota,
		"models":               channel.Models,
		"group":                channel.Group,
	})

	assert.Zero(t, channel.CreatedTime)
	assert.Zero(t, channel.TestTime)
	assert.Zero(t, channel.ResponseTime)
	assert.Zero(t, channel.Balance)
	assert.Zero(t, channel.BalanceUpdatedTime)
	assert.Zero(t, channel.UsedQuota)
	assert.Equal(t, "gpt-4o", channel.Models)
	assert.Equal(t, "default", channel.Group)
}

func TestUpdateChannelRejectsStatusField(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(
		http.MethodPut,
		"/api/channel/",
		bytes.NewBufferString(`{"id":1,"status":2}`),
	)
	ctx.Request.Header.Set("Content-Type", "application/json")

	UpdateChannel(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.False(t, response.Success)
}

func TestChannelStatusValidation(t *testing.T) {
	assert.True(t, isManageableChannelStatus(common.ChannelStatusEnabled))
	assert.True(t, isManageableChannelStatus(common.ChannelStatusManuallyDisabled))
	assert.False(t, isManageableChannelStatus(common.ChannelStatusAutoDisabled))
	assert.False(t, isManageableChannelStatus(0))
}

// TestChannelFieldsAreClassified guards the fail-closed sensitivity check: every
// JSON field of PatchChannel (including the embedded model.Channel) must be listed
// in channelSensitiveFields, channelNonSensitiveFields, or
// channelOperationalFields. A newly added field that is left unclassified will
// fail this test, forcing a conscious permission decision instead of silently
// defaulting either way.
func TestChannelFieldsAreClassified(t *testing.T) {
	classified := func(name string) bool {
		if _, ok := channelSensitiveFields[name]; ok {
			return true
		}
		if _, ok := channelNonSensitiveFields[name]; ok {
			return true
		}
		if _, ok := channelOperationalFields[name]; ok {
			return true
		}
		_, ok := channelReadOnlyFields[name]
		return ok
	}

	var collect func(rt reflect.Type) []string
	collect = func(rt reflect.Type) []string {
		var names []string
		for i := 0; i < rt.NumField(); i++ {
			field := rt.Field(i)
			if field.Anonymous && field.Type.Kind() == reflect.Struct {
				names = append(names, collect(field.Type)...)
				continue
			}
			name := strings.Split(field.Tag.Get("json"), ",")[0]
			if name == "" || name == "-" {
				continue
			}
			names = append(names, name)
		}
		return names
	}

	for _, name := range collect(reflect.TypeFor[PatchChannel]()) {
		assert.Truef(t, classified(name),
			"channel field %q is not classified; add it to channelSensitiveFields, channelNonSensitiveFields, channelOperationalFields, or channelReadOnlyFields in channel_authz.go", name)
	}
}

func TestChannelRequestFilterManagement(t *testing.T) {
	setupChannelManagementTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.CasbinRule{}, &model.AuthzRole{}))
	require.NoError(t, authz.Init(model.DB))
	require.True(t, authz.Can(2, common.RoleAdminUser, authz.ChannelWrite))
	require.False(t, authz.Can(2, common.RoleAdminUser, authz.ChannelSensitiveWrite))
	create := func(setting string) *httptest.ResponseRecorder {
		t.Helper()
		data, err := common.Marshal(AddChannelRequest{Mode: "single", Channel: &model.Channel{
			Type: 1, Name: "filtered", Key: "synthetic", Models: "sample", Group: "default", Setting: &setting,
		}})
		require.NoError(t, err)
		return postAddChannel(t, 1, common.RoleRootUser, string(data))
	}
	const initial = `{"request_types":["sse"],"ua_filter_mode":"allowlist","ua_keywords":["client/"]}`
	const edited = `{"request_types":["sync","websocket"],"ua_filter_mode":"denylist","ua_keywords":["bot"],"pass_through_body_enabled":true}`
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	created := create(initial)
	require.NoError(t, common.Unmarshal(created.Body.Bytes(), &response))
	require.True(t, response.Success, created.Body.String())
	id := response.Data.ID
	require.Positive(t, id)
	channel, err := model.GetChannelById(id, true)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, channel.Delete()); model.InitChannelCache() })
	require.True(t, channel.AllowsRequest("sse", "MyClient/2"))
	require.False(t, channel.AllowsRequest("sync", "MyClient/2"))
	require.False(t, channel.AllowsRequest("sse", ""))

	update := func(setting string) *httptest.ResponseRecorder {
		t.Helper()
		data, err := common.Marshal(gin.H{"id": id, "setting": setting})
		require.NoError(t, err)
		return putUpdateChannel(t, 1, common.RoleRootUser, string(data))
	}
	for _, invalid := range []struct{ setting, message string }{
		{`{"request_types":["sync","sync"]}`, "Invalid channel request types"},
		{`{"request_types":["other"]}`, "Invalid channel request types"},
		{`{"ua_filter_mode":"other"}`, "Invalid User-Agent filter mode"},
		{`{"ua_filter_mode":"allowlist"}`, "User-Agent filtering requires 1 to 64 keywords when enabled and none when disabled"},
		{`{"ua_filter_mode":"denylist","ua_keywords":["\n"]}`, "Each User-Agent keyword must contain 1 to 128 characters without control characters"},
		{`{"ua_filter_mode":"allowlist","ua_keywords":"client"}`, ""},
	} {
		for _, reply := range []*httptest.ResponseRecorder{create(invalid.setting), update(invalid.setting)} {
			require.Contains(t, reply.Body.String(), `"success":false`)
			if invalid.message != "" {
				assert.Contains(t, reply.Body.String(), `"message_key":"`+invalid.message+`"`)
			}
		}
	}
	var count int64
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "filtered").Count(&count).Error)
	require.EqualValues(t, 1, count)
	clearRules := putUpdateChannel(t, 2, common.RoleAdminUser, fmt.Sprintf(`{"id":%d,"setting":"{}"}`, id))
	require.Contains(t, clearRules.Body.String(), `"success":false`)
	assert.Contains(t, clearRules.Body.String(), "Unauthorized, insufficient privileges")
	assert.NotContains(t, clearRules.Body.String(), "client/")
	stored, err := model.GetChannelById(id, true)
	require.NoError(t, err)
	require.Equal(t, channel.Setting, stored.Setting)

	common.MemoryCacheEnabled = true
	require.Contains(t, update(edited).Body.String(), `"success":true`)
	current, err := model.CacheGetChannel(id)
	require.NoError(t, err)
	require.True(t, current.AllowsRequest("sync", ""))
	require.False(t, current.AllowsRequest("websocket", "TestBot"))
	require.False(t, current.AllowsRequest("sse", "MyClient/2"))

	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Set("id", 1)
	ctx.Set("role", common.RoleRootUser)
	ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(id)}}
	ctx.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	CopyChannel(ctx)
	response.Success, response.Data.ID = false, 0
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
	require.True(t, response.Success, w.Body.String())
	require.Positive(t, response.Data.ID)
	require.NotEqual(t, id, response.Data.ID)
	clone, err := model.CacheGetChannel(response.Data.ID)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, clone.Delete()) })
	require.Equal(t, current.Setting, clone.Setting)

	require.Contains(t, update(`{"pass_through_body_enabled":true}`).Body.String(), `"success":true`)
	cleared, err := model.CacheGetChannel(id)
	require.NoError(t, err)
	assert.True(t, cleared.GetSetting().PassThroughBodyEnabled)
	assert.True(t, cleared.AllowsRequest("websocket", "TestBot"))
	assert.True(t, cleared.AllowsRequest("sse", ""))
	retained, err := model.CacheGetChannel(response.Data.ID)
	require.NoError(t, err)
	assert.False(t, retained.AllowsRequest("websocket", "TestBot"))
}

func TestChannelReaderResponses(t *testing.T) {
	setupChannelManagementTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.CasbinRule{}, &model.AuthzRole{}))
	require.NoError(t, authz.Init(model.DB))
	row := model.Channel{
		Type: 1, Name: "routing-only", Models: "test-model", Group: "default",
		Key: "short-key\nlong-private-credential", ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2},
		Setting:       new(`{"proxy":"http://hidden-proxy","pass_through_body_enabled":true,"system_prompt":"hidden-prompt","request_types":["sse"],"ua_filter_mode":"allowlist","ua_keywords":["hidden-agent"]}`),
		OtherSettings: `{"upstream_model_update_last_detected_models":["pending-model"]}`,
		ParamOverride: new(`{"k":"hidden-param"}`), HeaderOverride: new(`{"X-Key":"hidden-header"}`),
	}
	require.NoError(t, model.DB.Create(&row).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Unscoped().Delete(&row).Error) })
	id := strconv.Itoa(row.Id)
	request := func(t *testing.T, handler gin.HandlerFunc, path, body string, user, role int) string {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("id", user)
		c.Set("role", role)
		c.Params = gin.Params{{Key: "id", Value: id}}
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		handler(c)
		require.Equal(t, http.StatusOK, w.Code)
		require.Contains(t, w.Body.String(), `"success":true`)
		return w.Body.String()
	}
	require.NoError(t, authz.SetUserPermissions(43, authz.PermissionsMap{
		authz.ResourceChannel: {authz.ActionRead: true, authz.ActionSensitiveWrite: true},
	}))
	for user, role := range map[int]int{1: common.RoleRootUser, 43: common.RoleAdminUser} {
		full := request(t, GetChannel, "/api/channel/"+id, "", user, role)
		assert.Contains(t, full, "hidden-header")
		assert.Contains(t, full, "hidden-agent")
		assert.Contains(t, full, "request_types")
		assert.NotContains(t, full, "short-key")
	}
	for _, tc := range []struct {
		name       string
		handler    gin.HandlerFunc
		path, body string
	}{
		{"list", GetAllChannels, "/api/channel/", ""},
		{"search", SearchChannels, "/api/channel/search?keyword=routing-only", ""},
		{"detail", GetChannel, "/api/channel/" + id, ""},
		{"upstream", ApplyChannelUpstreamModelUpdates, "/api/channel/upstream", fmt.Sprintf(`{"id":%d}`, row.Id)},
		{"keys", ManageMultiKeys, "/api/channel/multi_key", fmt.Sprintf(`{"channel_id":%d,"action":"get_key_status"}`, row.Id)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := request(t, tc.handler, tc.path, tc.body, 2, common.RoleAdminUser)
			assert.NotContains(t, reply, "hidden-")
			assert.NotContains(t, reply, "request_types")
			assert.NotContains(t, reply, "ua_filter_mode")
			assert.NotContains(t, reply, "short-key")
			assert.NotContains(t, reply, "long-private-credential")
			if tc.name == "keys" {
				assert.Contains(t, reply, `"total":2`)
				return
			}
			assert.Contains(t, reply, "pending-model")
			if tc.name != "upstream" {
				assert.Contains(t, reply, "pass_through_body_enabled")
				assert.Contains(t, reply, `"has_param_override":true`)
			}
		})
	}
	rename := putUpdateChannel(t, 2, common.RoleAdminUser, fmt.Sprintf(`{"id":%d,"name":"renamed"}`, row.Id))
	require.Contains(t, rename.Body.String(), `"success":true`)
	assert.NotContains(t, rename.Body.String(), "hidden-")
	denied := putUpdateChannel(t, 2, common.RoleAdminUser, fmt.Sprintf(`{"id":%d,"param_override":"{}"}`, row.Id))
	assert.Contains(t, denied.Body.String(), `"success":false`)
	var stored model.Channel
	require.NoError(t, model.DB.First(&stored, row.Id).Error)
	assert.Equal(t, "renamed", stored.Name)
	assert.Equal(t, row.HeaderOverride, stored.HeaderOverride)
	assert.Equal(t, row.ParamOverride, stored.ParamOverride)
	assert.Equal(t, row.Setting, stored.Setting)
	assert.Equal(t, row.Key, stored.Key)
	require.NoError(t, model.DB.Model(&row).Updates(map[string]any{"setting": "hidden-bad", "settings": "hidden-data"}).Error)
	assert.NotContains(t, request(t, GetChannel, "/api/channel/"+id, "", 2, common.RoleAdminUser), "hidden-")
	require.NoError(t, model.DB.First(&stored, row.Id).Error)
	assert.Equal(t, "hidden-data", stored.OtherSettings)
	assert.Equal(t, new("hidden-bad"), stored.Setting)
}

func postAddChannel(t *testing.T, userID, role int, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Set("id", userID)
	context.Set("role", role)
	context.Request = httptest.NewRequest(http.MethodPost, "/api/channel", strings.NewReader(body))
	context.Request.Header.Set("Content-Type", "application/json")
	AddChannel(context)
	return recorder
}

func putUpdateChannel(t *testing.T, userID, role int, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Set("id", userID)
	context.Set("role", role)
	context.Request = httptest.NewRequest(http.MethodPut, "/api/channel", strings.NewReader(body))
	context.Request.Header.Set("Content-Type", "application/json")
	UpdateChannel(context)
	return recorder
}
