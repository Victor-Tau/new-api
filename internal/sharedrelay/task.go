package sharedrelay

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	runtime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel"
	driver "github.com/QuantumNous/new-api/relay/channel/task/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// Only the non-secret binding survives a restart. A query must identify the
// same service, site, channel, driver and task, even if public IDs collide.
type taskBinding struct {
	SiteID, ChannelID, Index                                                            int
	TaskID, UpstreamTaskID, Model, UpstreamModel, Plugin, Action, KeyDigest, BaseDigest string
}

// Plans live only until the origin can reserve its price. No task body,
// customer key or provider response is written to the receipt journal.
type preparedTask struct {
	plan    driver.TaskPlan
	permit  Plan
	c       *gin.Context
	writer  *responseWriter
	a       *driver.TaskAdaptor
	info    *relaycommon.RelayInfo
	binding taskBinding
	size    int
}

const taskDuration = 10 * time.Minute

type TaskMediaHandler func(*gin.Context, *model.Task, *model.Channel, *channel.TaskContentRequest)

var ServeTaskMedia TaskMediaHandler

func (s *server) registerTasks(mux *http.ServeMux) {
	s.tasks = map[attemptKey]*preparedTask{}
	mux.HandleFunc("POST /relay/task/receipt", serve(s.taskReceipt))
	mux.Handle("POST /relay/task/plan", publication.Hold(serve(s.planTask)))
	mux.Handle("POST /relay/task/execute", publication.Hold(serve(s.executeTask)))
	mux.Handle("POST /relay/task/poll", s.taskRead(s.pollTask))
	mux.Handle("POST /relay/task/content", s.taskRead(s.taskContent))
}

func (s *server) takeTask(key attemptKey, id string) *preparedTask {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tasks[key]
	if t == nil || t.plan.PlanID != id {
		return nil
	}
	s.taskBytes -= t.size
	delete(s.tasks, key)
	return t
}

