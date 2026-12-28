package router

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	"github.com/QuantumNous/new-api/internal/cprtransfer/testprofile"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func TestListModelsSupportsOpenAIAndGeminiAuthentication(t *testing.T) {
	setupRelayRouterTestDB(t)

	user := model.User{
		Username: "models-user",
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Quota:    100,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{
		UserId:         user.Id,
		Key:            "modelstestkey",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}).Error)

	engine := gin.New()
	SetRelayRouter(engine)

	tests := []struct {
		name           string
		path           string
		headerName     string
		expectedObject string
		expectedField  string
	}{
		{
			name:           "OpenAI bearer token",
			path:           "/v1/models",
			headerName:     "Authorization",
			expectedObject: "list",
			expectedField:  "data",
		},
		{
			name:          "Gemini API key header",
			path:          "/v1/models",
			headerName:    "x-goog-api-key",
			expectedField: "models",
		},
		{
			name:          "Gemini API key query",
			path:          "/v1/models?key=modelstestkey",
			expectedField: "models",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			if test.headerName != "" {
				value := "modelstestkey"
				if test.headerName == "Authorization" {
					value = "Bearer " + value
				}
				request.Header.Set(test.headerName, value)
			}

			engine.ServeHTTP(recorder, request)

			require.Equal(t, http.StatusOK, recorder.Code)
			var payload map[string]any
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
			assert.Contains(t, payload, test.expectedField)
			assert.NotContains(t, payload, "error")
			if test.expectedObject != "" {
				assert.Equal(t, test.expectedObject, payload["object"])
			}
		})
	}
}

