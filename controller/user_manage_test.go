package controller

import (
	"bytes"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/management"
	"github.com/QuantumNous/new-api/internal/meshtest"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupManageUserTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	require.NoError(t, i18n.Init())
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousRedisEnabled, previousSecret := common.RedisEnabled, common.SessionSecret
	db := testdb.Open(t)
	logDB := db
	if os.Getenv("TEST_MANAGE_USER_SEPARATE_LOG_DB") == "1" {
		logDB = testdb.Open(t)
	}
	model.DB, model.LOG_DB = db, logDB
	common.RedisEnabled = false
	common.SessionSecret = "manage-user-test-secret"

	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.RedisEnabled, common.SessionSecret = previousRedisEnabled, previousSecret
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.CasbinRule{}, &model.AuthzRole{}, &model.AuthFlow{}, &model.TwoFA{}, &model.PasskeyCredential{}, &model.UserAccessToken{}, &model.InvitationReward{}))
	require.NoError(t, logDB.AutoMigrate(&model.Log{}, &model.AuditLog{}))
	return db
}

func performManageUserRequest(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	return performVerifiedManageUserRequest(t, body, service.AuthIdentity{UserID: 9999}, "")
}

// performVerifiedManageUserRequest drives ManageUser as the root operator from
// a dashboard login session, carrying the step-up proof status or role changes need.
func performVerifiedManageUserRequest(t *testing.T, body string, identity service.AuthIdentity, proof string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/manage", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	if proof != "" {
		c.Request.Header.Set("X-Security-Proof", proof)
	}
	c.Set("id", identity.UserID)
	c.Set("role", common.RoleRootUser)
	c.Set("username", "root-operator")
	c.Set("session_id", identity.SessionID)
	c.Set("auth_version", identity.UserAuthVersion)
	c.Set("session_version", identity.SessionVersion)
	c.Set(common.RequestIdKey, "quota-test-request")
	ManageUser(c)
	return recorder
}

// manageUserProof signs the root operator in and issues a password-method proof
// bound to one ManageUser operation.
func manageUserProof(t *testing.T, db *gorm.DB, operation service.VerificationOperation) (service.AuthIdentity, string) {
	t.Helper()
	operator := createQuotaTestOperator(t, db, common.RoleRootUser)
	require.NoError(t, model.PublishUserAuthCache(operator.Id))
	bundle, err := service.CreateLoginSession(operator.Id, "password", "127.0.0.1", "manage-user-test")
	require.NoError(t, err)
	identity, err := service.ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	binding, err := service.BindVerificationOperation(operation)
	require.NoError(t, err)
	proof, _, err := service.IssueSecurityProof(identity, service.VerificationMethodPassword, binding)
	require.NoError(t, err)
	return identity, proof
}

func TestManageUserDisableAdvancesAuthVersionOnceAndRevokesSession(t *testing.T) {
	db := setupManageUserTestDB(t)
	now := time.Now().Unix()
	user := model.User{
		Username: "managed-disable-user", Password: "password", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1,
	}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&model.UserSession{
		SID: "managed-disable-session", UserID: user.Id, Version: 1, UserAuthVersion: 1,
		Status: model.UserSessionStatusActive, RefreshHash: "refresh-hash", LoginMethod: "password",
		LastActiveAt: now, ExpiresAt: now + 3600,
	}).Error)

	identity, proof := manageUserProof(t, db, service.VerificationOperation{Scope: service.VerificationScopeAdminUserManage, Context: []byte(fmt.Sprintf(`{"user_id":%d,"action":"disable"}`, user.Id))})
	recorder := performVerifiedManageUserRequest(t, fmt.Sprintf(`{"id":%d,"action":"disable"}`, user.Id), identity, proof)
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"success":true`)

	var updated model.User
	require.NoError(t, db.First(&updated, user.Id).Error)
	assert.Equal(t, common.UserStatusDisabled, updated.Status)
	assert.EqualValues(t, 2, updated.AuthVersion)
	var session model.UserSession
	require.NoError(t, db.First(&session, "sid = ?", "managed-disable-session").Error)
	assert.Equal(t, model.UserSessionStatusRevoked, session.Status)
}

func TestManageUserDemoteAdvancesAuthVersionAndRevokesSessionsOnce(t *testing.T) {
	db := setupManageUserTestDB(t)

	require.NoError(t, authz.Init(db))

	now := time.Now().Unix()
	user := model.User{
		Username: "managed-demote-user", Password: "password", Role: common.RoleAdminUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1,
	}
	require.NoError(t, db.Create(&user).Error)
	for _, sid := range []string{"managed-demote-session-one", "managed-demote-session-two"} {
		require.NoError(t, db.Create(&model.UserSession{
			SID: sid, UserID: user.Id, Version: 1, UserAuthVersion: 1,
			Status: model.UserSessionStatusActive, RefreshHash: "refresh-" + sid, LoginMethod: "password",
			LastActiveAt: now, ExpiresAt: now + 3600,
		}).Error)
	}

	sessionUpdateCount := 0
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:count_demote_session_updates", func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "user_sessions" {
			sessionUpdateCount++
		}
	}))

	identity, proof := manageUserProof(t, db, service.VerificationOperation{Scope: service.VerificationScopeAdminUserManage, Context: []byte(fmt.Sprintf(`{"user_id":%d,"action":"demote"}`, user.Id))})
	recorder := performVerifiedManageUserRequest(t, fmt.Sprintf(`{"id":%d,"action":"demote"}`, user.Id), identity, proof)
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"success":true`)

	var updated model.User
	require.NoError(t, db.First(&updated, user.Id).Error)
	assert.Equal(t, common.RoleCommonUser, updated.Role)
	assert.EqualValues(t, 2, updated.AuthVersion)
	var sessions []model.UserSession
	require.NoError(t, db.Where("user_id = ?", user.Id).Order("sid asc").Find(&sessions).Error)
	require.Len(t, sessions, 2)
	for _, session := range sessions {
		assert.Equal(t, model.UserSessionStatusRevoked, session.Status)
		assert.Equal(t, "admin_demote", session.RevokedReason)
	}
	assert.Equal(t, 1, sessionUpdateCount)
}

func TestManageUserDeleteReturnsImmediatelyAndUnknownActionFails(t *testing.T) {
	db := setupManageUserTestDB(t)
	deleted := model.User{
		Username: "managed-delete-user", Password: "password", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "delete-aff",
	}
	require.NoError(t, db.Create(&deleted).Error)

	identity, proof := manageUserProof(t, db, service.VerificationOperation{Scope: service.VerificationScopeAdminUserDelete, Context: []byte(fmt.Sprintf(`{"user_id":%d}`, deleted.Id))})
	recorder := performVerifiedManageUserRequest(t, fmt.Sprintf(`{"id":%d,"action":"delete"}`, deleted.Id), identity, proof)
	assert.Contains(t, recorder.Body.String(), `"success":true`)
	var deletedCount int64
	require.NoError(t, db.Unscoped().Model(&model.User{}).Where("id = ? AND deleted_at IS NOT NULL", deleted.Id).Count(&deletedCount).Error)
	assert.EqualValues(t, 1, deletedCount)

	unchanged := model.User{
		Username: "managed-unknown-user", Password: "password", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "unknown-aff",
	}
	require.NoError(t, db.Create(&unchanged).Error)
	recorder = performManageUserRequest(t, fmt.Sprintf(`{"id":%d,"action":"unknown"}`, unchanged.Id))
	assert.Contains(t, recorder.Body.String(), `"success":false`)
	require.NoError(t, db.First(&unchanged, unchanged.Id).Error)
	assert.EqualValues(t, 1, unchanged.AuthVersion)
	assert.Equal(t, common.UserStatusEnabled, unchanged.Status)
}

func createQuotaTestOperator(t *testing.T, db *gorm.DB, role int) model.User {
	t.Helper()
	if role == 0 {
		role = common.RoleRootUser
	}
	operator := model.User{Id: 9999, Username: "root-operator", Password: "root-operator-hash", Role: role, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "root-operator-aff"}
	require.NoError(t, db.Create(&operator).Error)
	return operator
}

