package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/modelmapping"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	kitreasoning "github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/reasoning"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var ErrContractPrice = errors.New("contract price unavailable")

// ContractPrice is self-contained. Its digest covers the effective prices,
// channel variant and unit conversions, including explicit zero coefficients.
// No credentials or full channel settings may be encoded in this structure.
type ContractPrice struct {
	Schema                int                  `json:"schema"`
	Revision              string               `json:"revision"`
	Model                 string               `json:"model"`
	BillingModel          string               `json:"billing_model"`
	ChannelID             int                  `json:"channel_id"`
	ChannelType           int                  `json:"channel_type"`
	Variant               string               `json:"variant"`
	PluginKey             string               `json:"plugin_key,omitempty"`
	TaskUsageBilling      bool                 `json:"task_usage_billing"`
	Ratio                 float64              `json:"ratio"`
	RatioSource           string               `json:"ratio_source"`
	BillingMode           string               `json:"billing_mode"`
	QuotaPerUnit          float64              `json:"quota_per_unit"`
	PreConsumeMultiplier  float64              `json:"pre_consume_multiplier"`
	ExprString            string               `json:"expression,omitempty"`
	ExprVersion           int                  `json:"expression_version,omitempty"`
	ModelPrice            float64              `json:"model_price"`
	ModelRatio            float64              `json:"model_ratio"`
	CompletionRatio       float64              `json:"completion_ratio"`
	CacheRatio            float64              `json:"cache_ratio"`
	CreateCacheRatio      float64              `json:"create_cache_ratio"`
	CacheCreation1hRatio  float64              `json:"cache_creation_1h_ratio"`
	CacheCreation12hRatio float64              `json:"cache_creation_12h_ratio"`
	ImageRatio            float64              `json:"image_ratio"`
	AudioRatio            float64              `json:"audio_ratio"`
	AudioCompletionRatio  float64              `json:"audio_completion_ratio"`
	AudioInputPrice       float64              `json:"audio_input_price"`
	ServiceTierOverride   *string              `json:"service_tier_override,omitempty"`
	ImageRules            []LegacyPricingRule  `json:"image_rules,omitempty"`
	Tools                 []ContractToolPrice  `json:"tools"`
	UsageFields           []ContractUsageField `json:"usage_fields,omitempty"`
}

type ContractToolPrice struct {
	Name             string  `json:"name"`
	PricePerThousand float64 `json:"price_per_thousand"`
}

type ContractUsageField struct {
	Name string   `json:"name"`
	Type string   `json:"type,omitempty"`
	Unit string   `json:"unit,omitempty"`
	Enum []string `json:"enum,omitempty"`
}

type contractPricing struct {
	generation       *jsplugin.RoutingGeneration
	db               *gorm.DB
	values           map[string]map[string]any
	channels         map[int]Channel
	unit, multiplier float64
	tools            func(string) map[string]float64
}

func newContractPricing(db *gorm.DB) (*contractPricing, error) {
	values, _, duplicates, err := readModelPricingMaps(db)
	if err != nil {
		return nil, err
	}
	if len(duplicates) != 0 {
		return nil, ErrContractPrice
	}
	p := &contractPricing{db: db, values: values, channels: make(map[int]Channel)}
	p.unit = common.QuotaPerUnit
	p.multiplier, err = operation_setting.InputPreConsumeMultiplier()
	if err != nil {
		return nil, ErrContractPrice
	}
	var options []Option
	if err := db.Where(commonKeyCol+" IN ?", []string{"QuotaPerUnit", "quota_setting.pre_consume_multiplier", operation_setting.ToolPriceOptionKey}).Find(&options).Error; err != nil {
		return nil, err
	}
	toolPrices := "{}"
	for _, option := range options {
		switch option.Key {
		case "QuotaPerUnit":
			p.unit, err = strconv.ParseFloat(option.Value, 64)
		case "quota_setting.pre_consume_multiplier":
			p.multiplier, err = strconv.ParseFloat(option.Value, 64)
		case operation_setting.ToolPriceOptionKey:
			toolPrices = option.Value
		}
		if err != nil {
			return nil, ErrContractPrice
		}
	}
	p.tools, err = operation_setting.SnapshotToolPrices(toolPrices)
	if err != nil {
		return nil, ErrContractPrice
	}
	return p, nil
}

