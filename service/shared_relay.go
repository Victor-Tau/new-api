package service

import (
	"math"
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
	"github.com/shopspring/decimal"
)

// A numeric snapshot is sufficient to replay ordinary text usage. Never
// persist request-dependent expression inputs, headers, prompts or tools.
type retailChatPrice struct {
	ClientIP string `json:"client_ip,omitempty"`
	Unit     float64
	Model    string
	Price    hosttypes.PriceData
}

func SharedRetailPrice(info *relaycommon.RelayInfo, clientIP string) string {
	// This snapshot stays at the paying site. Do not send client identity
	// to the executor or keep any inputs needed to replay an expression.
	p := retailChatPrice{ClientIP: clientIP, Unit: common.QuotaPerUnit}
	if info.RelayMode == relayconstant.RelayModeChatCompletions && info.ChannelType == constant.ChannelTypeOpenAI && info.TieredBillingSnapshot == nil && len(info.PriceData.OtherRatios()) == 0 && !strings.HasSuffix(info.GetBillingModelName(), "search-preview") {
		p.Model, p.Price = info.GetBillingModelName(), info.PriceData
	}
	raw, err := common.Marshal(p)
	if err != nil {
		return ""
	}
	return string(raw)
}

func recoveredChatInfo(a model.SharedRelayAttempt) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{OriginModelName: a.Model, RequestId: a.RequestID, UserId: a.UserID, TokenId: a.TokenID, IsStream: a.Stream,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: a.ChannelID, ChannelType: constant.ChannelTypeOpenAI},
		RelayMode:   relayconstant.RelayModeChatCompletions, RelayFormat: types.RelayFormatOpenAI}
}

func (p retailChatPrice) recover(a model.SharedRelayAttempt, u *dto.Usage) (textQuotaSummary, error) {
	if p.Model == "" || p.Unit != common.QuotaPerUnit || strings.HasSuffix(p.Model, "search-preview") || u == nil || u.TotalTokens <= 0 || u.PromptTokensDetails.AudioTokens != 0 {
		return textQuotaSummary{}, model.ErrContractPrice
	}
	info := recoveredChatInfo(a)
	info.BillingModelName, info.PriceData = p.Model, p.Price
	summary := calculateTextQuotaSummary(&gin.Context{}, info, u)
	if info.QuotaClamp != nil {
		return textQuotaSummary{}, model.ErrContractPrice
	}
	return summary, nil
}

// RecoverRetailLog restores only facts supported by the original snapshot.
// The debit comes from the committed posting, never a second settlement.
func RecoverRetailLog(a model.SharedRelayAttempt, usage *dto.Usage, row *model.Log) {
	other := model.NewLogOther()
	other.SetAdmin("recovered", true)
	var p retailChatPrice
	if common.UnmarshalJsonStr(a.PriceSnapshot, &p) == nil {
		row.Ip = p.ClientIP
		if p.Unit > 0 && !math.IsInf(p.Unit, 0) {
			other.SetPublic("charged_usd", decimal.NewFromInt(int64(a.ActualQuota)).Div(decimal.NewFromFloat(p.Unit)).String())
			if summary, err := p.recover(a, usage); err == nil && summary.Quota == a.ActualQuota {
				quote := p.Price.GroupRatioInfo.Retail
				if quote == nil {
					// An older version could save a numeric price without retail groups.
					other.SetPublic("base_usd", summary.BaseQuota.Div(decimal.NewFromFloat(p.Unit)).String())
				} else {
					other.RecordRetailAmounts(quote, summary.BaseQuota, a.ActualQuota)
				}
			}
		}
	}
	row.Other = other.JSONString()
}

// RecoverChatPrice only reprices receipts that arrived after the live
// operation was lost. Anything requiring missing request state stays held.
func RecoverChatPrice(a model.SharedRelayAttempt, u *dto.Usage) (int, string, error) {
	if a.PriceSnapshot == "" || u == nil || u.TotalTokens <= 0 {
		return 0, "", model.ErrContractPrice
	}
	switch a.Domain {
	case domain.Retail:
		var p retailChatPrice
		if common.UnmarshalJsonStr(a.PriceSnapshot, &p) != nil {
			return 0, "", model.ErrContractPrice
		}
		summary, err := p.recover(a, u)
		return summary.Quota, "", err
	case domain.Enterprise:
		ctx := &gin.Context{}
		info := recoveredChatInfo(a)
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
		if a.Meter != "" {
			var initial struct {
				ClientIP string `json:"client_ip"`
			}
			if common.UnmarshalJsonStr(a.Meter, &initial) != nil {
				return 0, "", model.ErrContractPrice
			}
			meter.ClientIP = initial.ClientIP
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