func TestGeminiRelayHandsLongRunningPredictionToPluginRoute(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	user := model.User{Username: "veo-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{UserId: user.Id, Key: "veotestkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}).Error)

	engine := gin.New()
	SetRelayRouter(engine)
	source, err := plugins.Source("google")
	require.NoError(t, err)
	registry := jsplugin.NewRegistry()
	_, err = registry.RegisterFactory(source, jsplugin.Options{Key: "google"})
	require.NoError(t, err)
	// The plugin route authenticates as in production, then names itself.
	handlers := func(generation *jsplugin.RoutingGeneration, group jsplugin.RouteGroup) []gin.HandlerFunc {
		production := productionPluginRouteHandlers(generation, group)
		return []gin.HandlerFunc{production[0], production[1], production[2], func(c *gin.Context) {
			c.String(http.StatusOK, "plugin %s for user %d", group.Bindings[0].Plugin.Meta.Key, c.GetInt("id"))
		}}
	}
	require.NoError(t, registry.SetGenerationPreparer(newPluginGenerationBuilder(engine.Routes(), nil, handlers).prepare))
	require.Empty(t, registry.RoutingErrors())
	previousRegistry := defaultPluginDispatcher.registry
	defaultPluginDispatcher.registry = registry
	t.Cleanup(func() { defaultPluginDispatcher.registry = previousRegistry })
	engine.NoRoute(defaultPluginDispatcher.dispatch)

	for _, testCase := range []struct {
		method   string
		path     string
		toPlugin bool
	}{
		{method: http.MethodPost, path: "/v1beta/models/veo-3.1-generate-preview:predictLongRunning", toPlugin: true},
		{method: http.MethodGet, path: "/v1beta/models/veo-3.1-generate-preview/operations/task_sample", toPlugin: true},
		{method: http.MethodPost, path: "/v1beta/models/gemini-2.5-flash:generateContent"},
	} {
		t.Run(testCase.path, func(t *testing.T) {
			request := httptest.NewRequest(testCase.method, testCase.path, strings.NewReader(`{}`))
			request.Header.Set("x-goog-api-key", "veotestkey")
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)

			if testCase.toPlugin {
				assert.Equal(t, fmt.Sprintf("plugin google for user %d", user.Id), recorder.Body.String())
				return
			}
			// The relay looks for a Gemini channel serving the model; there is none.
			assert.Equal(t, http.StatusNotFound, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"code":"model_not_found"`)
		})
	}
}

func setupRelayRouterTestDB(t *testing.T) {
	t.Helper()

	gin.SetMode(gin.TestMode)

	originalRedisEnabled := common.RedisEnabled
	originalSQLitePath := common.SQLitePath
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	originalSQLDSN, hadSQLDSN := os.LookupEnv("SQL_DSN")

	common.RedisEnabled = false
	common.SQLitePath = fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, os.Setenv("SQL_DSN", "local"))
	require.NoError(t, model.OpenPrimaryDatabase())
	model.LOG_DB = model.DB
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}, &model.Ability{}))

	t.Cleanup(func() {
		if sqlDB, err := model.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}

		common.RedisEnabled = originalRedisEnabled
		common.SQLitePath = originalSQLitePath
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		if hadSQLDSN {
			require.NoError(t, os.Setenv("SQL_DSN", originalSQLDSN))
		} else {
			require.NoError(t, os.Unsetenv("SQL_DSN"))
		}
	})
}

// postConcurrentChat leaves other in-flight requests and their balances
// alone. The harness's ordinary post waits for every handler to finish.
func (h *relayHarness) postConcurrentChat(t *testing.T, name string) int {
	t.Helper()
	body := strings.Replace(relayTestBody, relayTestModel, name, 1)
	body = strings.Replace(body, "hello there", strings.Repeat("hello there ", 16), 1)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.gateway.URL+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Error(err)
		return 0
	}
	// A handler may flush a complete response before logging. A reused
	// HTTP/1 connection would queue behind it outside Gin.
	req.Close = true
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+relayTestToken)
	resp, err := h.gateway.Client().Do(req)
	if err != nil {
		t.Error(err)
		return 0
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, resp.Body)
	assert.NoError(t, err)
	return resp.StatusCode
}

func TestChatStreamAdmissionLeavesRoomForShortRequests(t *testing.T) {
	total, streams := common.RelayMaxInFlight, common.RelayMaxStreams
	common.RelayMaxInFlight, common.RelayMaxStreams = 2, 1
	t.Cleanup(func() { common.RelayMaxInFlight, common.RelayMaxStreams = total, streams })
	h := newRelayHarness(t)
	h.install(t, h.newChannel(constant.ChannelTypeOpenAI, "fixture"))
	release := make(chan struct{})
	drain := sync.OnceFunc(func() { close(release) })
	defer drain()
	h.upstream.respond = func(w http.ResponseWriter, attempt int, request capturedRequest) {
		if attempt == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			first, rest, _ := strings.Cut(chatStream, "\n\n")
			_, _ = io.WriteString(w, first+"\n\n")
			w.(http.Flusher).Flush()
			<-release
			_, _ = io.WriteString(w, rest)
			return
		}
		writeChat(w, request)
	}
	stream := strings.TrimSuffix(relayTestBody, "}") + `,"stream":true}`
	send := func(path, body string) *http.Response {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		t.Cleanup(cancel)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.gateway.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+relayTestToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := h.gateway.Client().Do(req)
		require.NoError(t, err)
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	before := middleware.GetChatAdmissionStats()
	first := send("/v1/chat/completions", stream)
	require.Equal(t, http.StatusOK, first.StatusCode)
	require.EqualValues(t, 1, middleware.GetChatAdmissionStats().ActiveStreams)
	var token model.Token
	require.NoError(t, model.DB.First(&token, h.tokenID).Error)
	balance := token.RemainQuota
	for _, path := range []string{"/v1/chat/completions", "/v1/messages"} {
		rejected := send(path, stream)
		payload, err := io.ReadAll(rejected.Body)
		require.NoError(t, err)
		assert.Equal(t, http.StatusServiceUnavailable, rejected.StatusCode)
		assert.Equal(t, "1", rejected.Header.Get("Retry-After"))
		assert.Contains(t, string(payload), `"type":"overloaded_error"`)
	}
	require.NoError(t, model.DB.First(&token, h.tokenID).Error)
	assert.Equal(t, balance, token.RemainQuota)
	assert.Len(t, h.upstream.captured(), 1)
	assert.Equal(t, http.StatusOK, h.postConcurrentChat(t, relayTestModel))
	drain()
	_, err := io.Copy(io.Discard, first.Body)
	require.NoError(t, err)
	h.waitIdle(t)
	after := middleware.GetChatAdmissionStats()
	assert.Zero(t, after.ActiveStreams)
	assert.EqualValues(t, 2, after.StreamRejected-before.StreamRejected)
	assert.Equal(t, http.StatusOK, h.post(t, "/v1/chat/completions", stream).status)
	assert.Len(t, h.upstream.captured(), 3)
}

func TestChatAdmissionProtectsSettledRequestsDuringLogStall(t *testing.T) {
	prev, waiting := common.RelayMaxInFlight, common.RelayMaxWaiting
	export, cache := common.DataExportEnabled, model.CacheQuotaData
	common.RelayMaxInFlight, common.RelayMaxWaiting = 1, 0
	common.DataExportEnabled, model.CacheQuotaData = true, make(map[string]*model.QuotaData)
	t.Cleanup(func() {
		common.RelayMaxInFlight, common.RelayMaxWaiting = prev, waiting
		common.DataExportEnabled, model.CacheQuotaData = export, cache
	})
	h := newRelayHarness(t)
	h.install(t, h.newChannel(constant.ChannelTypeOpenAI, "fixture"))
	entered, release := make(chan struct{}, 2), make(chan struct{})
	drain := sync.OnceFunc(func() { close(release) })
	defer drain()
	require.NoError(t, model.LOG_DB.Callback().Create().Before("gorm:create").Register("test:pause_consume_log", func(tx *gorm.DB) {
		if log, ok := tx.Statement.Dest.(*model.Log); ok && log.Type == model.LogTypeConsume {
			entered <- struct{}{}
			<-release
		}
	}))
	first := make(chan int, 1)
	go func() { first <- h.postConcurrentChat(t, relayTestModel) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("consume log did not reach the database")
	}
	before := middleware.GetChatAdmissionStats()
	assert.Equal(t, http.StatusServiceUnavailable, h.postConcurrentChat(t, relayTestModel))
	assert.Len(t, h.upstream.captured(), 1)
	// The operator snapshot should expose the blocked writer without
	// waiting for its INSERT or reporting the shared pool twice.
	out := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(out)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/performance/stats", nil)
	controller.GetPerformanceStats(c)
	require.Equal(t, http.StatusOK, out.Code)
	var snapshot struct {
		Data struct {
			Admission middleware.ChatAdmissionStats `json:"chat_admission"`
			Writes    model.UsageWriteStats         `json:"usage_writes"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(out.Body.Bytes(), &snapshot))
	assert.NotContains(t, out.Body.String(), relayTestToken)
	assert.EqualValues(t, 1, snapshot.Data.Admission.Active)
	assert.EqualValues(t, 1, snapshot.Data.Admission.Rejected-before.Rejected)
	assert.True(t, snapshot.Data.Writes.SharedPool)
	assert.NotNil(t, snapshot.Data.Writes.MainPool)
	assert.Nil(t, snapshot.Data.Writes.LogPool)
	assert.Equal(t, 1, snapshot.Data.Writes.Log.ActiveBatches)
	var user model.User
	require.NoError(t, model.DB.First(&user, h.userID).Error)
	assert.Positive(t, user.UsedQuota)
	assert.Equal(t, 1, user.RequestCount)
	charged := user.UsedQuota
	release <- struct{}{}
	require.Equal(t, http.StatusOK, <-first)
	h.waitIdle(t)
	// Releasing the slot must still run the normal token middleware.
	unauthenticated, err := h.gateway.Client().Post(h.gateway.URL+"/v1/chat/completions", "application/json", strings.NewReader(relayTestBody))
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, unauthenticated.StatusCode)
	require.NoError(t, unauthenticated.Body.Close())
	assert.Len(t, h.upstream.captured(), 1)
	// Drain the next accepted request during a graceful shutdown. Keep
	// its INSERT blocked until Shutdown actually closes the listener.
	second := make(chan int, 1)
	go func() { second <- h.postConcurrentChat(t, relayTestModel) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the recovered gateway did not accept the next request")
	}
	h.gateway.Config.RegisterOnShutdown(drain)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.NoError(t, h.gateway.Config.Shutdown(ctx))
	model.SaveQuotaDataCache()
	require.Equal(t, http.StatusOK, <-second)
	h.waitIdle(t)
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
	require.Len(t, logs, 2)
	assert.Equal(t, 2*charged, logs[0].Quota+logs[1].Quota)
	require.NoError(t, model.DB.First(&user, h.userID).Error)
	assert.Equal(t, 2, user.RequestCount)
	assert.Equal(t, 2*charged, user.UsedQuota)
	assert.Equal(t, 100_000_000-user.UsedQuota, user.Quota)
	var token model.Token
	require.NoError(t, model.DB.First(&token, h.tokenID).Error)
	assert.Equal(t, user.Quota, token.RemainQuota)
	assert.Zero(t, model.GetUsageWriteStats().DashboardPending)
	var buckets []model.QuotaData
	require.NoError(t, model.DB.Where("user_id = ? AND token_id = ?", h.userID, h.tokenID).Find(&buckets).Error)
	var requests, quota int
	for _, bucket := range buckets {
		requests += bucket.Count
		quota += bucket.Quota
	}
	assert.Equal(t, 2, requests)
	assert.Equal(t, user.UsedQuota, quota)
}