func (p *contractPricing) quote(group ModelGroup, terms ContractGroup, override *ContractModelOverride, route ModelGroupRoute) (ContractPrice, error) {
	if !group.Enabled || !terms.Enabled || terms.ModelGroupID != group.ID || group.ID <= 0 {
		return ContractPrice{}, ErrContractPrice
	}
	price := ContractPrice{Schema: 1, Model: route.Model, ChannelID: route.ChannelID, ChannelType: route.ChannelType,
		Ratio: group.BaseRatio, RatioSource: "group", QuotaPerUnit: p.unit, PreConsumeMultiplier: p.multiplier}
	if terms.Ratio != nil {
		price.Ratio, price.RatioSource = *terms.Ratio, "contract"
	}
	if override != nil {
		if !override.Enabled || override.Model != route.Model || override.ModelGroupID != group.ID || override.ContractID != terms.ContractID {
			return ContractPrice{}, ErrContractPrice
		}
		if override.Ratio != nil {
			price.Ratio, price.RatioSource = *override.Ratio, "model"
		}
	}
	ch, ok := p.channels[route.ChannelID]
	if !ok {
		if err := p.db.Select("id", "type", "models", "setting", "settings", "model_mapping", "base_url", "published_variant").Where("id = ? AND status = ?", route.ChannelID, common.ChannelStatusEnabled).Take(&ch).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ContractPrice{}, ErrContractPrice
			}
			return ContractPrice{}, err
		}
		p.channels[ch.Id] = ch
	}
	if ch.Type != route.ChannelType || !slices.Contains(ch.GetModels(), route.Model) {
		return ContractPrice{}, ErrContractPrice
	}
	price.Variant = contractChannelVariant(ch)
	mapping, err := modelmapping.Parse(ch.GetModelMapping())
	if err != nil {
		return ContractPrice{}, ErrContractPrice
	}
	mapped, err := modelmapping.Resolve(mapping, route.Model)
	if err != nil {
		return ContractPrice{}, ErrContractPrice
	}
	var other struct {
		Tier *dto.ForcedServiceTier `json:"force_service_tier"`
	}
	if ch.OtherSettings != "" && common.UnmarshalJsonStr(ch.OtherSettings, &other) != nil {
		return ContractPrice{}, ErrContractPrice
	}
	if tier := other.Tier; tier != nil {
		if tier.Validate() != nil {
			return ContractPrice{}, ErrContractPrice
		}
		if tier.Models == nil || slices.Contains(tier.Models, "*") || slices.Contains(tier.Models, mapped) || slices.Contains(tier.Models, reasoning.BaseModelName(mapped)) {
			value := tier.Value
			if tier.Billing == "free" {
				value = ""
			}
			price.ServiceTierOverride = &value
		}
	}
	if err := p.fillPricing(&price, ch, mapped); err != nil {
		return ContractPrice{}, err
	}
	tools := p.tools(price.BillingModel)
	for _, key := range slices.Sorted(maps.Keys(tools)) {
		price.Tools = append(price.Tools, ContractToolPrice{Name: key, PricePerThousand: tools[key]})
	}
	price.Revision = price.digest()
	return price, price.Validate()
}

