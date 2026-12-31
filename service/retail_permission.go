package service

import (
	"maps"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type RetailAccess struct {
	Groups   map[string]string
	Order    []string
	Explicit bool
	Default  string
}

func AvailableRetailGroups() map[string]string {
	result := map[string]string{}
	if s, err := publication.Current(); err == nil && s.Target == domain.Retail {
		for _, g := range s.Groups {
			if g.Enabled {
				result[g.Code] = g.Name
			}
		}
	}
	return result
}

func ValidRetailGrants(groups []string) bool {
	enabled := AvailableRetailGroups()
	for _, code := range groups {
		if _, ok := enabled[code]; !ok {
			return false
		}
		delete(enabled, code)
	}
	return true
}

func resolveRetailAccess(s *publication.Snapshot, userID int, userGroup string, grants *[]string, legacy *dto.LegacyPermissions) RetailAccess {
	out := RetailAccess{Groups: map[string]string{}, Order: []string{}, Explicit: true}
	if s == nil {
		return out
	}
	known := map[string]model.ModelGroupSpec{}
	for _, g := range s.Groups {
		known[g.Code] = g
	}
	if userID == 0 {
		for _, g := range s.Groups {
			if g.Enabled && g.Public {
				out.Groups[g.Code] = g.Name
				out.Order = append(out.Order, g.Code)
			}
		}
		return out
	}
	if grants != nil {
		for _, code := range *grants {
			g, ok := known[code]
			if ok && g.Enabled && !slices.Contains(out.Order, code) {
				out.Groups[code] = g.Name
				out.Order = append(out.Order, code)
			}
		}
		return out
	}
	// A legacy name never grants a new, same-named permission group. Only
	// previously installed (group, model, channel) triples survive publication.
	if legacy == nil {
		if s.Catalog != nil {
			return out
		}
		legacy = legacyPermissions(userGroup)
	}
	return resolveLegacyAccess(known, legacy)
}

func resolveLegacyAccess(known map[string]model.ModelGroupSpec, legacy *dto.LegacyPermissions) RetailAccess {
	out := RetailAccess{Groups: map[string]string{}, Order: slices.Clone(legacy.Auto), Default: legacy.Default}
	for _, code := range legacy.Groups {
		out.Groups[code] = code
	}
	for code := range out.Groups {
		if _, defined := known[code]; defined || code != "auto" && !ratio_setting.ContainsGroupRatio(code) {
			delete(out.Groups, code)
		}
	}
	out.Order = slices.DeleteFunc(out.Order, func(code string) bool { _, ok := out.Groups[code]; return !ok })
	return out
}

// RetailAccessForUser is shared by the directory, preview and request paths.
// Default membership is computed from the applied snapshot, never persisted
// as an individual grant. An old empty assignment is kept closed until review.
func RetailAccessForUser(s *publication.Snapshot, id int, group string, settings dto.UserSetting) RetailAccess {
	grants, legacy := settings.PermissionGroups, settings.LegacyPermissions
	out := resolveRetailAccess(s, id, group, grants, legacy)
	if s == nil || id <= 0 {
		return out
	}
	if legacy != nil && grants != nil {
		old := resolveRetailAccess(s, id, group, nil, legacy)
		maps.Copy(out.Groups, old.Groups)
		out.Order = append(out.Order, old.Order...)
		out.Default = old.Default
	}
	prefs, _ := model.RetailPreferences(settings)
	for _, g := range s.Groups {
		if !g.Enabled || !g.RetailDefault || slices.Contains(prefs.Excluded, g.Code) || prefs.Closed && !slices.Contains(prefs.Inherited, g.Code) {
			continue
		}
		if _, ok := out.Groups[g.Code]; !ok {
			out.Groups[g.Code] = g.Name
			out.Order = append(out.Order, g.Code)
			out.Explicit = true
		}
	}
	return out
}

func RequestRetailAccess(c *gin.Context, userGroup string) RetailAccess {
	if domain.Current() != domain.Retail {
		return RetailAccess{Groups: GetUserUsableGroups(userGroup), Order: GetUserAutoGroup(userGroup)}
	}
	s, err := publication.Current()
	if err != nil || s.Target != domain.Retail {
		return RetailAccess{Explicit: true}
	}
	id := c.GetInt("id")
	var settings dto.UserSetting
	if id > 0 {
		value, ok := common.GetContextKeyType[dto.UserSetting](c, constant.ContextKeyUserSetting)
		if !ok {
			user, err := model.GetUserCache(id)
			if err != nil || user.Status != common.UserStatusEnabled {
				return RetailAccess{Explicit: true}
			}
			value = user.GetSetting()
			userGroup = user.Group
		}
		settings = value
	}
	return RetailAccessForUser(s, id, userGroup, settings)
}

func (a RetailAccess) Allows(group string) bool {
	if group == "auto" && a.Explicit {
		return len(a.Order) > 0
	}
	_, ok := a.Groups[group]
	return ok
}

func (a RetailAccess) Select(groups []string) []string {
	out := []string{}
	for _, code := range groups {
		if code != "" && code != "auto" && a.Allows(code) && !slices.Contains(out, code) && (a.Explicit || ratio_setting.ContainsGroupRatio(code)) {
			out = append(out, code)
			if len(out) >= setting.GetMaxTokenAutoGroups() {
				break
			}
		}
	}
	return out
}

func RetailChannelAllowed(c *gin.Context, group, name string, id int) bool {
	if domain.Current() != domain.Retail || name == "" {
		return true
	}
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	if group == "auto" {
		return model.IsChannelEnabledForAnyGroupModel(GetRequestAutoGroups(c, userGroup), name, id)
	}
	return RequestRetailAccess(c, userGroup).Allows(group) && model.IsChannelEnabledForGroupModel(group, name, id)
}

func legacyPermissions(group string) *dto.LegacyPermissions {
	return &dto.LegacyPermissions{Groups: slices.Sorted(maps.Keys(GetUserUsableGroups(group))), Auto: GetUserAutoGroup(group), Default: ratio_setting.BillingGroup(group)}
}

// The retail writer calls this before enabling growth or accepting traffic.
// New accounts start with an explicit empty grant. A later membership change
// never recomputes old rights from a VIP level or subscription.
func FreezeLegacyPermissions(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var users []model.User
		return tx.Select("id", "group", "setting").Where("NOT jsonb_exists_any(COALESCE(NULLIF(setting,''),'{}')::jsonb,ARRAY['permission_groups','legacy_permissions'])").FindInBatches(&users, 256, func(_ *gorm.DB, _ int) error {
			for _, u := range users {
				raw, err := common.Marshal(legacyPermissions(u.Group))
				if err != nil {
					return err
				}
				if err := tx.Model(&model.User{}).Where("id=?", u.Id).UpdateColumn("setting", gorm.Expr("jsonb_set(COALESCE(NULLIF(setting,''),'{}')::jsonb,'{legacy_permissions}',?::jsonb)::text", string(raw))).Error; err != nil {
					return err
				}
			}
			return nil
		}).Error
	})
}

