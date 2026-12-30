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
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	driver "github.com/QuantumNous/new-api/relay/channel/task/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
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
	if os.Getenv("TEST_TASK_OWNER") == "" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSharedTaskCutover$")
		cmd.Env = append(os.Environ(), "TEST_TASK_OWNER=retail")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return
	}
	_, token := setupSharedSite(t, domain.Retail)
	var calls atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "private-key", r.Header.Get("X-Provider"))
		assert.Empty(t, r.Header.Get("Cookie"))
		assert.NotContains(t, r.Header.Get("Authorization"), token.Key)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/submit":
			var attempts int64
			assert.NoError(t, model.DB.Model(&model.TaskDispatch{}).Where("state = 'pending' AND site_id = ?", token.SiteID).Count(&attempts).Error)
			assert.EqualValues(t, 1, attempts)
			_, _ = io.WriteString(w, `{"id":"provider-id"}`)
		case "/tasks/provider-id":
			_, _ = io.WriteString(w, `{"id":"provider-id","url":"https://example.org/asset"}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer upstream.Close()
	startChatExecutor(t, upstream, domain.Retail)
	plugin, err := jsplugin.NewRegistry().Register(taskDriver, jsplugin.Options{})
	require.NoError(t, err)
	a := driver.New(plugin)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	site := &model.Site{ID: token.SiteID, Kind: model.SiteRetail, Status: "active"}
	c.Request = httptest.NewRequestWithContext(model.WithSite(t.Context(), site), http.MethodPost, "/v1/videos", strings.NewReader("{}"))
	c.Request.Header.Set("Authorization", "Bearer "+token.Key)
	c.Request.Header.Set("Cookie", "session=site-secret")
	c.Set("task_request", map[string]any{"prompt": "render"})
	info := &relaycommon.RelayInfo{RequestId: common.NewRequestId(), UsingGroup: "VIP0", UserId: token.UserId, TokenId: token.Id, OriginModelName: "test-task", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeTaskPlugin, ChannelId: 10, UpstreamModelName: "test-task"}, TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: model.GenerateTaskID()}}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.Zero(t, calls.Load())
	facts, err := a.ExtractUsageFactsValidated(c, info)
	require.NoError(t, err)
	assert.EqualValues(t, 2, facts["seconds"])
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
	require.Error(t, sharedrelay.RecoverTaskDispatch(t.Context(), domain.Enterprise, attempt))
	require.NoError(t, sharedrelay.RecoverTaskDispatch(t.Context(), domain.Retail, attempt))
	require.NoError(t, model.DB.First(&attempt).Error)
	assert.Equal(t, "review", attempt.State)
	assert.Equal(t, sharedrelay.Completed, attempt.ReceiptStatus)
	assert.Equal(t, "provider-id", attempt.UpstreamTaskID)
	assert.NotEmpty(t, attempt.EventID)
	require.EqualValues(t, 2, calls.Load())
}
