package router

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type organizationRelayFixture struct {
	relayHarness
	org, member, standard, premium int
	opening                        int64
	selected                       atomic.Int64
}

func newOrganizationRelay(t *testing.T, upstream string, auto bool, balance int64) *organizationRelayFixture {
	t.Helper()
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	memory, batch, log, retry := common.MemoryCacheEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled, common.RetryTimes
	count, timeout, rate := constant.CountToken, constant.StreamingTimeout, setting.ModelRequestRateLimitEnabled
	common.MemoryCacheEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled, common.RetryTimes = false, false, true, 1
	constant.CountToken, constant.StreamingTimeout, setting.ModelRequestRateLimitEnabled = false, 30, false
	t.Cleanup(func() {
		common.MemoryCacheEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled, common.RetryTimes = memory, batch, log, retry
		constant.CountToken, constant.StreamingTimeout, setting.ModelRequestRateLimitEnabled = count, timeout, rate
	})
	service.InitHttpClient()
	db := model.DB
	require.NoError(t, db.AutoMigrate(
		&model.Channel{}, &model.Option{}, &model.Log{}, &model.QuotaData{}, &model.Task{},
		&model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}, &model.UserAccessToken{},
		&model.Site{}, &model.Organization{}, &model.OrganizationMember{}, &model.OrganizationMemberGroup{},
		&model.ModelGroup{}, &model.ModelGroupChannel{}, &model.ModelGroupModel{},
		&model.OrganizationContract{}, &model.ContractGroup{}, &model.ContractModelOverride{},
		&model.OrganizationWallet{}, &model.MemberUsagePeriod{}, &model.OrganizationCharge{}, &model.OrganizationLedger{},
	))
	org := model.Organization{Name: "Acme", Status: "active", BillingTimezone: "Asia/Shanghai"}
	require.NoError(t, db.Create(&org).Error)
	site := model.Site{Kind: model.SiteOrganization, PathKey: []byte("acme"), OrganizationID: &org.ID, Status: "active"}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.OrganizationWallet{OrganizationID: org.ID, Balance: balance}).Error)
	user := model.User{AccountType: model.AccountOrganization, OrganizationID: org.ID, Username: "employee", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "VIP5", Quota: 9100, UsedQuota: 31, Setting: `{"billing_preference":"subscription_first"}`}
	require.NoError(t, db.Create(&user).Error)
	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.UserSubscription{UserId: user.Id, AmountTotal: 8000, AmountUsed: 53,
		Status: "active", StartTime: now - 60, EndTime: now + 3600}).Error)
	member := model.OrganizationMember{UserID: user.Id, OrganizationID: org.ID, Status: model.MemberActive, LimitType: "monthly", LimitQuota: 1000}
	require.NoError(t, db.Create(&member).Error)
	contract := model.OrganizationContract{OrganizationID: org.ID, Version: 1, Mode: "floating", Status: "published", EffectiveAt: now - 60, ExpiresAt: now + 3600}
	require.NoError(t, db.Create(&contract).Error)
	require.NoError(t, db.Create(&[]model.Option{
		{Key: "ModelPrice", Value: `{"X":1,"Y":1}`}, {Key: "QuotaPerUnit", Value: "100"},
	}).Error)
	f := &organizationRelayFixture{org: org.ID, member: member.ID, opening: balance}
	f.userID = user.Id
	for position, code := range []string{"standard", "premium"} {
		ch := model.Channel{Key: code, Type: constant.ChannelTypeOpenAI, Group: "unrelated", Models: "X,Y",
			Status: common.ChannelStatusEnabled, Name: code, BaseURL: &upstream}
		ch.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: true})
		require.NoError(t, db.Create(&ch).Error)
		group := model.ModelGroup{Code: code, Name: code, Enabled: true, BaseRatio: float64(position + 1)}
		require.NoError(t, db.Create(&group).Error)
		require.NoError(t, db.Create(&model.ModelGroupModel{ModelGroupID: group.ID, Model: "X"}).Error)
		require.NoError(t, db.Create(&model.ModelGroupChannel{ModelGroupID: group.ID, ChannelID: ch.Id}).Error)
		require.NoError(t, db.Create(&model.ContractGroup{ContractID: contract.ID, ModelGroupID: group.ID, Enabled: true, Position: position}).Error)
		require.NoError(t, db.Create(&model.OrganizationMemberGroup{OrganizationID: org.ID, MemberID: member.ID, ModelGroupID: group.ID}).Error)
		if position == 0 {
			f.standard = group.ID
		} else {
			// Y exists on a second authorized group, outside the fixed key's group.
			require.NoError(t, db.Create(&model.ModelGroupModel{ModelGroupID: group.ID, Model: "Y"}).Error)
			f.premium = group.ID
		}
	}
	key := model.Token{SiteID: site.ID, OrganizationID: org.ID, MemberID: member.ID, UserId: user.Id, Group: "standard",
		Key: "employeekey", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 700}
	if auto {
		key.Group, key.CrossGroupRetry = "auto", true
	}
	require.NoError(t, db.Create(&key).Error)
	f.tokenID = key.Id
	engine := gin.New()
	engine.Use(siteRoute, middleware.RequestId())
	engine.Use(func(c *gin.Context) {
		c.Next()
		if common.GetContextKeyInt(c, constant.ContextKeyChannelId) != 0 {
			f.selected.Add(1)
		}
	})
	registerOrganizationRoutes(engine.Group("/api"))
	SetRelayRouter(engine)
	SetTaskPluginProtocolRouter(engine)
	SetTaskRouter(engine)
	handler := DispatchSite(engine)
	f.gateway = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.active.Add(1)
		defer f.active.Add(-1)
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(f.gateway.Close)
	return f
}

