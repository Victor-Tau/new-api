package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func PlatformModelGroups(c *gin.Context) {
	actor, _, ok := organizationActor(c, model.SitePlatform)
	if !ok {
		return
	}
	if c.Request.Method == http.MethodGet {
		groups, err := model.ListModelGroups(model.DB.WithContext(c.Request.Context()))
		if err != nil {
			organizationFailure(c, err)
			return
		}
		common.ApiSuccess(c, groups)
		return
	}
	id, ok := organizationID(c)
	if !ok {
		return
	}
	var input struct {
		Code       string   `json:"code"`
		Name       string   `json:"name"`
		Enabled    *bool    `json:"enabled"`
		BaseRatio  *float64 `json:"base_ratio"`
		Models     []string `json:"models"`
		ChannelIDs []int    `json:"channel_ids"`
		Version    int64    `json:"version"`
		Reason     string   `json:"reason"`
	}
	raw, ok := organizationCommand(c, &input)
	if !ok {
		return
	}
	if input.Enabled == nil || input.BaseRatio == nil || input.Models == nil || input.ChannelIDs == nil || (id == 0) != (input.Version == 0) {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	actor.Reason = input.Reason
	if !authorizeOrganizationCommand(c, actor, 0, id, "model_group", raw) {
		return
	}
	group, err := model.SaveModelGroup(actor, model.ModelGroupSpec{
		ModelGroup: model.ModelGroup{ID: id, Code: input.Code, Name: input.Name, Enabled: *input.Enabled, BaseRatio: *input.BaseRatio, Version: input.Version},
		Models:     input.Models, ChannelIDs: input.ChannelIDs,
	})
	if errors.Is(err, model.ErrModelGroupConflict) {
		c.AbortWithStatus(http.StatusConflict)
		return
	}
	if err != nil {
		organizationFailure(c, err)
		return
	}
	common.ApiSuccess(c, group)
}
