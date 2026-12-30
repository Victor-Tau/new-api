package router

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// accessTokenExemptRoutes are /api routes that never reach dashboard
// authentication, so a personal access token has no rule to satisfy there.
var accessTokenExemptRoutes = []string{
	// Anonymous pages and setup.
	"GET /api/setup",
	"POST /api/setup",
	"GET /api/status",
	"GET /api/uptime/status",
	"GET /api/notice",
	"GET /api/user-agreement",
	"GET /api/privacy-policy",
	"GET /api/about",
	"GET /api/home_page_content",
	"GET /api/ratio_config",
	"GET /api/user/groups",

	// Anonymous account entry points.
	"GET /api/verification",
	"GET /api/reset_password",
	"POST /api/user/reset",
	"POST /api/user/register",
	"GET /api/user/login/encryption-key",
	"POST /api/user/login",
	"POST /api/user/login/2fa",
	"POST /api/user/login/verify",
	"POST /api/user/login/passkey/begin",
	"POST /api/user/login/passkey/finish",
	"POST /api/user/passkey/login/begin",
	"POST /api/user/passkey/login/finish",
	"GET /api/oauth/wechat",
	"GET /api/oauth/telegram/login",
	"GET /api/oauth/telegram/bind/:flow_token",

	// Browser session cookie endpoints.
	"POST /api/user/auth/refresh",
	"POST /api/user/auth/logout",

	// Payment callbacks.
	"POST /api/stripe/webhook",
	"POST /api/creem/webhook",
	"POST /api/waffo/webhook",
	"POST /api/waffo-pancake/webhook/:env",
	"GET /api/user/epay/notify",
	"POST /api/user/epay/notify",
	"GET /api/subscription/epay/notify",
	"POST /api/subscription/epay/notify",
	"GET /api/subscription/epay/return",
	"POST /api/subscription/epay/return",

	// API key authentication (TokenAuthReadOnly).
	"GET /api/usage/token/",
	"GET /api/log/token",
}

// accessTokenHelperRoutes are declared through handlePermissionRoute outside
// channelPermissionRoutes.
var accessTokenHelperRoutes = map[string]authz.Permission{
	"GET /api/task_plugin_options": authz.TaskPluginBind,
	"GET /api/audit":               authz.AuditRead,
}

func newAccessTokenScopeTestEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	// A permission route that is also in the static table panics here.
	require.NotPanics(t, func() {
		SetApiRouter(engine)
		SetDashboardRouter(engine)
		SetRelayRouter(engine)
		SetTaskPluginProtocolRouter(engine)
		SetVideoRouter(engine)
		SetTaskRouter(engine)
	})
	return engine
}

func TestAccessTokenRouteRulesCoverEveryDashboardRoute(t *testing.T) {
	engine := newAccessTokenScopeTestEngine(t)
	exempt := map[string]bool{}
	for _, key := range accessTokenExemptRoutes {
		exempt[key] = true
	}
	registered := map[string]bool{}
	panel := map[string]bool{}
	for _, route := range engine.Routes() {
		if !strings.HasPrefix(route.Path, "/api/") && !strings.HasPrefix(route.Path, "/pg/") {
			continue
		}
		key := route.Method + " " + route.Path
		registered[key] = true
		if !exempt[key] {
			panel[key] = true
		}
	}
	for _, key := range accessTokenExemptRoutes {
		assert.True(t, registered[key], "exempt route %s is no longer registered", key)
	}

	declared := map[string]int{}
	for _, key := range middleware.AccessTokenRouteRuleKeys() {
		declared[key]++
	}
	for key := range panel {
		assert.Equal(t, 1, declared[key], "panel route %s must be declared exactly once", key)
	}
	for key := range declared {
		assert.True(t, panel[key], "declared route %s is not a registered panel route", key)
	}

	permissionRoutes := map[string]authz.Permission{}
	for _, route := range channelPermissionRoutes {
		permissionRoutes[route.method+" "+joinPaths("/api/channel", route.path)] = route.permission
	}
	for key, permission := range accessTokenHelperRoutes {
		permissionRoutes[key] = permission
	}
	for key, permission := range permissionRoutes {
		rule, ok := middleware.AccessTokenRouteRule(key)
		require.True(t, ok, key)
		assert.Equal(t, "scope", rule.Kind(), key)
		assert.Equal(t, service.AccessTokenScopeOf(permission), rule.Scope(), key)
	}
}

