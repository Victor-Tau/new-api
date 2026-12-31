package userdemo

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type slot struct {
	adminSID, owner string
}

type session struct {
	site, handle, access string
	expires              int64
}

type platform struct {
	sessions sync.Map // slot -> *session. Expire with the customer's access token.
}

type response struct {
	Success bool              `json:"success"`
	Message string            `json:"message"`
	Data    common.RawMessage `json:"data"`
}

func Register(api *gin.RouterGroup) {
	p := &platform{}
	demo := api.Group("/demo", middleware.DisableCache(), middleware.AdminAuth())
	demo.GET("/retail", middleware.RequirePermission(authz.RetailRead), personalSite)
	group := demo.Group("/enterprise", middleware.RequirePermission(authz.OrganizationRead))
	group.GET("", func(c *gin.Context) {
		if _, ok := browser(c); ok {
			common.ApiSuccess(c, nil)
		}
	})
	group.POST("", middleware.SessionCookieOriginGuard(), func(c *gin.Context) {
		if id, ok := browser(c); ok {
			p.serve(c, slot{id.SessionID, domain.Enterprise})
		}
	})
}

func personalSite(c *gin.Context) {
	if _, ok := browser(c); !ok {
		return
	}
	if c.Request.URL.RawQuery != "" || c.Request.ContentLength != 0 {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	res, err := mesh.Do(ctx, domain.Retail, Path, []byte(`{"action":"retail_entry"}`))
	if err != nil {
		c.AbortWithStatus(http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	var entry retailEntry
	if res.StatusCode != http.StatusOK || common.DecodeStrictJSON(http.MaxBytesReader(c.Writer, res.Body, 4096), &entry) != nil ||
		!entry.valid() || len(common.SessionCookieTrustedURLs) != 1 || common.SessionCookieTrustedURLs[0] == entry.Origin {
		c.AbortWithStatus(http.StatusBadGateway)
		return
	}
	common.ApiSuccess(c, gin.H{"url": entry.Origin + common.SitePath(entry.Site)})
}

func browser(c *gin.Context) (service.AuthIdentity, bool) {
	id, ok := middleware.GetSessionAuthIdentity(c)
	site := model.RequestSite(c.Request.Context())
	if !ok || site == nil || site.Kind != model.SitePlatform {
		c.AbortWithStatus(http.StatusForbidden)
		return id, false
	}
	return id, true
}

func (p *platform) current(k slot) *session {
	v, _ := p.sessions.Load(k)
	s, _ := v.(*session)
	if s != nil && s.expires <= time.Now().Unix() {
		p.sessions.CompareAndDelete(k, s)
		return nil
	}
	return s
}

func (p *platform) serve(c *gin.Context, k slot) {
	var in request
	if common.DecodeStrictJSON(http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10), &in) != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if _, path := in.route(k.owner); path == "" {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	s := p.current(k)
	if in.Action == "session" && s == nil {
		common.ApiSuccess(c, nil)
		return
	}
	var access string
	if in.anonymous() {
		if s != nil {
			c.AbortWithStatus(http.StatusConflict)
			return
		}
	} else {
		if s == nil || (in.Action != "session" && (in.Handle != s.handle || in.Site != s.site)) {
			expired(c)
			return
		}
		in.Site, access = s.site, s.access
	}
	if !validSite(k.owner, in.Site) {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if in.Action == "create" {
		var key struct {
			Name string `json:"name"`
		}
		if common.Unmarshal(in.Body, &key) != nil || strings.TrimSpace(key.Name) == "" || len(key.Name) > 43 {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		in.Body, _ = common.Marshal(gin.H{"name": "[Demo] " + key.Name, "group": "auto", "remain_quota": 0, "unlimited_quota": false, "expired_time": time.Now().Add(time.Hour).Unix()})
	}
	body, err := common.Marshal(delivery{Request: in, IP: c.ClientIP(), UserAgent: c.Request.UserAgent(), Language: c.GetHeader("Accept-Language"), Access: access})
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	res, err := mesh.Do(ctx, k.owner, Path, body)
	if err != nil {
		c.AbortWithStatus(http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	var result response
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil || (res.StatusCode == http.StatusOK && common.Unmarshal(raw, &result) != nil) {
		c.AbortWithStatus(http.StatusBadGateway)
		return
	}
	if s != nil && res.StatusCode == http.StatusUnauthorized {
		p.sessions.CompareAndDelete(k, s)
		expired(c)
		return
	}
	// A customer 401 must never trigger refresh or sign-out of the platform.
	if res.StatusCode != http.StatusOK || !result.Success {
		if res.StatusCode != http.StatusOK {
			_ = common.Unmarshal(raw, &result)
		}
		c.JSON(http.StatusOK, gin.H{"success": false, "customer_status": res.StatusCode, "message": result.Message})
		return
	}
	switch in.Action {
	case "login", "verify":
		p.accept(c, k, in.Site, result.Data)
	case "logout":
		p.sessions.CompareAndDelete(k, s)
		common.ApiSuccess(c, nil)
	case "session":
		var user struct {
			Username string `json:"username"`
		}
		if common.Unmarshal(result.Data, &user) != nil || user.Username == "" || p.current(k) != s {
			expired(c)
			return
		}
		common.ApiSuccess(c, gin.H{"site": s.site, "handle": s.handle, "username": user.Username, "expires": s.expires})
	default:
		common.ApiSuccess(c, result.Data)
	}
}

func expired(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"success": false, "customer_status": http.StatusUnauthorized})
}

func (p *platform) accept(c *gin.Context, k slot, site string, data common.RawMessage) {
	var login struct {
		service.AuthBundle
		Activation string `json:"activation_token"`
		Flow       string `json:"flow_token"`
	}
	if common.Unmarshal(data, &login) != nil {
		c.AbortWithStatus(http.StatusBadGateway)
		return
	}
	// Do not return the customer's bearer, cookies or session ID to the SPA.
	if login.Activation != "" || login.Flow != "" {
		common.ApiSuccess(c, gin.H{"activation_token": login.Activation, "flow_token": login.Flow})
		return
	}
	if login.AccessToken == "" || login.AccessExpiresAt <= time.Now().Unix() {
		c.AbortWithStatus(http.StatusBadGateway)
		return
	}
	s := &session{site: site, handle: uuid.NewString(), access: login.AccessToken, expires: login.AccessExpiresAt}
	if _, loaded := p.sessions.LoadOrStore(k, s); loaded {
		c.AbortWithStatus(http.StatusConflict)
		return
	}
	time.AfterFunc(time.Until(time.Unix(s.expires, 0)), func() { p.sessions.CompareAndDelete(k, s) })
	common.ApiSuccess(c, nil)
}
