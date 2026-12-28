package openai

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel/openrouter"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/tokenkit"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
)

type chatFrame struct {
	data     string
	response dto.ChatCompletionsStreamResponse
	err      error
}

func parseChatFrame(data string) chatFrame {
	frame := chatFrame{data: data}
	frame.err = common.UnmarshalJsonStr(data, &frame.response)
	return frame
}

// Only a possible final usage-only frame needs lookahead. A valid usage
// snapshot in the middle of a stream must still be forwarded in order.
func (frame *chatFrame) visibleIfLast(includeUsage bool) bool {
	if includeUsage || frame.err != nil || !service.ValidUsage(frame.response.Usage) {
		return true
	}
	for _, choice := range frame.response.Choices {
		if choice.Delta.GetContentString() != "" || choice.Delta.GetReasoningContent() != "" {
			return true
		}
	}
	return false
}

func (frame *chatFrame) send(c *gin.Context, info *relaycommon.RelayInfo, forceFormat, thinkToContent bool) error {
	if !forceFormat && !thinkToContent {
		if err := helper.StringData(c, frame.data); err != nil {
			return err
		}
		if frame.err == nil {
			helper.RecordChatOutput(c, &frame.response)
		}
		return nil
	}
	if frame.err != nil {
		return frame.err
	}
	// Token counting and tool observation have finished before any conversion
	// mutates choices. The raw data and usage remain available for settlement.
	lastStreamResponse := frame.response
	if !thinkToContent {
		return helper.ObjectData(c, lastStreamResponse)
	}

	hasThinkingContent := false
	hasContent := false
	var thinkingContent strings.Builder
	for _, choice := range lastStreamResponse.Choices {
		if len(choice.Delta.GetReasoningContent()) > 0 {
			hasThinkingContent = true
			thinkingContent.WriteString(choice.Delta.GetReasoningContent())
		}
		if len(choice.Delta.GetContentString()) > 0 {
			hasContent = true
		}
	}

	// Handle think to content conversion
	if info.ThinkingContentInfo.IsFirstThinkingContent {
		if hasThinkingContent {
			response := lastStreamResponse.Copy()
			for i := range response.Choices {
				// send `think` tag with thinking content
				response.Choices[i].Delta.SetContentString("<think>\n" + thinkingContent.String())
				response.Choices[i].Delta.ReasoningContent = nil
				response.Choices[i].Delta.Reasoning = nil
			}
			info.ThinkingContentInfo.IsFirstThinkingContent = false
			info.ThinkingContentInfo.HasSentThinkingContent = true
			return helper.ObjectData(c, response)
		}
	}

	if lastStreamResponse.Choices == nil || len(lastStreamResponse.Choices) == 0 {
		return helper.ObjectData(c, lastStreamResponse)
	}

	// Process each choice
	for i, choice := range lastStreamResponse.Choices {
		// Handle transition from thinking to content
		// only send `</think>` tag when previous thinking content has been sent
		if hasContent && !info.ThinkingContentInfo.SendLastThinkingContent && info.ThinkingContentInfo.HasSentThinkingContent {
			response := lastStreamResponse.Copy()
			for j := range response.Choices {
				response.Choices[j].Delta.SetContentString("\n</think>\n")
				response.Choices[j].Delta.ReasoningContent = nil
				response.Choices[j].Delta.Reasoning = nil
			}
			info.ThinkingContentInfo.SendLastThinkingContent = true
			helper.ObjectData(c, response)
		}

		// Convert reasoning content to regular content if any
		if len(choice.Delta.GetReasoningContent()) > 0 {
			lastStreamResponse.Choices[i].Delta.SetContentString(choice.Delta.GetReasoningContent())
			lastStreamResponse.Choices[i].Delta.ReasoningContent = nil
			lastStreamResponse.Choices[i].Delta.Reasoning = nil
		} else if !hasThinkingContent && !hasContent {
			// flush thinking content
			lastStreamResponse.Choices[i].Delta.ReasoningContent = nil
			lastStreamResponse.Choices[i].Delta.Reasoning = nil
		}
	}

	return helper.ObjectData(c, lastStreamResponse)
}

func OaiStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, common.LogText("invalid response or response body"))
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)

	model := info.UpstreamModelName
	var responseId string
	var createAt int64
	var systemFingerprint string
	var containStreamUsage bool
	var responseTextBuilder strings.Builder
	var toolCount int
	var usage = &dto.Usage{}
	var last chatFrame
	var secondLastStreamData string
	var pending bool
	cpr := common.GetContextKeyBool(c, constant.ContextKeyCPRAttempt)
	directChat := info.RelayFormat == types.RelayFormatOpenAI && info.RelayMode == relayconstant.RelayModeChatCompletions
	force, think := info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent
	seenStreamToolCalls := make(map[string]struct{})
	var streamFunctionCallNames []string

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		// A decoded chunk without usage cannot supply the fallback. Keep
		// malformed chunks for the narrower usage-only decoder below.
		secondLastStreamData = ""
		if last.err != nil || last.response.Usage != nil {
			secondLastStreamData = last.data
		}
		if pending {
			if err := last.forward(c, info, force, think); err != nil {
				common.SysLog(common.LogText("error handling stream format: %s", err.Error()))
				sr.Error(err)
			}
		}
		last = parseChatFrame(data)
		if cpr && directChat && len(last.response.Choices) == 0 {
			// After headers, a rejection is an error envelope rather than a
			// Chat chunk. Re-marshalling as choices drops codes and Retry-After.
			if failure := ojson.Get(data, "error"); failure.Type != ojson.Null {
				info.StreamStatus.MarkFailed(common.DiagnosticToken(failure.Get("code").String()), common.DiagnosticToken(failure.Get("type").String()), 0)
				pending = false
				if err := last.forward(c, info, false, false); err != nil {
					sr.Stop(err)
				}
				return
			}
		}
		observeStreamChoices(info, &last, seenStreamToolCalls, &streamFunctionCallNames)
		if err := processTokenData(info, &last, &responseTextBuilder, &toolCount); err != nil {
			logger.LogError(c, common.LogText("error processing stream token data: %s", err.Error()))
			sr.Error(err)
		}
		// Converters need the final usage before finalizing their state.
		pending = !directChat || !last.visibleIfLast(info.ShouldIncludeUsage)
		if !pending {
			if err := last.forward(c, info, force, think); err != nil {
				common.SysLog(common.LogText("error handling stream format: %s", err.Error()))
				sr.Error(err)
			}
		}
	}, helper.WithFirstResponsePredicate(hasOpenAIStreamOutput), helper.WithInlineStreamHandler(directChat))

	info.StreamStatus.RequireTerminal()

	if last.err == nil && last.data != "" {
		responseId, createAt, model = last.response.Id, last.response.Created, last.response.Model
		systemFingerprint = last.response.GetSystemFingerprint()
		if service.ValidUsage(last.response.Usage) {
			containStreamUsage = true
			usage = dto.MergeUsageNonZero(usage, last.response.Usage)
		}
	}

	// 部分兼容网关把完整的累计usage附在倒数第二个事件上，随后发送一个空的最后事件。
	// 仅当最后一个事件没有有效usage时，回退到倒数第二个事件的完整快照。
	usageFrame := last.data
	if !containStreamUsage && secondLastStreamData != "" {
		var streamResp struct {
			Usage *dto.Usage `json:"usage"`
		}
		err := common.UnmarshalJsonStr(secondLastStreamData, &streamResp)
		if err == nil && streamResp.Usage != nil &&
			streamResp.Usage.PromptTokens > 0 &&
			(streamResp.Usage.CompletionTokens > 0 || streamResp.Usage.TotalTokens > 0) {
			usage = dto.MergeUsageNonZero(usage, streamResp.Usage)
			containStreamUsage = true
			usageFrame = secondLastStreamData

			if common.DebugEnabled {
				logger.LogDebug(c, "usage extracted from second last SSE: PromptTokens=%d, CompletionTokens=%d, TotalTokens=%d, InputTokens=%d, OutputTokens=%d",
					usage.PromptTokens, usage.CompletionTokens, usage.TotalTokens,
					usage.InputTokens, usage.OutputTokens)
			}
		}
	}

	if pending && info.RelayFormat == types.RelayFormatOpenAI && last.visibleIfLast(info.ShouldIncludeUsage) {
		_ = last.send(c, info, force, think)
	}

	if !containStreamUsage {
		usage = service.ResponseText2Usage(c, responseTextBuilder.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		usage.CompletionTokens += toolCount * 7
	}

	applyUsagePostProcessing(info, usage, common.StringToByteSlice(usageFrame))

	for _, name := range streamFunctionCallNames {
		info.CountBillableToolCall(dto.BuildInCallFunctionCall, name)
	}

	HandleFinalResponse(c, info, last.data, responseId, createAt, model, systemFingerprint, usage, containStreamUsage)

	return usage, nil
}

func observeChatStreamFinish(info *relaycommon.RelayInfo, reason *string) {
	if reason == nil || *reason == "" {
		return
	}
	if *reason == constant.FinishReasonContentFilter {
		info.PerformanceBusinessRejection = true
	}
	info.StreamStatus.MarkCompleted()
}

// observeStreamChoices collects billable function call names and records the
// finish reason facts used by health sampling from one parsed chunk.
func observeStreamChoices(info *relaycommon.RelayInfo, frame *chatFrame, seen map[string]struct{}, names *[]string) {
	if frame.err != nil {
		return
	}
	for _, choice := range frame.response.Choices {
		observeChatStreamFinish(info, choice.FinishReason)
		for i, tc := range choice.Delta.ToolCalls {
			name := strings.TrimSpace(tc.Function.Name)
			if name == "" {
				continue
			}
			toolIdx := i
			if tc.Index != nil {
				toolIdx = *tc.Index
			}
			fallbackKey := fmt.Sprintf("index\x00%d\x00%d\x00%s", choice.Index, toolIdx, name)
			activeKey := fmt.Sprintf("active\x00%d\x00%d\x00%s", choice.Index, toolIdx, name)
			callID := strings.TrimSpace(tc.ID)
			if callID != "" {
				idKey := fmt.Sprintf("id\x00%d\x00%s", choice.Index, callID)
				if _, ok := seen[idKey]; ok {
					continue
				}
				seen[idKey] = struct{}{}
				seen[activeKey] = struct{}{}
				if _, delayedID := seen[fallbackKey]; delayedID {
					delete(seen, fallbackKey)
					continue
				}
			} else {
				if _, ok := seen[fallbackKey]; ok {
					continue
				}
				if _, ok := seen[activeKey]; ok {
					continue
				}
				seen[fallbackKey] = struct{}{}
				seen[activeKey] = struct{}{}
			}
			*names = append(*names, name)
		}
	}
}

