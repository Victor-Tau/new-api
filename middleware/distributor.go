package middleware

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

type ModelRequest struct {
	Model string `json:"model"`
	Group string `json:"group,omitempty"`
}

// RequireHTTPResponsesChannel applies to the external HTTP create route before
// the distributor selects a channel.
func RequireHTTPResponsesChannel() gin.HandlerFunc {
	return func(c *gin.Context) {
		service.GetChannelConstraints(c).AddFilter(taskdto.ChannelFilter{Kind: taskdto.FilterResponsesHTTP})
		c.Next()
	}
}

func SetResponsesWebSocketUpgradeHeaders(c *gin.Context) {
	if c.Request.ProtoMajor == 1 && !c.Writer.Written() {
		c.Header("Upgrade", "websocket")
		c.Header("Connection", "Upgrade")
	}
}

func abortResponsesWebSocketRequired(c *gin.Context, modelName string, channel *model.Channel) {
	common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
	channelID := 0
	if channel != nil {
		channelID = channel.Id
	}
	err := service.ResponsesWebSocketRequiredError()
	service.RecordRelayFailure(c, channelID, err, nil)
	SetResponsesWebSocketUpgradeHeaders(c)
	c.AbortWithStatusJSON(err.StatusCode, gin.H{"error": err.ToOpenAIError()})
	logger.LogError(c.Request.Context(), common.LogText("user %d | %s", c.GetInt("id"), err.Error()))
}

