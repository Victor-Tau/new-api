package controller

import (
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func TestAuthLogoutRejectsRefreshCookieSessionMismatch(t *testing.T) {
	previousDB := model.DB
	previousRedis := common.RedisEnabled
	previousSecret := common.SessionSecret
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}))
	model.DB = db
	common.RedisEnabled = false
	common.SessionSecret = "auth-logout-mismatch-test-secret"
	t.Cleanup(func() {
		model.DB = previousDB
		common.RedisEnabled = previousRedis
		common.SessionSecret = previousSecret
	})

	user := &model.User{
		Username: "logout-mismatch-user", Password: "unused", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1,
	}
	require.NoError(t, db.Create(user).Error)
	sessionA, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "agent-a")
	require.NoError(t, err)
	sessionB, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "agent-b")
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/auth/logout", nil)
	c.Request.Header.Set("Authorization", "Bearer "+sessionA.AccessToken)
	c.Request.Header.Set("X-Auth-Session", sessionA.Session.SID)
	c.Request.AddCookie(&http.Cookie{Name: service.RefreshCookieName, Value: sessionB.RefreshToken})

	AuthLogout(c)

	assert.Equal(t, http.StatusConflict, recorder.Code)
	var response struct {
		Success bool   `json:"success"`
		Code    string `json:"code"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.False(t, response.Success)
	assert.Equal(t, "AUTH_SESSION_MISMATCH", response.Code)
	for _, sid := range []string{sessionA.Session.SID, sessionB.Session.SID} {
		stored, err := model.GetUserSessionBySID(sid)
		require.NoError(t, err)
		assert.Equal(t, model.UserSessionStatusActive, stored.Status)
	}
}

func TestWriteAuthSessionErrorMapsSessionGrowthLimits(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name           string
		err            error
		expectedStatus int
		expectedCode   string
	}{
		{
			name:           "active session limit",
			err:            model.ErrUserSessionLimit,
			expectedStatus: http.StatusConflict,
			expectedCode:   "AUTH_SESSION_LIMIT",
		},
		{
			name:           "issuance limit",
			err:            model.ErrUserSessionIssuanceLimit,
			expectedStatus: http.StatusTooManyRequests,
			expectedCode:   "AUTH_SESSION_ISSUANCE_LIMIT",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			writeAuthSessionError(c, test.err)

			assert.Equal(t, test.expectedStatus, recorder.Code)
			var response struct {
				Success bool   `json:"success"`
				Code    string `json:"code"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.False(t, response.Success)
			assert.Equal(t, test.expectedCode, response.Code)
		})
	}
}

func TestSessionLimitDoesNotRecordRejectedLoginAsSuccessful(t *testing.T) {
	previousDB := model.DB
	previousRedis := common.RedisEnabled
	previousActiveLimit := common.UserSessionActiveLimit
	previousIssuanceLimit := common.UserSessionIssuanceLimit
	previousIssuanceWindow := common.UserSessionIssuanceWindowSeconds
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.TwoFA{}, &model.PasskeyCredential{}))
	model.DB = db
	common.RedisEnabled = false
	common.UserSessionActiveLimit = 1
	common.UserSessionIssuanceLimit = 100
	common.UserSessionIssuanceWindowSeconds = int64(common.DefaultUserSessionIssuanceWindowSeconds)
	t.Cleanup(func() {
		model.DB = previousDB
		common.RedisEnabled = previousRedis
		common.UserSessionActiveLimit = previousActiveLimit
		common.UserSessionIssuanceLimit = previousIssuanceLimit
		common.UserSessionIssuanceWindowSeconds = previousIssuanceWindow
	})

	const previousLastLoginAt = int64(123)
	user := &model.User{
		Username: "rejected-login-audit-user", Password: "unused", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, LastLoginAt: previousLastLoginAt,
	}
	require.NoError(t, db.Create(user).Error)
	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.UserSession{
		SID: "existing-active-session", UserID: user.Id, Version: 1, UserAuthVersion: user.AuthVersion,
		Status: model.UserSessionStatusActive, RefreshHash: "hash", LoginMethod: "password",
		CreatedAt: now, LastActiveAt: now, ExpiresAt: now + 3600,
	}).Error)

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/login", nil)
	setupLogin(user, nil, c)

	assert.Equal(t, http.StatusConflict, recorder.Code)
	var stored model.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.Equal(t, previousLastLoginAt, stored.LastLoginAt)
}

