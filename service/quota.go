package service

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

type TokenDetails struct {
	TextTokens  int
	AudioTokens int
}

type QuotaInfo struct {
	InputDetails  TokenDetails
	OutputDetails TokenDetails
	ModelName     string
	UsePrice      bool
	ModelPrice    float64
	ModelRatio    float64
	GroupRatio    float64
}

func hasCustomModelRatio(modelName string, currentRatio float64) bool {
	defaultRatio, exists := ratio_setting.GetDefaultModelRatioMap()[modelName]
	if !exists {
		return true
	}
	return currentRatio != defaultRatio
}

func audioBaseQuota(info QuotaInfo) decimal.Decimal {
	if info.UsePrice {
		return decimal.NewFromFloat(info.ModelPrice).Mul(decimal.NewFromFloat(common.QuotaPerUnit))
	}
	completionRatio := decimal.NewFromFloat(ratio_setting.GetCompletionRatio(info.ModelName))
	audioRatio := decimal.NewFromFloat(ratio_setting.GetAudioRatio(info.ModelName))
	audioCompletionRatio := decimal.NewFromFloat(ratio_setting.GetAudioCompletionRatio(info.ModelName))

	inputTextTokens := decimal.NewFromInt(int64(info.InputDetails.TextTokens))
	outputTextTokens := decimal.NewFromInt(int64(info.OutputDetails.TextTokens))
	inputAudioTokens := decimal.NewFromInt(int64(info.InputDetails.AudioTokens))
	outputAudioTokens := decimal.NewFromInt(int64(info.OutputDetails.AudioTokens))

	quota := decimal.Zero
	quota = quota.Add(inputTextTokens)
	quota = quota.Add(outputTextTokens.Mul(completionRatio))
	quota = quota.Add(inputAudioTokens.Mul(audioRatio))
	quota = quota.Add(outputAudioTokens.Mul(audioRatio).Mul(audioCompletionRatio))

	return quota.Mul(decimal.NewFromFloat(info.ModelRatio))
}

func calculateAudioQuota(info QuotaInfo) (int, *common.QuotaClamp) {
	quota := audioBaseQuota(info).Mul(decimal.NewFromFloat(info.GroupRatio))
	ratio := decimal.NewFromFloat(info.GroupRatio).Mul(decimal.NewFromFloat(info.ModelRatio))

	// If ratio is not zero and quota is less than or equal to zero, set quota to 1
	if !info.UsePrice && !ratio.IsZero() && quota.LessThanOrEqual(decimal.Zero) {
		quota = decimal.NewFromInt(1)
	}

	return common.QuotaFromDecimalChecked(quota)
}

