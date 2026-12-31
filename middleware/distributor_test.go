package middleware

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type streamedBodyStorage struct {
	common.BodyStorage
}

func (streamedBodyStorage) Bytes() ([]byte, error) {
	return nil, errors.New("disk body must be read through readers")
}

func TestJSONModelRoutingUsesReadersForDiskBodies(t *testing.T) {
	previous := common.GetDiskCacheConfig()
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	large := strings.Repeat("image-data", 32<<10)
	prefix := `{"model":"model-a",`
	acrossRead := prefix + strings.Repeat(" ", (64<<10)-len(prefix)-3) + `"\u006d\u006f\u0064\u0065\u006c":"model-b"}`
	for _, disk := range []bool{false, true} {
		storageName := "memory"
		if disk {
			storageName = "file"
		}
		t.Run(storageName, func(t *testing.T) {
			common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: disk, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
			for _, tt := range []struct {
				name, body, model, group, wantError string
			}{
				{"large body", `{"model":"model-a","group":"g","stream":true,"background":false,"input":"` + large + `"}`, "model-a", "g", ""},
				{"fields after payload", `{"input":"` + large + `","model":"model-a","group":"g"}`, "model-a", "g", ""},
				{"escaped model key", `{"\u006d\u006f\u0064\u0065\u006c":"model-a"}`, "model-a", "", ""},
				{"nested models", `{"model":"model-a","nested":[{"model":"x"},{"model":"y"}],"text":"\"model\":false"}`, "model-a", "", ""},
				{"long unrelated key", `{"` + large + `":"x","model":"model-a"}`, "model-a", "", ""},
				{"duplicate model", `{"model":"model-a","model":"model-b"}`, "", "", "model must be provided once"},
				{"duplicate key across reads", acrossRead, "", "", "model must be provided once"},
				{"wrong model type", `{"model":false}`, "", "", "field model must be a string"},
				{"wrong group type", `{"model":"model-a","group":[]}`, "", "", "field group must be a string"},
				{"trailing JSON", `{"model":"model-a"} {}`, "", "", "invalid JSON request body"},
				{"truncated payload", `{"model":"model-a","input":"` + large, "", "", "invalid JSON request body"},
			} {
				t.Run(tt.name, func(t *testing.T) {
					storage, err := common.CreateBodyStorage([]byte(tt.body))
					require.NoError(t, err)
					t.Cleanup(func() { require.NoError(t, storage.Close()) })
					require.Equal(t, disk, storage.IsDisk())
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(tt.body))
					c.Request.Header.Set("Content-Type", "application/json")
					if disk {
						c.Set(common.KeyBodyStorage, streamedBodyStorage{storage})
					} else {
						c.Set(common.KeyBodyStorage, storage)
					}
					request, err := getModelFromJSONBody(c)
					if tt.wantError != "" {
						require.EqualError(t, err, tt.wantError)
						return
					}
					require.NoError(t, err)
					assert.Equal(t, tt.model, request.Model)
					assert.Equal(t, tt.group, request.Group)
					if tt.name == "large body" {
						assert.Equal(t, dto.RequestTypeSSE, service.ClientRequestFilter(c).RequestType)
					}
					var decoded ModelRequest
					require.NoError(t, common.UnmarshalBodyReusableNoCopy(c, &decoded))
					assert.Equal(t, *request, decoded)
					replayed, err := io.ReadAll(c.Request.Body)
					require.NoError(t, err)
					assert.Equal(t, tt.body, string(replayed))
				})
			}
		})
	}
}

