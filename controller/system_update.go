package controller

import (
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/update"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"golang.org/x/mod/semver"
)

// Coordinate admission with manual deployments. Once restart is accepted
// the host owns the job, including when the platform process is stopped.
var gatewayAdmission sync.Mutex

func stackPlatform() bool { return domain.Current() == domain.Platform && update.Coordinated() }

func SystemReleases(c *gin.Context) {
	var r *update.Release
	var err error
	if stackPlatform() {
		r, err = update.CheckStack(c.Request.Context())
	} else {
		r, err = update.Check(c.Request.Context(), false)
	}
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
	coordinated := stackPlatform()
	var s update.State
	var err error
	managed, enabled := update.Managed, update.Enabled()
	if coordinated {
		s, err = update.StackRequest(c.Request.Context(), nil)
		managed, enabled = true, update.PublicKey != "" && s.Phase != "recovery_failed"
	} else {
		s, err = update.Status()
		if domain.Current() == domain.Platform {
			// A per-container supervisor cannot switch all four roles.
			managed, enabled = false, false
		}
	}
	if err != nil {
		common.ApiErrorMsg(c, "Cannot read update status")
		return
	}
	common.ApiSuccess(c, gin.H{"state": s, "managed": managed, "enabled": enabled, "coordinated": coordinated, "commit": update.Commit, "built_at": update.BuildTime, "version": common.Version})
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
	if domain.Current() == domain.Platform && (!stackPlatform() || action.Action == "rollback" || update.PublicKey == "") {
		common.ApiErrorMsg(c, "Update unavailable. Check the current version and try again.")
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
	var s update.State
	if domain.Current() == domain.Platform {
		gatewayAdmission.Lock()
		if action.Action == "restart" && gatewayManager.Installing() {
			err = service.ErrGatewayBusy
		} else {
			s, err = update.StackRequest(c.Request.Context(), &action)
		}
		gatewayAdmission.Unlock()
	} else {
		s, err = update.Start(action)
	}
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