// PreWssConsumeQuota charges the usage of one Realtime response and returns
// the quota it charged.
func PreWssConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.RealtimeUsage) (int, error) {
	if requiresOrganizationBilling(ctx, relayInfo) {
		return organizationRealtimeCharge(ctx, relayInfo, usage)
	}
	if relayInfo.RealtimeCommitUnknown {
		return 0, model.ErrSettlementCommitUnknown
	}
	if relayInfo.UsePrice || relayInfo.PriceData.UsePrice {
		return 0, nil
	}
	userQuota, err := model.GetUserQuota(relayInfo.UserId, false)
	if err != nil {
		return 0, err
	}

	token, err := model.GetTokenByKey(strings.TrimPrefix(relayInfo.TokenKey, "sk-"), false)
	if err != nil {
		return 0, err
	}

	modelName := relayInfo.GetBillingModelName()
	textInputTokens := usage.InputTokenDetails.TextTokens
	textOutTokens := usage.OutputTokenDetails.TextTokens
	audioInputTokens := usage.InputTokenDetails.AudioTokens
	audioOutTokens := usage.OutputTokenDetails.AudioTokens
	actualGroupRatio := relayInfo.PriceData.GroupRatioInfo.GroupRatio
	modelRatio := relayInfo.PriceData.ModelRatio
	if modelRatio == 0 {
		modelRatio, _, _ = ratio_setting.GetModelRatio(modelName)
	}

	if relayInfo.PriceData.GroupRatioInfo.Retail == nil {
		if autoGroup, exists := common.GetContextKey(ctx, constant.ContextKeyAutoGroup); exists {
			relayInfo.UsingGroup = autoGroup.(string)
		}
		actualGroupRatio = ratio_setting.GetGroupRatio(relayInfo.UsingGroup)
		if special, ok := ratio_setting.GetGroupGroupRatio(relayInfo.UserGroup, relayInfo.UsingGroup); ok {
			actualGroupRatio = special
		}
	}
	quotaInfo := QuotaInfo{
		InputDetails: TokenDetails{
			TextTokens:  textInputTokens,
			AudioTokens: audioInputTokens,
		},
		OutputDetails: TokenDetails{
			TextTokens:  textOutTokens,
			AudioTokens: audioOutTokens,
		},
		ModelName:  modelName,
		UsePrice:   relayInfo.UsePrice,
		ModelRatio: modelRatio,
		GroupRatio: actualGroupRatio,
	}

	quota, clamp := calculateAudioQuota(quotaInfo)
	noteQuotaClamp(relayInfo, clamp)

	if quota < 0 || relayInfo.FinalPreConsumedQuota > common.MaxQuota-quota {
		return 0, errors.New("realtime charges exceed the request quota limit")
	}
	if userQuota < quota {
		return 0, fmt.Errorf("user quota is not enough, user quota: %s, need quota: %s", logger.FormatQuota(userQuota), logger.FormatQuota(quota))
	}

	if !token.UnlimitedQuota && token.RemainQuota < quota {
		return 0, fmt.Errorf("token quota is not enough, token remain quota: %s, need quota: %s", logger.FormatQuota(token.RemainQuota), logger.FormatQuota(quota))
	}

	err = PostConsumeQuota(relayInfo, quota, 0, false)
	if err != nil {
		if errors.Is(err, model.ErrSettlementCommitUnknown) {
			relayInfo.RealtimeCommitUnknown = true
		}
		return 0, err
	}
	// Final usage includes this response. Both the session and the fallback
	// path must deduct only the remaining difference at disconnect.
	relayInfo.RealtimeChargedQuota += quota
	relayInfo.FinalPreConsumedQuota += quota
	logger.LogInfo(ctx, common.LogText("realtime streaming consume quota success, quota: %d", quota))
	return quota, nil
}

func PostWssConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, modelName string,
	usage *dto.RealtimeUsage, extraContent []*common.Message) {

	if requiresOrganizationBilling(ctx, relayInfo) {
		finishOrganizationRealtime(ctx, relayInfo)
		return
	}
	if billingModel := relayInfo.GetBillingModelName(); billingModel != "" {
		modelName = billingModel
	}
	var tieredResult *billingexpr.TieredResult
	tieredOk, tieredQuota, tieredRes := TryTieredSettle(relayInfo, billingexpr.TokenParams{
		P:   float64(usage.InputTokens),
		C:   float64(usage.OutputTokens),
		Len: float64(usage.InputTokens),
	})
	if tieredOk {
		tieredResult = tieredRes
	}

	useTimeSeconds := time.Now().Unix() - relayInfo.StartTime.Unix()
	textInputTokens := usage.InputTokenDetails.TextTokens
	textOutTokens := usage.OutputTokenDetails.TextTokens

	audioInputTokens := usage.InputTokenDetails.AudioTokens
	audioOutTokens := usage.OutputTokenDetails.AudioTokens

	tokenName := ctx.GetString("token_name")
	completionRatio := decimal.NewFromFloat(ratio_setting.GetCompletionRatio(modelName))
	audioRatio := decimal.NewFromFloat(ratio_setting.GetAudioRatio(modelName))
	audioCompletionRatio := decimal.NewFromFloat(ratio_setting.GetAudioCompletionRatio(modelName))

	modelRatio := relayInfo.PriceData.ModelRatio
	groupRatio := relayInfo.PriceData.GroupRatioInfo.GroupRatio
	modelPrice := relayInfo.PriceData.ModelPrice
	usePrice := relayInfo.PriceData.UsePrice

	quotaInfo := QuotaInfo{
		InputDetails: TokenDetails{
			TextTokens:  textInputTokens,
			AudioTokens: audioInputTokens,
		},
		OutputDetails: TokenDetails{
			TextTokens:  textOutTokens,
			AudioTokens: audioOutTokens,
		},
		ModelName:  modelName,
		UsePrice:   usePrice,
		ModelPrice: modelPrice,
		ModelRatio: modelRatio,
		GroupRatio: groupRatio,
	}

	quota, clamp := calculateAudioQuota(quotaInfo)
	noteQuotaClamp(relayInfo, clamp)
	if tieredOk {
		quota = tieredQuota
	}

	totalTokens := usage.TotalTokens
	var logContent []*common.Message
	if !usePrice {
		logContent = append(logContent, common.NewMessage("Model ratio {{model_ratio}}, completion ratio {{completion_ratio}}, audio ratio {{audio_ratio}}, audio completion ratio {{audio_completion_ratio}}, group ratio {{group_ratio}}", map[string]any{
			"model_ratio":            fmt.Sprintf("%.2f", modelRatio),
			"completion_ratio":       fmt.Sprintf("%.2f", completionRatio.InexactFloat64()),
			"audio_ratio":            fmt.Sprintf("%.2f", audioRatio.InexactFloat64()),
			"audio_completion_ratio": fmt.Sprintf("%.2f", audioCompletionRatio.InexactFloat64()),
			"group_ratio":            fmt.Sprintf("%.2f", groupRatio),
		}))
	} else {
		logContent = append(logContent, common.NewMessage("Model price {{model_price}}, group ratio {{group_ratio}}", map[string]any{
			"model_price": fmt.Sprintf("%.2f", modelPrice),
			"group_ratio": fmt.Sprintf("%.2f", groupRatio),
		}))
	}

	// record all the consume log even if quota is 0
	if totalTokens == 0 {
		// in this case, must be some error happened
		// we cannot just return, because we may have to return the pre-consumed quota
		quota = 0
		logContent = append(logContent, common.NewMessage("Possibly an upstream timeout"))
		logger.LogError(ctx, common.LogText("total tokens is 0, cannot consume quota, userId %d, channelId %d, tokenId %d, model %s， pre-consumed quota %d",
			relayInfo.UserId, relayInfo.ChannelId, relayInfo.TokenId, modelName, relayInfo.FinalPreConsumedQuota))
	}
	quota, settlementAdmin := settleUsageQuota(ctx, relayInfo, quota, totalTokens != 0)

	logModel := modelName
	logContent = append(logContent, extraContent...)
	other := GenerateWssOtherInfo(ctx, relayInfo, usage, modelRatio, groupRatio,
		completionRatio.InexactFloat64(), audioRatio.InexactFloat64(), audioCompletionRatio.InexactFloat64(), modelPrice, relayInfo.PriceData.GroupRatioInfo.GroupSpecialRatio)
	if tieredResult != nil {
		InjectTieredBillingInfo(other, relayInfo, tieredResult)
	}
	if quote := relayInfo.PriceData.GroupRatioInfo.Retail; quote != nil {
		base := audioBaseQuota(quotaInfo)
		if tieredResult != nil && !math.IsInf(tieredResult.ActualQuotaBeforeGroup, 0) && !math.IsNaN(tieredResult.ActualQuotaBeforeGroup) {
			base = decimal.NewFromFloat(tieredResult.ActualQuotaBeforeGroup)
		}
		if totalTokens == 0 && quota == 0 {
			base = decimal.Zero
		}
		other.RecordRetailAmounts(quote, base, quota)
	}
	other.MergeAdmin(settlementAdmin)
	attachQuotaSaturation(ctx, relayInfo, other)
	model.RecordConsumeLog(ctx, relayInfo.UserId, model.RecordConsumeLogParams{
		SharedAttemptID:  relayInfo.SharedAttemptID,
		ChannelId:        relayInfo.ChannelId,
		PromptTokens:     usage.InputTokens,
		CompletionTokens: usage.OutputTokens,
		ModelName:        logModel,
		TokenName:        tokenName,
		Quota:            quota,
		Content:          logContent,
		TokenId:          relayInfo.TokenId,
		UseTimeSeconds:   int(useTimeSeconds),
		IsStream:         relayInfo.IsStream,
		Group:            relayInfo.UsingGroup,
		Other:            other,
	})
}

