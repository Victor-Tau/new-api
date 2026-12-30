package controller

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	"github.com/QuantumNous/new-api/internal/cprtransfer/testprofile"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

var responsesWSTestUserSequence atomic.Int64

func setupResponsesWSRequestTest(t *testing.T) (*model.User, *model.Token) {
	t.Helper()
	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousRedis := common.RedisEnabled
	previousRDB := common.RDB
	previousMemory := common.MemoryCacheEnabled
	previousEnabled := setting.ModelRequestRateLimitEnabled
	previousDuration := setting.ModelRequestRateLimitDurationMinutes
	previousTotal := setting.ModelRequestRateLimitCount
	previousSuccess := setting.ModelRequestRateLimitSuccessCount
	setting.ModelRequestRateLimitMutex.Lock()
	previousGroups := setting.ModelRequestRateLimitGroup
	setting.ModelRequestRateLimitGroup = nil
	setting.ModelRequestRateLimitMutex.Unlock()
	db, logDB := testdb.Open(t), testdb.Open(t)
	model.DB, model.LOG_DB = db, logDB
	common.MemoryCacheEnabled, common.RedisEnabled = false, false
	setting.ModelRequestRateLimitEnabled = false
	t.Cleanup(func() {
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.RedisEnabled = previousRedis
		common.RDB = previousRDB
		common.MemoryCacheEnabled = previousMemory
		setting.ModelRequestRateLimitEnabled = previousEnabled
		setting.ModelRequestRateLimitDurationMinutes = previousDuration
		setting.ModelRequestRateLimitCount = previousTotal
		setting.ModelRequestRateLimitSuccessCount = previousSuccess
		setting.ModelRequestRateLimitMutex.Lock()
		setting.ModelRequestRateLimitGroup = previousGroups
		setting.ModelRequestRateLimitMutex.Unlock()
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}))
	require.NoError(t, logDB.AutoMigrate(&model.AuditLog{}, &model.Log{}))
	// The shared in-memory limiter outlives each database fixture. Give every
	// user a separate quota bucket, including when the tests run with -count.
	user := &model.User{Id: 5062000 + int(responsesWSTestUserSequence.Add(1)), Username: "responses-ws-user", Status: common.UserStatusEnabled, Group: "default", Quota: 1000, AuthVersion: 1}
	require.NoError(t, db.Create(user).Error)
	token := &model.Token{UserId: user.Id, Key: "responseswstoken", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 100}
	require.NoError(t, db.Create(token).Error)
	t.Cleanup(func() {
		require.NoError(t, db.Unscoped().Delete(token).Error)
		require.NoError(t, db.Unscoped().Delete(user).Error)
	})
	return user, token
}

func newResponsesWSTestRunner(t *testing.T, token *model.Token) (relay.ResponsesWSRequestRunner, *http.Request) {
	t.Helper()
	var runner relay.ResponsesWSRequestRunner
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies([]string{"127.0.0.1"}))
	engine.GET("/v1/responses", middleware.TokenAuth(), func(c *gin.Context) {
		runner = newResponsesWSRequestRunner(c)
	})
	request := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	request.RemoteAddr = "127.0.0.1:12345"
	request.Header.Set("Authorization", "Bearer sk-"+token.Key)
	request.Header.Set("X-Forwarded-For", "203.0.113.8")
	request.Header.Set("Connection", "Upgrade")
	request.Header.Set("Upgrade", "websocket")
	request.Header.Set("Sec-WebSocket-Key", "handshake-key")
	request.Header.Set("Sec-WebSocket-Version", "13")
	request.Header.Set("Sec-WebSocket-Extensions", "permessage-deflate")
	request.Header.Set("Sec-WebSocket-Protocol", "responses")
	request.Header.Set("Content-Length", "99")
	request.Header.Set("Content-Encoding", "gzip")
	request.Header.Set("X-Application-Header", "preserved")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code)
	require.NotNil(t, runner)
	return runner, request
}

func TestResponsesWSRequestRunnerRefreshesBillingContextAndCleansBody(t *testing.T) {
	user, token := setupResponsesWSRequestTest(t)
	allowedIP := "203.0.113.8"
	require.NoError(t, model.DB.Model(token).Update("allow_ips", allowedIP).Error)
	runner, handshake := newResponsesWSTestRunner(t, token)
	// A later upstream header mutation must not replace the client's credential.
	handshake.Header.Set("Authorization", "Bearer upstream-secret")
	handshake.Header.Set("X-Forwarded-For", "198.51.100.99")
	var storage common.BodyStorage
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"input":"first"}`))
	require.Nil(t, runner(request, "ws-first", func(c *gin.Context) *types.NewAPIError {
		assert.Equal(t, user.Id, c.GetInt("id"))
		assert.Equal(t, 100, c.GetInt("token_quota"))
		assert.Equal(t, "203.0.113.8", c.ClientIP())
		assert.Equal(t, "ws-first", c.GetString(common.RequestIdKey))
		assert.Equal(t, "ws-first", c.Request.Context().Value(common.RequestIdKey))
		for _, header := range []string{"Connection", "Upgrade", "Sec-WebSocket-Key", "Sec-WebSocket-Version", "Sec-WebSocket-Extensions", "Sec-WebSocket-Protocol", "Content-Length", "Content-Encoding"} {
			assert.Empty(t, c.GetHeader(header))
		}
		assert.Equal(t, "preserved", c.GetHeader("X-Application-Header"))
		c.Set("previous_turn", true)
		var err error
		storage, err = common.GetBodyStorage(c)
		require.NoError(t, err)
		data, err := storage.Bytes()
		require.NoError(t, err)
		assert.JSONEq(t, `{"input":"first"}`, string(data))
		return nil
	}))
	_, err := storage.Bytes()
	assert.ErrorIs(t, err, common.ErrStorageClosed)
	require.NoError(t, model.DB.Model(token).Updates(map[string]any{
		"remain_quota": 2, "model_limits_enabled": true, "model_limits": "gpt-5.1",
	}).Error)
	require.NoError(t, model.DB.Model(user).Updates(map[string]any{
		"group": "updated", "setting": `{"billing_preference":"wallet_only"}`,
	}).Error)
	request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"input":"second"}`))
	require.Nil(t, runner(request, "ws-second", func(c *gin.Context) *types.NewAPIError {
		assert.Equal(t, 2, c.GetInt("token_quota"))
		assert.True(t, c.GetBool("token_model_limit_enabled"))
		modelLimits, _ := c.Get("token_model_limit")
		assert.Equal(t, map[string]bool{"gpt-5.1": true}, modelLimits)
		assert.Equal(t, "updated", common.GetContextKeyString(c, constant.ContextKeyUsingGroup))
		userSetting, ok := common.GetContextKeyType[dto.UserSetting](c, constant.ContextKeyUserSetting)
		require.True(t, ok)
		assert.Equal(t, "wallet_only", userSetting.BillingPreference)
		assert.Equal(t, "ws-second", c.GetString(common.RequestIdKey))
		_, leaked := c.Get("previous_turn")
		assert.False(t, leaked)
		_, leaked = c.Get(common.KeyBodyStorage)
		assert.False(t, leaked)
		return nil
	}))
}

func TestResponsesWSRequestRunnerRejectsRevokedCredentials(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, tc := range []struct {
		name   string
		status int
		update func(*testing.T, *model.User, *model.Token)
	}{
		{name: "disabled token", status: http.StatusUnauthorized, update: func(t *testing.T, _ *model.User, token *model.Token) {
			require.NoError(t, model.DB.Model(token).Update("status", common.TokenStatusDisabled).Error)
		}},
		{name: "expired token", status: http.StatusUnauthorized, update: func(t *testing.T, _ *model.User, token *model.Token) {
			require.NoError(t, model.DB.Model(token).Update("expired_time", time.Now().Add(-time.Minute).Unix()).Error)
		}},
		{name: "exhausted token", status: http.StatusUnauthorized, update: func(t *testing.T, _ *model.User, token *model.Token) {
			require.NoError(t, model.DB.Model(token).Update("remain_quota", 0).Error)
		}},
		{name: "disabled user", status: http.StatusForbidden, update: func(t *testing.T, user *model.User, _ *model.Token) {
			require.NoError(t, model.DB.Model(user).Update("status", common.UserStatusDisabled).Error)
		}},
		{name: "deleted token", status: http.StatusUnauthorized, update: func(t *testing.T, _ *model.User, token *model.Token) {
			require.NoError(t, model.DB.Delete(token).Error)
		}},
		{name: "changed IP restriction", status: http.StatusForbidden, update: func(t *testing.T, _ *model.User, token *model.Token) {
			require.NoError(t, model.DB.Model(token).Update("allow_ips", "198.51.100.0/24").Error)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user, token := setupResponsesWSRequestTest(t)
			runner, _ := newResponsesWSTestRunner(t, token)
			require.Nil(t, runner(httptest.NewRequest(http.MethodPost, "/v1/responses", nil), "before", func(*gin.Context) *types.NewAPIError { return nil }))
			tc.update(t, user, token)
			called := false
			apiError := runner(httptest.NewRequest(http.MethodPost, "/v1/responses", nil), "after", func(*gin.Context) *types.NewAPIError {
				called = true
				return nil
			})
			require.NotNil(t, apiError)
			assert.Equal(t, tc.status, apiError.StatusCode)
			assert.False(t, called)
			assert.NotContains(t, apiError.Error(), token.Key)
		})
	}
}

func TestResponsesWSRequestRunnerUsesExistingMemoryRateLimit(t *testing.T) {
	require.NoError(t, i18n.Init())
	_, token := setupResponsesWSRequestTest(t)
	setting.ModelRequestRateLimitEnabled = true
	setting.ModelRequestRateLimitDurationMinutes = 1
	setting.ModelRequestRateLimitCount = 1
	setting.ModelRequestRateLimitSuccessCount = 100
	runner, _ := newResponsesWSTestRunner(t, token)
	called := 0
	handle := func(*gin.Context) *types.NewAPIError { called++; return nil }
	require.Nil(t, runner(httptest.NewRequest(http.MethodPost, "/v1/responses", nil), "first", handle))
	apiError := runner(httptest.NewRequest(http.MethodPost, "/v1/responses", nil), "limited", handle)
	require.NotNil(t, apiError)
	assert.Equal(t, http.StatusTooManyRequests, apiError.StatusCode)
	message := i18n.Translate("", i18n.MsgRateLimitTotalReached, map[string]any{"Minutes": 1, "Max": 1})
	assert.Equal(t, common.MessageWithRequestId(message, "limited"), apiError.Error())
	assert.Equal(t, 1, called)
}

func TestResponsesWSRequestRunnerSharesRedisSuccessLimitWithHTTP(t *testing.T) {
	_, token := setupResponsesWSRequestTest(t)
	redisServer := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	common.RedisEnabled = true
	common.RDB = client
	setting.ModelRequestRateLimitEnabled = true
	setting.ModelRequestRateLimitDurationMinutes = 1
	setting.ModelRequestRateLimitCount = 0
	setting.ModelRequestRateLimitSuccessCount = 1
	runner, _ := newResponsesWSTestRunner(t, token)
	failed := types.NewErrorWithStatusCode(errors.New("invalid input"), types.ErrorCodeInvalidRequest, http.StatusBadRequest)
	assert.Same(t, failed, runner(httptest.NewRequest(http.MethodPost, "/v1/responses", nil), "failed", func(*gin.Context) *types.NewAPIError { return failed }))
	require.Nil(t, runner(httptest.NewRequest(http.MethodPost, "/v1/responses", nil), "successful", func(*gin.Context) *types.NewAPIError { return nil }))
	engine := gin.New()
	called := false
	engine.POST("/v1/responses", middleware.TokenAuth(), middleware.ModelRequestRateLimit(), func(c *gin.Context) { called = true })
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	request.Header.Set("Authorization", "Bearer sk-"+token.Key)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	assert.Equal(t, http.StatusTooManyRequests, response.Code)
	assert.False(t, called)
}

type responsesWSBillingTest struct {
	upstream     *httptest.Server
	httpUpstream http.HandlerFunc
	httpDone     chan struct{}
	user         *model.User
	token        *model.Token
	channel      *model.Channel
	client       *websocket.Conn
	done         chan struct{}
	upstreamDone chan struct{}
	connections  atomic.Int32
	gatewayURL   string
}

func (fixture *responsesWSBillingTest) closeAndWait(t *testing.T) {
	t.Helper()
	_ = fixture.client.Close()
	select {
	case <-fixture.done:
	case <-time.After(3 * time.Second):
		t.Error("gateway handler did not stop after closing its client")
	}
	if fixture.connections.Load() > 0 {
		select {
		case <-fixture.upstreamDone:
		case <-time.After(3 * time.Second):
			t.Error("upstream connection was not closed")
		}
	}
	// Health classification is synchronous at the request boundary; only the
	// Redis write is asynchronous, see waitPerfCounters.
}

// waitPerfCounters waits for the asynchronous health samples of the fixture
// model to reach wantRequests and returns the request and success counters.
func waitPerfCounters(t *testing.T, wantRequests int64) (requests, successes int64) {
	t.Helper()
	require.Eventually(t, func() bool {
		requests, successes = 0, 0
		keys, err := common.RDB.Keys(context.Background(), "perf:ws-billing:*").Result()
		if err != nil {
			return false
		}
		for _, key := range keys {
			n, _ := common.RDB.HGet(context.Background(), key, "req").Int64()
			requests += n
			n, _ = common.RDB.HGet(context.Background(), key, "ok").Int64()
			successes += n
		}
		return requests >= wantRequests
	}, 3*time.Second, 10*time.Millisecond)
	return requests, successes
}

func newResponsesWSBillingTest(t *testing.T, expression string, handle func(*websocket.Conn, *http.Request), httpEvents ...string) *responsesWSBillingTest {
	t.Helper()
	return newResponsesWSFixture(t, false, expression, handle, httpEvents...)
}

func newResponsesWSFixture(t *testing.T, secure bool, expression string, handle func(*websocket.Conn, *http.Request), httpEvents ...string) *responsesWSBillingTest {
	t.Helper()
	return newResponsesWSFixtureForClient(t, secure, "", expression, handle, httpEvents...)
}

