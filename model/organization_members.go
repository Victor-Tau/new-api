package model

import (
	"context"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type MemberChange struct {
	MemberInput
	Limit     *int64 `json:"limit,omitempty"`
	GroupIDs  *[]int `json:"group_ids,omitempty"`
	MemberIDs []int  `json:"member_ids,omitempty"`
	KeyID     int    `json:"key_id,omitempty"`
}

type MemberView struct {
	ID          int    `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Status      string `json:"status"`
	LimitType   string `json:"limit_type"`
	LimitQuota  int64  `json:"limit_quota"`
	GroupIDs    []int  `json:"group_ids" gorm:"-"`
	Admin       bool   `json:"admin"`
	Version     int64  `json:"version"`
}

func lockMemberSite(tx *gorm.DB, site *Site) (*Organization, error) {
	var org Organization
	if err := lockForUpdate(tx).Where("id = ? AND status = ?", *site.OrganizationID, "active").Take(&org).Error; err != nil {
		return nil, err
	}
	if org.AdminMemberID == nil {
		return nil, gorm.ErrRecordNotFound
	}
	var current Site
	if err := lockForUpdate(tx).Where("id = ? AND organization_id = ? AND kind = ? AND status = ?",
		site.ID, org.ID, SiteOrganization, "active").Take(&current).Error; err != nil {
		return nil, err
	}
	return &org, nil
}

// RequireMemberAdmin rechecks the current assignment under the organization
// lock, so a concurrent handover cannot leave an outgoing administrator in charge.
func RequireMemberAdmin(tx *gorm.DB, actor Actor, site *Site) error {
	if site == nil || site.Kind != SiteOrganization || actor.SiteID != site.ID || actor.SiteID <= 0 ||
		actor.UserID <= 0 || site.OrganizationID == nil || *site.OrganizationID <= 0 || site.Status != "active" {
		return gorm.ErrRecordNotFound
	}
	org, err := lockMemberSite(tx, site)
	if err != nil {
		return err
	}
	binding, err := ResolveSiteUser(tx, site, actor.UserID)
	if err != nil || binding.MemberID != *org.AdminMemberID {
		return gorm.ErrRecordNotFound
	}
	return nil
}

type PlatformMemberView struct {
	MemberView
	UserID   int    `json:"user_id"`
	Revision string `json:"-"`
}

func ListPlatformMembers(ctx context.Context, actor Actor, orgID, offset, limit int) ([]PlatformMemberView, error) {
	if orgID <= 0 {
		return nil, ErrOrganizationInput
	}
	var views []PlatformMemberView
	err := actor.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requirePlatformActor(tx, actor); err != nil {
			return err
		}
		var org Organization
		if err := lockForUpdate(tx).Select("id").Where("id = ? AND status IN ?", orgID, []string{"active", "suspended"}).Take(&org).Error; err != nil {
			return err
		}
		var err error
		views, err = listMemberPage(tx, org.ID, 0, offset, limit)
		return err
	})
	if err != nil {
		return nil, err
	}
	return views, nil
}

func ListMembers(actor Actor, site *Site, memberID, offset, limit int) ([]MemberView, error) {
	var page []PlatformMemberView
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := RequireMemberAdmin(tx, actor, site); err != nil {
			return err
		}
		var err error
		page, err = listMemberPage(tx, *site.OrganizationID, memberID, offset, limit)
		return err
	})
	if err != nil {
		return nil, err
	}
	// The organization console identifies employees only by member ID.
	views := make([]MemberView, len(page))
	for i := range page {
		views[i] = page[i].MemberView
	}
	return views, nil
}

// Both callers authorize and lock the selected organization before reading
// its administrator assignment, members and grants.
func listMemberPage(tx *gorm.DB, orgID, memberID, offset, limit int) ([]PlatformMemberView, error) {
	if orgID <= 0 || memberID < 0 || offset < 0 || limit <= 0 || limit > 100 {
		return nil, ErrOrganizationInput
	}
	views := []PlatformMemberView{}
	names := "users.username, users.display_name"
	if organizationDB != nil {
		names = "users.revision"
	}
	query := organizationAccounts(tx).
		Select("m.id, m.user_id, "+names+", m.status, m.limit_type, m.limit_quota, m.version, (m.id = COALESCE(o.admin_member_id, 0)) AS admin").
		Joins("JOIN organization_members m ON m.user_id = users.id AND m.organization_id = users.organization_id").
		Joins("JOIN organizations o ON o.id = m.organization_id").
		Where("m.organization_id = ? AND users.account_type = ? AND users.role = ?", orgID, AccountOrganization, common.RoleCommonUser)
	if memberID != 0 {
		query = query.Where("m.id = ?", memberID)
	}
	if err := query.Order("m.id").Offset(offset).Limit(limit).Scan(&views).Error; err != nil {
		return nil, err
	}
	if len(views) == 0 {
		if memberID != 0 {
			return nil, gorm.ErrRecordNotFound
		}
		return views, nil
	}
	if err := loadMemberNames(tx, orgID, views); err != nil {
		return nil, err
	}
	ids := make([]int, len(views))
	byID := make(map[int]*PlatformMemberView, len(views))
	for i := range views {
		views[i].GroupIDs = []int{}
		ids[i] = views[i].ID
		byID[ids[i]] = &views[i]
	}
	var grants []OrganizationMemberGroup
	if err := tx.Where("organization_id = ? AND member_id IN ?", orgID, ids).Order("model_group_id").Find(&grants).Error; err != nil {
		return nil, err
	}
	for _, grant := range grants {
		view := byID[grant.MemberID]
		view.GroupIDs = append(view.GroupIDs, grant.ModelGroupID)
	}
	return views, nil
}

// Grant nothing without a current contract explicitly covering every group.
func validateMemberGroups(tx *gorm.DB, orgID int, ids []int) error {
	if len(ids) == 0 {
		return nil
	}
	contract, err := activeOrganizationContract(tx, orgID)
	if err == ErrSiteMismatch {
		return ErrOrganizationInput
	}
	if err != nil {
		return err
	}
	var count int64
	if err := enabledContractGroups(tx, contract.ID).Where("g.id IN ?", ids).Count(&count).Error; err != nil {
		return err
	}
	if count != int64(len(ids)) {
		return ErrOrganizationInput
	}
	return nil
}

func memberTargets(action string, targetID int, input MemberChange) ([]int, error) {
	if action == "create_member" {
		if targetID != 0 || input.Limit != nil || input.KeyID != 0 || len(input.MemberIDs) != 0 {
			return nil, ErrOrganizationInput
		}
		return nil, nil
	}
	if input.Username != "" || input.DisplayName != "" || input.Email != "" || input.LimitQuota != 0 {
		return nil, ErrOrganizationInput
	}
	if action != "update_member" && (input.Limit != nil || input.LimitType != "") ||
		action != "update_member" && action != "batch_grant" && input.GroupIDs != nil ||
		action != "disable_key" && input.KeyID != 0 {
		return nil, ErrOrganizationInput
	}
	switch action {
	case "batch_disable", "batch_grant":
		if targetID != 0 || len(input.MemberIDs) == 0 || len(input.MemberIDs) > 100 ||
			action == "batch_grant" && input.GroupIDs == nil {
			return nil, ErrOrganizationInput
		}
		ids := slices.Clone(input.MemberIDs)
		slices.Sort(ids)
		if ids[0] <= 0 || len(slices.Compact(ids)) != len(ids) {
			return nil, ErrOrganizationInput
		}
		return ids, nil
	case "update_member":
		if input.Limit == nil && input.LimitType == "" && input.GroupIDs == nil {
			return nil, ErrOrganizationInput
		}
	case "disable_key":
		if input.KeyID <= 0 {
			return nil, ErrOrganizationInput
		}
	case "disable_member", "restore_member", "resend_activation":
	default:
		return nil, ErrOrganizationInput
	}
	if targetID <= 0 || len(input.MemberIDs) != 0 {
		return nil, ErrOrganizationInput
	}
	return []int{targetID}, nil
}

// ManageMembers never returns a credential from a rolled-back transaction.
func ManageMembers(actor Actor, site *Site, action string, targetID int, input MemberChange) (string, error) {
	ids, err := memberTargets(action, targetID, input)
	if err != nil {
		return "", err
	}
	var activation string
	var refresh []int
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := RequireMemberAdmin(tx, actor, site); err != nil {
			return err
		}
		orgID := *site.OrganizationID
		var members []OrganizationMember
		if len(ids) > 0 {
			// Resolve the complete set before making any change or invalidating a cache.
			accounts := employeeAccounts(tx, actor, orgID)
			if err := lockForUpdate(tx).Where("organization_id = ? AND id IN ? AND user_id IN (?)", orgID, ids, accounts).
				Order("id").Find(&members).Error; err != nil {
				return err
			}
			if len(members) != len(ids) {
				return gorm.ErrRecordNotFound
			}
		}
		if input.GroupIDs != nil {
			if err := validateMemberGroups(tx, orgID, *input.GroupIDs); err != nil {
				return err
			}
		}
		if action == "create_member" {
			member, err := createPendingMember(tx, site, input.MemberInput, "")
			if err != nil {
				return err
			}
			binding := site.Binding()
			binding.MemberID = member.ID
			activation, err = IssueMemberActivation(tx, binding)
			if err != nil {
				return err
			}
			members = append(members, *member)
		}
		for _, member := range members {
			binding := SiteBinding{SiteID: site.ID, OrganizationID: orgID, MemberID: member.ID}
			var before, after string
			var err error
			if action != "create_member" {
				before, err = memberAuditSnapshot(tx, member, binding, input.KeyID)
				if err != nil {
					return err
				}
			}
			switch action {
			case "create_member", "update_member", "batch_grant":
				err = applyMemberGrants(tx, member, input, action == "create_member")
			case "disable_member", "batch_disable", "restore_member":
				err = SetMemberEnabled(tx, binding, action == "restore_member")
			case "resend_activation":
				activation, err = IssueMemberActivation(tx, binding)
			case "disable_key":
				err = disableMemberKey(tx, binding, member.UserID, input.KeyID)
			}
			if err != nil {
				return err
			}
			if action != "create_member" && action != "resend_activation" && action != "disable_key" {
				refresh = append(refresh, member.UserID)
			}
			after, err = memberAuditSnapshot(tx, member, binding, input.KeyID)
			if err != nil {
				return err
			}
			if err := WriteOrganizationAudit(tx, actor, orgID, member.ID, action, before, after); err != nil {
				return err
			}
		}
		return tx.Model(&Organization{}).Where("id = ?", orgID).UpdateColumn("policy_version", gorm.Expr("policy_version + 1")).Error
	})
	if err != nil {
		return "", err
	}
	for _, id := range refresh {
		if err := PublishUserAuthCache(id); err != nil {
			return "", err
		}
	}
	return activation, nil
}

func applyMemberGrants(tx *gorm.DB, member OrganizationMember, input MemberChange, creating bool) error {
	if !creating {
		kind, quota := member.LimitType, member.LimitQuota
		if input.LimitType != "" {
			kind = input.LimitType
		}
		if input.Limit != nil {
			quota = *input.Limit
		}
		if err := ValidateMemberLimit(kind, quota); err != nil {
			return err
		}
		result := tx.Model(&OrganizationMember{}).Where("id = ? AND organization_id = ? AND version = ?", member.ID, member.OrganizationID, member.Version).
			Updates(map[string]any{"limit_type": kind, "limit_quota": quota, "version": gorm.Expr("version + 1")})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrUserAuthVersionConflict
		}
		if _, err := IncrementUserAuthVersionWithTx(tx, member.UserID); err != nil {
			return err
		}
	}
	if input.GroupIDs == nil {
		return nil
	}
	if err := tx.Where("organization_id = ? AND member_id = ?", member.OrganizationID, member.ID).Delete(&OrganizationMemberGroup{}).Error; err != nil {
		return err
	}
	for _, groupID := range *input.GroupIDs {
		if err := tx.Create(&OrganizationMemberGroup{OrganizationID: member.OrganizationID, MemberID: member.ID, ModelGroupID: groupID}).Error; err != nil {
			return err
		}
	}
	return nil
}

func memberKeyQuery(tx *gorm.DB, b SiteBinding, userID, keyID int) *gorm.DB {
	return tx.Model(&Token{}).Where("id = ? AND site_id = ? AND organization_id = ? AND member_id = ? AND user_id = ?",
		keyID, b.SiteID, b.OrganizationID, b.MemberID, userID)
}

func disableMemberKey(tx *gorm.DB, b SiteBinding, userID, keyID int) error {
	var key Token
	if err := lockForUpdate(memberKeyQuery(tx, b, userID, keyID)).Select(commonKeyCol).Take(&key).Error; err != nil {
		return err
	}
	if err := invalidateTokenCacheForMutation(key.Key); err != nil {
		return err
	}
	return memberKeyQuery(tx, b, userID, keyID).Update("status", common.TokenStatusDisabled).Error
}

func memberAuditSnapshot(tx *gorm.DB, member OrganizationMember, b SiteBinding, keyID int) (string, error) {
	var snapshot struct {
		Status     string `json:"status"`
		LimitType  string `json:"limit_type"`
		LimitQuota int64  `json:"limit_quota"`
		GroupIDs   []int  `json:"group_ids" gorm:"-"`
		KeyID      int    `json:"key_id,omitempty" gorm:"-"`
		KeyStatus  int    `json:"key_status,omitempty" gorm:"-"`
	}
	if err := tx.Model(&OrganizationMember{}).Select("status", "limit_type", "limit_quota").
		Where("organization_id = ? AND id = ?", member.OrganizationID, member.ID).Take(&snapshot).Error; err != nil {
		return "", err
	}
	if err := tx.Model(&OrganizationMemberGroup{}).Where("organization_id = ? AND member_id = ?", member.OrganizationID, member.ID).
		Order("model_group_id").Pluck("model_group_id", &snapshot.GroupIDs).Error; err != nil {
		return "", err
	}
	if keyID > 0 {
		var key Token
		if err := memberKeyQuery(tx, b, member.UserID, keyID).Select("status").Take(&key).Error; err != nil {
			return "", err
		}
		snapshot.KeyID, snapshot.KeyStatus = keyID, key.Status
	}
	data, err := common.Marshal(snapshot)
	return string(data), err
}

// The administrator can assign any enabled group in the current contract,
// independently of their own inference permissions.
type MemberGroupOption struct {
	ID   int    `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

func ListMemberGroupOptions(actor Actor, site *Site) ([]MemberGroupOption, error) {
	options := []MemberGroupOption{}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := RequireMemberAdmin(tx, actor, site); err != nil {
			return err
		}
		contract, err := activeOrganizationContract(tx, *site.OrganizationID)
		if err == ErrSiteMismatch {
			return nil
		}
		if err != nil {
			return err
		}
		return enabledContractGroups(tx, contract.ID).
			Select("g.id, g.code, g.name").Order("t.position, g.id").Scan(&options).Error
	})
	if err != nil {
		return nil, err
	}
	return options, nil
}

