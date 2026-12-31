package model

import (
	"maps"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type RetailModelRow struct {
	Vendor   string   `json:"vendor"`
	VendorID int      `json:"vendor_id"`
	Model    string   `json:"model"`
	Base     *float64 `json:"base"`
	Unit     string   `json:"unit"`
	Channels []int    `json:"channels"`
}

// Reference scenario for comparison across price lists. Keep unavailable
// models visible. A zero price and a missing quote have different meanings.
func RetailMatrix(tx *gorm.DB) ([]RetailModelRow, error) {
	cat, err := ReadPermissionCatalog(tx)
	if err != nil {
		return nil, err
	}
	var channels []Channel
	if err := tx.Omit("key").Order("id").Find(&channels).Error; err != nil {
		return nil, err
	}
	choices := cat.VendorModels(channels)
	pricing, err := newContractPricing(tx)
	if err != nil {
		return nil, err
	}
	routes := map[string][]int{}
	for _, c := range channels {
		if c.Status != common.ChannelStatusEnabled || c.HasRetiredBindings() {
			continue
		}
		for _, name := range c.GetModels() {
			routes[name] = append(routes[name], c.Id)
		}
	}
	result := []RetailModelRow{}
	for _, v := range cat.Vendors {
		for _, name := range choices[v.Id] {
			row := RetailModelRow{Vendor: v.Name, VendorID: v.Id, Model: name, Unit: "token", Channels: routes[name]}
			price := ContractPrice{Model: name}
			if err := pricing.fillPricing(&price); err == nil && pricing.unit > 0 {
				var usd float64
				switch price.BillingMode {
				case billing_setting.BillingModeTieredExpr:
					raw, trace, err := billingexpr.RunExpr(price.ExprString, billingexpr.TokenParams{P: 1000, Len: 1000})
					if err == nil {
						usd = raw / 1e6
						row.Unit = string(trace.BillingUnit)
					} else {
						usd = -1
					}
				case "per_call":
					usd = price.ModelPrice
					row.Unit = "request"
				default:
					usd = price.ModelRatio * 1000 / pricing.unit
				}
				if validPriceNumber(usd) {
					row.Base = &usd
				}
			}
			result = append(result, row)
		}
	}
	return result, nil
}

type PersonalPreview struct {
	Model     string             `json:"model"`
	Groups    []string           `json:"groups"`
	ChannelID int                `json:"channel_id"`
	Base      float64            `json:"base"`
	Final     float64            `json:"final"`
	Steps     []types.RetailStep `json:"steps"`
}

// Preview only actual published routes. Different channels can apply
// different service tiers, so keep their results separate.
func (p *RetailPricing) Preview(user User, groups map[string]string, prompt, completion int, tier string) ([]PersonalPreview, error) {
	out := []PersonalPreview{}
	if len(groups) == 0 {
		return out, nil
	}
	if prompt < 0 || completion < 0 || prompt > 1000000 || completion > 1000000 || !slices.Contains([]string{"", "default", "priority", "flex"}, tier) {
		return nil, ErrOrganizationInput
	}
	pricing, err := newContractPricing(DB)
	if err != nil {
		return nil, err
	}
	var rows []AbilityWithChannel
	if err := DB.Table("abilities").Select("abilities.*, channels.type AS channel_type").Joins("JOIN channels ON channels.id=abilities.channel_id").Where("abilities.enabled AND channels.status=? AND abilities."+commonGroupCol+" IN ?", common.ChannelStatusEnabled, slices.Collect(maps.Keys(groups))).Order("model, channel_id, abilities." + commonGroupCol).Find(&rows).Error; err != nil {
		return nil, err
	}
	names := []string{}
	for _, r := range rows {
		names = append(names, r.Model)
	}
	vendors, err := ModelVendorIDs(DB, slices.Compact(names))
	if err != nil {
		return nil, err
	}
	rates := p.rates(user)
	body, err := common.Marshal(struct {
		Tier string `json:"service_tier,omitempty"`
	}{tier})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if n := len(out); n > 0 && out[n-1].Model == r.Model && out[n-1].ChannelID == r.ChannelId {
			out[n-1].Groups = append(out[n-1].Groups, r.Group)
			continue
		}
		q, err := quoteRetailRates(rates, r.Model, vendors[r.Model])
		if err != nil {
			return nil, err
		}
		route := ModelGroupRoute{Model: r.Model, ChannelID: r.ChannelId, ChannelType: r.ChannelType}
		price, err := pricing.channelPrice(ContractPrice{Schema: 1, Model: r.Model, ChannelID: r.ChannelId, ChannelType: r.ChannelType, Ratio: q.Ratio, RatioSource: "group", QuotaPerUnit: q.QuotaPerUnit, PreConsumeMultiplier: pricing.multiplier}, route)
		if err != nil {
			return nil, err
		}
		result, err := price.Settle(billingexpr.TokenParams{P: float64(prompt), Len: float64(prompt), C: float64(completion)}, billingexpr.RequestInput{Body: body})
		if err != nil || result.Clamp != nil {
			return nil, ErrContractPrice
		}
		usd := decimal.NewFromFloat(price.QuotaPerUnit)
		out = append(out, PersonalPreview{Model: r.Model, Groups: []string{r.Group}, ChannelID: r.ChannelId, Base: decimal.NewFromFloat(result.ActualQuotaBeforeGroup).Div(usd).InexactFloat64(), Final: decimal.NewFromInt(int64(result.ActualQuotaAfterGroup)).Div(usd).InexactFloat64(), Steps: q.Steps})
	}
	return out, nil
}
