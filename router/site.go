package router

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// DispatchSite runs inside the accounting drain and before Gin can normalize,
// redirect or match the path. Never infer a site from credentials.
// Note: .agents/notes/implemented/architecture/2026-12-29-site-boundaries.md
func DispatchSite(engine *gin.Engine) http.Handler {
	return dispatchSite(engine, "")
}

func dispatchSite(engine *gin.Engine, owner string) http.Handler {
	engine.RedirectTrailingSlash = false
	engine.RedirectFixedPath = false
	rejected, err := middleware.PublicRejections()
	if err != nil {
		panic(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _, _ := strings.Cut(r.RequestURI, "?")
		if raw == "/" || raw == "" {
			middleware.RejectPublicRequest(rejected, w, r, http.StatusNotFound)
			return
		}
		prefix, inner, ok := splitSitePath(raw)
		if !ok {
			middleware.RejectPublicRequest(rejected, w, r, http.StatusBadRequest)
			return
		}
		site, err := model.SiteByPath(model.DB.WithContext(r.Context()), prefix)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			middleware.RejectPublicRequest(rejected, w, r, http.StatusNotFound)
			return
		}
		if err != nil {
			middleware.RejectPublicRequest(rejected, w, r, http.StatusServiceUnavailable)
			return
		}
		if !validSite(site) || !matchesOwner(owner, site.Kind) {
			middleware.RejectPublicRequest(rejected, w, r, http.StatusNotFound)
			return
		}
		first, _, _ := strings.Cut(strings.TrimPrefix(inner.Path, "/"), "/")
		if first == prefix || first == model.SitePlatform || first == model.SiteRetail {
			middleware.RejectPublicRequest(rejected, w, r, http.StatusNotFound)
			return
		}
		if inner.Path == "" {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				middleware.RejectPublicRequest(rejected, w, r, http.StatusNotFound)
				return
			}
			inner.Path = "/"
		}
		request := r.WithContext(model.WithSite(r.Context(), site))
		u := *r.URL
		u.Path, u.RawPath = inner.Path, inner.RawPath
		request.URL = &u
		request.RequestURI = u.RequestURI()
		engine.ServeHTTP(w, request)
	})
}

func validSite(s *model.Site) bool {
	switch s.Kind {
	case model.SitePlatform, model.SiteRetail:
		return s.Status == "active" && s.SystemKey != nil && *s.SystemKey == s.Kind && s.OrganizationID == nil
	case model.SiteOrganization:
		return (s.Status == "active" || s.Status == "suspended") && s.SystemKey == nil && s.OrganizationID != nil && *s.OrganizationID > 0
	}
	return false
}

func splitSitePath(raw string) (string, url.URL, bool) {
	if !strings.HasPrefix(raw, "/") || strings.Contains(raw, "//") {
		return "", url.URL{}, false
	}
	head, rest, slash := strings.Cut(raw[1:], "/")
	prefix, err := url.PathUnescape(head)
	if err != nil {
		return "", url.URL{}, false
	}
	_, err = model.NormalizeSitePath(prefix)
	if err != nil {
		return "", url.URL{}, false
	}
	if !slash {
		return prefix, url.URL{}, true
	}
	inner := url.URL{RawPath: "/" + rest}
	var path strings.Builder
	for segment := range strings.SplitSeq(rest, "/") {
		decoded, err := url.PathUnescape(segment)
		if err != nil || !utf8.ValidString(decoded) || decoded == "." || decoded == ".." || strings.ContainsAny(decoded, "/\\%\x00\r\n?#") {
			return "", url.URL{}, false
		}
		path.WriteByte('/')
		path.WriteString(decoded)
	}
	inner.Path = path.String()
	return prefix, inner, true
}

