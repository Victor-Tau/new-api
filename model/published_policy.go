package model

import (
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A projection deliberately excludes site credentials, payment policy, passkey
// origins, tenant grants and every option that has not opted into publication.
func PublishedOptions(db *gorm.DB, retail bool) ([]Option, error) {
	keys := make([]string, 0, len(modelPricingOptionKeys)+2)
	keys = append(keys, modelPricingOptionKeys...)
	if retail {
		keys = append(keys, "RegisterEnabled", "PasswordRegisterEnabled")
	}
	var options []Option
	err := db.Where(commonKeyCol+" IN ?", keys).Order(commonKeyCol).Find(&options).Error
	return options, err
}

// Validate pricing as one draft. A mode and its expression can change together.
func ValidatePublishedOptions(options []Option, retail bool, generation *jsplugin.RoutingGeneration) error {
	values := make(map[string]map[string]any)
	names := map[string]bool{}
	seen := map[string]bool{}
	for _, opt := range options {
		if seen[opt.Key] {
			return ErrOrganizationInput
		}
		seen[opt.Key] = true
		if retail && (opt.Key == "RegisterEnabled" || opt.Key == "PasswordRegisterEnabled") {
			if opt.Value != "true" && opt.Value != "false" {
				return ErrOrganizationInput
			}
			continue
		}
		if !IsModelPricingOption(opt.Key) {
			return ErrOrganizationInput
		}
		var entries map[string]any
		if common.UnmarshalJsonStr(opt.Value, &entries) != nil || entries == nil {
			return ErrOrganizationInput
		}
		for name := range entries {
			if opt.Key == billing_setting.PluginBillingExprOption {
				_, modelName, ok := billing_setting.SplitPluginBillingExprKey(name)
				if !ok {
					return ErrOrganizationInput
				}
				name = modelName
			}
			names[name] = true
		}
		values[opt.Key] = entries
	}
	for name := range names {
		if err := validatePricingForGeneration(name, modelPricingValues(values, name), generation); err != nil {
			return err
		}
	}
	return nil
}

// CompletePublishedOptions restores the built-in value when rolling back to
// a release predating an override. It never inherits a newer local value.
func CompletePublishedOptions(options []Option, retail bool, generation *jsplugin.RoutingGeneration) ([]Option, error) {
	if err := ValidatePublishedOptions(options, retail, generation); err != nil {
		return nil, err
	}
	present := map[string]bool{}
	for _, o := range options {
		present[o.Key] = true
	}
	full := append([]Option(nil), options...)
	defaults := defaultPricingMaps()
	for _, key := range modelPricingOptionKeys {
		if present[key] {
			continue
		}
		raw, err := common.Marshal(defaults[key])
		if err != nil {
			return nil, err
		}
		full = append(full, Option{Key: key, Value: string(raw)})
	}
	if retail {
		for _, key := range []string{"RegisterEnabled", "PasswordRegisterEnabled"} {
			if !present[key] {
				full = append(full, Option{Key: key, Value: "true"})
			}
		}
	}
	return full, nil
}

func ApplyPublishedOptions(options []Option) error {
	for _, opt := range options {
		if err := updateOptionMap(opt.Key, opt.Value); err != nil {
			return err
		}
	}
	InvalidatePricingCache()
	ratio_setting.InvalidateExposedDataCache()
	return nil
}

// Replace only the platform-owned projection. Keep historical channel rows
// disabled and preserve local usage counters, contracts and locked prices.
func InstallPublishedPolicy(tx *gorm.DB, channels []Channel, groups []ModelGroupSpec, options []Option, retail bool, generation *jsplugin.RoutingGeneration, catalog *PermissionCatalog) error {
	if err := ValidatePublishedOptions(options, retail, generation); err != nil {
		return err
	}
	for _, opt := range options {
		if err := tx.Save(&opt).Error; err != nil {
			return err
		}
	}
	if err := catalog.checkMembership(groups, channels); err != nil {
		return err
	}
	if err := catalog.Install(tx); err != nil {
		return err
	}
	var legacy []Ability
	if retail && catalog != nil {
		if err := tx.Where("enabled = ?", true).Find(&legacy).Error; err != nil {
			return err
		}
	} else if err := tx.Where("channel_id > 0").Delete(&Ability{}).Error; err != nil {
		return err
	}
	if err := tx.Model(&Channel{}).Where("id > 0").Update("status", common.ChannelStatusManuallyDisabled).Error; err != nil {
		return err
	}
	for i := range channels {
		c := &channels[i]
		if c.Id <= 0 || c.Key != "" || c.Status != common.ChannelStatusEnabled {
			return ErrOrganizationInput
		}
		c.Name = "channel-" + strconv.Itoa(c.Id)
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoUpdates: clause.AssignmentColumns([]string{"type", "name", "status", "models", "group", "priority", "weight", "model_mapping", "published_variant", "setting", "settings"})}).Create(c).Error; err != nil {
			return err
		}
		if retail && catalog != nil {
			continue
		}
		if err := c.AddAbilities(tx); err != nil {
			return err
		}
	}
	if retail {
		if catalog == nil {
			return nil
		}
		return InstallRetailAbilities(tx, channels, groups, legacy, catalog, generation)
	}
	if catalog != nil {
		// Freeze the old inherited coefficient in the owning contract. Locked
		// executable snapshots, explicit overrides and mode stay untouched.
		if err := persistInheritedContractRatios(tx); err != nil {
			return err
		}
	}
	ids := map[int]bool{}
	for i := range groups {
		g := &groups[i]
		if catalog != nil {
			g.BaseRatio = 1
		}
		if g.ID <= 0 || ids[g.ID] || g.Version <= 0 || normalizeModelGroup(g) != nil {
			return ErrOrganizationInput
		}
		ids[g.ID] = true
		var previous ModelGroup
		result := tx.Where("id = ?", g.ID).Limit(1).Find(&previous)
		if result.Error != nil {
			return result.Error
		}
		if previous.ID != 0 && previous.Code != g.Code {
			return ErrModelGroupConflict
		}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoUpdates: clause.AssignmentColumns([]string{"name", "enabled", "base_ratio", "version"})}).Create(&g.ModelGroup).Error; err != nil {
			return err
		}
		if err := replaceGroupMembers(tx, g); err != nil {
			return err
		}
	}
	var references []int
	if err := tx.Model(&ContractGroup{}).Distinct("model_group_id").Pluck("model_group_id", &references).Error; err != nil {
		return err
	}
	for _, id := range references {
		if !ids[id] {
			return ErrContractConflict
		}
	}
	var retained []int
	for id := range ids {
		retained = append(retained, id)
	}
	q := tx.Model(&ModelGroup{}).Where("id > 0")
	if len(retained) > 0 {
		q = q.Where("id NOT IN ?", retained)
	}
	return q.Update("enabled", false).Error
}