func Distribute() func(c *gin.Context) {
	return func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/pg/") && !checkRiskSession(c) {
			return
		}
		var channel *model.Channel
		if common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime).IsZero() {
			common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
		}
		defer func() {
			if c.Writer.Status() >= 400 {
				service.RecordRequestPolicyTermination(c, types.NewErrorWithStatusCode(errors.New("request rejected"), types.ErrorCodeInvalidRequest, c.Writer.Status(), types.ErrOptionWithSkipRetry()))
			}
		}()
		requestPath := common.NormalizeRelayPath(c.Request.URL.Path)
		constraints := service.GetChannelConstraints(c)
		constraints.AddFilter(taskdto.ChannelFilter{
			Kind:        taskdto.FilterRequestPath,
			RequestPath: requestPath,
		})
		modelRequest, shouldSelectChannel, err := getModelRequest(c)
		if err != nil {
			abortRelayWithOpenAiMessage(c, invalidRequestStatus(err), i18n.T(c, i18n.MsgDistributorInvalidRequest, map[string]any{"Error": err.Error()}))
			return
		}
		common.SetContextKey(c, constant.ContextKeyOriginalModel, modelRequest.Model)
		_, pinned, _ := constraints.ResolvedPin()
		site := model.RequestSite(c.Request.Context())
		enterprise := site != nil && site.Kind == model.SiteOrganization
		retailMJ := domain.Current() == domain.Retail && (strings.HasPrefix(c.FullPath(), "/mj/") || strings.HasPrefix(c.FullPath(), "/:mode/mj/"))
		if enterprise {
			if !shouldSelectChannel || modelRequest.Model == "" {
				abortRelayWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorTokenNoModelAccess))
				return
			}
			if c.Request.URL.Path == "/pg/chat/completions" {
				if _, ok := GetSessionAuthIdentity(c); !ok || modelRequest.Group == "" {
					abortRelayWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorGroupAccessDenied))
					return
				}
				c.Set("organization_playground_group", modelRequest.Group)
				common.SetContextKey(c, constant.ContextKeyUsingGroup, modelRequest.Group)
			}
		} else if !pinned || retailMJ {
			// Select a channel for the user
			// check token model mapping
			modelLimitEnable := common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled)
			// Retail MJ reads check the model of each stored task against the calling token.
			if modelLimitEnable && (shouldSelectChannel || !retailMJ) {
				s, ok := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
				if !ok {
					// token model limit is empty, all models are not allowed
					abortRelayWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorTokenNoModelAccess))
					return
				}
				var tokenModelLimit map[string]bool
				tokenModelLimit, ok = s.(map[string]bool)
				if !ok {
					tokenModelLimit = map[string]bool{}
				}
				if !TokenModelLimitAllows(tokenModelLimit, modelRequest.Model) {
					abortRelayWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorTokenModelForbidden, map[string]any{"Model": modelRequest.Model}))
					return
				}
			}

			if shouldSelectChannel {
				if modelRequest.Model == "" {
					abortRelayWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorModelNameRequired))
					return
				}
				// check path is /pg/chat/completions
				if strings.HasPrefix(c.Request.URL.Path, "/pg/chat/completions") {
					usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
					playgroundRequest := &dto.PlayGroundRequest{}
					err = common.UnmarshalBodyReusable(c, playgroundRequest)
					if err != nil {
						abortRelayWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorInvalidPlayground, map[string]any{"Error": err.Error()}))
						return
					}
					if playgroundRequest.Group != "" {
						if !service.RequestRetailAccess(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup)).Allows(playgroundRequest.Group) && (domain.Current() == domain.Retail || playgroundRequest.Group != usingGroup) {
							abortRelayWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorGroupAccessDenied))
							return
						}
						common.SetContextKey(c, constant.ContextKeyUsingGroup, playgroundRequest.Group)
					}
				}
			}
		}
		if pinned || shouldSelectChannel {
			selectionStart := time.Now()
			usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
			var selectErr *service.ChannelSelectError
			channel, _, selectErr = service.SelectChannelForRequest(c, modelRequest.Model, &service.RetryParam{
				Ctx:         c,
				ModelName:   modelRequest.Model,
				TokenGroup:  usingGroup,
				RequestPath: requestPath,
				Retry:       common.GetPointer(0),
			})
			timing := common.GetRelayTiming(c)
			timing.RecordSelection(selectionStart)
			if selectErr != nil {
				timing.Reject("channel_selection")
				if selectErr.Code == types.ErrorCodeResponsesWebSocketRequired {
					abortResponsesWebSocketRequired(c, modelRequest.Model, selectErr.Channel)
					return
				}
				message := selectErr.Message
				if selectErr.NoAvailableChannel {
					message = noAvailableChannelMessage(c, usingGroup, modelRequest.Model, selectErr.MessageID)
				} else if selectErr.MessageID != "" {
					message = i18n.T(c, selectErr.MessageID, selectErr.Params)
				}
				abortRelayWithOpenAiMessage(c, selectErr.StatusCode, message, selectErr.Code)
				return
			}
		}
		common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
		if setupErr := SetupContextForSelectedChannel(c, channel, modelRequest.Model); setupErr != nil {
			if enterprise || domain.Current() == domain.Retail && setupErr.StatusCode == http.StatusForbidden {
				abortRelayWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorTokenNoModelAccess))
				return
			}
			if channel != nil {
				service.RecordRelayErrorLog(c, channel.Id, setupErr, nil)
			}
		}
		c.Next()
		if channel != nil && c.Writer != nil && c.Writer.Status() < http.StatusBadRequest {
			service.RecordChannelAffinity(c, channel.Id)
		}
	}
}

func noAvailableChannelMessage(c *gin.Context, group, modelName, messageID string) string {
	return i18n.T(c, messageID, map[string]any{"Group": group, "Model": modelName})
}

// Classify the inbound protocol, independent of Accept, upstream conversion and
// later changes to stream. An ambiguous flag cannot
// qualify for a channel with a request type restriction.
func channelRequestType(req *http.Request, stream, audioSSE, ambiguous bool) string {
	path := common.NormalizeRelayPath(req.URL.Path)
	switch relayconstant.Path2RelayMode(path) {
	case relayconstant.RelayModeRealtime:
		return dto.RequestTypeWebSocket
	case relayconstant.RelayModeGemini:
		stream = !strings.Contains(path, ":embedContent") && !strings.Contains(path, ":batchEmbedContents") &&
			(&dto.GeminiChatRequest{}).IsStream(req)
		ambiguous = false
	case relayconstant.RelayModeAudioSpeech, relayconstant.RelayModeAudioTranscription, relayconstant.RelayModeAudioTranslation:
		stream = audioSSE
	case relayconstant.RelayModeChatCompletions, relayconstant.RelayModeCompletions, relayconstant.RelayModeModerations,
		relayconstant.RelayModeResponses, relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits, relayconstant.RelayModeEdits:
		// These endpoints accept a top-level stream boolean.
	default:
		if path != "/v1/messages" {
			return dto.RequestTypeSync
		}
	}
	if ambiguous {
		return ""
	}
	if stream {
		return dto.RequestTypeSSE
	}
	return dto.RequestTypeSync
}