func TestSiteSessionCookieAndCredentialIsolation(t *testing.T) {
	user, _ := setupSecurityEnrollmentTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.Site{}, &model.Organization{}, &model.OrganizationMember{}))
	org := model.Organization{Name: "Acme", Status: "active"}
	require.NoError(t, model.DB.Create(&org).Error)
	site := model.Site{Kind: model.SiteOrganization, PathKey: []byte("企业1"), Status: "active", OrganizationID: &org.ID}
	require.NoError(t, model.DB.Create(&site).Error)
	other := &model.Site{ID: site.ID + 1, Kind: model.SiteRetail, PathKey: []byte("retail"), Status: "active"}
	_, err := model.ResolveSiteUser(model.DB, &site, user.Id)
	require.ErrorIs(t, err, model.ErrSiteMismatch)
	employee := model.User{AccountType: model.AccountOrganization, OrganizationID: org.ID, Username: "employee", Password: "unused", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "employee"}
	require.NoError(t, model.DB.Create(&employee).Error)
	member := model.OrganizationMember{OrganizationID: org.ID, UserID: employee.Id, Status: model.MemberActive}
	require.NoError(t, model.DB.Create(&member).Error)
	binding, err := model.ResolveSiteUser(model.DB, &site, employee.Id)
	require.NoError(t, err)
	require.Equal(t, member.ID, binding.MemberID)
	bundle, err := service.CreateSiteLoginSession(binding, employee.Id, employee.AuthVersion, "password", "", "")
	require.NoError(t, err)
	ctx := model.WithSite(t.Context(), &site)
	wrong := model.WithSite(t.Context(), other)
	_, _, err = service.RefreshSiteLoginSession(wrong, bundle.RefreshToken, "", "", "")
	require.ErrorIs(t, err, model.ErrSiteMismatch)
	updated, _, err := service.RefreshSiteLoginSession(ctx, bundle.RefreshToken, "", "", "")
	require.NoError(t, err)
	token := model.Token{UserId: employee.Id, Key: "sitekey", UnlimitedQuota: true}
	require.NoError(t, token.BindToSite(ctx))
	require.NoError(t, token.Insert())
	_, err = model.ValidateSiteToken(wrong, token.Key)
	require.ErrorIs(t, err, model.ErrSiteMismatch)
	_, err = model.ValidateSiteToken(ctx, token.Key)
	require.NoError(t, err)
	for _, clear := range []bool{false, true} {
		response := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(response)
		c.Request = httptest.NewRequestWithContext(ctx, "POST", "/api/user/auth/refresh", nil)
		if clear {
			service.ClearRefreshCookie(c)
		} else {
			service.WriteRefreshCookie(c, updated.RefreshToken)
		}
		cookies := response.Result().Cookies()
		require.Len(t, cookies, 2)
		assert.Equal(t, "/%E4%BC%81%E4%B8%9A1/api/user/auth", cookies[0].Path)
		assert.True(t, cookies[0].HttpOnly)
		assert.Equal(t, "/%E4%BC%81%E4%B8%9A1/", cookies[1].Path)
		for _, cookie := range cookies {
			assert.Equal(t, clear, cookie.MaxAge < 0)
			assert.Equal(t, http.SameSiteStrictMode, cookie.SameSite)
			assert.Equal(t, common.SessionCookieSecure, cookie.Secure)
		}
	}
	require.NoError(t, model.DB.Model(&member).Update("status", model.MemberDisabled).Error)
	_, err = model.ValidateSiteToken(ctx, token.Key)
	require.ErrorIs(t, err, model.ErrSiteMismatch)
	_, _, err = service.RefreshSiteLoginSession(ctx, updated.RefreshToken, "", "", "")
	require.ErrorIs(t, err, model.ErrSiteMismatch)
}

