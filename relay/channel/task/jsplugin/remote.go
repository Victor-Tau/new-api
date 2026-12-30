package jsplugin

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/model"
	runtime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// A task plan contains the decoded driver input, never a customer identity,
// browser authorization, funding details, upstream URL or channel key.
type TaskInput struct {
	RequestID, AttemptID, Model, TaskID, Plugin, Version, Action, Group, OriginID string
	SiteID, ChannelID                                                             int
	Policy                                                                        int64
	Protocol                                                                      string
	Native, Discard                                                               bool
	Route                                                                         runtime.RouteRequestContext
	Header                                                                        map[string]string
	Body, Files                                                                   []byte
	Origins                                                                       []relaycommon.OriginTaskRef
}
type TaskPlan struct {
	AttemptID, PlanID, RequestID, TaskID, Action, UpstreamModel string
	ExpiresAt                                                   int64
	SiteID                                                      int
	Ratios                                                      map[string]float64
	Facts                                                       map[string]any
}
type TaskCommit struct {
	SiteID                                           int
	AttemptID, PlanID, RequestID, TaskID, Settlement string
}
type TaskReply struct {
	Audit   *relaycommon.RequestPluginAudit `json:"audit,omitempty"`
	Result  *channel.TaskSubmitResponse
	Ratios  map[string]float64
	Status  int
	Event   []byte
	Invalid bool
	KeyRef  string
}

type TaskView struct {
	AttemptID, TaskID, UpstreamTaskID, Action, Model, UpstreamModel, Plugin, Status string
	SiteID, ChannelID                                                               int
	State, Data                                                                     []byte
}
type TaskRead struct {
	Tasks    []TaskView
	Batch    bool
	Artifact string
	Client   channel.TaskArtifactClientRequest
}
type TaskPoll struct {
	InvalidBatch []string
	Status       int
	Body         []byte
	Item         *relaycommon.TaskInfo
	Batch        map[string]*service.BatchTaskResult
	Invalid      bool
}

func SiteExecution() bool {
	return domain.Current() == domain.Retail || domain.Current() == domain.Enterprise
}

var errRemote = errors.New("task execution unavailable")

func taskCall(ctx context.Context, path string, in any) (*http.Response, error) {
	raw, err := common.Marshal(in)
	if err != nil {
		return nil, errRemote
	}
	resp, err := mesh.Do(ctx, domain.Relay, "/relay/task/"+path, raw)
	if err != nil {
		return nil, errRemote
	}
	return resp, nil
}

