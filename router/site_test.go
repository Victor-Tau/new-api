package router

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/tidwall/gjson"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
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
	engine.GET("/v1/responses", echo)
	engine.GET("/v1/responses/compact", echo)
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
	for _, path := range []string{"/", "/v1/models", "/unknown/", "/retail/retail/", "/retail/retail/v1/models", "/retail/platform/", "/retail/api/setup", "/retail/api/unknown", "/retail/api/missing", "/retail/assets/missing.js", "/retail/invalid", "/platform/v1/models", "/平台/", "/acme/v1/responses/compact", "/acme/custom", "/platform/custom", "/retail/api/user/2", "/retail/v1/models/"} {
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

func TestRetailLoginWalletSubscriptionAndInvoice(t *testing.T) {
	setupRelayRouterTestDB(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Site{}, &model.UserSession{}, &model.AuthFlow{}, &model.AuditLog{}, &model.PasskeyCredential{}, &model.TwoFA{}, &model.UserSubscription{}, &model.TopUp{}, &model.Invoice{}, &model.UserAccessToken{}, &model.Option{}))
	oldLogin, oldEncrypt, oldOptions := common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled, common.OptionMap
	common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled, common.OptionMap = true, false, map[string]string{}
	t.Cleanup(func() {
		common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled, common.OptionMap = oldLogin, oldEncrypt, oldOptions
	})
	require.NoError(t, i18n.Init())
	retail, platform := model.SiteRetail, model.SitePlatform
	site := model.Site{Kind: retail, PathKey: []byte(retail), SystemKey: &retail, Status: "active"}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.Site{Kind: platform, PathKey: []byte(platform), SystemKey: &platform, Status: "active"}).Error)
	require.NoError(t, db.Create(&model.Site{Kind: model.SiteOrganization, PathKey: []byte("acme"), OrganizationID: new(7), Status: "active"}).Error)
	hash, err := common.Password2Hash("test-retail-password")
	require.NoError(t, err)
	user := model.User{Username: "student", Email: "student@example.edu", Group: "VIP2-edu", Password: hash, Quota: 56789, UsedQuota: 33, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&model.Token{SiteID: site.ID, UserId: user.Id, Key: "retailkey", RemainQuota: 100}).Error)
	require.NoError(t, db.Create(&model.UserSubscription{UserId: user.Id, PlanId: 1, AmountTotal: 900, AmountUsed: 55, Status: "active", EndTime: time.Now().Add(time.Hour).Unix()}).Error)
	require.NoError(t, db.Create(&model.TopUp{UserId: user.Id, TradeNo: "stripe-1", PaymentMethod: model.PaymentMethodStripe, PaymentProvider: model.PaymentProviderStripe, StripePaymentIntent: new("pi_paid"), StripePaidCents: new(int64(88000)), Status: common.TopUpStatusSuccess}).Error)
	engine := gin.New()
	engine.Use(siteRoute)
	SetApiRouter(engine)
	SetDashboardRouter(engine)
	handler := DispatchSite(engine)
	send := func(method, path, body, credential string, code int) gjson.Result {
		t.Helper()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		if credential != "" {
			request.Header.Set("Authorization", "Bearer "+credential)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, request)
		require.Equal(t, code, w.Code, path)
		return gjson.ParseBytes(w.Body.Bytes())
	}
	const login = `{"username":"student","password":"test-retail-password"}`
	for _, prefix := range []string{"/platform", "/acme"} {
		response := send("POST", prefix+"/api/user/login", login, "", 200)
		assert.False(t, response.Get("success").Bool())
		assert.False(t, response.Get("data.access_token").Exists())
	}
	access := send("POST", "/retail/api/user/login", login, "", 200).Get("data.access_token").String()
	require.NotEmpty(t, access)
	profile := send("GET", "/retail/api/user/self", "", access, 200).Get("data")
	assert.EqualValues(t, 56789, profile.Get("quota").Int())
	assert.EqualValues(t, 2, profile.Get("vip_level").Int())
	assert.Equal(t, "VIP2-edu", profile.Get("group").String())
	assert.EqualValues(t, 55, send("GET", "/retail/api/subscription/self", "", access, 200).Get("data.subscriptions.0.subscription.amount_used").Int())
	balance := send("GET", "/retail/api/invoices/balance", "", access, 200).Get("data")
	require.EqualValues(t, 88000, balance.Get("available_cents").Int())
	body := fmt.Sprintf(`{"amount_cents":50000,"title_type":"individual","title":"Test","version":%q}`, balance.Get("version").String())
	require.True(t, send("POST", "/retail/api/invoices", body, access, 200).Get("success").Bool())
	assert.EqualValues(t, 38000, send("GET", "/retail/api/invoices/balance", "", access, 200).Get("data.available_cents").Int())
	assert.Equal(t, "billing_subscription", send("GET", "/retail/dashboard/billing/subscription", "", "sk-retailkey", 200).Get("object").String())
	for _, prefix := range []string{"/platform", "/acme"} {
		send("GET", prefix+"/api/user/self", "", access, 403)
		// Platform has no billing route. The organization route now exists
		// and rejects a valid credential belonging to another site.
		denied := send("GET", prefix+"/dashboard/billing/subscription", "", "sk-retailkey", map[string]int{"/platform": 404, "/acme": 403}[prefix])
		assert.False(t, denied.Get("hard_limit_usd").Exists())
		assert.False(t, denied.Get("object").Exists())
	}
	require.NoError(t, db.First(&user).Error)
	assert.Equal(t, 56789, user.Quota)
}