func newResponsesWSFixtureForClient(t *testing.T, secure bool, userAgent, expression string, handle func(*websocket.Conn, *http.Request), httpEvents ...string) *responsesWSBillingTest {
	t.Helper()
	user, token := setupResponsesWSRequestTest(t)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	previousBatch, previousLogs, previousCount, previousQuota := common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken, common.QuotaPerUnit
	common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken, common.QuotaPerUnit = false, true, false, 500000
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		switch key {
		case "billing_setting.billing_mode", "billing_setting.billing_expr", "group_ratio_setting.group_ratio", "perf_metrics_setting.enabled":
			saved[key] = value
		}
		return nil
	}))
	t.Cleanup(func() {
		common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken, common.QuotaPerUnit = previousBatch, previousLogs, previousCount, previousQuota
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})
	expressions, err := common.Marshal(map[string]string{"ws-billing": expression})
	require.NoError(t, err)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode":    `{"ws-billing":"tiered_expr"}`,
		"billing_setting.billing_expr":    string(expressions),
		"group_ratio_setting.group_ratio": `{"default":1}`,
		"perf_metrics_setting.enabled":    "true",
	}))
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}))
	require.NoError(t, model.DB.Model(user).Updates(map[string]any{"quota": 100000, "setting": `{"billing_preference":"wallet_only"}`}).Error)
	require.NoError(t, model.DB.Model(token).Update("remain_quota", 3000).Error)

	fixture := &responsesWSBillingTest{user: user, token: token, done: make(chan struct{}), upstreamDone: make(chan struct{}), httpDone: make(chan struct{}, 1)}
	redisServer := miniredis.RunT(t)
	redisClient := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	common.RDB, common.RedisEnabled = redisClient, true
	t.Cleanup(func() { require.NoError(t, redisClient.Close()) })
	var upstreamClosed sync.Once
	start := httptest.NewServer
	if secure {
		start = httptest.NewTLSServer
	}
	upstream := start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !websocket.IsWebSocketUpgrade(r) {
			if fixture.httpUpstream != nil {
				fixture.httpUpstream(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			for _, event := range httpEvents {
				_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
			}
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if !assert.NoError(t, err) {
			return
		}
		fixture.connections.Add(1)
		defer ws.Close()
		defer upstreamClosed.Do(func() { close(fixture.upstreamDone) })
		handle(ws, r)
	}))
	fixture.upstream = upstream
	t.Cleanup(upstream.Close)
	if secure {
		// Trust only the local test server, with normal hostname verification.
		previous := websocket.DefaultDialer
		dialer := *previous
		dialer.TLSClientConfig = upstream.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		websocket.DefaultDialer = &dialer
		t.Cleanup(func() { websocket.DefaultDialer = previous })
	}
	channel := &model.Channel{Name: "responses-ws-upstream", Key: "upstream-first\nupstream-second", Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeOpenAI, Group: "default", Models: "ws-billing", BaseURL: &upstream.URL,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling}}
	modelMapping := `{"ws-billing":"gpt-4o"}`
	channel.ModelMapping = &modelMapping
	channel.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: true})
	channel.SetOtherSettings(dto.ChannelOtherSettings{AllowServiceTier: true})
	require.NoError(t, model.DB.Create(channel).Error)
	fixture.channel = channel
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: channel.Id, Model: "ws-billing", Group: "default", Enabled: true}).Error)
	t.Cleanup(func() {
		require.NoError(t, model.LOG_DB.Where("token_id = ?", token.Id).Delete(&model.Log{}).Error)
		require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Delete(&model.Ability{}).Error)
		require.NoError(t, model.DB.Delete(channel).Error)
	})
	engine := gin.New()
	engine.Use(middleware.RequestId())
	engine.GET("/v1/responses", middleware.TokenAuth(), func(c *gin.Context) {
		defer close(fixture.done)
		c.Set(common.RequestIdKey, "responses-ws-billing")
		ResponsesWebSocket(c)
	})
	engine.POST("/v1/responses", middleware.TokenAuth(), middleware.ModelRequestRateLimit(), middleware.RequireHTTPResponsesChannel(), middleware.Distribute(), func(c *gin.Context) {
		defer func() { fixture.httpDone <- struct{}{} }()
		c.Set(common.RequestIdKey, "responses-http-billing")
		Relay(c, types.RelayFormatOpenAIResponses)
	})
	gateway := httptest.NewServer(engine)
	fixture.gatewayURL = gateway.URL
	t.Cleanup(gateway.Close)
	headers := http.Header{"Authorization": []string{"Bearer sk-" + token.Key}}
	headers.Set("Session_id", "handshake-session")
	if userAgent != "" {
		headers.Set("User-Agent", userAgent)
	}
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway.URL, "http")+"/v1/responses", headers)
	require.NoError(t, err)
	fixture.client = client
	t.Cleanup(func() {
		fixture.closeAndWait(t)
		// Drain refunds and reminders while the fixture still owns its
		// Redis client, user, token and database connections.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		assert.NoError(t, common.WaitForBillingWorkers(ctx))
	})
	return fixture
}

func TestResponsesInterruptedStreamHealth(t *testing.T) {
	previousErrorLog := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = previousErrorLog })

	for _, scenario := range []string{"websocket timeout", "sse timeout", "sse client cancel"} {
		t.Run(scenario, func(t *testing.T) {
			events := []string{`{"type":"response.created","response":{"id":"partial","status":"in_progress"}}`, `{"type":"response.output_text.delta","delta":"hello"}`}
			fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, _ *http.Request) {
				if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
					return
				}
				for _, event := range events {
					if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(event))) {
						return
					}
				}
				_, _, _ = ws.ReadMessage()
			})
			constant.StreamingTimeout = 1
			fixture.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for _, event := range events {
					_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
				}
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}
			if scenario == "websocket timeout" {
				require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hello"}`)))
				assert.Equal(t, "response.created", readResponsesWSTestEvent(t, fixture.client)["type"])
				assert.Equal(t, "response.output_text.delta", readResponsesWSTestEvent(t, fixture.client)["type"])
				_, _, err := fixture.client.ReadMessage()
				require.Error(t, err, "idle timeout closes the incomplete stream")
			} else {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				request, err := http.NewRequestWithContext(ctx, http.MethodPost, fixture.gatewayURL+"/v1/responses", strings.NewReader(`{"model":"ws-billing","input":"hello","stream":true}`))
				require.NoError(t, err)
				request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
				request.Header.Set("Content-Type", "application/json")
				response, err := (&http.Client{Timeout: 3 * time.Second}).Do(request)
				require.NoError(t, err)
				if scenario == "sse client cancel" {
					reader := bufio.NewReader(response.Body)
					for {
						line, err := reader.ReadString('\n')
						require.NoError(t, err)
						if strings.Contains(line, "response.output_text.delta") {
							break
						}
					}
					cancel()
				} else {
					_, err = io.Copy(io.Discard, response.Body)
					require.NoError(t, err)
				}
				require.NoError(t, response.Body.Close())
				select {
				case <-fixture.httpDone:
				case <-time.After(3 * time.Second):
					t.Fatal("interrupted SSE request did not finish")
				}
			}
			fixture.closeAndWait(t)
			assertResponsesWSAccounting(t, fixture, []int{1000})
			var failures []model.Log
			require.NoError(t, model.LOG_DB.Where("type = ? AND token_id = ?", model.LogTypeError, fixture.token.Id).Find(&failures).Error)
			if scenario == "sse client cancel" {
				assert.Empty(t, failures)
				keys, err := common.RDB.Keys(context.Background(), "perf:ws-billing:*").Result()
				require.NoError(t, err)
				assert.Empty(t, keys, "client cancellation must not affect model health")
				return
			}
			require.Len(t, failures, 1)
			assert.Equal(t, fixture.channel.Id, failures[0].ChannelId)
			assert.Equal(t, "ws-billing", failures[0].ModelName)
			assert.True(t, failures[0].IsStream)
			assert.Equal(t, "timeout", gjson.Get(failures[0].Other, "stream_status.end_reason").String())
			assert.EqualValues(t, http.StatusGatewayTimeout, gjson.Get(failures[0].Other, "status_code").Int())
			requests, successes := waitPerfCounters(t, 1)
			assert.Equal(t, int64(1), requests)
			assert.Zero(t, successes)
		})
	}
}

func readResponsesWSTestEvent(t *testing.T, client *websocket.Conn) map[string]any {
	t.Helper()
	require.NoError(t, client.SetReadDeadline(time.Now().Add(3*time.Second)))
	_, data, err := client.ReadMessage()
	require.NoError(t, err)
	var event map[string]any
	require.NoError(t, common.Unmarshal(data, &event))
	return event
}

func assertResponsesWSAccounting(t *testing.T, fixture *responsesWSBillingTest, expectedQuotas []int) {
	t.Helper()
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error)
	require.Len(t, logs, len(expectedQuotas))
	var charged int
	for index, quota := range expectedQuotas {
		assert.Equal(t, quota, logs[index].Quota)
		charged += quota
	}
	require.NoError(t, model.DB.First(fixture.token, fixture.token.Id).Error)
	require.NoError(t, model.DB.First(fixture.user, fixture.user.Id).Error)
	assert.Equal(t, 3000-charged, fixture.token.RemainQuota)
	assert.Equal(t, charged, fixture.token.UsedQuota)
	assert.Equal(t, 100000-charged, fixture.user.Quota)
	assert.Equal(t, charged, fixture.user.UsedQuota)
}

func TestForcedServiceTierSettings(t *testing.T) {
	for _, invalid := range []string{
		`{"value":"priority"}`, `{"value":"fast","billing":"typo"}`,
		`{"value":" ","billing":"free"}`, `{"value":"priority","billing":"paid","models":[]}`,
		`{"value":"priority","billing":"free","models":["*","one"]}`,
	} {
		channel := model.Channel{OtherSettings: `{"force_service_tier":` + invalid + `}`}
		assert.Error(t, channel.ValidateSettings(), invalid)
	}
}

func TestForcedServiceTierEndpoints(t *testing.T) {
	for _, tc := range []struct {
		path    string
		format  types.RelayFormat
		request dto.Request
		want    string
	}{
		{"/v1/chat/completions", types.RelayFormatOpenAI, &dto.GeneralOpenAIRequest{}, "priority"},
		{"/v1/messages", types.RelayFormatClaude, &dto.ClaudeRequest{}, "priority"},
		{"/v1/responses/compact", types.RelayFormatOpenAIResponsesCompaction, &dto.OpenAIResponsesCompactionRequest{}, "priority"},
		{"/v1/embeddings", types.RelayFormatEmbedding, &dto.EmbeddingRequest{}, ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, nil)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "client-model@effort:high")
			common.SetContextKey(c, constant.ContextKeyChannelModelMapping, `{"client-model":"upstream-model@effort:medium"}`)
			common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{
				ForceServiceTier: &dto.ForcedServiceTier{Value: "priority", Models: []string{"upstream-model"}, Billing: "paid"},
			})
			info, err := relaycommon.GenRelayInfo(c, tc.format, tc.request, nil)
			require.NoError(t, err)
			wire, apiErr := relay.FinalizeTextRequest(c, info, []byte(`{"model":"upstream-model"}`))
			require.Nil(t, apiErr)
			assert.Equal(t, tc.want, gjson.GetBytes(wire, "service_tier").String())
		})
	}
}

func TestForcedServiceTierWebSocket(t *testing.T) {
	const expression = `tier("base", p * 2) * (param("service_tier") == "priority" ? 2 : 1)`
	received := make(chan string, 1)
	fixture := newResponsesWSBillingTest(t, expression, func(ws *websocket.Conn, _ *http.Request) {
		for i := range 3 {
			_, body, err := ws.ReadMessage()
			if !assert.NoError(t, err) {
				return
			}
			received <- gjson.GetBytes(body, "service_tier").String()
			event := fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_%d","status":"completed","output":[],"usage":{"input_tokens":100,"output_tokens":1,"total_tokens":101}}}`, i)
			if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(event))) {
				return
			}
		}
	})
	for _, tc := range []struct {
		policy, input, want string
	}{
		{`{"models":["gpt-4o"],"value":"priority","billing":"paid"}`, "", "priority"},
		{`{"models":["*"],"value":"fast","billing":"free"}`, `,"service_tier":"priority"`, "fast"},
		{`{"models":["ws-billing"],"value":"priority","billing":"paid"}`, `,"service_tier":"flex"`, ""},
	} {
		fixture.channel.OtherSettings = `{"force_service_tier":` + tc.policy + `}`
		require.NoError(t, fixture.channel.ValidateSettings())
		require.NoError(t, model.DB.Model(fixture.channel).Update("settings", fixture.channel.OtherSettings).Error)
		require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hello"`+tc.input+`}`)))
		require.Equal(t, "response.completed", readResponsesWSTestEvent(t, fixture.client)["type"])
		assert.Equal(t, tc.want, <-received)
	}
	fixture.closeAndWait(t)
	assertResponsesWSAccounting(t, fixture, []int{200, 100, 100})
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error)
	require.Len(t, logs, 3)
	assert.Equal(t, "priority", gjson.Get(logs[0].Other, "service_tier").String())
	assert.True(t, gjson.Get(logs[0].Other, "request_rules.0.matched").Bool())
	assert.Equal(t, "fast", gjson.Get(logs[1].Other, "service_tier").String())
	assert.False(t, gjson.Get(logs[1].Other, "request_rules.0.matched").Bool())
}

