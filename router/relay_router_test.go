package router

import (
	"context"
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
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	originalIsMasterNode := common.IsMasterNode
	originalRedisEnabled := common.RedisEnabled
	originalSQLitePath := common.SQLitePath
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	originalSQLDSN, hadSQLDSN := os.LookupEnv("SQL_DSN")

	common.IsMasterNode = false
	common.RedisEnabled = false
	common.SQLitePath = fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, os.Setenv("SQL_DSN", "local"))
	require.NoError(t, model.InitDB())
	model.LOG_DB = model.DB
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}, &model.Ability{}))

	t.Cleanup(func() {
		if sqlDB, err := model.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		common.IsMasterNode = originalIsMasterNode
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
	channel.BaseURL = &upstream.URL
	h.install(t, channel)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	body := strings.Replace(relayTestBody, "hello there", strings.Repeat("hello there ", 16), 1)
	body = strings.TrimSuffix(body, "}") + `,"stream":true}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.gateway.URL+"/v1/chat/completions", strings.NewReader(body))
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
