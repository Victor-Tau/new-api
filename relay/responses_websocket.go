package relay

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	appconstant "github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/middleware"
	appmodel "github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const (
	responsesWSEventTypeResponseCreate = "response.create"
	responsesWSEventTypeInterrupt      = "response.interrupt"
	responsesWSEventInterruptAccepted  = "response.interrupt.accepted"
	responsesWSEventInterruptFailed    = "response.interrupt.failed"
)
const responsesWSWriteTimeout = 30 * time.Second

// ResponsesWSRequestRunner executes the existing authentication and rate-limit
// middleware around one complete request, without a second HTTP connection.
type ResponsesWSRequestRunner func(*http.Request, string, func(*gin.Context) *types.NewAPIError) *types.NewAPIError

type responsesWSCreateEvent struct {
	Type     string            `json:"type"`
	EventID  string            `json:"event_id,omitempty"`
	StreamID common.RawMessage `json:"stream_id,omitempty"`
	Generate common.RawMessage `json:"generate,omitempty"`
	Request  common.RawMessage `json:"response,omitempty"`
}

type responsesWSCreateRequest struct {
	Request  dto.OpenAIResponsesRequest
	Body     []byte
	Generate common.RawMessage
	StreamID string
	EventID  string
}

type responsesWSErrorEvent struct {
	Type       string             `json:"type"`
	Status     int                `json:"status"`
	EventID    string             `json:"event_id,omitempty"`
	StreamID   string             `json:"stream_id,omitempty"`
	ResponseID string             `json:"response_id,omitempty"`
	Error      *types.OpenAIError `json:"error"`
}

type responsesWSMessage struct {
	received time.Time
	kind     int
	body     []byte
	err      error
}

// responsesWSControl is a client control event whose envelope the read loop parsed.
type responsesWSControl struct {
	body                []byte
	eventID, streamID   string
	interruptResponseID string
}

// Only the request worker reads or changes billing state. Socket readers pass
// bounded messages to it; cancellation never performs an independent refund.
type responsesWSCallState struct {
	received time.Time
	transfer *cprtransfer.WSCreate
	turn     int
	inbox    chan responsesWSMessage
	controls chan responsesWSControl
	done     chan struct{}
	terminal *responsesWSMessage
	streamID string
	// responseID is published under stateMu before the client sees response.created.
	responseID string
	// interruptQueued is owned by the client read loop.
	interruptQueued bool
	// A nonzero closeCode ends the connection after this request.
	closeCode   int
	closeReason string
}

type responsesWSSession struct {
	transferEpoch  string
	transfer       *cprtransfer.WSConnection
	ctx            context.Context
	cancel         context.CancelFunc
	client         *websocket.Conn
	runner         ResponsesWSRequestRunner
	request        *http.Request
	requestID      string
	nextEventIndex int
	workers        sync.WaitGroup
	closeOnce      sync.Once

	clientWriteMu sync.Mutex
	targetWriteMu sync.Mutex
	connectionMu  sync.Mutex
	target        *websocket.Conn
	unregister    func()
	stateMu       sync.Mutex
	current       *responsesWSCallState

	// clientWriteBudget is guarded by clientWriteMu.
	clientWriteBudget helper.StreamWriteBudget

	// These fields belong to the serial request worker and describe the actual
	// established connection. Client authorization is refreshed on each request.
	lastResponseID       string
	compression          string
	initialModel         string
	lockedUpstreamModel  string
	lockedChannelID      int
	lockedGroup          string
	lockedKey            string
	lockedKeyIndex       int
	lockedContext        map[appconstant.ContextKey]any
	lockedRoute          dto.AdvancedCustomRoute
	lockedHeaderOverride map[string]any

	lockedPolicy        int64
	lockedCPRGeneration string
	lockedCPRUser       int
	lockedCPRToken      int
	lockedCPRUserGroup  string
	lockedCPRTokenGroup string
}

func ResponsesWebSocketHelper(c *gin.Context, client *websocket.Conn, runner ResponsesWSRequestRunner) *types.NewAPIError {
	common.SetContextKey(c, appconstant.ContextKeyIsStream, true)
	ctx, cancel := context.WithCancel(c.Request.Context())
	s := &responsesWSSession{ctx: ctx, cancel: cancel, client: client, runner: runner,
		request: c.Request.Clone(ctx), requestID: c.GetString(common.RequestIdKey)}
	if s.requestID == "" {
		s.requestID = common.NewRequestId()
	}
	maxMB := appconstant.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = 128
	}
	client.SetReadLimit(int64(maxMB) << 20)
	defer func() {
		// Unless an earlier shutdown ended the read, the client closed or left.
		// Gorilla already answered a client close frame, so this tells the upstream.
		s.shutdown(websocket.CloseNormalClosure, "")
		s.workers.Wait()
	}()

	for {
		_, message, err := client.ReadMessage()
		received := time.Now()
		if err != nil {
			return nil
		}
		envelope, streamID, err := parseResponsesWSEnvelope(message)
		eventType := envelope.Type
		if err != nil {
			s.sendError(c, envelope.EventID, streamID, newResponsesWSInvalidRequestError(err))
			continue
		}
		if eventType != responsesWSEventTypeResponseCreate {
			state := s.getCurrent()
			control := responsesWSControl{body: message, eventID: envelope.EventID, streamID: streamID}
			if eventType == responsesWSEventTypeInterrupt {
				var interrupt struct {
					ResponseID string `json:"response_id"`
					Mode       string `json:"mode"`
				}
				if err := common.Unmarshal(message, &interrupt); err != nil || strings.TrimSpace(interrupt.ResponseID) == "" || interrupt.Mode != "discard_partial_items" {
					s.sendError(c, envelope.EventID, streamID, newResponsesWSInvalidRequestError(errors.New("response.interrupt requires a response_id and mode discard_partial_items")))
					continue
				}
				// A late interrupt cannot affect an idle connection or a newer response.
				s.stateMu.Lock()
				ownsResponse := state != nil && state == s.current && state.responseID == interrupt.ResponseID && state.streamID == streamID
				s.stateMu.Unlock()
				if !ownsResponse || state.interruptQueued {
					continue
				}
				control.interruptResponseID = interrupt.ResponseID
			} else if eventType != "response.cancel" || state == nil {
				s.sendError(c, envelope.EventID, streamID, newResponsesWSInvalidRequestError(fmt.Errorf("unsupported websocket event %q", eventType)))
				continue
			}
			select {
			case state.controls <- control:
				if control.interruptResponseID != "" {
					state.interruptQueued = true
				}
			case <-state.done:
			case <-s.ctx.Done():
				return nil
			default:
				if control.interruptResponseID == "" {
					s.sendError(c, envelope.EventID, streamID, newResponsesWSInvalidRequestError(errors.New("a response control event is already pending")))
				}
			}
			continue
		}
		state := &responsesWSCallState{
			received: received,
			turn:     s.nextEventIndex + 1,
			inbox:    make(chan responsesWSMessage),
			controls: make(chan responsesWSControl, 1),
			done:     make(chan struct{}),
			streamID: streamID,
		}
		if !s.tryReserveCurrent(state) {
			s.sendError(c, envelope.EventID, streamID, types.NewErrorWithStatusCode(errors.New("another response.create is already in progress on this websocket connection"), types.ErrorCodeInvalidRequest, http.StatusConflict, types.ErrOptionWithSkipRetry()))
			continue
		}
		// A 46-byte request ID plus "-ws-" and at most 13 base36 digits
		// fits the 64-byte request ID limit for logs and wallet settlements.
		requestID := s.requestID + "-ws-" + strconv.FormatUint(uint64(s.nextEventIndex), 36)
		s.nextEventIndex++
		s.workers.Go(func() { s.runRequest(state, message, envelope, streamID, requestID) })
	}
}