func TestStreamCancelBeforeHeadersRefundsWithoutRetry(t *testing.T) {
	for _, tc := range []cancelRoute{
		{"chat", "/v1/chat/completions", "", ""},
		{"responses", "/v1/responses", "/v1/responses", "none"},
		{"converted", "/v1/chat/completions", "/v1/responses", relayconvert.ConverterOpenAIChatToOpenAIResponses},
	} {
		t.Run(tc.name, func(t *testing.T) { checkStreamCancel(t, tc) })
	}
}

type cancelRoute struct{ name, path, target, converter string }

func checkStreamCancel(t *testing.T, tc cancelRoute) {
	t.Helper()
	countTokens, trust, retries := constant.CountToken, operation_setting.GetQuotaSetting().TrustQuotaUSD, common.RetryTimes
	constant.CountToken, operation_setting.GetQuotaSetting().TrustQuotaUSD, common.RetryTimes = true, 0, 2
	t.Cleanup(func() {
		constant.CountToken, operation_setting.GetQuotaSetting().TrustQuotaUSD, common.RetryTimes = countTokens, trust, retries
	})
	h := newRelayHarness(t)
	received, aborted, stop := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var attempts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if attempts.Add(1) != 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		close(received)
		select {
		case <-r.Context().Done():
			close(aborted)
		case <-stop:
		}
	}))
	defer upstream.Close()
	defer close(stop)
	channel := h.newChannel(constant.ChannelTypeOpenAI, "fixture")
	if tc.target != "" {
		channel.Type = constant.ChannelTypeAdvancedCustom
		channel.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
			IncomingPath: tc.path, UpstreamPath: tc.target, Converter: tc.converter, PassThroughBodyEnabled: tc.name == "responses",
		}}}})
	}
	channel.BaseURL = &upstream.URL
	h.install(t, channel)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	body := strings.Replace(relayTestBody, "hello there", strings.Repeat("hello there ", 16), 1)
	body = strings.TrimSuffix(body, "}") + `,"stream":true}`
	if tc.path == "/v1/responses" {
		body = `{"model":"` + relayTestModel + `","input":"` + strings.Repeat("hello there ", 16) + `","stream":true}`
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.gateway.URL+tc.path, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+relayTestToken)
	done := make(chan error, 1)
	go func() {
		resp, err := h.gateway.Client().Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		done <- err
	}()
	select {
	case <-received:
	case <-time.After(5 * time.Second):
		t.Fatal("no upstream request")
	}
	var user model.User
	var token model.Token
	require.NoError(t, model.DB.First(&user, h.userID).Error)
	require.NoError(t, model.DB.First(&token, h.tokenID).Error)
	assert.Less(t, user.Quota, 100_000_000)
	assert.Equal(t, user.Quota, token.RemainQuota)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	select {
	case <-aborted:
	case <-time.After(5 * time.Second):
		t.Fatal("client cancellation did not abort the upstream header wait")
	}
	h.waitIdle(t)
	assert.EqualValues(t, 1, attempts.Load())
	var selected model.Channel
	require.NoError(t, model.DB.Select("status").First(&selected, channel.Id).Error)
	assert.Equal(t, common.ChannelStatusEnabled, selected.Status)
	require.NoError(t, model.DB.First(&user, h.userID).Error)
	require.NoError(t, model.DB.First(&token, h.tokenID).Error)
	assert.Equal(t, 100_000_000, user.Quota)
	assert.Zero(t, user.RequestCount)
	assert.Equal(t, user.Quota, token.RemainQuota)
	assert.Zero(t, token.UsedQuota)
	var count int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&count).Error)
	assert.Zero(t, count)
}

func TestChatBusyRetryRefundsReservation(t *testing.T) {
	prevLimit, prevRetries := common.RelayMaxInFlightPerChannel, common.RetryTimes
	trust, countTokens := operation_setting.GetQuotaSetting().TrustQuotaUSD, constant.CountToken
	common.RelayMaxInFlightPerChannel, common.RetryTimes = 1, 1
	operation_setting.GetQuotaSetting().TrustQuotaUSD, constant.CountToken = 0, true
	t.Cleanup(func() {
		common.RelayMaxInFlightPerChannel, common.RetryTimes = prevLimit, prevRetries
		operation_setting.GetQuotaSetting().TrustQuotaUSD, constant.CountToken = trust, countTokens
	})
	h := newRelayHarness(t)
	// Auto selection resets the retry counter when it picks the last
	// priority in a group. The resulting channel still needs a free slot.
	groups := setting.UserUsableGroups2JSONString()
	t.Cleanup(func() { require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(groups)) })
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"auto":"Auto","VIP0":"VIP0"}`))
	auto := &model.Token{Group: "auto", CrossGroupRetry: true}
	require.NoError(t, auto.SetAutoGroups([]string{common.BaseVIPGroup}))
	require.NoError(t, model.DB.Model(&model.Token{Id: h.tokenID}).Updates(auto).Error)
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	var primaryCalls, backupCalls atomic.Int32
	h.upstream.respond = func(w http.ResponseWriter, _ int, request capturedRequest) {
		if request.Header.Get("Authorization") == "Bearer primary" {
			primaryCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":{"type":"server_error","message":"temporarily unavailable"}}`)
			return
		}
		if backupCalls.Add(1) == 1 {
			close(entered)
			<-release
		}
		writeChat(w, request)
	}
	primary := h.newChannel(constant.ChannelTypeOpenAI, "primary")
	priority := int64(10)
	primary.Priority = &priority
	backup := h.newChannel(constant.ChannelTypeOpenAI, "backup")
	backup.Models += ",gpt-4o"
	for _, ch := range []*model.Channel{primary, backup} {
		require.NoError(t, model.DB.Create(ch).Error)
		require.NoError(t, ch.AddAbilities(nil))
	}
	model.InitChannelCache()
	first := make(chan int, 1)
	go func() { first <- h.postConcurrentChat(t, "gpt-4o") }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("backup was not selected")
	}
	assert.Equal(t, http.StatusServiceUnavailable, h.postConcurrentChat(t, relayTestModel))
	assert.EqualValues(t, 1, primaryCalls.Load())
	assert.EqualValues(t, 1, backupCalls.Load())
	unblock()
	require.Equal(t, http.StatusOK, <-first)
	h.waitIdle(t)
	// Once the first handler releases the channel, a fresh retry may enter.
	require.Equal(t, http.StatusOK, h.postConcurrentChat(t, relayTestModel))
	h.waitIdle(t)
	assert.EqualValues(t, 2, primaryCalls.Load())
	assert.EqualValues(t, 2, backupCalls.Load())
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
	require.Len(t, logs, 2)
	var user model.User
	var token model.Token
	require.NoError(t, model.DB.First(&user, h.userID).Error)
	require.NoError(t, model.DB.First(&token, h.tokenID).Error)
	assert.Equal(t, 2, user.RequestCount)
	assert.Equal(t, logs[0].Quota+logs[1].Quota, user.UsedQuota)
	assert.Equal(t, 100_000_000-user.UsedQuota, user.Quota)
	assert.Equal(t, user.Quota, token.RemainQuota)
	assert.Equal(t, user.UsedQuota, token.UsedQuota)
}

