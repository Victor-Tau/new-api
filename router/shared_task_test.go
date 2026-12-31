package router

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/sharedrelay"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	driver "github.com/QuantumNous/new-api/relay/channel/task/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const taskDriver = `
export const meta = {
  apiVersion: 1, key: "domain-test", name: "Domain Test", version: "1.0.0",
  author: {name: "Test"},channelTypes: [1001], models: ["test-task"], fetchMode: "per_task",
  protocols: ["openai_video"],usageSchema:{seconds:{type:"number",unit:"second"}}
}
export function buildSubmitRequest(ctx) {
  if (!ctx.requestBody.prompt) throw new Error("missing prompt")
  return {url:ctx.baseUrl+"/submit",method:"POST",headers:{"X-Provider":ctx.apiKey},body:{prompt:ctx.requestBody.prompt},action:"video",model:"test-task"}
}
export function parseSubmitResponse(ctx, resp) {return {taskId:resp.body.id,taskData:{accepted:true}}}
export function extractUsage(){return {seconds:2}}
export function buildQueryRequest(ctx){return {url:ctx.baseUrl+"/tasks/"+ctx.taskId,method:"GET",headers:{"X-Provider":ctx.apiKey}}}
export function parseTaskResult(ctx,body){return {taskId:body.id,status:"SUCCESS",progress:"100%",url:body.url}}
export function listArtifacts(){return []}
export function buildContentRequest(){throw new Error("artifact_not_found")}
export const protocols={openai_video:{
 decodeRequest:function(ctx){return {kind:"submit",model:ctx.model,requestBody:ctx.body.value}},
 render:function(ctx,task){return {id:task.task_id,status:"completed"}}
}}
`