func (f *organizationRelayFixture) sendRequest(t *testing.T, path, body string, status int) string {
	t.Helper()
	return f.siteRequest(t, http.MethodPost, "/acme"+path, "sk-employeekey", body, status)
}

func (f *organizationRelayFixture) siteRequest(t *testing.T, method, path, credential, body string, status int) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, f.gateway.URL+path, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+credential)
	if req.URL.RequestURI() != path {
		// Keep the raw UTF-8 request target distinct from its escaped form on the wire.
		req.URL.Opaque = path
	}
	client := *f.gateway.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.Timeout = 10 * time.Second
	res, err := client.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	reply, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	f.waitIdle(t)
	require.Equal(t, status, res.StatusCode, "%s %s %s", method, path, reply)
	if status >= http.StatusBadRequest {
		assert.Empty(t, res.Header.Values("Set-Cookie"))
		assert.Empty(t, res.Header.Get("Location"))
	}
	return string(reply)
}

// Check all three layers while the upstream has the request, before any
// response bytes or usage have been sent back to the gateway.
func (f *organizationRelayFixture) held(t *testing.T, amount int64) {
	t.Helper()
	var wallet model.OrganizationWallet
	var key model.Token
	var period model.MemberUsagePeriod
	assert.NoError(t, model.DB.First(&wallet, f.org).Error)
	assert.NoError(t, model.DB.First(&key, f.tokenID).Error)
	assert.NoError(t, model.DB.Where("organization_id = ? AND member_id = ?", f.org, f.member).Take(&period).Error)
	assert.Equal(t, amount, wallet.Reserved)
	assert.Equal(t, amount, key.ReservedQuota)
	assert.Equal(t, amount, period.Reserved)
}