func TestChannelRequestClassification(t *testing.T) {
	for _, tt := range []struct{ path, body, kind string }{
		{"/v1/chat/completions", `{"model":"a","meta":{"stream":true}}`, "sync"},
		{"/v1/chat/completions", `{"model":"a","stream":false}`, "sync"},
		{"/pg/chat/completions", `{"model":"a","stream":true}`, "sse"},
		{"/v1/messages", `{"model":"a","stream":true}`, "sse"},
		{"/v1/responses", `{"model":"a","\u0073tream":true}`, "sse"},
		{"/v1/responses", `{"model":"a","stream":true,"\u0073tream":false}`, ""},
		{"/v1/responses", `{"model":"a","Stream":true}`, ""},
		{"/v1/responses/compact", `{"model":"a","stream":true}`, "sync"},
		{"/v1/embeddings", `{"model":"a","stream":true}`, "sync"},
		{"/v1/audio/speech", `{"model":"a","stream":true}`, "sync"},
		{"/v1/audio/speech", `{"model":"a","stream_format":"sse"}`, "sse"},
		{"/v1/images/generations", `{"model":"a","stream":true}`, "sse"},
		{"/v1beta/models/a:streamGenerateContent", "{}", "sse"},
		{"/v1/models/a:generateContent?alt=sse", "{}", "sse"},
		{"/v1beta/models/a:generateContent", `{"stream":true}`, "sync"},
		{"/v1beta/models/a:embedContent?alt=sse", "{}", "sync"},
		{"/v1/realtime?model=a", "", "websocket"},
	} {
		t.Run(tt.path, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			if tt.body == "" {
				c.Request = httptest.NewRequest(http.MethodGet, tt.path, nil)
			} else {
				c.Request = httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader(tt.body))
				c.Request.Header.Set("Content-Type", "application/json")
			}
			c.Request.Header.Set("User-Agent", "TestClient/1.0")
			c.Request.Header.Set("Accept", "text/event-stream")
			c.Request.Header.Set("Upgrade", "websocket")
			_, selectChannel, err := getModelRequest(c)
			require.NoError(t, err)
			require.True(t, selectChannel)
			c.Request.Header.Set("User-Agent", "upstream")
			client := service.ClientRequestFilter(c)
			assert.Equal(t, tt.kind, client.RequestType)
			assert.Equal(t, "TestClient/1.0", client.UserAgent)
		})
	}
}

func TestChannelRequestForm(t *testing.T) {
	for _, tt := range []struct{ path, key, value, kind string }{
		{"/v1/images/edits", "stream", " TRUE ", "sse"},
		{"/v1/images/edits", "stream", "  ", "sync"},
		{"/v1/audio/transcriptions", "stream_format", "sse", "sse"},
	} {
		t.Run(tt.path, func(t *testing.T) {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			require.NoError(t, writer.WriteField("model", "a"))
			require.NoError(t, writer.WriteField(tt.key, tt.value))
			require.NoError(t, writer.Close())
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			c.Request = httptest.NewRequest(http.MethodPost, tt.path, &body)
			c.Request.Header.Set("Content-Type", writer.FormDataContentType())
			request, _, err := getModelRequest(c)
			require.NoError(t, err)
			assert.Equal(t, "a", request.Model)
			assert.Equal(t, tt.kind, service.ClientRequestFilter(c).RequestType)
		})
	}
}

func TestTokenModelLimitAllowsLegacyAliasAndModifierVariant(t *testing.T) {
	aliasOnly := map[string]bool{"claude-3-7-sonnet-thinking": true}
	assert.True(t, TokenModelLimitAllows(aliasOnly, "claude-3-7-sonnet-thinking"))
	assert.False(t, TokenModelLimitAllows(aliasOnly, "claude-3-7-sonnet"))

	baseOnly := map[string]bool{"claude-3-7-sonnet": true}
	assert.True(t, TokenModelLimitAllows(baseOnly, "claude-3-7-sonnet@thinking:on"))
	assert.True(t, TokenModelLimitAllows(baseOnly, "claude-3-7-sonnet-thinking"))

	wildcard := map[string]bool{"gemini-2.5-flash-thinking-*": true}
	assert.True(t, TokenModelLimitAllows(wildcard, "gemini-2.5-flash-thinking-8192"))
}

// /v1/tools/search and /v1/tools/fetch always route and bill by the DeepSeek
// routing names. A model named in the body is ignored: a chat model there
// would price the call at zero tokens.
func TestGetModelRequestAssignsDeepSeekToolRoutingNames(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct{ path, body, want string }{
		{"/v1/tools/search", `{"query":"deepseek","count":3}`, constant.DeepSeekSearchModel},
		{"/v1/tools/fetch", `{"url":"https://example.com/"}`, constant.DeepSeekFetchModel},
		{"/v1/tools/search", `{"query":"deepseek","model":"deepseek-flash"}`, constant.DeepSeekSearchModel},
		{"/v1/tools/fetch", `{"url":"https://example.com/","model":"deepseek-v4-pro"}`, constant.DeepSeekFetchModel},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		c.Request.Header.Set("Content-Type", "application/json")
		modelRequest, shouldSelectChannel, err := getModelRequest(c)
		require.NoError(t, err, tc.body)
		assert.True(t, shouldSelectChannel, tc.body)
		assert.Equal(t, tc.want, modelRequest.Model, tc.body)
	}
}

func TestTokenModelLimitAllowsExemptAtNameByFullName(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	original := append([]string(nil), settings.ThinkingModelBlacklist...)
	t.Cleanup(func() { settings.ThinkingModelBlacklist = original })
	settings.ThinkingModelBlacklist = append(original, "re:.*@sha256:.*")

	fullOnly := map[string]bool{"opaque@sha256:deadbeef": true}
	assert.True(t, TokenModelLimitAllows(fullOnly, "opaque@sha256:deadbeef"))

	baseOnly := map[string]bool{"opaque": true}
	assert.False(t, TokenModelLimitAllows(baseOnly, "opaque@sha256:deadbeef"))
}