func TestChannelRequestFilters(t *testing.T) {
	previousRetries := common.RetryTimes
	common.RetryTimes = 1
	t.Cleanup(func() { common.RetryTimes = previousRetries })
	const chat, responses = "/v1/chat/completions", "/v1/responses"
	for _, cache := range []bool{false, true} {
		t.Run(fmt.Sprintf("memory-cache=%t", cache), func(t *testing.T) {
			h := newRelayHarness(t, middleware.RequestId())
			common.MemoryCacheEnabled = cache
			require.NoError(t, model.DB.Model(&model.User{Id: h.userID}).Update("role", common.RoleAdminUser).Error)
			h.upstream.respond = func(w http.ResponseWriter, _ int, req capturedRequest) {
				if req.Header.Get("Authorization") == "Bearer retry" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadGateway)
					_, _ = io.WriteString(w, `{"error":{"type":"server_error","message":"temporary failure"}}`)
					return
				}
				if req.URL == chat {
					writeChat(w, req)
					return
				}
				assert.Equal(t, responses, req.URL)
				if gjson.Get(req.Body, "stream").Bool() {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":%s}\n\n", cprJSON)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, cprJSON)
			}
			ws := h.newChannel(constant.ChannelTypeOpenAI, "websocket")
			ws.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: true, RequestTypes: []string{"websocket"}})
			retry := h.newChannel(constant.ChannelTypeOpenAI, "retry")
			retry.SetSetting(dto.ChannelSettings{RequestTypes: []string{"sync"}, UAFilterMode: "allowlist", UAKeywords: []string{"retry"}})
			syncOnly := h.newChannel(constant.ChannelTypeOpenAI, "sync")
			syncOnly.SetSetting(dto.ChannelSettings{RequestTypes: []string{"sync"}, UAFilterMode: "allowlist", UAKeywords: []string{"desktop", "Studio"}})
			sse := h.newChannel(constant.ChannelTypeAdvancedCustom, "sse")
			sse.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{
				{IncomingPath: chat, UpstreamPath: chat}, {IncomingPath: responses, UpstreamPath: responses},
			}}})
			sse.SetSetting(dto.ChannelSettings{RequestTypes: []string{"sse"}, UAFilterMode: "allowlist", UAKeywords: []string{"mobile", "Studio"}})
			fallback := h.newChannel(constant.ChannelTypeOpenAI, "fallback")
			fallback.SetSetting(dto.ChannelSettings{RequestTypes: []string{"sync", "sse"}, UAFilterMode: "denylist", UAKeywords: []string{"blocked", "Crawler"}})
			for i, channel := range []*model.Channel{ws, retry, syncOnly, sse, fallback} {
				channel.Priority = common.GetPointer(int64(50 - i))
				require.NoError(t, channel.ValidateSettings())
				require.NoError(t, channel.Insert())
			}
			model.InitChannelCache()

			// Check what actually reached the provider and reconcile every
			// request against both balances, including rejections and retries.
			check := func(name, path, agent string, stream bool, pin int, status int, keys ...string) {
				t.Helper()
				t.Run(name, func(t *testing.T) {
					h.upstream.reset()
					var before model.User
					var lastLog int
					require.NoError(t, model.DB.First(&before, h.userID).Error)
					require.NoError(t, model.LOG_DB.Model(&model.Log{}).Select("COALESCE(MAX(id), 0)").Scan(&lastLog).Error)
					body := relayTestBody
					if path == responses {
						body = fmt.Sprintf(`{"model":%q,"input":"hello","stream":%t}`, relayTestModel, stream)
					} else if stream {
						body = strings.TrimSuffix(body, "}") + `,"stream":true}`
					}
					req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, h.gateway.URL+path, strings.NewReader(body))
					require.NoError(t, err)
					token := relayTestToken
					if pin != 0 {
						token += fmt.Sprintf("-%d", pin)
					}
					req.Header.Set("Authorization", "Bearer "+token)
					req.Header.Set("User-Agent", agent)
					req.Header.Set("Content-Type", "application/json")
					res, err := h.gateway.Client().Do(req)
					require.NoError(t, err)
					defer res.Body.Close()
					data, err := io.ReadAll(res.Body)
					require.NoError(t, err)
					h.waitIdle(t)
					require.Equal(t, status, res.StatusCode, string(data))
					upstream := h.upstream.captured()
					require.Len(t, upstream, len(keys))
					for i, key := range keys {
						assert.Equal(t, "Bearer "+key, upstream[i].Header.Get("Authorization"))
					}
					var logs []model.Log
					require.NoError(t, model.LOG_DB.Where("id > ? AND type = ?", lastLog, model.LogTypeConsume).Find(&logs).Error)
					charge := 0
					if status == http.StatusOK {
						require.Len(t, logs, 1)
						charge = logs[0].Quota
						require.Positive(t, charge)
					} else {
						require.Empty(t, logs)
					}
					var user model.User
					var key model.Token
					require.NoError(t, model.DB.First(&user, h.userID).Error)
					require.NoError(t, model.DB.First(&key, h.tokenID).Error)
					assert.Equal(t, before.RequestCount+len(logs), user.RequestCount)
					assert.Equal(t, before.Quota-charge, user.Quota)
					assert.Equal(t, before.UsedQuota+charge, user.UsedQuota)
					assert.Equal(t, user.Quota, key.RemainQuota)
					assert.Equal(t, user.UsedQuota, key.UsedQuota)
				})
			}
			check("sync allowlist", chat, "Acme-sTuDiO/1", false, 0, 200, "sync")
			check("SSE allowlist", chat, "Acme-sTuDiO/1", true, 0, 200, "sse")
			check("Responses sync", responses, "Desktop/1", false, 0, 200, "sync")
			check("Responses SSE", responses, "Mobile/1", true, 0, 200, "sse")
			check("SSE fallback", chat, "desktop", true, 0, 200, "fallback")
			check("empty UA", chat, "", false, 0, 200, "fallback")
			check("denylist substring", chat, "Acme-cRaWlEr/1", true, 0, 503)
			check("no eligible channel", responses, "BLOCKED", false, 0, 503)
			check("denylist applies only to own channel", chat, "Studio/Blocked", false, 0, 200, "sync")
			check("eligible pin", chat, "Studio", false, fallback.Id, 200, "fallback")
			check("pin rejects UA", chat, "mobile", false, syncOnly.Id, 403)
			check("pin rejects type", chat, "Studio", true, syncOnly.Id, 403)
			check("retry skips ineligible priorities", chat, "Retry/1", false, 0, 200, "retry", "fallback")
			require.NoError(t, model.DB.Model(fallback).Update("setting", nil).Error)
			model.InitChannelCache()
			check("default permits sync", chat, "BLOCKED", false, 0, 200, "fallback")
			check("default permits SSE", chat, "BLOCKED", true, 0, 200, "fallback")
		})
	}
}