func (f *organizationRelayFixture) checkAccounting(t *testing.T, amount int64, settlements int) {
	t.Helper()
	db := model.DB
	f.held(t, 0)
	var wallet model.OrganizationWallet
	var key model.Token
	var period model.MemberUsagePeriod
	require.NoError(t, db.First(&wallet, f.org).Error)
	require.NoError(t, db.First(&key, f.tokenID).Error)
	require.NoError(t, db.Where("organization_id = ? AND member_id = ?", f.org, f.member).Take(&period).Error)
	assert.Equal(t, f.opening-amount, wallet.Balance)
	assert.EqualValues(t, 700-amount, key.RemainQuota)
	assert.EqualValues(t, amount, key.UsedQuota)
	assert.Equal(t, amount, period.Used)
	var count int64
	require.NoError(t, db.Model(&model.OrganizationLedger{}).Where("organization_id = ? AND kind = ?", f.org, model.OrgSettle).Count(&count).Error)
	assert.EqualValues(t, settlements, count)
	var user model.User
	var subscription model.UserSubscription
	require.NoError(t, db.First(&user, f.userID).Error)
	require.NoError(t, db.Where("user_id = ?", f.userID).Take(&subscription).Error)
	assert.Equal(t, 9100, user.Quota)
	assert.Equal(t, 31, user.UsedQuota)
	assert.EqualValues(t, 53, subscription.AmountUsed)
	require.NoError(t, db.Model(&model.SubscriptionPreConsumeRecord{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&count).Error)
	assert.Zero(t, count)
}

const organizationChat = `{"model":"X","messages":[{"role":"user","content":"hello"}]}`
const organizationResponse = `{"id":"resp_1","object":"response","model":"X","status":"completed","output":[],"usage":{"input_tokens":4,"output_tokens":2,"total_tokens":6}}`
const organizationCompleted = `{"type":"response.completed","response":` + organizationResponse + `}`

func TestOrganizationRelayHTTPAndStream(t *testing.T) {
	upstream := newFakeUpstream(t)
	f := newOrganizationRelay(t, upstream.URL, false, 500)
	upstream.respond = func(w http.ResponseWriter, _ int, req capturedRequest) {
		f.held(t, 100)
		assert.Equal(t, "Bearer standard", req.Header.Get("Authorization"))
		assert.Equal(t, "X", gjson.Get(req.Body, "model").String())
		switch req.URL {
		case "/v1/chat/completions":
			writeChat(w, req)
		case "/v1/responses":
			if gjson.Get(req.Body, "stream").Bool() {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: "+organizationCompleted+"\n\ndata: [DONE]\n\n")
			} else {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, organizationResponse)
			}
		default:
			t.Errorf("unexpected upstream path %q", req.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}
	f.sendRequest(t, "/v1/chat/completions", strings.Replace(organizationChat, `"X"`, `"Y"`, 1), http.StatusForbidden)
	f.sendRequest(t, "/v1/responses", `{"model":"X","input":"hi","background":true}`, http.StatusBadRequest)
	assert.Empty(t, upstream.captured())
	var count int64
	require.NoError(t, model.DB.Model(&model.OrganizationCharge{}).Count(&count).Error)
	assert.Zero(t, count)
	for i, tc := range []struct{ path, body, want string }{
		{"/v1/chat/completions", organizationChat, "chatcmpl-1"},
		{"/v1/chat/completions", strings.Replace(organizationChat, "{", `{"stream":true,`, 1), "[DONE]"},
		{"/v1/responses", `{"model":"X","input":"hi"}`, "resp_1"},
		{"/v1/responses", `{"model":"X","input":"hi","stream":true}`, "response.completed"},
	} {
		assert.Contains(t, f.sendRequest(t, tc.path, tc.body, http.StatusOK), tc.want)
		f.checkAccounting(t, int64(i+1)*100, i+1)
	}
	require.Len(t, upstream.captured(), 4)
	var charges []model.OrganizationCharge
	require.NoError(t, model.DB.Find(&charges).Error)
	require.Len(t, charges, 4)
	for _, charge := range charges {
		assert.Equal(t, f.standard, charge.ModelGroupID)
		assert.Equal(t, model.ChargeSettled, charge.Status)
		assert.EqualValues(t, 100, charge.Charged)
	}
}

func TestOrganizationRelayAutoRetry(t *testing.T) {
	for _, tc := range []struct {
		name             string
		balance          int64
		status, attempts int
	}{
		{"supplement", 500, http.StatusOK, 2},
		{"insufficient", 150, http.StatusForbidden, 1},
		{"revoked", 500, http.StatusForbidden, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := newFakeUpstream(t)
			f := newOrganizationRelay(t, upstream.URL, true, tc.balance)
			upstream.respond = func(w http.ResponseWriter, n int, req capturedRequest) {
				if n == 1 {
					assert.Equal(t, "Bearer standard", req.Header.Get("Authorization"))
					f.held(t, 100)
					if tc.name == "revoked" {
						// Revoke only the next group while the first request is in flight.
						result := model.DB.Where("organization_id = ? AND member_id = ? AND model_group_id = ?", f.org, f.member, f.premium).Delete(&model.OrganizationMemberGroup{})
						assert.NoError(t, result.Error)
						assert.EqualValues(t, 1, result.RowsAffected)
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = io.WriteString(w, `{"error":{"type":"server_error","message":"temporarily unavailable"}}`)
					return
				}
				assert.Equal(t, "Bearer premium", req.Header.Get("Authorization"))
				f.held(t, 200)
				writeChat(w, req)
			}
			f.sendRequest(t, "/v1/chat/completions", organizationChat, tc.status)
			require.Len(t, upstream.captured(), tc.attempts)
			var charges []model.OrganizationCharge
			require.NoError(t, model.DB.Find(&charges).Error)
			require.Len(t, charges, 1)
			if tc.attempts == 2 {
				assert.Equal(t, f.premium, charges[0].ModelGroupID)
				assert.Equal(t, model.ChargeSettled, charges[0].Status)
				f.checkAccounting(t, 200, 1)
			} else {
				assert.Equal(t, model.ChargeReleased, charges[0].Status)
				assert.Equal(t, f.standard, charges[0].ModelGroupID)
				var raised int64
				require.NoError(t, model.DB.Model(&model.OrganizationLedger{}).Where("reserved_delta > ?", 0).Count(&raised).Error)
				assert.EqualValues(t, 1, raised)
				f.checkAccounting(t, 0, 0)
			}
		})
	}
}

func TestOrganizationRelayWebSocketRevocation(t *testing.T) {
	var sent atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/responses", r.URL.Path)
		assert.Equal(t, "Bearer standard", r.Header.Get("Authorization"))
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if !assert.NoError(t, err) {
			return
		}
		defer ws.Close()
		for {
			_, data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			turn := sent.Add(1)
			assert.Equal(t, "X", gjson.GetBytes(data, "model").String())
			done := strings.Replace(organizationCompleted, "resp_1", fmt.Sprintf("resp_%d", turn), 1)
			if err := ws.WriteMessage(websocket.TextMessage, []byte(done)); err != nil {
				return
			}
		}
	}))
	t.Cleanup(upstream.Close)
	f := newOrganizationRelay(t, upstream.URL, false, 500)
	headers := http.Header{"Authorization": []string{"Bearer sk-employeekey"}}
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.gateway.URL, "http")+"/acme/v1/responses", headers)
	require.NoError(t, err)
	t.Cleanup(func() {
		client.Close()
		f.waitIdle(t)
	})
	create := func() gjson.Result {
		t.Helper()
		require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"X","input":"hello"}`)))
		require.NoError(t, client.SetReadDeadline(time.Now().Add(5*time.Second)))
		_, message, err := client.ReadMessage()
		require.NoError(t, err)
		return gjson.ParseBytes(message)
	}
	for turn := int64(1); turn <= 2; turn++ {
		completed := create()
		require.Equal(t, "response.completed", completed.Get("type").String(), completed.Raw)
		assert.Equal(t, fmt.Sprintf("resp_%d", turn), completed.Get("response.id").String())
		require.Eventually(t, func() bool {
			var n int64
			return model.DB.Model(&model.OrganizationCharge{}).Where("status = ?", model.ChargeSettled).Count(&n).Error == nil && n == turn
		}, 5*time.Second, 10*time.Millisecond)
	}
	require.NoError(t, model.DB.Model(&model.OrganizationMember{}).Where("id = ?", f.member).Update("status", model.MemberDisabled).Error)
	rejected := create()
	require.Equal(t, "error", rejected.Get("type").String(), rejected.Raw)
	assert.Contains(t, []int64{http.StatusForbidden, http.StatusUnauthorized}, rejected.Get("status").Int())
	assert.EqualValues(t, 2, sent.Load())
	f.checkAccounting(t, 200, 2)
}

const organizationTaskPlugin = `
export const meta = {
    apiVersion:1, key:"org-task", name:"Organization Task", version:"1.0.0", author:{name:"Test"},
    models:["X"], fetchMode:"per_task", usageSchema:{seconds:{type:"number", unit:"second"}}
};
export function buildSubmitRequest(ctx) {
    return {url:ctx.baseUrl+"/submit",method:"POST",body:{seconds:ctx.requestBody.seconds},action:"text_to_video"};
}
export function parseSubmitResponse(ctx, resp) {return {taskId:resp.body.id, taskData:{accepted:true}};}
export function extractUsage(ctx) {return {seconds:ctx.requestBody.seconds};}
export function buildQueryRequest(ctx) {return {url:ctx.baseUrl+"/query/"+ctx.taskId,method:"GET"};}
export function parseTaskResult(ctx, body) {return {taskId:body.id, status:body.status, progress:"100%"};}
export function extractUsageOnComplete(ctx, result, body) {return {seconds:body.seconds};}
export function listArtifacts() {return [{key:"movie", type:"video", mimeType:"video/mp4"}];}
export function buildContentRequest(ctx) {return {url:ctx.baseUrl+"/bytes", method:"GET"};}
`

func newOrganizationTask(t *testing.T, terminal string) (*organizationRelayFixture, *model.Task) {
	t.Helper()
	upstream := newFakeUpstream(t)
	registerRelayPlugin(t, organizationTaskPlugin)
	f := newOrganizationRelay(t, upstream.URL, false, 600)
	previous, timeout, limit := service.GetTaskAdaptorFunc, constant.TaskTimeoutMinutes, constant.TaskQueryLimit
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		return relay.GetTaskAdaptor(platform)
	}
	constant.TaskQueryLimit, constant.TaskTimeoutMinutes = 10, 0
	fetch := system_setting.GetFetchSetting()
	oldFetch := *fetch
	host, err := url.Parse(upstream.URL)
	require.NoError(t, err)
	fetch.EnableSSRFProtection, fetch.AllowPrivateIp, fetch.AllowedPorts = true, true, []string{host.Port()}
	t.Cleanup(func() {
		service.GetTaskAdaptorFunc, constant.TaskTimeoutMinutes, constant.TaskQueryLimit = previous, timeout, limit
		*fetch = oldFetch
	})
	upstream.respond = func(w http.ResponseWriter, _ int, req capturedRequest) {
		w.Header().Set("Content-Type", "application/json")
		switch req.URL {
		case "/submit":
			f.held(t, 200)
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"id":"provider-id"}`)
		case "/query/provider-id":
			_, _ = fmt.Fprintf(w, `{"id":"provider-id","status":%q,"seconds":3}`, terminal)
		case "/bytes":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = io.WriteString(w, "clip")
		default:
			t.Errorf("unexpected request %s", req.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}
	db := model.DB
	var channel model.Channel
	require.NoError(t, db.Where("name = ?", "standard").Take(&channel).Error)
	channel.Type, channel.Models = constant.ChannelTypeTaskPlugin, "X"
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "org-task"})
	require.NoError(t, db.Save(&channel).Error)
	require.NoError(t, db.Create(&model.Option{Key: "billing_setting.plugin_billing_expr", Value: `{"org-task::X":"tier(\"job\",u(\"seconds\") * 1)"}`}).Error)
	const path = "/v1/tasks/org-task"
	f.sendRequest(t, path, `{"model":"Y","seconds":2}`, http.StatusForbidden)
	assert.Empty(t, upstream.captured())
	// Admit one second before the first day of this month in the tenant's zone.
	zone, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	now := time.Now().In(zone)
	monthEnd := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, zone).Add(-time.Second)
	require.NoError(t, db.Model(&model.OrganizationContract{}).Where("organization_id = ?", f.org).Update("effective_at", monthEnd.Unix()-60).Error)
	originalClock := db.Config.NowFunc
	db.Config.NowFunc = func() time.Time { return monthEnd }
	defer func() { db.Config.NowFunc = originalClock }()
	reply := f.sendRequest(t, path, `{"model":"X","seconds":2}`, http.StatusOK)
	id := gjson.Get(reply, "task_id").String()
	require.NotEmpty(t, id)
	assert.NotContains(t, reply, "provider-id")
	var task model.Task
	require.NoError(t, db.Where("task_id = ?", id).Take(&task).Error)
	require.Equal(t, f.org, task.OrganizationID)
	require.Equal(t, f.member, task.MemberID)
	require.NotEmpty(t, task.OrganizationChargeID)
	require.Equal(t, service.BillingSourceOrganization, task.PrivateData.BillingSource)
	require.Equal(t, 200, task.Quota)
	f.held(t, 200)
	return f, &task
}

