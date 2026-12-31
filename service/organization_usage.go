package service

import (
	"crypto/sha256"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// This is the complete set of usage fields allowed into the primary ledger.
// Never persist the incoming body, provider response, headers or WS event ID.
type organizationUsage struct {
	ClientIP          string                   `json:"client_ip,omitempty"`
	BaseQuota         float64                  `json:"base_quota"`
	IsStream          bool                     `json:"is_stream,omitempty"`
	TaskFacts         []any                    `json:"task_facts,omitempty"`
	PromptTokens      int                      `json:"prompt_tokens"`
	CompletionTokens  int                      `json:"completion_tokens"`
	CacheTokens       int                      `json:"cache_tokens,omitempty"`
	CacheWriteTokens  int                      `json:"cache_creation_tokens,omitempty"`
	CacheWrite1h      int                      `json:"cache_creation_tokens_1h,omitempty"`
	CacheWrite12h     int                      `json:"cache_creation_tokens_12h,omitempty"`
	ImageTokens       int                      `json:"image_tokens,omitempty"`
	ImageOutputTokens int                      `json:"image_output_tokens,omitempty"`
	AudioInputTokens  int                      `json:"audio_input_tokens,omitempty"`
	AudioOutputTokens int                      `json:"audio_output_tokens,omitempty"`
	BillingUnit       billingexpr.BillingUnit  `json:"billing_unit"`
	ImageCount        *int                     `json:"image_count,omitempty"`
	Tools             []organizationToolUsage  `json:"tools,omitempty"`
	Segments          int                      `json:"segments,omitempty"`
	BillingTokens     *billingexpr.TokenParams `json:"billing_tokens,omitempty"`
	ImageCacheTokens  *float64                 `json:"image_cache_tokens,omitempty"`
	AdminInfo         map[string]any           `json:"admin_info,omitempty"`
}

// The price snapshot already contains the ordered tool rules. Indexing that
// list avoids copying arbitrary function names into usage and exports.
type organizationToolUsage struct {
	Rule  int `json:"rule"`
	Count int `json:"count"`
}

func (usage organizationUsage) encode(ctx *gin.Context, info *relaycommon.RelayInfo) (string, error) {
	usage.IsStream = info.IsStream
	if ctx != nil && ctx.Request != nil {
		usage.ClientIP = ctx.ClientIP()
	}
	if clamp := info.QuotaClamp; clamp != nil {
		other := model.NewLogOther()
		attachQuotaSaturation(ctx, info, other)
		usage.AdminInfo, _ = other.Snapshot()["admin_info"].(map[string]any)
		if math.IsInf(clamp.Original, 0) || math.IsNaN(clamp.Original) {
			marker := clamp.AuditMap()
			marker["original"] = strconv.FormatFloat(clamp.Original, 'g', -1, 64)
			usage.AdminInfo = map[string]any{"quota_saturation": marker}
		}
	}
	data, err := common.Marshal(usage)
	return string(data), err
}

func organizationBilled(info *relaycommon.RelayInfo) bool {
	return info != nil && (info.OrganizationPrice != nil || info.BillingSource == BillingSourceOrganization)
}

func organizationUsageReview(ctx *gin.Context, info *relaycommon.RelayInfo) {
	if info != nil && ReviewOrganizationBilling(info) != nil {
		logger.LogError(ctx, common.LogText("error settling billing: %s", model.ErrOrganizationOperation.Error()))
	}
}

func incompleteOrganizationStream(ctx *gin.Context, info *relaycommon.RelayInfo) bool {
	if !info.IsStream {
		return false
	}
	if ctx != nil && ctx.Request != nil && ctx.Request.Context().Err() != nil {
		return true
	}
	status := info.StreamStatus
	if status == nil {
		return false
	}
	outcome := status.OutcomeSnapshot()
	if status.EndedWithoutEvent() || outcome.HasErrors || !status.IsNormalEnd() {
		return true
	}
	switch outcome.Response {
	case relaycommon.ResponseOutcomeCompleted:
		return false
	case relaycommon.ResponseOutcomeUnknown:
		return outcome.ExpectsTerminal && outcome.EndReason != relaycommon.StreamEndReasonDone
	case relaycommon.ResponseOutcomeIncomplete:
		return outcome.IncompleteReason != "max_tokens" && outcome.IncompleteReason != "max_output_tokens"
	default:
		return true
	}
}

func organizationToolCounts(ctx *gin.Context, info *relaycommon.RelayInfo, p model.ContractPrice, meter *organizationUsage) map[string]int {
	counts := make(map[string]int)
	for i, rule := range p.Tools {
		if rule.PricePerThousand == 0 {
			continue
		}
		count := 0
		if info.ResponsesUsageInfo != nil {
			if tool := info.BuiltInTools[rule.Name]; tool != nil {
				count = tool.CallCount
			}
		}
		if count > relaycommon.MaxBillableToolCallCount {
			logger.LogWarn(ctx, common.LogText("tool surcharge call count clamped: tool=%s count=%d", rule.Name, count))
			count = relaycommon.MaxBillableToolCallCount
		}
		if rule.Name == dto.BuildInToolWebSearchPreview && info.RelayMode != relayconstant.RelayModeResponses &&
			strings.HasSuffix(p.BillingModel, "search-preview") && count < relaycommon.MaxBillableToolCallCount {
			count++
		}
		if count > 0 {
			counts[rule.Name] = count
			meter.Tools = append(meter.Tools, organizationToolUsage{Rule: i, Count: count})
		}
	}
	return counts
}

// Legacy audio rates price the text and audio lanes separately. Legacy text
// prices use normal token rates for audio unless Gemini sets an absolute rate.
func organizationTokenParams(info *relaycommon.RelayInfo, p model.ContractPrice, u dto.Usage, audio bool) billingexpr.TokenParams {
	vars := p.TokenVariables()
	claude := usageSemanticFromUsage(info, &u) == "anthropic"
	if p.BillingMode != billing_setting.BillingModeRatio {
		return BuildTieredTokenParams(&u, claude, vars)
	}
	if audio {
		prompt, completion := u.PromptTokensDetails.TextTokens, u.CompletionTokenDetails.TextTokens
		if prompt == 0 {
			prompt = max(0, u.PromptTokens-u.PromptTokensDetails.AudioTokens)
		}
		if completion == 0 {
			completion = max(0, u.CompletionTokens-u.CompletionTokenDetails.AudioTokens)
		}
		return billingexpr.TokenParams{P: float64(prompt), C: float64(completion),
			Len: float64(u.PromptTokens), AI: float64(u.PromptTokensDetails.AudioTokens), AO: float64(u.CompletionTokenDetails.AudioTokens)}
	}
	if isLegacyClaudeDerivedOpenAIUsage(info, &u) {
		claude = true
	}
	if claude {
		u.UsageSemantic = "anthropic"
		if p.ChannelType == constant.ChannelTypeOpenRouter {
			cache := u.PromptTokensDetails.CacheCreationTokensTotal()
			if cost, ok := u.Cost.(float64); ok && cost > 0 && cache == 0 && p.CreateCacheRatio != 1 && !hasCustomModelRatio(p.BillingModel, p.ModelRatio) {
				rates := types.PriceData{ModelRatio: p.ModelRatio, CacheRatio: p.CacheRatio, CacheCreationRatio: p.CreateCacheRatio, CompletionRatio: p.CompletionRatio}
				inferred := openRouterCacheCreateTokens(u, rates, p.QuotaPerUnit)
				if inferred > 0 && inferred <= u.PromptTokens-u.PromptTokensDetails.CachedTokens {
					u.PromptTokensDetails.CachedCreationTokens = inferred
					cache = inferred
				}
			}
			u.PromptTokens = max(0, max(0, u.PromptTokens-u.PromptTokensDetails.CachedTokens)-cache)
		}
	}
	vars["ai"], vars["ao"] = p.AudioInputPrice > 0, false
	params := BuildTieredTokenParams(&u, claude, vars)
	if !vars["ai"] {
		params.AI = 0
	}
	params.AO = 0
	if claude {
		params.P = max(0, params.P-params.Img-params.AI)
	}
	return params
}

func priceOrganizationUsage(ctx *gin.Context, info *relaycommon.RelayInfo, u *dto.Usage, audio, realtime bool) (organizationUsage, int, error) {
	var meter organizationUsage
	p, ok := info.OrganizationPrice.(model.ContractPrice)
	if !ok || p.TaskUsageBilling || p.Validate() != nil || info.GetChannelID() != 0 && info.GetChannelID() != p.ChannelID ||
		info.GetChannelType() != 0 && info.GetChannelType() != p.ChannelType ||
		realtime && (p.BillingMode == "per_call" || billingexpr.UsesFixedPricing(p.ExprString)) {
		return meter, 0, model.ErrContractPrice
	}
	charge, err := OrganizationBillingCharge(info)
	if err != nil || charge.Price.Revision != p.Revision {
		return meter, 0, model.ErrContractPrice
	}
	var input billingexpr.RequestInput
	if info.BillingRequestInput != nil {
		input = *info.BillingRequestInput
	} else if p.ExprString != "" || len(p.ImageRules) > 0 {
		return meter, 0, model.ErrContractPrice
	}
	if info.BillingImageCount != nil {
		input.ImageCount = info.BillingImageCount
	} else if p.BillingMode == "per_call" {
		if count, ok := info.PriceData.OtherRatios()["n"]; ok {
			if count < 1 || count > dto.MaxImageN || math.Trunc(count) != count {
				return meter, 0, model.ErrContractPrice
			}
			input.ImageCount = new(int(count))
		}
	}
	var counts map[string]int
	if !realtime {
		counts = organizationToolCounts(ctx, info, p, &meter)
	}
	missing := u == nil
	if missing {
		u = &dto.Usage{PromptTokens: info.GetEstimatePromptTokens()}
	}
	in, out := u.PromptTokensDetails, u.CompletionTokenDetails
	for _, n := range []int{u.PromptTokens, u.CompletionTokens, u.TotalTokens, in.TextTokens, in.AudioTokens, in.ImageTokens, in.CachedTokens,
		u.ClaudeCacheCreation1hTokens, u.ClaudeCacheCreation5mTokens, out.TextTokens, out.AudioTokens, out.ImageTokens} {
		if n < 0 {
			return meter, 0, model.ErrOrganizationOperation
		}
	}
	meter.PromptTokens, meter.CompletionTokens = u.PromptTokens, u.CompletionTokens
	meter.CacheTokens, meter.CacheWriteTokens = in.CachedTokens, in.CacheCreationTokensTotal()
	meter.CacheWrite1h, meter.CacheWrite12h = u.ClaudeCacheCreation1hTokens, in.CacheWrite12hTokens()
	meter.ImageTokens, meter.ImageOutputTokens = in.ImageTokens, out.ImageTokens
	meter.AudioInputTokens, meter.AudioOutputTokens = in.AudioTokens, out.AudioTokens
	params := organizationTokenParams(info, p, *u, audio)
	result, err := p.SettleWithTools(params, input, counts)
	if err != nil || missing && result.BillingUnit != billingexpr.BillingUnitRequest && len(counts) == 0 {
		return meter, 0, model.ErrContractPrice
	}
	noteQuotaClamp(info, result.Clamp)
	meter.BaseQuota = result.ActualQuotaBeforeGroup
	meter.BillingUnit, meter.ImageCount = result.BillingUnit, result.ImageCount
	if tokens := result.BillingTokens; tokens != nil {
		meter.ImageCacheTokens = &tokens.ImgCR
		meter.BillingTokens = tokens
	}
	return meter, result.ActualQuotaAfterGroup, nil
}

func postOrganizationUsage(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage, audio bool) {
	defer common.GetRelayTiming(ctx).RecordSettlement(time.Now())
	if info == nil || incompleteOrganizationStream(ctx, info) {
		organizationUsageReview(ctx, info)
		return
	}
	u := effectiveBillingUsage(usage)
	if u != nil {
		info.PerformanceOutputTokens = int64(u.CompletionTokens)
		if !audio && ctx != nil {
			ObserveChannelAffinityUsageCacheByRelayFormat(ctx, u, info.GetFinalRequestRelayFormat())
		}
	}
	meter, quota, err := priceOrganizationUsage(ctx, info, u, audio, false)
	if err != nil {
		organizationUsageReview(ctx, info)
		return
	}
	raw, err := meter.encode(ctx, info)
	if err == nil && info.SharedAttemptID != "" {
		_, err = model.PrepareSharedPosting(info.SharedAttemptID, model.RelaySettled, quota, raw)
	}
	if err != nil || SettleOrganizationUsage(info, quota, raw) != nil {
		organizationUsageReview(ctx, info)
	} else if ctx != nil {
		ctx.Set("request_logged", true)
	}
}

// The realtime tracker serializes response.done and disconnect. Its raw
// counters include redeliveries, so build the final usage from unique paid
// events. The ledger independently enforces the operation ID and fingerprint.
type organizationRealtimeState struct {
	seen  map[[32]byte][32]byte
	total organizationUsage
}

func (sum *organizationUsage) addEvent(event organizationUsage) error {
	for _, pair := range []struct {
		total  *int
		amount int
	}{
		{&sum.PromptTokens, event.PromptTokens}, {&sum.CompletionTokens, event.CompletionTokens},
		{&sum.CacheTokens, event.CacheTokens}, {&sum.CacheWriteTokens, event.CacheWriteTokens},
		{&sum.CacheWrite1h, event.CacheWrite1h}, {&sum.CacheWrite12h, event.CacheWrite12h},
		{&sum.ImageTokens, event.ImageTokens}, {&sum.ImageOutputTokens, event.ImageOutputTokens},
		{&sum.AudioInputTokens, event.AudioInputTokens}, {&sum.AudioOutputTokens, event.AudioOutputTokens},
		{&sum.Segments, 1},
	} {
		if pair.amount < 0 || pair.amount > math.MaxInt-*pair.total {
			return model.ErrOrganizationOperation
		}
		*pair.total += pair.amount
	}
	sum.BaseQuota += event.BaseQuota
	sum.BillingUnit = billingexpr.BillingUnitToken
	return nil
}

func organizationRealtimeCharge(ctx *gin.Context, info *relaycommon.RelayInfo, u *dto.RealtimeUsage) (quota int, err error) {
	if info == nil || info.RealtimeCommitUnknown {
		return 0, model.ErrOrganizationOperation
	}
	defer func() {
		if err != nil {
			info.RealtimeCommitUnknown = true
			organizationUsageReview(ctx, info)
		}
	}()
	id := info.OrganizationRealtimeEventID
	if strings.TrimSpace(id) == "" || u == nil {
		return 0, model.ErrOrganizationOperation
	}
	state, _ := info.OrganizationRealtimeState.(*organizationRealtimeState)
	if state == nil {
		state = &organizationRealtimeState{seen: make(map[[32]byte][32]byte)}
		info.OrganizationRealtimeState = state
	}
	data, err := common.Marshal(u)
	if err != nil {
		return 0, model.ErrOrganizationOperation
	}
	event, fingerprint := sha256.Sum256([]byte(id)), sha256.Sum256(data)
	if previous, ok := state.seen[event]; ok {
		if previous != fingerprint {
			return 0, model.ErrOrganizationConflict
		}
		return 0, nil
	}
	usage := dto.Usage{PromptTokens: u.InputTokens, CompletionTokens: u.OutputTokens, TotalTokens: u.TotalTokens,
		PromptTokensDetails: u.InputTokenDetails, CompletionTokenDetails: u.OutputTokenDetails}
	meter, quota, err := priceOrganizationUsage(ctx, info, &usage, true, true)
	if err != nil {
		return 0, err
	}
	next := state.total
	if err = next.addEvent(meter); err != nil {
		return 0, err
	}
	raw, err := meter.encode(ctx, info)
	if err != nil {
		return 0, err
	}
	if err = SegmentOrganizationUsage(info, id, quota, raw); err != nil {
		return 0, err
	}
	state.seen[event] = fingerprint
	state.total = next
	return quota, nil
}

func finishOrganizationRealtime(ctx *gin.Context, info *relaycommon.RelayInfo) {
	defer common.GetRelayTiming(ctx).RecordSettlement(time.Now())
	if info == nil {
		return
	}
	state, _ := info.OrganizationRealtimeState.(*organizationRealtimeState)
	if info.RealtimeCommitUnknown || state == nil || state.total.Segments == 0 {
		organizationUsageReview(ctx, info)
		return
	}
	info.PerformanceOutputTokens = int64(state.total.CompletionTokens)
	raw, err := state.total.encode(ctx, info)
	if err != nil || SettleOrganizationUsage(info, info.RealtimeChargedQuota, raw) != nil {
		organizationUsageReview(ctx, info)
	}
}
