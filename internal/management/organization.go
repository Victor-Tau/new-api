package management

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func OrganizationView(org model.Organization, site model.Site) gin.H {
	root := common.SiteURL(system_setting.ServerAddress, string(site.PathKey), "")
	return gin.H{"id": org.ID, "name": org.Name, "status": org.Status, "site_id": site.ID, "path_key": string(site.PathKey), "admin_member_id": org.AdminMemberID,
		"billing_timezone": org.BillingTimezone, "policy_version": org.PolicyVersion, "root_url": root, "login_url": root + "sign-in", "base_url": root + "v1"}
}

func OrganizationPage(db *gorm.DB, page *common.PageInfo) ([]gin.H, error) {
	var orgs []model.Organization

	if err := db.Order("id").Offset(page.GetStartIdx()).Limit(page.GetPageSize()).Find(&orgs).Error; err != nil {
		return nil, err
	}
	ids := make([]int, len(orgs))
	for i, org := range orgs {
		ids[i] = org.ID
	}
	var sites []model.Site
	if err := db.Where("kind = ? AND organization_id IN ?", model.SiteOrganization, ids).Find(&sites).Error; err != nil {
		return nil, err
	}
	byID := make(map[int]model.Site)
	for _, site := range sites {
		byID[*site.OrganizationID] = site
	}
	// Fetch only administrator grants for this page, without exposing user
	// details or making a separate query for every organization.
	var grants []struct {
		OrganizationID int
		MemberID       int
		LimitType      string
		LimitQuota     int64
		ModelGroupID   *int
	}
	if err := db.Table("organization_members m").
		Select("m.organization_id, m.id AS member_id, m.limit_type, m.limit_quota, g.model_group_id").
		Joins("JOIN organizations o ON o.id = m.organization_id AND o.admin_member_id = m.id").
		Joins("LEFT JOIN organization_member_groups g ON g.organization_id = m.organization_id AND g.member_id = m.id").
		Where("m.organization_id IN ?", ids).Order("m.organization_id, g.model_group_id").Scan(&grants).Error; err != nil {
		return nil, err
	}
	admins := make(map[int]model.MemberView, len(orgs))
	for _, grant := range grants {
		admin := admins[grant.OrganizationID]
		if admin.ID == 0 {
			admin = model.MemberView{ID: grant.MemberID, LimitType: grant.LimitType, LimitQuota: grant.LimitQuota, GroupIDs: []int{}}
		}
		if grant.ModelGroupID != nil {
			admin.GroupIDs = append(admin.GroupIDs, *grant.ModelGroupID)
		}
		admins[grant.OrganizationID] = admin
	}
	items := make([]gin.H, 0, len(orgs))
	for _, org := range orgs {
		site, ok := byID[org.ID]
		if !ok {
			return nil, model.ErrSiteMismatch
		}
		view := OrganizationView(org, site)
		if org.AdminMemberID != nil {
			admin := admins[org.ID]
			if admin.ID != *org.AdminMemberID {
				return nil, model.ErrOrganizationConflict
			}
			view["admin_limit_type"] = admin.LimitType
			view["admin_limit_quota"] = admin.LimitQuota
			view["admin_group_ids"] = admin.GroupIDs
		}
		items = append(items, view)
	}
	return items, nil
}