func TestPersonalUserListAndSearchExcludeOrganizationAccounts(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.GrowthEvent{}))
	users := []model.User{
		{Username: "shared-personal", AffCode: "personal"},
		{Username: "shared-admin", AffCode: "admin", AccountType: model.AccountOrganization, OrganizationID: 7},
		{Username: "shared-former", AffCode: "former", AccountType: model.AccountOrganization, OrganizationID: 8},
	}
	require.NoError(t, db.Create(&users).Error)
	require.NoError(t, db.Delete(&users[2]).Error)
	for _, tc := range []struct {
		path    string
		handler gin.HandlerFunc
		total   int
	}{
		{"/api/user/?page_size=1", GetAllUsers, 1},
		{"/api/user/search?keyword=shared", SearchUsers, 1},
		{"/api/user/search?keyword=" + strconv.Itoa(users[1].Id), SearchUsers, 0},
		{"/api/user/search?status=-1", SearchUsers, 0},
	} {
		t.Run(tc.path, func(t *testing.T) {
			response := adminUserRequest(http.MethodGet, tc.path, "", "", service.AuthIdentity{UserID: 9999}, common.RoleRootUser, nil, tc.handler)
			var result struct {
				Success bool `json:"success"`
				Data    struct {
					Total int          `json:"total"`
					Items []model.User `json:"items"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			assert.Equal(t, tc.total, result.Data.Total)
			require.Len(t, result.Data.Items, tc.total)
			if tc.total > 0 {
				assert.Equal(t, users[0].Id, result.Data.Items[0].Id)
			}
		})
	}
	require.NoError(t, db.Create(&model.TwoFA{UserId: users[1].Id, IsEnabled: true}).Error)
	stats, err := model.GetTwoFAStats()
	require.NoError(t, err)
	assert.EqualValues(t, 1, stats["total_users"])
	assert.Zero(t, stats["enabled_users"])
}

func TestPersonalUserManagementRejectsOrganizationAccounts(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.GrowthEvent{}, &model.UserGrowth{}))
	user := model.User{
		Username: "org-admin", AccountType: model.AccountOrganization, OrganizationID: 7,
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: common.BaseVIPGroup,
	}
	require.NoError(t, db.Create(&user).Error)
	identity, proof := manageUserProof(t, db, service.VerificationOperation{
		Scope: service.VerificationScopeAdminUserManage, Context: []byte(fmt.Sprintf(`{"user_id":%d,"action":"disable"}`, user.Id)),
	})
	id := strconv.Itoa(user.Id)
	for _, tc := range []struct {
		method, path, body string
		handler            gin.HandlerFunc
	}{
		{http.MethodGet, "/api/user/" + id, "", GetUser},
		{http.MethodGet, "/api/user/" + id + "/referral", "", GetAdminReferralPermissions},
		{http.MethodGet, "/api/user/" + id + "/oauth/bindings", "", GetUserOAuthBindingsByAdmin},
		{http.MethodGet, "/api/subscription/admin/users/" + id + "/subscriptions", "", AdminListUserSubscriptions},
		{http.MethodDelete, "/api/user/" + id, "", DeleteUser},
		{http.MethodDelete, "/api/user/" + id + "/2fa", "", AdminDisable2FA},
		{http.MethodDelete, "/api/user/" + id + "/reset_passkey", "", AdminResetPasskey},
		{http.MethodPut, "/api/user/", fmt.Sprintf(`{"id":%d,"username":"edited","group":%q}`, user.Id, user.Group), UpdateUser},
		{http.MethodPut, "/api/user/" + id + "/growth", `{"amount":100}`, AdjustAdminUserGrowth},
		{http.MethodPost, "/api/user/manage", fmt.Sprintf(`{"id":%d,"action":"add_quota","mode":"add","value":100}`, user.Id), ManageUser},
		{http.MethodPost, "/api/user/manage", fmt.Sprintf(`{"id":%d,"action":"disable"}`, user.Id), ManageUser},
	} {
		response := adminUserRequest(tc.method, tc.path, tc.body, proof, identity, common.RoleRootUser, gin.Params{{Key: "id", Value: id}}, tc.handler)
		assert.Contains(t, response.Body.String(), `"success":false`, tc.path)
		assert.Contains(t, response.Body.String(), "User does not exist", tc.path)
		assert.NotContains(t, response.Body.String(), user.Username, tc.path)
	}
	var stored model.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.Equal(t, user.Username, stored.Username)
	assert.Equal(t, common.UserStatusEnabled, stored.Status)
	assert.Zero(t, stored.Quota)
}

func TestAdminUserGrowthAdjustment(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.GrowthEvent{}, &model.UserGrowth{}))
	users := []model.User{
		{Username: "growth-admin", Role: common.RoleAdminUser, AffCode: "growth-a"},
		{Username: "growth-user", Role: common.RoleCommonUser, AffCode: "growth-u"},
		{Username: "growth-peer", Role: common.RoleAdminUser, AffCode: "growth-p"},
	}
	require.NoError(t, db.Create(&users).Error)
	admin, user, peer := users[0], users[1], users[2]
	login := func(id int) string {
		t.Helper()
		bundle, err := service.CreateLoginSession(id, "password", "127.0.0.1", "growth-test")
		require.NoError(t, err)
		return bundle.AccessToken
	}
	adminToken, userToken := login(admin.Id), login(user.Id)
	suffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	adminPAT := model.AccessTokenPrefix + suffix
	token := model.UserAccessToken{Name: "growth-test", TokenHash: model.AccessTokenFingerprint(adminPAT), TokenHint: model.AccessTokenHint(adminPAT)}
	require.NoError(t, token.SetScopes([]string{"user:write"}))
	require.NoError(t, model.CreateUserAccessToken(admin.Id, &token, service.AccessTokenMaxPerUser))
	router := gin.New()
	router.Use(middleware.RequestId(), middleware.AdminAuth())
	router.PUT("/api/user/:id/growth", AdjustAdminUserGrowth)
	router.GET("/api/user/", GetAllUsers)
	router.GET("/api/user/search", SearchUsers)
	router.GET("/api/user/:id", GetUser)
	request := func(method, path, token, body string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		router.ServeHTTP(recorder, req)
		return recorder
	}
	updatePath := fmt.Sprintf("/api/user/%d/growth", user.Id)
	for _, tc := range []struct {
		name, path, token, body string
		status                  int
	}{
		{"anonymous", updatePath, "", `{"amount":600}`, http.StatusUnauthorized},
		{"ordinary user", updatePath, userToken, `{"amount":600}`, http.StatusForbidden},
		{"personal access token", updatePath, adminPAT, `{"amount":600}`, http.StatusForbidden},
		{"peer admin", fmt.Sprintf("/api/user/%d/growth", peer.Id), adminToken, `{"amount":600}`, http.StatusForbidden},
		{"missing amount", updatePath, adminToken, `{}`, http.StatusBadRequest},
		{"negative amount", updatePath, adminToken, `{"amount":-1}`, http.StatusBadRequest},
		{"too many fractional digits", updatePath, adminToken, `{"amount":1.234}`, http.StatusBadRequest},
		{"excessive amount", updatePath, adminToken, `{"amount":1e100}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := request(http.MethodPut, tc.path, tc.token, tc.body)
			assert.Equal(t, tc.status, response.Code, response.Body.String())
			if tc.token == adminPAT {
				assert.Contains(t, response.Body.String(), "AUTH_SESSION_REQUIRED")
			}
		})
	}
	var eventCount int64
	require.NoError(t, db.Model(&model.GrowthEvent{}).Count(&eventCount).Error)
	assert.Zero(t, eventCount)

	response := request(http.MethodPut, updatePath, adminToken, `{"amount":600.25}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"growth_amount":600.25`)
	var audit model.AuditLog
	require.NoError(t, model.LOG_DB.Where("request_id = ?", response.Header().Get(common.RequestIdKey)).First(&audit).Error)
	assert.Equal(t, "user.growth_adjust", audit.Action)
	assert.Equal(t, admin.Id, audit.UserId)
	assert.True(t, audit.Success)
	assert.Contains(t, audit.Content, "from 0 to 600.25")

	for _, path := range []string{
		"/api/user/", "/api/user/search?keyword=growth-user", fmt.Sprintf("/api/user/%d", user.Id),
	} {
		response := request(http.MethodGet, path, adminToken, "")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.Contains(t, response.Body.String(), `"growth_amount":600.25`, path)
	}
	response = request(http.MethodPut, updatePath, adminToken, `{"amount":0}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"growth_amount":0`)
}

func TestManageUserQuotaRecordsTopupAndAudit(t *testing.T) {
	for _, tc := range []struct {
		name, mode, action, content string
		value, wantQuota            int
	}{
		{"add", "add", "user.quota_add", "Increased user quota by 500", 500, 1500},
		{"subtract", "subtract", "user.quota_subtract", "Decreased user quota by 500", 500, 500},
		{"override_up", "override", "user.quota_override", "Overrode user quota from 1000 to 1500", 1500, 1500},
		{"override_down", "override", "user.quota_override", "Overrode user quota from 1000 to 500", 500, 500},
		{"override_unchanged", "override", "user.quota_override", "Overrode user quota from 1000 to 1000", 1000, 1000},
		{"override_zero", "override", "user.quota_override", "Overrode user quota from 1000 to 0", 0, 0},
		{"override_negative", "override", "user.quota_override", "Overrode user quota from 1000 to -1", -1, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupManageUserTestDB(t)
			user := model.User{Username: "quota-owner", Role: common.RoleCommonUser, Quota: 1000, AffCode: "quota-owner-aff"}
			require.NoError(t, db.Create(&user).Error)
			createQuotaTestOperator(t, db, common.RoleRootUser)

			recorder := performManageUserRequest(t, fmt.Sprintf(`{"id":%d,"action":"add_quota","mode":%q,"value":%d}`, user.Id, tc.mode, tc.value))
			assert.Equal(t, http.StatusOK, recorder.Code)
			require.Contains(t, recorder.Body.String(), `"success":true`)
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, tc.wantQuota, user.Quota)

			logs, total, err := model.GetAllLogs(model.LogFilter{Type: model.LogTypeTopup}, 0, 20)
			require.NoError(t, err)
			assert.EqualValues(t, 1, total)
			require.Len(t, logs, 1)
			assert.Equal(t, user.Id, logs[0].UserId)
			assert.Equal(t, user.Username, logs[0].Username)
			assert.Equal(t, tc.content, logs[0].Content)
			model.FormatAdminLogs(logs)
			var other model.AuditOther
			require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &other))
			assert.Equal(t, &model.AuditAdminInfo{AdminID: 9999, AdminUsername: "root-operator", AdminRole: common.RoleRootUser, AuthMethod: "session"}, other.AdminInfo)

			logs, total, err = model.GetUserLogs(user.Id, model.LogFilter{Type: model.LogTypeTopup}, 0, 20)
			require.NoError(t, err)
			assert.EqualValues(t, 1, total)
			require.Len(t, logs, 1)
			other = model.AuditOther{}
			require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &other))
			assert.Nil(t, other.AdminInfo)
			require.NotNil(t, other.Op)
			assert.Equal(t, tc.action, other.Op.Action)
			params, err := common.Marshal(other.Op.Params)
			require.NoError(t, err)
			expectedParams := model.AuditFields{"target_user_id": user.Id, "target_username": user.Username, "mode": tc.mode, "requested_quota": tc.value, "from": 1000, "to": tc.wantQuota}
			if tc.mode != "override" {
				expectedParams["quota"] = tc.value
			}
			expected, err := common.Marshal(expectedParams)
			require.NoError(t, err)
			assert.JSONEq(t, string(expected), string(params))
			assert.Equal(t, "quota-test-request", logs[0].RequestId)
			assert.Empty(t, logs[0].Ip, "recipient logs must not disclose the administrator IP")

			logs, total, err = model.GetUserLogs(9999, model.LogFilter{Type: model.LogTypeTopup}, 0, 20)
			require.NoError(t, err)
			assert.Zero(t, total)
			assert.Empty(t, logs)
			var audits []model.AuditLog
			require.NoError(t, model.LOG_DB.Find(&audits).Error)
			require.Len(t, audits, 1)
			assert.Equal(t, 9999, audits[0].UserId)
			assert.Equal(t, "root-operator", audits[0].Username)
			assert.Equal(t, tc.action, audits[0].Action)
			assert.True(t, audits[0].Success)
			params, err = common.Marshal(audits[0].Other.Op.Params)
			require.NoError(t, err)
			assert.JSONEq(t, string(expected), string(params))
			assert.Equal(t, "quota-test-request", audits[0].RequestId)
		})
	}
}

