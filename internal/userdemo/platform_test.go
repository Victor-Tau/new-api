package userdemo

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/meshtest"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDemoCustomerPathAndOperations(t *testing.T) {
	assert.True(t, validSite(domain.Enterprise, "测试企业"))
	assert.True(t, validSite(domain.Retail, common.RetailSiteKey()))
	for _, site := range []string{"", "platform", common.RetailSiteKey(), "../acme", "acme/b", "acme?debug", "https://acme.com"} {
		assert.False(t, validSite(domain.Enterprise, site), site)
	}
	for _, r := range []request{{Action: "delete", ID: -1}, {Action: "/api/option"}, {Action: "keys/1/key"}} {
		_, path := r.route(domain.Enterprise)
		assert.Empty(t, path)
	}
	for _, action := range []string{"login", "activate", "session", "keys", "create", "delete"} {
		_, path := (request{Action: action, ID: 1}).route(domain.Retail)
		assert.Empty(t, path)
	}
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("anonymous caller reached customer API") })
	res := httptest.NewRecorder()
	Customer(domain.Enterprise, next).ServeHTTP(res, httptest.NewRequest(http.MethodPost, Path, nil))
	assert.Equal(t, http.StatusForbidden, res.Code)
}

func TestDemoRetailEntry(t *testing.T) {
	previous, path, db := common.SessionCookieTrustedURLs, common.RetailSiteKey(), model.DB
	t.Cleanup(func() {
		common.SessionCookieTrustedURLs = previous
		common.SetRetailSitePath(path)
		model.DB = db
	})
	model.DB = testdb.Open(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Site{}))
	common.SetRetailSitePath("个人")
	retail := model.SiteRetail
	site := model.Site{Kind: retail, SystemKey: &retail, PathKey: []byte("个人"), Status: "active"}
	require.NoError(t, model.DB.Create(&site).Error)
	common.SessionCookieTrustedURLs = []string{"https://customer.example.org"}
	handler := Customer(domain.Retail, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("retail discovery must not proxy customer operations")
	}))
	lookup := func(body string) *httptest.ResponseRecorder {
		return meshtest.Call(t, handler, domain.Platform, domain.Retail, Path, []byte(body))
	}
	const action = `{"action":"retail_entry"}`
	got := lookup(action)
	require.Equal(t, http.StatusOK, got.Code)
	assert.JSONEq(t, `{"origin":"https://customer.example.org","site":"个人"}`, got.Body.String())
	for _, body := range []string{`{"action":"login"}`, `{"action":"retail_entry","url":"https://other.example.org"}`, `{"action":"retail_entry","site":"platform"}`} {
		assert.Equal(t, http.StatusBadRequest, lookup(body).Code)
	}
	assert.Equal(t, http.StatusForbidden, meshtest.Call(t, handler, domain.Enterprise, domain.Retail, Path, []byte(action)).Code)
	for _, origin := range []string{"http://customer.example.org", "https://user@customer.example.org", "https://customer.example.org/path", "https://customer.example.org?next=example.org", "https://customer.example.org/#other"} {
		assert.False(t, (retailEntry{Origin: origin, Site: "个人"}).valid())
	}
	assert.False(t, (retailEntry{Origin: common.SessionCookieTrustedURLs[0], Site: "platform"}).valid())
	require.NoError(t, model.DB.Model(&site).Update("status", "suspended").Error)
	assert.Equal(t, http.StatusServiceUnavailable, lookup(action).Code)
}

func TestDemoSessionExpiryAndIsolation(t *testing.T) {
	p := &platform{}
	admin := slot{"first", domain.Enterprise}
	other := slot{"second", domain.Enterprise}
	personal := slot{"first", domain.Retail}
	res := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(res)
	bundle, err := common.Marshal(service.AuthBundle{AccessToken: "credential", AccessExpiresAt: time.Now().Add(time.Minute).Unix()})
	require.NoError(t, err)
	p.accept(c, admin, "acme", bundle)
	require.Equal(t, http.StatusOK, res.Code)
	assert.NotContains(t, res.Body.String(), "credential")
	s := p.current(admin)
	require.NotNil(t, s)
	assert.Nil(t, p.current(other))
	assert.Nil(t, p.current(personal))

	query := func(k slot, r request) *httptest.ResponseRecorder {
		raw, err := common.Marshal(r)
		require.NoError(t, err)
		reply := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(reply)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/api/demo/enterprise", strings.NewReader(string(raw)))
		p.serve(ctx, k)
		return reply
	}
	for _, r := range []request{
		{Action: "delete", ID: 1, Site: "other", Handle: s.handle},
		{Action: "delete", ID: 1, Site: s.site, Handle: "previous"},
		{Action: "logout", Site: s.site},
	} {
		reply := query(admin, r)
		assert.Contains(t, reply.Body.String(), `"customer_status":401`)
		assert.Same(t, s, p.current(admin))
	}
	assert.Equal(t, http.StatusConflict, query(admin, request{Action: "login", Site: "another"}).Code)
	p.sessions.Store(personal, &session{site: common.RetailSiteKey(), expires: time.Now().Unix() - 1})
	assert.Nil(t, p.current(personal))
	assert.Same(t, s, p.current(admin))
	assert.NotContains(t, query(other, request{Action: "session"}).Body.String(), "acme")
}
