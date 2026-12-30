package controller

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func organizationActor(c *gin.Context, kind string) (model.Actor, *model.Site, bool) {
	identity, ok := middleware.GetSessionAuthIdentity(c)
	site := model.RequestSite(c.Request.Context())
	if !ok || site == nil || site.Kind != kind {
		c.AbortWithStatus(http.StatusForbidden)
		return model.Actor{}, nil, false
	}
	if _, pat := model.ParseAccessTokenSessionID(identity.SessionID); pat {
		c.AbortWithStatus(http.StatusForbidden)
		return model.Actor{}, nil, false
	}
	return model.Actor{UserID: identity.UserID, SiteID: site.ID, RequestID: c.GetString(common.RequestIdKey)}, site, true
}

func organizationFailure(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrInvalidSitePath), errors.Is(err, model.ErrOrganizationInput):
		c.AbortWithStatus(http.StatusBadRequest)
	case errors.Is(err, model.ErrOrganizationDatabase):
		c.Abort()
		common.ApiErrorStatus(c, http.StatusServiceUnavailable,
			common.NewMessage("Configure ORG_SQL_DSN before creating an organization."),
			gin.H{"code": "ORGANIZATION_DATABASE_REQUIRED"})
	case errors.Is(err, model.ErrInitialPassword), errors.Is(err, common.ErrPasswordLegacyLimit):
		message := "Enter a password of 15–128 characters that is not all whitespace."
		if errors.Is(err, common.ErrPasswordLegacyLimit) {
			message = common.ErrPasswordLegacyLimit.Error()
		}
		c.Abort()
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(message), gin.H{"code": "ORGANIZATION_INITIAL_PASSWORD_INVALID"})
	case errors.Is(err, model.ErrSitePathConflict):
		c.Abort()
		common.ApiErrorStatus(c, http.StatusConflict,
			common.NewMessage("This site path is reserved or already in use. Choose a different path."),
			gin.H{"code": "ORGANIZATION_SITE_PATH_CONFLICT"})
	case errors.Is(err, model.ErrIdentityTaken):
		c.Abort()
		common.ApiErrorStatus(c, http.StatusConflict,
			common.NewMessage("This username or email is already in use. Choose an unused username and use a different email or leave it blank."),
			gin.H{"code": "ORGANIZATION_IDENTITY_CONFLICT"})
	case errors.Is(err, model.ErrSiteMismatch):
		c.AbortWithStatus(http.StatusForbidden)
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.AbortWithStatus(http.StatusNotFound)
	case errors.Is(err, model.ErrActivationRateLimited):
		c.AbortWithStatus(http.StatusTooManyRequests)
	default:
		c.AbortWithStatus(http.StatusInternalServerError)
	}
}

func organizationCommand(c *gin.Context, input any) ([]byte, bool) {
	if source := c.GetHeader("Sec-Fetch-Site"); source != "" && source != "same-origin" {
		c.AbortWithStatus(http.StatusForbidden)
		return nil, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10))
	if err != nil || common.GetJsonType(body) != "object" || common.DecodeStrictJSON(bytes.NewReader(body), input) != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return nil, false
	}
	return body, true
}

func authorizeOrganizationCommand(c *gin.Context, actor model.Actor, orgID, target int, action string, body []byte) bool {
	op, err := service.OrganizationOperation(actor.SiteID, orgID, target, action, body)
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return false
	}
	return middleware.RequireSecurityProof(c, op) != nil
}

func organizationID(c *gin.Context) (int, bool) {
	if c.Param("id") == "" {
		return 0, true
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.AbortWithStatus(http.StatusNotFound)
		return 0, false
	}
	return id, true
}

func organizationView(org model.Organization, site model.Site) gin.H {
	root := common.SiteURL(system_setting.ServerAddress, string(site.PathKey), "")
	return gin.H{"id": org.ID, "name": org.Name, "status": org.Status, "site_id": site.ID, "path_key": string(site.PathKey), "admin_member_id": org.AdminMemberID,
		"billing_timezone": org.BillingTimezone, "policy_version": org.PolicyVersion, "root_url": root, "login_url": root + "sign-in", "base_url": root + "v1"}
}