func TestCPRNativeRelay(t *testing.T) {
	// Type 58 must keep its own protected direct transport and Zstd behavior
	// even if a type 65 manifest is invalid and the dedicated encoder is busy.
	t.Setenv("CPR_TRANSFER_PROFILES_FILE", t.TempDir()+"/missing.json")
	require.True(t, cprtransfer.TryEncoder())
	defer cprtransfer.EndEncoder()
	oldTrust, oldRetries, oldCount := operation_setting.GetQuotaSetting().TrustQuotaUSD, common.RetryTimes, constant.CountToken
	operation_setting.GetQuotaSetting().TrustQuotaUSD, common.RetryTimes, constant.CountToken = 0, 2, true
	t.Cleanup(func() {
		operation_setting.GetQuotaSetting().TrustQuotaUSD, common.RetryTimes, constant.CountToken = oldTrust, oldRetries, oldCount
	})
	for _, path := range []string{"/v1/responses", "/v1/chat/completions"} {
		for _, stream := range []bool{false, true} {
			for _, pass := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/stream=%t/pass=%t", path, stream, pass), func(t *testing.T) {
					h := newRelayHarness(t, middleware.RequestId())
					var calls atomic.Int32
					bodies := make(chan []byte, 4)
					var encodedSize atomic.Int64
					upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						call := calls.Add(1)
						assert.Equal(t, path, r.URL.Path)
						assert.Equal(t, http.MethodPost, r.Method)
						wire, err := io.ReadAll(r.Body)
						if !assert.NoError(t, err) {
							return
						}
						assert.EqualValues(t, len(wire), r.ContentLength)
						if call == 3 {
							assert.Equal(t, "zstd", r.Header.Get("Content-Encoding"))
							encodedSize.Store(int64(len(wire)))
							decoder, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
							if !assert.NoError(t, err) {
								return
							}
							defer decoder.Close()
							wire, err = decoder.DecodeAll(wire, nil)
							if !assert.NoError(t, err) {
								return
							}
						} else {
							assert.Empty(t, r.Header.Get("Content-Encoding"))
						}
						if stream && call >= 2 {
							assert.Equal(t, "identity", r.Header.Get("Accept-Encoding"))
						}
						bodies <- wire
						w.Header().Set("X-Gateway-Request-Id", "gateway-fixture")
						w.Header().Set("X-Request-Id", "upstream-fixture")
						w.Header().Set("Content-Type", "application/json")
						if stream {
							w.Header().Set("Content-Type", "text/event-stream")
						}
						if path == "/v1/chat/completions" {
							if stream {
								io.WriteString(w, chatStream)
							} else {
								io.WriteString(w, chatReply)
							}
							return
						}
						const response = `{"id":"resp_a","object":"response","model":"gpt-4o-mini","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hi"}]}],"usage":{"input_tokens":1000,"output_tokens":2000,"total_tokens":3000}}`
						if !stream {
							io.WriteString(w, response)
							return
						}
						fmt.Fprintf(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\ndata: {\"type\":\"response.completed\",\"response\":%s}\n\ndata: [DONE]\n\n", response)
					}))
					defer upstream.Close()
					client := service.GetHttpClient()
					prev := client.Transport
					client.Transport = upstream.Client().Transport
					defer func() { client.Transport = prev }()
					msg := strings.Repeat("const value = 42; ", 2048)
					var fields string
					if path == "/v1/responses" {
						fields = `"input":"` + msg + `"`
					} else {
						fields = `"messages":[{"role":"user","content":"` + msg + `"}]`
					}
					body := fmt.Sprintf(`{"model":"%s",%s,"stream":%t,"temperature":0,"store":false,"metadata":{"fixture":"kept","x_unknown":null},"x_fixture":null}`, relayTestModel, fields, stream)
					var plain []byte
					var plainReply string
					var charged int
					for _, mode := range []string{"off", "protected", "compressed"} {
						enabled := mode != "off"
						compressed := mode == "compressed"
						ch := h.newChannel(constant.ChannelTypeAdvancedCustom, "synthetic")
						ch.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{CPRZstd: compressed, Routes: []dto.AdvancedCustomRoute{{
							IncomingPath: path, UpstreamPath: upstream.URL + path, PassThroughBodyEnabled: pass, CPRTransport: enabled,
						}}}})
						require.NoError(t, ch.ValidateSettings())
						h.install(t, ch)
						out := h.post(t, path, body)
						require.Equal(t, 200, out.status)
						require.Contains(t, out.body, "hi")
						require.Len(t, bodies, 1)
						final := <-bodies
						if pass {
							assert.Equal(t, body, string(final))
						}
						assert.Contains(t, string(final), `"temperature":0`)
						assert.Contains(t, string(final), `"store":false`)
						assert.Contains(t, string(final), `"fixture":"kept"`)
						assert.Contains(t, string(final), `"x_unknown":null`)
						require.Positive(t, out.quota)
						assert.Equal(t, out.quota, out.log.Quota)
						if enabled {
							assert.NotEmpty(t, out.header.Get(common.RequestIdKey))
							assert.NotEqual(t, "gateway-fixture", out.header.Get(common.RequestIdKey))
							assert.Equal(t, plain, final)
							assert.Equal(t, plainReply, out.body)
							assert.Equal(t, charged, out.quota)
							assert.Equal(t, 1000, out.log.PromptTokens)
							assert.Equal(t, 2000, out.log.CompletionTokens)
							if stream {
								assert.Contains(t, out.log.Other, `"status":"ok"`)
								if path == "/v1/chat/completions" {
									assert.Equal(t, 1, strings.Count(out.body, "[DONE]"))
								} else {
									assert.Equal(t, 1, strings.Count(out.body, `"type":"response.completed"`))
								}
							}
							assert.Contains(t, out.log.Other, "gateway-fixture")
							assert.Contains(t, out.log.Other, "upstream-fixture")
							assert.Contains(t, out.log.Other, fmt.Sprintf(`"original_bytes":%d`, len(final)))
							if compressed {
								assert.Less(t, encodedSize.Load(), int64(len(final)))
								assert.Contains(t, out.log.Other, `"encoding":"zstd"`)
								assert.Contains(t, out.log.Other, `"encode_ms":`)
								assert.Contains(t, out.log.Other, fmt.Sprintf(`"encoded_bytes":%d`, encodedSize.Load()))
							} else {
								assert.Contains(t, out.log.Other, `"encoding":"identity"`)
								assert.NotContains(t, out.log.Other, `"encode_ms":`)
								assert.Contains(t, out.log.Other, fmt.Sprintf(`"encoded_bytes":%d`, len(final)))
							}
							assert.Empty(t, out.header.Get("X-Gateway-Request-Id"))
						} else {
							assert.NotContains(t, out.log.Other, `"gateway_request_id"`)
							assert.NotContains(t, out.log.Other, `"upload"`)
							plain, plainReply, charged = final, out.body, out.quota
						}
					}
					assert.EqualValues(t, 3, calls.Load())
					var logs int64
					require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&logs).Error)
					assert.EqualValues(t, 3, logs)
					var user model.User
					var token model.Token
					require.NoError(t, model.DB.First(&user, h.userID).Error)
					require.NoError(t, model.DB.First(&token, h.tokenID).Error)
					assert.Equal(t, 3, user.RequestCount)
					assert.Equal(t, 3*charged, user.UsedQuota)
					assert.Equal(t, 100_000_000-3*charged, user.Quota)
					assert.Equal(t, user.Quota, token.RemainQuota)
					assert.Equal(t, user.UsedQuota, token.UsedQuota)
				})
			}
		}
	}
}