func TestOrganizationProvisioningHTTP(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	previousLogin := common.PasswordLoginEnabled
	t.Cleanup(func() { common.PasswordLoginEnabled = previousLogin })
	common.PasswordLoginEnabled = true
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Site{}, &model.Organization{}, &model.OrganizationMember{}, &model.OrganizationMemberGroup{}, &model.OrganizationWallet{}, &model.OrganizationAudit{}, &model.Channel{}))
	kind := model.SitePlatform
	site := model.Site{Kind: kind, SystemKey: &kind, PathKey: []byte(kind), Status: "active"}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, db.Model(&model.UserSession{}).Where("sid = ?", identity.SessionID).Update("site_id", site.ID).Error)
	require.NoError(t, db.Create(&model.TwoFA{UserId: user.Id, IsEnabled: true, Secret: "JBSWY3DPEHPK3PXP"}).Error)
	request := func(raw string, site *model.Site, identity service.AuthIdentity, handler gin.HandlerFunc, proof string) *httptest.ResponseRecorder {
		return securityEnrollmentRequest("POST", "/api/admin/organizations", raw, proof, identity, func(c *gin.Context) {
			c.Set(common.RequestIdKey, "test-request")
			c.Request = c.Request.WithContext(model.WithSite(c.Request.Context(), site))
			handler(c)
		})
	}
	const initial = "Ab123456"
	provisionWith := func(path, password string) *httptest.ResponseRecorder {
		raw := `{"name":"Example","path_key":"` + path + `","admin":{"username":"employee1","password":"` + password + `"},"reason":"test"}`
		op, err := service.OrganizationOperation(site.ID, 0, 0, "create", []byte(raw))
		require.NoError(t, err)
		return request(raw, &site, identity, WriteOrganization, issueSecurityEnrollmentProof(t, identity, op, service.VerificationMethodTwoFA))
	}
	provision := func(path string) *httptest.ResponseRecorder {
		return provisionWith(path, initial)
	}
	common.PasswordLoginEnabled = false
	require.Equal(t, http.StatusBadRequest, provision("disabled").Code)
	common.PasswordLoginEnabled = true
	common.PasswordLoginEncryptionEnabled = true
	require.Equal(t, http.StatusBadRequest, provision("unencrypted").Code)
	common.PasswordLoginEncryptionEnabled = false
	for _, password := range []string{"", "short", "                  ", "password123"} {
		failed := provisionWith("invalid", password)
		require.Equal(t, http.StatusBadRequest, failed.Code)
		assert.Equal(t, "ORGANIZATION_INITIAL_PASSWORD_INVALID", gjson.GetBytes(failed.Body.Bytes(), "code").String())
		_, err := model.SiteByPath(db, "invalid")
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	}
	checkConflict := func(path, code, message string) {
		t.Helper()
		response := provision(path)
		require.Equal(t, http.StatusConflict, response.Code)
		result := gjson.ParseBytes(response.Body.Bytes())
		assert.Equal(t, gjson.False, result.Get("success").Type)
		assert.Equal(t, code, result.Get("code").String())
		assert.Equal(t, message, result.Get("message_key").String())
		assert.Equal(t, message, result.Get("message").String())
		assert.False(t, result.Get("data").Exists())
		assert.NotContains(t, response.Body.String(), "employee1")
	}
	const pathMessage = "This site path is reserved or already in use. Choose a different path."
	checkConflict("RETAIL", "ORGANIZATION_SITE_PATH_CONFLICT", pathMessage)
	response := provision("企业1")
	require.Equal(t, 200, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "/%E4%BC%81%E4%B8%9A1/v1")
	assert.NotContains(t, response.Body.String(), "activation_token")
	assert.NotContains(t, response.Body.String(), initial)
	assert.NotContains(t, response.Body.String(), "password")
	checkConflict("企业1", "ORGANIZATION_SITE_PATH_CONFLICT", pathMessage)
	require.Equal(t, http.StatusOK, provisionWith("企业2", "another enterprise pass1!").Code)
	second, err := model.SiteByPath(db, "企业2")
	require.NoError(t, err)
	other, err := model.SiteByPath(db, "企业1")
	require.NoError(t, err)
	for _, raw := range []string{`{"password":"another admin password"}`, `{"role":100}`, `{"quota":99}`, `{"organization_id":42}`, `{"balance":100}`, `{}{}`} {
		assert.Equal(t, 400, request(raw, other, identity, OrganizationMembers, "").Code)
	}
	pat := identity
	pat.SessionID = model.AccessTokenSessionID(3)
	assert.Equal(t, 403, request("{}", other, pat, OrganizationMembers, "").Code)
	assert.Equal(t, 403, request("{}", other, service.AuthIdentity{}, OrganizationMembers, "").Code)

	require.NoError(t, db.AutoMigrate(&model.ModelGroup{}, &model.ModelGroupChannel{}, &model.ModelGroupModel{}, &model.Option{}, &model.OrganizationContract{}, &model.ContractGroup{}, &model.ContractModelOverride{}, &model.ContractPriceItem{}, &model.PriceRevision{}))
	group := model.ModelGroup{Code: "testgroup", Name: "testgroup", Enabled: true, BaseRatio: 1}
	require.NoError(t, db.Create(&group).Error)
	orgID := *other.OrganizationID
	withID := func(handler gin.HandlerFunc) gin.HandlerFunc {
		return func(c *gin.Context) { c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(orgID)}}; handler(c) }
	}
	draft := `{"expected_version":0,"mode":"floating","effective_at":1,"expires_at":4102444800,"groups":[{"model_group_id":` + strconv.Itoa(group.ID) + `,"enabled":false}],"reason":"test"`
	preview := request(draft+"}", &site, identity, withID(PreviewOrganizationContract), "")
	require.Equal(t, 200, preview.Code, preview.Body.String())
	hash := gjson.GetBytes(preview.Body.Bytes(), "data.preview_hash").String()
	require.NotEmpty(t, hash)
	raw := draft + `,"preview_hash":"` + hash + `"}`
	op, err := service.OrganizationOperation(site.ID, orgID, 0, "publish_contract", []byte(raw))
	require.NoError(t, err)
	proof := issueSecurityEnrollmentProof(t, identity, op, service.VerificationMethodTwoFA)
	publish := func(identity service.AuthIdentity, proof string) int {
		return request(raw, &site, identity, withID(PublishOrganizationContract), proof).Code
	}
	assert.Equal(t, 403, publish(pat, proof))
	assert.NotEqual(t, 200, publish(identity, ""))
	require.Equal(t, 200, publish(identity, proof))
	assert.NotEqual(t, 200, publish(identity, proof))
	require.Equal(t, 409, request(raw, &site, identity, withID(PreviewOrganizationContract), "").Code)

	adminID := int(gjson.GetBytes(response.Body.Bytes(), "data.admin_member_id").Int())
	require.Positive(t, adminID)
	payload := func(limit string) string {
		return `{"action":"admin_grants","admin_member_id":` + strconv.Itoa(adminID) +
			`,"limit_type":"monthly","limit_quota":` + limit + `,"group_ids":[` + strconv.Itoa(group.ID) + `],"reason":"support"}`
	}
	grant := func(raw, proof, source string, who service.AuthIdentity) *httptest.ResponseRecorder {
		return securityEnrollmentRequest(http.MethodPatch, "/api/admin/organizations/"+strconv.Itoa(orgID), raw, proof, who, func(c *gin.Context) {
			c.Set(common.RequestIdKey, "admin-grant")
			c.Request = c.Request.WithContext(model.WithSite(c.Request.Context(), &site))
			c.Request.Header.Set("Sec-Fetch-Site", source)
			withID(WriteOrganization)(c)
		})
	}
	approve := func(target int) string {
		op, err := service.OrganizationOperation(site.ID, orgID, target, "admin_grants", []byte(payload("70")))
		require.NoError(t, err)
		return issueSecurityEnrollmentProof(t, identity, op, service.VerificationMethodTwoFA)
	}
	assert.Equal(t, 400, grant(payload("null"), "", "", identity).Code)
	assert.Equal(t, 403, grant(payload("70"), "", "", identity).Code)
	assert.Equal(t, 403, grant(payload("70"), approve(adminID+1), "", identity).Code)
	assert.Equal(t, 400, grant(payload("70"), approve(adminID), "", identity).Code, "disabled contract group")
	require.NoError(t, db.Model(&model.ContractGroup{}).Where("model_group_id = ?", group.ID).Update("enabled", true).Error)
	proof = approve(adminID)
	assert.Equal(t, 403, grant(payload("70"), proof, "cross-site", identity).Code)
	assert.Equal(t, 403, grant(payload("70"), proof, "same-origin", pat).Code)
	assert.Equal(t, 403, grant(payload("80"), proof, "same-origin", identity).Code)
	updated := grant(payload("70"), proof, "same-origin", identity)
	require.Equal(t, 200, updated.Code, updated.Body.String())
	assert.Equal(t, 403, grant(payload("70"), proof, "same-origin", identity).Code)
	var audit model.OrganizationAudit
	require.NoError(t, db.Where("organization_id = ? AND action = ?", orgID, "organization.admin_grants").Take(&audit).Error)
	assert.Equal(t, adminID, audit.TargetID)
	assert.Equal(t, user.Id, audit.ActorID)
	assert.EqualValues(t, 0, gjson.Get(audit.BeforeValue, "limit_quota").Int())
	assert.EqualValues(t, 70, gjson.Get(audit.AfterValue, "limit_quota").Int())
	assert.EqualValues(t, group.ID, gjson.Get(audit.AfterValue, "group_ids.0").Int())
	list := securityEnrollmentRequest(http.MethodGet, "/api/admin/organizations", "", "", identity, func(c *gin.Context) {
		c.Request = c.Request.WithContext(model.WithSite(c.Request.Context(), &site))
		ListOrganizations(c)
	})
	require.Equal(t, 200, list.Code, list.Body.String())
	item := gjson.GetBytes(list.Body.Bytes(), "data.0")
	assert.EqualValues(t, adminID, item.Get("admin_member_id").Int())
	assert.Equal(t, "monthly", item.Get("admin_limit_type").String())
	assert.EqualValues(t, 70, item.Get("admin_limit_quota").Int())
	assert.EqualValues(t, group.ID, item.Get("admin_group_ids.0").Int())
	assert.False(t, item.Get("activation_token").Exists())

	duplicate := `{"action":"replace_admin","admin":{"username":"employee1","password":"new initial password1!"},"reason":"test"}`
	op, err = service.OrganizationOperation(site.ID, orgID, 0, "replace_admin", []byte(duplicate))
	require.NoError(t, err)
	conflict := grant(duplicate, issueSecurityEnrollmentProof(t, identity, op, service.VerificationMethodTwoFA), "", identity)
	require.Equal(t, http.StatusConflict, conflict.Code)
	assert.Equal(t, "ORGANIZATION_IDENTITY_CONFLICT", gjson.GetBytes(conflict.Body.Bytes(), "code").String())
	assert.NotContains(t, conflict.Body.String(), "employee1")

	login := func(tenant *model.Site, password string) *httptest.ResponseRecorder {
		return request(`{"username":"employee1","password":"`+password+`"}`, tenant, service.AuthIdentity{}, Login, "")
	}
	assert.False(t, gjson.GetBytes(login(second, initial).Body.Bytes(), "success").Bool())
	challenge := login(other, initial)
	require.Equal(t, http.StatusOK, challenge.Code)
	token := gjson.GetBytes(challenge.Body.Bytes(), "data.activation_token").String()
	require.NotEmpty(t, token)
	assert.Empty(t, challenge.Result().Cookies())
	assert.NotContains(t, challenge.Body.String(), "access_token")
	assert.NotContains(t, challenge.Body.String(), initial)
	assert.Contains(t, challenge.Header().Get("Cache-Control"), "no-store")
	activate := func() bool {
		result := request(`{"token":"`+token+`","password":"activation test passphrase1!"}`, other, service.AuthIdentity{}, ActivateOrganizationMember, "")
		require.Equal(t, http.StatusOK, result.Code)
		assert.NotContains(t, result.Body.String(), token)
		assert.NotContains(t, result.Body.String(), "activation test passphrase1!")
		return gjson.GetBytes(result.Body.Bytes(), "success").Bool()
	}
	common.PasswordLoginEncryptionEnabled = true
	assert.False(t, activate())
	common.PasswordLoginEncryptionEnabled = false
	require.True(t, activate())
	assert.False(t, activate())
	assert.False(t, gjson.GetBytes(login(other, initial).Body.Bytes(), "success").Bool())
	assert.NotEmpty(t, gjson.GetBytes(login(other, "activation test passphrase1!").Body.Bytes(), "data.access_token").String())
}