func (p *contractPricing) billingName(model string) string {
	var names []string
	if !kitreasoning.ParseModelModifiers(model).HasModifiers() {
		names = append(names, model)
	}
	names = append(names, reasoning.CanonicalBillingModelNames(model)...)
	base := reasoning.BaseModelName(model)
	if deepSeekBase, _, _, ok := kitreasoning.ParseDeepSeekV4ThinkingSuffix(base); ok && !model_setting.ShouldPreserveThinkingSuffix(base) {
		names = append(names, deepSeekBase)
	}
	names = append(names, base)
	for _, name := range names {
		key := ratio_setting.FormatMatchingModelName(name)
		_, fixed := p.values["ModelPrice"][key]
		_, ratio := p.values["ModelRatio"][key]
		_, builtin := billing_setting.GetBuiltinBillingExpr(name)
		if fixed || ratio || builtin || p.values["billing_setting.billing_mode"][name] != nil {
			return name
		}
	}
	return model
}

func (p *contractPricing) fillPricing(price *ContractPrice, ch Channel, mapped string) error {
	name := p.billingName(price.Model)
	price.BillingModel = name
	effective := effectiveModelPricing(p.values, name)
	mode := effective["billing_setting.billing_mode"]
	if mode != nil && mode != billing_setting.BillingModeRatio && mode != billing_setting.BillingModeTieredExpr {
		return ErrContractPrice
	}
	if mode == billing_setting.BillingModeTieredExpr {
		price.ExprString, _ = effective["billing_setting.billing_expr"].(string)
	}
	if ch.Type == constant.ChannelTypeTaskPlugin || ch.Type == constant.ChannelTypeNewAPI {
		if err := p.providerPricing(price, ch, mapped); err != nil {
			return err
		}
	}
	if price.ExprString != "" || mode == billing_setting.BillingModeTieredExpr {
		price.BillingMode = billing_setting.BillingModeTieredExpr
		price.ExprVersion = billingexpr.ExprVersion(price.ExprString)
		if price.TaskUsageBilling {
			price.PreConsumeMultiplier = 1
		}
		return nil
	}
	if v, ok := effective["ModelPrice"]; ok {
		amount, valid := v.(float64)
		if !valid {
			return ErrContractPrice
		}
		price.BillingMode, price.ModelPrice = "per_call", amount
		price.ImageRules = legacyDallePricingRules(price.Model)
		return nil
	}
	// Self-use fallback and a user's willingness to accept unset prices must
	// never establish the base price of an enterprise contract.
	if _, ok := p.values["ModelRatio"][ratio_setting.FormatMatchingModelName(name)]; !ok {
		return ErrContractPrice
	}
	price.BillingMode = billing_setting.BillingModeRatio
	price.AudioRatio, price.AudioCompletionRatio = 1, 1
	for key, target := range map[string]*float64{
		"ModelRatio": &price.ModelRatio, "CompletionRatio": &price.CompletionRatio,
		"CacheRatio": &price.CacheRatio, "CreateCacheRatio": &price.CreateCacheRatio,
		"ImageRatio": &price.ImageRatio, "AudioRatio": &price.AudioRatio, "AudioCompletionRatio": &price.AudioCompletionRatio,
	} {
		raw, ok := effective[key]
		if !ok && (key == "AudioRatio" || key == "AudioCompletionRatio") {
			continue
		}
		value, ok := raw.(float64)
		if !ok {
			return ErrContractPrice
		}
		*target = value
	}
	price.CacheCreation1hRatio = price.CreateCacheRatio * types.ClaudeCacheCreation1hMultiplier
	price.CacheCreation12hRatio = price.CreateCacheRatio * types.OpenAICacheCreation12hMultiplier
	price.AudioInputPrice = operation_setting.GetGeminiInputAudioPricePerMillionTokens(name)
	return nil
}