func TestOrganizationTaskOriginalPeriodAndPrice(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	// The primary database clock crosses the month boundary after admission.
	f, task := newOrganizationTask(t, "SUCCESS")
	db := model.DB
	charge, err := task.OrganizationCharge()
	require.NoError(t, err)
	first, err := time.ParseInLocation("2006-01", charge.Period, zone)
	require.NoError(t, err)
	next := first.AddDate(0, 1, 0)
	originalClock := db.Config.NowFunc
	db.Config.NowFunc = func() time.Time { return next }
	t.Cleanup(func() { db.Config.NowFunc = originalClock })
	require.NoError(t, db.Model(&model.OrganizationMember{}).Where("id = ?", task.MemberID).Update("status", model.MemberDisabled).Error)
	require.NoError(t, db.Model(&model.Token{}).Where("id = ?", task.PrivateData.TokenId).Update("status", common.TokenStatusDisabled).Error)
	require.NoError(t, db.Model(&model.OrganizationContract{}).Where("id = ?", charge.ContractID).Updates(map[string]any{"version": 2, "status": "expired"}).Error)
	require.NoError(t, db.Model(&model.ModelGroup{}).Where("id = ?", charge.ModelGroupID).Update("base_ratio", 5).Error)
	require.NoError(t, db.Model(&model.Option{}).Where(map[string]any{"key": "billing_setting.plugin_billing_expr"}).Update("value", "{}").Error)
	require.Equal(t, 1, service.RunTaskPollingOnce(t.Context(), nil).UnfinishedTasks)
	require.NoError(t, db.First(task, task.ID).Error)
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), task.Status)
	require.Equal(t, 300, task.Quota)
	won, err := service.FinishOrganizationTask(task, model.TaskStatusNotStart, &relaycommon.TaskInfo{
		Status: "SUCCESS", UsageFacts: map[string]any{"seconds": 3.0},
	})
	require.NoError(t, err)
	assert.False(t, won)
	assert.False(t, service.RefundTaskQuota(t.Context(), task, "duplicate failure"))
	assert.False(t, service.RecalculateTaskQuotaByTokens(t.Context(), task, 999))
	f.checkAccounting(t, 300, 1)
	var periods []model.MemberUsagePeriod
	require.NoError(t, db.Find(&periods).Error)
	require.Len(t, periods, 1)
	assert.Equal(t, first.Format("2006-01"), periods[0].Period)
	var key model.Token
	require.NoError(t, db.First(&key, f.tokenID).Error)
	assert.Equal(t, common.TokenStatusDisabled, key.Status)
}

