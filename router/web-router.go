package router

import (
	"embed"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

// WebAssets holds the embedded dashboard frontend assets.
type WebAssets struct {
	BuildFS   embed.FS
	IndexPage []byte
}

func SetWebRouter(router *gin.Engine, assets WebAssets, pluginDispatcher gin.HandlerFunc) {
	frontendFS := common.EmbedFolder(assets.BuildFS, "web/dist")
	compress := gzip.Gzip(gzip.DefaultCompression)

	router.NoRoute(
		func(c *gin.Context) {
			site := model.RequestSite(c.Request.Context())
			if site != nil && site.Kind == model.SiteRetail {
				pluginDispatcher(c)
			}
		},
		func(c *gin.Context) {
			path := c.Request.URL.Path
			if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead {
				if isConsolePage(model.RequestSite(c.Request.Context()), path) {
					return
				}
				if !strings.HasSuffix(path, ".html") && !under(path, "/api", "/v1", "/v1beta") {
					file, err := frontendFS.Open(path)
					if err == nil {
						info, err := file.Stat()
						file.Close()
						if err == nil && info.Mode().IsRegular() {
							return
						}
					}
				}
			}
			c.Abort()
			controller.RelayNotFound(c)
		},
		middleware.RouteTag("web"),
		func(c *gin.Context) {
			// ServeFrontendFiles sends build files already compressed.
			if !frontendFS.Exists("/", c.Request.URL.Path) {
				compress(c)
			}
		},
		middleware.AccessTokenAudit(),
		middleware.GlobalWebRateLimit(frontendFS),
		middleware.Cache(),
		middleware.ServeFrontendFiles(frontendFS),
		func(c *gin.Context) {
			c.Header("Cache-Control", "no-store")
			c.Data(http.StatusOK, "text/html; charset=utf-8", assets.IndexPage)
		},
	)
}

func isConsolePage(site *model.Site, path string) bool {
	kind := model.SiteRetail
	if site != nil {
		kind = site.Kind
	}
	path = strings.TrimSuffix(path, "/")
	switch path {
	case "", "/sign-in", "/otp", "/401", "/403", "/404", "/500", "/503", "/profile", "/security",
		"/dashboard", "/dashboard/overview", "/dashboard/models", "/dashboard/flow":
		return true
	}
	if kind == model.SiteOrganization {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if kind == model.SitePlatform {
		switch path {
		case "/setup", "/dashboard/users", "/invoice-management", "/channels", "/request-processing", "/system-settings",
			"/cpr-gateways", "/models", "/redemption-codes", "/subscriptions", "/task-plugins", "/system-info", "/risk-audit", "/users":
			return true
		}
		if len(parts) == 2 && parts[0] == "models" {
			return true
		}
		if (len(parts) == 2 || len(parts) == 3) && parts[0] == "system-settings" {
			switch parts[1] {
			case "security", "billing", "request-policies", "content", "auth", "operations", "site", "models":
				return true
			}
		}
	}
	if kind == model.SiteRetail {
		switch path {
		case "/about", "/pricing", "/privacy-policy", "/user-agreement", "/rankings", "/sign-up", "/forgot-password", "/register",
			"/oauth", "/user/reset", "/reset", "/chat2link", "/keys", "/wallet", "/invoices", "/playground":
			return true
		}
		if len(parts) == 2 && (parts[0] == "chat" || parts[0] == "oauth" || parts[0] == "pricing") {
			return true
		}
		if len(parts) == 4 && parts[0] == "oauth" && parts[1] == "plugin" && parts[3] == "callback" {
			return true
		}
	}
	return len(parts) <= 2 && (parts[0] == "usage-logs" || parts[0] == "errors" && len(parts) == 2)
}
