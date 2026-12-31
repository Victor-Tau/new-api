package sharedrelay

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"golang.org/x/net/http/httpguts"
)

// Request contains only the endpoint and protocol inputs. Neither authorization
// headers nor the client's URL/host can select the upstream connection.
type Request struct {
	IngressGroup string      `json:"ingress_group,omitempty"`
	Path         string      `json:"path"`
	Header       http.Header `json:"header"`
	Query        url.Values  `json:"query,omitempty"`
	Group        string      `json:"group,omitempty"`
}

func protocolHeaders(header http.Header) http.Header {
	h := make(http.Header)
	for key, values := range header {
		name := strings.ToLower(key)
		switch name {
		case "content-type", "accept", "anthropic-version", "anthropic-beta", "openai-beta", "user-agent", "x-dashscope-sse", "session_id", "x-goog-api-client", "x-codex-turn-metadata":
		default:
			if !dto.IsCPRForwardHeader(name) {
				continue
			}
		}
		if httpguts.HeaderValuesContainsToken(header.Values("Connection"), key) {
			continue
		}
		for _, v := range values {
			if len(v) <= 8192 && httpguts.ValidHeaderFieldValue(v) {
				h.Add(key, v)
			}
		}
	}
	return h
}

func protocolQuery(values url.Values) url.Values {
	query := url.Values{}
	for _, k := range []string{"alt", "beta", "api-version", "stream"} {
		if v := values.Get(k); v != "" && len(v) <= 100 {
			query.Set(k, v)
		}
	}
	return query
}

func EncodeRequest(c *gin.Context, info *relaycommon.RelayInfo) ([]byte, []byte, error) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, nil, err
	}
	data, err := storage.Bytes()
	if err != nil {
		return nil, nil, err
	}
	ingressGroup, group := requestplugin.AttemptGroups(c, info.UsingGroup)
	req := Request{IngressGroup: ingressGroup, Path: common.NormalizeRelayPath(c.Request.URL.Path), Header: protocolHeaders(c.Request.Header), Query: protocolQuery(c.Request.URL.Query()), Group: group}
	if !protocolPath(req.Path, info.RelayFormat) {
		return nil, nil, errInvalid
	}
	b, err := encodeHeader(req)
	if err != nil || int64(len(data)) > mesh.RelayPayloadLimit() {
		return nil, nil, errInvalid
	}
	return b, data, nil
}

var geminiPath = regexp.MustCompile(`^/v1(beta)?/models/[^/?#:\\]+:(generateContent|streamGenerateContent|embedContent|batchEmbedContents|predictLongRunning|predict)$`)
var enginePath = regexp.MustCompile(`^/v1/engines/([^/?#:\\]+)/embeddings$`)

func protocolPath(path string, format types.RelayFormat) bool {
	switch format {
	case types.RelayFormatOpenAI:
		return path == "/v1/chat/completions" || path == "/v1/completions" || path == "/v1/moderations"
	case types.RelayFormatOpenAIResponses:
		return path == "/v1/responses"
	case types.RelayFormatOpenAIResponsesCompaction:
		return path == "/v1/responses/compact"
	case types.RelayFormatOpenAIAlphaSearch:
		return path == "/v1/alpha/search"
	case types.RelayFormatDeepSeekTools:
		return path == "/v1/tools/search" || path == "/v1/tools/fetch"
	case types.RelayFormatGemini:
		return geminiPath.MatchString(path) || enginePath.MatchString(path)
	case types.RelayFormatClaude:
		return path == "/v1/messages"
	case types.RelayFormatEmbedding:
		return path == "/v1/embeddings"
	case types.RelayFormatRerank:
		return path == "/v1/rerank"
	case types.RelayFormatOpenAIAudio:
		return path == "/v1/audio/speech" || path == "/v1/audio/translations" || path == "/v1/audio/transcriptions"
	case types.RelayFormatOpenAIImage:
		return path == "/v1/images/generations" || path == "/v1/images/edits" || path == "/v1/edits"
	}
	return false
}

type responseWriter struct {
	header http.Header
	status int
	send   func(frame)
}

func (w *responseWriter) CloseNotify() <-chan bool { return nil }
func (w *responseWriter) Header() http.Header      { return w.header }
func (w *responseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *responseWriter) Flush() {}
func (w *responseWriter) Write(data []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	if w.status < 200 || w.status >= 300 {
		return len(data), nil
	}
	n := len(data)
	for len(data) > 0 {
		chunk := min(len(data), 128<<10)
		w.send(frame{Data: data[:chunk], ContentType: w.header.Get("Content-Type"), Status: w.status})
		data = data[chunk:]
	}
	return n, nil
}