// getModelFromRequest reads the model and request type from JSON or form data.
func getModelFromRequest(c *gin.Context) (*ModelRequest, error) {
	if strings.HasPrefix(c.Request.Header.Get("Content-Type"), "application/json") {
		return getModelFromJSONBody(c)
	}

	var form struct {
		ModelRequest
		Stream       any `json:"stream"`
		StreamFormat any `json:"stream_format"`
	}
	err := common.UnmarshalBodyReusable(c, &form)
	if err != nil {
		return nil, err
	}
	stream, ok := form.Stream.(bool)
	if value, isString := form.Stream.(string); isString {
		value = strings.TrimSpace(value)
		stream, err = strconv.ParseBool(value)
		ok = err == nil || value == ""
	}
	ambiguous := form.Stream != nil && !ok
	service.CaptureClientRequest(c, channelRequestType(c.Request, stream, form.StreamFormat == "sse", ambiguous))
	return &form.ModelRequest, nil
}

func getModelFromJSONBody(c *gin.Context) (*ModelRequest, error) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, err
	}
	var keys jsonModelKeyCounter
	if storage.IsDisk() {
		reader, err := storage.NewReader()
		if err != nil {
			return nil, err
		}
		defer reader.Close()
		valid, err := ojson.ValidReader(io.TeeReader(reader, &keys))
		if err != nil {
			return nil, err
		}
		if !valid {
			return nil, errors.New("invalid JSON request body")
		}
	} else {
		requestBody, err := storage.Bytes()
		if err != nil {
			return nil, err
		}
		if !ojson.ValidBytes(requestBody) {
			return nil, errors.New("invalid JSON request body")
		}
		_, _ = keys.Write(requestBody)
	}
	if keys.count > 1 {
		return nil, errors.New("model must be provided once")
	}
	values, err := common.ReadBodyJSONFields(storage, "model", "group", "stream", "stream_format")
	if err != nil {
		return nil, err
	}
	model, err := getJSONStringValue(values[0], "model")
	if err != nil {
		return nil, err
	}
	group, err := getJSONStringValue(values[1], "group")
	if err != nil {
		return nil, err
	}

	if _, seekErr := storage.Seek(0, io.SeekStart); seekErr != nil {
		return nil, seekErr
	}
	c.Request.Body = io.NopCloser(storage)

	stream := values[2].Type == ojson.True
	audioSSE := values[3].Type == ojson.String && values[3].String() == "sse"
	service.CaptureClientRequest(c, channelRequestType(c.Request, stream, audioSSE, keys.ambiguous))
	return &ModelRequest{
		Model: model,
		Group: group,
	}, nil
}

// Count top-level routing keys during validation, including escaped spellings.
// A field lookup and a full decode can disagree on repeated or case-folded keys.
type jsonModelKeyCounter struct {
	depth                             int
	rootObject                        bool
	inString                          bool
	escaped                           bool
	expectingKey                      bool
	isKey                             bool
	key                               [2 + 6*len("stream_format")]byte
	keyLen                            int
	count                             int
	seenStream, seenFormat, ambiguous bool
}

func (c *jsonModelKeyCounter) Write(data []byte) (int, error) {
	for _, current := range data {
		if c.inString {
			if c.isKey {
				if c.keyLen < len(c.key) {
					c.key[c.keyLen] = current
				}
				c.keyLen++
			}
			if c.escaped {
				c.escaped = false
				continue
			}
			if current == '\\' {
				c.escaped = true
				continue
			}
			if current != '"' {
				continue
			}
			c.inString = false
			if c.isKey {
				var key string
				if c.keyLen <= len(c.key) && common.Unmarshal(c.key[:c.keyLen], &key) == nil {
					switch {
					case key == "model":
						c.count++
					case strings.EqualFold(key, "stream"):
						c.ambiguous = c.ambiguous || c.seenStream || key != "stream"
						c.seenStream = true
					case strings.EqualFold(key, "stream_format"):
						c.ambiguous = c.ambiguous || c.seenFormat || key != "stream_format"
						c.seenFormat = true
					}
				}
				c.expectingKey = false
				c.isKey = false
			}
			continue
		}
		switch current {
		case '"':
			c.inString = true
			c.isKey = c.rootObject && c.depth == 1 && c.expectingKey
			if c.isKey {
				c.key[0], c.keyLen = '"', 1
			}
		case '{':
			c.depth++
			if c.depth == 1 {
				c.rootObject, c.expectingKey = true, true
			}
		case '[':
			c.depth++
		case '}', ']':
			c.depth--
		case ',':
			if c.depth == 1 {
				c.expectingKey = true
			}
		}
	}
	return len(data), nil
}

