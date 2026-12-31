package model

import (
	"errors"
	"maps"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
)

// Note: .agents/notes/implemented/feature/2026-12-31-retail-pricing.md
// One verified command changes one property. A policy change carries the
// version displayed to the administrator. A key operation has one owner.
type RetailChange struct {
	IDs     []int    `json:"ids"`
	Action  string   `json:"action"`
	Values  []string `json:"values"`
	TokenID int      `json:"token_id,omitempty"`
	Version int64    `json:"version,omitempty"`
}

func (c RetailChange) Pricing() bool {
	return slices.Contains([]string{"price", "discount_add", "discount_remove", "order"}, c.Action)
}

func (c RetailChange) Valid() bool {
	if len(c.IDs) == 0 || len(c.IDs) > 100 || len(c.Values) > 256 || c.Values == nil || c.Version < 0 {
		return false
	}
	seen := map[int]bool{}
	for _, id := range c.IDs {
		if id <= 0 || seen[id] {
			return false
		}
		seen[id] = true
	}
	names := map[string]bool{}
	for _, v := range c.Values {
		if !validRetailName(v) || names[v] {
			return false
		}
		names[v] = true
	}
	if c.Action == "key_disable" || c.Action == "key_enable" {
		return len(c.IDs) == 1 && c.TokenID > 0 && len(c.Values) == 0
	}
	if c.TokenID != 0 {
		return false
	}
	switch c.Action {
	case "price":
		return len(c.Values) == 1
	case "clear", "defaults":
		return len(c.Values) == 0
	case "order":
		return len(c.IDs) == 1 && len(c.Values) <= 48
	case "grant", "exclude", "inherit", "discount_add", "discount_remove":
		return len(c.Values) > 0
	}
	return false
}

func CurrentRetailPricing() *RetailPricing { return retailPricing.Load() }

func (p *RetailPricing) Customer(id int) RetailCustomer {
	if c, ok := p.Customers[id]; ok {
		return c
	}
	return RetailCustomer{Price: "default"}
}

func DiscountSource(name string) string {
	return emailGroupSettings.Load().discountSource(name)
}

func (rules *EmailGroupSettings) discountSource(name string) string {
	if _, _, vip := common.SplitUserGroup(name); vip {
		return "VIP"
	}
	if rules.automaticDiscount(name) {
		return "student"
	}
	return "manual"
}

func (p *RetailPricing) ActiveDiscounts(user User) ([]string, map[string]string) {
	rules := emailGroupSettings.Load()
	rates := p.ratesWithRules(user, rules)
	names := []string{}
	sources := map[string]string{}
	for _, r := range rates[1:] {
		names = append(names, r.Name)
		sources[r.Name] = rules.discountSource(r.Name)
	}
	return names, sources
}

func (c RetailChange) updatePricing() error {
	requestPolicyOptionMutex.Lock()
	defer requestPolicyOptionMutex.Unlock()
	p := *retailPricing.Load()
	p.Version = c.Version
	p.Customers = maps.Clone(p.Customers)
	if c.Action == "discount_add" || c.Action == "discount_remove" {
		for _, v := range c.Values {
			if !p.hasDiscount(v) || DiscountSource(v) != "manual" {
				return ErrOrganizationInput
			}
		}
	}
	var count int64
	if err := personalUsers(DB).Model(&User{}).Where("id IN ?", c.IDs).Count(&count).Error; err != nil {
		return err
	}
	if count != int64(len(c.IDs)) {
		return ErrOrganizationInput
	}
	for _, id := range c.IDs {
		a := p.Customer(id)
		switch c.Action {
		case "price":
			a.Price = c.Values[0]
		case "order":
			a.Order = c.Values
		case "discount_add", "discount_remove":
			a.Discounts = changeMembership(a.Discounts, c.Values, c.Action == "discount_add")
		}
		p.Customers[id] = a
	}
	return saveRetailPricingLocked(&p)
}

func changeMembership(old, values []string, add bool) []string {
	out := slices.Clone(old)
	for _, v := range values {
		if add {
			if !slices.Contains(out, v) {
				out = append(out, v)
			}
		} else {
			out = slices.DeleteFunc(out, func(s string) bool { return s == v })
		}
	}
	return out
}