func TestForcedServiceTierRetry(t *testing.T) {
	const expression = `tier("base", fixed(0.001)) * (param("service_tier") == "priority" ? 2 : 1) * (param("service_tier") == "flex" ? 3 : 1) * (param("service_tier") == "expensive" ? 300 : 1)`
	fixture := newResponsesWSBillingTest(t, expression, nil)
	expressions, err := common.Marshal(map[string]string{"6.2astra": expression})
	require.NoError(t, err)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"6.2astra":"tiered_expr"}`,
		"billing_setting.billing_expr": string(expressions),
	}))
	const raw = `{"model":"ignored","model":"6.2astra","vendor":{"model":"nested","id":9007199254740993},"input":"hello","service_tier":"flex","service_tier":"flex"}`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "6.2astra")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	req := &dto.OpenAIResponsesRequest{Model: "6.2astra", Input: []byte(`"hello"`), ServiceTier: "flex"}
	info := relaycommon.GenRelayInfoResponses(c, req)
	info.UserId, info.TokenId, info.TokenKey = fixture.user.Id, fixture.token.Id, fixture.token.Key
	info.UserSetting.BillingPreference = "wallet_only"
	for i, tc := range []struct {
		passthrough bool
		mapping     string
		upstream    string
		policy      *dto.ForcedServiceTier
		want        string
		quota       int
	}{
		{true, `{"6.2astra":"6.3astra"}`, "6.3astra", &dto.ForcedServiceTier{Models: []string{"6.3astra"}, Value: "priority", Billing: "free"}, "priority", 500},
		{false, `{"6.2astra":"6.3astra"}`, "6.3astra", &dto.ForcedServiceTier{Models: []string{"6.3astra"}, Value: "priority", Billing: "free"}, "priority", 500},
		{false, `{"6.2astra":"middle","middle":"6.4astra"}`, "6.4astra", &dto.ForcedServiceTier{Models: []string{"6.4astra"}, Value: "priority", Billing: "paid"}, "priority", 1000},
		{true, `{"6.2astra":"6.5astra"}`, "6.5astra", &dto.ForcedServiceTier{Models: []string{"6.2astra"}, Value: "priority", Billing: "free"}, "flex", 1500},
		{true, "", "6.2astra", nil, "flex", 1500},
	} {
		common.SetContextKey(c, constant.ContextKeyChannelModelMapping, tc.mapping)
		common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{AllowServiceTier: true, ForceServiceTier: tc.policy})
		common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: tc.passthrough})
		common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"service_tier": "other"})
		if i == 0 {
			require.Nil(t, relay.PrepareRequestBilling(c, info))
		}
		require.Nil(t, service.PrepareTieredBillingForSelectedGroup(c, info))
		assert.Equal(t, tc.quota, info.Billing.GetPreConsumedQuota())
		_, body, closer, apiErr := relay.PrepareResponsesRequest(c, info, req)
		require.Nil(t, apiErr)
		wire, err := io.ReadAll(body)
		require.NoError(t, err)
		require.NoError(t, closer.Close())
		assert.Equal(t, tc.want, gjson.GetBytes(wire, "service_tier").String())
		if tc.mapping != "" {
			assert.Equal(t, tc.upstream, gjson.GetBytes(wire, "model").String())
			assert.NotContains(t, string(wire), `"ignored"`)
		}
		if tc.passthrough {
			assert.Equal(t, `{"model":"nested","id":9007199254740993}`, gjson.GetBytes(wire, "vendor").Raw)
		}
		if tc.want == "priority" {
			assert.Equal(t, 1, strings.Count(string(wire), `"service_tier"`))
		} else if tc.mapping == "" {
			assert.Equal(t, raw, string(wire))
		}
		ok, quota, result := service.TryTieredSettle(info, billingexpr.TokenParams{})
		require.True(t, ok)
		require.NotNil(t, result)
		assert.Equal(t, tc.quota, quota)
	}
	common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{
		ForceServiceTier: &dto.ForcedServiceTier{Value: "expensive", Billing: "paid"},
	})
	apiErr := service.PrepareTieredBillingForSelectedGroup(c, info)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
	assert.Equal(t, 1500, info.Billing.GetPreConsumedQuota())
	require.NoError(t, info.Billing.Settle(0))
	require.NoError(t, model.DB.First(fixture.user, fixture.user.Id).Error)
	assert.Equal(t, 100000, fixture.user.Quota)
}

func TestResponsesWebSocketReusesConnectionAndSettlesEachRequest(t *testing.T) {
	type upstreamRequest struct {
		Authorization      string
		Type               string `json:"type"`
		Model              string `json:"model"`
		PreviousResponseID string `json:"previous_response_id"`
		ServiceTier        string `json:"service_tier"`
	}
	received := make(chan upstreamRequest, 3)
	const expression = `tier("base", p * 2)`
	fixture := newResponsesWSBillingTest(t, expression, func(ws *websocket.Conn, r *http.Request) {
		for index := 1; ; index++ {
			_, data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			var event upstreamRequest
			if !assert.NoError(t, common.Unmarshal(data, &event)) {
				return
			}
			event.Authorization = r.Header.Get("Authorization")
			received <- event
			if index == 2 {
				duplicate := `{"type":"response.completed","response":{"id":"resp_1","status":"completed","usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`
				if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(duplicate))) {
					return
				}
			}
			terminal := fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_%d","status":"completed","model":%q,"output":[],"usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`, index, event.Model)
			if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(terminal))) {
				return
			}
		}
	})
	client, user, token := fixture.client, fixture.user, fixture.token
	expressions, err := common.Marshal(map[string]string{
		"ws-billing":      expression,
		"ws-billing-next": `param("service_tier") == "priority" ? tier("priority", p * 4) : tier("base", p * 6)`,
	})
	require.NoError(t, err)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"ws-billing":"tiered_expr","ws-billing-next":"tiered_expr"}`,
		"billing_setting.billing_expr": string(expressions),
	}))
	require.NoError(t, model.DB.Model(fixture.channel).Updates(map[string]any{
		"models":        "ws-billing,ws-billing-next",
		"model_mapping": `{"ws-billing":"gpt-4o","ws-billing-next":"gpt-4.1"}`,
	}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{
		ChannelId: fixture.channel.Id, Model: "ws-billing-next", Group: "default", Enabled: true,
	}).Error)

	for index, payload := range []string{
		`{"type":"response.create","model":"ws-billing","input":"first","service_tier":"default"}`,
		`{"type":"response.create","model":"ws-billing-next","input":"second","previous_response_id":"resp_1","service_tier":"priority"}`,
	} {
		require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(payload)))
		require.NoError(t, client.SetReadDeadline(time.Now().Add(3*time.Second)))
		_, data, err := client.ReadMessage()
		require.NoError(t, err)
		var terminal struct {
			Type     string `json:"type"`
			Response struct {
				ID string `json:"id"`
			} `json:"response"`
		}
		require.NoError(t, common.Unmarshal(data, &terminal))
		require.Equal(t, "response.completed", terminal.Type, "unexpected response: %s", data)
		assert.Equal(t, fmt.Sprintf("resp_%d", index+1), terminal.Response.ID)
		observed := <-received
		assert.Equal(t, "Bearer upstream-first", observed.Authorization)
		assert.Equal(t, "response.create", observed.Type)
		if index == 0 {
			assert.Equal(t, "gpt-4o", observed.Model)
			assert.Empty(t, observed.PreviousResponseID)
			assert.Equal(t, "default", observed.ServiceTier)

			require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-unavailable","input":"unavailable","previous_response_id":"resp_1"}`)))
			rejection := readResponsesWSTestEvent(t, client)
			assert.Equal(t, "error", rejection["type"])
			assert.EqualValues(t, http.StatusBadRequest, rejection["status"])
			require.IsType(t, map[string]any{}, rejection["error"])
			assert.Contains(t, rejection["error"].(map[string]any)["message"], "reconnect required")
		} else {
			assert.Equal(t, "gpt-4.1", observed.Model)
			assert.Equal(t, "resp_1", observed.PreviousResponseID)
			assert.Equal(t, "priority", observed.ServiceTier)
		}
	}

	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"exhausted"}`)))
	require.NoError(t, client.SetReadDeadline(time.Now().Add(3*time.Second)))
	_, data, err := client.ReadMessage()
	require.NoError(t, err)
	var rejection struct {
		Type   string `json:"type"`
		Status int    `json:"status"`
	}
	require.NoError(t, common.Unmarshal(data, &rejection))
	assert.Equal(t, "error", rejection.Type)
	assert.Equal(t, http.StatusUnauthorized, rejection.Status)
	assert.Equal(t, int32(1), fixture.connections.Load())
	assert.Empty(t, received, "exhausted token must be rejected before contacting upstream")
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	assert.Equal(t, "ws-billing", logs[0].ModelName)
	assert.Equal(t, "ws-billing-next", logs[1].ModelName)
	assert.Equal(t, "responses-ws-billing-ws-0", logs[0].RequestId)
	assert.Equal(t, "responses-ws-billing-ws-2", logs[1].RequestId)
	for index, expectedQuota := range []int{1000, 2000} {
		assert.Equal(t, "handshake-session", logs[index].InboundSessionID)
		assert.Equal(t, expectedQuota, logs[index].Quota)
		assert.Equal(t, 1000, logs[index].PromptTokens)
		assert.Equal(t, 10, logs[index].CompletionTokens)
	}
	// Routing decisions are persisted per request: the first create selects a
	// channel, later creates on the same connection reuse it as a pin.
	for index, wantDecision := range []string{"attempt:channel_selected", "select:pinned_channel"} {
		var other struct {
			AdminInfo struct {
				RequestPolicy []struct {
					ChannelID int `json:"channel_id"`
					Decision  struct {
						Action string `json:"action"`
						Reason string `json:"reason"`
					} `json:"decision"`
				} `json:"request_policy"`
			} `json:"admin_info"`
		}
		require.NoError(t, common.UnmarshalJsonStr(logs[index].Other, &other))
		var decisions []string
		for _, event := range other.AdminInfo.RequestPolicy {
			assert.Equal(t, fixture.channel.Id, event.ChannelID)
			decisions = append(decisions, event.Decision.Action+":"+event.Decision.Reason)
		}
		assert.Contains(t, decisions, wantDecision, "request %d policy events: %v", index, decisions)
	}
	require.NoError(t, model.DB.First(token, token.Id).Error)
	require.NoError(t, model.DB.First(user, user.Id).Error)
	assert.Zero(t, token.RemainQuota)
	assert.Equal(t, 3000, token.UsedQuota)
	assert.Equal(t, 97000, user.Quota)
	assert.Equal(t, 3000, user.UsedQuota)
}

func TestResponsesWebSocketRejectsIncompatibleModelSwitches(t *testing.T) {
	const expression = `tier("base", p * 2)`
	var upstreamRequests atomic.Int32
	fixture := newResponsesWSBillingTest(t, expression, func(ws *websocket.Conn, r *http.Request) {
		assert.Equal(t, "/v1/gpt-4o/responses", r.URL.Path)
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
			id := upstreamRequests.Add(1)
			terminal := fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_%d","status":"completed","usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`, id)
			if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(terminal))) {
				return
			}
		}
	})
	channel := fixture.channel
	channel.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{
		Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/responses", UpstreamPath: "/v1/{model}/responses"}},
	}})
	require.NoError(t, model.DB.Model(channel).Updates(map[string]any{
		"type":           constant.ChannelTypeAdvancedCustom,
		"models":         "ws-billing,ws-other-route,ws-other-header,ws-denied",
		"model_mapping":  `{"ws-billing":"gpt-4o","ws-other-route":"gpt-4.1","ws-other-header":"gpt-4o","ws-denied":"gpt-4o"}`,
		"param_override": `{"operations":[{"mode":"set_header","path":"X-Upstream-Account","value":"other","conditions":[{"path":"original_model","mode":"full","value":"ws-other-header"}]}]}`,
		"settings":       channel.OtherSettings,
	}).Error)
	require.NoError(t, model.DB.Create(&[]model.Ability{
		{ChannelId: channel.Id, Model: "ws-other-route", Group: "default", Enabled: true},
		{ChannelId: channel.Id, Model: "ws-other-header", Group: "default", Enabled: true},
		{ChannelId: channel.Id, Model: "ws-denied", Group: "default", Enabled: true},
	}).Error)
	expressions, err := common.Marshal(map[string]string{
		"ws-billing": expression, "ws-other-route": expression, "ws-other-header": expression, "ws-denied": expression,
	})
	require.NoError(t, err)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"ws-billing":"tiered_expr","ws-other-route":"tiered_expr","ws-other-header":"tiered_expr","ws-denied":"tiered_expr"}`,
		"billing_setting.billing_expr": string(expressions),
	}))
	client := fixture.client
	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"first"}`)))
	require.Equal(t, "response.completed", readResponsesWSTestEvent(t, client)["type"])
	require.NoError(t, model.DB.First(fixture.token, fixture.token.Id).Error)
	fixture.token.ModelLimitsEnabled = true
	fixture.token.ModelLimits = "ws-billing,ws-other-route,ws-other-header"
	require.NoError(t, fixture.token.Update())

	for _, tc := range []struct {
		model   string
		status  int
		message string
	}{
		{model: "ws-other-route", status: http.StatusBadRequest, message: "requires a different upstream route"},
		{model: "ws-other-header", status: http.StatusBadRequest, message: "requires different upstream headers"},
		{model: "ws-denied", status: http.StatusForbidden, message: "not allowed to use model"},
	} {
		payload, err := common.Marshal(map[string]string{
			"type": "response.create", "model": tc.model, "input": "second", "previous_response_id": "resp_1",
		})
		require.NoError(t, err)
		require.NoError(t, client.WriteMessage(websocket.TextMessage, payload))
		rejection := readResponsesWSTestEvent(t, client)
		assert.Equal(t, "error", rejection["type"])
		assert.EqualValues(t, tc.status, rejection["status"])
		require.IsType(t, map[string]any{}, rejection["error"])
		assert.Contains(t, rejection["error"].(map[string]any)["message"], tc.message)
	}
	fixture.closeAndWait(t)
	assert.Equal(t, int32(1), upstreamRequests.Load())
	assert.Equal(t, int32(1), fixture.connections.Load())
	assertResponsesWSAccounting(t, fixture, []int{1000})
}

// Both transports must reach the same upstream target with the same
// credential placement and settle identically for every supported channel type.
func TestResponsesWebSocketDialsNativeResponsesChannelTypes(t *testing.T) {
	type upstreamTarget struct {
		Path, Authorization, QueryKey string
	}
	queryAuthRoute := dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
		IncomingPath: "/v1/responses", UpstreamPath: "/upstream/responses",
		Auth: &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeQuery, Name: "api_key", Value: "{api_key}"},
	}}}}
	bearer := func(key string) upstreamTarget {
		return upstreamTarget{Path: "/v1/responses", Authorization: "Bearer " + key}
	}
	for _, tc := range []struct {
		name          string
		channelType   int
		otherSettings dto.ChannelOtherSettings
		want          func(key string) upstreamTarget
	}{
		{name: "new api", channelType: constant.ChannelTypeNewAPI, want: bearer},
		{name: "sub2api", channelType: constant.ChannelTypeSub2API, want: bearer},
		{name: "advanced custom query auth", channelType: constant.ChannelTypeAdvancedCustom, otherSettings: queryAuthRoute, want: func(key string) upstreamTarget {
			return upstreamTarget{Path: "/upstream/responses", QueryKey: key}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const terminal = `{"type":"response.completed","response":{"id":"first","status":"completed","usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`
			targets := make(chan upstreamTarget, 2)
			observe := func(r *http.Request) {
				targets <- upstreamTarget{Path: r.URL.Path, Authorization: r.Header.Get("Authorization"), QueryKey: r.URL.Query().Get("api_key")}
			}
			fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, r *http.Request) {
				observe(r)
				if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
					return
				}
				if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(terminal))) {
					return
				}
				_, _, _ = ws.ReadMessage()
			})
			fixture.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
				observe(r)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", terminal)
			}
			fixture.channel.SetOtherSettings(tc.otherSettings)
			require.NoError(t, model.DB.Model(fixture.channel).Updates(map[string]any{"type": tc.channelType, "settings": fixture.channel.OtherSettings}).Error)

			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hi"}`)))
			assert.Equal(t, "response.completed", readResponsesWSTestEvent(t, fixture.client)["type"])
			assert.Equal(t, tc.want("upstream-first"), <-targets)

			request, err := http.NewRequest(http.MethodPost, fixture.gatewayURL+"/v1/responses", strings.NewReader(`{"model":"ws-billing","input":"hi","stream":true}`))
			require.NoError(t, err)
			request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
			request.Header.Set("Content-Type", "application/json")
			response, err := (&http.Client{Timeout: 3 * time.Second}).Do(request)
			require.NoError(t, err)
			body, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			assert.Equal(t, http.StatusOK, response.StatusCode)
			assert.Contains(t, string(body), terminal)
			select {
			case <-fixture.httpDone:
			case <-time.After(3 * time.Second):
				t.Fatal("HTTP request did not finish")
			}
			// The polling multi-key channel rotates to its second key for the HTTP request.
			assert.Equal(t, tc.want("upstream-second"), <-targets)
			fixture.closeAndWait(t)
			assertResponsesWSAccounting(t, fixture, []int{1000, 1000})
		})
	}
}

func TestResponsesWebSocketDisconnectSettlesDeliveredOutputOnce(t *testing.T) {
	fixture := newResponsesWSBillingTest(t, `tier("output", c * 2)`, func(ws *websocket.Conn, _ *http.Request) {
		if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
			return
		}
		for _, event := range []string{
			`{"type":"response.created","response":{"id":"partial","status":"in_progress"}}`,
			`{"type":"response.output_text.delta","delta":"hello"}`,
		} {
			if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(event))) {
				return
			}
		}
		_, _, _ = ws.ReadMessage()
	})
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hi","max_output_tokens":1}`)))
	assert.Equal(t, "response.created", readResponsesWSTestEvent(t, fixture.client)["type"])
	delta := readResponsesWSTestEvent(t, fixture.client)
	require.Equal(t, "response.output_text.delta", delta["type"])
	assert.Equal(t, "hello", delta["delta"])
	fixture.closeAndWait(t)
	assertResponsesWSAccounting(t, fixture, []int{1})
	keys, err := common.RDB.Keys(context.Background(), "perf:ws-billing:*").Result()
	require.NoError(t, err)
	assert.Empty(t, keys, "client cancellation must not affect model health")
}

func TestResponsesWebSocketCancelErrorDoesNotFinishActiveRequest(t *testing.T) {
	complete := make(chan struct{})
	defer close(complete)
	allowCreated := make(chan struct{}, 1)
	defer close(allowCreated)
	receivedCreate := make(chan struct{}, 1)
	fixture := newResponsesWSBillingTest(t, `tier("base", p * 2)`, func(ws *websocket.Conn, _ *http.Request) {
		_, create, err := ws.ReadMessage()
		if !assert.NoError(t, err) || !assert.Contains(t, string(create), `"type":"response.create"`) {
			return
		}
		receivedCreate <- struct{}{}
		<-allowCreated
		if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"active","status":"in_progress"}}`))) {
			return
		}
		_, cancel, err := ws.ReadMessage()
		if !assert.NoError(t, err) || !assert.JSONEq(t, `{"type":"response.cancel","response_id":"wrong"}`, string(cancel)) {
			return
		}
		if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"error","status":400,"error":{"type":"invalid_request_error","code":"response_not_found","message":"No such response"}}`))) {
			return
		}
		<-complete
		if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"active","status":"completed","usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`))) {
			return
		}
		_, _, _ = ws.ReadMessage()
	})
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hi"}`)))
	select {
	case <-receivedCreate:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream did not receive the initial request")
	}
	// Queue cancellation before the upstream accepts the response. The following
	// conflict is an acknowledgement that the client loop processed both frames.
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.cancel","response_id":"wrong"}`)))
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"before-acceptance"}`)))
	assert.Equal(t, float64(http.StatusConflict), readResponsesWSTestEvent(t, fixture.client)["status"])
	allowCreated <- struct{}{}
	assert.Equal(t, "response.created", readResponsesWSTestEvent(t, fixture.client)["type"])
	cancelError := readResponsesWSTestEvent(t, fixture.client)
	assert.Equal(t, "error", cancelError["type"])
	assert.Equal(t, float64(http.StatusBadRequest), cancelError["status"])
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"overlapping","stream_id":"other","event_id":"busy"}`)))
	conflict := readResponsesWSTestEvent(t, fixture.client)
	assert.Equal(t, "error", conflict["type"])
	assert.Equal(t, float64(http.StatusConflict), conflict["status"])
	assert.Equal(t, "other", conflict["stream_id"])
	assert.Equal(t, "busy", conflict["event_id"])
	complete <- struct{}{}
	assert.Equal(t, "response.completed", readResponsesWSTestEvent(t, fixture.client)["type"])
	fixture.closeAndWait(t)
	assertResponsesWSAccounting(t, fixture, []int{1000})
}

