package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func registerOrganizationRoutes(api *gin.RouterGroup) {
	platform := api.Group("/admin/organizations", middleware.DisableCache(), middleware.AdminAuth())
	platform.GET("", middleware.RequirePermission(authz.OrganizationRead), controller.ListOrganizations)
	platform.POST("", middleware.CriticalRateLimit(), middleware.RequirePermission(authz.OrganizationWrite), controller.WriteOrganization)
	platform.PATCH("/:id", middleware.CriticalRateLimit(), middleware.RequirePermission(authz.OrganizationWrite), controller.WriteOrganization)
	members := api.Group("/organization/members", middleware.DisableCache(), middleware.UserAuth())
	members.GET("", controller.OrganizationMembers)
	members.GET("/:id", controller.OrganizationMembers)
	members.POST("", middleware.CriticalRateLimit(), controller.OrganizationMembers)
	members.PATCH("", middleware.CriticalRateLimit(), controller.OrganizationMembers)
	members.PATCH("/:id", middleware.CriticalRateLimit(), controller.OrganizationMembers)
}
