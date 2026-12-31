package router

import (
	"bytes"
	"io"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// DomainRouter is the public surface of a single writer. Only the platform
// mounts the embedded dashboard. Customer APIs have no HTML fallback.
func DomainRouter(engine *gin.Engine, owner string, assets WebAssets) http.Handler {
	engine.Use(func(c *gin.Context) {
		site := model.RequestSite(c.Request.Context())
		if site == nil || !matchesOwner(owner, site.Kind) {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		route := c.FullPath()
		if route == "" {
			if owner == domain.Enterprise {
				c.AbortWithStatus(http.StatusNotFound)
			}
			return
		}
		if owner == domain.Retail && route == "/api/user/register" {
			if _, err := publication.Current(); err != nil {
				c.AbortWithStatus(http.StatusServiceUnavailable)
				return
			}
		}
		if route == "/api/site/bootstrap" && owner != domain.Platform {
			return
		}
		if !domainAllows(owner, c.Request.Method, route) {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		siteRoute(c)
	})
	SetApiRouter(engine)
	if owner == domain.Platform {
		SetAdministratorRouter(engine)
		group := engine.Group("/api/option/publication", middleware.DisableCache(), middleware.RootAuth())
		config := engine.Group("/api/option/service-config", middleware.DisableCache(), middleware.RootAuth())
		config.GET("", controller.ServiceConfiguration)
		config.POST("", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("service-config"), controller.ServiceConfiguration)
		group.GET("", inspectPolicy)
		group.POST("", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), publishPolicy)
		SetWebRouter(engine, assets)
	} else {
		engine.GET("/api/site/bootstrap", middleware.DisableCache(), func(c *gin.Context) {
			site := model.RequestSite(c.Request.Context())
			c.JSON(http.StatusOK, gin.H{"id": site.ID, "kind": site.Kind, "root": common.SitePath(string(site.PathKey)), "retailRoot": common.RetailSitePath()})
		})
		SetDashboardRouter(engine)
		engine.Use(func(c *gin.Context) {
			c.Next()
			if c.FullPath() != "" {
				model.RecordUnmeteredRequest(c)
			}
		})
		SetRelayRouter(engine)
	}
	return dispatchSite(engine, owner)
}

func matchesOwner(owner, kind string) bool {
	switch owner {
	case "":
		return true
	case domain.Platform:
		return kind == model.SitePlatform
	case domain.Retail:
		return kind == model.SiteRetail
	case domain.Enterprise:
		return kind == model.SiteOrganization
	}
	return false
}

// The existing per-site allowlist still applies. This second check restricts
// the cutover to protocols and commands with a remote execution/ownership path.
func domainAllows(owner, method, route string) bool {
	if owner == domain.Platform {
		// The platform allowlist contains only local administration routes and
		// explicit commands. Customer APIs and all model protocols stay closed.
		return route == "/api/status" || siteAllows(model.SitePlatform, method, route)
	}
	return owner == domain.Retail || owner == domain.Enterprise
}

func inspectPolicy(c *gin.Context) {
	var rollback int64
	if value, ok := c.GetQuery("rollback_to"); ok {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n <= 0 {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		rollback = n
	}
	p, err := publication.Inspect(model.DB.WithContext(c.Request.Context()), rollback)
	if err != nil {
		c.AbortWithStatus(http.StatusConflict)
		return
	}
	common.ApiSuccess(c, p)
}

func publishPolicy(c *gin.Context) {
	identity, ok := middleware.GetSessionAuthIdentity(c)
	if !ok {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	var in publication.Approval
	if err != nil || common.DecodeStrictJSON(bytes.NewReader(raw), &in) != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	site := model.RequestSite(c.Request.Context())
	op, err := service.OrganizationOperation(site.ID, 0, 0, "publish_policy", raw)
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if middleware.RequireSecurityProof(c, op) == nil {
		return
	}
	release, err := publication.Publish(model.DB.WithContext(c.Request.Context()), identity.UserID, c.GetString(common.RequestIdKey), in)
	if err != nil {
		c.AbortWithStatus(http.StatusConflict)
		return
	}
	common.ApiSuccess(c, release)
}

func saveRouteDraft(c *gin.Context) {
	controller.SaveRouteDraft(c)
}