func TestDashboardPerfMetricsRequiresAdminReadAccess(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.AuditLog{}, &model.PerfMetric{}))
	engine := gin.New()
	SetApiRouter(engine)
	for _, tc := range []struct {
		name, scope string
		role, want  int
	}{
		{"guest", "", 0, http.StatusUnauthorized},
		{"member", "log:read", common.RoleCommonUser, http.StatusForbidden},
		{"admin-profile", "profile:read", common.RoleAdminUser, http.StatusForbidden},
		{"admin-log", "log:read", common.RoleAdminUser, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/data/perf-metrics/summary", nil)
			if tc.role != 0 {
				user := model.User{Username: tc.name, AffCode: tc.name, Role: tc.role, Group: "default", Status: common.UserStatusEnabled}
				require.NoError(t, model.DB.Create(&user).Error)
				suffix, err := common.GenerateRandomCharsKey(43)
				require.NoError(t, err)
				raw := model.AccessTokenPrefix + suffix
				token := model.UserAccessToken{Name: tc.name, TokenHash: model.AccessTokenFingerprint(raw), TokenHint: model.AccessTokenHint(raw)}
				require.NoError(t, token.SetScopes([]string{tc.scope}))
				require.NoError(t, model.CreateUserAccessToken(user.Id, &token, service.AccessTokenMaxPerUser))
				req.Header.Set("Authorization", "Bearer "+raw)
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)
			assert.Equal(t, tc.want, recorder.Code)
			assert.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")
		})
	}
}

func TestMonthlyUserConsumptionRanking(t *testing.T) {
	setupRelayRouterTestDB(t)
	exerciseMonthlyUserConsumptionRanking(t)
}

