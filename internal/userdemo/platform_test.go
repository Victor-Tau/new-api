package userdemo

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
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
	for _, r := range []request{{Action: "delete", ID: -1}, {Action: "/api/option"}, {Action: "activate"}, {Action: "keys/1/key"}} {
		_, path := r.route(domain.Retail)
		assert.Empty(t, path)
	}
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("anonymous caller reached customer API") })
	res := httptest.NewRecorder()
	Customer(domain.Enterprise, next).ServeHTTP(res, httptest.NewRequest(http.MethodPost, Path, nil))
	assert.Equal(t, http.StatusForbidden, res.Code)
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