func TestOrganizationTaskFailureAndBrokenSnapshot(t *testing.T) {
	for _, tc := range []string{"failure", "timeout", "price", "facts"} {
		t.Run(tc, func(t *testing.T) {
			f, task := newOrganizationTask(t, "FAILURE")
			db := model.DB
			switch tc {
			case "price":
				require.NoError(t, db.Model(&model.OrganizationCharge{}).Where("charge_id = ?", task.OrganizationChargeID).Update("price_snapshot", "{}").Error)
			case "facts":
				task.PrivateData.BillingContext.TieredSnapshot.UsageFacts["seconds"] = 1.0
				require.NoError(t, db.Save(task).Error)
			case "timeout":
				constant.TaskTimeoutMinutes = 1
				require.NoError(t, db.Model(task).Update("submit_time", time.Now().Add(-time.Hour).Unix()).Error)
			}
			service.RunTaskPollingOnce(t.Context(), nil)
			charge, err := task.OrganizationCharge()
			require.NoError(t, err)
			if tc == "failure" {
				assert.Equal(t, model.ChargeReleased, charge.Status)
				f.checkAccounting(t, 0, 0)
			} else {
				assert.Equal(t, model.ChargeReview, charge.Status)
				f.held(t, 200)
			}
			assert.False(t, service.RecalculateTaskQuotaByTokens(t.Context(), task, 1000))
		})
	}
}