func TestResponsesWebSocketInterruptContinuesOnSameConnection(t *testing.T) {
	const interrupt = `{"type":"response.interrupt","response_id":"first","mode":"discard_partial_items"}`
	const accepted = `{"type":"response.interrupt.accepted","response_id":"first"}`
	const failed = `{"type":"response.interrupt.failed","response_id":"first","reason":"not_supported"}`
	const incomplete = `{"type":"response.incomplete","response":{"id":"first","status":"incomplete","incomplete_details":{"reason":"interrupted"},"usage":{"input_tokens":1000,"output_tokens":0,"total_tokens":1000}}}`
	const completed = `{"type":"response.completed","response":{"id":"first","status":"completed","usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`
	for _, tc := range []struct {
		name   string
		events []string
	}{
		{name: "acknowledgement before terminal", events: []string{accepted, incomplete}},
		{name: "acknowledgement after terminal", events: []string{incomplete, accepted}},
		{name: "upstream refuses interrupt", events: []string{failed, completed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, _ *http.Request) {
				if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
					return
				}
				if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"first","status":"in_progress"}}`))) {
					return
				}
				_, control, err := ws.ReadMessage()
				if !assert.NoError(t, err) || !assert.JSONEq(t, interrupt, string(control)) {
					return
				}
				for _, event := range tc.events {
					if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(event))) {
						return
					}
				}
				_, followUp, err := ws.ReadMessage()
				if !assert.NoError(t, err) {
					return
				}
				var create map[string]any
				if !assert.NoError(t, common.Unmarshal(followUp, &create)) {
					return
				}
				assert.Equal(t, "response.create", create["type"])
				assert.Equal(t, "first", create["previous_response_id"])
				for _, event := range []string{
					`{"type":"response.created","response":{"id":"second","status":"in_progress"}}`,
					accepted,
					`{"type":"response.completed","response":{"id":"second","status":"completed","usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`,
				} {
					if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(event))) {
						return
					}
				}
				_, extra, err := ws.ReadMessage()
				assert.Error(t, err, "unexpected upstream control frame: %s", extra)
			})
			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hi"}`)))
			require.Equal(t, "response.created", readResponsesWSTestEvent(t, fixture.client)["type"])
			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.interrupt","response_id":"first","mode":"invalid"}`)))
			assert.Equal(t, float64(http.StatusBadRequest), readResponsesWSTestEvent(t, fixture.client)["status"])
			for _, frame := range []string{
				`{"type":"response.interrupt","response_id":"unknown","mode":"discard_partial_items"}`,
				`{"type":"response.interrupt","response_id":"first","mode":"discard_partial_items","stream_id":"other"}`,
				interrupt,
				interrupt,
			} {
				require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(frame)))
			}
			for _, event := range tc.events {
				actual, err := common.Marshal(readResponsesWSTestEvent(t, fixture.client))
				require.NoError(t, err)
				assert.JSONEq(t, event, string(actual))
			}
			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(interrupt)))
			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"continue","previous_response_id":"first"}`)))
			require.Equal(t, "response.created", readResponsesWSTestEvent(t, fixture.client)["type"])
			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(interrupt)))
			require.Equal(t, "response.completed", readResponsesWSTestEvent(t, fixture.client)["type"])
			fixture.closeAndWait(t)
			assert.EqualValues(t, 1, fixture.connections.Load())
			assertResponsesWSAccounting(t, fixture, []int{1000, 1000})
		})
	}
}

func TestResponsesWebSocketInitialUpstreamRejectionRefundsReservation(t *testing.T) {
	previousErrorLog := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = previousErrorLog })

	for _, tc := range []struct {
		name, upstream, wantType, wantMessage, wantCode string
		cpr                                             bool
		status                                          int
	}{
		{name: "CPR rejection", cpr: true, upstream: `{"type":"error","response_id":"rejected","status":429,"headers":{"x-request-id":"upstream-error","x-gateway-request-id":"gateway-error","authorization":"excluded-field"},"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"Please retry later"}}`, status: http.StatusTooManyRequests, wantType: "rate_limit_error", wantMessage: "Please retry later", wantCode: "rate_limit_exceeded"},
		{name: "structured error", upstream: `{"type":"error","response_id":"rejected","status":400,"error":{"type":"invalid_request_error","code":"invalid_input","message":"Invalid input"}}`, status: http.StatusBadRequest, wantType: "invalid_request_error", wantMessage: "Invalid input", wantCode: "invalid_input"},
		// A frame without an error object is still reported as a request error.
		{name: "bare error", upstream: `{"type":"error","status":500,"message":"upstream rejected"}`, status: http.StatusInternalServerError, wantType: "invalid_request_error", wantMessage: "upstream rejected", wantCode: "unknown_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			preConsumed := make(chan int, 1)
			tokenID := make(chan int, 1)
			// Pre-consume no longer estimates completion tokens, so an output-priced expression reserves nothing to refund.
			fixture := newResponsesWSFixture(t, tc.cpr, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, _ *http.Request) {
				if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
					return
				}
				var token model.Token
				if !assert.NoError(t, model.DB.First(&token, <-tokenID).Error) {
					return
				}
				preConsumed <- token.RemainQuota
				if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(tc.upstream))) {
					return
				}
				_, _, _ = ws.ReadMessage()
			})
			if tc.cpr {
				fixture.configureCPR(t)
			}
			tokenID <- fixture.token.Id
			// Refund is asynchronous. Observe committed token writes instead of waiting
			// a fixed delay or returning while its worker still uses the test database.
			updates := make(chan struct{}, 4)
			require.NoError(t, model.DB.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("responses-ws-refund", func(tx *gorm.DB) {
				if tx.Error == nil && tx.Statement.Table == "tokens" {
					select {
					case updates <- struct{}{}:
					default:
					}
				}
			}))
			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hi","max_output_tokens":10}`)))
			rejection := readResponsesWSTestEvent(t, fixture.client)
			assert.Equal(t, "error", rejection["type"])
			assert.Equal(t, float64(tc.status), rejection["status"])
			rejectionError, _ := rejection["error"].(map[string]any)
			assert.Equal(t, tc.wantType, rejectionError["type"])
			assert.Equal(t, tc.wantMessage, rejectionError["message"])
			assert.Equal(t, 2000, <-preConsumed, "the rejected request reserved quota before contacting upstream")
			deadline := time.NewTimer(3 * time.Second)
			defer deadline.Stop()
			for {
				require.NoError(t, model.DB.First(fixture.token, fixture.token.Id).Error)
				if fixture.token.RemainQuota == 3000 {
					break
				}
				select {
				case <-updates:
				case <-deadline.C:
					t.Fatal("initial rejection did not refund the token reservation")
				}
			}
			fixture.closeAndWait(t)
			assertResponsesWSAccounting(t, fixture, nil)
			var failures []model.Log
			require.NoError(t, model.LOG_DB.Where("type = ? AND token_id = ?", model.LogTypeError, fixture.token.Id).Find(&failures).Error)
			require.Len(t, failures, 1)
			assert.Equal(t, fixture.channel.Id, failures[0].ChannelId)
			assert.Equal(t, "responses-ws-billing-ws-0", failures[0].RequestId)
			assert.Equal(t, "handshake-session", failures[0].InboundSessionID)
			assert.Equal(t, "ws-billing", failures[0].ModelName)
			assert.Equal(t, "default", failures[0].Group)
			assert.True(t, failures[0].IsStream)
			assert.Contains(t, failures[0].Content, tc.wantMessage)
			assert.Equal(t, tc.wantCode, gjson.Get(failures[0].Other, "error_code").String())
			assert.EqualValues(t, tc.status, gjson.Get(failures[0].Other, "status_code").Int())
			record := gjson.Parse(failures[0].Other)
			assert.True(t, record.Get("timing.first_event_ms").Exists())
			assert.False(t, record.Get("timing.first_output_wait_ms").Exists())
			if tc.cpr {
				attempt := record.Get("admin_info.timing.attempts.0")
				assert.Equal(t, "gateway-error", attempt.Get("gateway_request_id").Str)
				assert.Equal(t, "upstream-error", attempt.Get("upstream_request_id").Str)
				assert.Equal(t, "rejected", attempt.Get("response_id").Str)
				assert.NotContains(t, failures[0].Other, "excluded-field")
				assert.NotContains(t, record.Get("timing").Raw, "gateway-error")
			}
		})
	}
}

func TestResponsesNoChannelWritesErrorLog(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousErrorLog := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = previousErrorLog })

	fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(*websocket.Conn, *http.Request) {})
	request, err := http.NewRequest(http.MethodPost, fixture.gatewayURL+"/v1/responses", strings.NewReader(`{"model":"unavailable","input":"hello"}`))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
	request.Header.Set("X-Session-Id", "http-session")
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 3 * time.Second}).Do(request)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	assert.Equal(t, http.StatusNotFound, response.StatusCode)
	httpRequestID := response.Header.Get(common.RequestIdKey)
	require.True(t, strings.HasPrefix(httpRequestID, "newapi_"))

	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"unavailable","input":"hello"}`)))
	assert.Equal(t, float64(http.StatusNotFound), readResponsesWSTestEvent(t, fixture.client)["status"])
	fixture.closeAndWait(t)
	assert.Zero(t, fixture.connections.Load())

	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("token_id = ?", fixture.token.Id).Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	for i, requestID := range []string{httpRequestID, "responses-ws-billing-ws-0"} {
		assert.Equal(t, []string{"http-session", "handshake-session"}[i], logs[i].InboundSessionID)
		assert.Equal(t, model.LogTypeError, logs[i].Type)
		assert.Equal(t, fixture.user.Id, logs[i].UserId)
		assert.Equal(t, requestID, logs[i].RequestId)
		assert.Zero(t, logs[i].ChannelId)
		assert.Equal(t, i == 1, logs[i].IsStream)
		assert.Equal(t, "unavailable", logs[i].ModelName)
		assert.Equal(t, "default", logs[i].Group)
		assert.Equal(t, "/v1/responses", gjson.Get(logs[i].Other, "request_path").String())
		assert.Equal(t, "model_not_found", gjson.Get(logs[i].Other, "error_code").String())
		assert.EqualValues(t, http.StatusNotFound, gjson.Get(logs[i].Other, "status_code").Int())
	}
}

func TestResponsesWebSocketChannelRequestFilters(t *testing.T) {
	require.NoError(t, i18n.Init())
	allowed := dto.ChannelSettings{
		ResponsesWebSocketEnabled: true, RequestTypes: []string{"websocket"},
		UAFilterMode: "allowlist", UAKeywords: []string{"Mobile", "STUDIO"},
	}
	wrongType := allowed
	wrongType.RequestTypes = []string{"sync", "sse"}
	wrongUA := allowed
	wrongUA.UAFilterMode = "denylist"
	for _, tc := range []struct {
		name             string
		initial, updated dto.ChannelSettings
		bound            bool
	}{
		{"HTTP only", wrongType, dto.ChannelSettings{}, false},
		{"denylisted handshake UA", wrongUA, dto.ChannelSettings{}, false},
		{"bound type disabled", allowed, wrongType, true},
		{"bound UA denied", allowed, wrongUA, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var creates atomic.Int32
			fixture := newResponsesWSFixtureForClient(t, false, "Acme-Studio/2.1", `tier("request", fixed(0.002))`, func(ws *websocket.Conn, _ *http.Request) {
				for {
					if _, _, err := ws.ReadMessage(); err != nil {
						return
					}
					id := creates.Add(1)
					done := fmt.Sprintf(`{"type":"response.completed","response":{"id":"r%d","status":"completed","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`, id)
					if err := ws.WriteMessage(websocket.TextMessage, []byte(done)); err != nil {
						return
					}
				}
			})
			save := func(settings dto.ChannelSettings) {
				t.Helper()
				fixture.channel.SetSetting(settings)
				require.NoError(t, fixture.channel.ValidateSettings())
				require.NoError(t, model.DB.Model(fixture.channel).Update("setting", fixture.channel.Setting).Error)
			}
			save(tc.initial)
			// The public upgrade determines transport even though the per-turn
			// middleware receives a synthetic POST and this body says stream=false.
			payload := []byte(`{"type":"response.create","model":"ws-billing","input":"hello","stream":false}`)
			status := http.StatusServiceUnavailable
			var charges []int
			if tc.bound {
				require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, payload))
				require.Equal(t, "response.completed", readResponsesWSTestEvent(t, fixture.client)["type"])
				save(tc.updated)
				status = http.StatusForbidden
				charges = []int{1000}
			}
			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, payload))
			event := readResponsesWSTestEvent(t, fixture.client)
			require.Equal(t, "error", event["type"], "%v", event)
			assert.EqualValues(t, status, event["status"])
			fixture.closeAndWait(t)
			assert.EqualValues(t, len(charges), fixture.connections.Load())
			assert.EqualValues(t, len(charges), creates.Load())
			assertResponsesWSAccounting(t, fixture, charges)
		})
	}
}

