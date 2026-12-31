package controller

import (
	"maps"
	"net/http"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

func GetGroups(c *gin.Context) {
	// Subscription upgrades and account filters still use billing names.
	// The permissions editor explicitly requests the separate published set.
	if c.Query("scope") != "" {
		if domain.Current() != domain.Retail || c.Query("scope") != "permissions" || len(c.QueryArray("scope")) != 1 {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		names := slices.AppendSeq([]string{}, maps.Keys(service.AvailableRetailGroups()))
		slices.Sort(names)
		common.ApiSuccess(c, names)
		return
	}
	groupNames := make([]string, 0)
	for groupName := range ratio_setting.GetGroupRatioCopy() {
		groupNames = append(groupNames, groupName)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    groupNames,
	})
}

func GetUserGroups(c *gin.Context) {
	usableGroups := make(map[string]map[string]any)
	if organizationCatalogRequest(c) {
		candidates, ok := organizationCatalog(c, "")
		if !ok {
			return
		}
		for _, candidate := range candidates {
			group := candidate.Group
			usableGroups[group.Code] = map[string]any{"id": group.ID, "desc": group.Name, "ratio": "contract"}
		}
		usableGroups["auto"] = map[string]any{"desc": "Auto", "ratio": "auto"}
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": usableGroups})
		return
	}
	userGroup := ""
	// /api/user/groups is public, so anonymous requests have no user id and use the public groups
	if userId := c.GetInt("id"); userId > 0 {
		userGroup, _ = model.GetUserGroup(userId, false)
	}
	access := service.RequestRetailAccess(c, userGroup)
	if domain.Current() == domain.Retail {
		for code, desc := range access.Groups {
			if code != "auto" {
				usableGroups[code] = map[string]any{"desc": desc}
			}
		}
		if access.Allows("auto") {
			usableGroups["auto"] = map[string]any{"desc": "Auto", "ratio": "auto"}
		}
		common.ApiSuccess(c, usableGroups)
		return
	}
	userUsableGroups := access.Groups
	for groupName, _ := range ratio_setting.GetGroupRatioCopy() {
		// UserUsableGroups contains the groups that the user can use
		if desc, ok := userUsableGroups[groupName]; ok {
			usableGroups[groupName] = map[string]any{
				"ratio": service.GetUserGroupRatio(userGroup, groupName),
				"desc":  desc,
			}
		}
	}
	if _, ok := userUsableGroups["auto"]; ok {
		usableGroups["auto"] = map[string]any{
			"ratio": "auto",
			"desc":  setting.GetUsableGroupDescription("auto"),
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    usableGroups,
	})
}