func CalcOpenRouterCacheCreateTokens(usage dto.Usage, priceData types.PriceData) int {
	return openRouterCacheCreateTokens(usage, priceData, common.QuotaPerUnit)
}

func openRouterCacheCreateTokens(usage dto.Usage, priceData types.PriceData, unit float64) int {
	if priceData.CacheCreationRatio == 1 {
		return 0
	}
	quotaPrice := priceData.ModelRatio / unit
	promptCacheCreatePrice := quotaPrice * priceData.CacheCreationRatio
	promptCacheReadPrice := quotaPrice * priceData.CacheRatio
	completionPrice := quotaPrice * priceData.CompletionRatio

	cost, _ := usage.Cost.(float64)
	totalPromptTokens := float64(usage.PromptTokens)
	completionTokens := float64(usage.CompletionTokens)
	promptCacheReadTokens := float64(usage.PromptTokensDetails.CachedTokens)

	value := (cost -
		totalPromptTokens*quotaPrice +
		promptCacheReadTokens*(quotaPrice-promptCacheReadPrice) -
		completionTokens*completionPrice) /
		(promptCacheCreatePrice - quotaPrice)
	quota, clamp := common.QuotaRoundChecked(value)
	if clamp != nil {
		return -1
	}
	return quota
}

func PostAudioConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.Usage, extraContent []*common.Message) {
	if relayInfo.ReportUsage != nil {
		relayInfo.ReportUsage(usage, true)
		return
	}
	if requiresOrganizationBilling(ctx, relayInfo) {
		postOrganizationUsage(ctx, relayInfo, usage, true)
		return
	}
	if usage == nil {
		usage = &dto.Usage{PromptTokens: relayInfo.GetEstimatePromptTokens(), TotalTokens: relayInfo.GetEstimatePromptTokens()}
	}

	var tieredUsedVars map[string]bool
	if snap := relayInfo.TieredBillingSnapshot; snap != nil {
		tieredUsedVars = billingexpr.UsedVarsByHash(snap.ExprString, snap.ExprHash)
	}
	var tieredResult *billingexpr.TieredResult
	tieredOk, tieredQuota, tieredRes := TryTieredSettle(relayInfo, BuildTieredTokenParams(usage, false, tieredUsedVars))
	if tieredOk {
		tieredResult = tieredRes
	}
	fixedPriceBilling := tieredOk && isFixedPriceSettlement(relayInfo, tieredRes)

	useTimeSeconds := time.Now().Unix() - relayInfo.StartTime.Unix()
	textInputTokens := usage.PromptTokensDetails.TextTokens
	textOutTokens := usage.CompletionTokenDetails.TextTokens

	audioInputTokens := usage.PromptTokensDetails.AudioTokens
	audioOutTokens := usage.CompletionTokenDetails.AudioTokens

	tokenName := ctx.GetString("token_name")
	billingModelName := relayInfo.GetBillingModelName()
	completionRatio := decimal.NewFromFloat(ratio_setting.GetCompletionRatio(billingModelName))
	audioRatio := decimal.NewFromFloat(ratio_setting.GetAudioRatio(billingModelName))
	audioCompletionRatio := decimal.NewFromFloat(ratio_setting.GetAudioCompletionRatio(billingModelName))

	modelRatio := relayInfo.PriceData.ModelRatio
	groupRatio := relayInfo.PriceData.GroupRatioInfo.GroupRatio
	modelPrice := relayInfo.PriceData.ModelPrice
	usePrice := relayInfo.PriceData.UsePrice

	quotaInfo := QuotaInfo{
		InputDetails: TokenDetails{
			TextTokens:  textInputTokens,
			AudioTokens: audioInputTokens,
		},
		OutputDetails: TokenDetails{
			TextTokens:  textOutTokens,
			AudioTokens: audioOutTokens,
		},
		ModelName:  billingModelName,
		UsePrice:   usePrice,
		ModelPrice: modelPrice,
		ModelRatio: modelRatio,
		GroupRatio: groupRatio,
	}

	quota, clamp := calculateAudioQuota(quotaInfo)
	noteQuotaClamp(relayInfo, clamp)
	if tieredOk {
		quota = tieredQuota
	}

	totalTokens := usage.TotalTokens
	var logContent []*common.Message
	if !usePrice {
		logContent = append(logContent, common.NewMessage("Model ratio {{model_ratio}}, completion ratio {{completion_ratio}}, audio ratio {{audio_ratio}}, audio completion ratio {{audio_completion_ratio}}, group ratio {{group_ratio}}", map[string]any{
			"model_ratio":            fmt.Sprintf("%.2f", modelRatio),
			"completion_ratio":       fmt.Sprintf("%.2f", completionRatio.InexactFloat64()),
			"audio_ratio":            fmt.Sprintf("%.2f", audioRatio.InexactFloat64()),
			"audio_completion_ratio": fmt.Sprintf("%.2f", audioCompletionRatio.InexactFloat64()),
			"group_ratio":            fmt.Sprintf("%.2f", groupRatio),
		}))
	} else {
		logContent = append(logContent, common.NewMessage("Model price {{model_price}}, group ratio {{group_ratio}}", map[string]any{
			"model_price": fmt.Sprintf("%.2f", modelPrice),
			"group_ratio": fmt.Sprintf("%.2f", groupRatio),
		}))
	}

	// record all the consume log even if quota is 0
	if totalTokens == 0 && !fixedPriceBilling {
		// in this case, must be some error happened
		// we cannot just return, because we may have to return the pre-consumed quota
		quota = 0
		logContent = append(logContent, common.NewMessage("Possibly an upstream timeout"))
		logger.LogError(ctx, common.LogText("total tokens is 0, cannot consume quota, userId %d, channelId %d, tokenId %d, model %s， pre-consumed quota %d",
			relayInfo.UserId, relayInfo.ChannelId, relayInfo.TokenId, billingModelName, relayInfo.FinalPreConsumedQuota))
	}
	quota, settlementAdmin := settleUsageQuota(ctx, relayInfo, quota, totalTokens != 0 || fixedPriceBilling)

	logModel := billingModelName
	logContent = append(logContent, extraContent...)
	other := GenerateAudioOtherInfo(ctx, relayInfo, usage, modelRatio, groupRatio,
		completionRatio.InexactFloat64(), audioRatio.InexactFloat64(), audioCompletionRatio.InexactFloat64(), modelPrice, relayInfo.PriceData.GroupRatioInfo.GroupSpecialRatio)
	if tieredResult != nil {
		InjectTieredBillingInfo(other, relayInfo, tieredResult)
	}
	if quote := relayInfo.PriceData.GroupRatioInfo.Retail; quote != nil {
		base := audioBaseQuota(quotaInfo)
		if tieredResult != nil && !math.IsInf(tieredResult.ActualQuotaBeforeGroup, 0) && !math.IsNaN(tieredResult.ActualQuotaBeforeGroup) {
			base = decimal.NewFromFloat(tieredResult.ActualQuotaBeforeGroup)
		}
		if totalTokens == 0 && quota == 0 {
			base = decimal.Zero
		}
		other.RecordRetailAmounts(quote, base, quota)
	}
	other.MergeAdmin(settlementAdmin)
	attachQuotaSaturation(ctx, relayInfo, other)
	if relayInfo.SharedAttemptID != "" && settlementAdmin != nil {
		return
	}
	model.RecordConsumeLog(ctx, relayInfo.UserId, model.RecordConsumeLogParams{
		SharedAttemptID:  relayInfo.SharedAttemptID,
		ChannelId:        relayInfo.ChannelId,
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		ModelName:        logModel,
		TokenName:        tokenName,
		Quota:            quota,
		Content:          logContent,
		TokenId:          relayInfo.TokenId,
		UseTimeSeconds:   int(useTimeSeconds),
		IsStream:         relayInfo.IsStream,
		Group:            relayInfo.UsingGroup,
		Other:            other,
	})
	relayInfo.PerformanceOutputTokens = int64(usage.CompletionTokens)
}