func TestResponsesWebSocketRequiredChannels(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, useCache := range []bool{false, true} {
		t.Run(fmt.Sprintf("memory-cache=%t", useCache), func(t *testing.T) {
			const completed = `{"id":"resp_test","object":"response","status":"completed","usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`
			fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0))`, func(ws *websocket.Conn, _ *http.Request) {
				if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
					return
				}
				assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":`+completed+`}`)))
				_, _, _ = ws.ReadMessage()
			})
			common.MemoryCacheEnabled = useCache
			previousErrorLog := constant.ErrorLogEnabled
			constant.ErrorLogEnabled = true
			t.Cleanup(func() { constant.ErrorLogEnabled = previousErrorLog })
			require.NoError(t, model.DB.Model(fixture.user).Update("role", common.RoleAdminUser).Error)
			fixture.channel.SetSetting(dto.ChannelSettings{
				ResponsesWebSocketEnabled:  true,
				ResponsesWebSocketRequired: true,
			})
			require.NoError(t, model.DB.Model(fixture.channel).Update("setting", fixture.channel.Setting).Error)
			if useCache {
				model.InitChannelCache()
			}
			var httpRequests atomic.Int32
			fixture.httpUpstream = func(w http.ResponseWriter, _ *http.Request) {
				httpRequests.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, completed)
			}
			doHTTP := func(token, body string, status int) {
				t.Helper()
				request, err := http.NewRequest(http.MethodPost, fixture.gatewayURL+"/v1/responses", strings.NewReader(body))
				require.NoError(t, err)
				request.Header.Set("Authorization", "Bearer sk-"+token)
				request.Header.Set("Content-Type", "application/json")
				response, err := (&http.Client{Timeout: 3 * time.Second}).Do(request)
				require.NoError(t, err)
				payload, err := io.ReadAll(response.Body)
				require.NoError(t, err)
				require.NoError(t, response.Body.Close())
				require.Equal(t, status, response.StatusCode, string(payload))
				if status == http.StatusUpgradeRequired {
					assert.Equal(t, "websocket", response.Header.Get("Upgrade"))
					assert.NotEmpty(t, response.Header.Get(common.RequestIdKey))
					assert.Equal(t, "responses_websocket_required", gjson.GetBytes(payload, "error.code").String())
					assert.Equal(t, "responses_websocket_required（请开启WebSocket）", gjson.GetBytes(payload, "error.message").String())
				}
			}
			const body = `{"model":"ws-billing","input":"hello"}`
			doHTTP(fixture.token.Key, body, http.StatusUpgradeRequired)

			fallback := &model.Channel{
				Name: "responses-http-fallback", Key: "http-test", Status: common.ChannelStatusEnabled,
				Type: constant.ChannelTypeOpenAI, Group: "default", Models: "ws-billing", BaseURL: fixture.channel.BaseURL,
			}
			require.NoError(t, model.DB.Create(fallback).Error)
			require.NoError(t, model.DB.Create(&model.Ability{ChannelId: fallback.Id, Model: "ws-billing", Group: "default", Enabled: true}).Error)
			t.Cleanup(func() {
				require.NoError(t, model.DB.Where("channel_id = ?", fallback.Id).Delete(&model.Ability{}).Error)
				require.NoError(t, model.DB.Delete(fallback).Error)
			})
			if useCache {
				model.InitChannelCache()
			}
			doHTTP(fmt.Sprintf("%s-%d", fixture.token.Key, fixture.channel.Id), `{"model":"ws-billing","input":"hello","stream":true}`, http.StatusUpgradeRequired)
			assert.Zero(t, httpRequests.Load())
			doHTTP(fixture.token.Key, body, http.StatusOK)
			select {
			case <-fixture.httpDone:
			case <-time.After(3 * time.Second):
				t.Fatal("HTTP request did not finish")
			}
			assert.EqualValues(t, 1, httpRequests.Load())

			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hello"}`)))
			require.Equal(t, "response.completed", readResponsesWSTestEvent(t, fixture.client)["type"])
			fixture.closeAndWait(t)
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("token_id = ? AND type = ?", fixture.token.Id, model.LogTypeConsume).Order("id").Find(&logs).Error)
			require.Len(t, logs, 2)
			assert.Equal(t, fallback.Id, logs[0].ChannelId)
			assert.Equal(t, fixture.channel.Id, logs[1].ChannelId)

			var denied []model.Log
			require.NoError(t, model.LOG_DB.Where("token_id = ? AND type = ?", fixture.token.Id, model.LogTypeError).Order("id").Find(&denied).Error)
			require.Len(t, denied, 2)
			assert.Zero(t, denied[0].ChannelId)
			assert.Equal(t, fixture.channel.Id, denied[1].ChannelId)
		})
	}
}

func TestClaudeResponsesFailureFixedPrice(t *testing.T) {
	for _, tc := range []struct {
		name   string
		output bool
		quotas []int
	}{
		{name: "refund after creation"},
		{name: "charge once after output", output: true, quotas: []int{1000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, nil)
			require.NoError(t, model.DB.Model(fixture.channel).Update("type", constant.ChannelTypeAnthropic).Error)
			var attempts atomic.Int32
			fixture.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				var token model.Token
				if assert.NoError(t, model.DB.First(&token, fixture.token.Id).Error) {
					assert.Equal(t, 2000, token.RemainQuota, "the fixed price is reserved before the request")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, `data: {"type":"message_start","message":{"id":"m1","model":"claude-test","usage":{"input_tokens":12,"output_tokens":1}}}`+"\n\n")
				if tc.output {
					_, _ = fmt.Fprint(w, `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"hello"}}`+"\n\n")
				}
				_, _ = fmt.Fprint(w, `data: {"type":"error","error":{"type":"overloaded_error","message":"dial tcp backend.test:8080: i/o timeout"}}`+"\n\n")
			}
			request, err := http.NewRequest(http.MethodPost, fixture.gatewayURL+"/v1/responses", strings.NewReader(`{"model":"ws-billing","input":"hello","stream":true}`))
			require.NoError(t, err)
			request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
			request.Header.Set("Content-Type", "application/json")
			response, err := (&http.Client{Timeout: 3 * time.Second}).Do(request)
			require.NoError(t, err)
			body, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			require.Equal(t, http.StatusOK, response.StatusCode, string(body))
			assert.Equal(t, int32(1), attempts.Load())
			assert.Equal(t, 1, strings.Count(string(body), "event: error\n"))
			assert.Equal(t, 1, strings.Count(string(body), "event: response.failed\n"))
			assert.NotContains(t, string(body), "[DONE]")
			assert.NotContains(t, string(body), "backend.test")
			assert.Equal(t, 2, strings.Count(string(body), "Network connection failed or server not responding"))
			if tc.output {
				var log model.Log
				require.NoError(t, model.LOG_DB.Where("token_id = ? AND type = ?", fixture.token.Id, model.LogTypeConsume).Take(&log).Error)
				assert.NotContains(t, log.Other, "backend.test")
				assert.Contains(t, log.Other, "Network connection failed or server not responding")
			} else {
				// Refund runs asynchronously and restores the token after the wallet.
				require.EventuallyWithT(t, func(check *assert.CollectT) {
					var token model.Token
					require.NoError(check, model.DB.First(&token, fixture.token.Id).Error)
					assert.Equal(check, 3000, token.RemainQuota)
				}, 3*time.Second, 10*time.Millisecond)
			}
			assertResponsesWSAccounting(t, fixture, tc.quotas)
		})
	}
}

func TestResponsesHTTPUpstreamFailureWritesOneErrorLog(t *testing.T) {
	previousErrorLog, previousRetryTimes := constant.ErrorLogEnabled, common.RetryTimes
	constant.ErrorLogEnabled, common.RetryTimes = true, 0
	t.Cleanup(func() { constant.ErrorLogEnabled, common.RetryTimes = previousErrorLog, previousRetryTimes })

	fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0))`, func(*websocket.Conn, *http.Request) {})
	fixture.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = fmt.Fprintf(w, `{"error":{"message":%q,"type":"server_error","code":"upstream_failed"}}`, "upstream "+fixture.channel.GetBaseURL()+"/v1/responses?token=private-token")
	}
	request, err := http.NewRequest(http.MethodPost, fixture.gatewayURL+"/v1/responses", strings.NewReader(`{"model":"ws-billing","input":"hello"}`))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 3 * time.Second}).Do(request)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	assert.Equal(t, http.StatusBadGateway, response.StatusCode)
	select {
	case <-fixture.httpDone:
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP relay did not finish")
	}
	fixture.closeAndWait(t)

	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("token_id = ?", fixture.token.Id).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, model.LogTypeError, logs[0].Type)
	assert.Equal(t, fixture.channel.Id, logs[0].ChannelId)
	assert.Equal(t, "responses-http-billing", logs[0].RequestId)
	assert.Equal(t, "upstream_failed", gjson.Get(logs[0].Other, "error_code").String())
	assert.NotContains(t, logs[0].Content, fixture.channel.GetBaseURL())
	assert.NotContains(t, logs[0].Content, "private-token")
}

func TestResponsesStreamOutcomesPreserveAccounting(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, transport := range []string{"websocket", "http-sse"} {
		for _, tc := range []struct {
			name, expression, terminal string
			// sseTerminal is the flat error envelope used by the Responses SSE
			// protocol; the WebSocket protocol nests the error instead.
			sseTerminal string
			delta       bool
			failed      bool
			ignored     bool
		}{
			{name: "failed-null-fixed", expression: `tier("request", fixed(0.002))`, terminal: `{"type":"response.failed","response":{"id":"first","status":"failed","usage":null,"error":{"code":"server_error","message":"sensitive upstream detail"}}}`, failed: true},
			{name: "failed-missing-fixed", expression: `tier("request", fixed(0.002))`, terminal: `{"type":"response.failed","response":{"id":"first","status":"failed"}}`, failed: true},
			{name: "failed-actual-usage", expression: `tier("input", p * 2)`, terminal: `{"type":"response.failed","response":{"id":"first","status":"failed","usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`, failed: true},
			{name: "failed-estimated-output", expression: `tier("output", c * 2000)`, terminal: `{"type":"response.failed","response":{"id":"first","status":"failed","usage":null}}`, delta: true, failed: true},
			{name: "error-after-created", expression: `tier("request", fixed(0.002))`, terminal: `{"type":"error","status":500,"error":{"type":"server_error","code":"server_error","message":"Internal server error"}}`, sseTerminal: `{"type":"error","code":"server_error","message":"Internal server error","param":null,"sequence_number":2}`, failed: true},
			{name: "business-error-after-created", expression: `tier("request", fixed(0.002))`, terminal: `{"type":"error","status":400,"error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"Input too long"}}`, sseTerminal: `{"type":"error","code":"context_length_exceeded","message":"Input too long","param":null,"sequence_number":2}`, failed: true, ignored: true},
			{name: "completed-at-output-limit", expression: `tier("request", fixed(0.002))`, terminal: `{"type":"response.incomplete","response":{"id":"first","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":1000,"output_tokens":1,"total_tokens":1001}}}`},
			{name: "completed-zero-fixed", expression: `tier("request", fixed(0.002))`, terminal: `{"type":"response.completed","response":{"id":"first","status":"completed","usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}}`},
		} {
			t.Run(transport+"/"+tc.name, func(t *testing.T) {
				events := []string{`{"type":"response.created","response":{"id":"first","status":"in_progress"}}`}
				if tc.delta {
					events = append(events, `{"type":"response.output_text.delta","delta":"hello"}`)
				}
				terminal := tc.terminal
				if transport == "http-sse" && tc.sseTerminal != "" {
					terminal = tc.sseTerminal
				}
				events = append(events, terminal)
				fixture := newResponsesWSBillingTest(t, tc.expression, func(ws *websocket.Conn, _ *http.Request) {
					for turn := 0; ; turn++ {
						_, request, err := ws.ReadMessage()
						if err != nil {
							return
						}
						var body map[string]any
						if !assert.NoError(t, common.Unmarshal(request, &body)) {
							return
						}
						assert.Equal(t, "planner", body["stream_id"])
						assert.Equal(t, "gpt-4o", body["model"])
						output := events
						if transport == "http-sse" || turn > 0 {
							output = []string{`{"type":"response.completed","stream_id":"planner","response":{"id":"second","status":"completed","usage":{"input_tokens":1000,"output_tokens":1,"total_tokens":1001}}}`}
						}
						for _, event := range output {
							if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(event))) {
								return
							}
						}
					}
				}, events...)
				setting.ModelRequestRateLimitEnabled = true
				setting.ModelRequestRateLimitDurationMinutes = 1
				setting.ModelRequestRateLimitSuccessCount = 1
				setting.ModelRequestRateLimitCount = 0
				if transport == "http-sse" {
					request, err := http.NewRequest(http.MethodPost, fixture.gatewayURL+"/v1/responses", strings.NewReader(`{"model":"ws-billing","input":"hi","stream":true,"max_output_tokens":1}`))
					require.NoError(t, err)
					request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
					request.Header.Set("Content-Type", "application/json")
					response, err := (&http.Client{Timeout: 3 * time.Second}).Do(request)
					require.NoError(t, err)
					body, err := io.ReadAll(response.Body)
					require.NoError(t, err)
					require.NoError(t, response.Body.Close())
					assert.Equal(t, http.StatusOK, response.StatusCode)
					assert.Contains(t, string(body), terminal)
				} else {
					require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","stream_id":"planner","model":"ws-billing","input":"hi","max_output_tokens":1}`)))
					for _, expected := range events {
						actual, err := common.Marshal(readResponsesWSTestEvent(t, fixture.client))
						require.NoError(t, err)
						assert.JSONEq(t, expected, string(actual), "upstream frames must be delivered once and unchanged")
					}
				}
				quotas := []int{1000}
				if tc.failed {
					// The first terminal must complete settlement and middleware before
					// admitting this immediately following request.
					require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","stream_id":"planner","model":"ws-billing","input":"next","max_output_tokens":1}`)))
					assert.Equal(t, "response.completed", readResponsesWSTestEvent(t, fixture.client)["type"])
					quotas = append(quotas, 1000)
				}
				require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","event_id":"limited","stream_id":"planner","model":"ws-billing","input":"limited"}`)))
				limited := readResponsesWSTestEvent(t, fixture.client)
				assert.Equal(t, float64(http.StatusTooManyRequests), limited["status"])
				assert.Equal(t, "planner", limited["stream_id"])
				assert.Equal(t, "limited", limited["event_id"])
				fixture.closeAndWait(t)
				assertResponsesWSAccounting(t, fixture, quotas)
				var logs []model.Log
				require.NoError(t, model.LOG_DB.Where("token_id = ? AND type = ?", fixture.token.Id, model.LogTypeConsume).Order("id").Find(&logs).Error)
				require.Len(t, logs, len(quotas))
				var other map[string]any
				require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &other))
				stream := other["stream_status"].(map[string]any)
				if tc.failed {
					assert.Equal(t, "error", stream["status"])
					assert.Equal(t, "failed", stream["response_status"])
				} else {
					assert.Equal(t, "ok", stream["status"])
					if tc.name == "completed-at-output-limit" {
						assert.Equal(t, "incomplete", stream["response_status"])
					} else {
						assert.Equal(t, "completed", stream["response_status"])
					}
				}
				assert.NotContains(t, logs[0].Other, "sensitive upstream detail")
				expectedRequests := int64(len(quotas))
				if tc.ignored {
					expectedRequests--
				}
				requests, successes := waitPerfCounters(t, expectedRequests)
				assert.Equal(t, expectedRequests, requests)
				assert.Equal(t, int64(1), successes)
			})
		}
	}
}

func TestResponsesHTTPHealthCountsFinalResult(t *testing.T) {
	for _, tc := range []struct {
		name, code                     string
		firstStatus, finalStatus       int
		attempts                       int64
		ignored, requireWebSocketRetry bool
	}{
		{"business rejection", "context_length_exceeded", 400, 400, 1, true, false},
		{"credentials rejected as 400", "invalid_api_key", 400, 400, 1, false, false},
		{"retry succeeds", "server_error", 500, 200, 2, false, false},
		{"retry excludes WebSocket-only channel", "server_error", 500, 426, 1, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(*websocket.Conn, *http.Request) {})
			oldRetries := common.RetryTimes
			common.RetryTimes = 1
			t.Cleanup(func() { common.RetryTimes = oldRetries })
			var attempts atomic.Int64
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if attempts.Add(1) == 1 {
					if tc.requireWebSocketRetry {
						channel := &model.Channel{}
						channel.SetSetting(dto.ChannelSettings{
							ResponsesWebSocketEnabled:  true,
							ResponsesWebSocketRequired: true,
						})
						assert.NoError(t, model.DB.Model(fixture.channel).Update("setting", channel.Setting).Error)
					}
					w.WriteHeader(tc.firstStatus)
					_, _ = fmt.Fprintf(w, `{"error":{"type":"%s","code":"%s","message":"test rejection"}}`, tc.code, tc.code)
					return
				}
				_, _ = fmt.Fprint(w, `{"id":"completed","status":"completed","usage":{"input_tokens":1000,"output_tokens":1,"total_tokens":1001}}`)
			}))
			t.Cleanup(upstream.Close)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "responses-ws-upstream").Update("base_url", upstream.URL).Error)
			request, err := http.NewRequest(http.MethodPost, fixture.gatewayURL+"/v1/responses", strings.NewReader(`{"model":"ws-billing","input":"hello"}`))
			require.NoError(t, err)
			request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
			request.Header.Set("Content-Type", "application/json")
			response, err := http.DefaultClient.Do(request)
			require.NoError(t, err)
			payload, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			select {
			case <-fixture.httpDone:
			case <-time.After(3 * time.Second):
				t.Fatal("HTTP request did not finish")
			}
			fixture.closeAndWait(t)
			assert.Equal(t, tc.attempts, attempts.Load())
			assert.Equal(t, tc.finalStatus, response.StatusCode)
			if tc.requireWebSocketRetry {
				assert.Equal(t, "responses_websocket_required（请开启WebSocket）", gjson.GetBytes(payload, "error.message").String())
			}
			if tc.ignored {
				keys, err := common.RDB.Keys(context.Background(), "perf:ws-billing:*").Result()
				require.NoError(t, err)
				assert.Empty(t, keys)
				return
			}
			requests, successes := waitPerfCounters(t, 1)
			assert.Equal(t, int64(1), requests)
			if tc.finalStatus == http.StatusOK {
				assert.Equal(t, int64(1), successes)
			} else {
				assert.Zero(t, successes)
			}
		})
	}
}