func ListOrganizations(c *gin.Context) {
	if _, _, ok := organizationActor(c, model.SitePlatform); !ok {
		return
	}
	page := common.GetPageQuery(c)
	var orgs []model.Organization
	db := model.DB.WithContext(c.Request.Context())
	if err := db.Order("id").Offset(page.GetStartIdx()).Limit(page.GetPageSize()).Find(&orgs).Error; err != nil {
		organizationFailure(c, err)
		return
	}
	ids := make([]int, len(orgs))
	for i, org := range orgs {
		ids[i] = org.ID
	}
	var sites []model.Site
	if err := db.Where("kind = ? AND organization_id IN ?", model.SiteOrganization, ids).Find(&sites).Error; err != nil {
		organizationFailure(c, err)
		return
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
		organizationFailure(c, err)
		return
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
			c.AbortWithStatus(http.StatusInternalServerError)
			return
		}
		view := organizationView(org, site)
		if org.AdminMemberID != nil {
			admin := admins[org.ID]
			if admin.ID != *org.AdminMemberID {
				c.AbortWithStatus(http.StatusConflict)
				return
			}
			view["admin_limit_type"] = admin.LimitType
			view["admin_limit_quota"] = admin.LimitQuota
			view["admin_group_ids"] = admin.GroupIDs
		}
		items = append(items, view)
	}
	common.ApiSuccess(c, items)
}

// Only platform provisioning accepts a password. MemberChange intentionally
// embeds the narrower MemberInput so the employee endpoint rejects this field.
type organizationAdminRequest struct {
	model.MemberInput
	Password          string `json:"password"`
	PasswordEncrypted string `json:"password_encrypted"`
	EncryptionKeyID   string `json:"encryption_key_id"`
}

func (r organizationAdminRequest) initialPassword() (string, error) {
	if common.PasswordLoginEncryptionEnabled {
		if r.Password != "" || r.PasswordEncrypted == "" || r.EncryptionKeyID == "" {
			return "", model.ErrInitialPassword
		}
		password, err := common.DecryptPassword(r.PasswordEncrypted, r.EncryptionKeyID)
		if err != nil {
			return "", model.ErrInitialPassword
		}
		return password, nil
	}
	if r.PasswordEncrypted != "" || r.EncryptionKeyID != "" {
		return "", model.ErrInitialPassword
	}
	return r.Password, nil
}