func (a *TaskAdaptor) planTask(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	fail := func(status int) *dto.TaskError {
		return service.TaskErrorWrapperLocal(errRemote, "task_plan_failed", status)
	}
	snapshot, err := publication.Current()
	site := model.RequestSite(c.Request.Context())
	if err != nil || site == nil || site.Status != "active" || info.PublicTaskID == "" || info.OriginModelName == "" {
		return fail(503)
	}
	_, group := requestplugin.AttemptGroups(c, info.UsingGroup)
	input := TaskInput{RequestID: info.RequestId, AttemptID: uuid.NewString(), SiteID: site.ID, ChannelID: info.ChannelId,
		Model: info.OriginModelName, Policy: snapshot.Version, Plugin: a.plugin.Meta.Key, Version: a.plugin.Meta.Version,
		Group: group, Action: info.Action, TaskID: info.PublicTaskID, OriginID: info.OriginTaskID, Origins: info.OriginTasks,
		Header: ClientRequestHeaders(c.Request.Header), Discard: runtime.DiscardsImmediateResult(c)}
	if pinned, ok := common.GetContextKeyType[runtime.PinnedEndpoint](c, runtime.ContextKeyPinnedEndpoint); ok {
		input.Protocol = pinned.Protocol
	}
	_, input.Native = c.Get(runtime.ContextKeyPinnedRoute)
	input.Route, _ = common.GetContextKeyType[runtime.RouteRequestContext](c, runtime.ContextKeyRouteRequest)
	input.Route.Body = nil
	input.Route.Path = c.Request.URL.Path
	input.Route.Method = http.MethodPost
	if input.Route.Params == nil {
		input.Route.Params = map[string]string{}
		for _, p := range c.Params {
			input.Route.Params[p.Key] = p.Value
		}
	}
	input.Route.Query = c.Request.URL.Query()
	for k := range input.Route.Query {
		switch strings.ToLower(k) {
		case "key", "api_key", "access_token", "token":
			delete(input.Route.Query, k)
		}
	}
	value, ok := c.Get("task_request")
	if !ok {
		return fail(400)
	}
	input.Body, err = common.Marshal(value)
	if err != nil {
		return fail(400)
	}
	if text, ok := common.GetContextKeyType[common.RawMessage](c, runtime.ContextKeyRequestBodyText); ok && a.plugin.Meta.PreservesJSONOrder() && len(text) > 0 {
		input.Body = text
	}
	if strings.HasPrefix(c.GetHeader("Content-Type"), "multipart/form-data") {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return fail(400)
		}
		input.Files, err = storage.Bytes()
		if err != nil {
			return fail(400)
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
	defer cancel()
	resp, err := taskCall(ctx, "plan", input)
	if err != nil {
		return fail(503)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fail(resp.StatusCode)
	}
	var plan TaskPlan
	if common.DecodeStrictJSON(io.LimitReader(resp.Body, 1<<20), &plan) != nil || plan.AttemptID != input.AttemptID || plan.SiteID != site.ID || plan.TaskID != input.TaskID || plan.RequestID != info.RequestId || plan.ExpiresAt <= time.Now().Unix() || plan.PlanID == "" || plan.UpstreamModel == "" {
		return fail(502)
	}
	a.remote = &plan
	info.Action, info.UpstreamModelName = plan.Action, plan.UpstreamModel
	return nil
}

func (a *TaskAdaptor) commitTask(c *gin.Context, info *relaycommon.RelayInfo) (*http.Response, error) {
	p := a.remote
	if p.ExpiresAt <= time.Now().Unix() || c.Request.Context().Err() != nil {
		return nil, errRemote
	}
	var orgID, memberID int
	commit := TaskCommit{p.SiteID, p.AttemptID, p.PlanID, p.RequestID, p.TaskID, p.TaskID}
	if info.OrganizationPrice != nil {
		charge, err := service.OrganizationBillingCharge(info)
		if err != nil {
			return nil, errRemote
		}
		commit.Settlement = charge.ChargeID
		orgID, memberID = charge.OrganizationID, charge.MemberID
	}
	attempt := &model.TaskDispatch{
		AttemptID: p.AttemptID, PlanID: p.PlanID, SiteID: p.SiteID, TaskID: p.TaskID, RequestID: p.RequestID,
		OrganizationID: orgID, MemberID: memberID, UserID: info.UserId, TokenID: info.TokenId,
		ChannelID: info.ChannelId, Group: info.UsingGroup, Model: info.OriginModelName, Plugin: a.plugin.Meta.Key,
		Funding: info.BillingSource, SubscriptionID: info.SubscriptionId, Settlement: commit.Settlement,
		Reserved: info.FinalPreConsumedQuota, State: "pending", NextCheck: time.Now().Add(12 * time.Minute).Unix(),
	}
	if err := model.DB.Create(attempt).Error; err != nil {
		return nil, errRemote
	}
	c.Set("task_dispatch", p.AttemptID)
	c.Set("shared_task_pending", true)
	if info.OrganizationPrice != nil {
		c.Set("organization_task_pending", true)
	}
	// A departing client cannot release a hold after the provider accepted.
	c.Request = c.Request.WithContext(context.WithoutCancel(c.Request.Context()))
	ctx, cancel := context.WithTimeout(c.Request.Context(), 11*time.Minute)
	defer cancel()
	resp, err := taskCall(ctx, "execute", commit)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errRemote
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(nil, 160<<20)
	for scanner.Scan() {
		var reply TaskReply
		if common.Unmarshal(scanner.Bytes(), &reply) != nil {
			return nil, errRemote
		}
		if len(reply.Event) > 0 {
			c.Header("Content-Type", "text/event-stream")
			c.Header("X-Accel-Buffering", "no")
			if _, err := c.Writer.Write(reply.Event); err == nil {
				c.Writer.Flush()
			}
			continue
		}
		if !reply.Audit.Valid() {
			return nil, errRemote
		}
		reply.Audit.AppendTo(info)
		if reply.Result == nil {
			if reply.Status >= 400 && reply.Status < 500 && reply.Status != http.StatusRequestTimeout && !c.Writer.Written() {
				if err := model.DB.Model(attempt).Update("state", "declined").Error; err != nil {
					return nil, errRemote
				}
				c.Set("shared_task_pending", false)
				c.Set("organization_task_pending", false)
				return taskResponse(reply.Status, nil), nil
			}
			return nil, errRemote
		}
		if reply.Status != 200 || reply.Result.UpstreamTaskID == "" || reply.KeyRef == "" {
			return nil, errRemote
		}
		if reply.Result.Immediate != nil {
			reply.Result.Immediate.UsageInvalid = reply.Invalid
		}
		a.outcome = &reply
		c.Set("task_key_ref", reply.KeyRef)
		if err := model.DB.Model(attempt).Updates(map[string]any{"state": "accepted", "upstream_task_id": reply.Result.UpstreamTaskID}).Error; err != nil {
			return nil, errRemote
		}
		return taskResponse(200, nil), nil
	}
	return nil, errRemote
}

func taskResponse(status int, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}
}