func TestResponsesWebSocketLocalErrorsKeepStreamIdentity(t *testing.T) {
	fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(*websocket.Conn, *http.Request) {
		t.Error("local rejection reached upstream")
	})
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","event_id":"invalid","stream_id":"planner","model":"ws-billing","max_output_tokens":18446744073709551615}`)))
	invalid := readResponsesWSTestEvent(t, fixture.client)
	assert.Equal(t, float64(http.StatusBadRequest), invalid["status"])
	assert.Equal(t, "planner", invalid["stream_id"])
	assert.Equal(t, "invalid", invalid["event_id"])
	fixture.token.Status = common.TokenStatusDisabled
	require.NoError(t, fixture.token.SelectUpdate())
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","event_id":"revoked","stream_id":"planner","model":"ws-billing","input":"hi"}`)))
	revoked := readResponsesWSTestEvent(t, fixture.client)
	assert.Equal(t, float64(http.StatusUnauthorized), revoked["status"])
	assert.Equal(t, "planner", revoked["stream_id"])
	assert.Equal(t, "revoked", revoked["event_id"])
	fixture.closeAndWait(t)
	assertResponsesWSAccounting(t, fixture, nil)
}

func TestResponsesWebSocketAmbiguousControlErrorClosesAndSettlesOnce(t *testing.T) {
	const terminal = `{"type":"error","status":500,"error":{"type":"server_error","code":"server_error","message":"Internal server error"}}`
	fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, _ *http.Request) {
		if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
			return
		}
		if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"active","status":"in_progress"}}`))) {
			return
		}
		_, cancel, err := ws.ReadMessage()
		if !assert.NoError(t, err) {
			return
		}
		assert.Contains(t, string(cancel), `"type":"response.cancel"`)
		if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(terminal))) {
			return
		}
		_, _, _ = ws.ReadMessage()
	})
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hi"}`)))
	assert.Equal(t, "response.created", readResponsesWSTestEvent(t, fixture.client)["type"])
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.cancel","response_id":"active"}`)))
	body, err := common.Marshal(readResponsesWSTestEvent(t, fixture.client))
	require.NoError(t, err)
	assert.JSONEq(t, terminal, string(body))
	_, _, err = fixture.client.ReadMessage()
	// A dropped socket would read as a synthetic 1006; 1011 is the gateway's frame.
	var closeErr *websocket.CloseError
	require.ErrorAs(t, err, &closeErr, "an unattributed error must close the connection instead of remaining busy")
	assert.Equal(t, websocket.CloseInternalServerErr, closeErr.Code)
	fixture.closeAndWait(t)
	assertResponsesWSAccounting(t, fixture, []int{1000})
}

// Every way a session ends sends the client a close frame whose code says
// why. A dropped socket would read as a synthetic 1006 close error, so a
// received 1000, 1001, 1008 or 1011 proves the gateway sent the frame.
func TestResponsesWebSocketCloseCodes(t *testing.T) {
	require.NoError(t, i18n.Init())
	const (
		created   = `{"type":"response.created","response":{"id":"active","status":"in_progress"}}`
		delta     = `{"type":"response.output_text.delta","delta":"hello"}`
		completed = `{"type":"response.completed","response":{"id":"active","status":"completed","usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`
	)
	for _, tc := range []struct {
		name   string
		events []string // upstream events after the create, all relayed
		// After the events, and after the client read them with waitClient,
		// upstream sends upstreamClose or drops the socket. Otherwise it reads
		// until the gateway closes the connection.
		upstreamClose    int
		drop, waitClient bool
		timeout          bool
		end              func(*testing.T, *responsesWSBillingTest)
		code             int
		reason           string
		upstreamCode     int // the close code upstream receives, when checked
	}{
		{name: "upstream closes after completion", events: []string{completed}, upstreamClose: websocket.CloseNormalClosure, code: websocket.CloseNormalClosure, reason: "upstream connection closed"},
		{name: "idle upstream goes away", events: []string{completed}, waitClient: true, upstreamClose: websocket.CloseGoingAway, code: websocket.CloseGoingAway, reason: "upstream connection closed"},
		{name: "idle upstream drops", events: []string{completed}, waitClient: true, drop: true, code: websocket.CloseInternalServerErr, reason: "upstream connection closed"},
		// A normal upstream close still truncates the active response.
		{name: "upstream closes mid-response", events: []string{created, delta}, upstreamClose: websocket.CloseNormalClosure, code: websocket.CloseInternalServerErr, reason: "upstream connection closed"},
		{name: "upstream drops mid-response", events: []string{created, delta}, drop: true, code: websocket.CloseInternalServerErr, reason: "upstream connection closed"},
		{name: "upstream response times out", events: []string{created}, timeout: true, code: websocket.CloseInternalServerErr, reason: "upstream response timed out", upstreamCode: websocket.CloseInternalServerErr},
		{name: "client closes", events: []string{completed}, end: func(t *testing.T, fixture *responsesWSBillingTest) {
			require.NoError(t, fixture.client.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second)))
		}, code: websocket.CloseNormalClosure, upstreamCode: websocket.CloseNormalClosure},
		{name: "channel disabled", events: []string{completed}, end: func(t *testing.T, fixture *responsesWSBillingTest) {
			require.Equal(t, 1, service.CloseActiveWebSocketsForChannel(fixture.channel.Id, service.ChannelDisabledCloseReason))
		}, code: websocket.ClosePolicyViolation, reason: service.ChannelDisabledCloseReason, upstreamCode: websocket.ClosePolicyViolation},
		{name: "token revoked", events: []string{completed}, end: func(t *testing.T, fixture *responsesWSBillingTest) {
			fixture.token.Status = common.TokenStatusDisabled
			require.NoError(t, fixture.token.SelectUpdate())
			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"again"}`)))
			assert.Equal(t, float64(http.StatusUnauthorized), readResponsesWSTestEvent(t, fixture.client)["status"])
		}, code: websocket.ClosePolicyViolation, upstreamCode: websocket.ClosePolicyViolation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clientRead := make(chan struct{})
			upstreamCodes := make(chan int, 2)
			fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, _ *http.Request) {
				defaultClose := ws.CloseHandler()
				ws.SetCloseHandler(func(code int, text string) error {
					upstreamCodes <- code
					return defaultClose(code, text)
				})
				if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
					return
				}
				for _, event := range tc.events {
					if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(event))) {
						return
					}
				}
				if tc.waitClient {
					<-clientRead
				}
				if tc.drop {
					return
				}
				if tc.upstreamClose != 0 && !assert.NoError(t, ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(tc.upstreamClose, "upstream shutdown"), time.Now().Add(time.Second))) {
					return
				}
				for {
					if _, _, err := ws.ReadMessage(); err != nil {
						return
					}
				}
			})
			if tc.timeout {
				constant.StreamingTimeout = 1
			}
			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hi"}`)))
			for _, event := range tc.events {
				actual, err := common.Marshal(readResponsesWSTestEvent(t, fixture.client))
				require.NoError(t, err)
				assert.JSONEq(t, event, string(actual))
			}
			close(clientRead)
			if tc.end != nil {
				tc.end(t, fixture)
			}
			require.NoError(t, fixture.client.SetReadDeadline(time.Now().Add(5*time.Second)))
			_, _, err := fixture.client.ReadMessage()
			var closeErr *websocket.CloseError
			require.ErrorAs(t, err, &closeErr)
			assert.Equal(t, tc.code, closeErr.Code)
			assert.Equal(t, tc.reason, closeErr.Text)
			fixture.closeAndWait(t)
			assertResponsesWSAccounting(t, fixture, []int{1000})
			if tc.upstreamCode != 0 {
				require.Len(t, upstreamCodes, 1)
				assert.Equal(t, tc.upstreamCode, <-upstreamCodes)
			}
		})
	}
}

// A control event queued while another is still outstanding is rejected
// locally instead of reaching upstream twice.
func TestResponsesWebSocketRejectsSecondControlWhileOnePending(t *testing.T) {
	receivedCancel := make(chan struct{}, 1)
	release := make(chan struct{})
	defer close(release)
	fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, _ *http.Request) {
		if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
			return
		}
		if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"active","status":"in_progress"}}`))) {
			return
		}
		_, cancel, err := ws.ReadMessage()
		if !assert.NoError(t, err) || !assert.Contains(t, string(cancel), `"event_id":"first-cancel"`) {
			return
		}
		receivedCancel <- struct{}{}
		<-release
		if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"active","status":"completed","usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`))) {
			return
		}
		_, _, _ = ws.ReadMessage()
	})
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hi"}`)))
	assert.Equal(t, "response.created", readResponsesWSTestEvent(t, fixture.client)["type"])
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.cancel","event_id":"first-cancel","response_id":"active"}`)))
	select {
	case <-receivedCancel:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream did not receive the first cancel")
	}
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.cancel","event_id":"second-cancel","response_id":"active"}`)))
	rejected := readResponsesWSTestEvent(t, fixture.client)
	assert.Equal(t, "error", rejected["type"])
	assert.Equal(t, float64(http.StatusBadRequest), rejected["status"])
	assert.Equal(t, "second-cancel", rejected["event_id"])
	rejectedError, _ := rejected["error"].(map[string]any)
	assert.Contains(t, rejectedError["message"], "already pending")
	release <- struct{}{}
	assert.Equal(t, "response.completed", readResponsesWSTestEvent(t, fixture.client)["type"])
	fixture.closeAndWait(t)
	assertResponsesWSAccounting(t, fixture, []int{1000})
}

// A control error resolves the outstanding control, so a corrected cancel is
// forwarded instead of being rejected as still pending.
func TestResponsesWebSocketAcceptsCancelAfterControlError(t *testing.T) {
	fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, _ *http.Request) {
		if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
			return
		}
		if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"active","status":"in_progress"}}`))) {
			return
		}
		_, cancel, err := ws.ReadMessage()
		if !assert.NoError(t, err) || !assert.JSONEq(t, `{"type":"response.cancel","response_id":"wrong"}`, string(cancel)) {
			return
		}
		if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"error","status":400,"error":{"type":"invalid_request_error","code":"response_not_found","message":"No such response"}}`))) {
			return
		}
		_, cancel, err = ws.ReadMessage()
		if !assert.NoError(t, err) || !assert.JSONEq(t, `{"type":"response.cancel","response_id":"active"}`, string(cancel)) {
			return
		}
		if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.cancelled","response":{"id":"active","status":"cancelled","usage":{"input_tokens":1000,"output_tokens":0,"total_tokens":1000}}}`))) {
			return
		}
		_, _, _ = ws.ReadMessage()
	})
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hi"}`)))
	assert.Equal(t, "response.created", readResponsesWSTestEvent(t, fixture.client)["type"])
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.cancel","response_id":"wrong"}`)))
	cancelError := readResponsesWSTestEvent(t, fixture.client)
	assert.Equal(t, "error", cancelError["type"])
	assert.Equal(t, float64(http.StatusBadRequest), cancelError["status"])
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.cancel","response_id":"active"}`)))
	assert.Equal(t, "response.cancelled", readResponsesWSTestEvent(t, fixture.client)["type"])
	fixture.closeAndWait(t)
	assertResponsesWSAccounting(t, fixture, []int{1000})
}

// A late error that names the previous response must not end the request
// that follows it on the same connection, whether that response completed or
// failed.
func TestResponsesWebSocketIgnoresLateErrorForPreviousResponse(t *testing.T) {
	for _, tc := range []struct {
		name, firstTerminal, firstTerminalType string
	}{
		{name: "after completed", firstTerminalType: "response.completed", firstTerminal: `{"type":"response.completed","response":{"id":"first","status":"completed","usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`},
		{name: "after error", firstTerminalType: "error", firstTerminal: `{"type":"error","response_id":"first","status":500,"error":{"type":"server_error","code":"server_error","message":"Internal server error"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, _ *http.Request) {
				for _, turn := range [][]string{
					{`{"type":"response.created","response":{"id":"first","status":"in_progress"}}`, tc.firstTerminal},
					{
						`{"type":"error","response_id":"first","status":500,"error":{"type":"server_error","code":"server_error","message":"late failure"}}`,
						`{"type":"response.created","response":{"id":"second","status":"in_progress"}}`,
						`{"type":"response.completed","response":{"id":"second","status":"completed","usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`,
					},
				} {
					if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
						return
					}
					for _, event := range turn {
						if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(event))) {
							return
						}
					}
				}
				_, _, _ = ws.ReadMessage()
			})
			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"first"}`)))
			assert.Equal(t, "response.created", readResponsesWSTestEvent(t, fixture.client)["type"])
			assert.Equal(t, tc.firstTerminalType, readResponsesWSTestEvent(t, fixture.client)["type"])
			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"second"}`)))
			created := readResponsesWSTestEvent(t, fixture.client)
			require.Equal(t, "response.created", created["type"], "the late error must not reach the client or end the request: %v", created)
			assert.Equal(t, "response.completed", readResponsesWSTestEvent(t, fixture.client)["type"])
			fixture.closeAndWait(t)
			assertResponsesWSAccounting(t, fixture, []int{1000, 1000})
		})
	}
}

// An error that names a different response than the active one is relayed to
// the client and leaves the active generation running.
func TestResponsesWebSocketForwardsErrorForOtherResponseWithoutEndingRequest(t *testing.T) {
	const strayError = `{"type":"error","response_id":"other","status":500,"error":{"type":"server_error","code":"server_error","message":"unrelated failure"}}`
	fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, _ *http.Request) {
		if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
			return
		}
		for _, event := range []string{
			`{"type":"response.created","response":{"id":"active","status":"in_progress"}}`,
			strayError,
			`{"type":"response.completed","response":{"id":"active","status":"completed","usage":{"input_tokens":1000,"output_tokens":10,"total_tokens":1010}}}`,
		} {
			if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(event))) {
				return
			}
		}
		_, _, _ = ws.ReadMessage()
	})
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hi"}`)))
	assert.Equal(t, "response.created", readResponsesWSTestEvent(t, fixture.client)["type"])
	stray, err := common.Marshal(readResponsesWSTestEvent(t, fixture.client))
	require.NoError(t, err)
	assert.JSONEq(t, strayError, string(stray))
	assert.Equal(t, "response.completed", readResponsesWSTestEvent(t, fixture.client)["type"])
	fixture.closeAndWait(t)
	assertResponsesWSAccounting(t, fixture, []int{1000})
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
	require.Len(t, logs, 1)
	var other map[string]any
	require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &other))
	stream, _ := other["stream_status"].(map[string]any)
	assert.Equal(t, "ok", stream["status"])
	assert.Equal(t, "completed", stream["response_status"])
}