func PreConsumeTokenQuota(relayInfo *relaycommon.RelayInfo, quota int) error {
	if requiresOrganizationBilling(nil, relayInfo) {
		return model.ErrOrganizationOperation
	}
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	if relayInfo.IsPlayground {
		return nil
	}
	// 原子预扣：检查与扣减在同一操作中完成，并发请求不可能同时通过检查后超扣。
	reserved, err := model.TryReserveTokenQuota(relayInfo.TokenId, relayInfo.TokenKey, quota, relayInfo.TokenUnlimited)
	if err != nil {
		return err
	}
	if !reserved {
		remainQuota := 0
		if token, tokenErr := model.GetTokenByKey(relayInfo.TokenKey, false); tokenErr == nil && token != nil {
			remainQuota = token.RemainQuota
		}
		return fmt.Errorf("token quota is not enough, token remain quota: %s, need quota: %s", logger.FormatQuota(remainQuota), logger.FormatQuota(quota))
	}
	return nil
}

func PostConsumeQuota(relayInfo *relaycommon.RelayInfo, quota int, preConsumedQuota int, sendEmail bool) error {
	if requiresOrganizationBilling(nil, relayInfo) {
		return model.ErrOrganizationOperation
	}
	token := settlementToken(relayInfo)
	if relayInfo.BillingSource == BillingSourceSubscription {
		if relayInfo.SubscriptionId == 0 {
			return errors.New("subscription id is missing")
		}
		if err := model.PostConsumeSubscriptionQuota(relayInfo.SubscriptionId, int64(quota), token); err != nil {
			return err
		}
		relayInfo.SubscriptionPostDelta += int64(quota)
	} else if err := model.SettleWalletQuota(relayInfo.UserId, quota, token); err != nil {
		return err
	}

	if sendEmail && quota+preConsumedQuota != 0 {
		checkAndSendQuotaNotify(relayInfo)
	}
	return nil
}