func TestManageUserQuotaFailuresDoNotRecordTopup(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		value      int
		failUpdate bool
	}{
		{"zero_add", "add", 0, false},
		{"negative_subtract", "subtract", -1, false},
		{"invalid_mode", "invalid", 500, false},
		{"add_update_error", "add", 500, true},
		{"subtract_update_error", "subtract", 500, true},
		{"override_update_error", "override", 500, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupManageUserTestDB(t)
			createQuotaTestOperator(t, db, common.RoleRootUser)
			user := model.User{Username: "quota-owner", Role: common.RoleCommonUser, Quota: 1000}
			require.NoError(t, db.Create(&user).Error)
			if tc.failUpdate {
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:fail_quota_update", func(tx *gorm.DB) {
					if tx.Statement.Table == "users" {
						tx.AddError(errors.New("quota update unavailable"))
					}
				}))
			}
			recorder := performManageUserRequest(t, fmt.Sprintf(`{"id":%d,"action":"add_quota","mode":%q,"value":%d}`, user.Id, tc.mode, tc.value))
			assert.Contains(t, recorder.Body.String(), `"success":false`)
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, 1000, user.Quota)
			var logCount, auditCount int64
			require.NoError(t, model.LOG_DB.Model(&model.Log{}).Count(&logCount).Error)
			require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Count(&auditCount).Error)
			assert.Zero(t, logCount)
			assert.EqualValues(t, 1, auditCount)
			var audit model.AuditLog
			require.NoError(t, model.LOG_DB.First(&audit).Error)
			assert.False(t, audit.Success)
			params, err := common.Marshal(audit.Other.Op.Params)
			require.NoError(t, err)
			assert.NotContains(t, string(params), `"from"`)
			assert.NotContains(t, string(params), `"to"`)
			assert.NotContains(t, string(params), `"target_username"`)
			assert.NotContains(t, string(params), "quota update unavailable")
			reason := "invalid_parameters"
			if tc.failUpdate {
				reason = "database_error"
			}
			assert.Contains(t, string(params), `"failure_reason":"`+reason+`"`)
			assert.Contains(t, string(params), fmt.Sprintf(`"requested_quota":%d`, tc.value))
		})
	}
}

func TestManageUserQuotaLogFailureKeepsSuccessfulAdjustment(t *testing.T) {
	for _, failedTable := range []string{"logs", "audit_logs"} {
		t.Run(failedTable, func(t *testing.T) {
			db := setupManageUserTestDB(t)
			createQuotaTestOperator(t, db, common.RoleRootUser)
			user := model.User{Username: "quota-owner", Role: common.RoleCommonUser, Quota: 1000}
			require.NoError(t, db.Create(&user).Error)
			require.NoError(t, model.LOG_DB.Callback().Create().Before("gorm:create").Register("test:fail_quota_log", func(tx *gorm.DB) {
				if tx.Statement.Table == failedTable {
					tx.AddError(errors.New("quota log unavailable"))
				}
			}))
			recorder := performManageUserRequest(t, fmt.Sprintf(`{"id":%d,"action":"add_quota","mode":"add","value":500}`, user.Id))
			assert.Contains(t, recorder.Body.String(), `"success":true`)
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, 1500, user.Quota)
			var logCount, auditCount int64
			require.NoError(t, model.LOG_DB.Model(&model.Log{}).Count(&logCount).Error)
			require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Count(&auditCount).Error)
			if failedTable == "logs" {
				assert.Zero(t, logCount)
				assert.EqualValues(t, 1, auditCount)
			} else {
				assert.EqualValues(t, 1, logCount)
				assert.Zero(t, auditCount)
			}
		})
	}
}

