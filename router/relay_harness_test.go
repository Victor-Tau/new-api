package router

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MoeForge/moego/regexp"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const (
	relayTestToken = "providerrelaytoken"
	relayTestModel = "gpt-4o-mini"
	relayTestBody  = `{"model":"` + relayTestModel + `","messages":[{"role":"user","content":"hello there"}],"max_tokens":32}`
	chatReply      = `{"id":"chatcmpl-1","object":"chat.completion","created":1730000000,"model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":2000,"total_tokens":3000}}`
	chatStream     = "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1730000000,\"model\":\"gpt-4o-mini\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hi\"},\"finish_reason\":null}]}\n\n" +
		"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1730000000,\"model\":\"gpt-4o-mini\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1730000000,\"model\":\"gpt-4o-mini\",\"choices\":[],\"usage\":{\"prompt_tokens\":1000,\"completion_tokens\":2000,\"total_tokens\":3000}}\n\n" +
		"data: [DONE]\n\n"
)

type capturedRequest struct {
	Method string
	URL    string
	Header http.Header
	Body   string
}

// fakeUpstream records every request and answers with respond.
type fakeUpstream struct {
	*httptest.Server
	mu       sync.Mutex
	requests []capturedRequest
	respond  func(w http.ResponseWriter, attempt int, request capturedRequest)
}

func newFakeUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	upstream := &fakeUpstream{respond: func(w http.ResponseWriter, _ int, request capturedRequest) { writeChat(w, request) }}
	upstream.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		request := capturedRequest{Method: r.Method, URL: r.URL.String(), Header: r.Header.Clone(), Body: string(body)}
		upstream.mu.Lock()
		upstream.requests = append(upstream.requests, request)
		attempt := len(upstream.requests)
		upstream.mu.Unlock()
		upstream.respond(w, attempt, request)
	}))
	t.Cleanup(upstream.Close)
	return upstream
}

func (u *fakeUpstream) captured() []capturedRequest {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]capturedRequest(nil), u.requests...)
}

func (u *fakeUpstream) reset() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.requests = nil
}

func writeChat(w http.ResponseWriter, request capturedRequest) {
	if strings.Contains(request.Body, `"stream":true`) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, chatStream)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, chatReply)
}

type relayHarness struct {
	gateway  *httptest.Server
	upstream *fakeUpstream
	userID   int
	tokenID  int
	active   atomic.Int64
}

// waitIdle waits for the gateway's handlers and the background work they
// started, such as a refund, to finish: a client may read a whole reply
// before its handler settled the bill.
func (h *relayHarness) waitIdle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.active.Load() > 0 || gopool.WorkerCount() > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the gateway did not finish its work")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func newRelayHarness(t *testing.T, handlers ...gin.HandlerFunc) *relayHarness {
	t.Helper()
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	ratio_setting.InitRatioSettings()
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Log{}, &model.Option{}, &model.Task{}, &model.QuotaData{},
		&model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}, &model.UserAccessToken{}))
	previousMemory, previousLog, previousBatch, previousTimeout := common.MemoryCacheEnabled, common.LogConsumeEnabled, common.BatchUpdateEnabled, constant.StreamingTimeout
	common.MemoryCacheEnabled, common.LogConsumeEnabled, common.BatchUpdateEnabled, constant.StreamingTimeout = true, true, false, 30
	t.Cleanup(func() {
		common.MemoryCacheEnabled, common.LogConsumeEnabled, common.BatchUpdateEnabled, constant.StreamingTimeout = previousMemory, previousLog, previousBatch, previousTimeout
	})
	service.InitHttpClient()
	user := model.User{Username: "provider-relay", Status: common.UserStatusEnabled, Group: "VIP2", Quota: 100_000_000}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: relayTestToken, Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 100_000_000}
	require.NoError(t, model.DB.Create(&token).Error)
	engine := gin.New()
	engine.Use(handlers...)
	SetRelayRouter(engine)
	harness := &relayHarness{upstream: newFakeUpstream(t), userID: user.Id, tokenID: token.Id}
	harness.gateway = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		harness.active.Add(1)
		defer harness.active.Add(-1)
		engine.ServeHTTP(w, r)
	}))
	t.Cleanup(harness.gateway.Close)
	return harness
}

func (h *relayHarness) newChannel(channelType int, key string) *model.Channel {
	baseURL := h.upstream.URL
	return &model.Channel{Type: channelType, Key: key, Status: common.ChannelStatusEnabled, Name: "relay", Models: relayTestModel, Group: common.BaseVIPGroup, BaseURL: &baseURL}
}

func (h *relayHarness) install(t *testing.T, channel *model.Channel) *model.Channel {
	t.Helper()
	require.NoError(t, model.DB.Where("1 = 1").Delete(&model.Ability{}).Error)
	require.NoError(t, model.DB.Where("1 = 1").Delete(&model.Channel{}).Error)
	channel.Id = 0
	require.NoError(t, channel.Insert())
	model.InitChannelCache()
	return channel
}

type relayOutcome struct {
	status int
	header http.Header
	body   string
	quota  int
	log    model.Log
}

func (h *relayHarness) post(t *testing.T, path, body string) relayOutcome {
	t.Helper()
	return h.send(t, path, "application/json", body)
}

func (h *relayHarness) send(t *testing.T, path, contentType, body string) relayOutcome {
	t.Helper()
	var before model.Token
	require.NoError(t, model.DB.First(&before, h.tokenID).Error)
	var lastLog int
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Select("COALESCE(MAX(id), 0)").Scan(&lastLog).Error)

	request, err := http.NewRequest(http.MethodPost, h.gateway.URL+path, strings.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer "+relayTestToken)
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("X-Client-Trace", "trace-1")
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	received, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	h.waitIdle(t)

	outcome := relayOutcome{status: response.StatusCode, header: response.Header, body: string(received)}
	var after model.Token
	require.NoError(t, model.DB.First(&after, h.tokenID).Error)
	outcome.quota = before.RemainQuota - after.RemainQuota
	_ = model.LOG_DB.Where("id > ? AND type = ?", lastLog, model.LogTypeConsume).Order("id DESC").First(&outcome.log).Error
	return outcome
}

var volatileReplyFields = regexp.MustCompile(`"(id|created|created_at|response_id|item_id)":("[^"]*"|\d+)`)

func normalizedReply(text string) string {
	return volatileReplyFields.ReplaceAllString(text, `"$1":0`)
}