func TestOrganizationKeyCatalogAndSelection(t *testing.T) {
	setupRelayRouterTestDB(t)
	db := model.DB
	require.NoError(t, i18n.Init())
	require.NoError(t, db.AutoMigrate(&model.Site{}, &model.Channel{}, &model.Organization{}, &model.OrganizationMember{}, &model.OrganizationMemberGroup{}, &model.ModelGroup{}, &model.ModelGroupChannel{}, &model.ModelGroupModel{}, &model.OrganizationContract{}, &model.ContractGroup{}, &model.ContractModelOverride{}, &model.Option{}))
	org := model.Organization{Name: "Acme", Status: "active"}
	require.NoError(t, db.Create(&org).Error)
	site := model.Site{Kind: model.SiteOrganization, PathKey: []byte("acme"), OrganizationID: &org.ID, Status: "active"}
	require.NoError(t, db.Create(&site).Error)
	retail := model.SiteRetail
	require.NoError(t, db.Create(&model.Site{Kind: retail, PathKey: []byte(retail), SystemKey: &retail, Status: "active"}).Error)
	employee := model.User{AccountType: model.AccountOrganization, Username: "employee", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "VIP0"}
	require.NoError(t, db.Create(&employee).Error)
	member := model.OrganizationMember{UserID: employee.Id, OrganizationID: org.ID, Status: model.MemberActive, LimitQuota: 50000}
	require.NoError(t, db.Create(&member).Error)
	channel := model.Channel{Key: "hidden", Type: 1, Group: "unrelated", Models: "X,Y", ModelMapping: new(`{"X":"Y"}`), Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)
	contract := model.OrganizationContract{OrganizationID: org.ID, Version: 1, Mode: "floating", Status: "published", EffectiveAt: time.Now().Unix() - 10, ExpiresAt: time.Now().Unix() + 600}
	require.NoError(t, db.Create(&contract).Error)
	require.NoError(t, db.Create(&model.Option{Key: "ModelPrice", Value: `{"X":1,"Y":2}`}).Error)
	for i, code := range []string{"codex", "claude"} {
		group := model.ModelGroup{Code: code, Name: code, Enabled: true, BaseRatio: 1}
		require.NoError(t, db.Create(&group).Error)
		require.NoError(t, db.Create(&model.ModelGroupModel{ModelGroupID: group.ID, Model: []string{"X", "Y"}[i]}).Error)
		require.NoError(t, db.Create(&model.ModelGroupChannel{ModelGroupID: group.ID, ChannelID: channel.Id}).Error)
		require.NoError(t, db.Create(&model.ContractGroup{ContractID: contract.ID, ModelGroupID: group.ID, Enabled: true, Position: i}).Error)
		require.NoError(t, db.Create(&model.OrganizationMemberGroup{OrganizationID: org.ID, MemberID: member.ID, ModelGroupID: group.ID}).Error)
	}
	key := model.Token{UserId: employee.Id, Key: "employee", Group: "codex", SiteID: site.ID, MemberID: member.ID, OrganizationID: org.ID, UnlimitedQuota: true}
	require.NoError(t, db.Create(&key).Error)
	engine := gin.New()
	engine.Use(siteRoute)
	SetRelayRouter(engine)
	handler := DispatchSite(engine)
	read := func(path string, status int) gjson.Result {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer sk-employee")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		require.Equal(t, status, response.Code, path)
		assert.NotContains(t, response.Body.String(), "hidden")
		return gjson.ParseBytes(response.Body.Bytes())
	}
	assert.EqualValues(t, 1, read("/acme/v1/models", 200).Get("data.#").Int())
	assert.Equal(t, "X", read("/acme/v1/models/X", 200).Get("id").String())
	read("/acme/v1/models/Y", 404)
	read("/retail/v1/models", 403)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(model.WithSite(t.Context(), &site), "POST", "/v1/chat/completions", nil)
	c.Set("id", employee.Id)
	c.Set("token_id", key.Id)
	c.Set("token_key", key.Key)
	retry := &service.RetryParam{Ctx: c, ModelName: "X", TokenGroup: "codex", Retry: new(0)}
	selected, group, problem := service.SelectChannelForRequest(c, "X", retry)
	require.Nil(t, problem)
	require.NotNil(t, selected)
	assert.Equal(t, channel.Id, selected.Id)
	assert.Equal(t, "codex", group)
	require.NoError(t, db.Model(&member).Update("status", model.MemberDisabled).Error)
	selected, _, problem = service.SelectChannelForRequest(c, "X", retry)
	assert.Nil(t, selected)
	assert.NotNil(t, problem)
	read("/acme/v1/models", 403)
}

func TestSiteIndexUsesVerifiedPrefix(t *testing.T) {
	index := []byte(`<!doctype html><html><head><script src="./static/main.js"></script></head></html>`)
	for i, name := range []string{"企业1", "acme", "retail", "platform"} {
		kind := model.SiteOrganization
		if i >= 2 {
			kind = name
		}
		prefix := "/" + url.PathEscape(name) + "/"
		body, err := siteIndex(index, &model.Site{ID: i + 1, Kind: kind, PathKey: []byte(name)})
		require.NoError(t, err)
		assert.Contains(t, string(body), `<head><base href="`+prefix+`"><script>window.__NEW_API_SITE__=`)
		assert.Contains(t, string(body), `"root":"`+prefix+`"`)
		assert.Contains(t, string(body), `"kind":"`+kind+`"`)
		assert.NotContains(t, string(index), "__NEW_API_SITE__")
	}
	_, err := siteIndex(index, &model.Site{ID: 3, PathKey: []byte(`</script>`)})
	require.Error(t, err)
	assert.True(t, isConsolePage(&model.Site{Kind: model.SitePlatform}, "/oauth/plugin/test/callback"))
	assert.False(t, isConsolePage(&model.Site{Kind: model.SiteRetail}, "/oauth/plugin/test/callback"))
}