func enabledContractGroups(tx *gorm.DB, contractID int) *gorm.DB {
	return tx.Table("contract_groups t").Joins("JOIN model_groups g ON g.id = t.model_group_id").
		Where("t.contract_id = ? AND t.enabled = ? AND g.enabled = ?", contractID, true, true)
}

type MemberKeyView struct {
	ID            int    `json:"id"`
	Name          string `json:"name"`
	Key           string `json:"key"`
	Status        int    `json:"status"`
	UsedQuota     int    `json:"used_quota"`
	ReservedQuota int64  `json:"reserved_quota"`
}

func ListMemberKeys(actor Actor, site *Site, memberID int) ([]MemberKeyView, error) {
	keys := []MemberKeyView{}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := RequireMemberAdmin(tx, actor, site); err != nil {
			return err
		}
		orgID := *site.OrganizationID
		var member OrganizationMember
		if err := tx.Where("organization_id = ? AND id = ? AND user_id IN (?)",
			orgID, memberID, employeeAccounts(tx, actor, orgID)).Take(&member).Error; err != nil {
			return err
		}
		var tokens []Token
		if err := tx.Select("id, name, "+commonKeyCol+", status, used_quota, reserved_quota").
			Where("site_id = ? AND organization_id = ? AND member_id = ? AND user_id = ?",
				site.ID, orgID, member.ID, member.UserID).Order("id").Find(&tokens).Error; err != nil {
			return err
		}
		for _, token := range tokens {
			keys = append(keys, MemberKeyView{
				ID: token.Id, Name: token.Name, Key: token.GetMaskedKey(), Status: token.Status,
				UsedQuota: token.UsedQuota, ReservedQuota: token.ReservedQuota,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return keys, nil
}

func employeeAccounts(tx *gorm.DB, actor Actor, orgID int) *gorm.DB {
	return organizationAccounts(tx).Select("id").Where("account_type = ? AND organization_id = ? AND role = ? AND id <> ?",
		AccountOrganization, orgID, common.RoleCommonUser, actor.UserID)
}

// Only a platform operator can change the administrator's own permissions.
// The proof names the displayed member, so a handover invalidates an open form.
func SetOrganizationAdminGrants(actor Actor, orgID, memberID int, limitType string, limitQuota int64, groupIDs []int) (*ProvisionResult, error) {
	if orgID <= 0 || memberID <= 0 || groupIDs == nil || ValidateMemberLimit(limitType, limitQuota) != nil {
		return nil, ErrOrganizationInput
	}
	var result ProvisionResult
	err := actor.db().Transaction(func(tx *gorm.DB) error {
		if err := requirePlatformActor(tx, actor); err != nil {
			return err
		}
		if err := tx.Where("organization_id = ? AND kind = ?", orgID, SiteOrganization).Take(&result.Site).Error; err != nil {
			return err
		}
		binding := result.Site.Binding()
		binding.MemberID = memberID
		org, member, _, err := lockActivationTarget(tx, binding)
		if err != nil {
			return err
		}
		if org.AdminMemberID == nil || *org.AdminMemberID != memberID ||
			(member.Status != MemberActive && member.Status != MemberPending) {
			return gorm.ErrRecordNotFound
		}
		if err := validateMemberGroups(tx, orgID, groupIDs); err != nil {
			return err
		}
		before, err := memberAuditSnapshot(tx, *member, binding, 0)
		if err != nil {
			return err
		}
		input := MemberChange{MemberInput: MemberInput{LimitType: limitType}, Limit: &limitQuota, GroupIDs: &groupIDs}
		if err := applyMemberGrants(tx, *member, input, false); err != nil {
			return err
		}
		after, err := memberAuditSnapshot(tx, *member, binding, 0)
		if err != nil {
			return err
		}
		if err := tx.Model(org).UpdateColumn("policy_version", gorm.Expr("policy_version + 1")).Error; err != nil {
			return err
		}
		if err := tx.First(&result.Organization, orgID).Error; err != nil {
			return err
		}
		if err := tx.First(&result.Member, memberID).Error; err != nil {
			return err
		}
		return WriteOrganizationAudit(tx, actor, orgID, memberID, "organization.admin_grants", before, after)
	})
	if err != nil {
		return nil, err
	}
	if err := actor.refreshAuth(result.Member.UserID); err != nil {
		return nil, err
	}
	return &result, nil
}