func TestSharedTaskCutover(t *testing.T) {
	if os.Getenv("TEST_DOMAIN_DATABASES") != "1" {
		t.Skip("requires isolated PostgreSQL")
	}
	owner := os.Getenv("TEST_TASK_OWNER")
	if owner == "" {
		for _, site := range []string{domain.Retail, domain.Enterprise} {
			t.Run(site, func(t *testing.T) {
				cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSharedTaskCutover$")
				cmd.Env = append(os.Environ(), "TEST_TASK_OWNER="+site)
				out, err := cmd.CombinedOutput()
				require.NoError(t, err, "%s", out)
			})
		}
		return
	}
	prefix, token := setupSharedSite(t, owner)
	site, err := model.SiteByPath(model.DB, prefix)
	require.NoError(t, err)
	require.Equal(t, token.SiteID, site.ID)
	group, other := "VIP0", domain.Enterprise
	if owner == domain.Enterprise {
		group, other = token.Group, domain.Retail
	}
	plugin := registerRelayPlugin(t, taskDriver)
	var calls atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "private-key", r.Header.Get("X-Provider"))
		assert.Empty(t, r.Header.Get("Cookie"))
		assert.NotContains(t, r.Header.Get("Authorization"), token.Key)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/submit":
			var pending model.TaskDispatch
			assert.NoError(t, model.DB.Where("state = 'pending' AND site_id = ?", token.SiteID).Take(&pending).Error)
			assert.Equal(t, token.OrganizationID, pending.OrganizationID)
			assert.Equal(t, token.MemberID, pending.MemberID)
			assert.Equal(t, group, pending.Group)
			assert.Equal(t, 200, pending.Reserved)
			assertSharedTaskHold(t, owner, token)
			_, _ = io.WriteString(w, `{"id":"provider-id"}`)
		case "/tasks/provider-id":
			_, _ = io.WriteString(w, `{"id":"provider-id","url":"https://example.org/asset"}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer upstream.Close()
	startChatExecutor(t, upstream, owner)
	a := driver.New(plugin)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(model.WithSite(t.Context(), site), http.MethodPost, "/v1/videos", strings.NewReader("{}"))
	c.Request.Header.Set("Authorization", "Bearer "+token.Key)
	c.Request.Header.Set("Cookie", "session=site-secret")
	c.Set("task_request", map[string]any{"prompt": "render"})
	info := &relaycommon.RelayInfo{RequestId: common.NewRequestId(), UsingGroup: group, UserId: token.UserId, TokenId: token.Id, TokenKey: token.Key,
		ForcePreConsume: true, RelayFormat: types.RelayFormatTask, OriginModelName: "test-task",
		ChannelMeta:   &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeTaskPlugin, ChannelId: 10, UpstreamModelName: "test-task"},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: model.GenerateTaskID()},
	}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.Zero(t, calls.Load())
	facts, err := a.ExtractUsageFactsValidated(c, info)
	require.NoError(t, err)
	assert.EqualValues(t, 2, facts["seconds"])
	settlement := info.PublicTaskID
	if owner == domain.Enterprise {
		settlement = reserveEnterpriseSharedTask(t, c, info, facts)
	} else {
		require.Nil(t, service.PreConsumeBilling(c, 200, info))
	}
	require.Zero(t, calls.Load())
	resp, err := a.DoRequest(c, info, nil)
	require.NoError(t, err)
	defer resp.Body.Close()
	result, problem := a.ParseResponse(c, resp, info)
	require.Nil(t, problem)
	require.Equal(t, "provider-id", result.UpstreamTaskID)
	require.EqualValues(t, 1, calls.Load())
	task := &model.Task{TaskID: info.PublicTaskID, ChannelId: 10, Platform: "domain-test"}
	task.PrivateData.RelayAttempt = c.GetString("task_dispatch")
	task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
	task.SiteID = site.ID + 1
	_, err = a.FetchTask("", "", task, "")
	require.Error(t, err)
	task.SiteID = site.ID
	poll, err := a.FetchTask("", "", task, "")
	require.NoError(t, err)
	defer poll.Body.Close()
	item, err := a.ParseTaskResult(task, poll, nil)
	require.NoError(t, err)
	assert.Equal(t, "SUCCESS", item.Status)
	_, err = a.DoRequest(c, info, nil)
	require.Error(t, err)
	require.EqualValues(t, 2, calls.Load())
	var attempt model.TaskDispatch
	require.NoError(t, model.DB.Where("attempt_id = ?", task.PrivateData.RelayAttempt).First(&attempt).Error)
	assert.Equal(t, settlement, attempt.Settlement)
	require.Error(t, sharedrelay.RecoverTaskDispatch(t.Context(), other, attempt))
	require.NoError(t, sharedrelay.RecoverTaskDispatch(t.Context(), owner, attempt))
	require.NoError(t, model.DB.First(&attempt).Error)
	assert.Equal(t, "review", attempt.State)
	assert.Equal(t, sharedrelay.Completed, attempt.ReceiptStatus)
	assert.Equal(t, "provider-id", attempt.UpstreamTaskID)
	assert.NotEmpty(t, attempt.EventID)
	// Recovery supplies evidence only and must leave the original hold intact.
	assertSharedTaskHold(t, owner, token)
	require.EqualValues(t, 2, calls.Load())
}

func reserveEnterpriseSharedTask(t *testing.T, c *gin.Context, info *relaycommon.RelayInfo, facts map[string]any) string {
	t.Helper()
	ch := model.Channel{Id: info.ChannelId, Type: info.ChannelType, Models: info.OriginModelName, Status: common.ChannelStatusEnabled, Name: "task"}
	ch.SetSetting(dto.ChannelSettings{TaskPluginKey: "domain-test"})
	db := model.DB
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, db.Create(&model.ModelGroupModel{ModelGroupID: 9, Model: ch.Models}).Error)
	require.NoError(t, db.Create(&model.ModelGroupChannel{ModelGroupID: 9, ChannelID: ch.Id}).Error)
	require.NoError(t, db.Save(&model.Option{Key: "billing_setting.plugin_billing_expr", Value: `{"domain-test::test-task":"tier(\"job\",u(\"seconds\") * 1)"}`}).Error)
	c.Set("id", info.UserId)
	c.Set("token_id", info.TokenId)
	c.Set("expected_task_plugin_key", "domain-test")
	common.SetContextKey(c, constant.ContextKeyChannelId, ch.Id)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, info.UsingGroup)
	candidates, err := service.OrganizationCandidates(c, ch.Models)
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	c.Set("organization_candidate", candidates[0])
	require.Nil(t, service.PrepareOrganizationBilling(c, info, billingexpr.RequestInput{Usage: facts}))
	charge, err := service.OrganizationBillingCharge(info)
	require.NoError(t, err)
	require.Equal(t, info.PublicTaskID, charge.TaskID)
	require.NotEmpty(t, charge.ChargeID)
	return charge.ChargeID
}

func assertSharedTaskHold(t *testing.T, owner string, token model.Token) {
	t.Helper()
	var key model.Token
	assert.NoError(t, model.DB.First(&key, token.Id).Error)
	if owner == domain.Enterprise {
		var wallet model.OrganizationWallet
		assert.NoError(t, model.DB.First(&wallet, token.OrganizationID).Error)
		assert.EqualValues(t, 700, wallet.Balance)
		assert.EqualValues(t, 200, wallet.Reserved)
		assert.EqualValues(t, 200, key.ReservedQuota)
	} else {
		var user model.User
		assert.NoError(t, model.DB.First(&user, token.UserId).Error)
		assert.EqualValues(t, 500, user.Quota)
		assert.EqualValues(t, 500, key.RemainQuota)
	}
}