func TestOrganizationFinancialHTTPAndExport(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Site{}, &model.Organization{}, &model.OrganizationWallet{}, &model.OrganizationAudit{},
		&model.OrganizationMember{}, &model.OrganizationCharge{}, &model.OrganizationLedger{}, &model.MemberUsagePeriod{}))
	kind := model.SitePlatform
	platform := model.Site{Kind: kind, SystemKey: &kind, PathKey: []byte(kind), Status: "active"}
	require.NoError(t, db.Create(&platform).Error)
	require.NoError(t, db.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, db.Model(&model.UserSession{}).Where("sid = ?", identity.SessionID).Update("site_id", platform.ID).Error)
	require.NoError(t, db.Create(&model.TwoFA{UserId: user.Id, IsEnabled: true, Secret: "JBSWY3DPEHPK3PXP"}).Error)
	org := model.Organization{Name: "Example", Status: "active"}
	require.NoError(t, db.Create(&org).Error)
	site := model.Site{Kind: model.SiteOrganization, PathKey: []byte("tenant"), OrganizationID: &org.ID, Status: "active"}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.OrganizationWallet{OrganizationID: org.ID}).Error)
	command := func(action, raw, proof string) *httptest.ResponseRecorder {
		return securityEnrollmentRequest(http.MethodPost, "/api/admin/organizations", raw, proof, identity, func(c *gin.Context) {
			c.Set(common.RequestIdKey, "business-test")
			c.Request = c.Request.WithContext(model.WithSite(c.Request.Context(), &platform))
			c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(org.ID)}}
			PlatformOrganizationAdjustment(action)(c)
		})
	}
	approve := func(action, raw string) string {
		op, err := service.OrganizationOperation(platform.ID, org.ID, 0, action, []byte(raw))
		require.NoError(t, err)
		return issueSecurityEnrollmentProof(t, identity, op, service.VerificationMethodTwoFA)
	}
	const credit = `{"operation_id":"=invoice","amount":25,"reason":"payment"}`
	require.Equal(t, http.StatusForbidden, command(model.OrgCredit, credit, "").Code)
	proof := approve(model.OrgCredit, credit)
	resp := command(model.OrgCredit, credit, proof)
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	assert.NotContains(t, resp.Body.String(), "balance")
	assert.Equal(t, http.StatusForbidden, command(model.OrgCredit, credit, proof).Code)
	assert.Equal(t, http.StatusOK, command(model.OrgCredit, credit, approve(model.OrgCredit, credit)).Code)
	const changed = `{"operation_id":"=invoice","amount":27,"reason":"payment"}`
	assert.Equal(t, http.StatusConflict, command(model.OrgCredit, changed, approve(model.OrgCredit, changed)).Code)
	const reversal = `{"operation_id":"reverse-1","amount":4,"reference":"=invoice","reason":"correction"}`
	assert.Equal(t, http.StatusForbidden, command(model.OrgReverse, reversal, approve(model.OrgCredit, reversal)).Code)
	assert.Equal(t, http.StatusOK, command(model.OrgReverse, reversal, approve(model.OrgReverse, reversal)).Code)
	const fakeRefund = `{"operation_id":"refund-1","amount":4,"charge_id":"missing","reference":"=invoice","reason":"return"}`
	assert.NotEqual(t, http.StatusOK, command(model.OrgRefund, fakeRefund, approve(model.OrgRefund, fakeRefund)).Code)
	for _, bad := range []string{
		`{"operation_id":"x","amount":-3,"reason":"test"}`,
		`{"operation_id":"x","amount":9007199254740992,"reason":"test"}`,
		`{"operation_id":"x","amount":2.2,"reason":"test"}`,
		`{"operation_id":"x","amount":1,"reason":"test","organization_id":1}`,
	} {
		assert.Equal(t, http.StatusBadRequest, command(model.OrgCredit, bad, "").Code)
	}
	var wallet model.OrganizationWallet
	require.NoError(t, db.Where("organization_id = ?", org.ID).Take(&wallet).Error)
	assert.EqualValues(t, 21, wallet.Balance)
	admin := model.User{Username: "finance-admin", Password: "unused", AccountType: model.AccountOrganization, OrganizationID: org.ID,
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Omit("AffCode", "VIPLevel").Create(&admin).Error)
	member := model.OrganizationMember{UserID: admin.Id, OrganizationID: org.ID, Status: model.MemberActive}
	require.NoError(t, db.Create(&member).Error)
	require.NoError(t, db.Model(&org).Update("admin_member_id", member.ID).Error)
	binding, err := model.ResolveSiteUser(db, &site, admin.Id)
	require.NoError(t, err)
	require.NoError(t, model.PublishUserAuthCache(admin.Id))
	bundle, err := service.CreateSiteLoginSession(binding, admin.Id, admin.AuthVersion, "password", "127.0.0.1", "export-test")
	require.NoError(t, err)
	manager, err := service.ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	report := func(query string, who service.AuthIdentity) *httptest.ResponseRecorder {
		return securityEnrollmentRequest(http.MethodGet, "/api/organization/ledger/export"+query, "", "", who, func(c *gin.Context) {
			c.Request = c.Request.WithContext(model.WithSite(c.Request.Context(), &site))
			OrganizationReports("ledger", true)(c)
		})
	}
	export := report("", manager)
	require.Equal(t, http.StatusOK, export.Code)
	assert.Contains(t, export.Header().Get("Content-Type"), "text/csv")
	assert.Contains(t, export.Body.String(), "'=invoice")
	assert.NotContains(t, export.Body.String(), ",=invoice")
	assert.NotContains(t, export.Body.String(), "payment")
	assert.NotContains(t, export.Body.String(), "correction")
	for _, unsafe := range []string{"=1+1", "  =2", "\t+1", "\n-1", "\uFEFF@x", "＝3", "＠a"} {
		assert.Equal(t, byte('\''), organizationCSVText(unsafe)[0])
	}
	assert.Equal(t, http.StatusBadRequest, report("?organization_id=1", manager).Code)
	missing := report("?member_id=10001", manager)
	assert.Equal(t, http.StatusNotFound, missing.Code)
	tenantB := model.Organization{Name: "not included", Status: "active"}
	require.NoError(t, db.Create(&tenantB).Error)
	employeeB := model.User{Username: "other-employee", AccountType: model.AccountOrganization, OrganizationID: tenantB.ID, Password: "unused", AffCode: "other-member"}
	require.NoError(t, db.Create(&employeeB).Error)
	memberB := model.OrganizationMember{OrganizationID: tenantB.ID, UserID: employeeB.Id, Status: model.MemberActive}
	require.NoError(t, db.Create(&memberB).Error)
	require.NoError(t, db.Create(&model.OrganizationLedger{OrganizationID: tenantB.ID, MemberID: memberB.ID, OperationID: "private operation", Reason: "other company", Kind: model.OrgCredit, Balance: 143}).Error)
	foreign := report("?member_id="+strconv.Itoa(memberB.ID), manager)
	assert.Equal(t, missing.Code, foreign.Code)
	assert.Equal(t, missing.Body.String(), foreign.Body.String())
	assert.NotContains(t, report("", manager).Body.String(), "other company")
	assert.Equal(t, http.StatusForbidden, report("", identity).Code)
	require.NoError(t, db.Model(&model.UserSession{}).Where("sid = ?", manager.SessionID).Update("status", model.UserSessionStatusRevoked).Error)
	revoked := report("", manager)
	assert.Equal(t, http.StatusForbidden, revoked.Code)
	assert.NotContains(t, revoked.Body.String(), "invoice")
}