func checkAndSendQuotaNotify(relayInfo *relaycommon.RelayInfo) {
	if relayInfo == nil {
		return
	}
	userSetting := relayInfo.UserSetting
	userID, email := relayInfo.UserId, relayInfo.UserEmail
	threshold, on := quotaReminderThreshold(userSetting)
	if !on {
		return
	}
	common.ReminderWorkers.Go(func() {
		balanceAfter, due := walletQuotaReminderDue(userID, threshold)
		if !due {
			return
		}
		lang := userSetting.Language
		prompt := i18n.Translate(lang, i18n.MsgNotifyQuotaLowTitle)
		err := notifyLowQuota(userID, email, userSetting, prompt, logger.FormatQuota(balanceAfter))
		if err != nil {
			if !errors.Is(err, errNotificationLimitExceeded) {
				if clearErr := model.ClearWalletQuotaReminder(userID); clearErr != nil {
					common.SysLog(common.LogText("failed to clear the quota reminder mark of user %d: %s", userID, clearErr.Error()))
				}
			}
			common.SysError(common.LogText("failed to send quota notify to user %d: %s", userID, err.Error()))
		}
	})
}

func checkAndSendSubscriptionQuotaNotify(relayInfo *relaycommon.RelayInfo) {
	if relayInfo == nil {
		return
	}
	if relayInfo.SubscriptionId == 0 || relayInfo.SubscriptionAmountTotal <= 0 {
		return
	}

	userSetting := relayInfo.UserSetting
	userID, email := relayInfo.UserId, relayInfo.UserEmail
	usedBefore := relayInfo.SubscriptionAmountUsedAfterPreConsume - relayInfo.SubscriptionPreConsumed
	usedAfter := relayInfo.SubscriptionAmountUsedAfterPreConsume + relayInfo.SubscriptionPostDelta
	remaining := relayInfo.SubscriptionAmountTotal - usedAfter
	if !quotaReminderDue(userSetting, relayInfo.SubscriptionAmountTotal-usedBefore, remaining) {
		return
	}

	common.ReminderWorkers.Go(func() {
		lang := userSetting.Language
		prompt := i18n.Translate(lang, i18n.MsgNotifySubscriptionQuotaLowTitle)
		if err := notifyLowQuota(userID, email, userSetting, prompt, logger.FormatQuota(int(remaining))); err != nil {
			common.SysError(common.LogText("failed to send subscription quota notify to user %d: %s", userID, err.Error()))
		}
	})
}

