package router

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func setupRiskAudit(t *testing.T) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.RiskRule{}, &model.RiskEvent{}))
	require.NoError(t, model.InitRiskAudit())
	t.Cleanup(func() {
		require.NoError(t, model.DB.Exec("DELETE FROM risk_events").Error)
		require.NoError(t, model.DB.Exec("DELETE FROM risk_rules").Error)
		require.NoError(t, model.InitRiskAudit())
	})
}

func TestRiskAuditUpgradeKeepsLegacyPriorityAndBlocks(t *testing.T) {
	setupRelayRouterTestDB(t)
	setupRiskAudit(t)
	// Recreate the previous release's tables in this isolated PostgreSQL schema.
	m := model.DB.Migrator()
	require.NoError(t, m.DropColumn(&model.RiskRule{}, "SortOrder"))
	require.NoError(t, m.DropColumn(&model.RiskRule{}, "UserMessage"))
	require.NoError(t, m.DropColumn(&model.RiskEvent{}, "UserMessage"))
	require.NoError(t, model.DB.Exec(`INSERT INTO risk_rules(enabled,error_code,action)
		VALUES (true,'policy','audit'),(true,'policy','block_session')`).Error)
	require.NoError(t, model.DB.Exec(`INSERT INTO risk_events(user_id,inbound_session_id,active,expires_at)
		VALUES (1,'original',true,0)`).Error)
	for range 2 {
		require.NoError(t, model.DB.AutoMigrate(&model.RiskRule{}, &model.RiskEvent{}))
		require.NoError(t, model.InitRiskAudit())
		rule, ok := model.MatchRiskRule(9, 429, "policy")
		require.True(t, ok)
		assert.Equal(t, model.RiskBlock, rule.Action)
		assert.Empty(t, rule.UserMessage)
		blocked, message, err := model.RiskSessionBlock(t.Context(), 1, "original")
		require.NoError(t, err)
		assert.True(t, blocked)
		assert.Empty(t, message)
		assert.True(t, m.HasIndex(&model.RiskEvent{}, "idx_risk_active"))
	}
}