// ApplySiteSettings is startup-only. Scope even file-based overrides so a
// mounted settings file cannot bypass publication or change a browser origin.
func ApplySiteSettings(values map[string]string, retail bool) error {
	for k, v := range values {
		if _, ok := common.OptionMap[k]; !ok {
			return ErrOrganizationInput
		}
		switch k {
		case "EmailProvider", "ResendApiKey", "ResendFrom", "SMTPServer", "SMTPFrom", "SMTPPort", "SMTPAccount", "SMTPToken", "SMTPSSLEnabled", "SMTPStartTLSEnabled", "TurnstileCheckEnabled", "TurnstileSecretKey", "TurnstileSiteKey":
		default:
			if !retail {
				return ErrOrganizationInput
			}
			switch k {
			case "EmailVerificationEnabled", "EmailDomainWhitelist", "EmailDomainRestrictionEnabled", "EmailAliasRestrictionEnabled", "PayAddress", "PayMethods", "EpayId", "EpayKey", "Price", "MinTopUp", "TopupGroupRatio", "GroupRatio", "GroupGroupRatio", "GitHubOAuthEnabled", "GitHubClientId", "GitHubClientSecret", "StripeApiSecret", "StripeWebhookSecret", "StripePriceId", "StripeUnitPrice", "StripeMinTopUp", "StripePromotionCodesEnabled", "CreemApiKey", "CreemProducts", "CreemWebhookSecret":
			default:
				return ErrOrganizationInput
			}
		}
		if k != "EmailProvider" && k != "ResendApiKey" && k != "ResendFrom" {
			if err := validateOptionValue(k, v); err != nil {
				return err
			}
		}
	}
	for _, k := range []string{"ResendApiKey", "ResendFrom", "EmailProvider"} {
		if v, ok := values[k]; ok {
			if err := validateOptionValue(k, v); err != nil {
				return err
			}
			if err := updateOptionMap(k, v); err != nil {
				return err
			}
			delete(values, k)
		}
	}
	for k, v := range values {
		if err := updateOptionMap(k, v); err != nil {
			return err
		}
	}
	return nil
}

// SaveRouteDraft never persists a credential. Status changes have a separate
// permission and no impact on serving routes until the policy is published.
func SaveRouteDraft(id int, edit func(Channel) (Channel, error)) (*Channel, error) {
	var row Channel
	err := DB.Transaction(func(tx *gorm.DB) error {
		var old Channel
		if id > 0 {
			if err := lockForUpdate(tx).First(&old, id).Error; err != nil {
				return err
			}
		}
		next, err := edit(old)
		if err != nil {
			return err
		}
		if next.Key != "" || id < 0 {
			return ErrOrganizationInput
		}
		// Only draft fields may be supplied. Never persist test statistics,
		// balances, operational state or a client-supplied identity.
		row = Channel{Id: id, Name: next.Name, Type: next.Type, BaseURL: next.BaseURL, OpenAIOrganization: next.OpenAIOrganization,
			Models: next.Models, Group: next.Group, ModelMapping: next.ModelMapping, Priority: next.Priority, Weight: next.Weight,
			Tag: next.Tag, Remark: next.Remark, TestModel: next.TestModel, AutoBan: next.AutoBan, Other: next.Other, Setting: next.Setting,
			OtherSettings: next.OtherSettings, ParamOverride: next.ParamOverride, HeaderOverride: next.HeaderOverride,
			StatusCodeMapping: next.StatusCodeMapping, ChannelInfo: ChannelInfo{IsMultiKey: next.ChannelInfo.IsMultiKey, MultiKeyMode: next.ChannelInfo.MultiKeyMode}}
		if id == 0 {
			row.CreatedTime = common.GetTimestamp()
			row.Status = common.ChannelStatusEnabled
			if next.Status == common.ChannelStatusManuallyDisabled {
				row.Status = next.Status
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			return row.AddAbilities(tx)
		}
		row.Status = old.Status
		row.ChannelInfo = old.ChannelInfo
		row.ChannelInfo.MultiKeyMode = next.ChannelInfo.MultiKeyMode
		if err := tx.Model(&old).Select("Type", "Name", "BaseURL", "OpenAIOrganization", "Group", "Models", "ModelMapping", "Priority", "Weight",
			"Tag", "Remark", "TestModel", "AutoBan", "Other", "Setting", "OtherSettings", "ParamOverride", "HeaderOverride", "StatusCodeMapping", "ChannelInfo").Updates(&row).Error; err != nil {
			return err
		}
		return row.UpdateAbilities(tx)
	})
	return &row, err
}