func TestCPRAlphaSearch(t *testing.T) {
	oldRetries := common.RetryTimes
	common.RetryTimes = 2
	t.Cleanup(func() { common.RetryTimes = oldRetries })
	h := newRelayHarness(t, middleware.RequestId())
	const path = "/v1/alpha/search"
	const reply = `{"results":[{"title":"fixture","extra":null}],"more":false}`
	body := `{"model":"` + relayTestModel + `","query":"test","future":{"zero":0,"data":"` + strings.Repeat("search", 8192) + `"}}`
	var calls atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		assert.Equal(t, path, r.URL.Path)
		assert.Empty(t, r.Header.Get("Content-Encoding"))
		data, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, body, string(data))
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Gateway-Request-Id", "search-fixture")
		if n > 2 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":{"code":"tool_rate_limit_exceeded","message":"search limited","type":"rate_limit_error"}}`)
			return
		}
		io.WriteString(w, reply)
	}))
	defer upstream.Close()
	client := service.GetHttpClient()
	prev := client.Transport
	client.Transport = upstream.Client().Transport
	defer func() { client.Transport = prev }()
	var charge int
	for _, protected := range []bool{false, true} {
		ch := h.newChannel(constant.ChannelTypeAdvancedCustom, "synthetic")
		ch.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{CPRZstd: true, Routes: []dto.AdvancedCustomRoute{
			{IncomingPath: path, UpstreamPath: upstream.URL + path, CPRTransport: protected},
			{IncomingPath: "/v1/responses", UpstreamPath: upstream.URL + "/v1/responses", CPRTransport: true},
		}}})
		require.NoError(t, ch.ValidateSettings())
		h.install(t, ch)
		out := h.post(t, path, body)
		require.Equal(t, http.StatusOK, out.status)
		assert.Equal(t, reply, out.body)
		assert.Empty(t, out.header.Get("X-Gateway-Request-Id"))
		require.Positive(t, out.quota)
		assert.Equal(t, out.quota, out.log.Quota)
		if !protected {
			charge = out.quota
			assert.NotContains(t, out.log.Other, `"upload"`)
			continue
		}
		assert.Equal(t, charge, out.quota)
		assert.Contains(t, out.log.Other, "search-fixture")
		assert.Contains(t, out.log.Other, `"encoding":"identity"`)
		assert.NotContains(t, out.log.Other, `"encode_ms":`)
	}
	failed := h.post(t, path, body)
	assert.Equal(t, http.StatusTooManyRequests, failed.status)
	assert.Equal(t, "7", failed.header.Get("Retry-After"))
	assert.Contains(t, failed.body, "tool_rate_limit_exceeded")
	assert.Zero(t, failed.quota)
	assert.Zero(t, failed.log.Id)
	assert.EqualValues(t, 3, calls.Load())
}

func TestCPRRejectAndUnknownDeliveryRefundOnce(t *testing.T) {
	oldTrust, oldRetries, oldCount := operation_setting.GetQuotaSetting().TrustQuotaUSD, common.RetryTimes, constant.CountToken
	operation_setting.GetQuotaSetting().TrustQuotaUSD, common.RetryTimes, constant.CountToken = 0, 2, true
	t.Cleanup(func() {
		operation_setting.GetQuotaSetting().TrustQuotaUSD, common.RetryTimes, constant.CountToken = oldTrust, oldRetries, oldCount
	})
	for _, status := range []int{400, 406, 415, 429, 503, 0} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			h := newRelayHarness(t, middleware.RequestId())
			var calls atomic.Int32
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				assert.Equal(t, "zstd", r.Header.Get("Content-Encoding"))
				_, _ = io.Copy(io.Discard, r.Body)
				if status == 0 {
					panic(http.ErrAbortHandler)
				}
				if status == 429 || status == 503 {
					w.Header().Set("Retry-After", "15")
					w.Header().Set("Retry-After-Ms", "15000")
				}
				w.WriteHeader(status)
				io.WriteString(w, `{"error":{"message":"fixture rejection","code":"invalid_json","type":"invalid_request_error"}}`)
			}))
			defer upstream.Close()
			client := service.GetHttpClient()
			prev := client.Transport
			client.Transport = upstream.Client().Transport
			defer func() { client.Transport = prev }()
			ch := h.newChannel(constant.ChannelTypeAdvancedCustom, "synthetic")
			ch.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{CPRZstd: true, Routes: []dto.AdvancedCustomRoute{{
				IncomingPath: "/v1/responses", UpstreamPath: upstream.URL + "/v1/responses", CPRTransport: true,
			}}}})
			h.install(t, ch)
			out := h.post(t, "/v1/responses", `{"model":"`+relayTestModel+`","input":"`+strings.Repeat("text ", 8192)+`","stream":true}`)
			if status != 0 {
				assert.Equal(t, status, out.status)
			} else {
				assert.GreaterOrEqual(t, out.status, 500)
			}
			if status == 429 || status == 503 {
				assert.Equal(t, "15", out.header.Get("Retry-After"))
				assert.Equal(t, "15000", out.header.Get("Retry-After-Ms"))
			}
			assert.EqualValues(t, 1, calls.Load())
			assert.Zero(t, out.quota)
			assert.Zero(t, out.log.Id)
			var user model.User
			require.NoError(t, model.DB.First(&user, h.userID).Error)
			assert.Equal(t, 100_000_000, user.Quota)
			assert.Zero(t, user.RequestCount)
			var token model.Token
			require.NoError(t, model.DB.First(&token, h.tokenID).Error)
			assert.Equal(t, user.Quota, token.RemainQuota)
			assert.Zero(t, token.UsedQuota)
		})
	}
}

