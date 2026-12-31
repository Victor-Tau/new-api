package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
)

const vipTierOption = "VipTierSetting"
const emailGroupOption = "EmailGroupRules"
const topupRatioOption = "TopupGroupRatio"

type VipTier struct {
	Level     int     `json:"level"`
	Key       string  `json:"key"`
	Name      string  `json:"name"`
	MinAmount float64 `json:"min_amount"`
}

type VIPSettings struct {
	Enabled    bool      `json:"enabled"`
	WindowDays int       `json:"window_days"`
	Tiers      []VipTier `json:"tiers"`
	version    string
}

var defaultVIPSettings = VIPSettings{
	Enabled:    true,
	WindowDays: 365,
	Tiers: []VipTier{
		{0, "VIP0", "入门", 0},
		{1, "VIP1", "青铜", 500},
		{2, "VIP2", "白银", 2000},
		{3, "VIP3", "黄金", 5000},
		{4, "VIP4", "铂金", 20000},
		{5, "VIP5", "钻石", 50000},
	},
}

type EmailGroupRule struct {
	Suffix string `json:"suffix"`
	Group  string `json:"group"`
}

type EmailGroupSettings struct {
	Enabled     bool             `json:"enabled"`
	ApplyOnBind bool             `json:"apply_on_bind"`
	Rules       []EmailGroupRule `json:"rules"`
}

var defaultEmailGroupSettings = EmailGroupSettings{Enabled: true, ApplyOnBind: true, Rules: []EmailGroupRule{}}
var vipSettings atomic.Pointer[VIPSettings]
var emailGroupSettings atomic.Pointer[EmailGroupSettings]

func init() {
	defaultVIPSettings.version = vipSettingsVersion(defaultVIPSettings)
	vipSettings.Store(&defaultVIPSettings)
	emailGroupSettings.Store(&defaultEmailGroupSettings)
}

func CurrentVIPSettings() VIPSettings {
	return *vipSettings.Load()
}

