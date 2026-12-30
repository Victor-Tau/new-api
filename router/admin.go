package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

// Registered exclusively on the platform process. No personal access token
// route or customer directory operation shares this controller.
func SetAdministratorRouter(engine *gin.Engine) {
	group := engine.Group("/api/admin/administrators", middleware.RouteTag("api"), middleware.DisableCache(), middleware.GlobalAPIRateLimit())
	group.GET("/recovery", middleware.CriticalRateLimit(), middleware.EmailVerificationRateLimit(), middleware.TurnstileCheck(), controller.SendPasswordResetEmail)
	group.POST("/recovery", middleware.CriticalRateLimit(), middleware.SessionCookieOriginGuard(), middleware.AnonymousRequestBodyLimit(), controller.ResetAdministratorPassword)
	group.PUT("/self", middleware.AdminAuth(), middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), controller.UpdateSelf)
	email := group.Group("/email", middleware.AdminAuth(), middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-security"))
	email.POST("/start", middleware.EmailVerificationRateLimit(), controller.EmailBindStart)
	email.POST("/resend", middleware.EmailVerificationRateLimit(), controller.EmailBindResend)
	email.POST("", controller.EmailBind)
	group.GET("", middleware.RootAuth(), controller.Administrators)
	group.POST("", middleware.RootAuth(), middleware.CriticalRateLimit(), middleware.SessionCookieOriginGuard(), controller.ChangeAdministrator)
	group.PATCH("/:id", middleware.RootAuth(), middleware.CriticalRateLimit(), middleware.SessionCookieOriginGuard(), controller.ChangeAdministrator)
}