func (s *responsesWSSession) runRequest(state *responsesWSCallState, message []byte, envelope responsesWSCreateEvent, streamID string, requestID string) {
	create, parseErr := normalizeResponsesWSCreateEvent(message, envelope, streamID)
	var apiErr *types.NewAPIError
	var upstreamURLs []string
	defer func() {
		if recovered := recover(); recovered != nil {
			apiErr = types.NewError(fmt.Errorf("responses websocket request panic: %v", recovered), types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
			state.closeCode = websocket.CloseInternalServerErr
		}
		// Finish the middleware count before publishing the terminal event. Hold
		// admission while writing it so an immediate next create cannot race
		// the current request's release. A failing request also shuts down
		// before that release, so a concurrent upstream close cannot report it
		// as a normal closure; shutdown itself takes neither lock.
		outgoing := state.terminal
		if apiErr != nil {
			if body, err := buildResponsesWSErrorPayload(envelope.EventID, streamID, apiErr, upstreamURLs...); err == nil {
				outgoing = &responsesWSMessage{kind: websocket.TextMessage, body: body}
			}
		}
		s.clientWriteMu.Lock()
		s.stateMu.Lock()
		if outgoing != nil {
			if err := s.client.SetWriteDeadline(s.clientWriteBudget.Deadline(time.Now(), len(outgoing.body))); err != nil {
				state.closeCode = websocket.CloseInternalServerErr
			} else if err := s.client.WriteMessage(outgoing.kind, outgoing.body); err != nil {
				state.closeCode = websocket.CloseInternalServerErr
			}
		}
		if state.closeCode != 0 {
			s.shutdown(state.closeCode, state.closeReason)
		}
		s.current = nil
		close(state.done)
		s.stateMu.Unlock()
		s.clientWriteMu.Unlock()
	}()
	request := s.request.Clone(common.WithWebSocketTurnStart(s.ctx, state.received))
	request.Body = io.NopCloser(bytes.NewReader(message))
	request.ContentLength = int64(len(message))
	request.Header.Set("Content-Type", "application/json")
	apiErr = s.runner(request, requestID, func(c *gin.Context) *types.NewAPIError {
		common.SetContextKey(c, appconstant.ContextKeyIsStream, true)
		if parseErr != nil {
			err := newResponsesWSInvalidRequestError(parseErr)
			common.SetContextKey(c, appconstant.ContextKeyOriginalModel, create.Request.Model)
			service.RecordRelayFailure(c, 0, err, nil)
			return err
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(create.Body))
		c.Request.ContentLength = int64(len(create.Body))
		callErr := s.runCall(c, state, create)
		upstreamURLs = common.UpstreamAddresses(c)
		return service.RiskClientError(c, callErr)
	})
	if apiErr != nil && (apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden) {
		state.closeCode = websocket.ClosePolicyViolation
	}
}

func (s *responsesWSSession) runCall(c *gin.Context, state *responsesWSCallState, create responsesWSCreateRequest) (apiErr *types.NewAPIError) {
	policy := service.RequestPolicy(c)
	modelName := create.Request.Model
	started := time.Now()
	var info *relaycommon.RelayInfo
	billingPrepared := false
	var ingressSteps []relaycommon.RequestPluginStep
	var ingressRecord []relaycommon.RequestPluginRecord
	var channelID int
	var errorLogged bool
	// stopErr is the error the client gets for a response a request plugin
	// stopped while checking its text.
	var stopErr *types.NewAPIError
	var completed bool
	defer func() {
		if recovered := recover(); recovered != nil {
			apiErr = types.NewError(fmt.Errorf("responses websocket call panic: %v", recovered), types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
			state.closeCode = websocket.CloseInternalServerErr
			logErr := types.NewError(errors.New("Relay request failed internally"), types.ErrorCodeBadResponse)
			service.RecordRelayFailure(c, channelID, logErr, info)
			errorLogged = true
		}
		if info == nil && modelName != "" {
			info = &relaycommon.RelayInfo{OriginModelName: modelName, UsingGroup: common.GetContextKeyString(c, appconstant.ContextKeyUsingGroup), StartTime: started}
			info.SetRequestPluginIngress(ingressSteps, ingressRecord)
		}
		if state.transfer != nil {
			state.transfer.Finish(completed && apiErr == nil && stopErr == nil, common.GetRelayTiming(c).FirstOutputMS())
		}
		// Local encoder pressure carries no evidence about upstream health.
		if s.transferEpoch == "" || !c.GetBool("cpr_local_busy") {
			perfmetrics.RecordRelayResult(c.Request.Context(), info, apiErr)
		}
		if !errorLogged {
			service.RecordRelayFailure(c, channelID, cmp.Or(apiErr, stopErr), info)
		}
		if info != nil && billingPrepared {
			apiErr = RefundFailedRequestBilling(c, info, apiErr)
		}
		// The request plugins' report hooks get the response once it settled.
		requestplugin.Report(c, types.RelayFormatOpenAIResponses, info, ingressRecord, cmp.Or(apiErr, stopErr))
	}()
	if modelName == "" {
		return newResponsesWSInvalidRequestError(errors.New("model is required"))
	}
	common.SetContextKey(c, appconstant.ContextKeyOriginalModel, modelName)
	common.SetContextKey(c, appconstant.ContextKeyRequestStartTime, time.Now())
	service.CaptureClientRequest(c, dto.RequestTypeWebSocket)
	// As on HTTP, the request plugins' ingress reads the create before the
	// model access and channel checks; a changed body is decoded again.
	changed, ingressSteps, ingressRecord, ingressErr := requestplugin.SocketIngress(c, types.RelayFormatOpenAIResponses)
	if ingressErr != nil {
		return ingressErr
	}
	if changed {
		if apiErr = reloadResponsesWSCreate(c, &create); apiErr != nil {
			return apiErr
		}
	}
	if apiErr = checkResponsesWSModelAccess(c, modelName); apiErr != nil {
		return apiErr
	}
	service.GetChannelConstraints(c).AddFilter(appdto.ChannelFilter{Kind: appdto.FilterRequestPath, RequestPath: c.Request.URL.Path})

	timing := common.GetRelayTiming(c)
	var attempt *common.WSAttempt
	var payload []byte
	if relaychannel.SiteWebSocket() {
		current, err := publication.Current()
		if err != nil || s.lockedChannelID != 0 && s.lockedPolicy != current.Version {
			return types.NewErrorWithStatusCode(errors.New("channel policy changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		s.lockedPolicy = current.Version
	}
	if s.lockedChannelID != 0 {
		selection := time.Now()
		apiErr = s.restoreConnectionContext(c, modelName)
		timing.RecordSelection(selection)
		if apiErr != nil {
			return apiErr
		}
		channelID = s.lockedChannelID
		info = relaycommon.GenRelayInfoResponsesWebSocket(c, &create.Request, create.Body)
		info.IsStream = true
		info.SetRequestPluginIngress(ingressSteps, ingressRecord)
		if apiErr = PrepareRequestBilling(c, info); apiErr != nil {
			return apiErr
		}
		billingPrepared = true
		payload, apiErr = buildResponsesWSCreatePayload(c, info, create.Request, create.Generate, create.StreamID)
		if apiErr != nil {
			return apiErr
		}
		// A path template uses the mapped model, so the same route definition
		// can still require a different handshake.
		if strings.Contains(s.lockedRoute.UpstreamPath, "{model}") && info.UpstreamModelName != s.lockedUpstreamModel {
			return newResponsesWSInvalidRequestError(fmt.Errorf("model %q requires a different upstream route; reconnect required", modelName))
		}
		if modelName != s.initialModel && !reflect.DeepEqual(relaycommon.GetEffectiveHeaderOverride(info), s.lockedHeaderOverride) {
			return newResponsesWSInvalidRequestError(fmt.Errorf("model %q requires different upstream headers; reconnect required", modelName))
		}
		attempt = timing.BeginWSAttempt(channelID, state.turn, true, s.compression)
		if apiErr = s.writeCreate(c, state, payload, attempt); apiErr != nil {
			return apiErr
		}
	} else {
		retry := &service.RetryParam{Ctx: c, TokenGroup: common.GetContextKeyString(c, appconstant.ContextKeyUsingGroup), ModelName: modelName, RequestPath: c.Request.URL.Path, Retry: common.GetPointer(0)}
		for ; retry.GetRetry() <= common.RetryTimes; retry.IncreaseRetry() {
			service.ResetRiskReply(c)
			channelID = 0
			errorLogged = false
			var channel *appmodel.Channel
			selection := time.Now()
			channel, apiErr = selectResponsesWSChannel(c, modelName, retry)
			timing.RecordSelection(selection)
			if channel != nil {
				channelID = channel.Id
			}
			if apiErr != nil {
				return apiErr
			}
			service.AppendUsedChannel(c, channel.Id)
			if info == nil {
				info = relaycommon.GenRelayInfoResponsesWebSocket(c, &create.Request, create.Body)
				info.IsStream = true
				info.SetRequestPluginIngress(ingressSteps, ingressRecord)
				if apiErr = PrepareRequestBilling(c, info); apiErr != nil {
					return apiErr
				}
				billingPrepared = true
			} else {
				info.RetryIndex = retry.GetRetry()
				if info.OrganizationPrice == nil {
					info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)
				}
				if apiErr = service.PrepareTieredBillingForSelectedGroup(c, info); apiErr != nil {
					return apiErr
				}
			}
			info.RetryIndex = retry.GetRetry()
			policy.BeginAttempt(channel, info.UsingGroup)
			payload, apiErr = buildResponsesWSCreatePayload(c, info, create.Request, create.Generate, create.StreamID)
			if apiErr != nil {
				return apiErr
			}
			adaptor := GetAdaptor(info.ApiType)
			adaptor.Init(info)
			attempt = timing.BeginWSAttempt(channelID, state.turn, false, "")
			if channel.Type == appconstant.ChannelTypeCPR && attempt != nil {
				previous := ojson.GetBytesNoCopy(payload, "previous_response_id")
				attempt.PreviousResponseIDPresent = common.GetPointer(previous.Exists() && previous.Raw != "null" && previous.Raw != `""`)
			}
			target, dialErr := relaychannel.DialWebSocket(adaptor, c, info, attempt)
			if dialErr != nil {
				attempt.Failed()
				apiErr = service.NormalizeViolationFeeError(types.NewError(dialErr, types.ErrorCodeDoRequestFailed))
				service.ResetStatusCode(apiErr, c.GetString("status_code_mapping"))
				info.LastError = apiErr
				decision := service.DecideRelayRetry(c, apiErr, common.RetryTimes-retry.GetRetry())
				service.RecordPolicyFailure(c, channel.Id, apiErr, decision)
				service.ProcessChannelError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, info.ApiKey, channel.GetAutoBan()), apiErr, info)
				errorLogged = true
				if decision.Action == "retry" {
					continue
				}
				return apiErr
			}
			if attempt != nil {
				s.compression = attempt.WSCompression
			}
			if channel.Type == appconstant.ChannelTypeCPR {
				s.transferEpoch = c.GetString("cpr_ws_epoch")
				conn, _ := c.Get("cpr_ws_connection")
				s.transfer, _ = conn.(*cprtransfer.WSConnection)
			}
			if !s.setTarget(target) {
				attempt.Failed()
				return types.NewError(context.Canceled, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
			}
			if apiErr = s.writeCreate(c, state, payload, attempt); apiErr != nil && state.closeCode != 0 {
				return apiErr
			}
			// A local CPR admission failure leaves this handshake intact. Bind
			// it before returning the error so a new turn rechecks the same
			// channel, credentials and connection settings. Never replay a create.
			s.initialModel, s.lockedUpstreamModel = modelName, info.UpstreamModelName
			s.lockedChannelID, s.lockedGroup = channel.Id, info.UsingGroup
			s.lockedKey, s.lockedKeyIndex = info.ApiKey, info.ChannelMultiKeyIndex
			s.lockedHeaderOverride = relaycommon.GetEffectiveHeaderOverride(info)
			if channel.Type == appconstant.ChannelTypeCPR {
				s.lockedCPRGeneration = c.GetString("cpr_ws_generation")
				s.lockedCPRUser, s.lockedCPRToken = info.UserId, info.TokenId
				s.lockedCPRUserGroup = common.GetContextKeyString(c, appconstant.ContextKeyUserGroup)
				s.lockedCPRTokenGroup = common.GetContextKeyString(c, appconstant.ContextKeyTokenGroup)
			}
			s.lockedRoute, _ = connectionOtherSettings(c, channel).AdvancedCustom.MatchPathForModel(c.Request.URL.Path, modelName)
			s.lockedContext = make(map[appconstant.ContextKey]any)
			for _, key := range []appconstant.ContextKey{
				appconstant.ContextKeyChannelId, appconstant.ContextKeyChannelName, appconstant.ContextKeyChannelType,
				appconstant.ContextKeyChannelCreateTime, appconstant.ContextKeyChannelSetting, appconstant.ContextKeyChannelOtherSetting,
				appconstant.ContextKeyChannelParamOverride, appconstant.ContextKeyChannelHeaderOverride, appconstant.ContextKeyChannelOrganization,
				appconstant.ContextKeyChannelAutoBan, appconstant.ContextKeyChannelModelMapping, appconstant.ContextKeyChannelStatusCodeMapping,
				appconstant.ContextKeyChannelIsMultiKey, appconstant.ContextKeyChannelMultiKeyIndex, appconstant.ContextKeyChannelKey, appconstant.ContextKeyChannelBaseUrl,
				appconstant.ContextKeyUpstreamRequestOrigin, appconstant.ContextKeyProviderPlugin,
			} {
				if value, ok := c.Get(string(key)); ok {
					s.lockedContext[key] = value
				}
			}
			s.registerChannelClose(channel.Id)
			s.startTargetReader(target)
			break
		}
		if apiErr != nil {
			return apiErr
		}
	}
	if relaychannel.SiteWebSocket() {
		info.ObserveOutboundModel(info.UpstreamModelName)
	} else if field := ojson.GetBytesNoCopy(payload, "model"); field.Type == ojson.String {
		info.ObserveOutboundModel(field.Str)
	}

	// The request plugins' reply check reads the text of the response before
	// the client gets it; without a reply or report instance the events go
	// out untouched.
	socket := requestplugin.ResponsesSocket(c, info, func(message []byte) {
		if err := s.writeClient(websocket.TextMessage, message); err != nil {
			s.shutdown(websocket.CloseInternalServerErr, "")
			return
		}
		// Reply plugins may buffer, mask or discard the original delta.
		var delivered dto.ResponsesStreamResponse
		if common.Unmarshal(message, &delivered) == nil {
			helper.RecordResponsesOutput(c, &delivered)
		}
	})
	// terminalOf is the event that ends the response for the client: the
	// reply check reads the rest of the text first, and a response it
	// stopped ends with the error instead.
	var responseID string
	terminalOf := func(incoming responsesWSMessage) *responsesWSMessage {
		if socket != nil && stopErr == nil && incoming.kind == websocket.TextMessage {
			if body := socket.Terminal(incoming.body); body != nil {
				incoming.body = body
			}
			stopErr = socket.Stopped()
		}
		if stopErr == nil {
			incoming.body = service.RiskClientPayload(c, incoming.body)
			return &incoming
		}
		openAIErr := stopErr.ToOpenAIError(common.UpstreamAddresses(c)...)
		body, _ := common.Marshal(&responsesWSErrorEvent{Type: "error", Status: stopErr.StatusCode, EventID: create.EventID, StreamID: create.StreamID, ResponseID: responseID, Error: &openAIErr})
		return &responsesWSMessage{kind: websocket.TextMessage, body: body}
	}
	// finishSocket ends the reply check of a response that ended without
	// its terminal event.
	finishSocket := func() {
		if socket != nil && stopErr == nil {
			socket.Finish()
			stopErr = socket.Stopped()
		}
	}

	accumulator := service.NewResponsesUsageAccumulator(info)
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.RequireTerminal()
	common.SetContextKey(c, appconstant.ContextKeyResponseStreamStatus, info.StreamStatus)
	timeout := time.Duration(appconstant.StreamingTimeout) * time.Second
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	idle := time.NewTimer(timeout)
	defer idle.Stop()
	accepted := false
	warmup := bytes.Equal(bytes.TrimSpace(create.Generate), []byte("false"))
	var pendingControl []byte
	var sentControl []byte
	awaitingInterruptAck := false
	// cancelled is set once the response.cancel of a stop went upstream.
	cancelled := false
	for {
		select {
		case incoming := <-state.inbox:
			idle.Reset(timeout)
			if incoming.err != nil {
				attempt.Failed()
				finishSocket()
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonScannerErr, incoming.err)
				state.closeCode, state.closeReason = websocket.CloseInternalServerErr, "upstream connection closed"
				ConsumeResponsesQuota(c, info, accumulator.Finish())
				return nil
			}
			if incoming.kind == websocket.PongMessage {
				frame, err := state.transfer.Receipt(s.ctx, incoming.body)
				if err == nil && frame != nil {
					err = s.writeTarget(websocket.BinaryMessage, frame)
					if attempt != nil {
						attempt.Upload = state.transfer.Upload
					}
				}
				if err != nil {
					attempt.Failed()
					state.closeCode = websocket.CloseInternalServerErr
					return types.NewError(err, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
				}
				continue
			}
			info.SetFirstResponseTime()
			var event struct {
				dto.ResponsesStreamResponse
				StreamID   string `json:"stream_id"`
				ResponseID string `json:"response_id"`
			}
			currentEvent := false
			if err := common.Unmarshal(incoming.body, &event); err != nil {
				info.StreamStatus.RecordError("invalid upstream websocket event")
			} else {
				interruptAck := event.Type == responsesWSEventInterruptAccepted || event.Type == responsesWSEventInterruptFailed
				if interruptAck {
					if !awaitingInterruptAck || event.ResponseID != responseID || event.StreamID != "" && event.StreamID != create.StreamID {
						continue
					}
					awaitingInterruptAck = false
					if event.Type == responsesWSEventInterruptFailed {
						sentControl = nil
					}
				}
				if event.Type != "error" && event.StreamID != "" && event.StreamID != create.StreamID {
					if err := s.writeClient(incoming.kind, incoming.body); err != nil {
						s.shutdown(websocket.CloseInternalServerErr, "")
					}
					continue
				}
				// A repeated terminal from the previous response must never finish
				// a subsequent request on this persistent connection.
				if event.Response != nil && event.Response.ID != "" && event.Response.ID == s.lastResponseID {
					continue
				}
				if event.Type == "error" {
					var rejection responsesWSErrorEvent
					_ = common.Unmarshal(incoming.body, &rejection)
					if rejection.ResponseID != "" && rejection.ResponseID == s.lastResponseID {
						continue
					}
					terminal, ambiguous, controlError := responsesWSErrorEndsRequest(rejection, create.StreamID, responseID, sentControl)
					if !terminal {
						if controlError {
							sentControl = nil
							awaitingInterruptAck = false
						}
						// A stopped response sends nothing more before its error.
						if stopErr == nil {
							if err := s.writeClient(incoming.kind, incoming.body); err != nil {
								s.shutdown(websocket.CloseInternalServerErr, "")
							}
						}
						continue
					}
					service.ObserveRiskError(c, rejection.Status, incoming.body)
					attempt.FirstFrame(incoming.received)
					timing.RecordEventAt(incoming.received)
					if attempt != nil {
						if rejection.ResponseID != "" {
							attempt.ResponseID = common.DiagnosticToken(rejection.ResponseID)
						}
						if s.transfer != nil || s.lockedRoute.CPRTransport {
							observeCPRWSHeaders(attempt, incoming.body, true)
						}
					}
					if accepted {
						if rejection.Error != nil {
							code := ""
							if rejection.Error.Code != nil {
								code = fmt.Sprint(rejection.Error.Code)
							}
							info.StreamStatus.MarkFailed(code, rejection.Error.Type, rejection.Status)
						}
						accumulator.Observe(&event.ResponsesStreamResponse, incoming.body)
						info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
						s.lastResponseID = responseID
						state.terminal = terminalOf(incoming)
						if ambiguous {
							state.closeCode = websocket.CloseInternalServerErr
						}
						ConsumeResponsesQuota(c, info, accumulator.Finish())
						return nil
					}
					if rejection.Error == nil {
						// An error frame without an error object still describes the
						// rejected request; keep the client-facing type stable.
						rejection.Error = &types.OpenAIError{Type: "invalid_request_error", Message: event.Message, Code: event.Code}
					}
					rejected := types.WithOpenAIError(*rejection.Error, rejection.Status, types.ErrOptionWithSkipRetry())
					if rejected.StatusCode < 400 || rejected.StatusCode > 599 {
						rejected.StatusCode = http.StatusBadRequest
					}
					return rejected
				}
				var currentID string
				if event.Response != nil {
					currentID = event.Response.ID
				}
				currentEvent = !interruptAck && event.Type != "" &&
					(currentID == "" || responseID == "" || currentID == responseID) &&
					(event.ResponseID == "" || event.ResponseID != s.lastResponseID &&
						(responseID == "" || event.ResponseID == responseID) && (currentID == "" || event.ResponseID == currentID))
				if currentEvent {
					service.ObserveRiskError(c, 0, incoming.body)
					attempt.FirstFrame(incoming.received)
					receipt := common.ResponseReceipt{Received: incoming.received}
					if common.IsRelayEvent(event.Type) {
						receipt.First = timing.RecordEventAt(incoming.received)
					}
					if !warmup || event.Type != "response.in_progress" {
						timing.ObserveResponseAt(event.Type, currentID, incoming.body, receipt)
					}
					if attempt != nil && (s.transfer != nil || s.lockedRoute.CPRTransport) && event.Type == "response.metadata" {
						observeCPRWSHeaders(attempt, incoming.body, false)
					}
				}
				if !interruptAck && strings.HasPrefix(event.Type, "response.") {
					if !accepted {
						// Like HTTP, bind the session only once upstream accepted the request.
						service.RecordChannelAffinity(c, s.lockedChannelID)
					}
					accepted = true
					if currentEvent && currentID != "" {
						responseID = currentID
						if event.Type == "response.created" {
							s.stateMu.Lock()
							state.responseID = responseID
							s.stateMu.Unlock()
						}
					}
				}
				accumulator.Observe(&event.ResponsesStreamResponse, incoming.body)
			}
			switch event.Type {
			case "response.completed", "response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled":
				completed = event.Type == "response.completed" || event.Type == "response.done"
				if event.Response != nil {
					s.lastResponseID = event.Response.ID
				}
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
				state.terminal = terminalOf(incoming)
				ConsumeResponsesQuota(c, info, accumulator.Finish())
				return nil
			}
			if stopErr == nil {
				if currentEvent {
					incoming.body = service.RiskClientPayload(c, incoming.body)
				}
				if socket != nil && incoming.kind == websocket.TextMessage {
					socket.Event(incoming.body)
					stopErr = socket.Stopped()
				} else if err := s.writeClient(incoming.kind, incoming.body); err != nil {
					s.shutdown(websocket.CloseInternalServerErr, "")
				} else if currentEvent {
					helper.RecordResponsesOutput(c, &event.ResponsesStreamResponse)
				}
			}
			if accepted && pendingControl != nil {
				if err := s.writeTarget(websocket.TextMessage, pendingControl); err != nil {
					s.shutdown(websocket.CloseInternalServerErr, "")
				}
				sentControl = pendingControl
				pendingControl = nil
			}
			if stopErr != nil && !cancelled && sentControl == nil {
				// A stop ends the response as a client cancel does; the
				// upstream terminal settles it and the client gets the error.
				cancelled = true
				cancel := map[string]string{"type": "response.cancel", "event_id": "evt_" + common.GetUUID()}
				if responseID != "" {
					cancel["response_id"] = responseID
				}
				if create.StreamID != "" {
					cancel["stream_id"] = create.StreamID
				}
				body, _ := common.Marshal(cancel)
				if err := s.writeTarget(websocket.TextMessage, body); err != nil {
					s.shutdown(websocket.CloseInternalServerErr, "")
				}
				sentControl = body
			}
		case control := <-state.controls:
			if stopErr != nil {
				// The response is already ending.
				continue
			}
			if pendingControl != nil || sentControl != nil {
				if control.interruptResponseID == "" {
					s.sendError(c, control.eventID, control.streamID, newResponsesWSInvalidRequestError(errors.New("a response control event is already pending")))
				}
				continue
			}
			if control.interruptResponseID != "" && control.interruptResponseID != responseID {
				continue
			}
			if !accepted {
				pendingControl = control.body
				continue
			}
			if err := s.writeTarget(websocket.TextMessage, control.body); err != nil {
				s.shutdown(websocket.CloseInternalServerErr, "")
			}
			sentControl = control.body
			awaitingInterruptAck = control.interruptResponseID != ""
		case <-idle.C:
			attempt.Failed()
			finishSocket()
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonTimeout, context.DeadlineExceeded)
			state.closeCode, state.closeReason = websocket.CloseInternalServerErr, "upstream response timed out"
			ConsumeResponsesQuota(c, info, accumulator.Finish())
			return nil
		case <-s.ctx.Done():
			attempt.Failed()
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, s.ctx.Err())
			ConsumeResponsesQuota(c, info, accumulator.Finish())
			return nil
		}
	}
}

// A single generation is active, but a cancel can fail independently. Correlate
// available IDs first; uncorrelated control/server errors require a bounded
// connection close because continuing could leave the generation stuck forever.
func responsesWSErrorEndsRequest(event responsesWSErrorEvent, streamID, responseID string, control []byte) (terminal, ambiguous, controlError bool) {
	if len(control) > 0 {
		var pending struct {
			EventID    string `json:"event_id"`
			StreamID   string `json:"stream_id"`
			ResponseID string `json:"response_id"`
		}
		_ = common.Unmarshal(control, &pending)
		if event.EventID != "" && event.EventID == pending.EventID {
			return false, false, true
		}
		if event.ResponseID != "" && event.ResponseID == pending.ResponseID && event.ResponseID != responseID {
			return false, false, true
		}
		if (event.StreamID == "" || event.StreamID == pending.StreamID) && event.Error != nil && event.Error.Type == "invalid_request_error" {
			switch event.Error.Code {
			case "response_not_found", "response_not_active", "response_already_completed":
				return false, false, true
			}
		}
	}
	if event.StreamID != "" && event.StreamID != streamID || responseID != "" && event.ResponseID != "" && event.ResponseID != responseID {
		return false, false, false
	}
	return true, len(control) > 0 && event.ResponseID == "", false
}

func (s *responsesWSSession) restoreConnectionContext(c *gin.Context, model string) *types.NewAPIError {
	channel, err := appmodel.CacheGetChannel(s.lockedChannelID)
	if err != nil || channel == nil || channel.Status != common.ChannelStatusEnabled || !channel.GetSetting().ResponsesWebSocketEnabled {
		return types.NewErrorWithStatusCode(errors.New("Responses WebSocket is disabled for this channel"), types.ErrorCode(appdto.FilterResponsesWebSocket), http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	client := service.ClientRequestFilter(c)
	if !channel.AllowsRequest(dto.RequestTypeWebSocket, client.UserAgent) {
		return types.NewErrorWithStatusCode(errors.New("request is not permitted on this channel"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	keyEnabled := channel.Key == s.lockedKey
	if channel.ChannelInfo.IsMultiKey {
		keys := channel.GetKeys()
		status := channel.ChannelInfo.MultiKeyStatusList[s.lockedKeyIndex]
		keyEnabled = s.lockedKeyIndex >= 0 && s.lockedKeyIndex < len(keys) && keys[s.lockedKeyIndex] == s.lockedKey && (status == 0 || status == common.ChannelStatusEnabled)
	}
	if !keyEnabled {
		return types.NewErrorWithStatusCode(errors.New("the upstream connection credential is no longer enabled"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	// Changes that alter the physical upstream connection require a new
	// handshake. Request-level settings can be refreshed without rotating keys.
	if channel.Type != s.lockedContext[appconstant.ContextKeyChannelType] ||
		!relaychannel.SiteWebSocket() && channel.GetBaseURL() != s.lockedContext[appconstant.ContextKeyChannelBaseUrl] ||
		!reflect.DeepEqual(channel.GetHeaderOverride(), s.lockedContext[appconstant.ContextKeyChannelHeaderOverride]) {
		return types.NewErrorWithStatusCode(errors.New("upstream connection settings changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if previous, ok := s.lockedContext[appconstant.ContextKeyChannelSetting].(dto.ChannelSettings); ok {
		current := channel.GetSetting()
		if previous.Proxy != current.Proxy {
			return types.NewErrorWithStatusCode(errors.New("upstream proxy changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		if previous.TLSInsecureSkipVerify != current.TLSInsecureSkipVerify {
			return types.NewErrorWithStatusCode(errors.New("upstream connection settings changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
	}
	// An advanced custom connection was dialed through the route matched for
	// this model. Only the fields that shape the upstream handshake force a
	// reconnect: target path, protocol conversion and credential placement.
	// Other channel types match the zero route on both sides.
	if pinned, ok := s.lockedContext[appconstant.ContextKeyProviderPlugin]; ok {
		c.Set(string(appconstant.ContextKeyProviderPlugin), pinned)
	}
	otherSettings := connectionOtherSettings(c, channel)
	route, matched := otherSettings.AdvancedCustom.MatchPathForModel(c.Request.URL.Path, model)
	if channel.Type == appconstant.ChannelTypeCPR {
		previous, ok := s.lockedContext[appconstant.ContextKeyChannelOtherSetting].(dto.ChannelOtherSettings)
		validProfile := true
		if !relaychannel.SiteWebSocket() {
			p, err := channel.CPRProfile()
			validProfile = err == nil && p.Generation == s.lockedCPRGeneration
		}
		if !ok || !validProfile || !reflect.DeepEqual(previous.CPR, otherSettings.CPR) ||
			s.lockedCPRUser != common.GetContextKeyInt(c, appconstant.ContextKeyUserId) ||
			s.lockedCPRToken != common.GetContextKeyInt(c, appconstant.ContextKeyTokenId) ||
			s.lockedCPRUserGroup != common.GetContextKeyString(c, appconstant.ContextKeyUserGroup) ||
			s.lockedCPRTokenGroup != common.GetContextKeyString(c, appconstant.ContextKeyTokenGroup) {
			return types.NewErrorWithStatusCode(errors.New("upstream connection settings changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
	}
	requiresRoute := appconstant.SupportsProtectedCPRRoute(channel.Type) || channel.Type == appconstant.ChannelTypeTaskPlugin
	if requiresRoute && !matched ||
		strings.TrimSpace(route.UpstreamPath) != strings.TrimSpace(s.lockedRoute.UpstreamPath) ||
		route.IsNative() != s.lockedRoute.IsNative() ||
		route.CPRTransport != s.lockedRoute.CPRTransport ||
		!reflect.DeepEqual(route.Auth, s.lockedRoute.Auth) {
		if model != s.initialModel {
			return newResponsesWSInvalidRequestError(fmt.Errorf("model %q requires a different upstream route; reconnect required", model))
		}
		return types.NewErrorWithStatusCode(errors.New("upstream route changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	pin, pinned, _ := service.GetChannelConstraints(c).ResolvedPin()
	if site := appmodel.RequestSite(c.Request.Context()); site != nil && site.Kind == appmodel.SiteOrganization {
		candidates, err := service.OrganizationCandidates(c, model)
		matched := false
		for _, candidate := range candidates {
			if candidate.Group.Code == s.lockedGroup && candidate.Route.ChannelID == s.lockedChannelID {
				c.Set("organization_candidate", candidate)
				common.SetContextKey(c, appconstant.ContextKeyUsingGroup, s.lockedGroup)
				matched = true
				break
			}
		}
		if err != nil || !matched || pinned && pin.ChannelId != s.lockedChannelID {
			return types.NewErrorWithStatusCode(appmodel.ErrSiteMismatch, types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
	} else if pinned {
		if pin.ChannelId != s.lockedChannelID {
			return types.NewErrorWithStatusCode(errors.New("channel pin changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
	} else {
		group := common.GetContextKeyString(c, appconstant.ContextKeyUsingGroup)
		if group == "auto" {
			if !slices.Contains(service.GetRequestAutoGroups(c, common.GetContextKeyString(c, appconstant.ContextKeyUserGroup)), s.lockedGroup) {
				return types.NewErrorWithStatusCode(errors.New("the connection group is no longer allowed"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
			}
			group = s.lockedGroup
			common.SetContextKey(c, appconstant.ContextKeyAutoGroup, group)
		}
		if !appmodel.IsChannelEnabledForGroupModel(group, model, s.lockedChannelID) {
			if model != s.initialModel {
				return newResponsesWSInvalidRequestError(fmt.Errorf("model %q is not available on the current upstream channel; reconnect required", model))
			}
			return types.NewErrorWithStatusCode(errors.New("the connection channel is no longer allowed for this group and model"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
	}
	for key, value := range s.lockedContext {
		c.Set(string(key), value)
	}
	common.SetContextKey(c, appconstant.ContextKeyChannelSetting, channel.GetSetting())
	common.SetContextKey(c, appconstant.ContextKeyChannelOtherSetting, otherSettings)
	common.SetContextKey(c, appconstant.ContextKeyChannelParamOverride, channel.GetParamOverride())
	common.SetContextKey(c, appconstant.ContextKeyChannelModelMapping, channel.GetModelMapping())
	common.SetContextKey(c, appconstant.ContextKeyChannelStatusCodeMapping, channel.GetStatusCodeMapping())
	policy := service.RequestPolicy(c)
	policy.BeginAttempt(channel, s.lockedGroup)
	policy.AddEvent(service.PolicyEvent{ChannelID: channel.Id, Decision: service.PolicyDecision{Action: "select", Reason: "pinned_channel", Source: "channel_constraint"}})
	return nil
}

// connectionOtherSettings is the channel's other settings as its requests use
// them: a task plugin channel runs on the relay routes of the plugin pinned
// for the connection, with the channel's plugin config.
func connectionOtherSettings(c *gin.Context, channel *appmodel.Channel) dto.ChannelOtherSettings {
	otherSettings := channel.GetOtherSettings()
	pinned, _ := common.GetContextKey(c, appconstant.ContextKeyProviderPlugin)
	if plugin, ok := pinned.(jsplugin.PinnedPlugin); ok && channel.Type == appconstant.ChannelTypeTaskPlugin {
		otherSettings.AdvancedCustom = plugin.Plugin.Meta.ChannelRelayConfig(plugin.Plugin.ChannelConfigFor(otherSettings.PluginConfig), otherSettings.PluginRoutes)
	}
	return otherSettings
}

// reloadResponsesWSCreate decodes a create body the request plugins' ingress
// changed, with the checks the first decode applied.
func reloadResponsesWSCreate(c *gin.Context, create *responsesWSCreateRequest) *types.NewAPIError {
	storage, err := common.GetBodyStorage(c)
	var body []byte
	if err == nil {
		body, err = storage.Bytes()
	}
	var request dto.OpenAIResponsesRequest
	if err == nil {
		err = common.Unmarshal(body, &request)
	}
	if err == nil && helper.ExceedsMaxTokensLimit(request.MaxOutputTokens) {
		err = errors.New("max_output_tokens is invalid")
	}
	if err != nil {
		return newResponsesWSInvalidRequestError(err)
	}
	request.Stream = nil
	request.StreamOptions = nil
	create.Request = request
	return nil
}

func buildResponsesWSCreatePayload(c *gin.Context, info *relaycommon.RelayInfo, req dto.OpenAIResponsesRequest, generate common.RawMessage, streamID string) ([]byte, *types.NewAPIError) {
	if relaychannel.SiteWebSocket() {
		// The site prices the original model and forwards the authorized
		// request. Conversion and sensitive overrides run on the relay.
		info.InitChannelMeta(c)
		if err := helper.ModelMappedHelper(c, info, &req); err != nil {
			return nil, newResponsesWSInvalidRequestError(err)
		}
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return nil, newResponsesWSInvalidRequestError(err)
		}
		raw, err := storage.Bytes()
		if err != nil {
			return nil, newResponsesWSInvalidRequestError(err)
		}
		frame, err := buildResponsesWSCreateEvent(raw, generate, streamID)
		if err != nil {
			return nil, newResponsesWSInvalidRequestError(err)
		}
		c.Set(relaychannel.SocketOpeningFrame, frame)
		return frame, nil
	}
	_, body, closer, apiErr := PrepareResponsesRequest(c, info, &req)
	if apiErr != nil {
		return nil, apiErr
	}
	defer closer.Close()
	jsonData, err := io.ReadAll(body)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	event, err := buildResponsesWSCreateEvent(jsonData, generate, streamID)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return event, nil
}

func (s *responsesWSSession) startTargetReader(target *websocket.Conn) {
	limit := int64(helper.DefaultMaxScannerBufferSize)
	if appconstant.StreamScannerMaxBufferMB > 0 {
		limit = int64(appconstant.StreamScannerMaxBufferMB) << 20
	}
	target.SetReadLimit(limit)
	if s.transferEpoch != "" {
		// Only the private peer may acknowledge a snapshot or explicitly
		// decline a delta. Serialize these controls with response processing.
		target.SetPongHandler(func(data string) error {
			if !strings.HasPrefix(data, "CPA1") && !strings.HasPrefix(data, "CPM1") {
				return nil
			}
			if state := s.getCurrent(); state != nil {
				select {
				case state.inbox <- responsesWSMessage{kind: websocket.PongMessage, body: []byte(data)}:
					return nil
				case <-state.done:
				case <-s.ctx.Done():
				}
			}
			return cprtransfer.ErrProtocol
		})
	}
	s.workers.Go(func() {
		for {
			kind, body, err := target.ReadMessage()
			incoming := responsesWSMessage{kind: kind, body: body, err: err, received: time.Now()}
			if state := s.getCurrent(); state != nil {
				select {
				case state.inbox <- incoming:
					if err != nil {
						return
					}
					continue
				case <-state.done:
				case <-s.ctx.Done():
					return
				}
			}
			// No request owns this message. An idle upstream that closed
			// normally ends the client session with the same code.
			if err != nil {
				code := websocket.CloseInternalServerErr
				if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
					code = err.(*websocket.CloseError).Code
				}
				s.shutdown(code, "upstream connection closed")
				return
			}
			if writeErr := s.writeClient(kind, body); writeErr != nil {
				s.shutdown(websocket.CloseInternalServerErr, "")
				return
			}
		}
	})
}

func (s *responsesWSSession) getCurrent() *responsesWSCallState {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.current
}

func (s *responsesWSSession) tryReserveCurrent(state *responsesWSCallState) bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.current != nil {
		return false
	}
	s.current = state
	return true
}

func (s *responsesWSSession) getTarget() *websocket.Conn {
	s.connectionMu.Lock()
	defer s.connectionMu.Unlock()
	return s.target
}

func (s *responsesWSSession) setTarget(target *websocket.Conn) bool {
	s.connectionMu.Lock()
	defer s.connectionMu.Unlock()
	if s.ctx.Err() != nil {
		_ = target.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
		_ = target.Close()
		return false
	}
	s.target = target
	return true
}

// The WS handshake belongs to the connection. Only the current turn's
// metadata may supply an ID, and a correlation ID can belong to either hop.
func observeCPRWSHeaders(attempt *common.WSAttempt, raw []byte, failure bool) {
	var event struct {
		Headers struct {
			Correlation string `json:"x-request-id"`
			Gateway     string `json:"x-gateway-request-id"`
		} `json:"headers"`
	}
	if common.Unmarshal(raw, &event) != nil {
		return
	}
	if failure {
		// CPR-generated errors explicitly distinguish the gateway ID. Clear
		// any opening ID from metadata even if this error has no usable ID.
		attempt.GatewayRequestID = common.DiagnosticToken(event.Headers.Gateway)
		attempt.UpstreamRequestID = common.DiagnosticToken(event.Headers.Correlation)
	} else if attempt.UpstreamRequestID == "" {
		attempt.UpstreamRequestID = common.DiagnosticToken(event.Headers.Correlation)
	}
}

func (s *responsesWSSession) writeCreate(c *gin.Context, state *responsesWSCallState, payload []byte, attempt *common.WSAttempt) *types.NewAPIError {
	previous := ojson.GetBytesNoCopy(payload, "previous_response_id")
	started := time.Now()
	kind := websocket.TextMessage
	if s.transferEpoch != "" {
		transfer, frame, err := s.transfer.PrepareWS(s.ctx, payload)
		state.transfer = transfer
		if err != nil {
			attempt.Failed()
			// These two errors occur before the first socket write. Keep
			// the connection and let the request worker refund this turn.
			switch err {
			case cprtransfer.ErrBusy, cprtransfer.ErrEncoderBusy:
				common.GetRelayTiming(c).Reject("encoder_busy")
				if attempt != nil {
					attempt.Upload = &common.UpstreamUpload{Protocol: "cpr-ws", FallbackReason: "encoder_busy", Resource: "encoder"}
				}
				c.Set("cpr_local_busy", true)
				return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayBusy)), middleware.ChatOverloadCode, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
			case cprtransfer.ErrWSFrameTooLarge:
				return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayCPRWSCreateTooLarge)), types.ErrorCodeInvalidRequest, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
			}
			state.closeCode = websocket.CloseInternalServerErr
			return types.NewError(err, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
		}
		kind, payload = websocket.BinaryMessage, frame
	}
	wire := payload
	if relaychannel.SiteWebSocket() && s.lockedChannelID == 0 {
		// The authenticated opening frame is already staged on the relay.
		kind, wire = websocket.BinaryMessage, []byte("commit")
	}
	if err := s.writeTarget(kind, wire); err != nil {
		attempt.Failed()
		state.closeCode = websocket.CloseInternalServerErr
		return types.NewError(err, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
	}
	attempt.Written(started, int64(len(payload)), previous.Type == ojson.String && strings.TrimSpace(previous.Str) != "")
	if attempt != nil && s.transfer != nil {
		if state.transfer != nil {
			attempt.Upload = state.transfer.Upload
		} else {
			attempt.Upload.Protocol = "direct-ws"
			attempt.Upload.FallbackReason = s.transfer.DirectReason
		}
	}
	return nil
}

func (s *responsesWSSession) writeTarget(kind int, message []byte) error {
	s.targetWriteMu.Lock()
	defer s.targetWriteMu.Unlock()
	target := s.getTarget()
	if target == nil {
		return errors.New("responses websocket upstream is not connected")
	}
	if err := target.SetWriteDeadline(time.Now().Add(responsesWSWriteTimeout)); err != nil {
		return err
	}
	return target.WriteMessage(kind, message)
}

func (s *responsesWSSession) writeClient(kind int, message []byte) error {
	s.clientWriteMu.Lock()
	defer s.clientWriteMu.Unlock()
	if err := s.client.SetWriteDeadline(s.clientWriteBudget.Deadline(time.Now(), len(message))); err != nil {
		return err
	}
	return s.client.WriteMessage(kind, message)
}

func (s *responsesWSSession) sendError(c *gin.Context, eventID, streamID string, apiErr *types.NewAPIError) {
	service.RecordRelayErrorLog(c, common.GetContextKeyInt(c, appconstant.ContextKeyChannelId), apiErr, nil)
	payload, err := buildResponsesWSErrorPayload(eventID, streamID, apiErr)
	if err == nil {
		_ = s.writeClient(websocket.TextMessage, payload)
	}
}

// shutdown ends the connection once. Each peer gets a close frame that says
// why, bounded to one second, and both sockets close even if a write failed.
// Close frames are control writes, which gorilla allows alongside a blocked
// data writer, so shutdown takes no write lock and never waits for workers.
func (s *responsesWSSession) shutdown(code int, reason string) {
	s.closeOnce.Do(func() {
		s.cancel()
		s.connectionMu.Lock()
		target, unregister := s.target, s.unregister
		s.target, s.unregister = nil, nil
		s.connectionMu.Unlock()
		if unregister != nil {
			unregister()
		}
		closeMessage := websocket.FormatCloseMessage(code, reason)
		_ = s.client.WriteControl(websocket.CloseMessage, closeMessage, time.Now().Add(time.Second))
		if target != nil {
			_ = target.WriteControl(websocket.CloseMessage, closeMessage, time.Now().Add(time.Second))
			_ = target.Close()
		}
		_ = s.client.Close()
	})
}

func (s *responsesWSSession) registerChannelClose(channelID int) {
	unregister := wsmanager.Register(channelID, wsmanager.KindResponses, s.closeForPolicy)
	s.connectionMu.Lock()
	if s.ctx.Err() != nil {
		s.connectionMu.Unlock()
		unregister()
		return
	}
	s.unregister = unregister
	s.connectionMu.Unlock()
}

// closeForPolicy tells both peers why the connection ends, like the realtime
// relay does.
func (s *responsesWSSession) closeForPolicy(reason string) {
	s.shutdown(websocket.ClosePolicyViolation, reason)
}

// Stream identity belongs to the WebSocket envelope. For the legacy wrapped
// input, the top-level field takes precedence over response.stream_id.
func parseResponsesWSEnvelope(message []byte) (responsesWSCreateEvent, string, error) {
	var event responsesWSCreateEvent
	if err := common.Unmarshal(message, &event); err != nil {
		return event, "", fmt.Errorf("invalid websocket event json: %w", err)
	}
	streamRaw := event.StreamID
	if len(streamRaw) == 0 && len(event.Request) > 0 {
		var wrapped struct {
			StreamID common.RawMessage `json:"stream_id"`
		}
		if err := common.Unmarshal(event.Request, &wrapped); err == nil {
			streamRaw = wrapped.StreamID
		}
	}
	var streamID string
	if len(streamRaw) > 0 {
		if err := common.Unmarshal(streamRaw, &streamID); err != nil || len(streamID) < 1 || len(streamID) > 256 {
			return event, "", errors.New("stream_id must contain 1-256 ASCII letters, digits, underscores, hyphens, or periods")
		}
		for _, char := range streamID {
			if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '_' || char == '-' || char == '.') {
				return event, "", errors.New("stream_id must contain only ASCII letters, digits, underscores, hyphens, or periods")
			}
		}
	}
	if strings.TrimSpace(event.Type) == "" {
		return event, streamID, errors.New("websocket event type is required")
	}
	return event, streamID, nil
}

func newResponsesWSInvalidRequestError(err error) *types.NewAPIError {
	return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}

// normalizeResponsesWSCreateEvent builds the HTTP-shaped request body from a
// response.create whose envelope the read loop already parsed and validated.
// The body is the message with the WebSocket members removed, and is decoded
// once as the typed request; the envelope is not parsed again.
func normalizeResponsesWSCreateEvent(message []byte, event responsesWSCreateEvent, streamID string) (responsesWSCreateRequest, error) {
	create := responsesWSCreateRequest{StreamID: streamID, Generate: event.Generate, EventID: event.EventID}
	// Edit the wrapped request on its own so outer fields cannot enter the HTTP body.
	source := message
	if len(event.Request) > 0 {
		source = event.Request
	}
	if !ojson.GetBytesNoCopy(source, "@this").IsObject() {
		return create, errors.New("response.create request must be a JSON object")
	}
	doc := ojson.NewDoc(source)
	if len(event.Request) > 0 {
		if generate := doc.Get("generate"); len(create.Generate) == 0 && generate.Exists() {
			create.Generate = common.RawMessage(generate.Raw)
		}
	} else {
		for _, key := range []string{"type", "event_id", "background", "stream", "stream_options"} {
			if err := relaycommon.DeleteJSONMember(doc, key); err != nil {
				return create, err
			}
		}
	}
	for _, key := range []string{"generate", "stream_id"} {
		if err := relaycommon.DeleteJSONMember(doc, key); err != nil {
			return create, err
		}
	}
	payload := doc.Bytes()
	if err := common.Unmarshal(payload, &create.Request); err != nil {
		return create, err
	}
	if helper.ExceedsMaxTokensLimit(create.Request.MaxOutputTokens) {
		return create, errors.New("max_output_tokens is invalid")
	}
	create.Request.Stream = nil
	create.Request.StreamOptions = nil
	create.Body = payload
	return create, nil
}

func buildResponsesWSCreateEvent(jsonData []byte, generate common.RawMessage, streamID string) ([]byte, error) {
	if !ojson.ValidBytes(jsonData) || !ojson.GetBytesNoCopy(jsonData, "@this").IsObject() {
		return nil, errors.New("response.create body must be a JSON object")
	}
	event := ojson.NewDoc(jsonData)
	// The normalized body never carries stream_id; a channel parameter
	// override may inject one, and it must not shadow the envelope's value.
	keys := []string{"type", "stream_id", "event_id", "background", "stream", "stream_options"}
	if len(generate) > 0 {
		keys = append(keys, "generate")
	}
	for _, key := range keys {
		if err := relaycommon.DeleteJSONMember(event, key); err != nil {
			return nil, err
		}
	}
	if err := event.Set("type", responsesWSEventTypeResponseCreate); err != nil {
		return nil, err
	}
	if streamID != "" {
		if err := event.Set("stream_id", streamID); err != nil {
			return nil, err
		}
	}
	if len(generate) > 0 {
		if err := event.SetRawBytes("generate", generate); err != nil {
			return nil, err
		}
	}
	return event.Bytes(), nil
}

func buildResponsesWSErrorPayload(eventID, streamID string, apiErr *types.NewAPIError, upstreamURLs ...string) ([]byte, error) {
	if apiErr == nil {
		return nil, errors.New("api error is nil")
	}
	status := apiErr.StatusCode
	if status == 0 {
		status = http.StatusInternalServerError
	}
	openaiErr := apiErr.ToOpenAIError(upstreamURLs...)
	return common.Marshal(&responsesWSErrorEvent{
		Type:     "error",
		Status:   status,
		EventID:  eventID,
		StreamID: streamID,
		Error:    &openaiErr,
	})
}

// checkResponsesWSModelAccess applies the token model limit with the same name
// matching as the HTTP distributor. Unlike HTTP, it also runs for requests
// pinned to a channel: the check is stricter there on purpose, because a
// persistent connection keeps serving the model after the pin was resolved.
func checkResponsesWSModelAccess(c *gin.Context, modelName string) *types.NewAPIError {
	if site := appmodel.RequestSite(c.Request.Context()); site != nil && site.Kind == appmodel.SiteOrganization {
		candidates, err := service.OrganizationCandidates(c, modelName)
		if err != nil || len(candidates) == 0 {
			return types.NewErrorWithStatusCode(appmodel.ErrSiteMismatch, types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		return nil
	}
	if !common.GetContextKeyBool(c, appconstant.ContextKeyTokenModelLimitEnabled) {
		return nil
	}
	raw, ok := common.GetContextKey(c, appconstant.ContextKeyTokenModelLimit)
	if !ok {
		return types.NewErrorWithStatusCode(errors.New("token has no model access"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	tokenModelLimit, ok := raw.(map[string]bool)
	if !ok {
		tokenModelLimit = map[string]bool{}
	}
	if !middleware.TokenModelLimitAllows(tokenModelLimit, modelName) {
		return types.NewErrorWithStatusCode(fmt.Errorf("token is not allowed to use model %s", modelName), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	return nil
}

// selectResponsesWSChannel narrows the shared HTTP selection to channels that
// speak the Responses WebSocket protocol and renders its outcome as a
// non-retryable NewAPIError.
func selectResponsesWSChannel(c *gin.Context, modelName string, retryParam *service.RetryParam) (*appmodel.Channel, *types.NewAPIError) {
	service.CaptureClientRequest(c, dto.RequestTypeWebSocket)
	constraints := service.GetChannelConstraints(c)
	if !slices.ContainsFunc(constraints.Filters, func(filter appdto.ChannelFilter) bool {
		return filter.Kind == appdto.FilterResponsesWebSocket
	}) {
		constraints.AddFilter(appdto.ChannelFilter{Kind: appdto.FilterResponsesWebSocket})
	}
	channel, _, selectErr := service.SelectChannelForRequest(c, modelName, retryParam)
	if selectErr != nil {
		message := selectErr.Message
		if selectErr.MessageID != "" {
			message = i18n.T(c, selectErr.MessageID, selectErr.Params)
		}
		code := selectErr.Code
		if code == "" {
			code = types.ErrorCodeGetChannelFailed
		}
		return nil, types.NewErrorWithStatusCode(errors.New(message), code, selectErr.StatusCode, types.ErrOptionWithSkipRetry())
	}
	if err := middleware.SetupContextForSelectedChannel(c, channel, modelName); err != nil {
		return channel, err
	}
	return channel, nil
}