func vipSettingsVersion(settings VIPSettings) string {
	data, _ := common.Marshal(settings)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func parseVIPSettings(raw string) (VIPSettings, error) {
	var settings VIPSettings
	if err := common.UnmarshalJsonStr(raw, &settings); err != nil {
		return settings, err
	}
	if settings.WindowDays <= 0 || int64(settings.WindowDays) > math.MaxInt32 ||
		len(settings.Tiers) != common.MaxVIPLevel+1 {
		return settings, common.NewMessage("VIP settings require a positive window and six tiers")
	}
	for level, tier := range settings.Tiers {
		if tier.Level != level || tier.Key != common.ComposeUserGroup(level, "") ||
			strings.TrimSpace(tier.Name) == "" || math.IsNaN(tier.MinAmount) || math.IsInf(tier.MinAmount, 0) ||
			(level == 0 && tier.MinAmount != 0) || (level > 0 && tier.MinAmount <= settings.Tiers[level-1].MinAmount) {
			return settings, common.NewMessage("VIP tiers must have valid names and strictly increasing thresholds starting at zero")
		}
	}
	settings.version = vipSettingsVersion(settings)
	return settings, nil
}

func parseEmailGroupSettings(raw string, requireGroups bool) (EmailGroupSettings, error) {
	var settings EmailGroupSettings
	if err := common.UnmarshalJsonStr(raw, &settings); err != nil {
		return settings, err
	}
	if strings.TrimSpace(raw) == "null" {
		return settings, common.NewMessage("Email group rules must be an object")
	}
	seen := make(map[string]bool)
	for i, rule := range settings.Rules {
		suffix := strings.ToLower(strings.TrimSpace(rule.Suffix))
		group := strings.TrimSpace(rule.Group)
		if suffix == "" || strings.HasPrefix(suffix, ".") || strings.ContainsAny(suffix, "@ /\\\t\r\n") ||
			seen[suffix] || group == "" || group == "default" || group == "vip" || group == "svip" ||
			len([]rune(group)) > 64 || len([]rune(common.ComposeUserGroup(0, emailDiscountGroup(group)))) > 64 ||
			(requireGroups && !retailPricing.Load().hasDiscount(group) && !ratio_setting.ContainsGroupRatio(group)) {
			return settings, common.NewMessage("Invalid email domain or discount group")
		}
		seen[suffix] = true
		settings.Rules[i] = EmailGroupRule{Suffix: suffix, Group: group}
	}
	return settings, nil
}

type VIPOptionUpdate struct {
	Tiers       VIPSettings        `json:"vip_tier_setting"`
	EmailGroups EmailGroupSettings `json:"email_group_rules"`
	TierRatios  map[string]float64 `json:"topup_ratios"`
}

func SaveVIPOptions(request VIPOptionUpdate) error {
	tierJSON, err := common.Marshal(request.Tiers)
	if err != nil {
		return err
	}
	if _, err = parseVIPSettings(string(tierJSON)); err != nil {
		return err
	}
	emailJSON, err := common.Marshal(request.EmailGroups)
	if err != nil {
		return err
	}
	if _, err = parseEmailGroupSettings(string(emailJSON), true); err != nil {
		return err
	}
	for key, ratio := range request.TierRatios {
		level, special, ok := common.SplitUserGroup(key)
		if !ok || special != "" || key != common.ComposeUserGroup(level, "") ||
			ratio <= 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
			return common.NewMessage("Invalid VIP top-up ratio")
		}
	}
	if request.TierRatios != nil && len(request.TierRatios) != common.MaxVIPLevel+1 {
		return common.NewMessage("A top-up ratio is required for each VIP tier")
	}

	// Serialize with option reloads so a local reload cannot publish an older
	// snapshot after this save, and merge against the locked database row.
	requestPolicyOptionMutex.Lock()
	defer requestPolicyOptionMutex.Unlock()
	values := map[string]string{vipTierOption: string(tierJSON), emailGroupOption: string(emailJSON)}
	// New clients manage top-up discounts separately. A stale tier form
	// must never write back a previous checkout policy.
	if request.TierRatios == nil {
		return UpdateOptionsBulk(values)
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		var option Option
		err := lockForUpdate(tx).Where(commonKeyCol+" = ?", topupRatioOption).Take(&option).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			option.Value = common.TopupGroupRatio2JSONString()
		} else if err != nil {
			return err
		}
		ratios, err := common.ParseTopupGroupRatios(option.Value)
		if err != nil {
			return err
		}
		for key, ratio := range request.TierRatios {
			ratios[key] = ratio
		}
		data, err := common.Marshal(ratios)
		if err != nil {
			return err
		}
		values[topupRatioOption] = string(data)
		for _, key := range []string{topupRatioOption, vipTierOption, emailGroupOption} {
			if err := tx.Save(&Option{Key: key, Value: values[key]}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, key := range []string{topupRatioOption, vipTierOption, emailGroupOption} {
		if err := updateOptionMap(key, values[key]); err != nil {
			return err
		}
	}
	return nil
}

// TopUpDiscountOption writes existing payment keys as one transaction. It is
// a command, not an additional source of prices for existing checkout orders.
const TopUpDiscountOption = "TopUpDiscounts"

func saveTopUpDiscounts(raw string) error {
	var request struct {
		Stack     *bool              `json:"stack"`
		Ratios    map[string]float64 `json:"ratios"`
		Options   []int              `json:"options"`
		Discounts map[int]float64    `json:"discounts"`
	}
	invalid := common.NewMessage("Invalid parameters")
	if common.DecodeStrictJSON(strings.NewReader(raw), &request) != nil || request.Stack == nil || request.Ratios == nil || request.Options == nil || request.Discounts == nil {
		return invalid
	}
	for key, rate := range request.Ratios {
		if strings.TrimSpace(key) == "" || rate < 0 || math.IsInf(rate, 0) {
			return invalid
		}
	}
	for _, amount := range request.Options {
		if amount <= 0 {
			return invalid
		}
	}
	for amount, discount := range request.Discounts {
		if amount <= 0 || !(discount > 0 && discount <= 1) {
			return invalid
		}
	}
	values := map[string]string{}
	for key, value := range map[string]any{
		topupRatioOption:                  request.Ratios,
		"payment_setting.amount_options":  request.Options,
		"payment_setting.amount_discount": request.Discounts,
		"payment_setting.stack_discounts": *request.Stack,
	} {
		data, err := common.Marshal(value)
		if err != nil {
			return err
		}
		values[key] = string(data)
	}
	requestPolicyOptionMutex.Lock()
	defer requestPolicyOptionMutex.Unlock()
	return UpdateOptionsBulk(values)
}
