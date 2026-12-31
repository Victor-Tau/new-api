package model

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/modelmapping"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"gorm.io/gorm"
)

// Note: .agents/notes/implemented/architecture/2026-12-31-model-permissions.md
// GroupScope is platform draft data. The two consumers get the same resolved
// public names in the approved snapshot, never a channel's upstream aliases.
type GroupScope struct {
	VendorID  int      `json:"vendor_id,omitempty"`
	Whitelist []string `json:"whitelist,omitempty"`
	Blacklist []string `json:"blacklist,omitempty"`
	Public    bool     `json:"public,omitempty"`
}

const groupScopePrefix = "ModelPermissionScope:"

type PermissionCatalog struct {
	Models  []Model  `json:"models"`
	Vendors []Vendor `json:"vendors"`
}

func ReadPermissionCatalog(db *gorm.DB) (*PermissionCatalog, error) {
	var out PermissionCatalog
	if err := db.Order("id").Find(&out.Models).Error; err != nil {
		return nil, err
	}
	if err := db.Order("id").Find(&out.Vendors).Error; err != nil {
		return nil, err
	}
	return &out, nil
}

// EnabledChannelModels also applies to legacy groups without vendor scope.
// A missing metadata row keeps an existing explicit grant. A disabled row
// must never be reinstated by an old contract, alias or channel assignment.
func (cat *PermissionCatalog) EnabledChannelModels(channels []Channel) map[string]bool {
	enabled := map[string]bool{}
	disabledVendors := map[int]bool{}
	for _, v := range cat.Vendors {
		disabledVendors[v.Id] = v.Status != 1
	}
	for _, ch := range channels {
		if ch.Status != common.ChannelStatusEnabled {
			continue
		}
		for _, name := range ch.GetModels() {
			enabled[name] = true
		}
	}
	for name, m := range resolveModelMetadata(cat.Models, slices.Collect(maps.Keys(enabled))) {
		if m != nil && (m.Status != 1 || disabledVendors[m.VendorID]) {
			delete(enabled, name)
		}
	}
	return enabled
}

func (cat *PermissionCatalog) VendorModels(channels []Channel) map[int][]string {
	names := map[string]struct{}{}
	for _, ch := range channels {
		for _, name := range ch.GetModels() {
			names[name] = struct{}{}
		}
	}
	for _, m := range cat.Models {
		if m.NameRule == NameRuleExact {
			names[m.ModelName] = struct{}{}
		}
	}
	known := map[int][]string{}
	for _, v := range cat.Vendors {
		if v.Status == 1 {
			known[v.Id] = []string{}
		}
	}
	for name, meta := range resolveModelMetadata(cat.Models, slices.Collect(maps.Keys(names))) {
		if _, ok := known[meta.VendorID]; ok && meta.Status == 1 {
			known[meta.VendorID] = append(known[meta.VendorID], name)
		}
	}
	for id := range known {
		slices.Sort(known[id])
	}
	return known
}

func (s GroupScope) resolve(available map[int][]string, validate bool) ([]string, error) {
	names, exists := available[s.VendorID]
	if validate && !exists {
		return nil, ErrOrganizationInput
	}
	allowed := map[string]bool{}
	for _, name := range names {
		allowed[name] = len(s.Whitelist) == 0
	}
	for _, name := range s.Whitelist {
		if _, ok := allowed[name]; !ok {
			if validate {
				return nil, ErrOrganizationInput
			}
			continue
		}
		allowed[name] = true
	}
	for _, name := range s.Blacklist {
		if _, ok := allowed[name]; !ok && validate {
			return nil, ErrOrganizationInput
		}
		allowed[name] = false
	}
	result := []string{}
	for _, name := range names {
		if allowed[name] {
			result = append(result, name)
		}
	}
	return result, nil
}