func exerciseMonthlyUserConsumptionRanking(t *testing.T) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.QuotaData{}, &model.UserSession{}, &model.UserAccessToken{}, &model.AuditLog{}))
	previousRegister, previousPasswordRegister, previousVerification := common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled
	previousSignupQuota, previousDefaultToken := common.QuotaForNewUser, constant.GenerateDefaultToken
	settings := operation_setting.GetGeneralSetting()
	previousSettings, previousExchange, previousQuotaPerUnit := *settings, operation_setting.USDExchangeRate, common.QuotaPerUnit
	t.Cleanup(func() {
		common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = previousRegister, previousPasswordRegister, previousVerification
		common.QuotaForNewUser, constant.GenerateDefaultToken = previousSignupQuota, previousDefaultToken
		*settings, operation_setting.USDExchangeRate, common.QuotaPerUnit = previousSettings, previousExchange, previousQuotaPerUnit
	})
	common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = true, true, false
	common.QuotaForNewUser, constant.GenerateDefaultToken = 0, false
	settings.QuotaDisplayType, common.QuotaPerUnit = operation_setting.QuotaDisplayTypeUSD, common.DefaultQuotaPerUnit
	engine := gin.New()
	SetApiRouter(engine)
	const path = "/api/data/users/monthly-ranking"
	request := func(method, path, token, body string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, req)
		require.Equal(t, status, recorder.Code, recorder.Body.String())
		return recorder.Body.String()
	}
	assert.NotContains(t, request(http.MethodGet, path, "", "", http.StatusUnauthorized), `"entries"`)
	assert.Contains(t, request(http.MethodPost, "/api/user/register", "", `{"username":"林示例","password":"test-password1","setting":"{\"pebble_default\":{\"trait\":0}}"}`, http.StatusOK), `"success":true`)
	var registered model.User
	require.NoError(t, model.DB.Where("username = ?", "林示例").First(&registered).Error)
	var stored struct {
		PebbleDefault *dto.PebbleAvatar `json:"pebble_default"`
	}
	require.NoError(t, common.UnmarshalJsonStr(registered.Setting, &stored))
	// User 1's parts from pebbleTraits(1) in the control panel.
	defaultAvatar := dto.PebbleAvatar{Trait: 3, Eyes: 3, Palette: 5, Blush: true}
	require.Equal(t, &defaultAvatar, stored.PebbleDefault)
	auth, err := service.CreateLoginSession(registered.Id, "password", "127.0.0.1", "test")
	require.NoError(t, err)
	assert.Contains(t, request(http.MethodGet, path, auth.AccessToken, "", http.StatusOK), `"entries":[]`)

	suffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	rawToken := model.AccessTokenPrefix + suffix
	personalToken := model.UserAccessToken{Name: "test", TokenHash: model.AccessTokenFingerprint(rawToken), TokenHint: model.AccessTokenHint(rawToken)}
	require.NoError(t, personalToken.SetScopes([]string{"usage:read"}))
	require.NoError(t, model.CreateUserAccessToken(registered.Id, &personalToken, service.AccessTokenMaxPerUser))
	assert.Contains(t, request(http.MethodGet, path, rawToken, "", http.StatusForbidden), `"code":"AUTH_SESSION_REQUIRED"`)

	location := time.FixedZone("Asia/Shanghai", 8*60*60)
	now := time.Now().In(location)
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, location).Unix()
	rows := []model.QuotaData{
		{UserID: registered.Id, Username: registered.Username, Quota: 1_000_000, CreatedAt: monthStart},
		{UserID: registered.Id, Username: "previous-name", Quota: 62_500, CreatedAt: monthStart},
		{UserID: registered.Id, Username: registered.Username, Quota: 9_000_000, CreatedAt: monthStart - 1},
		{UserID: registered.Id, Username: registered.Username, Quota: 9_000_000, CreatedAt: now.AddDate(0, 1, 0).Unix()},
	}
	for i, username := range []string{"beta", "gamma", "delta", "epsilon", "zeta", "eta", "theta", "iota", "kappa", "lambda", "removed"} {
		user := model.User{Username: username, AffCode: username, Group: "VIP3"}
		if i == 0 {
			user.Status = common.UserStatusDisabled
		}
		require.NoError(t, model.DB.Create(&user).Error)
		quota := 1
		if i < 2 {
			quota = 100_000
		}
		if username == "removed" {
			quota = 5_000_000
			require.NoError(t, model.DB.Delete(&user).Error)
		}
		rows = append(rows, model.QuotaData{UserID: user.Id, Username: username, Quota: quota, CreatedAt: monthStart})
	}
	enterprise := model.User{Username: registered.Username, AccountType: model.AccountOrganization, OrganizationID: 1, AffCode: "tenant"}
	require.NoError(t, model.DB.Create(&enterprise).Error)
	rows = append(rows, model.QuotaData{UserID: enterprise.Id, Username: enterprise.Username, Quota: 10_000_000, CreatedAt: monthStart})
	require.NoError(t, model.DB.Create(&rows).Error)

	response := request(http.MethodGet, path, auth.AccessToken, "", http.StatusOK)
	assert.NotContains(t, response, `"林示例"`)
	assert.NotContains(t, response, `"user_id"`)
	assert.NotContains(t, response, `"setting"`)
	var payload struct {
		Success bool `json:"success"`
		Data    struct {
			Month    string `json:"month"`
			Timezone string `json:"timezone"`
			Currency string `json:"currency"`
			Entries  []struct {
				Initial string           `json:"username_initial"`
				Final   string           `json:"username_final"`
				Rank    int              `json:"rank"`
				Amount  string           `json:"amount"`
				VIP     *int             `json:"vip_level"`
				Pebble  dto.PebbleAvatar `json:"pebble"`
			} `json:"entries"`
		} `json:"data"`
	}
	require.NoError(t, common.UnmarshalJsonStr(response, &payload))
	require.True(t, payload.Success)
	assert.Equal(t, now.Format("2006-01"), payload.Data.Month)
	assert.Equal(t, "Asia/Shanghai", payload.Data.Timezone)
	assert.Equal(t, "USD", payload.Data.Currency)
	require.Len(t, payload.Data.Entries, 10)
	first, second, third := payload.Data.Entries[0], payload.Data.Entries[1], payload.Data.Entries[2]
	assert.Equal(t, "林", first.Initial)
	assert.Equal(t, "例", first.Final)
	assert.Equal(t, 1, first.Rank)
	assert.Equal(t, "2.13", first.Amount)
	assert.Equal(t, defaultAvatar, first.Pebble)
	assert.Equal(t, "b", second.Initial)
	assert.Equal(t, "g", third.Initial)
	assert.Equal(t, "a", second.Final)
	assert.Equal(t, "a", third.Final)
	assert.Equal(t, "0.20", second.Amount)
	assert.Equal(t, "0.20", third.Amount)
	require.NotNil(t, second.VIP)
	assert.Equal(t, 3, *second.VIP)
	assert.Equal(t, dto.PebbleAvatar{Trait: 3, Eyes: 2, Palette: 2, Blush: true}, third.Pebble)
	assert.Equal(t, "0.01", payload.Data.Entries[9].Amount)

	assert.Contains(t, request(http.MethodPut, "/api/user/self", auth.AccessToken, `{"pebble":{"trait":1,"eyes":15,"palette":0,"blush":false}}`, http.StatusOK), `"success":true`)
	settings.QuotaDisplayType, operation_setting.USDExchangeRate = operation_setting.QuotaDisplayTypeCNY, 2
	require.NoError(t, common.UnmarshalJsonStr(request(http.MethodGet, path, auth.AccessToken, "", http.StatusOK), &payload))
	assert.Equal(t, "4.25", payload.Data.Entries[0].Amount)
	assert.Equal(t, dto.PebbleAvatar{Trait: 1, Eyes: 3, Palette: 0, Blush: false}, payload.Data.Entries[0].Pebble)
	settings.QuotaDisplayType, settings.CustomCurrencySymbol, settings.CustomCurrencyExchangeRate = operation_setting.QuotaDisplayTypeCustom, " Cr ", 4
	response = request(http.MethodGet, path, auth.AccessToken, "", http.StatusOK)
	assert.Contains(t, response, `"currency_symbol":"Cr"`)
	require.NoError(t, common.UnmarshalJsonStr(response, &payload))
	assert.Equal(t, "8.50", payload.Data.Entries[0].Amount)
	assert.Contains(t, request(http.MethodPut, "/api/user/self", auth.AccessToken, `{"pebble":null}`, http.StatusOK), `"success":true`)
	settings.QuotaDisplayType = operation_setting.QuotaDisplayTypeTokens
	require.NoError(t, common.UnmarshalJsonStr(request(http.MethodGet, path, auth.AccessToken, "", http.StatusOK), &payload))
	assert.Equal(t, "1062500", payload.Data.Entries[0].Amount)
	assert.Equal(t, defaultAvatar, payload.Data.Entries[0].Pebble)
	require.NoError(t, model.DB.First(&registered, registered.Id).Error)
	stored.PebbleDefault = nil
	require.NoError(t, common.UnmarshalJsonStr(registered.Setting, &stored))
	assert.Equal(t, &defaultAvatar, stored.PebbleDefault)
	_, err = model.RevokeUserSession(registered.Id, auth.Session.SID, "test")
	require.NoError(t, err)
	assert.NotContains(t, request(http.MethodGet, path, auth.AccessToken, "", http.StatusUnauthorized), `"entries"`)
	expired, err := service.CreateLoginSession(registered.Id, "password", "127.0.0.1", "test")
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.UserSession{}).Where("sid = ?", expired.Session.SID).UpdateColumn("expires_at", now.Unix()-1).Error)
	assert.NotContains(t, request(http.MethodGet, path, expired.AccessToken, "", http.StatusUnauthorized), `"entries"`)
}

