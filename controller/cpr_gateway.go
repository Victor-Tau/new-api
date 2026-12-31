package controller

import (
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/cprgateway"
	"github.com/QuantumNous/new-api/internal/update"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

var gatewayManager = service.NewGatewayManager()

func gatewaySession(c *gin.Context) bool {
	c.Header("Cache-Control", "no-store")
	_, session := middleware.GetSessionAuthIdentity(c)
	site := c.GetHeader("Sec-Fetch-Site")
	if !session || c.GetInt("role") != common.RoleRootUser || c.GetBool("use_access_token") || (site != "" && site != "same-origin") {
		c.AbortWithStatus(http.StatusForbidden)
		return false
	}
	return true
}

func gatewayError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, cprgateway.ErrSSH), errors.Is(err, cprgateway.ErrTimeout), errors.Is(err, cprgateway.ErrStatus):
		common.ApiErrorT(c, err.Error())
	case errors.Is(err, service.ErrGatewayBusy), errors.Is(err, service.ErrGatewayAlias), errors.Is(err, service.ErrGatewayPackage), errors.Is(err, service.ErrGatewayExists), errors.Is(err, service.ErrGatewayUnknown):
		common.ApiError(c, err)
	default:
		common.ApiErrorT(c, "Database error, please contact the administrator")
	}
}

func ListCPRGateways(c *gin.Context) {
	if !gatewaySession(c) {
		return
	}
	info, err := gatewayManager.List(c.Request.Context())
	if err != nil {
		gatewayError(c, err)
		return
	}
	common.ApiSuccess(c, info)
}

func ProbeCPRGateway(c *gin.Context) {
	if !gatewaySession(c) {
		return
	}
	status, err := gatewayManager.Probe(c.Request.Context(), c.Param("alias"))
	if err != nil {
		gatewayError(c, err)
		return
	}
	common.ApiSuccess(c, status)
}

func ManageCPRGateway(c *gin.Context) {
	if !gatewaySession(c) {
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 2048))
	action, ok := cprgateway.ParseAction(b)
	if err != nil || !ok {
		common.ApiErrorT(c, "Invalid gateway request")
		return
	}
	if middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: service.VerificationScopeCPRGateway, Context: b}) == nil {
		return
	}
	gatewayAdmission.Lock()
	defer gatewayAdmission.Unlock()
	if stackPlatform() {
		s, err := update.StackRequest(c.Request.Context(), nil)
		if err != nil || !s.GatewaysAvailable() {
			gatewayError(c, service.ErrGatewayBusy)
			return
		}
	}
	queued, err := gatewayManager.Manage(c.Request.Context(), action, c.GetInt("id"))
	if err != nil {
		gatewayError(c, err)
		return
	}
	if queued {
		c.JSON(http.StatusAccepted, gin.H{"success": true})
		return
	}
	common.ApiSuccess(c, nil)
}