func PermissionChoices(tx *gorm.DB) (*PermissionCatalog, map[int][]string, error) {
	cat, err := ReadPermissionCatalog(tx)
	if err != nil {
		return nil, nil, err
	}
	var channels []Channel
	if err := tx.Select("models").Find(&channels).Error; err != nil {
		return nil, nil, err
	}
	return cat, cat.VendorModels(channels), nil
}

func loadScopes(tx *gorm.DB, specs []ModelGroupSpec) error {
	if len(specs) == 0 {
		return nil
	}
	var rows []Option
	if err := tx.Where(commonKeyCol+" LIKE ?", groupScopePrefix+"%").Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	_, available, err := PermissionChoices(tx)
	if err != nil {
		return err
	}
	byKey := map[string]string{}
	for _, row := range rows {
		byKey[row.Key] = row.Value
	}
	for i := range specs {
		g := &specs[i]
		if value, ok := byKey[groupScopePrefix+strconv.Itoa(g.ID)]; ok {
			if common.UnmarshalJsonStr(value, &g.GroupScope) != nil || g.VendorID <= 0 {
				return ErrModelGroupConflict
			}
			g.Models, err = g.GroupScope.resolve(available, false)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func saveScope(tx *gorm.DB, g *ModelGroupSpec) error {
	if g.VendorID == 0 {
		if len(g.Whitelist) > 0 || len(g.Blacklist) > 0 || g.Public {
			return ErrOrganizationInput
		}
		return nil
	}
	_, available, err := PermissionChoices(tx)
	if err != nil {
		return err
	}
	g.Models, err = g.GroupScope.resolve(available, true)
	if err != nil {
		return err
	}
	raw, err := common.Marshal(g.GroupScope)
	if err != nil {
		return err
	}
	return tx.Save(&Option{Key: groupScopePrefix + strconv.Itoa(g.ID), Value: string(raw)}).Error
}

// The catalog and the ability projection change in one transaction. Disabled
// metadata stays disabled even when the GORM create default is 1.
func (cat *PermissionCatalog) Install(tx *gorm.DB) error {
	if cat == nil {
		return nil
	}
	for _, table := range []any{&Model{}, &Vendor{}} {
		if err := tx.Unscoped().Where("id > 0").Delete(table).Error; err != nil {
			return err
		}
	}
	var inactive []int
	for _, v := range cat.Vendors {
		if v.Status != 1 {
			inactive = append(inactive, v.Id)
		}
	}
	for batch := range slices.Chunk(cat.Vendors, 200) {
		copyRows := slices.Clone(batch)
		if err := tx.Create(&copyRows).Error; err != nil {
			return err
		}
	}
	if len(inactive) > 0 {
		if err := tx.Model(&Vendor{}).Where("id IN ?", inactive).UpdateColumn("status", 0).Error; err != nil {
			return err
		}
	}
	var disabled []int
	for _, m := range cat.Models {
		if m.Status != 1 {
			disabled = append(disabled, m.Id)
		}
	}
	for batch := range slices.Chunk(cat.Models, 200) {
		copyRows := slices.Clone(batch)
		if err := tx.Create(&copyRows).Error; err != nil {
			return err
		}
	}
	if len(disabled) > 0 {
		return tx.Model(&Model{}).Where("id IN ?", disabled).UpdateColumn("status", 0).Error
	}
	return nil
}

// Project separate (group, public model, channel) triples. A disabled or empty
// group shadows any same-named legacy grant. Never invent a Cartesian product.
func InstallRetailAbilities(tx *gorm.DB, channels []Channel, groups []ModelGroupSpec, legacy []Ability, cat *PermissionCatalog, generation *jsplugin.RoutingGeneration) error {
	pricing, err := newContractPricing(tx)
	if err != nil {
		return err
	}
	pricing.generation = generation
	if err := tx.Where("channel_id > 0").Delete(&Ability{}).Error; err != nil {
		return err
	}
	byID := map[int]Channel{}
	byCode := map[string]bool{}
	for _, ch := range channels {
		byID[ch.Id] = ch
	}
	enabled := cat.EnabledChannelModels(channels)
	var abilities []Ability
	seen := map[[3]string]bool{}
	add := func(ch Channel, code, name string) {
		key := [3]string{code, name, strconv.Itoa(ch.Id)}
		if seen[key] {
			return
		}
		seen[key] = true
		if ch.Status != common.ChannelStatusEnabled || !enabled[name] || !pricing.hasRetailPrice(ch, name) {
			return
		}
		abilities = append(abilities, Ability{ChannelId: ch.Id, Group: code, Model: name, Priority: ch.Priority, Weight: uint(ch.GetWeight()), Enabled: true})
	}
	for _, g := range groups {
		if byCode[g.Code] || g.Code == "" || g.Code == "auto" {
			return ErrOrganizationInput
		}
		byCode[g.Code] = true
		if !g.Enabled {
			continue
		}
		for _, id := range g.ChannelIDs {
			ch, ok := byID[id]
			if !ok {
				return ErrOrganizationInput
			}
			for _, name := range ch.GetModels() {
				if slices.Contains(g.Models, name) {
					add(ch, g.Code, name)
				}
			}
		}
	}
	for _, a := range legacy {
		ch, ok := byID[a.ChannelId]
		if ok && a.Enabled && !byCode[a.Group] && slices.Contains(strings.Split(ch.Group, ","), a.Group) && slices.Contains(ch.GetModels(), a.Model) {
			add(ch, a.Group, a.Model)
		}
	}
	if len(abilities) == 0 {
		return nil
	}
	return tx.CreateInBatches(&abilities, 200).Error
}

func persistInheritedContractRatios(tx *gorm.DB) error {
	return tx.Exec(`UPDATE contract_groups AS t SET ratio = g.base_ratio
  FROM model_groups AS g WHERE t.model_group_id = g.id AND t.ratio IS NULL AND g.base_ratio <> 1`).Error
}

// Resolve a base quote per public name and channel before adding an ability.
// Station pricing is applied later, independently of the permission group.
func (p *contractPricing) hasRetailPrice(ch Channel, name string) bool {
	mapping, err := modelmapping.Parse(ch.GetModelMapping())
	if err != nil {
		return false
	}
	mapped, err := modelmapping.Resolve(mapping, name)
	if err != nil {
		return false
	}
	price := ContractPrice{Model: name}
	if err := p.fillPricing(&price, ch, mapped); err != nil {
		return false
	}
	switch price.BillingMode {
	case billing_setting.BillingModeTieredExpr:
		_, err := billingexpr.CompileFromCache(price.ExprString)
		return err == nil && (price.TaskUsageBilling || !billingexpr.UsedVarsByHash(price.ExprString, billingexpr.ExprHashString(price.ExprString))["u"])
	case "per_call":
		return validPriceNumber(price.ModelPrice)
	case billing_setting.BillingModeRatio:
		return validPriceNumber(price.ModelRatio)
	}
	return false
}

// Both sites check group membership against the delivered metadata. Stale
// allowlist entries can only narrow the group after a vendor change.
func (cat *PermissionCatalog) checkMembership(groups []ModelGroupSpec, channels []Channel) error {
	if cat == nil {
		return nil
	}
	eligible := cat.VendorModels(channels)
	seen := map[string]bool{}
	for _, group := range groups {
		if group.ID <= 0 || group.Code == "" || group.Code == "auto" || seen[group.Code] {
			return ErrOrganizationInput
		}
		seen[group.Code] = true
		if group.VendorID == 0 {
			if group.Public || len(group.Whitelist) > 0 || len(group.Blacklist) > 0 {
				return ErrOrganizationInput
			}
			continue
		}
		names, err := group.resolve(eligible, false)
		if err != nil {
			return err
		}
		// Site snapshots may exclude inactive channels or an unbound name.
		for _, name := range group.Models {
			if !slices.Contains(names, name) {
				return ErrOrganizationInput
			}
		}
	}
	return nil
}