func TestRiskAuditRelay(t *testing.T) {
	h := newRelayHarness(t, middleware.RequestId())
	setupRiskAudit(t)
	oldRetries, oldLog := common.RetryTimes, constant.ErrorLogEnabled
	common.RetryTimes, constant.ErrorLogEnabled = 2, false
	t.Cleanup(func() { common.RetryTimes, constant.ErrorLogEnabled = oldRetries, oldLog })
	channel := h.newChannel(constant.ChannelTypeOpenAI, "upstream")
	channel.StatusCodeMapping = common.GetPointer(`{"403":"502"}`)
	h.install(t, channel)
	h.upstream.respond = func(w http.ResponseWriter, _ int, r capturedRequest) {
		if r.URL == "/v1/responses" {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintln(w, `data: {"type":"response.failed","response":{"id":"failed","status":"failed","error":{"code":"cyber-policy","message":"stop"}}}`)
			fmt.Fprint(w, "\ndata: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"error":{"code":"CYBER-policy","message":"do not retain this upstream message","type":"policy"}}`)
	}
	send := func(path, sid string, conflict bool) (int, string, string) {
		t.Helper()
		body := relayTestBody
		if path == "/v1/responses" {
			body = fmt.Sprintf(`{"model":%q,"input":"hi","stream":true}`, relayTestModel)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, h.gateway.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+relayTestToken)
		if sid != "" {
			req.Header.Set("Session_id", sid)
		}
		if conflict {
			req.Header.Set("Session-Id", "another")
		}
		resp, err := h.gateway.Client().Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		h.waitIdle(t)
		return resp.StatusCode, resp.Header.Get(common.RequestIdKey), string(raw)
	}
	const chat = "/v1/chat/completions"
	require.False(t, model.RiskRulesEnabled())
	const publicMessage = "请联系管理员确认 \"访问权限\"。"
	rule := model.RiskRule{Enabled: true, ChannelID: channel.Id, StatusCode: 403, Action: model.RiskBlock, ErrorCode: "cyber-policy", DurationMinutes: 30, UserMessage: publicMessage}
	require.NoError(t, model.SaveRiskRule(rule))
	code, id, body := send(chat, "sess1", false)
	require.Equal(t, 502, code)
	assert.Equal(t, publicMessage, gjson.Get(body, "error.message").String())
	assert.NotContains(t, body, "do not retain")
	require.Len(t, h.upstream.captured(), 1, "a blocked request must not be retried after status mapping")
	rules, events, err := model.ListRiskAudit()
	require.NoError(t, err)
	require.Len(t, rules, 1)
	require.Len(t, events, 1)
	event := events[0]
	assert.True(t, strings.HasPrefix(id, "newapi_"))
	assert.Equal(t, id, event.RequestID)
	assert.Equal(t, 403, event.StatusCode)
	assert.Equal(t, "sess1", event.InboundSessionID)
	assert.Equal(t, model.RiskBlock, event.Action)
	assert.Equal(t, h.userID, event.UserID)
	assert.Equal(t, channel.Id, event.ChannelID)
	assert.EqualValues(t, 1800, event.ExpiresAt-event.CreatedAt)
	assert.False(t, model.RiskBlocksActive(h.userID+1))
	other, err := model.RiskSessionBlocked(t.Context(), h.userID+1, "sess1")
	require.NoError(t, err)
	assert.False(t, other)
	require.NoError(t, model.InitRiskAudit(), "reload the PostgreSQL state on restart")
	code, _, body = send(chat, "sess1", false)
	assert.Equal(t, 403, code)
	assert.Equal(t, "session_blocked", gjson.Get(body, "error.code").String())
	assert.Contains(t, gjson.Get(body, "error.message").String(), publicMessage)
	code, _, _ = send(chat, "sess1", true)
	assert.Equal(t, 400, code)
	require.Len(t, h.upstream.captured(), 1)
	var token model.Token
	require.NoError(t, model.DB.First(&token, h.tokenID).Error)
	assert.Equal(t, 100_000_000, token.RemainQuota)
	code, _, _ = send(chat, "", false)
	assert.Equal(t, 502, code)
	_, events, err = model.ListRiskAudit()
	require.NoError(t, err)
	require.Len(t, events, 2)
	assert.Equal(t, model.RiskMissing, events[0].Action)
	assert.Empty(t, events[0].InboundSessionID)
	rule = rules[0]
	rule.StatusCode = 0
	rule.UserMessage = "Your session is restricted."
	require.NoError(t, model.SaveRiskRule(rule))
	code, _, body = send("/v1/responses", "sess2", false)
	assert.Equal(t, 200, code)
	assert.Contains(t, body, rule.UserMessage)
	assert.NotContains(t, body, `"message":"stop"`)
	code, _, body = send(chat, "sess2", false)
	assert.Equal(t, 403, code)
	assert.Contains(t, gjson.Get(body, "error.message").String(), rule.UserMessage)
	require.Len(t, h.upstream.captured(), 3)
	require.NoError(t, model.DeleteRiskRule(rule.ID))
	code, _, body = send(chat, "sess1", false)
	require.Equal(t, 403, code)
	assert.Contains(t, gjson.Get(body, "error.message").String(), publicMessage, "a block keeps its original message")
	blocks, count, err := model.ListRiskBlocks(0, 1)
	require.NoError(t, err)
	require.EqualValues(t, 2, count)
	require.Len(t, blocks, 1)
	assert.Equal(t, "sess2", blocks[0].InboundSessionID)
	require.NoError(t, model.ReleaseRiskBlock(event.ID, 19))
	assert.True(t, model.RiskBlocksActive(h.userID), "the user's other session is still blocked")
	common.RetryTimes = 0
	code, _, _ = send(chat, "sess1", false)
	assert.Equal(t, 502, code)
	require.Len(t, h.upstream.captured(), 4)
	_, events, err = model.ListRiskAudit()
	require.NoError(t, err)
	require.Len(t, events, 3)
	assert.Equal(t, 19, events[2].ReleasedBy)
}

func TestRiskReplyDoesNotSurviveRetry(t *testing.T) {
	h := newRelayHarness(t, middleware.RequestId())
	setupRiskAudit(t)
	oldRetries, oldLog := common.RetryTimes, constant.ErrorLogEnabled
	common.RetryTimes, constant.ErrorLogEnabled = 1, false
	t.Cleanup(func() { common.RetryTimes, constant.ErrorLogEnabled = oldRetries, oldLog })
	channel := h.newChannel(constant.ChannelTypeOpenAI, "upstream")
	channel.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: true})
	h.install(t, channel)
	const warning = "first failure only"
	require.NoError(t, model.SaveRiskRule(model.RiskRule{
		Enabled: true, ErrorCode: "warning", Action: model.RiskAudit, UserMessage: warning,
	}))
	h.upstream.respond = func(w http.ResponseWriter, attempt int, r capturedRequest) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && attempt == 2 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"invalid_input","message":"invalid input"}}`)
			return
		}
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"error":{"code":"warning","message":"upstream unavailable"}}`)
	}
	t.Run("WebSocket handshake", func(t *testing.T) {
		client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(h.gateway.URL, "http")+"/v1/responses", http.Header{
			"Authorization": []string{"Bearer " + relayTestToken},
		})
		require.NoError(t, err)
		defer func() {
			_ = client.Close()
			h.waitIdle(t)
		}()
		require.NoError(t, client.SetReadDeadline(time.Now().Add(5*time.Second)))
		require.NoError(t, client.WriteJSON(gin.H{"type": "response.create", "model": relayTestModel, "input": "hi"}))
		_, data, err := client.ReadMessage()
		require.NoError(t, err)
		require.Len(t, h.upstream.captured(), 2)
		assert.EqualValues(t, http.StatusBadRequest, gjson.GetBytes(data, "status").Int())
		assert.NotContains(t, string(data), warning)
		_, events, err := model.ListRiskAudit()
		require.NoError(t, err)
		assert.Len(t, events, 1)
	})
	t.Run("Auto group exhausted", func(t *testing.T) {
		h.upstream.reset()
		groups := setting.UserUsableGroups2JSONString()
		t.Cleanup(func() { require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(groups)) })
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"auto":"Auto","VIP0":"VIP0"}`))
		auto := &model.Token{Group: "auto", CrossGroupRetry: true}
		require.NoError(t, auto.SetAutoGroups([]string{common.BaseVIPGroup}))
		require.NoError(t, model.DB.Model(&model.Token{Id: h.tokenID}).Updates(auto).Error)
		_, before, err := model.ListRiskAudit()
		require.NoError(t, err)
		// After the last failure, selection runs once more at retry index zero.
		reply := h.post(t, "/v1/chat/completions", relayTestBody)
		require.Len(t, h.upstream.captured(), 2)
		assert.GreaterOrEqual(t, reply.status, 400)
		assert.NotContains(t, reply.body, warning)
		_, after, err := model.ListRiskAudit()
		require.NoError(t, err)
		assert.Len(t, after, len(before)+1, "retries must retain audit deduplication per request")
	})
}

func TestRiskReplyForChatViaResponses(t *testing.T) {
	setupRelayRouterTestDB(t)
	setupRiskAudit(t)
	timeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = timeout })
	require.NoError(t, model.SaveRiskRule(model.RiskRule{
		Enabled: true, ErrorCode: "warning", Action: model.RiskAudit, UserMessage: "custom warning",
	}))
	const upstream = `data: {"type":"response.created","response":{"id":"resp_1","model":"gpt-test"}}