func TestOrganizationTaskArtifactAccess(t *testing.T) {
	f, task := newOrganizationTask(t, "SUCCESS")
	service.RunTaskPollingOnce(t.Context(), nil)
	previousSecret, previousURL := common.CryptoSecret, system_setting.TaskPublicAddress
	common.CryptoSecret, system_setting.TaskPublicAddress = "organization-artifact-test", f.gateway.URL
	t.Cleanup(func() { common.CryptoSecret, system_setting.TaskPublicAddress = previousSecret, previousURL })
	retail := model.SiteRetail
	db := model.DB
	require.NoError(t, db.Create(&model.Site{Kind: retail, SystemKey: &retail, PathKey: []byte(retail), Status: "active"}).Error)
	read := func(path, key string, status int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.gateway.URL+path, nil)
		require.NoError(t, err)
		if key != "" {
			req.Header.Set("Authorization", "Bearer sk-"+key)
		}
		res, err := f.gateway.Client().Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		require.Equal(t, status, res.StatusCode, "%s", body)
		return string(body)
	}
	path := "/acme/v1/tasks/" + task.TaskID
	require.Equal(t, "SUCCESS", gjson.Get(read(path, "employeekey", 200), "status").String())
	artifacts := read(path+"/artifacts", "employeekey", 200)
	link, err := url.Parse(gjson.Get(artifacts, "artifacts.0.content_url").String())
	require.NoError(t, err)
	assert.Equal(t, f.gateway.URL, link.Scheme+"://"+link.Host)
	require.Equal(t, path+"/artifacts/movie/content", link.Path)
	require.NotEmpty(t, link.Query().Get("access"))
	assert.Equal(t, "clip", read(link.RequestURI(), "", 200))
	read(strings.Replace(link.RequestURI(), "/acme/", "/retail/", 1), "", 404)
	require.NoError(t, db.Create(&model.Token{SiteID: task.SiteID, OrganizationID: f.org, MemberID: f.member, UserId: f.userID,
		Key: "otherkey", Group: "standard", Status: common.TokenStatusEnabled, UnlimitedQuota: true, ExpiredTime: -1}).Error)
	read(path, "otherkey", 404)
	read(link.Path, "otherkey", 404)
	require.NoError(t, db.Model(&model.OrganizationMember{}).Where("id = ?", f.member).Update("status", model.MemberDisabled).Error)
	read(link.RequestURI(), "", 404)
}

