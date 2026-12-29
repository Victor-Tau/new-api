package controller

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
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
	case errors.Is(err, model.ErrSitePathConflict), errors.Is(err, model.ErrIdentityTaken):
		c.AbortWithStatus(http.StatusConflict)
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
	root := strings.TrimRight(system_setting.ServerAddress, "/") + "/" + url.PathEscape(string(site.PathKey)) + "/"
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
	items := make([]gin.H, 0, len(orgs))
	for _, org := range orgs {
		site, ok := byID[org.ID]
		if !ok {
			c.AbortWithStatus(http.StatusInternalServerError)
			return
		}
		items = append(items, organizationView(org, site))
	}
	common.ApiSuccess(c, items)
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
		Action  string            `json:"action"`
		Name    string            `json:"name"`
		PathKey string            `json:"path_key"`
		Admin   model.MemberInput `json:"admin"`
		Reason  string            `json:"reason"`
	}
	body, ok := organizationCommand(c, &request)
	if !ok {
		return
	}
	if id == 0 && request.Action == "" {
		request.Action = "create"
	}
	if id == 0 && request.Action != "create" || id != 0 && (request.Name != "" || request.PathKey != "" ||
		request.Action != "replace_admin" && request.Action != "suspend" && request.Action != "resume") {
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
	if !authorizeOrganizationCommand(c, actor, id, 0, request.Action, body) {
		return
	}
	var result *model.ProvisionResult
	var err error
	if id == 0 {
		routes, routeErr := activeSiteRoutes()
		if routeErr != nil {
			organizationFailure(c, routeErr)
			return
		}
		result, err = model.ProvisionOrganization(actor, request.Name, request.PathKey, request.Admin, routes)
	} else {
		result, err = model.ChangeOrganization(actor, id, request.Action, request.Admin)
	}
	if err != nil {
		organizationFailure(c, err)
		return
	}
	view := organizationView(result.Organization, result.Site)
	if result.ActivationToken != "" {
		view["activation_token"] = result.ActivationToken
	}
	common.ApiSuccess(c, view)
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