// Compare exactly what CPR consumes after channel policy and model mapping.
// All three routes share one loopback handler, including the legacy control.
func TestCPRFinalBodyParity(t *testing.T) {
	if os.Getenv("CPR_TEST_GATEWAY") == "" {
		t.Skip("requires standalone gateway")
	}
	h := newRelayHarness(t, middleware.RequestId(), func(c *gin.Context) {
		c.Request.Header.Set("Session-Id", "parity")
		c.Next()
	})
	installOverrideOrderPlugin(t)
	type arrival struct {
		private                         bool
		raw                             []byte
		contentType, accept, vendorFlag string
	}
	received := make(chan arrival, 3)
	const path = "/v1/responses"
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, path, r.URL.Path)
		assert.Equal(t, "Bearer synthetic", r.Header.Get("Authorization"))
		assert.Equal(t, "origin.test", r.Host)
		for name := range r.Header {
			assert.False(t, strings.HasPrefix(strings.ToLower(name), "x-cprt-"))
		}
		b, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		if r.TLS != nil {
			assert.Equal(t, "zstd", r.Header.Get("Content-Encoding"))
			dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
			if !assert.NoError(t, err) {
				return
			}
			defer dec.Close()
			b, err = dec.DecodeAll(b, nil)
			if !assert.NoError(t, err) {
				return
			}
		}
		received <- arrival{r.TLS == nil, b, r.Header.Get("Content-Type"), r.Header.Get("Accept"), r.Header.Get("X-Bar")}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\ndata: {\"type\":\"response.completed\",\"response\":%s}\n\n", cprJSON)
	})
	local := httptest.NewServer(origin)
	t.Cleanup(local.Close)
	direct := httptest.NewUnstartedServer(origin)
	pki := os.Getenv("CPR_TEST_PKI")
	cert, err := tls.LoadX509KeyPair(pki+"/server.pem", pki+"/server.key")
	require.NoError(t, err)
	direct.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13}
	direct.EnableHTTP2 = true
	direct.StartTLS()
	t.Cleanup(direct.Close)
	testprofile.Start(t, local.URL, direct.Listener.Addr().String())
	const base = "https://origin.test"
	pin := h.newChannel(constant.ChannelTypeCPR, "synthetic")
	pin.BaseURL = common.GetPointer(base)
	pin.SetOtherSettings(dto.ChannelOtherSettings{CPR: &dto.CPRChannelConfig{Profile: "test"}})
	profile, err := pin.CPRProfile()
	require.NoError(t, err)
	// Pin the legacy comparator to the same synthetic HTTPS address.
	client := service.GetHttpClient()
	saved := client.Transport
	client.Transport = profile.Direct.Transport
	t.Cleanup(func() { client.Transport = saved })
	history := strings.Repeat("test paragraph. ", 70000)
	body := fmt.Sprintf(`{"model":"%s","input":"%s","stream":true,"service_tier":"default","metadata":{"extra":"保留","flag":false},"temperature":0,"store":false,"unknown":null}`, relayTestModel, history)
	for _, pass := range []bool{false, true} {
		t.Run(fmt.Sprintf("pass=%t", pass), func(t *testing.T) {
			var expected arrival
			var charge int
			for _, mode := range []string{"legacy", "direct", "private"} {
				ch := h.newChannel(constant.ChannelTypeCPR, "synthetic")
				ch.BaseURL = common.GetPointer(base)
				upstream := "gpt-4o"
				if !pass {
					upstream += "@effort:high"
				}
				ch.ModelMapping = common.GetPointer(fmt.Sprintf(`{"gpt-4o-mini":%q}`, upstream))
				ch.ParamOverride = common.GetPointer(`{"temperature":0.5}`)
				ch.SetSetting(dto.ChannelSettings{PassThroughBodyEnabled: pass})
				other := dto.ChannelOtherSettings{ForceServiceTier: &dto.ForcedServiceTier{Value: "priority", Billing: "free"}}
				if mode == "legacy" {
					ch.Type = constant.ChannelTypeAdvancedCustom
					other.AdvancedCustom = &dto.AdvancedCustomConfig{CPRZstd: true, Routes: []dto.AdvancedCustomRoute{{IncomingPath: path, UpstreamPath: base + path, CPRTransport: true}}}
				} else {
					other.CPR = &dto.CPRChannelConfig{Profile: "test", Mode: mode, SamplePermyriad: 10000}
				}
				ch.SetOtherSettings(other)
				require.NoError(t, ch.ValidateSettings())
				h.install(t, ch)
				outcome := h.post(t, path, body)
				require.Equal(t, http.StatusOK, outcome.status, outcome.body)
				require.Positive(t, outcome.quota)
				require.Len(t, received, 1)
				got := <-received
				assert.Equal(t, mode == "private", got.private)
				assert.Equal(t, "gpt-4o", gjson.GetBytes(got.raw, "model").String())
				assert.Equal(t, "priority", gjson.GetBytes(got.raw, "service_tier").String())
				assert.Equal(t, "保留", gjson.GetBytes(got.raw, "metadata.extra").String())
				assert.Equal(t, "false", gjson.GetBytes(got.raw, "store").Raw)
				if pass {
					assert.Empty(t, got.vendorFlag)
					assert.Equal(t, "null", gjson.GetBytes(got.raw, "unknown").Raw)
					assert.Equal(t, "0", gjson.GetBytes(got.raw, "temperature").Raw)
				} else {
					assert.Equal(t, "high", gjson.GetBytes(got.raw, "reasoning.effort").String())
					assert.Equal(t, "kept", got.vendorFlag)
					assert.Equal(t, 0.9, gjson.GetBytes(got.raw, "top_p").Float())
					assert.Equal(t, 0.5, gjson.GetBytes(got.raw, "temperature").Float())
				}
				if mode == "legacy" {
					expected = got
					charge = outcome.quota
					continue
				}
				assert.True(t, bytes.Equal(expected.raw, got.raw), "final payload differs from 58")
				assert.Equal(t, expected.contentType, got.contentType)
				assert.Equal(t, expected.accept, got.accept)
				assert.Equal(t, charge, outcome.quota)
			}
		})
	}
}

