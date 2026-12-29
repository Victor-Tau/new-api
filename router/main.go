package router

import "github.com/gin-gonic/gin"

func SetRouter(router *gin.Engine, assets WebAssets) {
	router.Use(siteRoute)
	SetApiRouter(router)
	SetDashboardRouter(router)
	SetRelayRouter(router)
	SetTaskPluginProtocolRouter(router)
	SetVideoRouter(router)
	SetTaskRouter(router)
	pluginDispatcher := SetPluginRouter(router)
	SetWebRouter(router, assets, pluginDispatcher)
}