// Resolve a single provider variant before publishing a price. A channel that
// could execute several different billing providers has no unambiguous quote.
func (p *contractPricing) providerPricing(price *ContractPrice, channel Channel, mapped string) error {
	var config dto.ChannelSettings
	if channel.Setting != nil && *channel.Setting != "" && common.UnmarshalJsonStr(*channel.Setting, &config) != nil {
		return ErrContractPrice
	}
	generation := p.generation
	if generation == nil {
		generation = jsplugin.DefaultRegistry.Generation()
	}
	overrides := p.values[billing_setting.PluginBillingExprOption]
	for _, key := range config.TaskPluginBindings() {
		plugin, ok := generation.Get(key)
		if !ok {
			return ErrContractPrice
		}
		if !slices.Contains(plugin.Meta.Models, price.Model) && !slices.Contains(plugin.Meta.Models, mapped) {
			continue
		}
		if price.PluginKey != "" {
			return ErrContractPrice
		}
		price.PluginKey = key
		raw, overridden := overrides[billing_setting.PluginBillingExprKey(key, price.Model)]
		if !overridden {
			raw, overridden = overrides[billing_setting.PluginBillingExprKey(key, mapped)]
		}
		if overridden {
			price.ExprString, _ = raw.(string)
			if price.ExprString == "" {
				return ErrContractPrice
			}
		} else if price.ExprString == "" && mapped != price.Model {
			fallback := effectiveModelPricing(p.values, mapped)
			if fallback["billing_setting.billing_mode"] == billing_setting.BillingModeTieredExpr {
				price.ExprString, _ = fallback["billing_setting.billing_expr"].(string)
				if price.ExprString == "" {
					return ErrContractPrice
				}
				price.BillingModel = mapped
			}
		}
		if price.ExprString == "" {
			continue
		}
		if !billing_setting.TaskPriceExpr(price.ExprString, overridden, plugin.Meta.RelaysModel(price.Model)) {
			if overridden || !plugin.Meta.RelaysModel(price.Model) {
				return ErrContractPrice
			}
			continue
		}
		schema, _ := plugin.Meta.UsageForModels(mapped, price.Model)
		if !billing_setting.TaskExprCompatible(price.ExprString, schema) {
			return ErrContractPrice
		}
		price.TaskUsageBilling = true
		for _, name := range slices.Sorted(maps.Keys(schema)) {
			field := schema[name]
			price.UsageFields = append(price.UsageFields, ContractUsageField{Name: name, Unit: field.Unit, Type: field.Type, Enum: slices.Clone(field.Enum)})
		}
	}
	if channel.Type == constant.ChannelTypeTaskPlugin && price.PluginKey == "" {
		return ErrContractPrice
	}
	return nil
}

// Do not persist the endpoint or channel settings. Reconfiguring them may
// change the executing provider or its request rules, unlike rotating a key.
func contractChannelVariant(channel Channel) string {
	if domain.Current() == domain.Enterprise && channel.PublishedVariant != "" {
		return channel.PublishedVariant
	}
	return ChannelVariantDigest(channel)
}

func ChannelVariantDigest(channel Channel) string {
	raw, err := common.Marshal([]any{channel.BaseURL, channel.ModelMapping, channel.Setting, channel.OtherSettings})
	if err != nil {
		return ""
	}
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:])
}

func (p ContractPrice) MatchesChannel(channel Channel) bool {
	return p.ChannelID == channel.Id && p.ChannelType == channel.Type && p.Variant != "" && p.Variant == contractChannelVariant(channel)
}

