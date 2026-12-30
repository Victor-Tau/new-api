package model

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"gorm.io/gorm"
)

type OrganizationContract struct {
	ID             int    `json:"id"`
	OrganizationID int    `json:"organization_id" gorm:"not null;uniqueIndex:idx_contract_version;index:idx_contract_window"`
	Version        int64  `json:"version" gorm:"not null;uniqueIndex:idx_contract_version"`
	Mode           string `json:"mode" gorm:"size:16;not null"`
	EffectiveAt    int64  `json:"effective_at" gorm:"not null;index:idx_contract_window"`
	ExpiresAt      int64  `json:"expires_at" gorm:"not null;index:idx_contract_window"`
	Status         string `json:"status" gorm:"size:16;not null;index:idx_contract_window"`
}

type ContractGroup struct {
	ContractID   int      `json:"contract_id" gorm:"primaryKey;autoIncrement:false"`
	ModelGroupID int      `json:"model_group_id" gorm:"primaryKey;autoIncrement:false"`
	Enabled      bool     `json:"enabled" gorm:"not null"`
	Ratio        *float64 `json:"ratio,omitempty"`
	Position     int      `json:"position" gorm:"not null"`
}

type OrganizationCandidate struct {
	Group           ModelGroup
	Route           ModelGroupRoute
	Contract        OrganizationContract
	Price           ContractPrice
	Terms           ContractGroup
	Auto            bool
	CrossGroupRetry bool
}

// Fail closed even if inconsistent imported data contains overlapping contracts.
func activeOrganizationContract(db *gorm.DB, orgID int) (OrganizationContract, error) {
	now := db.NowFunc().Unix()
	var rows []OrganizationContract
	err := db.Where("organization_id = ? AND status = ? AND effective_at <= ? AND expires_at > ?",
		orgID, "published", now, now).Limit(2).Find(&rows).Error
	if err != nil {
		return OrganizationContract{}, err
	}
	if len(rows) != 1 || rows[0].Version <= 0 || rows[0].Mode != "floating" && rows[0].Mode != "locked" {
		return OrganizationContract{}, ErrSiteMismatch
	}
	return rows[0], nil
}

type authorizedGroup struct {
	Group ModelGroup    `gorm:"embedded;embeddedPrefix:g_"`
	Terms ContractGroup `gorm:"embedded;embeddedPrefix:t_"`
}

// Load only current grants. No personal group, email, VIP or alias participates.
func organizationAccess(db *gorm.DB, site *Site, userID int) (SiteBinding, OrganizationContract, []authorizedGroup, error) {
	var binding SiteBinding
	var contract OrganizationContract
	if site == nil || site.ID <= 0 || site.Kind != SiteOrganization || site.Status != "active" ||
		site.OrganizationID == nil || *site.OrganizationID <= 0 || userID <= 0 {
		return binding, contract, nil, ErrSiteMismatch
	}
	err := organizationAccounts(db).Select("s.id AS site_id, o.id AS organization_id, m.id AS member_id").
		Joins("JOIN organization_members m ON m.user_id = users.id AND m.organization_id = users.organization_id").
		Joins("JOIN organizations o ON o.id = m.organization_id").
		Joins("JOIN sites s ON s.organization_id = o.id").
		Where("users.id = ? AND users.account_type = ? AND users.role = ? AND users.status = ?",
			userID, AccountOrganization, common.RoleCommonUser, common.UserStatusEnabled).
		Where("s.id = ? AND s.kind = ? AND s.status = ? AND o.id = ? AND o.status = ? AND m.status = ?",
			site.ID, SiteOrganization, "active", *site.OrganizationID, "active", MemberActive).Take(&binding).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return binding, contract, nil, ErrSiteMismatch
	}
	if err != nil {
		return binding, contract, nil, err
	}
	contract, err = activeOrganizationContract(db, binding.OrganizationID)
	if err != nil {
		return binding, contract, nil, err
	}
	var groups []authorizedGroup
	err = db.Table("organization_member_groups m").
		Select("g.id AS g_id, g.code AS g_code, g.name AS g_name, g.enabled AS g_enabled, g.base_ratio AS g_base_ratio, g.version AS g_version, "+
			"t.contract_id AS t_contract_id, t.model_group_id AS t_model_group_id, t.enabled AS t_enabled, t.ratio AS t_ratio, t.position AS t_position").
		Joins("JOIN contract_groups t ON t.contract_id = ? AND t.model_group_id = m.model_group_id", contract.ID).
		Joins("JOIN model_groups g ON g.id = t.model_group_id").
		Where("m.organization_id = ? AND m.member_id = ? AND t.enabled = ? AND g.enabled = ?", binding.OrganizationID, binding.MemberID, true, true).
		Order("t.position, t.model_group_id").Scan(&groups).Error
	return binding, contract, groups, err
}

