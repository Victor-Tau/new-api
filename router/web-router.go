package router

import (
	"bytes"
	"embed"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

// WebAssets holds the embedded dashboard frontend assets.
type WebAssets struct {
	BuildFS   embed.FS
	Directory string
	IndexPage []byte
}

func SetWebRouter(router *gin.Engine, assets WebAssets, pluginDispatcher gin.HandlerFunc) {
	if assets.Directory == "" {
		assets.Directory = "web/dist"
	}
	frontendFS := common.EmbedFolder(assets.BuildFS, assets.Directory)
	compress := gzip.Gzip(gzip.DefaultCompression)

	router.NoRoute(
		func(c *gin.Context) {
			site := model.RequestSite(c.Request.Context())
			if pluginDispatcher != nil && site != nil && site.Kind == model.SiteRetail {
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
			index, err := siteIndex(assets.IndexPage, model.RequestSite(c.Request.Context()))
			if err != nil {
				c.AbortWithStatus(http.StatusInternalServerError)
				return
			}
			c.Data(http.StatusOK, "text/html; charset=utf-8", index)
		},
	)
}

// Only interpolate registry values. Place the base before any preload,
// stylesheet or script, and keep the shared embedded index immutable.
func siteIndex(src []byte, site *model.Site) ([]byte, error) {
	if site == nil || !bytes.Contains(src, []byte("<head>")) {
		return src, nil
	}
	key, err := model.NormalizeSitePath(string(site.PathKey))
	if err != nil || site.ID <= 0 || key != string(site.PathKey) {
		return nil, model.ErrInvalidSitePath
	}
	root := common.SitePath(key)
	config, err := common.Marshal(gin.H{"id": site.ID, "kind": site.Kind, "root": root, "retailRoot": common.RetailSitePath(), "split": domain.Current() == domain.Platform})
	if err != nil {
		return nil, err
	}
	prefix := `<head><base href="` + root + `"><script>window.__NEW_API_SITE__=` + string(config) + `</script>`
	return bytes.Replace(src, []byte("<head>"), []byte(prefix), 1), nil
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
		if domain.Current() == domain.Platform && (path == "/forgot-password" || path == "/user/reset") {
			return true
		}
		if len(parts) == 4 && parts[0] == "oauth" && parts[1] == "plugin" && parts[3] == "callback" {
			return true
		}

		switch path {
		case "/dashboard/organizations", "/dashboard/organization-users", "/dashboard/model-groups", "/dashboard/pricing", "/dashboard/billing",
			"/demo/enterprise", "/demo/retail", "/administrators", "/billing/retail-pricing", "/billing/discounts", "/billing/topup-discounts", "/billing/vip", "/billing/referral", "/billing/group-pricing", "/billing/model-pricing",
			"/setup", "/dashboard/users", "/dashboard/architecture", "/invoice-management", "/channels", "/request-processing", "/system-settings",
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
		if len(parts) == 2 && (parts[0] == "chat" || parts[0] == "oauth" && parts[1] != "plugin" || parts[0] == "pricing") {
			return true
		}
	}
	return len(parts) <= 2 && (parts[0] == "usage-logs" || parts[0] == "errors" && len(parts) == 2)
}