func TestManageUserQuotaTargetsAndWalletBounds(t *testing.T) {
	for _, tc := range []struct {
		name, mode, reason                                string
		before, value, targetID, targetRole, operatorRole int
		deleted, failRead                                 bool
	}{
		{name: "zero_id", mode: "add", value: 1, reason: "invalid_parameters"},
		{name: "negative_id", mode: "subtract", value: 1, targetID: -1, reason: "invalid_parameters"},
		{name: "missing", mode: "override", value: 1, targetID: 12345, reason: "target_not_found"},
		{name: "deleted", mode: "add", value: 1, targetID: 1, deleted: true, reason: "target_not_found"},
		{name: "peer_admin", mode: "add", value: 1, targetID: 1, targetRole: common.RoleAdminUser, operatorRole: common.RoleAdminUser, reason: "permission_denied"},
		{name: "higher_role", mode: "override", value: 1, targetID: 1, targetRole: common.RoleRootUser, operatorRole: common.RoleAdminUser, reason: "permission_denied"},
		{name: "read_error", mode: "add", value: 1, targetID: 1, failRead: true, reason: "database_error"},
		{name: "add_overflow", mode: "add", before: common.MaxWalletQuota, value: 1, targetID: 1, reason: "quota_limit_exceeded"},
		{name: "subtract_underflow", mode: "subtract", before: -common.MaxWalletQuota, value: 1, targetID: 1, reason: "quota_limit_exceeded"},
		{name: "oversized_add", mode: "add", value: common.MaxWalletQuota + 1, targetID: 1, reason: "quota_limit_exceeded"},
		{name: "oversized_subtract", mode: "subtract", value: common.MaxWalletQuota + 1, targetID: 1, reason: "quota_limit_exceeded"},
		{name: "oversized_override", mode: "override", value: -common.MaxWalletQuota - 1, targetID: 1, reason: "quota_limit_exceeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupManageUserTestDB(t)
			createQuotaTestOperator(t, db, tc.operatorRole)
			user := model.User{Id: 1, Username: "private-target-name", Role: tc.targetRole, Quota: tc.before}
			require.NoError(t, db.Create(&user).Error)
			if tc.deleted {
				require.NoError(t, db.Delete(&user).Error)
			}
			if tc.failRead {
				require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:quota_read_error", func(tx *gorm.DB) {
					if tx.Statement.Table == "users" && len(tx.Statement.Selects) == 0 {
						tx.AddError(errors.New("private database error"))
					}
				}))
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/user/manage", strings.NewReader(fmt.Sprintf(`{"id":%d,"action":"add_quota","mode":%q,"value":%d}`, tc.targetID, tc.mode, tc.value)))
			role := tc.operatorRole
			if role == 0 {
				role = common.RoleRootUser
			}
			c.Set("id", 9999)
			c.Set("role", role)
			ManageUser(c)
			require.Contains(t, recorder.Body.String(), `"success":false`)
			if tc.failRead {
				require.NoError(t, db.Callback().Query().Remove("test:quota_read_error"))
			}
			require.NoError(t, db.Unscoped().First(&user, user.Id).Error)
			assert.Equal(t, tc.before, user.Quota)
			var audits []model.AuditLog
			require.NoError(t, model.LOG_DB.Find(&audits).Error)
			require.Len(t, audits, 1)
			assert.False(t, audits[0].Success)
			params, err := common.Marshal(audits[0].Other.Op.Params)
			require.NoError(t, err)
			expected, err := common.Marshal(model.AuditFields{"target_user_id": tc.targetID, "mode": tc.mode, "requested_quota": tc.value, "failure_reason": tc.reason})
			require.NoError(t, err)
			assert.JSONEq(t, string(expected), string(params))
			assert.NotContains(t, audits[0].Content, user.Username)
			var count int64
			require.NoError(t, model.LOG_DB.Model(&model.Log{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestManageUserQuotaMiddlewareKeepsOneOperationPerRequest(t *testing.T) {
	db := setupManageUserTestDB(t)
	pat := "quota-middleware-test-token"
	operator := model.User{Id: 9999, Username: "root-operator", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1, AccessToken: &pat, Quota: 1000}
	require.NoError(t, db.Create(&operator).Error)
	router := gin.New()
	router.Use(middleware.RequestId(), middleware.AccessTokenAudit())
	router.POST("/api/user/manage", middleware.AdminAuth(), ManageUser)
	for _, tc := range []struct {
		body, action string
		success      bool
	}{
		{`{"id":9999,"action":"add_quota","mode":"add","value":100}`, "user.quota_add", true},
		{`{"id":9999,"action":"add_quota","mode":"subtract","value":0}`, "user.quota_subtract", false},
		{`{"id":9999,"action":"add_quota","mode":"invalid","value":1}`, "generic", false},
		{`{"id":`, "generic", false},
	} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/api/user/manage", strings.NewReader(tc.body))
		request.Header.Set("Authorization", "Bearer "+pat)
		request.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(recorder, request)
		assert.Equal(t, http.StatusOK, recorder.Code)
		assert.Contains(t, recorder.Body.String(), fmt.Sprintf(`"success":%t`, tc.success))
		requestID := recorder.Header().Get(common.RequestIdKey)
		require.NotEmpty(t, requestID)
		var audits []model.AuditLog
		require.NoError(t, model.LOG_DB.Where("request_id = ?", requestID).Find(&audits).Error)
		require.Len(t, audits, 2, "one operation audit and one PAT request audit")
		for _, audit := range audits {
			assert.Equal(t, tc.success, audit.Success)
			if audit.Category != model.AuditCategoryOperation {
				continue
			}
			assert.Equal(t, tc.action, audit.Action)
			assert.Equal(t, operator.Id, audit.UserId)
			assert.Equal(t, "/api/user/manage", audit.Route)
			if tc.success {
				params, err := common.Marshal(audit.Other.Op.Params)
				require.NoError(t, err)
				assert.Contains(t, string(params), `"target_user_id":9999`)
				assert.Contains(t, string(params), `"target_username":"root-operator"`)
			}
		}
		var count int64
		require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("request_id = ?", requestID).Count(&count).Error)
		if tc.success {
			assert.EqualValues(t, 1, count)
		} else {
			assert.Zero(t, count)
		}
	}
	require.NoError(t, db.First(&operator, operator.Id).Error)
	assert.Equal(t, 1100, operator.Quota)
}

func TestManageUserQuotaConcurrentSnapshots(t *testing.T) {
	db := setupManageUserTestDB(t)
	user := model.User{Username: "concurrent-quota", Quota: 1000}
	require.NoError(t, db.Create(&user).Error)
	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:concurrent_quota_start", func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			ready <- struct{}{}
			<-release
		}
	}))
	type result struct {
		adjustment *model.UserQuotaAdjustment
		err        error
		value      int
	}
	results := make(chan result, 2)
	for _, value := range []int{10, 20} {
		go func(value int) {
			adjustment, err := model.AdjustUserQuota(user.Id, common.RoleRootUser, "add", value)
			results <- result{adjustment, err, value}
		}(value)
	}
	for range 2 {
		select {
		case <-ready:
		case <-time.After(10 * time.Second):
			close(release)
			t.Fatal("concurrent quota writers failed to reach the synchronization point")
		}
	}
	close(release)
	var committed []model.UserQuotaAdjustment
	for range 2 {
		result := <-results
		require.NoError(t, result.err)
		require.NotNil(t, result.adjustment)
		assert.Equal(t, result.value, result.adjustment.After-result.adjustment.Before)
		committed = append(committed, *result.adjustment)
	}
	require.NoError(t, db.Callback().Query().Remove("test:concurrent_quota_start"))
	require.Len(t, committed, 2)
	sort.Slice(committed, func(i, j int) bool { return committed[i].Before < committed[j].Before })
	balance := 1000
	for _, adjustment := range committed {
		assert.Equal(t, balance, adjustment.Before)
		balance = adjustment.After
	}
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, balance, user.Quota)
}

