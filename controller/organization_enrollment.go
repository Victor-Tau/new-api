package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func ManageOrganizationEnrollment(c *gin.Context) {
	actor, site, ok := organizationActor(c, model.SiteOrganization)
	if !ok || site.OrganizationID == nil {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	var request struct {
		Action  string `json:"action"`
		Mode    string `json:"mode"`
		Enabled *bool  `json:"enabled"`
		Reason  string `json:"reason"`
	}
	body, ok := organizationCommand(c, &request)
	if !ok || !authorizeOrganizationCommand(c, actor, *site.OrganizationID, 0, request.Action, body) {
		return
	}
	actor.Reason = request.Reason
	var err error
	result := gin.H{}
	switch {
	case request.Action == "set_registration" && request.Enabled != nil && request.Mode == "":
		err = model.SetOrganizationRegistration(actor, site, *request.Enabled)
	case request.Action == "issue_code" && request.Enabled == nil:
		result["activation_token"], err = model.IssueOrganizationCode(actor, site, request.Mode)
	default:
		err = model.ErrOrganizationInput
	}
	if err != nil {
		organizationFailure(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func OrganizationRegistration(c *gin.Context) {
	enabled, err := model.OrganizationRegistration(model.RequestSite(c.Request.Context()))
	if err != nil {
		organizationFailure(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"enabled": enabled})
}

func RegisterOrganizationMember(c *gin.Context) {
	setAuthNoStore(c)
	var request struct {
		Username string `json:"username"`
		organizationPassword
	}
	if common.DecodeStrictJSON(c.Request.Body, &request) != nil || !request.decode() {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := common.ValidateNewAccountPassword(request.Password); err != nil {
		writeSecurityOperationError(c, err)
		return
	}
	site := model.RequestSite(c.Request.Context())
	if model.RegisterOrganizationMember(site, request.Username, request.Password, "", c.GetString(common.RequestIdKey)) != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	common.ApiSuccess(c, nil)
}