// Requests rejected before a RelayInfo exists reach the model health sampler
// with the HTTP classification: routing failures count against the model,
// business rejections such as a token model limit do not.
func TestResponsesWebSocketPreRoutingRejectionsFollowHealthClassification(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, tc := range []struct {
		name    string
		reject  func(*testing.T, *responsesWSBillingTest)
		status  int
		sampled bool
	}{
		{name: "no eligible channel", status: http.StatusServiceUnavailable, sampled: true, reject: func(t *testing.T, fixture *responsesWSBillingTest) {
			require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", fixture.channel.Id).Update("enabled", false).Error)
		}},
		{name: "token model limit", status: http.StatusForbidden, reject: func(t *testing.T, fixture *responsesWSBillingTest) {
			// Update through the model so the cached token is invalidated.
			fixture.token.ModelLimitsEnabled = true
			fixture.token.ModelLimits = "other-model"
			require.NoError(t, fixture.token.Update())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(*websocket.Conn, *http.Request) {
				t.Error("rejected request reached upstream")
			})
			tc.reject(t, fixture)
			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hi"}`)))
			rejected := readResponsesWSTestEvent(t, fixture.client)
			assert.Equal(t, "error", rejected["type"])
			assert.Equal(t, float64(tc.status), rejected["status"])
			fixture.closeAndWait(t)
			assertResponsesWSAccounting(t, fixture, nil)
			if !tc.sampled {
				keys, err := common.RDB.Keys(context.Background(), "perf:ws-billing:*").Result()
				require.NoError(t, err)
				assert.Empty(t, keys, "a business rejection must not affect model health")
				return
			}
			requests, successes := waitPerfCounters(t, 1)
			assert.Equal(t, int64(1), requests)
			assert.Zero(t, successes)
		})
	}
}

func TestCPRResponsesWSTransportBinding(t *testing.T) {
	require.NoError(t, i18n.Init())
	const done = `{"type":"response.completed","response":{"id":"bound","status":"completed","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`
	var calls atomic.Int32
	fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(conn *websocket.Conn, _ *http.Request) {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
			reply := strings.Replace(done, "bound", fmt.Sprintf("bound-%d", calls.Add(1)), 1)
			if err := conn.WriteMessage(websocket.TextMessage, []byte(reply)); err != nil {
				return
			}
		}
	})
	create := []byte(`{"type":"response.create","model":"ws-billing","input":"fixture"}`)
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, create))
	require.Equal(t, "response.completed", readResponsesWSTestEvent(t, fixture.client)["type"])
	// Simulate an updated handshake policy only in the isolated fixture DB.
	// Existing sessions must not issue another generation under a stale policy.
	updated := fixture.channel.GetSetting()
	updated.TLSInsecureSkipVerify = true
	fixture.channel.SetSetting(updated)
	require.NoError(t, model.DB.Model(fixture.channel).Update("setting", fixture.channel.Setting).Error)
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, create))
	assert.Equal(t, "error", readResponsesWSTestEvent(t, fixture.client)["type"])
	fixture.closeAndWait(t)
	assert.EqualValues(t, 1, calls.Load())
	assert.EqualValues(t, 1, fixture.connections.Load())
	assertResponsesWSAccounting(t, fixture, []int{1000})
}

func (fixture *responsesWSBillingTest) configureCPR(t *testing.T) {
	t.Helper()
	fixture.channel.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{
		CPRZstd: true, Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/responses", UpstreamPath: *fixture.channel.BaseURL + "/v1/responses", CPRTransport: true}},
	}})
	require.NoError(t, model.DB.Model(fixture.channel).Updates(map[string]any{
		"type": constant.ChannelTypeAdvancedCustom, "settings": fixture.channel.OtherSettings, "header_override": `{"x-responsesapi-include-timing-metrics":"true"}`,
	}).Error)
}

func TestCPRResponsesWSPerTurnTiming(t *testing.T) {
	require.NoError(t, i18n.Init())
	events := [][]string{
		{
			`{"type":"response.metadata","headers":{"x-request-id":"req_first","x-private":"not-for-logs"}}`,
			`{"type":"response.created","response":{"id":"resp_1"}}`,
			`{"type":"response.queued","response":{"id":"resp_1"}}`,
			`{"type":"response.in_progress","response":{"id":"resp_1"}}`,
			`{"type":"response.reasoning_summary_text.delta","delta":"visible-summary"}`,
			`{"type":"response.output_item.added","item":{"type":"function_call","name":"read","call_id":"call_1"}}`,
			`{"type":"responsesapi.websocket_timing","timing_metrics":{"response_id":"resp_1","engine_service_total_ms":42.75}}`,
			`{"type":"response.completed","response":{"id":"resp_1","created_at":100,"completed_at":102,"status":"completed","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`,
		},
		{
			`{"type":"response.metadata","headers":{"x-request-id":"invalid id"}}`,
			`{"type":"response.created","response":{"id":"resp_2","status":"in_progress"}}`,
			`{"type":"responsesapi.websocket_timing","response_id":"resp_1","timing_metrics":{"engine_service_total_ms":999}}`,
			`{"type":"response.output_text.delta","delta":"visible-answer"}`,
			`{"type":"response.completed","response":{"id":"resp_2","status":"completed","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`,
		},
	}
	sizes := make(chan int, 2)
	fixture := newResponsesWSFixture(t, true, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, r *http.Request) {
		assert.Empty(t, r.Header.Get("Sec-WebSocket-Extensions"))
		assert.Equal(t, "true", r.Header.Get("X-Responsesapi-Include-Timing-Metrics"))
		for _, turn := range events {
			_, message, err := ws.ReadMessage()
			if !assert.NoError(t, err) {
				return
			}
			sizes <- len(message)
			if gjson.GetBytes(message, "previous_response_id").Exists() {
				if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.in_progress","response":{"id":"resp_1"}}`))) {
					return
				}
			}
			for _, data := range turn {
				if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(data))) {
					return
				}
			}
		}
		_, _, _ = ws.ReadMessage()
	})
	fixture.configureCPR(t)
	for i, payload := range []string{
		`{"type":"response.create","model":"ws-billing","input":"private-input","reasoning":{"effort":"high"}}`,
		`{"type":"response.create","model":"ws-billing","input":"next","previous_response_id":"resp_1"}`,
	} {
		require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(payload)))
		for _, data := range events[i] {
			require.Equal(t, gjson.Get(data, "type").String(), readResponsesWSTestEvent(t, fixture.client)["type"])
		}
	}
	fixture.closeAndWait(t)
	assert.EqualValues(t, 1, fixture.connections.Load())
	assertResponsesWSAccounting(t, fixture, []int{1000, 1000})
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	for i, log := range logs {
		record := gjson.Parse(log.Other)
		output := record.Get("timing")
		admin := record.Get("admin_info.timing")
		require.Equal(t, "ws", output.Get("transport").Str)
		assert.True(t, output.Get("first_event_ms").Exists())
		assert.True(t, output.Get("first_event_is_created").Bool())
		assert.Equal(t, output.Get("first_event_ms").Raw, output.Get("upstream_created_ms").Raw)
		assert.Equal(t, i == 0, output.Get("upstream_in_progress_ms").Exists())
		assert.Equal(t, output.Get("upstream_in_progress_ms").Raw, admin.Get("attempts.0.upstream_in_progress_ms").Raw)
		assert.True(t, output.Get("first_output_wait_ms").Exists())
		assert.EqualValues(t, 1, output.Get("output_events").Int())
		assert.EqualValues(t, 1, admin.Get("attempt_count").Int())
		require.Len(t, admin.Get("attempts").Array(), 1)
		a := admin.Get("attempts.0")
		assert.Equal(t, "WS", a.Get("protocol").Str)
		assert.Equal(t, "none", a.Get("ws_compression").Str)
		assert.EqualValues(t, i+1, a.Get("ws_turn").Int())
		assert.True(t, a.Get("ws_first_frame_ms").Exists())
		assert.True(t, a.Get("upstream_write_ms").Exists())
		assert.Equal(t, i == 0, a.Get("upstream_connect_ms").Exists())
		assert.Equal(t, i == 1, a.Get("upstream_conn_reused").Bool())
		assert.True(t, a.Get("previous_response_id_present").Exists())
		assert.Equal(t, i == 1, a.Get("previous_response_id_present").Bool())
		assert.Equal(t, "identity", a.Get("upload.encoding").Str)
		assert.EqualValues(t, <-sizes, a.Get("upload.encoded_bytes").Int())
		assert.Equal(t, fmt.Sprintf("resp_%d", i+1), a.Get("response_id").Str)
		assert.False(t, a.Get("gateway_request_id").Exists())
		assert.Equal(t, i == 0, output.Get("first_reasoning_ms").Exists())
		assert.Equal(t, i == 0, output.Get("first_tool_call_ms").Exists())
		assert.Equal(t, i == 1, output.Get("first_text_ms").Exists())
		if i == 0 {
			assert.Equal(t, "req_first", a.Get("upstream_request_id").Str)
			assert.Equal(t, "high", record.Get("reasoning_effort").Str)
			assert.Equal(t, 42.75, admin.Get("upstream_engine_ms").Num)
			assert.EqualValues(t, 2000, admin.Get("upstream_response_ms").Num)
		} else {
			assert.False(t, a.Get("upstream_request_id").Exists())
			assert.False(t, admin.Get("upstream_engine_ms").Exists())
			assert.False(t, admin.Get("upstream_response_ms").Exists())
		}
		assert.Equal(t, "/v1/responses", record.Get("request_path").Str)
		for _, v := range []string{"not-for-logs", "invalid id", "private-input", "visible-summary", "visible-answer"} {
			assert.NotContains(t, log.Other, v)
		}
		assert.NotContains(t, output.Raw, "req_first")
		assert.NotContains(t, output.Raw, "resp_")
	}
}

