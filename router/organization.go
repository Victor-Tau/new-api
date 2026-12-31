package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func registerOrganizationRoutes(api *gin.RouterGroup) {
	groups := api.Group("/admin/model-groups", middleware.DisableCache(), middleware.AdminAuth())
	groups.GET("", middleware.RequirePermission(authz.ChannelRead), controller.PlatformModelGroups)
	groups.GET("/matrix", middleware.RequirePermission(authz.ChannelRead), controller.ModelGroupMatrix)
	groups.GET("/channels", middleware.RequirePermission(authz.ChannelRead), controller.ModelGroupChannels)
	groups.GET("/choices", middleware.RequirePermission(authz.ChannelRead), controller.ModelGroupChoices)
	groups.POST("", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), middleware.RequirePermission(authz.ChannelSensitiveWrite), controller.PlatformModelGroups)
	groups.PUT("/:id", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), middleware.RequirePermission(authz.ChannelSensitiveWrite), controller.PlatformModelGroups)
	platform := api.Group("/admin/organizations", middleware.DisableCache(), middleware.AdminAuth())
	platform.GET("", middleware.RequirePermission(authz.OrganizationRead), controller.ListOrganizations)
	platform.GET("/:id/members", middleware.RequirePermission(authz.OrganizationRead), controller.PlatformOrganizationMembers)
	platform.POST("", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), middleware.RequirePermission(authz.OrganizationWrite), controller.WriteOrganization)
	platform.PATCH("/:id", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), middleware.RequirePermission(authz.OrganizationWrite), controller.WriteOrganization)
	contracts := platform.Group("/:id/contracts")
	contracts.GET("", middleware.RequirePermission(authz.OrganizationContractRead), controller.GetOrganizationContracts)
	contracts.POST("/preview", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), middleware.RequirePermission(authz.OrganizationContractRead), controller.PreviewOrganizationContract)
	contracts.POST("/publish", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), middleware.RequirePermission(authz.OrganizationContractPublish), controller.PublishOrganizationContract)
	platform.POST("/:id/credits", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), middleware.RequirePermission(authz.OrganizationCredit), controller.PlatformOrganizationAdjustment(model.OrgCredit))
	platform.POST("/:id/reversals", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), middleware.RequirePermission(authz.OrganizationReverse), controller.PlatformOrganizationAdjustment(model.OrgReverse))
	platform.POST("/:id/refunds", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), middleware.RequirePermission(authz.OrganizationRefund), controller.PlatformOrganizationAdjustment(model.OrgRefund))
	platform.GET("/:id/reconciliation", middleware.RequirePermission(authz.OrganizationReconcile), controller.OrganizationReports("reconciliation", false))
	reports := api.Group("/organization", middleware.DisableCache(), middleware.UserAuth())
	reports.GET("/overview", controller.OrganizationReports("overview", false))
	reports.GET("/reconciliation", controller.OrganizationReports("reconciliation", false))
	for _, kind := range []string{"usage", "ledger"} {
		reports.GET("/"+kind, controller.OrganizationReports(kind, false))
		reports.GET("/"+kind+"/export", middleware.CriticalRateLimit(), controller.OrganizationReports(kind, true))
		platform.GET("/:id/"+kind, middleware.RequirePermission(authz.OrganizationBillingRead), controller.OrganizationReports(kind, false))
		platform.GET("/:id/"+kind+"/export", middleware.CriticalRateLimit(), middleware.RequirePermission(authz.OrganizationBillingRead), controller.OrganizationReports(kind, true))
	}
	members := api.Group("/organization/members", middleware.DisableCache(), middleware.UserAuth())
	members.GET("", controller.OrganizationMembers)
	members.GET("/groups", controller.OrganizationMemberGroups)
	members.GET("/:id", controller.OrganizationMembers)
	members.GET("/:id/keys", controller.OrganizationMemberKeys)
	members.POST("/enrollment", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), controller.ManageOrganizationEnrollment)
	members.POST("", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), controller.OrganizationMembers)
	members.PATCH("", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), controller.OrganizationMembers)
	members.PATCH("/:id", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), controller.OrganizationMembers)
}
