package relay

import (
	"errors"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

// PrepareRequestBilling estimates and reserves one request's charge. Transports
// provide the current request body through BodyStorage or BillingRequestInput;
// channel retries retain the resulting billing session and pricing snapshot.
func PrepareRequestBilling(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	start := time.Now()
	meta := &types.TokenCountMeta{TokenType: types.TokenTypeTokenizer}
	site := model.RequestSite(c.Request.Context())
	enterprise := site != nil && site.Kind == model.SiteOrganization
	if info.Request != nil && (constant.CountToken || enterprise) {
		meta = info.Request.GetTokenCountMeta()
	} else {
		// Avoid building CombineText when only the pricing quantities are needed.
		switch request := info.Request.(type) {
		case *dto.GeneralOpenAIRequest:
			meta.MaxTokens = int(max(lo.FromPtr(request.MaxTokens), lo.FromPtr(request.MaxCompletionTokens)))
		case *dto.OpenAIResponsesRequest:
			meta.MaxTokens = int(lo.FromPtr(request.MaxOutputTokens))
		case *dto.ClaudeRequest:
			meta.MaxTokens = int(lo.FromPtr(request.MaxTokens))
		case *dto.ImageRequest:
			meta = request.GetTokenCountMeta()
		}
	}

	estimate := service.EstimateRequestToken
	if enterprise {
		estimate = service.CountRequestToken
	}
	tokens, err := estimate(c, meta, info)
	common.GetRelayTiming(c).RecordTokenCount(start)
	if err != nil {
		if service.IsMediaInputError(err) {
			return types.NewError(err, types.ErrorCodeCountTokenFailed, types.ErrOptionWithStatusCode(http.StatusBadRequest), types.ErrOptionWithSkipRetry())
		}
		return types.NewError(err, types.ErrorCodeCountTokenFailed)
	}
	info.SetEstimatePromptTokens(tokens)

	if enterprise {
		// Preserve input for other authorized Auto variants too. Never persist headers or bodies.
		_, image := info.Request.(*dto.ImageRequest)
		input, err := helper.ResolveIncomingBillingExprRequestInput(c, info, !image)
		if image && err == nil {
			input, err = helper.ResolveImageBillingRequestInput(c, info, input)
		}
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		if problem := service.AdmitOrganizationRequest(c, info, tokens); problem != nil {
			return problem
		}
		if problem := service.PrepareOrganizationBilling(c, info, input); problem != nil {
			service.FinishOrganizationRequest(c, info)
			return problem
		}
		return nil
	}
	priceData, err := helper.ModelPriceHelper(c, info, tokens, meta)
	if err != nil {
		return types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithStatusCode(http.StatusBadRequest))
	}
	if priceData.FreeModel {
		logger.LogInfo(c, common.LogText("model %s is free, skipping pre-consume", info.OriginModelName))
		return nil
	}
	return service.PreConsumeBilling(c, priceData.QuotaToPreConsume, info)
}

// RefundFailedRequestBilling applies the common final-failure policy after all
// eligible attempts have ended. A settled BillingSession never refunds again.
func RefundFailedRequestBilling(c *gin.Context, info *relaycommon.RelayInfo, apiErr *types.NewAPIError) *types.NewAPIError {
	if info != nil && info.OrganizationPrice != nil {
		defer service.FinishOrganizationRequest(c, info)
		if info.Billing == nil || !info.Billing.NeedsRefund() {
			return apiErr
		}
		// Missing delivery confirmation is not evidence of a free failure.
		if apiErr == nil || AmbiguousOrganizationFailure(c, info, apiErr) {
			if err := service.ReviewOrganizationBilling(info); err != nil {
				logger.LogError(c, common.LogText("error settling billing: %s", err.Error()))
			}
		} else {
			info.Billing.Refund(c)
		}
		return apiErr
	}
	if apiErr == nil {
		return nil
	}
	apiErr = service.NormalizeViolationFeeError(apiErr)
	if info.Billing != nil {
		info.Billing.Refund(c)
	}
	service.ChargeViolationFeeIfNeeded(c, info, apiErr)
	return apiErr
}

// WaiveEmptyStreamFailure turns a stream the upstream ended without a single
// event into a failed attempt when the channel does not charge such failures,
// so the reserved quota is refunded and the attempt is logged as an error.
// The error carries what the upstream sent instead, if anything. With the
// switch off the stream settles on the estimate as before. When the handler
// already ended the client's stream with its own final chunk, another
// channel's answer would arrive after that end, so the attempt is not
// retried.
func WaiveEmptyStreamFailure(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	if !info.ChannelSetting.NoChargeEmptyFailure || !info.StreamStatus.EndedWithoutEvent() {
		return nil
	}
	message := i18n.T(c, i18n.MsgRelayUpstreamNoOutput)
	if text := info.StreamStatus.NonEventText(); text != "" {
		detail := text
		var errResponse dto.GeneralErrorResponse
		if common.UnmarshalJsonStr(text, &errResponse) == nil {
			if msg := errResponse.ToMessage(); msg != "" {
				detail = msg
			}
		}
		message += ": " + detail
	}
	var options []types.NewAPIErrorOptions
	if info.StreamStatus.WroteAfterNoEvent(c.Writer.Size()) {
		options = append(options, types.ErrOptionWithSkipRetry())
	}
	return types.NewErrorWithStatusCode(errors.New(message), types.ErrorCodeEmptyResponse, http.StatusBadGateway, options...)
}

// Stop before another upstream attempt once a response may have been delivered.
func AmbiguousOrganizationFailure(c *gin.Context, info *relaycommon.RelayInfo, problem *types.NewAPIError) bool {
	if info == nil || info.OrganizationPrice == nil || problem == nil {
		return false
	}
	if c.Request.Context().Err() != nil || c.GetBool("relay_response_write_failed") || info.RealtimeCommitUnknown || c.Writer.Size() > 0 {
		return true
	}
	switch problem.GetErrorCode() {
	case types.ErrorCodeDoRequestFailed, types.ErrorCodeChannelResponseTimeExceeded, types.ErrorCodeReadResponseBodyFailed, types.ErrorCodeBadResponseBody, types.ErrorCodeBadResponse:
		return true
	}
	return false
}
