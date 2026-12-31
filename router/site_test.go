package router

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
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
	engine.POST("/api/organization/register", echo)
	engine.GET("/api/organization/registration", echo)
	engine.POST("/api/organization/members/enrollment", echo)
	engine.GET("/api/setup", echo)
	engine.GET("/api/user/:id", echo)
	engine.GET("/api/user/self", echo)
	engine.GET("/api/unknown", echo)
	registerChannelRoutes(engine.Group("/api"))
	SetWebRouter(engine, WebAssets{IndexPage: []byte("console")})
	handler := DispatchSite(engine)
	request := func(method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		assert.Empty(t, rec.Header().Get("Location"), path)
		assert.Equal(t, path, r.RequestURI)
		return rec
	}
	assertChannelRoutePermission(t, http.MethodGet, "/", authz.ChannelRead, controller.GetAllChannels)
	assert.Equal(t, http.StatusUnauthorized, request("GET", "/platform/api/channel/?p=2&page_size=10&status=1").Code)
	for _, path := range []string{"/platform/api/channel", "/retail/api/channel/", "/acme/api/channel/", "/platform/api/channel/missing/unknown"} {
		assert.Equal(t, http.StatusNotFound, request("GET", path).Code, path)
	}
	for _, path := range []string{"/retail/", "/platform/setup", "/企业1/dashboard/overview", "/" + url.PathEscape("企业1") + "/dashboard/overview", "/acme/sign-in"} {
		rec := request("GET", path)
		assert.Equal(t, 200, rec.Code, path)
		assert.Equal(t, "console", rec.Body.String(), path)
	}
	for _, path := range []string{
		"/dashboard/organizations", "/dashboard/organization-users", "/dashboard/model-groups",
		"/dashboard/pricing", "/dashboard/billing", "/dashboard/architecture", "/administrators",
		"/billing/vip", "/billing/model-pricing", "/billing/group-pricing",
	} {
		assert.Equal(t, "console", request("GET", "/platform"+path).Body.String(), path)
		for _, site := range []string{"/retail", "/acme"} {
			assert.Equal(t, http.StatusNotFound, request("GET", site+path).Code, site+path)
		}
	}
	for _, path := range []string{"/", "/v1/models", "/unknown/", "/retail/retail/", "/retail/retail/v1/models", "/retail/platform/", "/retail/api/setup", "/retail/api/unknown", "/retail/api/missing", "/platform/task-plugins", "/platform/request-processing", "/retail/assets/missing.js", "/retail/invalid", "/platform/v1/models", "/平台/", "/acme/v1/responses/compact", "/acme/custom", "/platform/custom", "/retail/api/user/2", "/retail/v1/models/"} {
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
	for path, method := range map[string]string{"/api/organization/register": "POST", "/api/organization/members/enrollment": "POST", "/api/organization/registration": "GET"} {
		assert.Equal(t, http.StatusOK, request(method, "/acme"+path).Code)
		for _, prefix := range []string{"/retail", "/platform"} {
			assert.Equal(t, http.StatusNotFound, request(method, prefix+path).Code)
		}
	}
	assert.Equal(t, "retail /api/user/login /api/user/login", request("POST", "/retail/api/user/login").Body.String())
	assert.Equal(t, 200, request("GET", "/platform/api/setup").Code)
	assert.Equal(t, 200, request("GET", "/platform/api/user/2").Code)
	assert.Equal(t, 404, request("GET", "/retail/custom").Code)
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
	employee := model.User{AccountType: model.AccountOrganization, OrganizationID: org.ID, Username: "employee", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "VIP0"}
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
	assert.False(t, isConsolePage(&model.Site{Kind: model.SitePlatform}, "/oauth/plugin/test/callback"))
	assert.False(t, isConsolePage(&model.Site{Kind: model.SiteRetail}, "/oauth/plugin/test/callback"))
}