// Models retains all authorization sources while counting a public name once.
func (a RetailAccess) Models(index map[string][]string) map[string][]string {
	result := map[string][]string{}
	for _, code := range slices.Sorted(maps.Keys(a.Groups)) {
		for _, name := range index[code] {
			result[name] = append(result[name], code)
		}
	}
	return result
}

// Existing legacy groups can be used as filters, but never as new grants.
func LegacyRetailFilters(tx *gorm.DB, s *publication.Snapshot) ([]string, error) {
	if s == nil {
		return []string{}, nil
	}
	var codes []string
	err := tx.Model(&model.User{}).Where("account_type=? AND organization_id=0", model.AccountPersonal).
		Select("DISTINCT jsonb_array_elements_text(NULLIF(COALESCE(NULLIF(setting,''),'{}')::jsonb->'legacy_permissions'->'groups','null'::jsonb)) AS code").
		Order("code").Scan(&codes).Error
	if err != nil {
		return nil, err
	}
	known := map[string]model.ModelGroupSpec{}
	for _, g := range s.Groups {
		known[g.Code] = g
	}
	legacy := resolveLegacyAccess(known, &dto.LegacyPermissions{Groups: codes})
	return slices.Sorted(maps.Keys(legacy.Groups)), nil
}

// Apply membership before pagination. The SQL mirrors RetailAccessForUser,
// including fail-closed migration of ambiguous empty arrays.
func FilterRetailPermission(tx *gorm.DB, s *publication.Snapshot, code string) *gorm.DB {
	if code == "" {
		return tx
	}
	if s == nil {
		return tx.Where("FALSE")
	}
	const data = "COALESCE(NULLIF(setting,''),'{}')::jsonb"
	const pref = "(" + data + "->'permission_preferences')"
	const granted = "jsonb_exists(" + data + "->'permission_groups',?)"
	for _, g := range s.Groups {
		if g.Code != code {
			continue
		}
		if !g.Enabled {
			return tx.Where("FALSE")
		}
		if !g.RetailDefault {
			return tx.Where(granted, code)
		}
		const inherits = `(CASE WHEN ` + pref + ` IS NULL THEN
 jsonb_array_length(COALESCE(NULLIF(` + data + `->'permission_groups','null'::jsonb),NULLIF(` + data + `->'legacy_permissions'->'groups','null'::jsonb),'[]')) > 0
 ELSE NOT COALESCE((` + pref + `->>'closed')::boolean,false) OR COALESCE(jsonb_exists(` + pref + `->'inherited',?),false) END)
 AND NOT COALESCE(jsonb_exists(` + pref + `->'excluded',?),false)`
		return tx.Where("("+granted+" OR ("+inherits+"))", code, code, code)
	}
	if code != "auto" && !ratio_setting.ContainsGroupRatio(code) {
		return tx.Where("FALSE")
	}
	return tx.Where("jsonb_exists("+data+"->'legacy_permissions'->'groups',?)", code)
}
