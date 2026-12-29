package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func registerOrganizationRoutes(api *gin.RouterGroup) {
	groups := api.Group("/admin/model-groups", middleware.DisableCache(), middleware.AdminAuth())
	groups.GET("", middleware.RequirePermission(authz.ChannelRead), controller.PlatformModelGroups)
	groups.POST("", middleware.CriticalRateLimit(), middleware.RequirePermission(authz.ChannelSensitiveWrite), controller.PlatformModelGroups)
	groups.PUT("/:id", middleware.CriticalRateLimit(), middleware.RequirePermission(authz.ChannelSensitiveWrite), controller.PlatformModelGroups)
	platform := api.Group("/admin/organizations", middleware.DisableCache(), middleware.AdminAuth())
	platform.GET("", middleware.RequirePermission(authz.OrganizationRead), controller.ListOrganizations)
	platform.POST("", middleware.CriticalRateLimit(), middleware.RequirePermission(authz.OrganizationWrite), controller.WriteOrganization)
	platform.PATCH("/:id", middleware.CriticalRateLimit(), middleware.RequirePermission(authz.OrganizationWrite), controller.WriteOrganization)
	contracts := platform.Group("/:id/contracts")
	contracts.GET("", middleware.RequirePermission(authz.OrganizationContractRead), controller.GetOrganizationContracts)
	contracts.POST("/preview", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), middleware.RequirePermission(authz.OrganizationContractRead), controller.PreviewOrganizationContract)
	contracts.POST("/publish", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), middleware.RequirePermission(authz.OrganizationContractPublish), controller.PublishOrganizationContract)
	members := api.Group("/organization/members", middleware.DisableCache(), middleware.UserAuth())
	members.GET("", controller.OrganizationMembers)
	members.GET("/:id", controller.OrganizationMembers)
	members.POST("", middleware.CriticalRateLimit(), controller.OrganizationMembers)
	members.PATCH("", middleware.CriticalRateLimit(), controller.OrganizationMembers)
	members.PATCH("/:id", middleware.CriticalRateLimit(), controller.OrganizationMembers)
}