func measure(info *relaycommon.RelayInfo, u *dto.Usage, audio bool) *Usage {
	if u == nil {
		return nil
	}
	if canonical, ok := u.BillingUsage.CanonicalUsage(); ok {
		u = canonical
	}
	facts := &Usage{Prompt: u.PromptTokens, Completion: u.CompletionTokens, Total: u.TotalTokens, Input: u.PromptTokensDetails,
		Output: u.CompletionTokenDetails, Audio: audio, Semantic: u.UsageSemantic, Source: u.UsageSource,
		Cache5m: u.ClaudeCacheCreation5mTokens, Cache1h: u.ClaudeCacheCreation1hTokens, Cached: u.PromptCacheHitTokens,
		PerCall: info.RelayFormat == types.RelayFormatOpenAIAlphaSearch || info.RelayFormat == types.RelayFormatDeepSeekTools}
	if info.BillingImageCount != nil {
		facts.Images = *info.BillingImageCount
	}
	if info.ResponsesUsageInfo != nil {
		for name, tool := range info.BuiltInTools {
			if tool != nil && tool.CallCount > 0 {
				if facts.Tools == nil {
					facts.Tools = map[string]int{}
				}
				facts.Tools[name] = tool.CallCount
			}
		}
	}
	if !facts.valid() {
		return nil
	}
	return facts
}

// The same validation, mapping, CPR transport and adapters as the public API
// run with an empty customer context. Only measured usage leaves the worker.
func runNative(ctx context.Context, plan Plan, e Execution, channel *model.Channel, send func(frame)) (status string, usage *Usage, code int) {
	defer func() {
		if recover() != nil {
			status, usage, code = Unknown, nil, http.StatusBadGateway
		}
	}()
	format := types.RelayFormat(plan.Protocol)
	var req Request
	data, err := dispatchRequest(plan.Protocol, e.Body, &req)
	if err != nil || e.Estimate < 0 || e.Estimate > common.MaxQuota || e.Images < 0 || e.Images > dto.MaxImageN {
		return Declined, nil, http.StatusBadRequest
	}
	// Provider transports may still own a replay cursor after cancellation.
	// Give the adapter a single exact-size Go copy and share it between readers.
	data = bytes.Clone(data)
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, req.Path, bytes.NewReader(data))
	if err != nil {
		return Declined, nil, http.StatusBadRequest
	}
	r.Header = protocolHeaders(req.Header)
	r.URL.RawQuery = protocolQuery(req.Query).Encode()
	r.RequestURI = r.URL.RequestURI()
	writer := &responseWriter{header: make(http.Header), send: send}
	c := gin.CreateTestContextOnly(writer, gin.New())
	c.Request = r
	c.Set(common.KeyRequestBody, data)
	defer common.CleanupBodyStorage(c)
	if matches := enginePath.FindStringSubmatch(req.Path); len(matches) == 2 {
		c.AddParam("model", matches[1])
	}
	c.Set(common.RequestIdKey, plan.RequestID)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, req.Group)
	name, err := middleware.ExecutionModel(c)
	if err != nil || name != plan.Model {
		return Declined, nil, http.StatusForbidden
	}
	if p := middleware.SetupExecutionChannel(c, channel, name); p != nil {
		return Declined, nil, http.StatusServiceUnavailable
	}
	request, err := helper.GetAndValidateRequest(c, format)
	if err != nil {
		return Declined, nil, http.StatusBadRequest
	}
	info, err := relaycommon.GenRelayInfo(c, format, request, nil)
	if err != nil || info.IsStream != plan.Stream || ctx.Err() != nil {
		return Declined, nil, http.StatusBadRequest
	}
	requestplugin.ResumeAttempt(c, name, req.IngressGroup)
	// Upstream stages finish before any reply can be exposed. Send their
	// summary ahead of the first data frame so the site's reply checks
	// append to it, including while processing a stream.
	emitAudit := sync.OnceFunc(func() {
		if audit := info.AttemptPluginAudit(); audit != nil {
			send(frame{Audit: audit})
		}
	})
	writer.send = func(f frame) {
		emitAudit()
		send(f)
	}
	defer emitAudit()
	info.SetEstimatePromptTokens(e.Estimate)
	info.AuthorizedImages = e.Images
	info.ReportUsage = func(u *dto.Usage, audio bool) { usage = measure(info, u, audio) }
	defer func() { info.FinishCPR(status == Completed, common.GetRelayTiming(c)) }()
	if problem := relay.ExecuteAttempt(c, info); problem != nil {
		code = problem.StatusCode
		if writer.status == 0 && problem.GetErrorCode() == types.ErrorCodeRequestPluginFailed {
			// A required pre-dispatch hook failed before an upstream write.
			return Declined, nil, code
		}
		if writer.status == 0 && code >= 400 && code < 500 && code != http.StatusRequestTimeout {
			return Declined, nil, code
		}
		return Unknown, nil, http.StatusBadGateway
	}
	if info.WaiveUsage {
		usage = &Usage{Waived: true}
	}
	if usage == nil || writer.status < 200 || writer.status >= 300 || !info.StreamStatus.IsNormalEnd() || info.StreamStatus.HasErrors() {
		return Unknown, nil, http.StatusBadGateway
	}
	if info.StreamStatus != nil {
		outcome := info.StreamStatus.OutcomeSnapshot()
		if outcome.ExpectsTerminal && outcome.Response == relaycommon.ResponseOutcomeUnknown ||
			info.RelayFormat == types.RelayFormatOpenAI && info.ChannelType == constant.ChannelTypeOpenAI && outcome.EndReason == relaycommon.StreamEndReasonEOF {
			return Unknown, nil, http.StatusBadGateway
		}
	}
	return Completed, usage, writer.status
}