// walletQuotaReminderDue checks the settled wallet balance against threshold
// and claims the per-drop reminder latch on the first settlement below the
// line. Checking the settled balance instead of subtracting one request's cost
// from RelayInfo.UserQuota catches concurrent requests that cross the
// threshold together while still reminding once per drop.
func walletQuotaReminderDue(userId int, threshold float64) (int, bool) {
	balance, err := model.GetSettledUserQuota(userId)
	if err != nil {
		common.SysError(common.LogText("failed to read the balance for the quota reminder of user %d: %s", userId, err.Error()))
		return 0, false
	}
	due, err := model.ClaimWalletQuotaReminder(userId, float64(balance) < threshold)
	if err != nil {
		common.SysError(common.LogText("failed to record the quota reminder of user %d: %s", userId, err.Error()))
		return balance, false
	}
	return balance, due
}

// quotaReminderDue reports whether a charge that moved a subscription balance
// from before to after earns a low-balance reminder. The site and the user
// must both have reminders on, and the charge must cross the user's threshold,
// or the site default when the user set none. A balance already below the
// threshold earns nothing more until a top-up lifts it back above, so a user
// gets one reminder per drop.
func quotaReminderDue(userSetting dto.UserSetting, before int64, after int64) bool {
	threshold, on := quotaReminderThreshold(userSetting)
	return on && float64(before) >= threshold && float64(after) < threshold
}

// quotaReminderThreshold returns the active reminder threshold for a user and
// whether low-balance reminders are enabled by both the site and the user.
func quotaReminderThreshold(userSetting dto.UserSetting) (float64, bool) {
	if !common.QuotaRemindEnabled {
		return 0, false
	}
	if userSetting.QuotaWarningEnabled != nil && !*userSetting.QuotaWarningEnabled {
		return 0, false
	}
	threshold := float64(common.QuotaRemindThreshold)
	if userSetting.QuotaWarningThreshold != 0 {
		threshold = userSetting.QuotaWarningThreshold
	}
	return threshold, true
}

func notifyLowQuota(userID int, userEmail string, setting dto.UserSetting, prompt, remaining string) error {
	params := map[string]any{"Prompt": prompt, "Quota": remaining}
	values := []any{prompt, remaining}
	var contentKey, emailLink string
	switch setting.NotifyType {
	case "", dto.NotifyTypeEmail:
		contentKey = i18n.MsgNotifyQuotaLowEmailBody
		emailLink = PaymentReturnURL("/wallet")
	case dto.NotifyTypeBark:
		contentKey = i18n.MsgNotifyQuotaLowBark
	case dto.NotifyTypeGotify:
		contentKey = i18n.MsgNotifyQuotaLowGotify
	default:
		topUpLink := PaymentReturnURL("/wallet")
		params["Link"] = topUpLink
		values = append(values, topUpLink, topUpLink)
		contentKey = i18n.MsgNotifyQuotaLowEmail
	}
	content := i18n.Translate(setting.Language, contentKey, params)
	return notifyUser(userID, userEmail, setting, dto.NewNotify(dto.NotifyTypeQuotaExceed, prompt, content, values), emailLink)
}