func getJSONStringValue(result ojson.Result, field string) (string, error) {
	if !result.Exists() || result.Type == ojson.Null {
		return "", nil
	}
	if result.Type != ojson.String {
		return "", fmt.Errorf("field %s must be a string", field)
	}
	return result.String(), nil
}

func getModelRequest(c *gin.Context) (*ModelRequest, bool, error) {
	var modelRequest ModelRequest
	shouldSelectChannel := true
	var err error
	if strings.Contains(c.Request.URL.Path, "/mj/") {
		relayMode := relayconstant.Path2RelayModeMidjourney(c.Request.URL.Path)
		if relayMode == relayconstant.RelayModeMidjourneyTaskFetch ||
			relayMode == relayconstant.RelayModeMidjourneyTaskFetchByCondition ||
			relayMode == relayconstant.RelayModeMidjourneyNotify ||
			relayMode == relayconstant.RelayModeMidjourneyTaskImageSeed {
			shouldSelectChannel = false
		} else {
			midjourneyRequest := taskdto.MidjourneyRequest{}
			err = common.UnmarshalBodyReusable(c, &midjourneyRequest)
			if err != nil {
				return nil, false, err
			}
			midjourneyModel, mjErr, success := service.GetMjRequestModel(relayMode, &midjourneyRequest)
			if mjErr != nil {
				return nil, false, fmt.Errorf("%s", mjErr.Description)
			}
			if midjourneyModel == "" {
				if !success {
					return nil, false, fmt.Errorf("%s", i18n.T(c, i18n.MsgDistributorInvalidParseModel))
				} else {
					// task fetch, task fetch by condition, notify
					shouldSelectChannel = false
				}
			}
			modelRequest.Model = midjourneyModel
			if domain.Current() == domain.Retail {
				id := midjourneyRequest.TaskId
				if relayMode == relayconstant.RelayModeMidjourneySimpleChange {
					params := service.ConvertSimpleChangeParams(midjourneyRequest.Content)
					if params == nil {
						return nil, false, model.ErrSiteMismatch
					}
					id = params.TaskId
				}
				if id != "" {
					task := service.OwnedMJTask(c.Request.Context(), c.GetInt("id"), c.GetInt("token_id"), id)
					if task == nil || task.Posting != model.MJAccepted {
						return nil, false, model.ErrSiteMismatch
					}
					service.GetChannelConstraints(c).AddPin(taskdto.ChannelPin{ChannelId: task.ChannelId, Source: taskdto.PinSourceOriginTask, Rank: taskdto.PinRankOriginTask, RetryMode: taskdto.PinRetrySingleAttempt})
				}
			}
		}
		c.Set("relay_mode", relayMode)
	} else if strings.HasPrefix(c.Request.URL.Path, "/v1beta/models/") || strings.HasPrefix(c.Request.URL.Path, "/v1/models/") {
		// Gemini API 路径处理: /v1beta/models/gemini-2.0-flash:generateContent
		relayMode := relayconstant.RelayModeGemini
		modelName := extractModelNameFromGeminiPath(c.Request.URL.Path)
		if modelName != "" {
			modelRequest.Model = modelName
		}
		c.Set("relay_mode", relayMode)
	} else if !strings.HasPrefix(c.Request.URL.Path, "/v1/audio/transcriptions") && !strings.Contains(c.Request.Header.Get("Content-Type"), "multipart/form-data") {
		req, err := getModelFromRequest(c)
		if err != nil {
			return nil, false, err
		}
		modelRequest.Model = req.Model
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/realtime") {
		//wss://api.openai.com/v1/realtime?model=gpt-4o-realtime-preview-2024-10-01
		modelRequest.Model = c.Query("model")
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/moderations") {
		if modelRequest.Model == "" {
			modelRequest.Model = "text-moderation-stable"
		}
	}
	if strings.HasSuffix(c.Request.URL.Path, "embeddings") {
		if modelRequest.Model == "" {
			modelRequest.Model = c.Param("model")
		}
	}
	// The routing name is also the billing name, so a model named in the body
	// must not replace it: DeepSeek ignores that field.
	if strings.HasPrefix(c.Request.URL.Path, "/v1/tools/search") {
		modelRequest.Model = constant.DeepSeekSearchModel
	} else if strings.HasPrefix(c.Request.URL.Path, "/v1/tools/fetch") {
		modelRequest.Model = constant.DeepSeekFetchModel
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/images/generations") {
		modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "dall-e")
	} else if strings.HasPrefix(c.Request.URL.Path, "/v1/images/edits") {
		//modelRequest.Model = common.GetStringIfEmpty(c.PostForm("model"), "gpt-image-1")
		contentType := c.ContentType()
		if slices.Contains([]string{gin.MIMEPOSTForm, gin.MIMEMultipartPOSTForm}, contentType) {
			req, err := getModelFromRequest(c)
			if err == nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
		}
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/audio") {
		relayMode := relayconstant.RelayModeAudioSpeech
		if strings.HasPrefix(c.Request.URL.Path, "/v1/audio/speech") {

			modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "tts-1")
		} else if strings.HasPrefix(c.Request.URL.Path, "/v1/audio/translations") {
			// 先尝试从请求读取
			if req, err := getModelFromRequest(c); err == nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
			modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "whisper-1")
			relayMode = relayconstant.RelayModeAudioTranslation
		} else if strings.HasPrefix(c.Request.URL.Path, "/v1/audio/transcriptions") {
			// 先尝试从请求读取
			if req, err := getModelFromRequest(c); err == nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
			modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "whisper-1")
			relayMode = relayconstant.RelayModeAudioTranscription
		}
		c.Set("relay_mode", relayMode)
	}
	if strings.HasPrefix(c.Request.URL.Path, "/pg/chat/completions") {
		// playground chat completions
		req, err := getModelFromRequest(c)
		if err != nil {
			return nil, false, err
		}
		modelRequest.Model = req.Model
		modelRequest.Group = req.Group
		common.SetContextKey(c, constant.ContextKeyTokenGroup, modelRequest.Group)
	}

	// Gemini, realtime and Midjourney routes can resolve a model without
	// reading a JSON/form body. An earlier classification always wins.
	if _, captured := common.GetContextKey(c, constant.ContextKeyClientRequestFilter); !captured {
		service.CaptureClientRequest(c, channelRequestType(c.Request, false, false, false))
	}
	return &modelRequest, shouldSelectChannel, nil
}