// A missing Auto list inherits contract order. An explicit list can shrink
// when permissions are revoked, but it never expands to an unlisted group.
func selectOrganizationGroups(groups []authorizedGroup, token *Token, creating bool) ([]authorizedGroup, error) {
	if token.Group == "" {
		return nil, ErrOrganizationInput
	}
	codes := []string{token.Group}
	if token.Group == "auto" {
		if token.AutoGroups == "" {
			if len(groups) == 0 {
				return nil, ErrOrganizationInput
			}
			return groups, nil
		}
		var err error
		codes, err = token.GetAutoGroups()
		if err != nil || len(codes) == 0 || len(codes) > setting.GetMaxTokenAutoGroups() {
			return nil, ErrOrganizationInput
		}
	} else if token.AutoGroups != "" {
		return nil, ErrOrganizationInput
	}
	byCode := make(map[string]authorizedGroup, len(groups))
	for _, group := range groups {
		byCode[group.Group.Code] = group
	}
	seen := make(map[string]bool)
	selected := make([]authorizedGroup, 0, len(codes))
	for _, code := range codes {
		if code == "" || seen[code] {
			return nil, ErrOrganizationInput
		}
		seen[code] = true
		group, allowed := byCode[code]
		if allowed {
			selected = append(selected, group)
		} else if creating {
			return nil, ErrOrganizationInput
		}
	}
	if len(selected) == 0 {
		return nil, ErrOrganizationInput
	}
	return selected, nil
}

func ValidateOrganizationKey(db *gorm.DB, site *Site, userID int, token *Token) error {
	if token == nil || token.Id < 0 || token.UserId != userID {
		return ErrSiteMismatch
	}
	binding, _, groups, err := organizationAccess(db, site, userID)
	if err != nil {
		return err
	}
	if token.Binding() != binding {
		return ErrSiteMismatch
	}
	if token.Id > 0 {
		var current Token
		if err := memberKeyQuery(db, binding, userID, token.Id).Select("id").Take(&current).Error; err != nil {
			return err
		}
	}
	_, err = selectOrganizationGroups(groups, token, true)
	return err
}

// Note: .agents/notes/implemented/architecture/2026-12-29-contract-pricing.md
// OrganizationCandidates is shared by discovery and forwarding. Only an
// authenticated browser caller may pass tokenID zero. A nonempty model is
// always matched against its exact external name, before channel mapping.
func OrganizationCandidates(db *gorm.DB, site *Site, userID, tokenID int, modelName, playgroundGroup string) ([]OrganizationCandidate, error) {
	binding, contract, groups, err := organizationAccess(db, site, userID)
	if err != nil {
		return nil, err
	}
	if tokenID < 0 {
		return nil, ErrSiteMismatch
	}
	auto := playgroundGroup == "auto" || playgroundGroup == ""
	crossGroupRetry := false
	var limits map[string]bool
	if tokenID > 0 {
		var token Token
		err := memberKeyQuery(db, binding, userID, tokenID).
			Select("id", "group", "auto_groups", "cross_group_retry", "model_limits_enabled", "model_limits").
			Where("status = ? AND (expired_time = -1 OR expired_time > ?) AND (unlimited_quota = ? OR remain_quota > 0)",
				common.TokenStatusEnabled, time.Now().Unix(), true).Take(&token).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSiteMismatch
		}
		if err != nil {
			return nil, err
		}
		groups, err = selectOrganizationGroups(groups, &token, false)
		if err != nil {
			return nil, ErrSiteMismatch
		}
		auto = token.Group == "auto"
		crossGroupRetry = auto && token.CrossGroupRetry
		if token.ModelLimitsEnabled {
			limits = token.GetModelLimitsMap()
		}
	}
	resolver, err := newContractResolver(db, contract)
	if err != nil {
		return nil, err
	}
	candidates := []OrganizationCandidate{}
	for _, group := range groups {
		if playgroundGroup != "" && playgroundGroup != "auto" && group.Group.Code != playgroundGroup {
			continue
		}
		routes, err := ModelGroupRoutes(db, group.Group.ID)
		if err != nil {
			return nil, err
		}
		for _, route := range routes {
			if modelName != "" && route.Model != modelName || limits != nil && !limits[route.Model] {
				continue
			}
			candidate := OrganizationCandidate{Group: group.Group, Route: route, Contract: contract, Terms: group.Terms,
				Auto: auto, CrossGroupRetry: crossGroupRetry}
			price, err := resolver.resolve(candidate)
			if errors.Is(err, ErrContractPrice) {
				continue
			}
			if err != nil {
				return nil, err
			}
			candidate.Price = price
			candidates = append(candidates, candidate)
		}
	}
	if modelName != "" && len(candidates) == 0 {
		return nil, ErrSiteMismatch
	}
	return candidates, nil
}