func (p ContractPrice) digest() string {
	p.Revision = ""
	data, err := common.Marshal(p)
	if err != nil {
		return ""
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func validPriceNumber(v float64) bool {
	return v >= 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}

func (p ContractPrice) Validate() error {
	if p.Schema != 1 || p.Variant == "" || p.Model == "" || p.BillingModel == "" || p.ChannelID <= 0 || p.ChannelType <= 0 ||
		p.Revision == "" || p.Revision != p.digest() || p.QuotaPerUnit <= 0 || p.PreConsumeMultiplier <= 0 ||
		!slices.Contains([]string{"group", "contract", "model"}, p.RatioSource) {
		return ErrContractPrice
	}
	for _, v := range []float64{p.QuotaPerUnit, p.PreConsumeMultiplier, p.Ratio, p.ModelPrice, p.ModelRatio,
		p.CompletionRatio, p.ImageRatio, p.AudioRatio, p.AudioCompletionRatio, p.AudioInputPrice,
		p.CacheRatio, p.CreateCacheRatio, p.CacheCreation1hRatio, p.CacheCreation12hRatio} {
		if !validPriceNumber(v) {
			return ErrContractPrice
		}
	}
	for _, rule := range p.ImageRules {
		if !validPriceNumber(rule.Multiplier) || rule.Condition == "" {
			return ErrContractPrice
		}
	}
	for _, item := range p.Tools {
		if item.Name == "" || !validPriceNumber(item.PricePerThousand) {
			return ErrContractPrice
		}
	}
	switch p.BillingMode {
	case billing_setting.BillingModeTieredExpr:
		if p.ExprVersion != 1 || p.ExprVersion != billingexpr.ExprVersion(p.ExprString) {
			return ErrContractPrice
		}
		if _, err := billingexpr.CompileFromCache(p.ExprString); err != nil {
			return ErrContractPrice
		}
		if p.TaskUsageBilling {
			if p.PluginKey == "" || billingexpr.UsesFixedPricing(p.ExprString) || billingexpr.UsesChatQuantities(p.ExprString) {
				return ErrContractPrice
			}
		} else if billingexpr.UsedVars(p.ExprString)["u"] {
			return ErrContractPrice
		}
	case "per_call", billing_setting.BillingModeRatio:
		if p.TaskUsageBilling || p.ExprString != "" || p.ExprVersion != 0 {
			return ErrContractPrice
		}
	default:
		return ErrContractPrice
	}
	return nil
}

func (p ContractPrice) input(input billingexpr.RequestInput) (billingexpr.RequestInput, error) {
	if err := p.Validate(); err != nil {
		return input, err
	}
	if input.ImageCount != nil && (*input.ImageCount <= 0 || *input.ImageCount > dto.MaxImageN) {
		return input, ErrContractPrice
	}
	if p.ServiceTierOverride != nil {
		input.ServiceTierOverride = p.ServiceTierOverride
	}
	if p.TaskUsageBilling {
		if len(input.Usage) != len(p.UsageFields) {
			return input, ErrContractPrice
		}
		for _, field := range p.UsageFields {
			value, ok := input.Usage[field.Name]
			if !ok {
				return input, ErrContractPrice
			}
			if len(field.Enum) > 0 {
				name, ok := value.(string)
				if !ok || !slices.Contains(field.Enum, name) {
					return input, ErrContractPrice
				}
				continue
			}
			if field.Type == "boolean" {
				if _, ok := value.(bool); !ok {
					return input, ErrContractPrice
				}
				continue
			}
			limit := common.MaxQuota
			switch field.Unit {
			case "second":
				limit = relaycommon.MaxTaskDurationSeconds
			case "count":
				limit = dto.MaxImageN
			case "credit", "token":
			default:
				return input, ErrContractPrice
			}
			n, ok := value.(float64)
			if !ok || !validPriceNumber(n) || n > float64(limit) || field.Unit == "count" && math.Trunc(n) != n {
				return input, ErrContractPrice
			}
		}
	}
	return input, nil
}

func (p ContractPrice) snapshot() *billingexpr.BillingSnapshot {
	return &billingexpr.BillingSnapshot{
		BillingMode: p.BillingMode, ModelName: p.BillingModel, ExprString: p.ExprString, ExprVersion: p.ExprVersion,
		ExprHash: billingexpr.ExprHashString(p.ExprString), PreConsumeMultiplier: p.PreConsumeMultiplier,
		QuotaPerUnit: p.QuotaPerUnit, GroupRatio: p.Ratio, TaskUsageBilling: p.TaskUsageBilling,
	}
}

func (p ContractPrice) fixedUnitPrice(input billingexpr.RequestInput) (float64, error) {
	amount := p.ModelPrice
	for _, rule := range p.ImageRules {
		ratio, _, err := billingexpr.RunExprWithRequest("("+rule.Condition+" ? "+decimal.NewFromFloat(rule.Multiplier).String()+" : 1)", billingexpr.TokenParams{}, input)
		if err != nil || !validPriceNumber(ratio) {
			return 0, ErrContractPrice
		}
		amount *= ratio
	}
	if !validPriceNumber(amount) {
		return 0, ErrContractPrice
	}
	return amount, nil
}

// Estimate rejects overflow rather than reserving a saturated amount. The
// pre-consumption multiplier applies only to input token estimates.
func (p ContractPrice) Estimate(promptTokens int, input billingexpr.RequestInput) (types.PriceData, *billingexpr.BillingSnapshot, error) {
	input, err := p.input(input)
	if err != nil || promptTokens < 0 || promptTokens > common.MaxQuota {
		return types.PriceData{}, nil, ErrContractPrice
	}
	data := types.PriceData{
		ModelPrice: p.ModelPrice, ModelRatio: p.ModelRatio, CompletionRatio: p.CompletionRatio,
		CacheRatio: p.CacheRatio, CacheCreationRatio: p.CreateCacheRatio, CacheCreation5mRatio: p.CreateCacheRatio,
		CacheCreation1hRatio: p.CacheCreation1hRatio, CacheCreation12hRatio: p.CacheCreation12hRatio,
		ImageRatio: p.ImageRatio, AudioRatio: p.AudioRatio, AudioCompletionRatio: p.AudioCompletionRatio,
		GroupRatioInfo: types.GroupRatioInfo{GroupRatio: p.Ratio, GroupSpecialRatio: -1},
	}
	switch p.BillingMode {
	case billing_setting.BillingModeTieredExpr:
		snap := p.snapshot()
		snap.EstimatedPromptTokens = promptTokens
		if p.TaskUsageBilling {
			snap.UsageFacts = maps.Clone(input.Usage)
		}
		if err := snap.EstimateRequest(input, p.Ratio); err != nil {
			return types.PriceData{}, nil, err
		}
		if !validPriceNumber(snap.EstimatedQuotaBeforeGroup) || snap.EstimatedQuotaAfterGroup < 0 {
			return types.PriceData{}, nil, ErrContractPrice
		}
		data.QuotaToPreConsume = snap.EstimatedQuotaAfterGroup
		return data, snap, nil
	case "per_call":
		data.UsePrice = true
		amount, err := p.fixedUnitPrice(input)
		if err != nil {
			return types.PriceData{}, nil, err
		}
		data.ModelPrice = amount
		if input.ImageCount != nil {
			data.AddOtherRatio("n", float64(*input.ImageCount))
		}
		data.QuotaToPreConsume, err = common.QuotaFromFloatStrict(data.ApplyOtherRatiosToFloat(amount * p.QuotaPerUnit * p.Ratio))
		return data, nil, err
	default:
		data.QuotaToPreConsume, err = common.QuotaFromFloatStrict(float64(promptTokens) * p.PreConsumeMultiplier * (p.ModelRatio * p.Ratio))
		return data, nil, err
	}
}

// ToolPrice lets response adaptors count only custom tools that were
// priced on admission, even if their live rate was later removed.
func (p ContractPrice) ToolPrice(name string) float64 {
	for _, rule := range p.Tools {
		if rule.Name == name {
			return rule.PricePerThousand
		}
	}
	return 0
}

// TokenVariables supplies BuildTieredTokenParams with the categories consumed
// independently. In ratio mode all cache-write lifetimes have separate prices.
func (p ContractPrice) TokenVariables() map[string]bool {
	if p.BillingMode == billing_setting.BillingModeTieredExpr {
		return maps.Clone(billingexpr.UsedVars(p.ExprString))
	}
	return map[string]bool{"cr": true, "cc": true, "cc1h": true, "cc12h": true, "img": true, "ai": true, "ao": true}
}

// Settle consumes normalized token dimensions, never raw provider totals.
func (p ContractPrice) Settle(params billingexpr.TokenParams, input billingexpr.RequestInput) (billingexpr.TieredResult, error) {
	return p.SettleWithTools(params, input, nil)
}

func (p ContractPrice) SettleWithTools(params billingexpr.TokenParams, input billingexpr.RequestInput, counts map[string]int) (billingexpr.TieredResult, error) {
	var result billingexpr.TieredResult
	input, err := p.input(input)
	if err != nil {
		return result, err
	}
	for _, n := range []float64{params.P, params.C, params.Len, params.CR, params.CC, params.CC1h, params.CC12h, params.Img, params.ImgCR, params.ImgO, params.AI, params.AO} {
		if !validPriceNumber(n) {
			return result, ErrContractPrice
		}
	}
	d := decimal.NewFromFloat
	var base decimal.Decimal
	switch p.BillingMode {
	case billing_setting.BillingModeTieredExpr:
		result, err = billingexpr.ComputeTieredQuotaWithRequest(p.snapshot(), params, input)
		if err != nil || !validPriceNumber(result.ActualQuotaBeforeGroup) || result.ActualQuotaAfterGroup < 0 {
			return billingexpr.TieredResult{}, ErrContractPrice
		}
		base = d(result.ActualQuotaBeforeGroup)
	case "per_call":
		amount, err := p.fixedUnitPrice(input)
		if err != nil {
			return result, err
		}
		base = d(amount).Mul(d(p.QuotaPerUnit))
		result.BillingUnit = billingexpr.BillingUnitRequest
		result.FixedPrice = &amount
		result.ImageCount = input.ImageCount
		if input.ImageCount != nil {
			base = base.Mul(decimal.NewFromInt(int64(*input.ImageCount)))
		}
	default:
		weighted := d(params.P).Add(d(params.C).Mul(d(p.CompletionRatio))).
			Add(d(params.CR).Mul(d(p.CacheRatio))).Add(d(params.CC).Mul(d(p.CreateCacheRatio))).
			Add(d(params.CC1h).Mul(d(p.CacheCreation1hRatio))).Add(d(params.CC12h).Mul(d(p.CacheCreation12hRatio))).
			Add(d(params.Img).Mul(d(p.ImageRatio))).Add(d(params.AO).Mul(d(p.AudioRatio)).Mul(d(p.AudioCompletionRatio)))
		if p.AudioInputPrice > 0 {
			base = weighted.Mul(d(p.ModelRatio)).Add(d(params.AI).Mul(d(p.AudioInputPrice)).Mul(d(p.QuotaPerUnit)).Shift(-6))
		} else {
			base = weighted.Add(d(params.AI).Mul(d(p.AudioRatio))).Mul(d(p.ModelRatio))
		}
		result.BillingUnit = billingexpr.BillingUnitToken
	}
	var extra decimal.Decimal
	for _, tool := range p.Tools {
		count := counts[tool.Name]
		if count < 0 || count > relaycommon.MaxBillableToolCallCount {
			return billingexpr.TieredResult{}, ErrContractPrice
		}
		if count > 0 {
			extra = extra.Add(decimal.NewFromInt(int64(count)).Mul(d(tool.PricePerThousand)).Mul(d(p.QuotaPerUnit)).Shift(-3))
		}
	}
	if p.BillingMode != billing_setting.BillingModeTieredExpr || !extra.IsZero() {
		total := base.Add(extra)
		result.ActualQuotaBeforeGroup = total.InexactFloat64()
		result.ActualQuotaAfterGroup, result.Clamp = common.QuotaFromDecimalChecked(total.Mul(d(p.Ratio)))
		if p.BillingMode == billing_setting.BillingModeRatio && p.ModelRatio > 0 && p.Ratio > 0 &&
			result.ActualQuotaAfterGroup == 0 && (params.Len > 0 || params.P > 0 || params.C > 0) {
			result.ActualQuotaAfterGroup = 1
		}
	}
	return result, nil
}
