package controller

import (
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/update"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func SystemReleases(c *gin.Context) {
	channel := c.DefaultQuery("channel", update.Channel(common.Version))
	r, err := update.Check(c.Request.Context(), channel, false)
	if err != nil {
		common.ApiErrorMsg(c, "Failed to check for updates")
		return
	}
	releases := []*update.Release{}
	if r != nil {
		releases = append(releases, r)
	}
	common.ApiSuccess(c, releases)
}

func SystemUpdateStatus(c *gin.Context) {
	s, err := update.Status()
	if err != nil {
		common.ApiErrorMsg(c, "Cannot read update status")
		return
	}
	common.ApiSuccess(c, gin.H{"state": s, "managed": update.Managed, "enabled": update.Enabled(), "commit": update.Commit, "built_at": update.BuildTime, "version": common.Version, "channel": update.Channel(common.Version)})
}

func StartSystemUpdate(c *gin.Context) {
	if _, ok := middleware.GetSessionAuthIdentity(c); !ok || (c.GetHeader("Sec-Fetch-Site") != "" && c.GetHeader("Sec-Fetch-Site") != "same-origin") {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	var action update.Action
	if common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 2048), &action) != nil || !action.Valid() {
		common.ApiErrorMsg(c, "Invalid update request")
		return
	}
	payload, err := common.Marshal(action)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: service.VerificationScopeSystemUpdate, Context: payload}) == nil {
		return
	}
	s, err := update.Start(action)
	common.SysLog(fmt.Sprintf("system update user=%d action=%s target=%s accepted=%t", c.GetInt("id"), action.Action, action.Target, err == nil))
	if err != nil {
		common.ApiErrorMsg(c, "Update unavailable. Check the current version and try again.")
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "data": s})
}