func (s *server) planTask(w http.ResponseWriter, r *http.Request, peer string, input driver.TaskInput) {
	snap, err := s.current()
	if err != nil || snap == nil || snap.ExpiresAt <= s.now().Unix() {
		w.WriteHeader(503)
		return
	}
	if input.SiteID <= 0 || input.TaskID == "" || input.RequestID == "" || len(input.RequestID) > 128 || len(input.AttemptID) != 36 || len(input.Body) == 0 || !strings.HasPrefix(input.Route.Path, "/") || strings.HasPrefix(input.Route.Path, "//") {
		w.WriteHeader(400)
		return
	}
	ch, err := executionChannel(snap, Candidate{ChannelID: input.ChannelID, Model: input.Model, PolicyVersion: input.Policy})
	gen := runtime.DefaultRegistry.Generation()
	plugin, ok := gen.Get(input.Plugin)
	if err != nil || !ok || plugin.Meta.Version != input.Version {
		w.WriteHeader(403)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, input.Route.Path, bytes.NewReader(input.Files))
	if err != nil || req.URL.IsAbs() || req.URL.Host != "" || req.URL.RawQuery != "" {
		w.WriteHeader(400)
		return
	}
	req.URL.RawQuery = url.Values(input.Route.Query).Encode()
	req.RequestURI = req.URL.RequestURI()
	for k, v := range input.Header {
		req.Header.Set(k, v)
	}
	writer := &responseWriter{header: make(http.Header)}
	c := gin.CreateTestContextOnly(writer, gin.New())
	c.Request = req
	keep := false
	defer func() {
		if !keep {
			common.CleanupBodyStorage(c)
		}
	}()
	c.Set(common.RequestIdKey, input.RequestID)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, input.Group)
	c.Set(runtime.ContextKeyPinnedPlugin, runtime.PinnedPlugin{Generation: gen, Plugin: plugin})
	c.Set("expected_task_plugin_key", input.Plugin)
	c.Set("resolved_task_model", input.Model)
	c.Set(runtime.ContextKeyRouteRequest, input.Route)
	if input.Native {
		route := runtime.PinnedRoute{Generation: gen, Plugin: plugin}
		retained := !input.Discard
		route.Route.RetainResult = &retained
		c.Set(runtime.ContextKeyPinnedRoute, route)
	}
	if input.Protocol != "" {
		c.Set(runtime.ContextKeyPinnedEndpoint, runtime.PinnedEndpoint{Generation: gen, Plugin: plugin, Protocol: input.Protocol, Model: input.Model})
	}
	var decoded any
	if common.Unmarshal(input.Body, &decoded) != nil {
		w.WriteHeader(400)
		return
	}
	c.Set("task_request", decoded)
	c.Set(runtime.ContextKeyRequestBodyText, common.RawMessage(input.Body))
	if problem := middleware.SetupExecutionChannel(c, ch, input.Model); problem != nil {
		w.WriteHeader(403)
		return
	}
	info := &relaycommon.RelayInfo{UsingGroup: input.Group, RequestId: input.RequestID, OriginModelName: input.Model, TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: input.TaskID, Action: input.Action, OriginTasks: input.Origins, OriginTaskID: input.OriginID}}
	info.InitChannelMeta(c)
	requestplugin.ResumeAttempt(c, input.Model, input.Group)
	info.UpstreamModelName = input.Model
	if helper.ModelMappedHelper(c, info, nil) != nil {
		w.WriteHeader(400)
		return
	}
	adaptor := driver.New(plugin)
	adaptor.BindExecutionChannel(ch)
	adaptor.Init(info)
	if adaptor.ValidateRequestAndSetAction(c, info) != nil || info.OriginModelName != input.Model {
		w.WriteHeader(400)
		return
	}
	plan := driver.TaskPlan{PlanID: uuid.NewString(), AttemptID: input.AttemptID, SiteID: input.SiteID, RequestID: input.RequestID, TaskID: input.TaskID, Action: info.Action, UpstreamModel: info.UpstreamModelName}
	if plan.Facts, err = adaptor.ExtractUsageFactsValidated(c, info); err != nil {
		w.WriteHeader(400)
		return
	}
	if plan.Ratios, err = adaptor.EstimateBillingValidated(c, info); err != nil {
		w.WriteHeader(400)
		return
	}
	plan.ExpiresAt = min(s.now().Add(planLifetime).Unix(), snap.ExpiresAt)
	binding := taskBinding{SiteID: input.SiteID, ChannelID: input.ChannelID, TaskID: input.TaskID, Model: input.Model, Plugin: input.Plugin, Action: info.Action, UpstreamModel: info.UpstreamModelName, KeyDigest: taskAccount(info.ApiKey), BaseDigest: Digest([]byte(info.ChannelBaseUrl)), Index: info.ChannelMultiKeyIndex}
	permit := Plan{PlanID: plan.PlanID, ExpiresAt: plan.ExpiresAt, Candidate: Candidate{
		Domain: peer, SiteID: input.SiteID, ChannelID: input.ChannelID, RequestID: input.RequestID,
		AttemptID: input.AttemptID, Model: input.Model, Protocol: "relay_task", PolicyVersion: input.Policy,
		Digest: Digest([]byte(input.TaskID), []byte{0}, input.Body, []byte{0}, input.Files),
	}}
	t := &preparedTask{plan: plan, permit: permit, c: c, writer: writer, info: info, binding: binding, a: adaptor, size: len(input.Files) + len(input.Body)}
	key := attemptKey{peer, input.AttemptID}
	if status := s.reserveTask(key, t); status != 200 {
		w.WriteHeader(status)
		return
	}
	keep = true
	_ = sendJSON(w, plan)
}

// Only adapter objects live in the host cache. The same engine owns the
// single-use permit and outstanding plan limits for all execution modes.
func (s *server) reserveTask(key attemptKey, t *preparedTask) int {
	defer s.lockAttempt(key)()
	if previous, err := s.journal.load(key.peer, key.id); err != nil || previous != nil {
		return 409
	}
	if _, code := s.admission.apply("task_plan", t.permit, s.now().Unix(), 0); code != 200 {
		return code
	}
	s.mu.Lock()
	if len(s.tasks) >= 256 || s.taskBytes+t.size > 256<<20 || s.tasks[key] != nil {
		s.mu.Unlock()
		s.admission.apply("expire", t.permit, 0, 0)
		return 429
	}
	s.tasks[key] = t
	s.taskBytes += t.size
	s.mu.Unlock()
	id := t.plan.PlanID
	time.AfterFunc(planLifetime, func() {
		if expired := s.takeTask(key, id); expired != nil {
			s.admission.apply("expire", expired.permit, 0, 0)
			common.CleanupBodyStorage(expired.c)
		}
	})
	return 200
}

func (s *server) beginTask(t *preparedTask, ref Reference, version int64) (*entry, bool, error) {
	defer s.lockAttempt(attemptKey{ref.Domain, ref.AttemptID})()
	claim := t.permit
	claim.PolicyVersion = version
	record := &entry{Fingerprint: claim.Digest, Deadline: s.now().Add(taskDuration).Unix(), Task: &t.binding,
		Result: Receipt{Reference: ref, EventID: uuid.NewString(), Status: Declined}}
	_, e, run, err := s.begin(claim, record)
	if err == nil && !run && e.Result.EventID != record.Result.EventID {
		// The origin can recover the receipt but a previous response may
		// contain an artifact that cannot be replayed from the journal.
		return nil, false, errInvalid
	}
	return e, run, err
}