// Hold two private requests at the origin before response headers. Both the
// old ingress guard and any accidental sharing of upload permits with other
// channel types would reject a healthy request in this window.
func TestCPRCapacityIsolatedFromExistingChannels(t *testing.T) {
	previous := constant.CountToken
	constant.CountToken = false
	t.Cleanup(func() { constant.CountToken = previous })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	h := newRelayHarness(t, middleware.RequestId())
	entered := make(chan int, 2)
	release := []chan struct{}{make(chan struct{}), make(chan struct{})}
	var calls atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		index := int(calls.Add(1)) - 1
		if _, err := io.Copy(io.Discard, r.Body); !assert.NoError(t, err) {
			return
		}
		if index < len(release) {
			entered <- index
			select {
			case <-release[index]:
			case <-r.Context().Done():
				return
			case <-ctx.Done():
				return
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\ndata: {\"type\":\"response.completed\",\"response\":%s}\n\n", cprJSON)
	}))
	t.Cleanup(origin.Close)
	testprofile.Start(t, origin.URL, "127.0.0.1:443")
	const responses = "/v1/responses"
	cpr := h.newChannel(constant.ChannelTypeCPR, "private")
	cpr.BaseURL = common.GetPointer("https://origin.test")
	cpr.SetOtherSettings(dto.ChannelOtherSettings{CPR: &dto.CPRChannelConfig{Mode: "private", Profile: "test", SamplePermyriad: 10000, CacheRequests: true}})
	cpr.SetSetting(dto.ChannelSettings{PassThroughBodyEnabled: true})
	legacy := h.newChannel(constant.ChannelTypeAdvancedCustom, "legacy")
	legacy.Models = "gpt-4o"
	legacy.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: responses, UpstreamPath: responses}}}})
	openai := h.newChannel(constant.ChannelTypeOpenAI, "ordinary")
	openai.Models = "gpt-4.1"
	for _, ch := range []*model.Channel{cpr, legacy, openai} {
		require.NoError(t, ch.ValidateSettings())
		require.NoError(t, ch.Insert())
	}
	model.InitChannelCache()
	defer cprtransfer.Invalidate(cpr.Id)
	h.upstream.respond = func(w http.ResponseWriter, _ int, r capturedRequest) {
		assert.Empty(t, r.Header.Get("Content-Encoding"))
		assert.Equal(t, "application/json", strings.Split(r.Header.Get("Content-Type"), ";")[0])
		for name := range r.Header {
			assert.False(t, strings.HasPrefix(strings.ToLower(name), "x-cprt-"))
		}
		if r.URL == responses {
			assert.Equal(t, "Bearer legacy", r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, cprJSON)
			return
		}
		assert.Equal(t, "Bearer ordinary", r.Header.Get("Authorization"))
		writeChat(w, r)
	}
	request := func(path, body, encoding string) *http.Request {
		var source io.Reader = strings.NewReader(body)
		switch encoding {
		case "gzip":
			buf := new(bytes.Buffer)
			writer := gzip.NewWriter(buf)
			_, err := io.WriteString(writer, body)
			require.NoError(t, err)
			require.NoError(t, writer.Close())
			source = buf
		case "chunked":
			source = io.NopCloser(source)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.gateway.URL+path, source)
		require.NoError(t, err)
		if encoding == "gzip" {
			req.Header.Set("Content-Encoding", "gzip")
		}
		req.Header.Set("Authorization", "Bearer "+relayTestToken)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Session-Id", "parallel")
		return req
	}
	send := func(req *http.Request) int {
		resp, err := h.gateway.Client().Do(req)
		if !assert.NoError(t, err) {
			return 0
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if !assert.NoError(t, err) {
			return 0
		}
		if resp.StatusCode == http.StatusOK {
			assert.Contains(t, string(data), "hi")
			assert.Empty(t, resp.Header.Get("Retry-After"))
		} else {
			assert.Equal(t, "1", resp.Header.Get("Retry-After"))
		}
		return resp.StatusCode
	}
	done := []chan int{make(chan int, 1), make(chan int, 1)}
	var first string
	for i, size := range []int{10, 20} {
		body := fmt.Sprintf(`{"model":"%s","input":"%s","stream":true}`, relayTestModel, strings.Repeat([]string{"a", "b"}[i], size<<20))
		if i == 0 {
			first = body
		}
		req := request(responses, body, "gzip")
		workers.Go(func() { done[i] <- send(req) })
		select {
		case j := <-entered:
			require.Equal(t, i, j)
		case status := <-done[i]:
			t.Fatalf("private request returned early with HTTP %d", status)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	before := cprtransfer.Stats(cpr.Id)
	require.Equal(t, http.StatusServiceUnavailable, send(request(responses, first, "")))
	legacyBody := `{"model":"gpt-4o","input":"hello"}`
	chatBody := strings.Replace(relayTestBody, relayTestModel, openai.Models, 1)
	for _, encoding := range []string{"", "gzip", "chunked"} {
		require.Equal(t, http.StatusOK, send(request(responses, legacyBody, encoding)))
		require.Equal(t, http.StatusOK, send(request("/v1/chat/completions", chatBody, encoding)))
	}
	require.Equal(t, http.StatusOK, send(request(responses, strings.Replace(legacyBody, "hello", strings.Repeat("x", 10<<20), 1), "")))
	require.Len(t, h.upstream.captured(), 7)
	assert.EqualValues(t, 2, calls.Load())
	stats := cprtransfer.Stats(cpr.Id)
	for _, key := range []string{"requests", "failures", "preflight_rejected"} {
		assert.Equal(t, before[key].(int)+1, stats[key], key)
	}
	// The second request has no write lease. Completing it first must not
	// replace the first request's snapshot or hold up the next upload.
	for _, i := range []int{1, 0} {
		close(release[i])
		require.Equal(t, http.StatusOK, <-done[i])
	}
	h.waitIdle(t)
	require.Equal(t, http.StatusOK, send(request(responses, first, "chunked")))
	h.waitIdle(t)
	assert.EqualValues(t, 3, calls.Load())
	assert.Equal(t, before["hits"].(int)+1, cprtransfer.Stats(cpr.Id)["hits"])
}