// TokenModelLimitAllows reports whether a token model-limit map authorizes
// model. Exact name, wildcard-normalized name, and routing-normalized name
// (modifiers and legacy aliases stripped) are all accepted. The Responses
// WebSocket relay shares this rule so both transports admit the same names.
func TokenModelLimitAllows(limit map[string]bool, model string) bool {
	if limit[model] {
		return true
	}
	if formatted := ratio_setting.FormatMatchingModelName(model); limit[formatted] {
		return true
	}
	return limit[ratio_setting.RoutingMatchModelName(model)]
}

// ExecutionModel reads the same model fields used at site admission.
func ExecutionModel(c *gin.Context) (string, error) {
	request, selectChannel, err := getModelRequest(c)
	if err != nil || !selectChannel || request == nil {
		return "", errors.New("invalid execution model")
	}
	return request.Model, nil
}

func SetupContextForSelectedChannel(c *gin.Context, channel *model.Channel, modelName string) *types.NewAPIError {
	if channel != nil && !service.RetailChannelAllowed(c, common.GetContextKeyString(c, constant.ContextKeyUsingGroup), modelName, channel.Id) {
		return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgDistributorTokenNoModelAccess)), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	return setupSelectedChannel(c, channel, modelName, domain.Current() == "")
}

// SetupExecutionChannel receives the complete channel resolved only by the
// private execution endpoint. An origin never sends a destination or key.
func SetupExecutionChannel(c *gin.Context, channel *model.Channel, modelName string) *types.NewAPIError {
	return setupSelectedChannel(c, channel, modelName, true)
}

