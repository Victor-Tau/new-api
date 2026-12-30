package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// A numeric snapshot is sufficient to replay ordinary text usage. Never
// persist request-dependent expression inputs, headers, prompts or tools.
type retailChatPrice struct {
	Unit  float64
	Model string
	Price hosttypes.PriceData
}

func SharedRetailPrice(info *relaycommon.RelayInfo) string {
	if info.TieredBillingSnapshot != nil || len(info.PriceData.OtherRatios()) != 0 || strings.HasSuffix(info.GetBillingModelName(), "search-preview") {
		return ""
	}
	raw, err := common.Marshal(retailChatPrice{common.QuotaPerUnit, info.GetBillingModelName(), info.PriceData})
	if err != nil {
		return ""
	}
	return string(raw)
}

// RecoverChatPrice only reprices receipts that arrived after the live
// operation was lost. Anything requiring missing request state stays held.
func RecoverChatPrice(a model.SharedRelayAttempt, u *dto.Usage) (int, string, error) {
	if a.PriceSnapshot == "" || u == nil || u.TotalTokens <= 0 {
		return 0, "", model.ErrContractPrice
	}
	ctx := &gin.Context{}
	info := &relaycommon.RelayInfo{OriginModelName: a.Model, RequestId: a.RequestID, UserId: a.UserID, TokenId: a.TokenID, IsStream: a.Stream,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: a.ChannelID, ChannelType: constant.ChannelTypeOpenAI},
		RelayMode:   relayconstant.RelayModeChatCompletions, RelayFormat: types.RelayFormatOpenAI}
	switch a.Domain {
	case domain.Retail:
		var p retailChatPrice
		if common.UnmarshalJsonStr(a.PriceSnapshot, &p) != nil || p.Model == "" || p.Unit != common.QuotaPerUnit ||
			strings.HasSuffix(p.Model, "search-preview") || u.PromptTokensDetails.AudioTokens != 0 {
			return 0, "", model.ErrContractPrice
		}
		info.BillingModelName, info.PriceData = p.Model, p.Price
		summary := calculateTextQuotaSummary(ctx, info, u)
		if info.QuotaClamp != nil {
			return 0, "", model.ErrContractPrice
		}
		return summary.Quota, "", nil
	case domain.Enterprise:
		charge, err := a.PairedCharge()
		if err != nil {
			return 0, "", err
		}
		p := charge.Price
		if p.ExprString != "" || p.TaskUsageBilling || len(p.ImageRules) > 0 {
			return 0, "", model.ErrContractPrice
		}
		f := &OrganizationFunding{chargeID: a.SettlementID, requestID: a.RequestID, attempt: *charge, total: a.Reserved}
		info.BillingSource = BillingSourceOrganization
		info.Billing = &BillingSession{relayInfo: info, funding: f, preConsumedQuota: a.Reserved}
		info.OrganizationPrice = p
		meter, quota, err := priceOrganizationUsage(ctx, info, u, false, false)
		if err != nil || info.QuotaClamp != nil {
			return 0, "", model.ErrContractPrice
		}
		raw, err := meter.encode(ctx, info)
		return quota, raw, err
	}
	return 0, "", model.ErrSiteMismatch
}

func postSharedRetailUsage(info *relaycommon.RelayInfo, quota int) error {
	if _, err := model.PrepareSharedPosting(info.SharedAttemptID, model.RelaySettled, quota, ""); err != nil {
		return err
	}
	applied, err := model.PostSharedRetail(info.SharedAttemptID)
	if err != nil {
		return err
	}
	if session, ok := info.Billing.(*BillingSession); ok {
		session.mu.Lock()
		session.settled = true
		session.mu.Unlock()
	}
	if info.BillingSource == BillingSourceSubscription {
		info.SubscriptionPostDelta += applied
	}
	if quota != 0 {
		if info.BillingSource == BillingSourceSubscription {
			checkAndSendSubscriptionQuotaNotify(info)
		} else {
			checkAndSendQuotaNotify(info)
		}
	}
	return nil
}
