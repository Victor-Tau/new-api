package controller

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/management"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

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
		message := common.AccountPasswordRequirements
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

func ListOrganizations(c *gin.Context) {
	if _, _, ok := organizationActor(c, model.SitePlatform); !ok {
		return
	}
	page := common.GetPageQuery(c)
	if domain.Current() == domain.Platform {
		management.Call(c, management.ListOrganizations, 0, "", "", page)
		return
	}
	items, err := management.OrganizationPage(model.DB.WithContext(c.Request.Context()), page)
	if err != nil {
		organizationFailure(c, err)
		return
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
		if err == nil && common.ValidateNewAccountPassword(admin.InitialPassword) != nil {
			err = model.ErrInitialPassword
		}
		if err != nil {
			organizationFailure(c, err)
			return
		}
		if admin.InitialPassword != "" {
			actor.Reason = strings.ReplaceAll(actor.Reason, admin.InitialPassword, "***")
		}
	}
	var routes []string
	if id == 0 {
		var routeErr error
		routes, routeErr = activeSiteRoutes()
		if routeErr != nil {
			organizationFailure(c, routeErr)
			return
		}
	}
	if domain.Current() == domain.Platform {
		management.Call(c, management.WriteOrganization, id, actor.Reason, "", management.OrganizationUpdate{
			Action: request.Action, Name: request.Name, Path: request.PathKey, Admin: admin.MemberInput, InitialPassword: admin.InitialPassword, ReservedRoutes: routes,
			MemberID: request.AdminMemberID, Groups: request.GroupIDs, LimitType: request.LimitType, Limit: request.LimitQuota,
		})
		return
	}
	if id == 0 {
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
	common.ApiSuccess(c, management.OrganizationView(result.Organization, result.Site))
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
	if domain.Current() == domain.Platform {
		management.Call(c, management.ListMembers, orgID, "", "", page)
		return
	}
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