func TestDistributeModelAvailability(t *testing.T) {
	require.NoError(t, i18n.Init())
	autoGroups := setting.AutoGroups2JsonString()
	usableGroups := setting.UserUsableGroups2JSONString()
	groupRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(autoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(usableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groupRatios))
	})
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["default","vip"]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))

	t.Run("postgres", func(t *testing.T) {
		db := setupChannelRoutingTestDB(t)
		for _, channel := range []*model.Channel{
			{Group: "default", Models: "online", Status: common.ChannelStatusEnabled},
			{Group: "default", Models: "auto-paused", Status: common.ChannelStatusAutoDisabled},
			{Group: "vip", Models: "deepseek-flash", Status: common.ChannelStatusManuallyDisabled},
			{Group: "private", Models: "private-only", Status: common.ChannelStatusEnabled},
		} {
			channel.Type = constant.ChannelTypeOpenAI
			channel.Key = "routing-test"
			require.NoError(t, db.Create(channel).Error)
			require.NoError(t, channel.AddAbilities(db))
		}
		for _, cache := range []bool{false, true} {
			common.MemoryCacheEnabled = cache
			model.InitChannelCache()
			for _, tc := range []struct {
				name, group, model, path string
				tokenGroups              []string
				status                   int
				lookupFailure            bool
			}{
				{name: "unknown", group: "default", model: "unknown", status: http.StatusNotFound},
				{name: "other group only", path: "/v1/messages", group: "default", model: "private-only", status: http.StatusNotFound},
				{name: "manually disabled", path: "/v1/messages", group: "vip", model: "deepseek-flash", status: http.StatusServiceUnavailable},
				{name: "automatically disabled", group: "default", model: "auto-paused", status: http.StatusServiceUnavailable},
				{name: "normalized model in later auto group", group: "auto", model: "deepseek-flash@effort:max", status: http.StatusServiceUnavailable},
				{name: "restricted auto groups", group: "auto", tokenGroups: []string{"default"}, model: "deepseek-flash", status: http.StatusNotFound},
				{name: "enabled", group: "auto", model: "online", status: http.StatusNoContent},
				{name: "lookup error", group: "auto", model: "unknown", status: http.StatusServiceUnavailable, lookupFailure: true},
				{name: "healthy group after lookup error", group: "auto", tokenGroups: []string{"vip", "default"}, model: "online", status: http.StatusNoContent, lookupFailure: true},
			} {
				t.Run(fmt.Sprintf("cache=%t/%s", cache, tc.name), func(t *testing.T) {
					if tc.lookupFailure {
						failNext := true
						queries := db.Callback().Query()
						abilityTable := db.NamingStrategy.TableName("Ability")
						const callback = "test:fail_first_route_lookup"
						require.NoError(t, queries.Before("gorm:query").Register(callback, func(tx *gorm.DB) {
							if failNext && tx.Statement.Table == abilityTable {
								failNext = false
								tx.AddError(errors.New("channel lookup failed"))
							}
						}))
						t.Cleanup(func() {
							require.NoError(t, queries.Remove(callback))
							assert.Equal(t, cache && tc.status == http.StatusNoContent, failNext)
						})
					}
					path := common.GetStringIfEmpty(tc.path, "/v1/chat/completions")
					router := gin.New()
					router.POST(path, func(c *gin.Context) {
						common.SetContextKey(c, constant.ContextKeyUsingGroup, tc.group)
						common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
						if tc.tokenGroups != nil {
							common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, tc.tokenGroups)
						}
					}, Distribute(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
					req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(fmt.Sprintf(`{"model":%q}`, tc.model)))
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("Accept-Language", "en")
					w := httptest.NewRecorder()
					router.ServeHTTP(w, req)
					require.Equal(t, tc.status, w.Code, w.Body.String())
					if tc.status == http.StatusNotFound {
						assert.Contains(t, w.Body.String(), `"code":"model_not_found"`)
						assert.Contains(t, w.Body.String(), "Model "+tc.model+" is not configured for any group available to this request")
					}
				})
			}
		}
	})
}

func TestNoAvailableChannelMessage(t *testing.T) {
	require.NoError(t, i18n.Init())
	plain, _ := gin.CreateTestContext(nil)
	plain.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	plain.Request.Header.Set("Accept-Language", "en")
	generic := noAvailableChannelMessage(plain, "default", "gpt-4o", i18n.MsgDistributorNoAvailableChannel)
	assert.NotContains(t, generic, "task plugin")
	assert.Contains(t, generic, "gpt-4o")
}
