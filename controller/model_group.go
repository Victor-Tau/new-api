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
		var vendors []model.Vendor
		if err := model.DB.WithContext(c.Request.Context()).Select("id", "name").Find(&vendors).Error; err != nil {
			organizationFailure(c, err)
			return
		}
		vendorNames := map[int]string{}
		for _, vendor := range vendors {
			vendorNames[vendor.Id] = vendor.Name
		}
		result := make([]gin.H, 0, len(groups))
		for _, g := range groups {
			row := permissionGroupResponse(g)
			row["vendor_name"] = vendorNames[g.VendorID]
			result = append(result, row)
		}
		common.ApiSuccess(c, result)
		return
	}
	id, ok := organizationID(c)
	if !ok {
		return
	}
	var input struct {
		model.GroupScope
		Code    string `json:"code"`
		Name    string `json:"name"`
		Enabled *bool  `json:"enabled"`

		ChannelIDs []int  `json:"channel_ids"`
		Version    int64  `json:"version"`
		Reason     string `json:"reason"`
	}
	raw, ok := organizationCommand(c, &input)
	if !ok {
		return
	}
	if input.Enabled == nil || input.VendorID <= 0 || input.ChannelIDs == nil || (id == 0) != (input.Version == 0) {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	actor.Reason = input.Reason
	if !authorizeOrganizationCommand(c, actor, 0, id, "model_group", raw) {
		return
	}
	group, err := model.SaveModelGroup(actor, model.ModelGroupSpec{
		ModelGroup: model.ModelGroup{ID: id, Code: input.Code, Name: input.Name, Enabled: *input.Enabled, BaseRatio: 1, Version: input.Version},
		GroupScope: input.GroupScope, ChannelIDs: input.ChannelIDs,
	})
	if errors.Is(err, model.ErrModelGroupConflict) {
		c.AbortWithStatus(http.StatusConflict)
		return
	}
	if err != nil {
		organizationFailure(c, err)
		return
	}
	common.ApiSuccess(c, permissionGroupResponse(*group))
}

func permissionGroupResponse(g model.ModelGroupSpec) gin.H {
	return gin.H{"id": g.ID, "name": g.Name, "code": g.Code, "enabled": g.Enabled, "version": g.Version, "channel_ids": g.ChannelIDs, "models": g.Models, "vendor_id": g.VendorID, "whitelist": g.Whitelist, "blacklist": g.Blacklist, "public": g.Public, "retail_default": g.RetailDefault}
}

func ModelGroupChoices(c *gin.Context) {
	cat, choices, err := model.PermissionChoices(model.DB.WithContext(c.Request.Context()))
	if err != nil {
		organizationFailure(c, err)
		return
	}
	out := []gin.H{}
	for _, v := range cat.Vendors {
		if names, ok := choices[v.Id]; ok {
			out = append(out, gin.H{"id": v.Id, "name": v.Name, "models": names})
		}
	}
	common.ApiSuccess(c, out)
}

func ModelGroupChannels(c *gin.Context) {
	var channels []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	if err := model.DB.WithContext(c.Request.Context()).Model(&model.Channel{}).Select("id", "name").Order("id").Find(&channels).Error; err != nil {
		organizationFailure(c, err)
		return
	}
	common.ApiSuccess(c, channels)
}

func ModelGroupMatrix(c *gin.Context) {
	rows, err := model.RetailMatrix(model.DB.WithContext(c.Request.Context()))
	if err != nil {
		organizationFailure(c, err)
		return
	}
	common.ApiSuccess(c, rows)
}