func TestRetailLegacyKeyPriceAndRelay(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	t.Setenv("RETAIL_SITE_PATH", "retail")
	root := common.RetailSiteKey()
	unit, memory, batch, log := common.QuotaPerUnit, common.MemoryCacheEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled
	count, rate := constant.CountToken, setting.ModelRequestRateLimitEnabled
	prices := ratio_setting.ModelPrice2JSONString()
	groups, overrides := ratio_setting.GroupRatio2JSONString(), ratio_setting.GroupGroupRatio2JSONString()
	t.Cleanup(func() {
		common.SetRetailSitePath(root)
		common.QuotaPerUnit, common.MemoryCacheEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled = unit, memory, batch, log
		constant.CountToken, setting.ModelRequestRateLimitEnabled = count, rate
		assert.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
		assert.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
		assert.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(overrides))
	})
	common.QuotaPerUnit, common.MemoryCacheEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled = 100, false, false, true
	constant.CountToken, setting.ModelRequestRateLimitEnabled = false, false
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"VIP0":1}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{}`))
	service.InitHttpClient()

	// Recreate the pre-site user and key tables. The migration must supply the
	// binding without reissuing the key or moving any of the personal balance.
	db := model.DB
	user := model.User{Username: "legacy-relay", Group: "VIP2", Status: common.UserStatusEnabled,
		Role: common.RoleCommonUser, Quota: 100000, UsedQuota: 400, RequestCount: 3}
	require.NoError(t, db.Create(&user).Error)
	key := model.Token{UserId: user.Id, Key: relayTestToken, Status: common.TokenStatusEnabled,
		ExpiredTime: -1, RemainQuota: 5000, UsedQuota: 150}
	require.NoError(t, db.Create(&key).Error)
	require.NoError(t, db.Exec("ALTER TABLE users DROP COLUMN account_type").Error)
	for _, column := range []string{"site_id", "organization_id", "member_id", "reserved_quota"} {
		require.NoError(t, db.Exec("ALTER TABLE tokens DROP COLUMN "+column).Error)
	}
	for range 2 {
		require.NoError(t, model.MigratePrimaryDatabase())
	}
	site, err := model.SiteByPath(db, "retail")
	require.NoError(t, err)
	assert.Equal(t, model.SiteRetail, site.Kind)
	verify := func(spent, calls int) {
		t.Helper()
		var owner model.User
		var stored model.Token
		require.NoError(t, db.First(&owner, user.Id).Error)
		require.NoError(t, db.First(&stored, key.Id).Error)
		assert.Equal(t, model.AccountPersonal, owner.AccountType)
		assert.Equal(t, user.Group, owner.Group)
		require.NotNil(t, owner.VIPLevel)
		assert.Equal(t, 2, *owner.VIPLevel)
		assert.Equal(t, user.Quota-spent, owner.Quota)
		assert.Equal(t, user.UsedQuota+spent, owner.UsedQuota)
		assert.Equal(t, user.RequestCount+calls, owner.RequestCount)
		assert.Equal(t, key.Key, stored.Key)
		assert.Equal(t, user.Id, stored.UserId)
		assert.Equal(t, model.SiteBinding{SiteID: site.ID}, stored.Binding())
		assert.Empty(t, stored.Group)
		assert.Equal(t, key.RemainQuota-spent, stored.RemainQuota)
		assert.Equal(t, key.UsedQuota+spent, stored.UsedQuota)
		assert.Zero(t, stored.ReservedQuota)
		for _, table := range []any{&model.Organization{}, &model.OrganizationMember{}, &model.OrganizationWallet{}, &model.OrganizationCharge{}, &model.OrganizationLedger{}} {
			var rows int64
			require.NoError(t, db.Model(table).Count(&rows).Error)
			assert.Zero(t, rows, "%T", table)
		}
	}
	verify(0, 0)

	h := &relayHarness{upstream: newFakeUpstream(t), userID: user.Id, tokenID: key.Id}
	h.upstream.respond = func(w http.ResponseWriter, _ int, req capturedRequest) {
		assert.Equal(t, "/v1/chat/completions", req.URL)
		assert.Equal(t, "X", gjson.Get(req.Body, "model").String())
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, strings.Replace(chatReply, relayTestModel, "X", 1))
	}
	channel := h.newChannel(constant.ChannelTypeOpenAI, "retail-upstream")
	channel.Models = "X"
	require.NoError(t, channel.Insert())
	engine := gin.New()
	engine.Use(siteRoute, middleware.RequestId())
	SetRelayRouter(engine)
	dispatch := DispatchSite(engine)
	h.gateway = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.active.Add(1)
		defer h.active.Add(-1)
		dispatch.ServeHTTP(w, r)
	}))
	t.Cleanup(h.gateway.Close)

	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"X":10}`))
	req, err := http.NewRequestWithContext(t.Context(), "GET", h.gateway.URL+"/retail/v1/models", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer sk-"+key.Key)
	res, err := h.gateway.Client().Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(res.Body)
	require.NoError(t, res.Body.Close())
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, res.StatusCode, "%s", body)
	require.EqualValues(t, 1, gjson.GetBytes(body, "data.#").Int())
	assert.Equal(t, "X", gjson.GetBytes(body, "data.0.id").String())
	assert.Empty(t, h.upstream.captured())
	verify(0, 0)

	// The same billable request at the personal multiplier of one follows
	// the current platform price, even for a key that predates the cutover.
	for i, want := range []int{1000, 1200} {
		if i == 1 {
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"X":12}`))
		}
		reply := h.post(t, "/retail/v1/chat/completions", organizationChat)
		require.Equal(t, http.StatusOK, reply.status, reply.body)
		assert.Equal(t, "chatcmpl-1", gjson.Get(reply.body, "id").String())
		assert.Equal(t, want, reply.quota)
		assert.Equal(t, want, reply.log.Quota)
		assert.Equal(t, user.Id, reply.log.UserId)
		assert.Equal(t, key.Id, reply.log.TokenId)
		assert.Zero(t, reply.log.OrganizationID)
		assert.Nil(t, reply.log.OrganizationEventID)
		assert.Len(t, h.upstream.captured(), i+1)
		verify([]int{1000, 2200}[i], i+1)
	}
}

func TestOrganizationPlatformMembers(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.UserSession{}, &model.Site{}, &model.Organization{}, &model.OrganizationMember{}, &model.OrganizationMemberGroup{}))
	platform := model.Site{Kind: model.SitePlatform, PathKey: []byte("platform"), SystemKey: new(model.SitePlatform), Status: "active"}
	require.NoError(t, db.Create(&platform).Error)
	org := model.Organization{Name: "Acme", Status: "active"}
	other := model.Organization{Name: "Beta", Status: "active"}
	require.NoError(t, db.Create(&org).Error)
	require.NoError(t, db.Create(&other).Error)
	site := model.Site{Kind: model.SiteOrganization, PathKey: []byte("acme"), OrganizationID: &org.ID, Status: "active"}
	require.NoError(t, db.Create(&site).Error)
	addMember := func(orgID int, name, status string) model.OrganizationMember {
		t.Helper()
		account := model.User{AccountType: model.AccountOrganization, OrganizationID: orgID, Username: name,
			Password: "private", Email: "private@example.com", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}
		if status != model.MemberActive {
			account.Status = common.UserStatusDisabled
		}
		require.NoError(t, db.Omit("AffCode", "VIPLevel").Create(&account).Error)
		member := model.OrganizationMember{OrganizationID: orgID, UserID: account.Id, Status: status}
		require.NoError(t, db.Create(&member).Error)
		return member
	}
	login := func(binding model.SiteBinding, userID int) string {
		t.Helper()
		bundle, err := service.CreateSiteLoginSession(binding, userID, 0, "password", "127.0.0.1", "member-list")
		require.NoError(t, err)
		return bundle.AccessToken
	}
	operator := func(name string, role int) string {
		t.Helper()
		account := model.User{Username: name, AffCode: name, Status: common.UserStatusEnabled, Role: role}
		require.NoError(t, db.Create(&account).Error)
		return login(platform.Binding(), account.Id)
	}
	root := operator("manager", common.RoleRootUser)
	restricted := operator("restricted", common.RoleAdminUser)
	admin := addMember(org.ID, "manager", model.MemberActive)
	require.NoError(t, db.Model(&org).Update("admin_member_id", admin.ID).Error)
	addMember(other.ID, "manager", model.MemberActive)
	staff := addMember(org.ID, "new-staff", model.MemberPending)
	require.NoError(t, db.Create(&model.OrganizationMemberGroup{OrganizationID: org.ID, MemberID: staff.ID, ModelGroupID: 17}).Error)
	binding := site.Binding()
	binding.MemberID = admin.ID
	manager := login(binding, admin.UserID)
	engine := gin.New()
	engine.Use(siteRoute)
	registerOrganizationRoutes(engine.Group("/api"))
	handler := DispatchSite(engine)
	get := func(path, session string, status int) gjson.Result {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer "+session)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		require.Equal(t, status, rec.Code, path)
		assert.NotContains(t, rec.Body.String(), "private")
		return gjson.GetBytes(rec.Body.Bytes(), "data")
	}

	path := fmt.Sprintf("/platform/api/admin/organizations/%d/members", org.ID)
	get(path, restricted, http.StatusForbidden)
	get(path, manager, http.StatusForbidden)
	get("/platform/api/admin/organizations/0/members", root, http.StatusNotFound)
	get("/platform/api/admin/organizations/99999/members", root, http.StatusNotFound)
	get(path+"?page_size=-1", root, http.StatusBadRequest)
	tenant := get("/acme/api/organization/members", manager, http.StatusOK)
	require.Len(t, tenant.Array(), 2)
	assert.False(t, tenant.Get("0.user_id").Exists())
	assert.True(t, tenant.Get("0.admin").Bool())

	require.NoError(t, db.Model(&org).Update("status", "suspended").Error)
	require.NoError(t, db.Model(&site).Update("status", "suspended").Error)
	first := get(path+"?p=1&page_size=1", root, http.StatusOK)
	require.Len(t, first.Array(), 1)
	assert.EqualValues(t, admin.ID, first.Get("0.id").Int())
	assert.EqualValues(t, admin.UserID, first.Get("0.user_id").Int())
	assert.True(t, first.Get("0.admin").Bool())
	second := get(path+"?p=2&page_size=1", root, http.StatusOK)
	require.Len(t, second.Array(), 1)
	assert.EqualValues(t, staff.UserID, second.Get("0.user_id").Int())
	assert.Equal(t, "new-staff", second.Get("0.username").String())
	assert.Equal(t, model.MemberPending, second.Get("0.status").String())
	assert.False(t, second.Get("0.admin").Bool())
	assert.Equal(t, "[17]", second.Get("0.group_ids").Raw)
	assert.Equal(t, "[]", get(path+"?p=3&page_size=1", root, http.StatusOK).Raw)
}

func TestDomainDispatchIsolation(t *testing.T) {
	db := testdb.Open(t)
	prev := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prev })
	require.NoError(t, db.AutoMigrate(&model.Site{}))
	for _, name := range []string{"retail", "platform", "acme", "企业"} {
		s := model.Site{Kind: name, PathKey: []byte(name), SystemKey: &name, Status: "active"}
		if name == "acme" || name == "企业" {
			id := len(name)
			s.Kind = model.SiteOrganization
			s.OrganizationID = &id
			s.SystemKey = nil
		}
		require.NoError(t, db.Create(&s).Error)
	}
	for _, owner := range []string{"platform", "retail", "enterprise"} {
		api := DomainRouter(gin.New(), owner, WebAssets{IndexPage: []byte("platform-shell")})
		for _, test := range []struct {
			path    string
			allowed string
			want    string
		}{
			{"/platform/", "platform", "platform-shell"},
			{"/platform/api/status", "platform", `"success":true`},
			{"/retail/api/site/bootstrap", "retail", `"kind":"retail"`},
			{"/acme/api/site/bootstrap", "enterprise", `"kind":"organization"`},
			{"/%E4%BC%81%E4%B8%9A/api/site/bootstrap", "enterprise", `"root":"/%E4%BC%81%E4%B8%9A/"`},
			{"/retail/", "", ""}, {"/acme/sign-in", "", ""}, {"/acme/index.html", "", ""}, {"/retail/assets/x.js", "", ""},
			{"/api/user/login", "", ""}, {"/v1/models", "", ""}, {"/platform/v1/realtime", "", ""},
			{"/platform/v1/models", "", ""}, {"/platform/api/token/", "", ""}, {"/retail/api/admin/organizations", "", ""},
			{"/acme/api/user/topup/self", "", ""},
		} {
			req := httptest.NewRequest("GET", test.path, nil)
			req.Header.Set("X-Site", "platform")
			w := httptest.NewRecorder()
			api.ServeHTTP(w, req)
			if owner == test.allowed {
				assert.Equal(t, 200, w.Code, "%s %s", owner, test.path)
				assert.Contains(t, w.Body.String(), test.want)
			} else {
				assert.Equal(t, 404, w.Code, "%s %s", owner, test.path)
				assert.NotContains(t, w.Body.String(), "platform-shell")
			}
		}
	}
}

func TestPlatformChannelListWithSitePrefix(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Site{}, &model.UserSession{}, &model.Channel{}, &model.ModelGroup{}, &model.ModelGroupChannel{}))
	platform := model.Site{Kind: model.SitePlatform, PathKey: []byte("platform"), SystemKey: new(model.SitePlatform), Status: "active"}
	require.NoError(t, db.Create(&platform).Error)
	account := model.User{Username: "channel-reader", AffCode: "channel-reader", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&account).Error)
	session, err := service.CreateSiteLoginSession(platform.Binding(), account.Id, 0, "password", "127.0.0.1", "channels")
	require.NoError(t, err)
	channels := []model.Channel{{Name: "first", Type: 1, Group: "legacy", Status: 1}, {Name: "second", Type: 1, Group: "legacy", Status: 1}, {Name: "third", Type: 1, Group: "legacy", Status: 1}}
	require.NoError(t, db.Create(&channels).Error)
	group := model.ModelGroup{Code: "new-group", Name: "New group", Enabled: true, BaseRatio: 1}
	require.NoError(t, db.Create(&group).Error)
	for _, ch := range channels[:2] {
		require.NoError(t, db.Create(&model.ModelGroupChannel{ModelGroupID: group.ID, ChannelID: ch.Id}).Error)
	}
	engine := gin.New()
	engine.Use(siteRoute)
	registerChannelRoutes(engine.Group("/api"))
	handler := DispatchSite(engine)
	for _, page := range []int{1, 2, 1} {
		req := httptest.NewRequest("GET", fmt.Sprintf("/platform/api/channel/?p=%d&page_size=1&status=enabled&type=1&sort_by=id&sort_order=asc&permission_group=new-group", page), nil)
		req.Header.Set("Authorization", "Bearer "+session.AccessToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		result := gjson.GetBytes(rec.Body.Bytes(), "data")
		assert.EqualValues(t, 2, result.Get("total").Int())
		assert.Equal(t, channels[page-1].Name, result.Get("items.0.name").String())
	}
}