func (s *server) executeTask(w http.ResponseWriter, r *http.Request, peer string, commit driver.TaskCommit) {
	ref := Reference{Domain: peer, SiteID: commit.SiteID, RequestID: commit.RequestID, AttemptID: commit.AttemptID, PlanID: commit.PlanID, SettlementID: commit.Settlement}
	if !ref.valid(peer) {
		w.WriteHeader(403)
		return
	}
	t := s.takeTask(attemptKey{peer, commit.AttemptID}, commit.PlanID)
	if t == nil {
		w.WriteHeader(409)
		return
	}
	defer common.CleanupBodyStorage(t.c)
	defer s.admission.apply("expire", t.permit, 0, 0)
	if t.plan.SiteID != commit.SiteID || t.plan.TaskID != commit.TaskID || t.plan.RequestID != commit.RequestID {
		w.WriteHeader(403)
		return
	}
	snap, err := s.current()
	if err != nil || snap == nil || snap.Target != domain.Relay || snap.ExpiresAt <= s.now().Unix() || !ChannelAllowed(t.binding.ChannelID) {
		_ = sendJSON(w, driver.TaskReply{Status: 409})
		return
	}
	e, run, err := s.beginTask(t, ref, snap.Version)
	if err != nil {
		if err == errInvalid && snap.Version != t.permit.PolicyVersion {
			_ = sendJSON(w, driver.TaskReply{Status: 409})
		} else {
			w.WriteHeader(409)
		}
		return
	}
	if !run {
		_ = sendJSON(w, driver.TaskReply{Status: 429})
		return
	}
	defer s.release(peer, commit.SiteID)
	ctx, cancel := context.WithDeadline(context.WithoutCancel(r.Context()), time.Unix(e.Deadline, 0))
	defer cancel()
	finish := func(reply driver.TaskReply) {
		e.Result.HTTPStatus = reply.Status
		e.Pending = false
		if s.finish(e) == nil {
			_ = sendJSON(w, reply)
		}
	}
	c := t.c
	c.Request = c.Request.WithContext(ctx)
	body, err := t.a.BuildRequestBody(c, t.info)
	if err != nil {
		e.Result.Status = Declined
		finish(driver.TaskReply{Status: 400})
		return
	}
	body, problem := requestplugin.TaskEgress(c, t.info, body)
	if problem != nil {
		e.Result.Status = Declined
		finish(driver.TaskReply{Status: 403, Audit: t.info.AttemptPluginAudit()})
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	stream := http.NewResponseController(w)
	_ = stream.Flush()
	t.writer.send = func(f frame) { _ = sendJSON(w, driver.TaskReply{Event: f.Data}); _ = stream.Flush() }
	reply := driver.TaskReply{Status: 502, Audit: t.info.AttemptPluginAudit()}
	resp, err := t.a.DoRequest(c, t.info, body)
	if resp != nil {
		defer resp.Body.Close()
		if err == nil && resp.StatusCode/100 == 2 {
			result, problem := t.a.ParseResponse(c, resp, t.info)
			if problem == nil && result != nil && result.UpstreamTaskID != "" {
				e.Task.UpstreamTaskID = result.UpstreamTaskID
				reply.Result = result
				reply.KeyRef = fmt.Sprintf("%d/%d", commit.SiteID, t.binding.Index)
				reply.Status = 200
				if result.Immediate != nil {
					reply.Invalid = result.Immediate.UsageInvalid
				}
				reply.Ratios = t.a.AdjustBillingOnSubmit(t.info, result.TaskData)
				e.Result.Status = Completed
				e.Result.Usage = &Usage{PerCall: true}
			}
		} else if err == nil && resp.StatusCode/100 == 4 && resp.StatusCode != 408 {
			reply.Status = resp.StatusCode
			e.Result.Status = Declined
		}
	}
	finish(reply)
}

type taskReadHandler func(http.ResponseWriter, *http.Request, driver.TaskRead, *model.Channel, *driver.TaskAdaptor, []*model.Task)

func (s *server) taskRead(next taskReadHandler) http.Handler {
	return publication.Hold(serve(func(w http.ResponseWriter, r *http.Request, peer string, read driver.TaskRead) {
		snap, err := s.current()
		if err != nil || snap == nil || snap.Target != domain.Relay || len(read.Tasks) == 0 || len(read.Tasks) > 1024 || !read.Batch && len(read.Tasks) != 1 {
			w.WriteHeader(403)
			return
		}
		first := read.Tasks[0]
		p := Plan{Candidate: Candidate{Domain: peer, SiteID: first.SiteID, ChannelID: first.ChannelID, PolicyVersion: snap.Version}, ExpiresAt: snap.ExpiresAt}
		if _, status := s.admission.apply("task_read", p, s.now().Unix(), snap.Version); status != 200 {
			w.WriteHeader(status)
			return
		}
		defer s.release(peer, first.SiteID)
		ch, a, tasks, err := s.readTasks(snap, peer, read)
		if err != nil {
			w.WriteHeader(403)
			return
		}
		next(w, r, read, ch, a, tasks)
	}))
}

func (s *server) readTasks(snap *publication.Snapshot, peer string, read driver.TaskRead) (*model.Channel, *driver.TaskAdaptor, []*model.Task, error) {
	var ch *model.Channel
	var a *driver.TaskAdaptor
	var pinned string
	tasks := make([]*model.Task, 0, len(read.Tasks))
	first := read.Tasks[0]
	for _, v := range read.Tasks {
		e, err := s.journal.load(peer, v.AttemptID)
		if err != nil || e == nil || e.Pending || e.Result.Status != Completed || e.Task == nil {
			return nil, nil, nil, errInvalid
		}
		t := e.Task
		if t.ChannelID != v.ChannelID || t.SiteID != v.SiteID || t.TaskID != v.TaskID || t.UpstreamTaskID != v.UpstreamTaskID || v.ChannelID != first.ChannelID || v.SiteID != first.SiteID || v.Plugin != first.Plugin {
			return nil, nil, nil, errInvalid
		}
		if ch == nil {
			plugin, ok := relay.ResolveTaskPluginForPlatform(runtime.DefaultRegistry.Generation(), constant.TaskPlatform(v.Plugin))
			if !ok || plugin.Meta.Key != t.Plugin || !ChannelAllowed(v.ChannelID) {
				return nil, nil, nil, errInvalid
			}
			for _, row := range snap.Channels {
				if row.ID == v.ChannelID {
					ch, err = publication.ResolveChannel(row)
					break
				}
			}
			if ch == nil || err != nil || t.Index < 0 || t.Index >= len(ch.Keys) || Digest([]byte(ch.GetBaseURL())) != t.BaseDigest {
				return nil, nil, nil, errInvalid
			}
			if _, disabled := ch.ChannelInfo.MultiKeyStatusList[t.Index]; disabled {
				return nil, nil, nil, errInvalid
			}
			if !ch.GetSetting().BindsTaskPlugin(t.Plugin) && !slices.Contains(plugin.Meta.ChannelTypes, ch.Type) {
				return nil, nil, nil, errInvalid
			}
			ch.Key = ch.Keys[t.Index]
			pinned = t.Plugin
			a = driver.New(plugin)
			a.BindExecutionChannel(ch)
			a.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: ch.Type, ChannelId: ch.Id, ChannelMultiKeyIndex: t.Index, ApiKey: ch.Key, ChannelBaseUrl: ch.GetBaseURL(), ChannelSetting: ch.GetSetting(), ChannelOtherSettings: ch.GetOtherSettings(), HeadersOverride: ch.GetHeaderOverride()}})
		}
		if taskAccount(ch.Key) != t.KeyDigest || t.Plugin != pinned || Digest([]byte(ch.GetBaseURL())) != t.BaseDigest {
			return nil, nil, nil, errInvalid
		}
		task := &model.Task{TaskID: t.TaskID, ChannelId: ch.Id, Action: t.Action, Platform: constant.TaskPlatform(v.Plugin), Status: model.TaskStatus(v.Status), Data: v.Data, Properties: model.Properties{OriginModelName: t.Model, UpstreamModelName: t.UpstreamModel}}
		task.SiteID = t.SiteID
		task.PrivateData = model.TaskPrivateData{PluginState: v.State, UpstreamTaskID: t.UpstreamTaskID, Execution: &model.TaskExecutionSnapshot{TaskPlugin: &model.TaskPluginSnapshot{Key: t.Plugin}}}
		tasks = append(tasks, task)
	}
	return ch, a, tasks, nil
}