func TestAccessTokenCatalogCoversEveryPermission(t *testing.T) {
	catalog := service.AccessTokenCatalog(1, common.RoleRootUser)
	scopes := map[string]bool{}
	resources := map[string]int{}
	for _, group := range catalog {
		for _, resource := range group.Resources {
			resources[resource.Resource]++
			for _, action := range resource.Actions {
				scopes[resource.Resource+":"+action.Action] = true
			}
		}
	}
	for _, permission := range authz.AllPermissions() {
		assert.True(t, scopes[service.AccessTokenScopeOf(permission)], "root catalog lacks %s", service.AccessTokenScopeOf(permission))
	}
	for resource, count := range resources {
		assert.Equal(t, 1, count, "resource %s appears in more than one catalog entry", resource)
	}
}

func TestAccessTokenVerificationScopesAreAllListed(t *testing.T) {
	files, err := filepath.Glob("../service/*.go")
	require.NoError(t, err)
	fileSet := token.NewFileSet()
	var scopes []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fileSet, file, nil, 0)
		require.NoError(t, err)
		for _, declaration := range parsed.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.CONST {
				continue
			}
			for _, spec := range general.Specs {
				value := spec.(*ast.ValueSpec)
				for i, name := range value.Names {
					if !strings.HasPrefix(name.Name, "VerificationScope") || i >= len(value.Values) {
						continue
					}
					literal, ok := value.Values[i].(*ast.BasicLit)
					require.True(t, ok, name.Name)
					scope, err := strconv.Unquote(literal.Value)
					require.NoError(t, err)
					scopes = append(scopes, scope)
				}
			}
		}
	}
	require.NotEmpty(t, scopes)
	for _, scope := range scopes {
		_, listed := service.AccessTokenVerificationScope(scope)
		assert.True(t, listed, "verification scope %s has no access token rule", scope)
	}
}