func TestManageUserQuotaCacheUsesCommittedIntegerDifference(t *testing.T) {
	for _, tc := range []struct {
		name, mode                               string
		before, cached, value, after, wantCached int
		failUpdate, failCache, missingCache      bool
	}{
		{name: "add_preserves_reservations", mode: "add", before: 1000, cached: 900, value: 500, after: 1500, wantCached: 1400},
		{name: "subtract_preserves_reservations", mode: "subtract", before: 1000, cached: 900, value: 500, after: 500, wantCached: 400},
		{name: "override_preserves_reservations", mode: "override", before: 1000, cached: 900, value: 2000, after: 2000, wantCached: 1900},
		{name: "large_odd_difference", mode: "override", before: common.MaxWalletQuota - 1, cached: common.MaxWalletQuota - 1, value: -common.MaxWalletQuota, after: -common.MaxWalletQuota, wantCached: -common.MaxWalletQuota},
		{name: "rollback_does_not_change_cache", mode: "subtract", before: 1000, cached: 900, value: 500, after: 1000, wantCached: 900, failUpdate: true},
		{name: "cache_error_keeps_committed_change", mode: "add", before: 1000, value: 500, after: 1500, failCache: true},
		{name: "missing_cache_is_not_partially_created", mode: "add", before: 1000, value: 500, after: 1500, missingCache: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupManageUserTestDB(t)
			operator := createQuotaTestOperator(t, db, common.RoleRootUser)
			server := miniredis.RunT(t)
			oldRDB := common.RDB
			common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
			common.RedisEnabled = true
			t.Cleanup(func() { _ = common.RDB.Close(); common.RDB = oldRDB })
			user := model.User{Username: "cached-quota", Quota: tc.before, AuthVersion: 1}
			require.NoError(t, db.Create(&user).Error)
			cache, err := model.GetUserCache(user.Id)
			require.NoError(t, err)
			assert.Equal(t, tc.before, cache.Quota)
			_, err = model.GetUserCache(operator.Id)
			require.NoError(t, err)
			keys := server.Keys()
			var quotaKey string
			for _, key := range keys {
				if server.HGet(key, "Id") == strconv.Itoa(user.Id) && server.HGet(key, "Quota") != "" {
					quotaKey = key
					break
				}
			}
			require.NotEmpty(t, quotaKey)
			server.HSet(quotaKey, "Quota", strconv.Itoa(tc.cached))
			if tc.missingCache {
				server.Del(quotaKey)
			}
			if tc.failCache {
				server.SetError("ERR quota cache unavailable")
			}
			if tc.failUpdate {
				require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:cache_quota_rollback", func(tx *gorm.DB) {
					if tx.Statement.Table == "users" {
						tx.AddError(errors.New("quota rollback"))
					}
				}))
			}
			recorder := performManageUserRequest(t, fmt.Sprintf(`{"id":%d,"action":"add_quota","mode":%q,"value":%d}`, user.Id, tc.mode, tc.value))
			assert.Contains(t, recorder.Body.String(), fmt.Sprintf(`"success":%t`, !tc.failUpdate))
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, tc.after, user.Quota)
			if tc.missingCache {
				// Log username lookup may hydrate the whole user after commit.
				if server.Exists(quotaKey) {
					assert.Equal(t, strconv.Itoa(user.Id), server.HGet(quotaKey, "Id"))
					assert.NotEmpty(t, server.HGet(quotaKey, "CacheSchema"))
					assert.Equal(t, strconv.Itoa(tc.after), server.HGet(quotaKey, "Quota"))
				}
			} else if !tc.failCache {
				assert.Equal(t, strconv.Itoa(tc.wantCached), server.HGet(quotaKey, "Quota"))
			}
		})
	}
}

// Saving notification settings starts from what the user stored: fields the
// form does not manage stay, and switches an older client leaves out keep
// their stored values. Only administrators change the channel and upstream
// switches, and a threshold of 0 means the site default.
func TestUpdateUserSettingKeepsWhatTheRequestLeavesOut(t *testing.T) {
	on, off := true, false
	stored := dto.UserSetting{
		NotifyType:                       dto.NotifyTypeBark,
		BarkUrl:                          "https://api.day.app/key/{{title}}/{{content}}",
		QuotaWarningThreshold:            500000,
		QuotaWarningEnabled:              &off,
		ChannelNotifyEnabled:             &on,
		UpstreamModelUpdateNotifyEnabled: true,
		Language:                         "zhCN",
		SidebarModules:                   `{"chat":{"enabled":true}}`,
		BillingPreference:                "wallet_only",
	}
	kept := func(setting dto.UserSetting) dto.UserSetting {
		setting.Language, setting.SidebarModules, setting.BillingPreference = stored.Language, stored.SidebarModules, stored.BillingPreference
		return setting
	}
	switchesChanged := `{"notify_type":"email","quota_warning_threshold":0,"quota_warning_enabled":true,"channel_notify_enabled":false,"upstream_model_update_notify_enabled":false,"record_ip_log":false}`
	for _, tc := range []struct {
		name        string
		role        int
		body        string
		wantSuccess bool
		want        dto.UserSetting
	}{
		{
			name:        "older client without the new switches",
			role:        common.RoleAdminUser,
			body:        `{"notify_type":"webhook","quota_warning_threshold":2000,"webhook_url":"https://example.com/hook","webhook_secret":"hook-secret","accept_unset_model_ratio_model":true,"record_ip_log":true}`,
			wantSuccess: true,
			want: kept(dto.UserSetting{
				NotifyType: dto.NotifyTypeWebhook, WebhookUrl: "https://example.com/hook", WebhookSecret: "hook-secret",
				QuotaWarningThreshold: 2000, QuotaWarningEnabled: &off, ChannelNotifyEnabled: &on, UpstreamModelUpdateNotifyEnabled: true,
			}),
		},
		{
			name:        "administrator changes the switches and uses the site default threshold",
			role:        common.RoleAdminUser,
			body:        switchesChanged,
			wantSuccess: true,
			want:        kept(dto.UserSetting{NotifyType: dto.NotifyTypeEmail, QuotaWarningEnabled: &on, ChannelNotifyEnabled: &off}),
		},
		{
			name:        "user cannot change the administrator switches",
			role:        common.RoleCommonUser,
			body:        switchesChanged,
			wantSuccess: true,
			want:        kept(dto.UserSetting{NotifyType: dto.NotifyTypeEmail, QuotaWarningEnabled: &on, ChannelNotifyEnabled: &on, UpstreamModelUpdateNotifyEnabled: true}),
		},
		{
			name: "negative threshold",
			role: common.RoleCommonUser,
			body: `{"notify_type":"email","quota_warning_threshold":-1}`,
			want: stored,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupManageUserTestDB(t)
			setting, err := common.Marshal(stored)
			require.NoError(t, err)
			user := model.User{Username: "setting-owner", Role: tc.role, Status: common.UserStatusEnabled, AffCode: "setting-owner-aff", Setting: string(setting)}
			require.NoError(t, db.Create(&user).Error)

			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPut, "/api/user/setting", strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("id", user.Id)
			UpdateUserSetting(c)

			assert.Contains(t, recorder.Body.String(), fmt.Sprintf(`"success":%t`, tc.wantSuccess))
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, tc.want, user.GetSetting())
		})
	}
}