func WriteOrganization(c *gin.Context) {
	actor, _, ok := organizationActor(c, model.SitePlatform)
	if !ok {
		return
	}
	id, ok := organizationID(c)
	if !ok {
		return
	}
	var request struct {
		Action        string                   `json:"action"`
		Name          string                   `json:"name"`
		PathKey       string                   `json:"path_key"`
		Admin         organizationAdminRequest `json:"admin"`
		AdminMemberID int                      `json:"admin_member_id"`
		GroupIDs      []int                    `json:"group_ids"`
		LimitType     string                   `json:"limit_type"`
		LimitQuota    *int64                   `json:"limit_quota"`
		Reason        string                   `json:"reason"`
	}
	body, ok := organizationCommand(c, &request)
	if !ok {
		return
	}
	if id == 0 && request.Action == "" {
		request.Action = "create"
	}
	if id == 0 && request.Action != "create" || id != 0 && (request.Name != "" || request.PathKey != "" ||
		request.Action != "replace_admin" && request.Action != "suspend" && request.Action != "resume" && request.Action != "admin_grants") {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	provision := request.Action == "create" || request.Action == "replace_admin"
	if provision {
		common.OptionMapRWMutex.RLock()
		enabled := common.PasswordLoginEnabled
		common.OptionMapRWMutex.RUnlock()
		if !enabled {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Password login has been disabled by administrator"))
			return
		}
	} else if request.Admin != (organizationAdminRequest{}) {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if request.Action == "admin_grants" {
		if request.AdminMemberID <= 0 || request.GroupIDs == nil ||
			request.LimitQuota == nil || model.ValidateMemberLimit(request.LimitType, *request.LimitQuota) != nil {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
	} else if request.AdminMemberID != 0 || request.GroupIDs != nil || request.LimitType != "" || request.LimitQuota != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if request.Admin.Email != "" {
		email, err := service.ValidateAccountEmail(request.Admin.Email)
		if err != nil {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		request.Admin.Email = email
	}
	actor.Reason = request.Reason
	if !authorizeOrganizationCommand(c, actor, id, request.AdminMemberID, request.Action, body) {
		return
	}
	var result *model.ProvisionResult
	var err error
	admin := model.AdministratorInput{MemberInput: request.Admin.MemberInput}
	if provision {
		admin.InitialPassword, err = request.Admin.initialPassword()
		if err != nil {
			organizationFailure(c, err)
			return
		}
		if admin.InitialPassword != "" {
			actor.Reason = strings.ReplaceAll(actor.Reason, admin.InitialPassword, "***")
		}
	}
	if id == 0 {
		routes, routeErr := activeSiteRoutes()
		if routeErr != nil {
			organizationFailure(c, routeErr)
			return
		}
		result, err = model.ProvisionOrganization(actor, request.Name, request.PathKey, admin, routes)
	} else if request.Action == "admin_grants" {
		result, err = model.SetOrganizationAdminGrants(actor, id, request.AdminMemberID, request.LimitType, *request.LimitQuota, request.GroupIDs)
	} else {
		result, err = model.ChangeOrganization(actor, id, request.Action, admin)
	}
	if err != nil {
		organizationFailure(c, err)
		return
	}
	common.ApiSuccess(c, organizationView(result.Organization, result.Site))
}

func PlatformOrganizationMembers(c *gin.Context) {
	actor, _, ok := organizationActor(c, model.SitePlatform)
	if !ok {
		return
	}
	orgID, ok := organizationID(c)
	if !ok {
		return
	}
	page := common.GetPageQuery(c)
	members, err := model.ListPlatformMembers(c.Request.Context(), actor, orgID, page.GetStartIdx(), page.GetPageSize())
	if err != nil {
		organizationFailure(c, err)
		return
	}
	common.ApiSuccess(c, members)
}

func OrganizationMembers(c *gin.Context) {
	actor, site, ok := organizationActor(c, model.SiteOrganization)
	if !ok {
		return
	}
	id, ok := organizationID(c)
	if !ok {
		return
	}
	if c.Request.Method == http.MethodGet {
		page := common.GetPageQuery(c)
		members, err := model.ListMembers(actor, site, id, page.GetStartIdx(), page.GetPageSize())
		if err != nil {
			organizationFailure(c, err)
			return
		}
		common.ApiSuccess(c, members)
		return
	}
	var request struct {
		model.MemberChange
		Action string `json:"action"`
		Reason string `json:"reason"`
	}
	body, ok := organizationCommand(c, &request)
	if !ok {
		return
	}
	if c.Request.Method == http.MethodPost {
		if request.Action != "" && request.Action != "create_member" {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		request.Action = "create_member"
	} else if id == 0 {
		if request.Action != "batch_disable" && request.Action != "batch_grant" {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
	} else if request.Action == "" {
		request.Action = "update_member"
	}
	if request.Email != "" {
		email, err := service.ValidateAccountEmail(request.Email)
		if err != nil {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		request.Email = email
	}
	actor.Reason = request.Reason
	if !authorizeOrganizationCommand(c, actor, *site.OrganizationID, id, request.Action, body) {
		return
	}
	token, err := model.ManageMembers(actor, site, request.Action, id, request.MemberChange)
	if err != nil {
		organizationFailure(c, err)
		return
	}
	result := gin.H{}
	if token != "" {
		result["activation_token"] = token
	}
	common.ApiSuccess(c, result)
}

func OrganizationMemberGroups(c *gin.Context) {
	actor, site, ok := organizationActor(c, model.SiteOrganization)
	if !ok {
		return
	}
	groups, err := model.ListMemberGroupOptions(actor, site)
	if err != nil {
		organizationFailure(c, err)
		return
	}
	common.ApiSuccess(c, groups)
}

func OrganizationMemberKeys(c *gin.Context) {
	actor, site, ok := organizationActor(c, model.SiteOrganization)
	if !ok {
		return
	}
	id, ok := organizationID(c)
	if !ok {
		return
	}
	keys, err := model.ListMemberKeys(actor, site, id)
	if err != nil {
		organizationFailure(c, err)
		return
	}
	common.ApiSuccess(c, keys)
}