func RetailPreferences(settings dto.UserSetting) (dto.PermissionPreferences, bool) {
	if p := settings.PermissionPreferences; p != nil {
		return *p, false
	}
	review := settings.PermissionGroups != nil && len(*settings.PermissionGroups) == 0 || settings.PermissionGroups == nil && (settings.LegacyPermissions == nil || len(settings.LegacyPermissions.Groups) == 0)
	return dto.PermissionPreferences{Closed: review}, review
}

func (c RetailChange) apply(before dto.UserSetting) dto.UserSetting {
	after := before
	prefs, _ := RetailPreferences(before)
	grants := []string{}
	if before.PermissionGroups != nil {
		grants = *before.PermissionGroups
	}
	switch c.Action {
	case "clear":
		grants = []string{}
		after.LegacyPermissions = nil
		prefs = dto.PermissionPreferences{Closed: true}
	case "defaults":
		prefs.Closed = false
		prefs.Inherited = nil
	default:
		grants = changeMembership(grants, c.Values, c.Action == "grant")
		prefs.Excluded = changeMembership(prefs.Excluded, c.Values, c.Action == "exclude")
		prefs.Inherited = changeMembership(prefs.Inherited, c.Values, c.Action == "inherit" && prefs.Closed)
	}
	after.PermissionPreferences = &prefs
	after.PermissionGroups = &grants
	return after
}

func (c RetailChange) Save() error {
	if !c.Valid() || domain.Current() != domain.Retail {
		return ErrOrganizationInput
	}
	if c.Pricing() {
		return c.updatePricing()
	}
	var token Token
	err := DB.Transaction(func(tx *gorm.DB) error {
		var users []User
		if err := lockForUpdate(personalUsers(tx)).Select("id", "setting").Where("id IN ?", c.IDs).Order("id").Find(&users).Error; err != nil {
			return err
		}
		if len(users) != len(c.IDs) {
			return ErrOrganizationInput
		}
		if c.TokenID > 0 {
			if err := lockForUpdate(tx).Where("user_id = ? AND organization_id = 0 AND member_id = 0", c.IDs[0]).First(&token, c.TokenID).Error; err != nil {
				return err
			}
			status := common.TokenStatusDisabled
			if c.Action == "key_enable" {
				if token.Status != common.TokenStatusDisabled || token.ExpiredTime != -1 && token.ExpiredTime <= common.GetTimestamp() || !token.UnlimitedQuota && token.AvailableQuota() <= 0 {
					return ErrOrganizationInput
				}
				status = common.TokenStatusEnabled
			}
			return tx.Model(&token).UpdateColumn("status", status).Error
		}
		for _, u := range users {
			before := u.GetSetting()
			raw, err := mergeUserSetting(u.Setting, c.apply(before), before)
			if err != nil {
				return err
			}
			if err := tx.Model(&u).UpdateColumn("setting", raw).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if c.TokenID > 0 {
		return invalidateTokenCacheForMutation(token.Key)
	}
	for _, id := range c.IDs {
		err = errors.Join(err, PublishUserAuthCache(id))
	}
	return err
}

// A single JSON parameter avoids PostgreSQL's parameter limit for large
// directories. Unassigned accounts belong to the same default price group.
func FilterRetailPrice(tx *gorm.DB, p *RetailPricing, price string) *gorm.DB {
	if price == "" {
		return tx
	}
	ids := []int{}
	for id, c := range p.Customers {
		if (price == "default" && c.Price != "default") || (price != "default" && c.Price == price) {
			ids = append(ids, id)
		}
	}
	data, err := common.Marshal(ids)
	if err != nil {
		tx = tx.Session(&gorm.Session{})
		tx.AddError(err)
		return tx
	}
	op := " IN "
	if price == "default" {
		op = " NOT IN "
	}
	return tx.Where("id"+op+"(SELECT jsonb_array_elements_text(?::jsonb)::bigint)", string(data))
}

func RetailModelIndex(tx *gorm.DB) (map[string][]string, error) {
	var rows []Ability
	err := tx.Model(&Ability{}).Distinct(commonGroupCol, "model").Where("enabled AND channel_id IN (?)", tx.Model(&Channel{}).Select("id").Where("status=?", common.ChannelStatusEnabled)).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	index := map[string][]string{}
	for _, r := range rows {
		index[r.Group] = append(index[r.Group], r.Model)
	}
	return index, nil
}
