package router

import "github.com/gin-gonic/gin"

func SetRouter(router *gin.Engine, assets WebAssets) {
	router.Use(siteRoute)
	SetApiRouter(router)
	SetDashboardRouter(router)
	SetRelayRouter(router)
	SetWebRouter(router, assets)
}