func TestGetSelfOmitsRetiredSettings(t *testing.T) {
	db := setupManageUserTestDB(t)
	user := model.User{Username: "ip-setting-owner", Role: common.RoleCommonUser,
		Setting: `{"accept_unset_model_ratio_model":true,"record_ip_log":false,"external_setting":9007199254740993}`}
	require.NoError(t, db.Create(&user).Error)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/user/self", nil)
	c.Set("id", user.Id)
	c.Set("role", user.Role)
	GetSelf(c)

	var response struct {
		Success bool
		Data    struct{ Setting string }
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	assert.NotContains(t, response.Data.Setting, "record_ip_log")
	assert.NotContains(t, response.Data.Setting, "accept_unset_model_ratio_model")
	assert.Contains(t, response.Data.Setting, `"external_setting":9007199254740993`)
}

func TestSelfPebbleSaveAndResetPreservesSettings(t *testing.T) {
	db := setupManageUserTestDB(t)
	user := model.User{
		Username: "pebble-test", AffCode: "pebble-test",
		Setting: `{"language":"zh","sidebar_modules":"saved","external_setting":123}`,
	}
	require.NoError(t, db.Create(&user).Error)

	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("id", user.Id); c.Set("role", common.RoleCommonUser) })
	router.GET("/api/user/self", GetSelf)
	router.PUT("/api/user/self", UpdateSelf)

	request := func(method, body string) map[string]any {
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/user/self", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(recorder, req)
		var response map[string]any
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
		return response
	}
	data := func() map[string]any {
		result := request(http.MethodGet, "")
		require.Equal(t, true, result["success"])
		return result["data"].(map[string]any)
	}
	assert.Nil(t, data()["pebble"])
	assert.Equal(t, float64(0), data()["vip_level"])

	saved := request(http.MethodPut, `{"pebble":{"trait":2,"eyes":0,"palette":15,"blush":true}}`)
	require.Equal(t, true, saved["success"], saved)
	avatar := data()["pebble"]
	assert.Equal(t, map[string]any{"trait": float64(2), "eyes": float64(0), "palette": float64(15), "blush": true}, avatar)

	for _, body := range []string{`{"pebble":{"trait":-1}}`, `{"pebble":{"palette":16}}`, `{"pebble":{"eyes":"2"}}`, `{"pebble":true}`} {
		assert.Equal(t, false, request(http.MethodPut, body)["success"], body)
		assert.Equal(t, avatar, data()["pebble"])
	}
	require.Equal(t, true, request(http.MethodPut, `{"language":"en"}`)["success"])
	assert.Equal(t, avatar, data()["pebble"])
	require.Equal(t, true, request(http.MethodPut, `{"pebble":null}`)["success"])
	assert.Nil(t, data()["pebble"])
	var stored map[string]any
	require.NoError(t, db.First(&user, user.Id).Error)
	require.NoError(t, common.UnmarshalJsonStr(user.Setting, &stored))
	assert.Equal(t, "en", stored["language"])
	assert.Equal(t, "saved", stored["sidebar_modules"])
	assert.Equal(t, float64(123), stored["external_setting"])
}

func TestRetailCSVRecordProtectsEveryCustomerTextField(t *testing.T) {
	row := management.ExportUser{ID: 8, Username: "=formula", DisplayName: "\t＠name\nx", Status: 2, Group: "\ufeff+1"}
	assert.Equal(t, []string{"8", "'=formula", "' ＠name x", "2", "'\ufeff+1"}, retailCSVRecord(row))
}