// Gin has already matched the method and route template. Classify the
// template, never user-controlled parameter values.
func siteRoute(c *gin.Context) {
	site := model.RequestSite(c.Request.Context())
	if site == nil {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	route := c.FullPath()
	// NoRoute has its own plugin and page policy.
	if route == "" {
		return
	}
	if route == "/api/status" && site.Kind != model.SiteRetail {
		c.AbortWithStatusJSON(http.StatusOK, gin.H{"success": true})
		return
	}
	if !siteAllows(site.Kind, c.Request.Method, route) {
		c.AbortWithStatus(http.StatusNotFound)
	}
}

func siteAllows(kind, method, route string) bool {
	if method == http.MethodGet && route == "/api/site/config" {
		return kind == model.SitePlatform || kind == model.SiteOrganization
	}
	if kind == model.SiteOrganization && method == http.MethodHead && route == "/v1/tasks/:key/artifacts/:artifact_key/content" {
		return true
	}
	if kind == model.SiteOrganization && method == http.MethodGet {
		switch route {
		case "/api/organization/registration", "/api/organization/overview", "/api/organization/usage", "/api/organization/ledger", "/api/organization/usage/export", "/api/organization/ledger/export", "/api/organization/reconciliation",
			"/api/usage/token/", "/dashboard/billing/usage", "/dashboard/billing/subscription", "/v1/dashboard/billing/usage", "/v1/dashboard/billing/subscription",
			"/v1/tasks/:key", "/v1/tasks/:key/artifacts", "/v1/tasks/:key/artifacts/:artifact_key/content",
			"/v1/responses", "/v1/realtime", "/v1/models", "/v1/models/:model", "/v1/codex/models", "/v1beta/models", "/v1beta/openai/models",
			"/api/user/self/groups", "/api/user/models", "/api/pricing":
			return true
		}
	}
	if kind == model.SiteOrganization && method == http.MethodPost {
		switch route {
		case "/api/organization/register", "/v1/tasks/:key", "/v1/chat/completions", "/v1/completions", "/v1/responses", "/v1/messages", "/v1/embeddings", "/v1/audio/speech", "/v1/audio/transcriptions", "/v1/audio/translations", "/pg/chat/completions":
			return true
		}
	}
	if !strings.HasPrefix(route, "/api/") {
		return kind == model.SiteRetail && under(route, "/v1", "/v1beta", "/mj", "/:mode/mj", "/pg", "/dashboard/billing")
	}
	platform := kind == model.SitePlatform
	retail := kind == model.SiteRetail
	if kind == model.SiteOrganization {
		switch route {
		case "/api/token/", "/api/token/:id", "/api/token/:id/key", "/api/token/auto-groups":
			return true
		}
		return under(route, "/api/organization/members") || route == "/api/organization/activate" || route == "/api/user/self" && method == http.MethodGet ||
			under(route, "/api/user/login", "/api/user/auth", "/api/user/passkey", "/api/user/sessions", "/api/verify") ||
			under(route, "/api/user/2fa") && route != "/api/user/2fa/stats"
	}
	if !platform && !retail {
		return false
	}
	if under(route, "/api/user/login", "/api/user/auth", "/api/user/passkey", "/api/user/sessions", "/api/verify") ||
		route == "/api/user/self" && method == http.MethodGet ||
		under(route, "/api/user/2fa") && route != "/api/user/2fa/stats" {
		return true
	}
	if method == http.MethodGet && route == "/api/user/topup" || route == "/api/user/topup/complete" {
		return platform
	}
	if under(route, "/api/user") {
		if under(route,
			"/api/user/register", "/api/user/reset", "/api/user/epay", "/api/user/groups",
			"/api/user/self", "/api/user/models", "/api/user/access_tokens", "/api/user/aff",
			"/api/user/referral", "/api/user/topup", "/api/user/pay", "/api/user/amount",
			"/api/user/stripe", "/api/user/creem", "/api/user/waffo", "/api/user/waffo-pancake",
			"/api/user/setting", "/api/user/checkin", "/api/user/oauth",
		) {
			return retail
		}
		return platform && under(route, "/api/user/:id", "/api/user/search", "/api/user/manage", "/api/user/2fa/stats", "/api/user/")
	}
	if under(route, "/api/subscription/admin") {
		return platform
	}
	if route == "/api/models" && method == http.MethodGet {
		return retail
	}
	if under(route,
		"/api/log/self", "/api/log/token", "/api/audit/self", "/api/data/self",
		"/api/data/flow/self", "/api/data/users/monthly-ranking", "/api/mj/self", "/api/task/self",
		"/api/task/:task_id/artifacts",
	) {
		return retail
	}
	if platform {
		return under(route,
			"/api/demo/retail", "/api/demo/enterprise", "/api/admin/administrators", "/api/admin/model-groups", "/api/admin/organizations", "/api/setup", "/api/system-update", "/api/risk-audit", "/api/cpr-gateways",
			"/api/status/test", "/api/invoice-management", "/api/option", "/api/custom-oauth-provider",
			"/api/performance", "/api/ratio_sync", "/api/plugin", "/api/task_plugin_options",
			"/api/request_plugin", "/api/channel", "/api/authz", "/api/redemption",
			"/api/audit", "/api/log", "/api/system-task", "/api/data",
			"/api/group", "/api/prefill_group", "/api/mj", "/api/task",
			"/api/vendors", "/api/models", "/api/deployments",
		)
	}
	return route == "/api/status" || under(route,
		"/api/uptime", "/api/notice", "/api/user-agreement", "/api/privacy-policy",
		"/api/about", "/api/home_page_content", "/api/pricing", "/api/perf-metrics",
		"/api/rankings", "/api/verification", "/api/reset_password", "/api/oauth",
		"/api/ratio_config", "/api/stripe", "/api/creem", "/api/waffo",
		"/api/waffo-pancake", "/api/invoices", "/api/subscription", "/api/token",
		"/api/usage",
	)
}

func under(path string, roots ...string) bool {
	for _, root := range roots {
		if path == root || strings.HasPrefix(path, root+"/") {
			return true
		}
	}
	return false
}
