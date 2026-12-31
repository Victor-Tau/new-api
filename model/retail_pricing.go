package model

import (
	"bytes"
	"errors"
	"math"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Note: .agents/notes/implemented/feature/2026-12-31-retail-pricing.md
const RetailPricingOption = "RetailPricing"

type RetailRate struct {
	Name    string             `json:"name"`
	Global  float64            `json:"global"`
	Vendors map[int]float64    `json:"vendors,omitempty"`
	Models  map[string]float64 `json:"models,omitempty"`
}

type RetailCustomer struct {
	Price     string   `json:"price"`
	Discounts []string `json:"discounts,omitempty"`
	Order     []string `json:"order,omitempty"`
}

// The default price group covers all unassigned and newly created customers.
// Discount list order is the global application order.
type RetailPricing struct {
	Version   int64                  `json:"version"`
	Prices    []RetailRate           `json:"prices"`
	Discounts []RetailRate           `json:"discounts"`
	Customers map[int]RetailCustomer `json:"customers"`
}

var retailPricing atomic.Pointer[RetailPricing]

func init() {
	retailPricing.Store(&RetailPricing{
		Prices:    []RetailRate{{Name: "default", Global: 1}},
		Discounts: []RetailRate{}, Customers: map[int]RetailCustomer{},
	})
}

func validRetailName(name string) bool {
	return name != "" && strings.TrimSpace(name) == name && len([]rune(name)) <= 128
}

// A missing multiplier must not silently make retail traffic free.
func (r *RetailRate) UnmarshalJSON(raw []byte) error {
	var data struct {
		Name    string              `json:"name"`
		Global  *float64            `json:"global"`
		Vendors map[int]*float64    `json:"vendors"`
		Models  map[string]*float64 `json:"models"`
	}
	if common.DecodeStrictJSON(bytes.NewReader(raw), &data) != nil || data.Global == nil {
		return common.NewMessage("Invalid parameters")
	}
	*r = RetailRate{Name: data.Name, Global: *data.Global, Vendors: map[int]float64{}, Models: map[string]float64{}}
	for id, rate := range data.Vendors {
		if rate == nil {
			return common.NewMessage("Invalid parameters")
		}
		r.Vendors[id] = *rate
	}
	for name, rate := range data.Models {
		if rate == nil {
			return common.NewMessage("Invalid parameters")
		}
		r.Models[name] = *rate
	}
	return nil
}

func (r RetailRate) valid(limit float64) bool {
	valid := func(v float64) bool { return (v == 0 && limit > 1) || (v >= 0.000001 && v <= limit) }
	if !validRetailName(r.Name) || !valid(r.Global) {
		return false
	}
	for id, rate := range r.Vendors {
		if id <= 0 || !valid(rate) {
			return false
		}
	}
	for name, rate := range r.Models {
		if !validRetailName(name) || !valid(rate) {
			return false
		}
	}
	return true
}

func parseRetailPricing(raw string) (*RetailPricing, error) {
	var p RetailPricing
	invalid := common.NewMessage("Invalid parameters")
	if common.DecodeStrictJSON(strings.NewReader(raw), &p) != nil || len(p.Prices) == 0 || p.Discounts == nil || len(p.Discounts) > 48 || p.Customers == nil {
		return nil, invalid
	}
	prices := make(map[string]bool)
	for _, r := range p.Prices {
		if !r.valid(10000) || prices[r.Name] {
			return nil, invalid
		}
		prices[r.Name] = true
	}
	if !prices["default"] {
		return nil, invalid
	}
	discounts := make(map[string]bool)
	for _, r := range p.Discounts {
		if !r.valid(1) || discounts[r.Name] {
			return nil, invalid
		}
		if level, special, vip := common.SplitUserGroup(r.Name); vip && (special != "" || r.Name != common.ComposeUserGroup(level, "")) {
			return nil, invalid
		}
		discounts[r.Name] = true
	}
	for id, customer := range p.Customers {
		if id <= 0 || !prices[customer.Price] {
			return nil, invalid
		}
		for _, names := range [][]string{customer.Discounts, customer.Order} {
			seen := make(map[string]bool)
			for _, name := range names {
				if !discounts[name] || seen[name] {
					return nil, invalid
				}
				seen[name] = true
			}
		}
		for _, name := range customer.Discounts {
			if _, _, vip := common.SplitUserGroup(name); vip {
				return nil, invalid
			}
		}
	}
	return &p, nil
}

func (p *RetailPricing) hasDiscount(name string) bool {
	return slices.ContainsFunc(p.Discounts, func(r RetailRate) bool { return r.Name == name })
}

func (r RetailRate) step(name string, vendor int) types.RetailStep {
	if rate, ok := r.Models[name]; ok {
		return types.RetailStep{Name: r.Name, Source: "model", Ratio: rate}
	}
	if rate, ok := r.Vendors[vendor]; ok {
		return types.RetailStep{Name: r.Name, Source: "vendor", Ratio: rate}
	}
	return types.RetailStep{Name: r.Name, Source: "global", Ratio: r.Global}
}

func (p *RetailPricing) rates(user User) []RetailRate {
	return p.ratesWithRules(user, emailGroupSettings.Load())
}

// Order only reorders eligible discounts. It must never grant membership.
func (p *RetailPricing) ratesWithRules(user User, emailRules *EmailGroupSettings) []RetailRate {
	customer := p.Customer(user.Id)
	rates := make([]RetailRate, 0, 1+len(p.Discounts))
	for _, r := range p.Prices {
		if r.Name == customer.Price {
			rates = append(rates, r)
			break
		}
	}
	if user.Id <= 0 || len(p.Discounts) == 0 {
		return rates
	}
	tier := ""
	if user.VIPLevel != nil {
		tier = common.ComposeUserGroup(*user.VIPLevel, "")
	}
	student := ""
	setting := user.GetSetting()
	if emailRules.Enabled {
		domain := emailDomain(user.Email)
		matched := groupForDomainWithPrices(emailRules, domain, p)
		if setting.VerifiedDiscountDomain != "" && setting.VerifiedDiscountDomain == domain ||
			setting.VerifiedDiscountDomain == "" && setting.EmailGroup != "" && setting.EmailGroup == matched {
			student = matched
		}
	}
	eligible := make(map[string]RetailRate)
	for _, r := range p.Discounts {
		if r.Name == tier || r.Name == student || slices.Contains(customer.Discounts, r.Name) && !emailRules.automaticDiscount(r.Name) {
			eligible[r.Name] = r
		}
	}
	for _, name := range customer.Order {
		if r, ok := eligible[name]; ok {
			rates = append(rates, r)
			delete(eligible, name)
		}
	}
	for _, r := range p.Discounts {
		if _, ok := eligible[r.Name]; ok {
			rates = append(rates, r)
		}
	}
	return rates
}

func quoteRetailRates(rates []RetailRate, name string, vendor int) (*types.RetailQuote, error) {
	quote := &types.RetailQuote{QuotaPerUnit: common.QuotaPerUnit}
	ratio := decimal.NewFromInt(1)
	for _, r := range rates {
		step := r.step(name, vendor)
		ratio = ratio.Mul(decimal.NewFromFloat(step.Ratio))
		quote.Steps = append(quote.Steps, step)
	}
	quote.Ratio = ratio.InexactFloat64()
	if len(rates) == 0 || quote.Ratio < 0 || math.IsNaN(quote.Ratio) || math.IsInf(quote.Ratio, 0) || !(quote.QuotaPerUnit > 0) || math.IsInf(quote.QuotaPerUnit, 0) {
		return nil, common.NewMessage("Invalid parameters")
	}
	return quote, nil
}

// ApplyRetailPricing is called on a viewer's filtered copy of the catalog.
// A single policy and a single user lookup serve all models in that response.
func ApplyRetailPricing(userID int, prices []Pricing) error {
	if len(prices) == 0 {
		return nil
	}
	p := retailPricing.Load()
	user := User{Id: userID}
	if userID > 0 && len(p.Discounts) > 0 {
		if err := personalUsers(DB).Select("id", "vip_level", "email", "setting").First(&user, userID).Error; err != nil {
			return err
		}
	}
	rates := p.rates(user)
	var vendors map[string]int
	if slices.ContainsFunc(rates, func(r RetailRate) bool { return len(r.Vendors) > 0 }) {
		names := make([]string, len(prices))
		for i := range prices {
			names[i] = prices[i].ModelName
		}
		var err error
		vendors, err = ModelVendorIDs(DB, names)
		if err != nil {
			return err
		}
	}
	for i := range prices {
		name := prices[i].ModelName
		quote, err := quoteRetailRates(rates, name, vendors[name])
		if err != nil {
			return err
		}
		prices[i].RetailQuote = quote
	}
	return nil
}

func RetailQuoteForUser(userID int, modelName string) (*types.RetailQuote, error) {
	prices := []Pricing{{ModelName: modelName}}
	if err := ApplyRetailPricing(userID, prices); err != nil {
		return nil, err
	}
	return prices[0].RetailQuote, nil
}

// RecordRetailAmounts receives pre-discount usage and the actual wallet debit.
// Rounding or a failed adjustment can make the latter different from a quote.
func (o *LogOther) RecordRetailAmounts(quote *types.RetailQuote, baseQuota decimal.Decimal, charged int) {
	if quote == nil || !(quote.QuotaPerUnit > 0) || math.IsInf(quote.QuotaPerUnit, 0) {
		return
	}
	unit := decimal.NewFromFloat(quote.QuotaPerUnit)
	amount := baseQuota.Div(unit)
	if amount.IsNegative() {
		amount = decimal.Zero
	}
	o.SetPublic("base_usd", amount.String())
	o.SetPublic("charged_usd", decimal.NewFromInt(int64(charged)).Div(unit).String())
	rows := make([]map[string]any, 0, len(quote.Steps))
	for _, step := range quote.Steps {
		amount = amount.Mul(decimal.NewFromFloat(step.Ratio))
		rows = append(rows, map[string]any{"name": step.Name, "source": step.Source, "ratio": step.Ratio, "amount_usd": amount.String()})
	}
	o.SetPublic("retail_steps", rows)
}

// InitializeRetailPricing runs after loading personal options and before
// accepting requests. A user's default legacy route is the only reproducible
// account-wide price. Old token-specific exceptions cannot be stacked on it.
func InitializeRetailPricing() error {
	requestPolicyOptionMutex.Lock()
	defer requestPolicyOptionMutex.Unlock()
	var current Option
	err := DB.Where(commonKeyCol+" = ?", RetailPricingOption).Take(&current).Error
	if err == nil {
		return updateOptionMap(current.Key, current.Value)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	ratios := ratio_setting.GetGroupRatioCopy()
	legacyRate := func(group string) float64 {
		using := ratio_setting.BillingGroup(group)
		if r, ok := ratio_setting.GetGroupGroupRatio(group, using); ok {
			return r
		}
		if r, ok := ratios[using]; ok {
			return r
		}
		return 1
	}
	base := legacyRate(common.BaseVIPGroup)
	policy := RetailPricing{Prices: []RetailRate{{Name: "default", Global: base}}, Discounts: []RetailRate{}, Customers: map[int]RetailCustomer{}}
	assigned := map[string]string{}
	var users []User
	err = personalUsers(DB).Select("id", "group").FindInBatches(&users, 500, func(tx *gorm.DB, _ int) error {
		for _, user := range users {
			price := legacyRate(user.Group)
			if price == base {
				continue
			}
			name, ok := assigned[user.Group]
			if !ok {
				name = "legacy-" + user.Group
				policy.Prices = append(policy.Prices, RetailRate{Name: name, Global: price})
				assigned[user.Group] = name
			}
			policy.Customers[user.Id] = RetailCustomer{Price: name}
		}
		return nil
	}).Error
	if err != nil {
		return err
	}
	raw, err := common.Marshal(policy)
	if err != nil {
		return err
	}
	return UpdateOptionsBulk(map[string]string{RetailPricingOption: string(raw)})
}

// RulesJSON gives the settings pages enough information to protect referenced
// groups without sending account IDs, individual assignments or custom orders.
func (p *RetailPricing) RulesJSON() ([]byte, error) {
	prices, discounts := map[string]bool{}, map[string]bool{}
	for _, c := range p.Customers {
		prices[c.Price] = true
		for _, name := range c.Discounts {
			discounts[name] = true
		}
		for _, name := range c.Order {
			discounts[name] = true
		}
	}
	references := func(rates []RetailRate, used map[string]bool) []string {
		names := []string{}
		for _, rate := range rates {
			if used[rate.Name] {
				names = append(names, rate.Name)
			}
		}
		return names
	}
	return common.Marshal(map[string]any{
		"version": p.Version, "prices": p.Prices, "discounts": p.Discounts,
		"used_prices": references(p.Prices, prices), "used_discounts": references(p.Discounts, discounts),
	})
}

// Only the verified user command can change Customers. The two rule editors
// submit a single list and cannot clear each other or carry stale assignments.
func saveRetailPricing(raw string) error {
	var edit struct {
		Version   *int64       `json:"version"`
		Prices    []RetailRate `json:"prices"`
		Discounts []RetailRate `json:"discounts"`
	}
	if common.DecodeStrictJSON(strings.NewReader(raw), &edit) != nil || edit.Version == nil || (edit.Prices == nil) == (edit.Discounts == nil) {
		return common.NewMessage("Invalid parameters")
	}
	requestPolicyOptionMutex.Lock()
	defer requestPolicyOptionMutex.Unlock()
	p := *retailPricing.Load()
	p.Version = *edit.Version
	if edit.Prices != nil {
		p.Prices = edit.Prices
	} else {
		p.Discounts = edit.Discounts
	}
	return saveRetailPricingLocked(&p)
}

func saveRetailPricingLocked(p *RetailPricing) error {
	// The domain writer lock admits a single personal process. Serialize edits
	// from both settings pages and periodic reloads within that process.
	current := retailPricing.Load()
	if p.Version != current.Version {
		return common.NewMessage("The settings changed since this run.")
	}
	rules := emailGroupSettings.Load()
	for _, rule := range rules.Rules {
		name := emailDiscountGroup(rule.Group)
		if current.hasDiscount(name) && !p.hasDiscount(name) {
			return common.NewMessage("Invalid email domain or discount group")
		}
	}
	var ids []int
	for id, customer := range p.Customers {
		for _, name := range customer.Discounts {
			if rules.automaticDiscount(name) && !slices.Contains(current.Customers[id].Discounts, name) {
				return common.NewMessage("Invalid email domain or discount group")
			}
		}
		if _, ok := current.Customers[id]; !ok {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		var count int64
		if err := personalUsers(DB).Model(&User{}).Where("id IN ?", ids).Count(&count).Error; err != nil {
			return err
		}
		if count != int64(len(ids)) {
			return common.NewMessage("User does not exist")
		}
	}
	p.Version++
	data, err := common.Marshal(p)
	if err != nil {
		return err
	}
	return UpdateOptionsBulk(map[string]string{RetailPricingOption: string(data)})
}

// Midjourney saves the complete per-call price with the task before dispatch.
func (o *LogOther) RecordRetailPerCall(price types.PriceData, charged int) {
	quote := price.GroupRatioInfo.Retail
	if quote == nil || !(quote.QuotaPerUnit > 0) || math.IsInf(quote.QuotaPerUnit, 0) {
		return
	}
	amount := price.ModelPrice
	if !price.UsePrice {
		amount = price.ModelRatio / 2
	}
	if amount < 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return
	}
	o.RecordRetailAmounts(quote, decimal.NewFromFloat(amount).Mul(decimal.NewFromFloat(quote.QuotaPerUnit)), charged)
}