func TestOrganizationRelayChineseSite(t *testing.T) {
	upstream := newFakeUpstream(t)
	f := newOrganizationRelay(t, upstream.URL, false, 500)
	db := model.DB
	const prefix = "甲公司"
	var site model.Site
	require.NoError(t, db.Where("organization_id = ?", f.org).Take(&site).Error)
	require.NoError(t, db.Model(&site).Update("path_key", []byte(prefix)).Error)
	for _, address := range []string{prefix, url.PathEscape(prefix)} {
		reply := f.siteRequest(t, http.MethodPost, "/"+address+"/v1/chat/completions", "sk-employeekey", organizationChat, http.StatusOK)
		assert.Equal(t, "chatcmpl-1", gjson.Get(reply, "id").String())
	}
	requests := upstream.captured()
	require.Len(t, requests, 2)
	for _, req := range requests {
		assert.Equal(t, http.MethodPost, req.Method)
		assert.Equal(t, "/v1/chat/completions", req.URL)
		assert.Equal(t, "Bearer standard", req.Header.Get("Authorization"))
	}
	assert.EqualValues(t, 2, f.selected.Load())
	var charges []model.OrganizationCharge
	require.NoError(t, db.Find(&charges).Error)
	require.Len(t, charges, 2)
	for _, charge := range charges {
		assert.Equal(t, site.ID, charge.SiteID)
		assert.Equal(t, f.org, charge.OrganizationID)
		assert.Equal(t, f.member, charge.MemberID)
		assert.Equal(t, f.tokenID, charge.TokenID)
	}
	f.checkAccounting(t, 200, 2)
}