func setupSelectedChannel(c *gin.Context, channel *model.Channel, modelName string, execute bool) *types.NewAPIError {
	if err := service.RevalidateOrganizationChannel(c, channel, modelName); err != nil {
		return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgDistributorTokenNoModelAccess)), types.ErrorCodeAccessDenied,
			http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	c.Set("original_model", modelName) // for retry
	if channel.HasRetiredBindings() {
		return types.NewError(errors.New("channel unavailable"), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
	common.SetContextKey(c, constant.ContextKeyChannelName, channel.Name)
	common.SetContextKey(c, constant.ContextKeyChannelType, channel.Type)
	common.SetContextKey(c, constant.ContextKeyChannelCreateTime, channel.CreatedTime)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, channel.GetSetting())
	otherSettings := channel.GetOtherSettings()
	common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, otherSettings)
	paramOverride := channel.GetParamOverride()
	headerOverride := channel.GetHeaderOverride()
	if mergedParam, applied := service.ApplyChannelAffinityOverrideTemplate(c, paramOverride); applied {
		paramOverride = mergedParam
	}
	common.SetContextKey(c, constant.ContextKeyChannelParamOverride, paramOverride)
	common.SetContextKey(c, constant.ContextKeyChannelHeaderOverride, headerOverride)
	if nil != channel.OpenAIOrganization && *channel.OpenAIOrganization != "" {
		common.SetContextKey(c, constant.ContextKeyChannelOrganization, *channel.OpenAIOrganization)
	}
	common.SetContextKey(c, constant.ContextKeyChannelAutoBan, channel.GetAutoBan())
	common.SetContextKey(c, constant.ContextKeyChannelModelMapping, channel.GetModelMapping())
	common.SetContextKey(c, constant.ContextKeyChannelStatusCodeMapping, channel.GetStatusCodeMapping())

	// A site receives a pricing projection only. Never resolve a provider
	// credential or destination from customer-domain storage.
	if !execute {
		return nil
	}
	key, index, newAPIError := channel.GetNextEnabledKey()
	if newAPIError != nil {
		return newAPIError
	}
	if channel.ChannelInfo.IsMultiKey {
		common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, true)
		common.SetContextKey(c, constant.ContextKeyChannelMultiKeyIndex, index)
	} else {
		// 必须设置为 false，否则在重试到单个 key 的时候会导致日志显示错误
		common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, false)
	}
	// c.Request.Header.Set("Authorization", fmt.Sprintf("Bearer %s", key))
	common.SetContextKey(c, constant.ContextKeyChannelKey, key)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, channel.GetBaseURL())

	common.SetContextKey(c, constant.ContextKeySystemPromptOverride, false)

	// TODO: api_version统一
	switch channel.Type {
	case constant.ChannelTypeAzure:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeVertexAi:
		c.Set("region", channel.Other)
	case constant.ChannelTypeXunfei:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeGemini:
		c.Set("api_version", channel.Other)
	case constant.ChannelCloudflare:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeMokaAI:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeCoze:
		c.Set("bot_id", channel.Other)
	}
	return nil
}

// extractModelNameFromGeminiPath 从 Gemini API URL 路径中提取模型名
// 输入格式: /v1beta/models/gemini-2.0-flash:generateContent
// 输出: gemini-2.0-flash
func extractModelNameFromGeminiPath(path string) string {
	// 查找 "/models/" 的位置
	modelsPrefix := "/models/"
	modelsIndex := strings.Index(path, modelsPrefix)
	if modelsIndex == -1 {
		return ""
	}

	// 从 "/models/" 之后开始提取
	startIndex := modelsIndex + len(modelsPrefix)
	if startIndex >= len(path) {
		return ""
	}

	// 查找 ":" 的位置，模型名在 ":" 之前
	colonIndex := strings.Index(path[startIndex:], ":")
	if colonIndex == -1 {
		// 如果没有找到 ":"，返回从 "/models/" 到路径结尾的部分
		return path[startIndex:]
	}

	// 返回模型名部分
	return path[startIndex : startIndex+colonIndex]
}
