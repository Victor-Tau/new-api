package router

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSiteDispatch(t *testing.T) {
	db := testdb.Open(t)
	previous := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previous })
	require.NoError(t, db.AutoMigrate(&model.Site{}))
	for _, name := range []string{"retail", "platform", "企业1", "acme"} {
		s := model.Site{Kind: name, SystemKey: &name, PathKey: []byte(name), Status: "active"}
		if name == "企业1" || name == "acme" {
			id := 11
			if name == "acme" {
				id = 12
			}
			s.Kind = model.SiteOrganization
			s.SystemKey = nil
			s.OrganizationID = &id
		}
		require.NoError(t, db.Create(&s).Error)
	}
	engine := gin.New()
	engine.Use(siteRoute)
	echo := func(c *gin.Context) {
		s := model.RequestSite(c.Request.Context())
		c.String(200, "%s %s %s", s.PathKey, c.Request.URL.Path, c.Request.RequestURI)
	}
	engine.GET("/v1/models", echo)
	engine.GET("/api/status", echo)
	engine.POST("/api/user/login", echo)
	engine.POST("/api/user/register", echo)
	engine.GET("/api/setup", echo)
	engine.GET("/api/user/:id", echo)
	engine.GET("/api/user/self", echo)
	engine.GET("/api/unknown", echo)
	SetWebRouter(engine, WebAssets{IndexPage: []byte("console")}, func(c *gin.Context) {
		if c.Request.URL.Path == "/custom" {
			echo(c)
			c.Abort()
		}
	})
	handler := DispatchSite(engine)
	request := func(method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		assert.Empty(t, rec.Header().Get("Location"), path)
		assert.Equal(t, path, r.RequestURI)
		return rec
	}
	for _, path := range []string{"/retail/", "/platform/setup", "/企业1/dashboard/overview", "/" + url.PathEscape("企业1") + "/dashboard/overview", "/acme/sign-in"} {
		rec := request("GET", path)
		assert.Equal(t, 200, rec.Code, path)
		assert.Equal(t, "console", rec.Body.String(), path)
	}
	for _, path := range []string{"/", "/v1/models", "/unknown/", "/retail/retail/", "/retail/retail/v1/models", "/retail/platform/", "/retail/api/setup", "/retail/api/unknown", "/retail/api/missing", "/retail/assets/missing.js", "/retail/invalid", "/platform/v1/models", "/平台/", "/acme/v1/models", "/acme/custom", "/platform/custom", "/retail/api/user/2", "/retail/v1/models/"} {
		rec := request("GET", path)
		assert.Equal(t, http.StatusNotFound, rec.Code, path)
		assert.NotContains(t, rec.Body.String(), "console", path)
	}
	for _, path := range []string{"/api/user/login", "/acme/api/user/register", "/platform/api/user/register", "/retail/sign-in"} {
		assert.Equal(t, 404, request("POST", path).Code, path)
	}
	for _, path := range []string{"//retail/", "/retail//v1", "/retail/../api", "/retail/%2E", "/retail%2Fapi/", "/retail/%5c", "/retail/%252f", "/%2572etail/", "/%ff/"} {
		assert.Equal(t, 400, request("GET", path).Code, path)
	}
	r := httptest.NewRequest("GET", "/retail/", nil)
	r.RequestURI = "/%zz/"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	assert.Equal(t, 400, rec.Code)
	assert.JSONEq(t, `{"success":true}`, request("GET", "/platform/api/status").Body.String())
	assert.Equal(t, "retail /v1/models /v1/models?q=a%2Fb", request("GET", "/retail/v1/models?q=a%2Fb").Body.String())
	assert.Equal(t, "retail /api/user/login /api/user/login", request("POST", "/retail/api/user/login").Body.String())
	assert.Equal(t, 200, request("GET", "/platform/api/setup").Code)
	assert.Equal(t, 200, request("GET", "/platform/api/user/2").Code)
	assert.Equal(t, 200, request("GET", "/retail/custom").Code)
}
