package controller

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/update"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"golang.org/x/mod/semver"
)

func SystemReleases(c *gin.Context) {
	r, err := update.Check(c.Request.Context(), false)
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
	common.ApiSuccess(c, gin.H{"state": s, "managed": update.Managed, "enabled": update.Enabled(), "commit": update.Commit, "built_at": update.BuildTime, "version": common.Version})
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
	var cancelRollback func()
	if action.Action == "rollback" && semver.Compare(action.Target, "v0.2.1") < 0 {
		cancelRollback, err = model.PrepareLegacyTopUpRollback(c.Request.Context())
		if err != nil {
			common.SysLog(fmt.Sprintf("system update user=%d action=rollback target=%s accepted=false reason=%v", c.GetInt("id"), action.Target, err))
			if errors.Is(err, model.ErrIncompatibleTopUp) {
				common.ApiErrorT(c, "Resolve pending top-ups that the previous version cannot credit correctly before rolling back.")
			} else {
				common.ApiErrorT(c, "Could not verify pending top-ups. Try rolling back again later.")
			}
			return
		}
	}
	s, err := update.Start(action)
	if err != nil && cancelRollback != nil {
		cancelRollback()
	}
	common.SysLog(fmt.Sprintf("system update user=%d action=%s target=%s accepted=%t", c.GetInt("id"), action.Action, action.Target, err == nil))
	if errors.Is(err, update.ErrRollbackUnsupported) {
		common.ApiErrorT(c, "This version does not support rolling back to the previous version.")
		return
	}
	if errors.Is(err, update.ErrRollbackTargetUnavailable) {
		common.ApiErrorT(c, "The previous version is missing or could not be verified. The service was not restarted.")
		return
	}
	if err != nil {
		common.ApiErrorMsg(c, "Update unavailable. Check the current version and try again.")
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "data": s})
}