data: {"type":"response.output_text.delta","delta":"hello"}

data: {"type":"response.failed","response":{"status":"failed","error":{"type":"policy","code":"warning","message":"upstream warning"},"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}

data: [DONE]

`
	for _, stream := range []bool{false, true} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		c.Set("id", 42)
		c.Set("channel_id", 9)
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
			RelayFormat: types.RelayFormatOpenAI, IsStream: stream, DisablePing: true,
		}
		resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(upstream))}
		if !stream {
			_, failure := openai.OaiResponsesToChatBufferedStreamHandler(c, info, resp)
			require.NotNil(t, failure)
			assert.Equal(t, "custom warning", service.RiskClientError(c, failure).ToOpenAIError().Message)
			assert.Equal(t, "upstream warning", failure.ToOpenAIError().Message)
			continue
		}
		usage, failure := openai.OaiResponsesToChatStreamHandler(c, info, resp)
		require.Nil(t, failure)
		require.NotNil(t, usage)
		assert.Equal(t, 5, usage.TotalTokens)
		assert.Contains(t, recorder.Body.String(), "hello")
		assert.Contains(t, recorder.Body.String(), "custom warning")
		assert.NotContains(t, recorder.Body.String(), "upstream warning")
	}
}

func TestRiskAuditConcurrentAndExpired(t *testing.T) {
	setupRelayRouterTestDB(t)
	setupRiskAudit(t)
	event := model.RiskEvent{UserID: 42, ChannelID: 9, InboundSessionID: "one", ErrorCode: "policy"}
	var wg sync.WaitGroup
	for _, duration := range []int{15, 60, 0, 2, 1} {
		wg.Go(func() {
			assert.NoError(t, model.RecordRiskEvent(model.RiskRule{Action: model.RiskBlock, DurationMinutes: duration}, event))
		})
	}
	wg.Wait()
	blocks, count, err := model.ListRiskBlocks(0, 20)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	require.Len(t, blocks, 1)
	assert.Zero(t, blocks[0].ExpiresAt)
	require.NoError(t, model.DB.Model(&blocks[0]).Update("expires_at", time.Now().Unix()-1).Error)
	blocked, err := model.RiskSessionBlocked(t.Context(), 42, "one")
	require.NoError(t, err)
	assert.False(t, blocked)
	require.NoError(t, model.RecordRiskEvent(model.RiskRule{Action: model.RiskBlock, DurationMinutes: 1}, event))
	require.Error(t, model.ReleaseRiskBlock(blocks[0].ID, 19), "stale release must not remove a new block")
	blocked, err = model.RiskSessionBlocked(t.Context(), 42, "one")
	require.NoError(t, err)
	assert.True(t, blocked)
	_, events, err := model.ListRiskAudit()
	require.NoError(t, err)
	assert.Len(t, events, 6)
}

func TestRiskAuditEscalatesOnSameChannel(t *testing.T) {
	setupRelayRouterTestDB(t)
	setupRiskAudit(t)
	require.NoError(t, model.SaveRiskRule(model.RiskRule{Enabled: true, ErrorCode: "warning", StatusCode: 429, Action: model.RiskAudit, UserMessage: "custom warning"}))
	require.NoError(t, model.SaveRiskRule(model.RiskRule{Enabled: true, ErrorCode: "cyber-policy", Action: model.RiskBlock}))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("Session-Id", "inbound")
	c.Set("id", 42)
	c.Set("channel_id", 9)
	warning := []byte(`{"type":"error","code":"warning","status":429}`)
	require.False(t, service.ObserveRiskError(c, 200, warning))
	require.False(t, service.ObserveRiskError(c, 200, warning))
	assert.Equal(t, "custom warning", gjson.GetBytes(service.RiskClientPayload(c, warning), "message").String())
	delta := `{"type":"response.output_text.delta","delta":"warning"}`
	assert.Equal(t, delta, service.RiskClientEvent(c, delta))
	other := `{"type":"error","code":"warning","status":400,"message":"other"}`
	assert.Equal(t, other, service.RiskClientEvent(c, other))
	for _, unrelated := range []string{other, `{"type":"error","message":"missing code"}`} {
		require.False(t, service.ObserveRiskError(c, 200, []byte(unrelated)))
		assert.Equal(t, warning, service.RiskClientPayload(c, warning))
		require.False(t, service.ObserveRiskError(c, 200, warning))
	}
	service.ResetRiskReply(c)
	assert.Equal(t, warning, service.RiskClientPayload(c, warning))
	require.True(t, service.ObserveRiskError(c, 200, []byte(`{"type":"response.failed","response":{"error":{"code":"cyber-policy"}}}`)))
	require.True(t, service.ObserveRiskError(c, 200, []byte(`{"type":"error","code":"cyber-policy"}`)))
	_, events, err := model.ListRiskAudit()
	require.NoError(t, err)
	require.Len(t, events, 2)
	assert.Equal(t, model.RiskAudit, events[1].Action)
	assert.Equal(t, model.RiskBlock, events[0].Action)
	blocked, err := model.RiskSessionBlocked(t.Context(), 42, "inbound")
	require.NoError(t, err)
	assert.True(t, blocked)
}

func TestRiskAuditRuleManagement(t *testing.T) {
	setupRelayRouterTestDB(t)
	setupRiskAudit(t)
	engine := gin.New()
	engine.POST("/rules", controller.SaveRiskRule)
	engine.PUT("/rules/:id", controller.SaveRiskRule)
	engine.PUT("/order", controller.ReorderRiskRules)
	engine.GET("/", controller.GetRiskAudit)
	engine.GET("/blocks", controller.GetRiskBlocks)
	engine.DELETE("/rules/:id", controller.DeleteRiskRule)
	request := func(method, path, body string, want bool) gjson.Result {
		t.Helper()
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		require.Equal(t, 200, rec.Code)
		require.Equal(t, want, gjson.Get(rec.Body.String(), "success").Bool(), rec.Body.String())
		return gjson.Get(rec.Body.String(), "data")
	}
	for _, invalid := range []string{
		`{"id":1,"error_code":"x","action":"audit"}`,
		`{"error_code":"*","action":"block_session"}`,
		`{"error_code":"x","action":"audit","status_code":200}`,
		`{"error_code":"x","action":"block_session","duration_minutes":-1}`,
		`{"error_code":"x","action":"block_session","channel_id":-2}`,
		`{"error_code":"x","action":"other"}`,
		`{"error_code":"x","action":"audit"}{}`,
		`{"error_code":"x","action":"audit","user_message":"hello\u0000"}`,
		`{"error_code":"x","action":"audit","user_message":"` + strings.Repeat("界", 513) + `"}`,
	} {
		request("POST", "/rules", invalid, false)
	}
	request("POST", "/rules", `{"error_code":"policy","action":"audit","enabled":true,"user_message":"  Try again  "}`, true)
	request("POST", "/rules", `{"error_code":"policy","action":"block_session","channel_id":9,"status_code":403,"enabled":true}`, true)
	for _, tc := range []struct {
		channel, status int
		action          string
	}{{9, 403, model.RiskBlock}, {8, 403, model.RiskAudit}, {9, 429, model.RiskAudit}} {
		rule, ok := model.MatchRiskRule(tc.channel, tc.status, "POLICY")
		require.True(t, ok)
		assert.Equal(t, tc.action, rule.Action)
	}
	overview := request("GET", "/", "", true)
	require.Len(t, overview.Get("rules").Array(), 2)
	id := overview.Get("rules.0.id").String()
	auditID := overview.Get("rules.1.id").String()
	assert.Equal(t, "Try again", overview.Get("rules.1.user_message").String())
	reorder := fmt.Sprintf(`{"previous":[%s,%s],"ids":[%s,%s]}`, id, auditID, auditID, id)
	for _, invalid := range []string{
		`{}`,
		fmt.Sprintf(`{"previous":[%s,%s],"ids":[%s,%s]}`, id, auditID, auditID, auditID),
		fmt.Sprintf(`{"previous":[%s,%s],"ids":[%s,0]}`, id, auditID, auditID),
		fmt.Sprintf(`{"previous":[%s],"ids":[%s]}`, id, id),
	} {
		request("PUT", "/order", invalid, false)
	}
	request("PUT", "/order", reorder, true)
	request("PUT", "/order", reorder, false) // stale order
	for range 2 {
		rule, ok := model.MatchRiskRule(9, 403, "policy")
		require.True(t, ok)
		assert.Equal(t, model.RiskAudit, rule.Action)
		assert.Equal(t, "Try again", rule.UserMessage)
		require.NoError(t, model.InitRiskAudit())
	}
	request("POST", "/rules", `{"error_code":"policy","action":"block_session","enabled":true}`, true)
	assert.Equal(t, auditID, request("GET", "/", "", true).Get("rules.0.id").String())
	request("PUT", "/rules/"+id, `{"error_code":"policy","action":"block_session","enabled":false}`, true)
	rule, ok := model.MatchRiskRule(9, 403, "policy")
	require.True(t, ok)
	assert.Equal(t, model.RiskAudit, rule.Action)
	request("DELETE", "/rules/"+id, "", true)
	request("DELETE", "/rules/"+id, "", false)
	request("GET", "/blocks?page_size=-1", "", false)
}

func TestRiskAuditRequiresRootLogin(t *testing.T) {
	setupRelayRouterTestDB(t)
	setupRiskAudit(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.UserSession{}, &model.AuditLog{}))
	engine := gin.New()
	SetApiRouter(engine)
	for _, tc := range []struct {
		name string
		role int
		pat  bool
		want int
	}{
		{"anonymous", 0, false, 401}, {"admin", common.RoleAdminUser, false, 403},
		{"rootpat", common.RoleRootUser, true, 403}, {"root", common.RoleRootUser, false, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var token string
			if tc.role != 0 {
				user := model.User{Username: tc.name, AffCode: tc.name, Role: tc.role, Group: "default", Status: common.UserStatusEnabled, AuthVersion: 1}
				require.NoError(t, model.DB.Create(&user).Error)
				require.NoError(t, model.PublishUserAuthCache(user.Id))
				if tc.pat {
					suffix, err := common.GenerateRandomCharsKey(43)
					require.NoError(t, err)
					token = model.AccessTokenPrefix + suffix
					pat := model.UserAccessToken{Name: tc.name, TokenHash: model.AccessTokenFingerprint(token), TokenHint: model.AccessTokenHint(token)}
					require.NoError(t, pat.SetScopes([]string{"log:read"}))
					require.NoError(t, model.CreateUserAccessToken(user.Id, &pat, service.AccessTokenMaxPerUser))
				} else {
					bundle, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "test")
					require.NoError(t, err)
					token = bundle.AccessToken
				}
			}
			for _, method := range []string{"GET", "POST"} {
				path := "/api/risk-audit/"
				if method == "POST" {
					path += "rules"
				}
				req := httptest.NewRequest(method, path, strings.NewReader(`{"error_code":"policy","action":"audit","enabled":true}`))
				req.Header.Set("Content-Type", "application/json")
				if token != "" {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				rec := httptest.NewRecorder()
				engine.ServeHTTP(rec, req)
				require.Equal(t, tc.want, rec.Code, rec.Body.String())
				assert.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
				if rec.Code == 200 {
					assert.True(t, gjson.Get(rec.Body.String(), "success").Bool())
				}
			}
		})
	}
	rules, _, err := model.ListRiskAudit()
	require.NoError(t, err)
	assert.Len(t, rules, 1)
}