// Use a separate process for the immutable service identity. No platform user
// exists in the customer store, even when their numeric IDs coincide.
func TestOwnedManagement(t *testing.T) {
	if os.Getenv("TEST_OWNED_MANAGEMENT") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestOwnedManagement$")
		cmd.Env = append(os.Environ(), "TEST_OWNED_MANAGEMENT=retail")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return
	}
	domain.Set(domain.Retail)
	gin.SetMode(gin.TestMode)
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Site{}, &model.Option{}, &model.GrowthEvent{}, &model.SubscriptionPlan{}, &model.TopUp{}, &model.Invoice{}, &model.InvoiceFile{}, &model.Redemption{}, &management.ManagementReceipt{}))
	model.InitOptionMap()
	platform := model.SitePlatform
	require.NoError(t, db.Create(&model.Site{ID: 1, Kind: platform, PathKey: []byte(platform), SystemKey: &platform, Status: "active"}).Error)
	account := model.User{Id: 8, Username: "retail", Role: common.RoleCommonUser, Password: "private-hash", Status: common.UserStatusEnabled, Quota: 25, AuthVersion: 1}
	require.NoError(t, db.Create(&account).Error)
	mux := http.NewServeMux()
	management.Register(mux)
	call := func(action string, perm authz.Permission, id int, key string, role int, fields gin.H) *httptest.ResponseRecorder {
		t.Helper()
		body, err := common.Marshal(gin.H{"Permission": perm, "AdminID": 8, "Role": role, "SiteID": 1, "RequestID": common.NewRequestId(), "Reason": "review", "Target": id, "OperationID": key, "Payload": fields})
		require.NoError(t, err)
		return meshtest.Call(t, mux, domain.Platform, domain.Retail, "/management/Retail."+action, body)
	}
	admin, root := common.RoleAdminUser, common.RoleRootUser
	assert.NotContains(t, buildSelfUserData(&account), "role")
	for _, tc := range []struct {
		action string
		id     int
		body   string
	}{
		{"CreateUser", 0, `{"username":"other","password":"Long0pwd!","role":10}`},
		{"UpdateUser", 8, `{"id":8,"username":"retail","role":100}`},
		{"UpdateUser", 8, `{"id":8,"username":"retail","admin_permissions":{"audit":{"read":true}}}`},
	} {
		res := call(tc.action, authz.RetailAccounts, tc.id, common.NewRequestId(), root, gin.H{"Input": []byte(tc.body)})
		assert.Equal(t, http.StatusBadRequest, res.Code, res.Body.String())
	}
	created := call("CreateUser", authz.RetailAccounts, 0, "ordinary", admin, gin.H{"Input": []byte(`{"username":"ordinary","password":"Long0pwd!"}`)})
	require.Contains(t, created.Body.String(), `"success":true`)
	var customer model.User
	require.NoError(t, db.Where("username=?", "ordinary").First(&customer).Error)
	assert.Equal(t, common.RoleCommonUser, customer.Role)
	assert.False(t, model.IsAdmin(customer.Id))
	// An empty permission catalog must not replace subscription group choices.
	roles := call("Groups", authz.RetailRead, 0, "billing-groups", admin, gin.H{})
	require.Equal(t, http.StatusOK, roles.Code, roles.Body.String())
	groups := call("Groups", authz.RetailRead, 0, "permission-groups", admin, gin.H{"Filters": url.Values{"scope": {"permissions"}}})
	require.Equal(t, http.StatusOK, groups.Code, groups.Body.String())
	assert.Contains(t, groups.Body.String(), `"data":[]`)
	assert.NotEqual(t, groups.Body.String(), roles.Body.String())
	require.NotNil(t, customer.GetSetting().PermissionGroups)
	assert.Empty(t, *customer.GetSetting().PermissionGroups)
	require.NotNil(t, customer.GetSetting().PermissionPreferences)
	assert.False(t, customer.GetSetting().PermissionPreferences.Closed)
	input := gin.H{"Input": []byte(fmt.Sprintf(`{"id":%d,"username":"ordinary","group":%q,"permission_groups":[]}`, customer.Id, customer.Group))}
	assert.Equal(t, http.StatusBadRequest, call("UpdateUser", authz.RetailAccounts, customer.Id, "missing-proof", admin, input).Code)
	input["Verification"] = service.VerificationMethodTwoFA
	res := call("UpdateUser", authz.RetailAccounts, customer.Id, "verified-permissions", admin, input)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Contains(t, res.Body.String(), `"success":true`)
	input["Input"] = []byte(fmt.Sprintf(`{"id":%d,"username":"ordinary","group":%q,"permission_groups":["not-published"]}`, customer.Id, customer.Group))
	assert.Contains(t, call("UpdateUser", authz.RetailAccounts, customer.Id, "bad-grant", admin, input).Body.String(), `"success":false`)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
	require.NoError(t, db.Create(&model.SystemTask{TaskID: "retail-task", Type: model.SystemTaskTypeLogCleanup, Status: model.SystemTaskStatusRunning}).Error)
	assert.Equal(t, http.StatusForbidden, call("Jobs", authz.RetailBillingRead, 0, "retail-jobs", admin, gin.H{}).Code)
	assert.Contains(t, call("Jobs", authz.RetailBillingRead, 0, "retail-jobs-ok", root, gin.H{}).Body.String(), "retail-task")
	quota := gin.H{"Input": []byte(`{"id":8,"action":"add_quota","mode":"add","value":37}`)}
	assert.Equal(t, http.StatusForbidden, call("AdjustQuota", authz.RetailRead, 8, "denied", admin, quota).Code)
	assert.Equal(t, http.StatusBadRequest, call("AdjustQuota", authz.RetailBillingWrite, 9, "wrong target", admin, quota).Code)
	for range 2 {
		res := call("AdjustQuota", authz.RetailBillingWrite, 8, "once", admin, quota)
		require.Equal(t, http.StatusOK, res.Code, res.Body.String())
		require.Contains(t, res.Body.String(), `"success":true`)
	}
	quota["Input"] = []byte(`{"id":8,"action":"add_quota","mode":"add","value":10}`)
	assert.Equal(t, http.StatusConflict, call("AdjustQuota", authz.RetailBillingWrite, 8, "once", admin, quota).Code)
	quota["Input"] = []byte(`{"id":8,"action":"promote"}`)
	assert.Equal(t, http.StatusBadRequest, call("AdjustQuota", authz.RetailBillingWrite, 8, "bad-action", root, quota).Code)
	require.NoError(t, db.First(&account, 8).Error)
	assert.Equal(t, 62, account.Quota)
	assert.Equal(t, common.RoleCommonUser, account.Role)
	var audit model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action=?", "user.quota_add").First(&audit).Error)
	assert.Equal(t, -8, audit.UserId)
	assert.Equal(t, "platform#8", audit.Username)
	password := gin.H{"Input": []byte(`{"id":8,"username":"retail","group":"VIP0","password":"a-test-only-credential1!"}`)}
	assert.Equal(t, http.StatusBadRequest, call("UpdateUser", authz.RetailAccounts, 8, "no-step-up", admin, password).Code)
	password["Verification"] = service.VerificationMethodTwoFA
	updated := call("UpdateUser", authz.RetailAccounts, 8, "credential", admin, password)
	assert.Contains(t, updated.Body.String(), `"success":true`)
	require.NoError(t, db.First(&account, 8).Error)
	assert.NotEqual(t, "private-hash", account.Password)
	var receipt management.ManagementReceipt
	require.NoError(t, db.Where("operation_id=?", "credential").First(&receipt).Error)
	assert.NotContains(t, string(receipt.Reply), "credential")
	for _, name := range []string{"Plans", "TopUps", "Invoices", "InvoiceCounts", "Redemptions"} {
		res := call(name, authz.RetailBillingRead, 0, name, admin, gin.H{})
		assert.Equal(t, http.StatusOK, res.Code, name)
		assert.Contains(t, res.Body.String(), `"success":true`, name)
		assert.NotContains(t, res.Body.String(), account.Password)
	}
	invoice := model.Invoice{ID: 10, UserID: 8, AmountCents: 1000, Status: model.InvoiceIssued}
	require.NoError(t, db.Create(&invoice).Error)
	var form bytes.Buffer
	upload := multipart.NewWriter(&form)
	part, err := upload.CreateFormFile("pdf", "invoice.pdf")
	require.NoError(t, err)
	_, err = part.Write([]byte("%PDF-1.5\n%test\n%%EOF"))
	require.NoError(t, err)
	require.NoError(t, upload.Close())
	args := gin.H{"Params": gin.Params{{Key: "id", Value: "10"}}, "Input": form.Bytes(), "Boundary": upload.Boundary()}
	attached := call("AttachInvoicePDF", authz.RetailBillingWrite, 10, "pdf", admin, args)
	require.Contains(t, attached.Body.String(), `"success":true`)
	var file model.InvoiceFile
	require.NoError(t, db.First(&file).Error)
	assert.Equal(t, "%PDF-1.5\n%test\n%%EOF", string(file.PDF))
	assert.Equal(t, http.StatusForbidden, call("ReadOptions", authz.RetailAccounts, 0, "not-root", admin, gin.H{}).Code)
	assert.Equal(t, http.StatusBadRequest, call("SetOption", authz.RetailAccounts, 0, "price", root, gin.H{"Input": []byte(`{"key":"ModelPrice","value":"{}"}`)}).Code)
	assert.Equal(t, http.StatusBadRequest, call("SetOption", authz.RetailAccounts, 0, "published", root, gin.H{"Input": []byte(`{"key":"RegisterEnabled","value":true}`)}).Code)
	setting := call("SetOption", authz.RetailAccounts, 0, "setting", root, gin.H{"Input": []byte(`{"key":"MinTopUp","value":64}`)})
	require.Contains(t, setting.Body.String(), `"success":true`)
	var saved model.Option
	require.NoError(t, db.First(&saved, "key=?", "MinTopUp").Error)
	assert.Equal(t, "64", saved.Value)
	require.NoError(t, model.InitializeRetailPricing())
	priceInput, err := common.Marshal(gin.H{"key": model.RetailPricingOption, "value": `{"version":0,"prices":[{"name":"default","global":1},{"name":"sale","global":0.1}]}`})
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, call("SetOption", authz.RetailAccounts, 0, "no-sale", admin, gin.H{"Input": priceInput}).Code)
	require.Contains(t, call("SetOption", authz.RetailAccounts, 0, "retail-sale", root, gin.H{"Input": priceInput}).Body.String(), `"success":true`)
	quoted, err := model.RetailQuoteForUser(account.Id, "opus")
	require.NoError(t, err)
	assert.Equal(t, 1., quoted.Ratio)
	require.Contains(t, call("SetOption", authz.RetailAccounts, 0, "retail-sale-stale", root, gin.H{"Input": priceInput}).Body.String(), `"success":false`)
	batch := model.RetailChange{IDs: []int{account.Id, customer.Id}, Action: "price", Values: []string{"sale"}, Version: 1}
	raw, err := common.Marshal(batch)
	require.NoError(t, err)
	payload := gin.H{"Input": raw, "Verification": service.VerificationMethodTwoFA}
	assert.Equal(t, http.StatusBadRequest, call("ChangeAccess", authz.RetailAccounts, 8, "wrong-property", admin, payload).Code)
	assert.Equal(t, http.StatusForbidden, call("ChangePricing", authz.RetailRead, 8, "wrong-grant", admin, payload).Code)
	assert.Equal(t, http.StatusBadRequest, call("ChangePricing", authz.RetailBillingWrite, 8, "missing", admin, gin.H{"Input": raw}).Code)
	for range 2 {
		got := call("ChangePricing", authz.RetailBillingWrite, 8, "batch", admin, payload)
		require.Contains(t, got.Body.String(), `"success":true`, got.Code)
	}
	assert.Contains(t, call("ChangePricing", authz.RetailBillingWrite, 8, "stale", admin, payload).Body.String(), `"success":false`)
	require.NoError(t, model.LoadOptionsFromDatabase())
	quote, err := model.RetailQuoteForUser(customer.Id, "opus")
	require.NoError(t, err)
	assert.Equal(t, .1, quote.Ratio)
	require.NoError(t, db.First(&customer, customer.Id).Error)
	require.True(t, customer.GetSetting().PermissionPreferences.Closed)
	var matches []model.User
	require.NoError(t, model.FilterRetailPrice(db, model.CurrentRetailPricing(), "sale").Find(&matches).Error)
	require.Len(t, matches, 2)
	require.NoError(t, model.FilterRetailPrice(db, model.CurrentRetailPricing(), "default").Find(&matches).Error)
	assert.Empty(t, matches)
	// A stale rule editor and a legacy full-policy request must never replace
	// a verified assignment, including order entries that are not currently active.
	setRules := func(value string) string {
		t.Helper()
		input, err := common.Marshal(gin.H{"key": model.RetailPricingOption, "value": value})
		require.NoError(t, err)
		return call("SetOption", authz.RetailAccounts, 0, common.NewRequestId(), root, gin.H{"Input": input}).Body.String()
	}
	require.Contains(t, setRules(`{"version":2,"discounts":[{"name":"partner","global":0.8},{"name":"bonus","global":0.5},{"name":"VIP2","global":0.9}]}`), `"success":true`)
	changeDiscount := func(ids []int, action string, values ...string) string {
		t.Helper()
		change := model.RetailChange{IDs: ids, Action: action, Values: values, Version: model.CurrentRetailPricing().Version}
		raw, err := common.Marshal(change)
		require.NoError(t, err)
		return call("ChangePricing", authz.RetailBillingWrite, ids[0], common.NewRequestId(), admin, gin.H{"Input": raw, "Verification": service.VerificationMethodTwoFA}).Body.String()
	}
	require.Contains(t, changeDiscount(batch.IDs, "discount_add", "partner"), `"success":true`)
	require.Contains(t, changeDiscount(batch.IDs, "discount_remove", "partner"), `"success":true`)
	require.Contains(t, changeDiscount([]int{8}, "discount_add", "partner", "bonus"), `"success":true`)
	require.Contains(t, changeDiscount([]int{8}, "order", "bonus", "VIP2", "partner"), `"success":true`)
	assert.Contains(t, changeDiscount([]int{8}, "discount_add", "VIP2"), `"success":false`)
	assert.False(t, (model.RetailChange{IDs: batch.IDs, Action: "order", Values: []string{"bonus"}}).Valid())
	for _, invalid := range []string{
		`{"version":3,"discounts":[]}`,
		`{"version":7,"prices":[{"name":"default","global":1}],"discounts":[],"customers":{}}`,
		`{"version":7,"prices":[{"name":"default","global":1}]}`,
		`{"version":7,"discounts":[{"name":"partner","global":1},{"name":"bonus","global":1}]}`,
	} {
		assert.Contains(t, setRules(invalid), `"success":false`, invalid)
	}
	require.Contains(t, setRules(`{"version":7,"prices":[{"name":"default","global":1},{"name":"sale","global":0.2}]}`), `"success":true`)
	require.Contains(t, setRules(`{"version":8,"discounts":[{"name":"partner","global":0.7},{"name":"bonus","global":0.5},{"name":"VIP2","global":0.9}]}`), `"success":true`)
	require.NoError(t, model.LoadOptionsFromDatabase())
	options := call("ReadOptions", authz.RetailAccounts, 0, "rule-options", root, gin.H{})
	assert.NotContains(t, options.Body.String(), `\"customers\"`)
	assert.Contains(t, options.Body.String(), `\"used_prices\":[\"sale\"]`)
	assert.Contains(t, options.Body.String(), `\"used_discounts\":[\"partner\",\"bonus\",\"VIP2\"]`)
	detail := call("AccessDetail", authz.RetailRead, 8, "discount-detail", admin, gin.H{"Params": gin.Params{{Key: "id", Value: "8"}}})
	assert.Contains(t, detail.Body.String(), `"active_discounts":["bonus","partner"]`)
	assert.Contains(t, detail.Body.String(), `"bonus":"manual"`)
	assert.Contains(t, detail.Body.String(), `"order":["bonus","VIP2","partner"]`)
	quote, err = model.RetailQuoteForUser(8, "opus")
	require.NoError(t, err)
	require.Len(t, quote.Steps, 3)
	assert.Equal(t, "sale", quote.Steps[0].Name)
	assert.Equal(t, "bonus", quote.Steps[1].Name)
	assert.Equal(t, "partner", quote.Steps[2].Name)
	assert.Equal(t, .07, quote.Ratio)
	otherQuote, err := model.RetailQuoteForUser(customer.Id, "opus")
	require.NoError(t, err)
	require.Len(t, otherQuote.Steps, 1)
	assert.Equal(t, .2, otherQuote.Ratio)
	require.NoError(t, db.First(&customer, customer.Id).Error)
	assert.True(t, customer.GetSetting().PermissionPreferences.Closed)
	require.NoError(t, db.AutoMigrate(&model.Token{}))
	keyRow := model.Token{UserId: 8, Name: "example-key", Key: "test-key-never-shown", UnlimitedQuota: true}
	require.NoError(t, db.Create(&keyRow).Error)
	keyList := call("AccessKeys", authz.RetailAccounts, 8, "key-list", admin, gin.H{"Params": gin.Params{{Key: "id", Value: "8"}}})
	assert.Contains(t, keyList.Body.String(), "example-key")
	assert.NotContains(t, keyList.Body.String(), keyRow.Key)
	keyChange := model.RetailChange{Action: "key_disable", TokenID: keyRow.Id, IDs: []int{customer.Id}, Values: []string{}}
	require.Error(t, keyChange.Save())
	keyChange.IDs = []int{8}
	require.NoError(t, keyChange.Save())
	require.NoError(t, db.First(&keyRow, keyRow.Id).Error)
	assert.Equal(t, common.TokenStatusDisabled, keyRow.Status)
	topUpInput, err := common.Marshal(gin.H{"key": model.TopUpDiscountOption, "value": `{"stack":false,"options":[100],"ratios":{"VIP1":0.99},"discounts":{"100":0.9}}`})
	require.NoError(t, err)
	require.Contains(t, call("SetOption", authz.RetailAccounts, 0, "retail-promo", root, gin.H{"Input": topUpInput}).Body.String(), `"success":true`)
	require.NoError(t, model.LoadOptionsFromDatabase())
	assert.False(t, operation_setting.GetPaymentSetting().StackDiscounts)
	assert.Equal(t, .9, operation_setting.GetPaymentSetting().AmountDiscount[100])
	assert.Equal(t, .99, common.GetTopupGroupRatio("VIP1"))
	assert.Error(t, model.UpdateOption(model.TopUpDiscountOption, `{"stack":true,"options":[100],"ratios":{"VIP1":0.99},"discounts":{"100":1.5}}`))
	assert.False(t, operation_setting.GetPaymentSetting().StackDiscounts)
	assert.Equal(t, http.StatusBadRequest, call("TopUps", authz.RetailBillingRead, 0, "filters", admin, gin.H{"Filters": url.Values{"arbitrary": {"x"}}}).Code)
	assert.Equal(t, http.StatusNotFound, call("Login", authz.RetailAccounts, 0, "customer-session", root, gin.H{}).Code)
}