func (s *server) pollTask(w http.ResponseWriter, _ *http.Request, read driver.TaskRead, ch *model.Channel, a *driver.TaskAdaptor, tasks []*model.Task) {
	var err error
	var resp *http.Response
	if read.Batch {
		resp, err = a.FetchBatchTasks(ch.GetBaseURL(), ch.Key, tasks, ch.GetSetting().Proxy)
	} else {
		resp, err = a.FetchTask(ch.GetBaseURL(), ch.Key, tasks[0], ch.GetSetting().Proxy)
	}
	if err != nil || resp == nil {
		w.WriteHeader(502)
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
	if err != nil || len(body) > 8<<20 {
		w.WriteHeader(502)
		return
	}
	out := driver.TaskPoll{Status: resp.StatusCode}
	if resp.StatusCode/100 == 2 {
		if read.Batch {
			out.Batch, err = a.ParseBatchResult(tasks, resp, body)
			for id, item := range out.Batch {
				if item != nil && item.TaskInfo.UsageInvalid {
					out.InvalidBatch = append(out.InvalidBatch, id)
				}
			}
		} else {
			out.Item, err = a.ParseTaskResult(tasks[0], resp, body)
			if out.Item != nil {
				out.Invalid = out.Item.UsageInvalid
			}
			if ch.Type == constant.ChannelTypeNewAPI {
				out.Body = body
				err = nil
			}
		}
		if err != nil {
			w.WriteHeader(502)
			return
		}
	}
	_ = sendJSON(w, out)
}

func (s *server) taskContent(w http.ResponseWriter, r *http.Request, read driver.TaskRead, ch *model.Channel, a *driver.TaskAdaptor, tasks []*model.Task) {
	if read.Batch || ServeTaskMedia == nil || read.Client.Method != "GET" && read.Client.Method != "HEAD" {
		w.WriteHeader(403)
		return
	}
	descriptor, err := a.BuildContentRequest(r.Context(), tasks[0], read.Artifact, read.Client)
	if err != nil || descriptor == nil {
		w.WriteHeader(404)
		return
	}
	c := gin.CreateTestContextOnly(w, gin.New())
	c.Request = r.Clone(r.Context())
	c.Request.Method = read.Client.Method
	c.Request.Header = make(http.Header)
	for k, v := range read.Client.Headers {
		c.Request.Header.Set(k, v)
	}
	ServeTaskMedia(c, tasks[0], ch, descriptor)
	c.Writer.WriteHeaderNow()
}

// A refreshed login can continue to observe its tasks. An unrelated login or
// replaced static API key cannot inherit the previous provider's task IDs.
func taskAccount(key string) string {
	if credential, ok := runtime.ParseCredential(key); ok && credential.AccountID != "" {
		return Digest([]byte("login:" + credential.Plugin + "\x00" + credential.AccountID))
	}
	return Digest([]byte("key:" + key))
}

type taskReceipt struct {
	Receipt        Receipt
	TaskID         string
	ChannelID      int
	UpstreamTaskID string
}

func (s *server) taskReceipt(w http.ResponseWriter, _ *http.Request, peer string, ref Reference) {
	record, err := s.lookup(peer, ref)
	if err != nil || record.Task == nil || record.Task.SiteID != ref.SiteID {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	t := record.Task
	_ = sendJSON(w, taskReceipt{record.Result, t.TaskID, t.ChannelID, t.UpstreamTaskID})
}

// RecoverTaskDispatch obtains evidence only. A response containing plugin
// state or an inline artifact cannot be reconstructed from a minimal receipt.
// Leave accounting for such a missing task in review without a second submit.
func RecoverTaskDispatch(ctx context.Context, owner string, attempt model.TaskDispatch) error {
	ref := Reference{Domain: owner, SiteID: attempt.SiteID, RequestID: attempt.RequestID, AttemptID: attempt.AttemptID, PlanID: attempt.PlanID, SettlementID: attempt.Settlement}
	var evidence taskReceipt
	if err := call(ctx, "/relay/task/receipt", ref, &evidence); err != nil {
		return err
	}
	if !evidence.Receipt.Valid(ref) || evidence.TaskID != attempt.TaskID || evidence.ChannelID != attempt.ChannelID ||
		attempt.UpstreamTaskID != "" && evidence.UpstreamTaskID != attempt.UpstreamTaskID ||
		evidence.Receipt.Status == Completed && evidence.UpstreamTaskID == "" {
		return errInvalid
	}
	return model.DB.WithContext(ctx).Model(&attempt).Where("state IN ?", []string{"pending", "accepted"}).
		Updates(map[string]any{"state": "review", "receipt_status": evidence.Receipt.Status, "upstream_task_id": evidence.UpstreamTaskID, "event_id": evidence.Receipt.EventID, "next_check": 0}).Error
}