// The TLS and cleartext listeners share only the synthetic CPR endpoint.
// Seeing a cleartext local hop proves the real mTLS transfer service was used.
func TestCPRChannelWSS(t *testing.T) {
	if os.Getenv("CPR_TEST_GATEWAY") == "" {
		t.Skip("requires standalone gateway")
	}
	require.NoError(t, i18n.Init())
	pki := os.Getenv("CPR_TEST_PKI")
	cert, err := tls.LoadX509KeyPair(filepath.Join(pki, "server.pem"), filepath.Join(pki, "server.key"))
	require.NoError(t, err)
	var reference [2][]byte
	for _, tc := range []struct {
		name, mode       string
		enabled, viaRust bool
		forwardHeaders   []string
	}{
		{"direct", "direct", true, false, nil},
		{"switch off", "private", false, false, nil},
		{"private", "private", true, true, nil},
		{"private delta", "private", true, true, nil},
		{"custom path", "private", true, false, nil},
		{"outage", "private", true, false, nil},
		{"capacity direct", "private", true, false, nil},
		{"capacity reject", "private", true, false, nil},
		{"capacity previous", "private", true, false, nil},
		{"capacity direct failure", "private", true, false, nil},
		{"origin 503", "private", true, false, nil},
		{"origin 401", "private", true, false, nil},
		{"private revoked", "private", true, true, nil},
		{"private key rotation", "private", true, true, nil},
		{"private trust rotation", "private", true, true, nil},
		{"private UA change", "private", true, true, nil},
		{"direct forwarding", "direct", true, false, []string{"session-id", "user-agent"}},
		{"private forwarding", "private", true, true, []string{"session-id", "user-agent"}},
		{"private session only", "private", true, true, []string{"session-id"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			reuse := tc.name == "private delta" || tc.name == "private forwarding"
			custom := tc.name == "custom path"
			path := "/v1/responses"
			if custom {
				path = "/tenant/v1/responses"
			}
			modelsForTurns := [2]string{"ws-billing", "ws-billing-next"}
			targets := [2]string{"gpt-4o", "gpt-4.1"}
			if reuse {
				modelsForTurns[1] = modelsForTurns[0]
				targets[1] = targets[0]
			}
			text := strings.Repeat("synthetic-", 110000)
			fixture := newResponsesWSFixtureForClient(t, false, "Acme-Studio/2.1", `tier("request", fixed(0.002))`, func(ws *websocket.Conn, r *http.Request) {
				if r.Header.Get("Authorization") == "Bearer idle" {
					_, _, _ = ws.ReadMessage()
					return
				}
				assert.Equal(t, tc.viaRust, r.TLS == nil)
				assert.Equal(t, path, r.URL.Path)
				assert.Equal(t, "Bearer upstream-first", r.Header.Get("Authorization"))
				// The client used Session_id. Only the canonical spelling should
				// reach the origin, once, on the handshake shared by both turns.
				assert.Empty(t, r.Header.Values("Session_id"))
				assert.Empty(t, r.Header.Values("X-Session-Id"))
				for name, value := range map[string]string{"session-id": "handshake-session", "user-agent": "Acme-Studio/2.1"} {
					if slices.Contains(tc.forwardHeaders, name) {
						assert.Equal(t, []string{value}, r.Header.Values(name), name)
					} else {
						assert.NotContains(t, strings.Join(r.Header.Values(name), ","), value, name)
					}
				}
				for name := range r.Header {
					assert.False(t, strings.HasPrefix(strings.ToLower(name), "x-cprt-"))
				}
				for {
					kind, data, err := ws.ReadMessage()
					if err != nil {
						return
					}
					assert.Equal(t, websocket.TextMessage, kind)
					assert.Equal(t, "response.create", gjson.GetBytes(data, "type").String())
					idx := calls.Add(1)
					if !assert.LessOrEqual(t, idx, int32(len(reference))) {
						return
					}
					assert.Equal(t, targets[idx-1], gjson.GetBytes(data, "model").String())
					assert.True(t, text+fmt.Sprint(idx) == gjson.GetBytes(data, "input").String())
					if reference[idx-1] == nil {
						reference[idx-1] = bytes.Clone(data)
					} else if !reuse {
						assert.True(t, bytes.Equal(data, reference[idx-1]), "response.create must match direct bytes")
					}
					done := fmt.Sprintf(`{"type":"response.completed","response":{"id":"cpr_%d","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`, idx)
					if err := ws.WriteMessage(websocket.TextMessage, []byte(done)); err != nil {
						return
					}
				}
			})
			var discoveries atomic.Int32
			fixture.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
				discoveries.Add(1)
				assert.NotNil(t, r.TLS)
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "/v1/models", r.URL.Path)
				assert.Equal(t, "Bearer synthetic-discovery", r.Header.Get("Authorization"))
				_, _ = io.WriteString(w, `{"data":[{"id":"served-model"}]}`)
			}
			direct := httptest.NewUnstartedServer(fixture.upstream.Config.Handler)
			direct.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13}
			direct.StartTLS()
			t.Cleanup(direct.Close)
			var refused atomic.Int32
			origin := fixture.upstream.URL
			if strings.HasPrefix(tc.name, "origin ") {
				// Even a business server returning all private control headers
				// must not be able to request a retry through another endpoint.
				reject := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					refused.Add(1)
					w.Header().Set("X-Cprt-Result", "rejected")
					w.Header().Set("X-Cprt-Code", "ws_session_busy")
					w.Header().Set("Cache-Control", "no-store")
					w.Header().Set("Content-Length", "0")
					if tc.name == "origin 401" {
						w.WriteHeader(401)
					} else {
						w.WriteHeader(503)
					}
				}))
				t.Cleanup(reject.Close)
				origin = reject.URL
			}
			gateway := testprofile.Start(t, origin, direct.Listener.Addr().String())
			channel := fixture.channel
			channel.Type = constant.ChannelTypeCPR
			channel.BaseURL = common.GetPointer("https://origin.test")
			opts := &dto.CPRChannelConfig{Profile: "test", Mode: tc.mode, SamplePermyriad: 10000, PrivateWS: tc.enabled, CacheRequests: reuse, ForwardHeaders: tc.forwardHeaders}
			if tc.name == "outage" || strings.HasPrefix(tc.name, "origin ") || (strings.HasPrefix(tc.name, "capacity ") && tc.name != "capacity reject") {
				opts.OnUnavailable = "direct_mesh"
			}
			if tc.name == "private UA change" {
				channel.SetSetting(dto.ChannelSettings{
					ResponsesWebSocketEnabled: true, RequestTypes: []string{"websocket"},
					UAFilterMode: "allowlist", UAKeywords: []string{"STUDIO"},
				})
			}
			channel.SetOtherSettings(dto.ChannelOtherSettings{CPR: opts})
			if custom {
				other := channel.GetOtherSettings()
				require.NotNil(t, other.AdvancedCustom)
				other.AdvancedCustom.Routes = []dto.AdvancedCustomRoute{
					{IncomingPath: "/v1/responses", UpstreamPath: path, Converter: "none"},
				}
				channel.SetOtherSettings(other)
			}
			require.NoError(t, channel.ValidateSettings())
			require.NoError(t, model.DB.Model(channel).Updates(map[string]any{
				"type": channel.Type, "base_url": *channel.BaseURL, "setting": channel.Setting, "settings": channel.OtherSettings,
				"models": "ws-billing,ws-billing-next", "model_mapping": `{"ws-billing":"gpt-4o","ws-billing-next":"gpt-4.1"}`,
			}).Error)
			require.NoError(t, model.DB.Create(&model.Ability{ChannelId: channel.Id, Model: "ws-billing-next", Group: "default", Enabled: true}).Error)
			expressions, err := common.Marshal(map[string]string{
				"ws-billing": `tier("request", fixed(0.002))`, "ws-billing-next": `tier("request", fixed(0.002))`,
			})
			require.NoError(t, err)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				"billing_setting.billing_mode": `{"ws-billing":"tiered_expr","ws-billing-next":"tiered_expr"}`,
				"billing_setting.billing_expr": string(expressions),
			}))
			w := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(w)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/", nil)
			ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
			GetCPRHealth(ctx)
			require.True(t, gjson.GetBytes(w.Body.Bytes(), "success").Bool())
			require.Equal(t, "ready", gjson.GetBytes(w.Body.Bytes(), "data.transport_status").Str)
			require.Zero(t, calls.Load())
			require.Zero(t, discoveries.Load())
			preview, err := buildCPRModelPreviewChannel(fetchModelsRequest{Type: constant.ChannelTypeCPR, BaseURL: channel.BaseURL, Key: "synthetic-discovery", CPRProfile: "test"})
			require.NoError(t, err)
			models, err := fetchChannelUpstreamModelIDs(preview)
			require.NoError(t, err)
			assert.Equal(t, []string{"served-model"}, models)
			assert.EqualValues(t, 1, discoveries.Load())
			if tc.name == "outage" {
				p, err := channel.CPRProfile()
				require.NoError(t, err)
				require.NoError(t, gateway.Process.Signal(syscall.SIGTERM))
				require.Eventually(t, func() bool { return errors.Is(p.Health(t.Context()), cprtransfer.ErrOffline) }, 5*time.Second, 30*time.Millisecond)
			}
			capacity := strings.HasPrefix(tc.name, "capacity ")
			if capacity {
				p, err := channel.CPRProfile()
				require.NoError(t, err)
				d, raw, epoch, err := p.WebSocket(t.Context(), true, false)
				require.NoError(t, err)
				require.NotEmpty(t, epoch)
				for range 2 {
					idle, _, err := d.DialContext(t.Context(), raw, http.Header{"Authorization": {"Bearer idle"}})
					require.NoError(t, err)
					defer idle.Close()
				}
			}
			if tc.name == "capacity direct failure" {
				direct.Close()
			}
			if (capacity && tc.name != "capacity direct") || strings.HasPrefix(tc.name, "origin ") {
				create := map[string]string{"type": "response.create", "model": "ws-billing", "input": "synthetic"}
				if tc.name == "capacity previous" {
					create["previous_response_id"] = "prior"
				}
				require.NoError(t, fixture.client.WriteJSON(create))
				event := readResponsesWSTestEvent(t, fixture.client)
				require.Equal(t, "error", event["type"])
				status := http.StatusServiceUnavailable
				if tc.name == "origin 401" {
					status = http.StatusUnauthorized
				}
				if tc.name == "capacity direct failure" {
					status = http.StatusBadGateway
				}
				assert.EqualValues(t, status, event["status"])
				require.NoError(t, common.WaitForBillingWorkers(t.Context()))
				assert.Zero(t, calls.Load())
				if capacity {
					assert.EqualValues(t, 2, fixture.connections.Load())
				} else {
					assert.EqualValues(t, 1, refused.Load())
					assert.Zero(t, fixture.connections.Load())
				}
				assertResponsesWSAccounting(t, fixture, nil)
				return
			}
			for i, modelName := range modelsForTurns {
				payload, err := common.Marshal(map[string]any{"type": "response.create", "model": modelName, "input": text + fmt.Sprint(i+1)})
				require.NoError(t, err)
				require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, payload))
				event := readResponsesWSTestEvent(t, fixture.client)
				require.Equal(t, "response.completed", event["type"], "%v", event)
			}
			switch tc.name {
			case "direct", "private revoked":
				fixture.token.Status = common.TokenStatusDisabled
				require.NoError(t, fixture.token.SelectUpdate())
			case "switch off", "private key rotation":
				require.NoError(t, model.DB.Model(channel).Update("key", "rotated").Error)
			case "outage", "private trust rotation":
				// A changed trust configuration requires a fresh handshake even
				// if the physical connection fell back to the authorized origin.
				testprofile.Write(t)
			case "private UA change":
				settings := channel.GetSetting()
				settings.UAFilterMode = "denylist"
				channel.SetSetting(settings)
				require.NoError(t, model.DB.Model(channel).Update("setting", channel.Setting).Error)
			default:
				if len(tc.forwardHeaders) != 0 {
					// A handshake that forwarded a now-disabled header cannot
					// be reused for another generation.
					opts.ForwardHeaders = nil
				} else {
					opts.PrivateWS = false
				}
				channel.SetOtherSettings(dto.ChannelOtherSettings{CPR: opts})
				require.NoError(t, model.DB.Model(channel).Update("settings", channel.OtherSettings).Error)
			}
			require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"blocked"}`)))
			rejected := readResponsesWSTestEvent(t, fixture.client)
			assert.Equal(t, "error", rejected["type"])
			if tc.name == "private UA change" || len(tc.forwardHeaders) != 0 {
				assert.EqualValues(t, http.StatusForbidden, rejected["status"])
			}
			fixture.closeAndWait(t)
			if capacity {
				assert.EqualValues(t, 3, fixture.connections.Load())
				var logs []model.Log
				require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error)
				require.Len(t, logs, 2)
				attempts := gjson.Get(logs[0].Other, "admin_info.timing.attempts").Array()
				require.Len(t, attempts, 2)
				assert.EqualValues(t, 503, attempts[0].Get("status").Int())
				assert.False(t, attempts[0].Get("upstream_write_ms").Exists())
				assert.Equal(t, "ws_session_busy", attempts[0].Get("upload.fallback_reason").Str)
				assert.Equal(t, "direct-ws", attempts[1].Get("upload.protocol").Str)
				assert.Equal(t, "ws_session_busy", attempts[1].Get("upload.fallback_reason").Str)
				assert.Equal(t, "direct-ws", gjson.Get(logs[1].Other, "admin_info.timing.attempts.0.upload.protocol").Str)
			} else {
				assert.EqualValues(t, 1, fixture.connections.Load())
			}
			assert.EqualValues(t, 2, calls.Load())
			assertResponsesWSAccounting(t, fixture, []int{1000, 1000})
			if reuse || custom {
				var logs []model.Log
				require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error)
				require.Len(t, logs, 2)
				first := gjson.Get(logs[0].Other, "admin_info.timing.attempts.0.upload")
				second := gjson.Get(logs[1].Other, "admin_info.timing.attempts.0.upload")
				if custom {
					for _, upload := range []gjson.Result{first, second} {
						assert.Equal(t, "direct-ws", upload.Get("protocol").Str)
						assert.Equal(t, "unsupported_request", upload.Get("fallback_reason").Str)
					}
					return
				}
				assert.Equal(t, "cpr-ws", first.Get("protocol").Str)
				assert.Equal(t, "cpr-full-zstd", first.Get("encoding").Str)
				assert.Equal(t, "no_snapshot", first.Get("fallback_reason").Str)
				assert.True(t, strings.HasPrefix(second.Get("encoding").Str, "cpr-delta"))
				assert.Positive(t, second.Get("reused_bytes").Int())
				assert.Less(t, second.Get("encoded_bytes").Int(), second.Get("original_bytes").Int())
			}
		})
	}
}

func TestCPRChannelWSSAdmission(t *testing.T) {
	if os.Getenv("CPR_TEST_GATEWAY") == "" {
		t.Skip("requires standalone gateway")
	}
	require.NoError(t, i18n.Init())
	var calls atomic.Int32
	complete := make(chan struct{})
	release := sync.OnceFunc(func() { close(complete) })
	defer release()
	large := strings.Repeat("large", 16000)
	fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, req *http.Request) {
		assert.Nil(t, req.TLS)
		assert.Equal(t, "Bearer upstream-first", req.Header.Get("Authorization"))
		for {
			kind, data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			assert.Equal(t, websocket.TextMessage, kind)
			assert.Equal(t, "response.create", gjson.GetBytes(data, "type").String())
			input := gjson.GetBytes(data, "input").String()
			idx := calls.Add(1)
			switch idx {
			case 1:
				assert.True(t, input == "small")
				if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"r1","status":"in_progress"}}`))) {
					return
				}
				<-complete
			case 2:
				assert.True(t, input == large)
			default:
				t.Error("unexpected create reached the origin")
				return
			}
			done := fmt.Sprintf(`{"type":"response.completed","response":{"id":"r%d","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`, idx)
			if err := ws.WriteMessage(websocket.TextMessage, []byte(done)); err != nil {
				return
			}
		}
	})
	testprofile.Start(t, fixture.upstream.URL, fixture.upstream.Listener.Addr().String())
	channel := fixture.channel
	channel.Type = constant.ChannelTypeCPR
	channel.BaseURL = common.GetPointer("https://origin.test")
	channel.SetOtherSettings(dto.ChannelOtherSettings{CPR: &dto.CPRChannelConfig{Profile: "test", Mode: "private", SamplePermyriad: 10000, PrivateWS: true}})
	require.NoError(t, channel.ValidateSettings())
	require.NoError(t, model.DB.Model(channel).Updates(map[string]any{"type": channel.Type, "base_url": *channel.BaseURL, "settings": channel.OtherSettings}).Error)

	// Occupy the shared HTTP/WS encoder through the first two rejected
	// messages. The first failure follows a successful private handshake.
	require.True(t, cprtransfer.TryEncoder())
	freeEncoder := sync.OnceFunc(cprtransfer.EndEncoder)
	defer freeEncoder()
	send := func(eventID, input string) map[string]any {
		payload, err := common.Marshal(map[string]string{"type": "response.create", "event_id": eventID, "model": "ws-billing", "input": input})
		require.NoError(t, err)
		require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, payload))
		return readResponsesWSTestEvent(t, fixture.client)
	}
	for turn, eventID := range []string{"first", "bound"} {
		busy := send(eventID, large)
		require.Equal(t, "error", busy["type"])
		assert.EqualValues(t, http.StatusServiceUnavailable, busy["status"])
		assert.Equal(t, eventID, busy["event_id"])
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		err := common.WaitForBillingWorkers(ctx)
		cancel()
		require.NoError(t, err)
		assert.EqualValues(t, 1, fixture.connections.Load())
		assert.EqualValues(t, turn, calls.Load())
		assertResponsesWSAccounting(t, fixture, []int{1000}[:turn])
		if turn == 0 {
			// Identity does not need the encoder. Hold the origin at the
			// created event so the second create genuinely overlaps.
			require.Equal(t, "response.created", send("small", "small")["type"])
			conflict := send("parallel", "blocked")
			assert.EqualValues(t, http.StatusConflict, conflict["status"])
			assert.Equal(t, "parallel", conflict["event_id"])
			release()
			require.Equal(t, "response.completed", readResponsesWSTestEvent(t, fixture.client)["type"])
		}
	}
	freeEncoder()
	require.Equal(t, "response.completed", send("recovered", large)["type"])
	fixture.closeAndWait(t)
	assert.EqualValues(t, 1, fixture.connections.Load())
	assert.EqualValues(t, 2, calls.Load())
	assertResponsesWSAccounting(t, fixture, []int{1000, 1000})
	requests, successes := waitPerfCounters(t, 2)
	assert.EqualValues(t, 2, requests)
	assert.EqualValues(t, 2, successes)
}

// The administrative smoke test intentionally uses a tiny synthetic body.
// Private mode must still exercise the actual receiver at zero rollout.
func TestCPRChannelGeneration(t *testing.T) {
	if os.Getenv("CPR_TEST_GATEWAY") == "" {
		t.Skip("requires standalone gateway")
	}
	require.NoError(t, i18n.Init())
	fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(*websocket.Conn, *http.Request) { t.Error("unexpected WS generation") })
	var calls atomic.Int32
	fixture.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/v1/responses", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "Bearer upstream-first", r.Header.Get("Authorization"))
		for name := range r.Header {
			assert.False(t, strings.HasPrefix(strings.ToLower(name), "x-cprt-"))
		}
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "gpt-4o", gjson.GetBytes(body, "model").String())
		assert.True(t, gjson.GetBytes(body, "stream").Bool())
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: "+`{"type":"response.completed","response":{"id":"manual","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`+"\n\n")
	}
	testprofile.Start(t, fixture.upstream.URL, fixture.upstream.Listener.Addr().String())
	ch := fixture.channel
	ch.Type = constant.ChannelTypeCPR
	ch.BaseURL = common.GetPointer("https://origin.test")
	ch.SetOtherSettings(dto.ChannelOtherSettings{CPR: &dto.CPRChannelConfig{Profile: "test", Mode: "private", CacheRequests: true}})
	require.NoError(t, ch.ValidateSettings())
	outcome := testChannel(t.Context(), ch, fixture.user.Id, "ws-billing", "", true)
	require.NoError(t, outcome.localErr)
	require.Nil(t, outcome.newAPIError)
	assert.Equal(t, "private", outcome.context.GetString("cpr_path"))
	assert.EqualValues(t, 1, calls.Load())
}

func TestResponsesWebSocketRiskBlockBeforeNextTurn(t *testing.T) {
	var requests atomic.Int32
	fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, _ *http.Request) {
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
			requests.Add(1)
			if err := ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.failed","response":{"id":"r1","status":"failed","error":{"code":"cyber-policy","message":"policy"}}}`)); err != nil {
				return
			}
		}
	})
	require.NoError(t, model.DB.AutoMigrate(&model.RiskRule{}, &model.RiskEvent{}))
	t.Cleanup(func() {
		require.NoError(t, model.DB.Exec("DELETE FROM risk_events").Error)
		require.NoError(t, model.DB.Exec("DELETE FROM risk_rules").Error)
		require.NoError(t, model.InitRiskAudit())
	})
	const message = "Your session is restricted."
	require.NoError(t, model.SaveRiskRule(model.RiskRule{Action: model.RiskBlock, ErrorCode: "cyber-policy", Enabled: true, UserMessage: message}))
	create := []byte(`{"type":"response.create","model":"ws-billing","input":"hi"}`)
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, create))
	failed := readResponsesWSTestEvent(t, fixture.client)
	require.Equal(t, "response.failed", failed["type"])
	assert.Contains(t, fmt.Sprint(failed["response"]), message)
	require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, create))
	refusal := readResponsesWSTestEvent(t, fixture.client)
	assert.Equal(t, "error", refusal["type"])
	assert.Equal(t, float64(403), refusal["status"])
	assert.Contains(t, fmt.Sprint(refusal["error"]), message)
	fixture.closeAndWait(t)
	assert.EqualValues(t, 1, requests.Load())
	blocks, _, err := model.ListRiskBlocks(0, 20)
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	assert.Equal(t, "handshake-session", blocks[0].InboundSessionID)
	assert.Equal(t, fixture.user.Id, blocks[0].UserID)
}