func TestPlatformSystemTaskSource(t *testing.T) {
	if os.Getenv("TEST_PLATFORM_TASK_SOURCE") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestPlatformSystemTaskSource$")
		cmd.Env = append(os.Environ(), "TEST_PLATFORM_TASK_SOURCE=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return
	}
	domain.Set(domain.Platform)
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
	require.NoError(t, db.Create(&model.SystemTask{TaskID: "platform-task", Type: model.SystemTaskTypeChannelTest, ActiveKey: new(model.SystemTaskTypeChannelTest), Status: model.SystemTaskStatusRunning}).Error)
	engine := gin.New()
	engine.GET("/api/system-task/list", OwnerOperation, ListSystemTasks)
	for _, test := range []struct {
		filter string
		status int
	}{
		{"", http.StatusOK}, {"&source=platform", http.StatusOK},
		{"&source=unknown", http.StatusBadRequest}, {"&source=platform&source=retail", http.StatusBadRequest},
		{"&source=retail", http.StatusForbidden}, {"&source=enterprise", http.StatusForbidden},
	} {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/system-task/list?scope=active"+test.filter, nil))
		require.Equal(t, test.status, recorder.Code, test.filter)
		assert.Equal(t, test.status == http.StatusOK, strings.Contains(recorder.Body.String(), "platform-task"))
	}
}

func TestPlatformAdministratorDirectory(t *testing.T) {
	if os.Getenv("TEST_PLATFORM_DIRECTORY") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestPlatformAdministratorDirectory$")
		cmd.Env = append(os.Environ(), "TEST_PLATFORM_DIRECTORY=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return
	}
	domain.Set(domain.Platform)
	db := setupManageUserTestDB(t)
	for _, user := range []model.User{
		{Username: "ops_a", Role: common.RoleAdminUser, Status: common.UserStatusEnabled},
		{Username: "ops_b", Role: common.RoleAdminUser, Status: common.UserStatusDisabled},
		{Username: "opsxb", Role: common.RoleAdminUser, Status: common.UserStatusDisabled},
		{Username: "ops_root", Role: common.RoleRootUser, Status: common.UserStatusDisabled},
	} {
		user.AffCode = user.Username
		require.NoError(t, db.Create(&user).Error)
	}
	list := func(role int, query string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/admin/administrators?"+query, nil)
		c.Set("role", role)
		Administrators(c)
		return rec
	}
	assert.Equal(t, http.StatusForbidden, list(common.RoleAdminUser, "").Code)
	assert.Equal(t, http.StatusBadRequest, list(common.RoleRootUser, "status=3").Code)
	res := list(common.RoleRootUser, "keyword=OPS_&status=2&page_size=1")
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	assert.Contains(t, res.Body.String(), `"username":"ops_b"`)
	assert.Contains(t, res.Body.String(), `"total":1`)
	assert.NotContains(t, res.Body.String(), "password")
}