func TestOrganizationMemberViewsHTTP(t *testing.T) {
	_, identity := setupSecurityEnrollmentTest(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Site{}, &model.Organization{}, &model.OrganizationMember{}, &model.Token{},
		&model.ModelGroup{}, &model.ContractGroup{}, &model.OrganizationContract{}))
	org := model.Organization{Name: "Organization", Status: "active"}
	require.NoError(t, db.Create(&org).Error)
	site := model.Site{Kind: model.SiteOrganization, OrganizationID: &org.ID, Status: "active", PathKey: []byte("company")}
	require.NoError(t, db.Create(&site).Error)
	member := func(name string) (model.OrganizationMember, service.AuthIdentity) {
		t.Helper()
		u := model.User{Username: name, AccountType: model.AccountOrganization, OrganizationID: org.ID, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
		require.NoError(t, db.Omit("AffCode", "VIPLevel").Create(&u).Error)
		m := model.OrganizationMember{OrganizationID: org.ID, UserID: u.Id, Status: model.MemberActive}
		require.NoError(t, db.Create(&m).Error)
		binding := site.Binding()
		binding.MemberID = m.ID
		require.NoError(t, model.PublishUserAuthCache(u.Id))
		bundle, err := service.CreateSiteLoginSession(binding, u.Id, u.AuthVersion, "password", "127.0.0.1", "member-view")
		require.NoError(t, err)
		who, err := service.ParseAccessToken(bundle.AccessToken)
		require.NoError(t, err)
		return m, who
	}
	admin, manager := member("manager")
	require.NoError(t, db.Model(&org).Update("admin_member_id", admin.ID).Error)
	staff, employee := member("staff")
	request := func(who service.AuthIdentity, target int) *httptest.ResponseRecorder {
		path := "/api/organization/members/groups"
		if target > 0 {
			path = "/api/organization/members/" + strconv.Itoa(target) + "/keys"
		}
		return securityEnrollmentRequest(http.MethodGet, path, "", "", who, func(c *gin.Context) {
			c.Request = c.Request.WithContext(model.WithSite(c.Request.Context(), &site))
			if target == 0 {
				OrganizationMemberGroups(c)
			} else {
				withAccessTokenID(OrganizationMemberKeys, target)(c)
			}
		})
	}
	pat := manager
	pat.SessionID = model.AccessTokenSessionID(1)
	for _, id := range []int{0, staff.ID} {
		assert.Equal(t, 403, request(pat, id).Code)
		assert.Equal(t, 404, request(employee, id).Code)
		assert.Equal(t, 404, request(identity, id).Code)
	}
	assert.Equal(t, 404, request(manager, admin.ID).Code)
	assert.Equal(t, 404, request(manager, staff.ID+1000).Code)
	for _, id := range []int{0, staff.ID} {
		response := request(manager, id)
		require.Equal(t, 200, response.Code, response.Body.String())
		assert.Equal(t, "[]", gjson.GetBytes(response.Body.Bytes(), "data").Raw)
	}
	now := time.Now().Unix()
	contract := model.OrganizationContract{OrganizationID: org.ID, Version: 1, Status: "published", Mode: "floating", EffectiveAt: now - 60, ExpiresAt: now + 3600}
	require.NoError(t, db.Create(&contract).Error)
	for i, code := range []string{"enabled", "disabled-group", "disabled-term"} {
		group := model.ModelGroup{Code: code, Name: code, Enabled: i != 1, BaseRatio: 2}
		require.NoError(t, db.Create(&group).Error)
		require.NoError(t, db.Create(&model.ContractGroup{ContractID: contract.ID, ModelGroupID: group.ID, Enabled: i != 2, Position: i}).Error)
	}
	groups := request(manager, 0)
	require.Equal(t, 200, groups.Code)
	group := gjson.GetBytes(groups.Body.Bytes(), "data")
	require.Len(t, group.Array(), 1)
	assert.Equal(t, "enabled", group.Get("0.code").String())
	assert.Equal(t, "enabled", group.Get("0.name").String())
	assert.Positive(t, group.Get("0.id").Int())
	assert.Len(t, group.Get("0").Map(), 3)
	require.NoError(t, db.Model(&contract).Update("expires_at", now-1).Error)
	assert.Equal(t, "[]", gjson.GetBytes(request(manager, 0).Body.Bytes(), "data").Raw)

	key := model.Token{Key: "masked-staff-token-secret", Name: "API", Status: common.TokenStatusEnabled, SiteID: site.ID,
		OrganizationID: org.ID, MemberID: staff.ID, UserId: staff.UserID, ReservedQuota: 120, UsedQuota: 17, RemainQuota: 12345}
	require.NoError(t, db.Create(&key).Error)
	for i := range 4 {
		wrong := key
		wrong.Id, wrong.Key = 0, "wrong-key-"+strconv.Itoa(i)
		switch i {
		case 0:
			wrong.SiteID++
		case 1:
			wrong.OrganizationID++
		case 2:
			wrong.MemberID++
		case 3:
			wrong.UserId++
		}
		require.NoError(t, db.Create(&wrong).Error)
	}
	keys := request(manager, staff.ID)
	require.Equal(t, 200, keys.Code)
	assert.NotContains(t, keys.Body.String(), key.Key)
	data := gjson.GetBytes(keys.Body.Bytes(), "data")
	require.Len(t, data.Array(), 1)
	assert.Len(t, data.Get("0").Map(), 6)
	assert.Equal(t, key.GetMaskedKey(), data.Get("0.key").String())
	assert.Equal(t, key.Name, data.Get("0.name").String())
	assert.EqualValues(t, key.Status, data.Get("0.status").Int())
	assert.EqualValues(t, key.Id, data.Get("0.id").Int())
	assert.EqualValues(t, key.UsedQuota, data.Get("0.used_quota").Int())
	assert.EqualValues(t, key.ReservedQuota, data.Get("0.reserved_quota").Int())
	t.Run("organization enrollment", func(t *testing.T) {
		require.NoError(t, db.AutoMigrate(&model.Option{}, &model.OrganizationAudit{}))
		require.NoError(t, db.Create(&model.TwoFA{UserId: manager.UserID, IsEnabled: true, Secret: "JBSWY3DPEHPK3PXP"}).Error)
		previous, encrypted := common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled
		common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled = true, false
		t.Cleanup(func() { common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled = previous, encrypted })
		post := func(handler gin.HandlerFunc, raw, proof string) *httptest.ResponseRecorder {
			return securityEnrollmentRequest(http.MethodPost, "/api/organization", raw, proof, manager, func(c *gin.Context) {
				c.Set(common.RequestIdKey, "org-join")
				c.Request = c.Request.WithContext(model.WithSite(c.Request.Context(), &site))
				handler(c)
			})
		}
		approve := func(action, raw string) string {
			op, err := service.OrganizationOperation(site.ID, org.ID, 0, action, []byte(raw))
			require.NoError(t, err)
			return issueSecurityEnrollmentProof(t, manager, op, service.VerificationMethodTwoFA)
		}
		success := func(handler gin.HandlerFunc, raw string) bool {
			response := post(handler, raw, "")
			assert.Empty(t, response.Result().Cookies())
			assert.NotContains(t, response.Body.String(), "access_token")
			return gjson.GetBytes(response.Body.Bytes(), "success").Bool()
		}
		const signUp = `{"username":"recruit","password":"Member92!"}`
		const open = `{"action":"set_registration","enabled":true,"reason":"staffing"}`
		const issue = `{"action":"issue_code","mode":"single","reason":"onboarding"}`
		assert.False(t, success(RegisterOrganizationMember, signUp))
		assert.Equal(t, http.StatusForbidden, post(ManageOrganizationEnrollment, open, "").Code)
		proof := approve("set_registration", open)
		assert.Equal(t, http.StatusForbidden, post(ManageOrganizationEnrollment, issue, proof).Code)
		require.Equal(t, http.StatusOK, post(ManageOrganizationEnrollment, open, proof).Code)
		require.Equal(t, http.StatusForbidden, post(ManageOrganizationEnrollment, open, proof).Code)
		assert.False(t, success(RegisterOrganizationMember, `{"username":"recruit","password":"Member92!","role":100}`))
		common.PasswordLoginEncryptionEnabled = true
		assert.False(t, success(RegisterOrganizationMember, signUp))
		common.PasswordLoginEncryptionEnabled = false
		assert.True(t, success(RegisterOrganizationMember, signUp))
		issued := post(ManageOrganizationEnrollment, issue, approve("issue_code", issue))
		token := gjson.GetBytes(issued.Body.Bytes(), "data.activation_token").String()
		require.NotEmpty(t, token)
		raw := `{"username":"colleague","password":"Member92!","token":"` + token + `"}`
		assert.True(t, success(ActivateOrganizationMember, raw))
		assert.False(t, success(ActivateOrganizationMember, strings.ReplaceAll(raw, "colleague", "another")))
	})
	require.NoError(t, db.Model(&org).Update("admin_member_id", staff.ID).Error)
	assert.Equal(t, 404, request(manager, staff.ID).Code)
	assert.Equal(t, 404, request(manager, 0).Code)
}