func TestOrganizationRelayCrossSite(t *testing.T) {
	upstream := newFakeUpstream(t)
	f := newOrganizationRelay(t, upstream.URL, false, 500)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.UserSession{}))
	beta := model.Organization{Name: "Beta", Status: "active"}
	require.NoError(t, db.Create(&beta).Error)
	require.NoError(t, db.Create(&model.OrganizationWallet{OrganizationID: beta.ID, Balance: 400}).Error)
	require.NoError(t, db.Create(&model.Site{Kind: model.SiteOrganization, PathKey: []byte("beta"), OrganizationID: &beta.ID, Status: "active"}).Error)
	retail, platform := model.SiteRetail, model.SitePlatform
	store := model.Site{Kind: retail, PathKey: []byte(retail), SystemKey: &retail, Status: "active"}
	require.NoError(t, db.Create(&store).Error)
	require.NoError(t, db.Create(&model.Site{Kind: platform, PathKey: []byte(platform), SystemKey: &platform, Status: "active"}).Error)
	personal := model.User{AccountType: model.AccountPersonal, Username: "shopper", AffCode: "shopper", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Quota: 600}
	require.NoError(t, db.Create(&personal).Error)
	key := model.Token{SiteID: store.ID, UserId: personal.Id, Key: "shopperkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 300}
	require.NoError(t, db.Create(&key).Error)

	// Both credentials must work on their home site before a cross-site denial is meaningful.
	valid, err := model.ValidateSiteToken(model.WithSite(t.Context(), &store), key.Key)
	require.NoError(t, err)
	require.Equal(t, key.Id, valid.Id)
	catalog := f.siteRequest(t, http.MethodGet, "/acme/v1/models", "sk-employeekey", "", http.StatusOK)
	require.Equal(t, "X", gjson.Get(catalog, "data.0.id").String())
	var employeeKey model.Token
	require.NoError(t, db.First(&employeeKey, f.tokenID).Error)
	session, err := service.CreateSiteLoginSession(employeeKey.Binding(), f.userID, 0, "password", "127.0.0.1", "test")
	require.NoError(t, err)
	overview := f.siteRequest(t, http.MethodGet, "/acme/api/organization/overview", session.AccessToken, "", http.StatusOK)
	require.EqualValues(t, f.member, gjson.Get(overview, "data.member_id").Int())
	assert.False(t, gjson.Get(overview, "data.admin").Bool())

	for _, tc := range []struct {
		path, credential string
		status           int
	}{
		{"/beta", "sk-employeekey", http.StatusForbidden},
		{"/retail", "sk-employeekey", http.StatusForbidden},
		{"/platform", "sk-employeekey", http.StatusNotFound},
		{"/acme", "sk-shopperkey", http.StatusForbidden},
	} {
		for _, req := range []struct{ method, route, body string }{
			{http.MethodGet, "/v1/models", ""},
			{http.MethodPost, "/v1/chat/completions", organizationChat},
		} {
			reply := f.siteRequest(t, req.method, tc.path+req.route, tc.credential, req.body, tc.status)
			assert.Empty(t, reply, tc.path+req.route)
		}
	}
	for _, path := range []string{"/platform/api/admin/organizations", "/beta/api/organization/overview"} {
		reply := f.siteRequest(t, http.MethodGet, path, session.AccessToken, "", http.StatusForbidden)
		assert.False(t, gjson.Get(reply, "success").Bool())
		assert.False(t, gjson.Get(reply, "data").Exists())
		assert.NotContains(t, reply, beta.Name)
	}
	f.siteRequest(t, http.MethodGet, "/acme/api/admin/organizations", session.AccessToken, "", http.StatusNotFound)
	assert.Zero(t, f.selected.Load())
	assert.Empty(t, upstream.captured())
	for _, table := range []any{&model.OrganizationCharge{}, &model.OrganizationLedger{}, &model.MemberUsagePeriod{}, &model.SubscriptionPreConsumeRecord{}} {
		var n int64
		require.NoError(t, db.Model(table).Count(&n).Error)
		assert.Zero(t, n, "%T", table)
	}
	for orgID, opening := range map[int]int64{f.org: f.opening, beta.ID: 400} {
		var wallet model.OrganizationWallet
		require.NoError(t, db.Where("organization_id = ?", orgID).Take(&wallet).Error)
		assert.Equal(t, opening, wallet.Balance)
		assert.Zero(t, wallet.Reserved)
	}
	for id, remaining := range map[int]int{f.tokenID: 700, key.Id: key.RemainQuota} {
		var saved model.Token
		require.NoError(t, db.First(&saved, id).Error)
		assert.Equal(t, remaining, saved.RemainQuota)
		assert.Zero(t, saved.ReservedQuota)
		assert.Zero(t, saved.UsedQuota)
	}
	var account model.User
	require.NoError(t, db.First(&account, personal.Id).Error)
	assert.Equal(t, personal.Quota, account.Quota)
	assert.Zero(t, account.UsedQuota)
}

func TestOrganizationRelayAutoRetryWithinGroup(t *testing.T) {
	upstream := newFakeUpstream(t)
	f := newOrganizationRelay(t, upstream.URL, true, 500)
	// Prefer the existing channel deterministically, then try the group's backup.
	db := model.DB
	require.NoError(t, db.Model(&model.Channel{}).Where("name = ?", "standard").Update("priority", 10).Error)
	backup := model.Channel{Key: "fallback", Name: "fallback", Type: constant.ChannelTypeOpenAI, Group: "unrelated", Models: "X", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL}
	require.NoError(t, db.Create(&backup).Error)
	require.NoError(t, db.Create(&model.ModelGroupChannel{ModelGroupID: f.standard, ChannelID: backup.Id}).Error)
	upstream.respond = func(w http.ResponseWriter, attempt int, req capturedRequest) {
		f.held(t, 100)
		if attempt == 1 {
			assert.Equal(t, "Bearer standard", req.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"type":"server_error","message":"temporarily unavailable"}}`)
			return
		}
		assert.Equal(t, "Bearer fallback", req.Header.Get("Authorization"))
		writeChat(w, req)
	}
	f.sendRequest(t, "/v1/chat/completions", organizationChat, http.StatusOK)
	require.Len(t, upstream.captured(), 2)
	var charges []model.OrganizationCharge
	require.NoError(t, db.Find(&charges).Error)
	require.Len(t, charges, 1)
	assert.Equal(t, f.standard, charges[0].ModelGroupID)
	assert.Equal(t, backup.Id, charges[0].ChannelID)
	f.checkAccounting(t, 100, 1)
}