// Inspect the upstream choices before conversion can supply default reasons.
func completedChatJSON(response *dto.OpenAITextResponse) bool {
	if response.Error != nil || len(response.Choices) == 0 {
		return false
	}
	for _, choice := range response.Choices {
		if choice.FinishReason == "" || choice.FinishReason == constant.FinishReasonContentFilter {
			return false
		}
	}
	return true
}

func completedEmbeddingJSON(body []byte) bool {
	data := ojson.GetBytesNoCopy(body, "data")
	if !data.IsArray() {
		return false
	}
	found := false
	for item := range data.Values() {
		vector := item.Get("embedding")
		if !(vector.IsArray() && vector.Get("0").Type == ojson.Number || vector.Type == ojson.String && vector.Str != "") {
			return false
		}
		found = true
	}
	return found
}

func OpenaiHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	var simpleResponse dto.OpenAITextResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	if info.DebugBodyEnabled() {
		logger.LogDebug(c, "upstream response body: %s", responseBody)
	}
	// Unmarshal to simpleResponse
	if info.ChannelType == constant.ChannelTypeOpenRouter && info.ChannelOtherSettings.IsOpenRouterEnterprise() {
		// 尝试解析为 openrouter enterprise
		var enterpriseResponse openrouter.OpenRouterEnterpriseResponse
		err = common.Unmarshal(responseBody, &enterpriseResponse)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		if enterpriseResponse.Success {
			responseBody = enterpriseResponse.Data
		} else {
			logger.LogError(c, common.LogText("openrouter enterprise response success=false, data: %s", enterpriseResponse.Data))
			return nil, types.NewOpenAIError(fmt.Errorf("openrouter response success=false"), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
	}

	err = common.Unmarshal(responseBody, &simpleResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if simpleResponse.Error != nil {
		service.ObserveRiskError(c, resp.StatusCode, responseBody)
	}
	if oaiError := simpleResponse.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}

	if info != nil && info.CPRFinish != nil {
		if info.RelayMode == relayconstant.RelayModeEmbeddings {
			info.CPRJSONCompleted = simpleResponse.Error == nil && completedEmbeddingJSON(responseBody)
		} else {
			info.CPRJSONCompleted = completedChatJSON(&simpleResponse)
		}
	}
	info.ObserveResponseModel(simpleResponse.Model)
	for _, choice := range simpleResponse.Choices {
		if choice.FinishReason == constant.FinishReasonContentFilter {
			info.PerformanceBusinessRejection = true
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "openai_finish_reason=content_filter")
			break
		}
	}

	for _, choice := range simpleResponse.Choices {
		for _, tc := range choice.Message.ParseToolCalls() {
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, tc.Function.Name)
		}
	}
	info.ApplyVendorToolUsage(responseBody)

	forceFormat := false
	if info.ChannelSetting.ForceFormat {
		forceFormat = true
	}

	usageModified := false
	if simpleResponse.Usage.PromptTokens == 0 {
		completionTokens := simpleResponse.Usage.CompletionTokens
		if completionTokens == 0 {
			for _, choice := range simpleResponse.Choices {
				ctkm := tokenkit.Count(info.UpstreamModelName, choice.Message.StringContent()+choice.Message.GetReasoningContent())
				completionTokens += ctkm
			}
		}
		fallbackUsage := &dto.Usage{
			PromptTokens:     info.GetEstimatePromptTokens(),
			CompletionTokens: completionTokens,
			TotalTokens:      info.GetEstimatePromptTokens() + completionTokens,
		}
		simpleResponse.Usage = *fallbackUsage
		usageModified = true
	}

	applyUsagePostProcessing(info, &simpleResponse.Usage, responseBody)

	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		if usageModified {
			usageJSON, err := common.Marshal(simpleResponse.Usage)
			if err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
			responseBody, err = ojson.SetRawBytes(responseBody, "usage", usageJSON)
			if err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
		}
		if forceFormat {
			responseBody, err = common.Marshal(simpleResponse)
			if err != nil {
				return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
			}
		} else {
			break
		}
	case types.RelayFormatClaude:
		convertResult, err := service.ConvertResponse(c, info, types.RelayFormatClaude, &simpleResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		claudeRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = claudeRespStr
	case types.RelayFormatGemini:
		convertResult, err := service.ConvertResponse(c, info, types.RelayFormatGemini, &simpleResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		geminiRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = geminiRespStr
	}

	service.IOCopyBytesGracefully(c, resp, responseBody)

	return &simpleResponse.Usage, nil
}