func View(task *model.Task) TaskView {
	return TaskView{AttemptID: task.PrivateData.RelayAttempt, TaskID: task.TaskID, UpstreamTaskID: task.GetUpstreamTaskID(),
		SiteID: task.SiteID, ChannelID: task.ChannelId, Model: task.Properties.OriginModelName, UpstreamModel: task.Properties.UpstreamModelName,
		Action: task.Action, Status: string(task.Status), Plugin: string(task.Platform), State: task.PrivateData.PluginState, Data: task.Data}
}

func (a *TaskAdaptor) pollTasks(tasks []*model.Task, batch bool) (*http.Response, error) {
	read := TaskRead{Batch: batch}
	for _, t := range tasks {
		if t == nil || t.PrivateData.RelayAttempt == "" {
			return nil, errRemote
		}
		read.Tasks = append(read.Tasks, View(t))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	resp, err := taskCall(ctx, "poll", read)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var poll TaskPoll
	if resp.StatusCode != 200 || common.DecodeStrictJSON(io.LimitReader(resp.Body, 32<<20), &poll) != nil || poll.Status < 200 || poll.Status > 599 {
		return nil, errRemote
	}
	if poll.Item != nil {
		poll.Item.UsageInvalid = poll.Invalid
	}
	for _, id := range poll.InvalidBatch {
		if item := poll.Batch[id]; item != nil {
			item.TaskInfo.UsageInvalid = true
		}
	}
	a.poll = &poll
	return taskResponse(poll.Status, poll.Body), nil
}

func FetchContent(ctx context.Context, task *model.Task, key string, client channel.TaskArtifactClientRequest) (*http.Response, error) {
	return taskCall(ctx, "content", TaskRead{Tasks: []TaskView{View(task)}, Artifact: key, Client: client})
}

// BindExecutionChannel provides the immutable execution projection used for
// driver configuration and signing, including on a database-free relay.
func (a *TaskAdaptor) BindExecutionChannel(ch *model.Channel) { a.executionChannel = ch }

func (a *TaskAdaptor) hookChannel() (*model.Channel, error) {
	if a.executionChannel != nil && a.info.ChannelId == a.executionChannel.Id {
		return a.executionChannel, nil
	}
	if domain.Current() == domain.Relay {
		return nil, errRemote
	}
	return model.CacheGetChannel(a.info.ChannelId)
}
