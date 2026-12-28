package service

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
)

// DecideRelayRetry is the single retry decision for relay attempts. The reason
// is recorded in the request policy decision events of the log details.
func DecideRelayRetry(c *gin.Context, err *types.NewAPIError, retryTimes int) PolicyDecision {
	if c != nil && c.GetBool(riskStopRetry) {
		return PolicyDecision{Action: "stop", Reason: "risk_session_blocked", Source: "risk_rule"}
	}
	if err == nil {
		return PolicyDecision{Action: "stop", Reason: "request_completed", Source: "system"}
	}
	if c != nil && common.GetContextKeyBool(c, constant.ContextKeyCPRAttempt) {
		return PolicyDecision{Action: "stop", Reason: "upstream_retry_budget", Source: "system"}
	}
	if ShouldSkipRetryAfterChannelAffinityFailure(c) {
		source := RequestPolicy(c).SessionModeSource
		if source == "" {
			source = "session_rule"
		}
		return PolicyDecision{Action: "stop", Reason: "strict_session", Source: source}
	}
	if GetChannelConstraints(c).SuppressesRetry() {
		return PolicyDecision{Action: "stop", Reason: "pinned_channel", Source: "channel_constraint"}
	}
	if types.IsChannelError(err) {
		return PolicyDecision{Action: "retry", Reason: "channel_error", Source: "system"}
	}
	if types.IsSkipRetryError(err) {
		return PolicyDecision{Action: "stop", Reason: "non_retryable_error", Source: "system"}
	}
	if retryTimes <= 0 {
		return PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "global"}
	}
	code := err.StatusCode
	if code >= 200 && code < 300 {
		return PolicyDecision{Action: "stop", Reason: "system_retry_exclusion", Source: "system"}
	}
	if code < 100 || code > 599 {
		return PolicyDecision{Action: "retry", Reason: "unrecognized_status", Source: "system"}
	}
	if operation_setting.IsAlwaysSkipRetryCode(err.GetErrorCode()) || operation_setting.IsAlwaysSkipRetryStatusCode(code) {
		return PolicyDecision{Action: "stop", Reason: "system_retry_exclusion", Source: "system"}
	}
	if operation_setting.ShouldRetryByStatusCode(code) {
		return PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"}
	}
	return PolicyDecision{Action: "stop", Reason: "status_not_retryable", Source: "global"}
}

func ShouldRetryRelayError(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	return DecideRelayRetry(c, openaiErr, retryTimes).Action == "retry"
}

func ProcessChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo) {
	if err == nil {
		return
	}
	upstreamURLs := common.UpstreamAddresses(c)
	logger.LogError(c, common.LogText("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(err.MaskSensitiveErrorWithStatusCode(upstreamURLs...))))
	if ShouldDisableChannel(err) && channelError.AutoBan {
		reason := err.MaskSensitiveErrorWithStatusCode(upstreamURLs...)
		gopool.Go(func() {
			DisableChannel(channelError, reason)
		})
	}

	RecordRelayErrorLog(c, channelError.ChannelId, err, relayInfo)
}

// RecordRelayFailure captures a terminal failure that was not logged as a
// channel attempt. A response can fail after the transport has started and
// the relay handler may then return nil.
func RecordRelayFailure(c *gin.Context, channelId int, err *types.NewAPIError, info *relaycommon.RelayInfo) {
	if !constant.ErrorLogEnabled {
		return
	}
	if err == nil {
		if info == nil || info.StreamStatus == nil {
			return
		}
		stream := info.StreamStatus.OutcomeSnapshot()
		if stream.Response != relaycommon.ResponseOutcomeFailed && perfmetrics.ClassifyRelayOutcome(c.Request.Context(), info, nil) != perfmetrics.OutcomeFailure {
			return
		}
		status := stream.ErrorStatus
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
			if stream.EndReason == relaycommon.StreamEndReasonTimeout || errors.Is(info.StreamStatus.EndError, context.DeadlineExceeded) {
				status = http.StatusGatewayTimeout
			}
		}
		code := cmp.Or(stream.ErrorCode, string(types.ErrorCodeBadResponse))
		err = types.NewErrorWithStatusCode(errors.New("Upstream stream did not complete"), types.ErrorCode(code), status)
	}
	RecordRequestPolicyTermination(c, err)
	RecordRelayErrorLog(c, channelId, err, info)
}

// RecordRelayErrorLog writes the error log of a failed relay request when
// error logs are on, and always for a stream the upstream ended without
// output. channelId is 0 for a request that reached no channel.
func RecordRelayErrorLog(c *gin.Context, channelId int, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo) {
	// A stream the upstream ended without output leaves no consume log once
	// it is refunded, so it is logged even with error logs off.
	emptyFailure := relayInfo != nil && relayInfo.StreamStatus.EndedWithoutEvent()
	if (!constant.ErrorLogEnabled && !emptyFailure) || !types.IsRecordErrorLog(err) {
		return
	}
	userId := c.GetInt("id")
	tokenName := c.GetString("token_name")
	modelName := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	tokenId := c.GetInt("token_id")
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	isStream := common.GetContextKeyBool(c, constant.ContextKeyIsStream)
	if relayInfo != nil {
		modelName = cmp.Or(relayInfo.OriginModelName, modelName)
		userGroup = cmp.Or(relayInfo.UsingGroup, userGroup)
		isStream = relayInfo.IsStream || isStream
	}
	upstreamURLs := common.UpstreamAddresses(c)
	other := model.NewLogOther()
	appendRequestPath(c, relayInfo, other)
	appendRequestMetadataLogInfo(relayInfo, other)
	other.SetPublic("error_type", err.GetErrorType())
	errorCode := cmp.Or(string(err.GetErrorCode()), "unknown_error")
	other.SetPublic("error_code", kitutil.MaskSensitiveInfo(errorCode, upstreamURLs...))
	other.SetPublic("status_code", err.StatusCode)
	if emptyFailure {
		other.SetPublic("empty_failure", true)
	}
	AppendRelayLogAdminInfo(c, relayInfo, other)
	appendRequestPluginRecord(relayInfo, other)
	appendStreamStatus(relayInfo, other, upstreamURLs...)
	AppendResponseModelLogInfo(relayInfo, other)
	AppendTaskPluginContextAuditInfo(c, other)
	startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
	if startTime.IsZero() {
		startTime = time.Now()
	}
	useTimeSeconds := int(time.Since(startTime).Seconds())
	model.RecordErrorLog(c, userId, channelId, modelName, tokenName, err.MaskSensitiveErrorWithStatusCode(upstreamURLs...), tokenId, useTimeSeconds, isStream, userGroup, other)
}