func TestFourSiteBrowserSessionIsolation(t *testing.T) {
	admin, _ := setupSecurityEnrollmentTest(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Site{}, &model.Organization{}, &model.OrganizationMember{}))
	require.NoError(t, db.Model(admin).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(admin.Id))
	oldLogin, oldSecure := common.PasswordLoginEnabled, common.SessionCookieSecure
	common.PasswordLoginEnabled, common.SessionCookieSecure = true, true
	t.Cleanup(func() { common.PasswordLoginEnabled, common.SessionCookieSecure = oldLogin, oldSecure })

	// The same personal account signs in to both the platform and retail sites.
	// Each organization has a separate member, all under one HTTPS origin.
	type tab struct {
		key, username, sid, access string
	}
	tabs := []tab{
		{key: model.SitePlatform, username: admin.Username},
		{key: model.SiteRetail, username: admin.Username},
		{key: "acme", username: "member-a"},
		{key: "企业1", username: "member-b"},
	}
	for _, current := range tabs {
		site := model.Site{Kind: current.key, PathKey: []byte(current.key), Status: "active"}
		if current.username == admin.Username {
			site.SystemKey = &current.key
		} else {
			org := model.Organization{Name: current.key, Status: "active"}
			require.NoError(t, db.Create(&org).Error)
			site.Kind, site.OrganizationID = model.SiteOrganization, &org.ID
			user := model.User{Username: current.username, Password: admin.Password, AccountType: model.AccountOrganization, OrganizationID: org.ID,
				Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
			require.NoError(t, db.Omit("AffCode", "VIPLevel").Create(&user).Error)
			require.NoError(t, db.Create(&model.OrganizationMember{UserID: user.Id, OrganizationID: org.ID, Status: model.MemberActive}).Error)
			require.NoError(t, model.PublishUserAuthCache(user.Id))
		}
		require.NoError(t, db.Create(&site).Error)
	}

	engine := gin.New()
	engine.POST("/api/user/login", Login)
	engine.GET("/api/user/sessions", middleware.UserAuth(), GetLoginSessions)
	engine.POST("/api/user/auth/refresh", middleware.SessionCookieOriginGuard(), RefreshAuth)
	engine.POST("/api/user/auth/logout", middleware.SessionCookieOriginGuard(), AuthLogout)
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)

	// net/http/cookiejar compares URL.Path directly with the wire Cookie Path.
	// Supply the encoded browser path here, including for the Chinese site.
	address := func(key, path string) *url.URL {
		return &url.URL{Scheme: "https", Host: "browser.test", Path: "/" + url.PathEscape(key) + path}
	}
	refresh := func(current tab) string {
		t.Helper()
		cookies := jar.Cookies(address(current.key, "/api/user/auth/refresh"))
		require.Equal(t, 2, len(cookies), current.key)
		for _, cookie := range cookies {
			if cookie.Name == service.RefreshCookieName {
				sid, ok := service.RefreshTokenSID(cookie.Value)
				require.True(t, ok && sid == current.sid, current.key)
				return cookie.Value
			}
		}
		t.Fatal("missing site refresh cookie")
		return ""
	}

	// Exercise the actual login, cookie rotation, Origin guard and bearer
	// middleware in memory. A different source deliberately supplies a valid
	// session from the wrong site, bypassing the browser's normal path filter.
	send := func(target, source tab, path string, expected int) gjson.Result {
		t.Helper()
		method, body := http.MethodPost, ""
		if path == "/api/user/sessions" {
			method = http.MethodGet
		}
		if path == "/api/user/login" {
			payload, err := common.Marshal(LoginRequest{Username: source.username, Password: "enrollment-password"})
			require.NoError(t, err)
			body = string(payload)
		}
		site, err := model.SiteByPath(db, target.key)
		require.NoError(t, err)
		ctx := model.WithSite(t.Context(), site)
		targetURL := address(target.key, path)
		req := httptest.NewRequestWithContext(ctx, method, "https://browser.test"+targetURL.Path, strings.NewReader(body))
		req.Header.Set("Origin", "https://browser.test")
		req.Header.Set("Content-Type", "application/json")
		if source.sid != "" {
			req.Header.Set("X-Auth-Session", source.sid)
			req.Header.Set("Authorization", "Bearer "+source.access)
		}
		for _, cookie := range jar.Cookies(address(source.key, path)) {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		http.StripPrefix("/"+target.key, engine).ServeHTTP(w, req)
		require.Equal(t, expected, w.Code, "%s %s", target.key, path)
		if source.key != target.key {
			assert.Zero(t, len(w.Header().Values("Set-Cookie")))
		}
		jar.SetCookies(targetURL, w.Result().Cookies())
		return gjson.ParseBytes(w.Body.Bytes())
	}

	for i := range tabs {
		current := &tabs[i]
		login := send(*current, *current, "/api/user/login", http.StatusOK)
		require.True(t, login.Get("success").Bool(), current.key)
		require.Equal(t, current.username, login.Get("data.user.username").String())
		current.sid, current.access = login.Get("data.session.sid").String(), login.Get("data.access_token").String()
		require.NotEmpty(t, current.sid)
		require.NotEmpty(t, current.access)
	}
	require.Zero(t, len(jar.Cookies(address("", ""))))
	for i, target := range tabs {
		for j, source := range tabs {
			if i == j {
				continue
			}
			for _, path := range []string{"/api/user/sessions", "/api/user/auth/refresh", "/api/user/auth/logout"} {
				denied := send(target, source, path, http.StatusForbidden)
				assert.False(t, denied.Get("data").Exists())
			}
		}
	}

	// Every surviving tab retains its own cookie and can list just its
	// current session, even when it shares the same user ID with another.
	checkTabs := func() {
		t.Helper()
		for _, other := range tabs {
			if other.sid == "" {
				require.Zero(t, len(jar.Cookies(address(other.key, "/api/user/auth/refresh"))))
				continue
			}
			page := jar.Cookies(address(other.key, "/dashboard/overview"))
			require.Equal(t, 1, len(page))
			assert.Equal(t, service.SessionHintCookieName, page[0].Name)
			active := send(other, other, "/api/user/sessions", http.StatusOK).Get("data").Array()
			require.Equal(t, 1, len(active))
			assert.Equal(t, other.sid, active[0].Get("sid").String())
			assert.True(t, active[0].Get("current").Bool())
		}
	}
	checkTabs()
	cookies := make(map[string]string)
	for _, current := range tabs {
		cookies[current.key] = refresh(current)
	}
	for i := range tabs {
		current := &tabs[i]
		result := send(*current, *current, "/api/user/auth/refresh", http.StatusOK)
		require.Equal(t, current.sid, result.Get("data.session.sid").String())
		require.Equal(t, current.username, result.Get("data.user.username").String())
		current.access = result.Get("data.access_token").String()
		require.NotEmpty(t, current.access)
		next := refresh(*current)
		assert.True(t, cookies[current.key] != next, "the current refresh cookie must rotate")
		cookies[current.key] = next
		for _, other := range tabs {
			assert.True(t, cookies[other.key] == refresh(other), other.key)
		}
	}
	checkTabs()
	for _, index := range []int{3, 0, 2, 1} {
		current := &tabs[index]
		logout := send(*current, *current, "/api/user/auth/logout", http.StatusOK)
		require.True(t, logout.Get("data.cookie_cleared").Bool())
		assert.Equal(t, current.sid, logout.Get("data.revoked_sid").String())
		send(*current, *current, "/api/user/sessions", http.StatusUnauthorized)
		current.sid = ""
		for _, other := range tabs {
			if other.sid != "" {
				assert.True(t, cookies[other.key] == refresh(other), other.key)
			}
		}
		checkTabs()
	}
}
