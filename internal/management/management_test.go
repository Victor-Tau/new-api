package management

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/meshtest"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func send(t *testing.T, mux *http.ServeMux, action string, target int, operation string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := common.Marshal(payload)
	require.NoError(t, err)
	body, err := common.Marshal(command{Permission: policies[action].grant, AdminID: 42, SiteID: 1, RequestID: common.NewRequestId(), Reason: "review", Target: target, OperationID: operation, Payload: encoded})
	require.NoError(t, err)
	return meshtest.Call(t, mux, domain.Platform, domain.Current(), "/management/"+action, body)
}

// Each service has a single immutable owner and process-local connections.
func TestManagement(t *testing.T) {
	name := os.Getenv("TEST_MANAGEMENT_SERVICE")
	if name == "" {
		for _, service := range []string{domain.Retail, domain.Enterprise, domain.Platform} {
			t.Run(service, func(t *testing.T) {
				cmd := exec.Command(os.Args[0], "-test.run=^TestManagement$")
				cmd.Env = append(os.Environ(), "TEST_MANAGEMENT_SERVICE="+service)
				out, err := cmd.CombinedOutput()
				require.NoError(t, err, "%s", out)
			})
		}
		return
	}
	domain.Set(name)
	common.RedisEnabled = false
	db := testdb.Open(t)
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.Site{}, &model.User{}, &model.UserSession{}, &model.UserAccessToken{}, &model.Token{}, &model.TwoFA{}, &model.GrowthEvent{}, &ManagementReceipt{}))
	platform, retail := model.SitePlatform, model.SiteRetail
	sites := []model.Site{
		{ID: 1, Kind: platform, SystemKey: &platform, Status: "active", PathKey: []byte(platform)},
		{ID: 2, Kind: retail, SystemKey: &retail, Status: "active", PathKey: []byte(retail)},
	}
	require.NoError(t, db.Create(&sites).Error)
	mux := http.NewServeMux()
	Register(mux)
	switch name {
	case domain.Platform:
		root := model.User{Username: "operator", Role: common.RoleRootUser, Password: "fixture"}
		require.NoError(t, model.CreatePlatformRoot(&root))
		testAdministratorRecovery(t, &sites[0])
		require.Error(t, model.CreatePlatformRoot(&model.User{Username: "extra", Role: common.RoleRootUser, Password: "fixture"}))
		_, err := model.ResolveSiteUser(db, &sites[0], root.Id)
		require.NoError(t, err)
		_, err = model.ResolveSiteUser(db, &sites[1], root.Id)
		assert.ErrorIs(t, err, model.ErrSiteMismatch)
		token := model.Token{UserId: root.Id}
		assert.ErrorIs(t, token.BindToSite(model.WithSite(t.Context(), &sites[0])), model.ErrSiteMismatch)
		assert.ErrorIs(t, token.Insert(), model.ErrSiteMismatch)
	case domain.Retail:
		testRetail(t, mux, &sites[1])
	case domain.Enterprise:
		testEnterprise(t, mux)
	}
}

func testRetail(t *testing.T, mux *http.ServeMux, site *model.Site) {
	db := model.DB
	pat := "private-token"
	users := []model.User{
		{Id: 7, Username: "customer", DisplayName: "Customer", Password: "private-password", Email: "private@invalid.test", AccessToken: &pat, AuthVersion: 9, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 42, Username: "operator", Password: "private-hash", AccountType: model.AccountOrganization, OrganizationID: 12, Status: common.UserStatusEnabled},
	}
	require.NoError(t, db.Omit("AffCode").Create(&users).Error)
	require.NoError(t, db.Create(&model.TwoFA{UserId: 42, IsEnabled: true}).Error)
	require.NoError(t, db.Create(&model.UserAccessToken{UserId: 7, TokenHash: "private-hash"}).Error)
	require.NoError(t, db.Create(&model.UserSession{UserID: 7, UserAuthVersion: 9, Status: model.UserSessionStatusActive, SID: "session"}).Error)
	require.NoError(t, db.Create(&model.Token{UserId: 7, SiteID: 2, Status: common.TokenStatusEnabled, Key: "private-key"}).Error)
	_, err := model.ResolveSiteUser(db, site, 42)
	assert.ErrorIs(t, err, model.ErrSiteMismatch)

	res := send(t, mux, ListUsers, 0, "page", UserQuery{Page: 1, Size: 15})
	require.Equal(t, http.StatusOK, res.Code)
	assert.Contains(t, res.Body.String(), `"total":1`)
	assert.Contains(t, res.Body.String(), `"version":9`)
	assert.Contains(t, res.Body.String(), `"active_discounts":[]`)
	assert.Contains(t, res.Body.String(), `"discount_sources":{}`)
	assert.Contains(t, res.Body.String(), `"price_group":"default"`)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	model.InitOptionMap()
	require.NoError(t, model.InitializeRetailPricing())
	require.NoError(t, model.UpdateOption(model.RetailPricingOption, `{"version":0,"discounts":[{"name":"extra","global":0.8},{"name":"sale","global":0.5}]}`))
	require.NoError(t, (model.RetailChange{IDs: []int{7}, Action: "discount_add", Values: []string{"extra", "sale"}, Version: 1}).Save())
	require.NoError(t, (model.RetailChange{IDs: []int{7}, Action: "order", Values: []string{"sale"}, Version: 2}).Save())
	list := send(t, mux, ListUsers, 0, "with-discounts", UserQuery{Page: 1, Size: 15})
	require.Equal(t, http.StatusOK, list.Code)
	assert.Contains(t, list.Body.String(), `"active_discounts":["sale","extra"]`)
	assert.Contains(t, list.Body.String(), `"extra":"manual"`)
	assert.Contains(t, list.Body.String(), `"sale":"manual"`)
	assert.NotContains(t, list.Body.String(), "private")
	assert.NotContains(t, res.Body.String(), `"role"`)
	detail := send(t, mux, GetAccount, 7, "customer", nil)
	require.Equal(t, http.StatusOK, detail.Code)
	assert.NotContains(t, detail.Body.String(), `"role"`)
	assert.NotContains(t, res.Body.String(), "operator")
	assert.NotContains(t, res.Body.String(), "private")
	export := send(t, mux, ExportUsers, 0, "export", UserQuery{})
	require.Equal(t, http.StatusOK, export.Code)
	assert.Contains(t, export.Body.String(), "customer")
	assert.NotContains(t, export.Body.String(), "operator")
	assert.NotContains(t, export.Body.String(), "private")
	assert.JSONEq(t, "[]", send(t, mux, ExportUsers, 0, "next", UserQuery{Before: 7}).Body.String())
	assert.Equal(t, http.StatusNotFound, send(t, mux, GetUser, 42, "lookup", nil).Code)
	assert.Contains(t, send(t, mux, TwoFAStats, 0, "stats", nil).Body.String(), `"enabled_users":0`)
	assert.Contains(t, send(t, mux, ListUsers, 0, "search", UserQuery{Page: 1, Size: 10, Keyword: "operator"}).Body.String(), `"total":0`)
	assert.Equal(t, http.StatusBadRequest, send(t, mux, ListUsers, 0, "unbounded", UserQuery{Page: 1, Size: -1}).Code)
	assert.Equal(t, http.StatusNotFound, send(t, mux, ListOrganizations, 0, "cross", nil).Code)

	path := "/management/" + SetUserState
	bare := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(nil))
	bare.Header.Set("X-Admin-ID", "42")
	reject := httptest.NewRecorder()
	mux.ServeHTTP(reject, bare)
	assert.Equal(t, http.StatusForbidden, reject.Code)
	body, err := common.Marshal(command{Permission: authz.RetailRead, AdminID: 42, SiteID: 1, Target: 7, RequestID: "other", OperationID: "scope", Reason: "scope", Payload: common.RawMessage("{}")})
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, meshtest.Call(t, mux, domain.Platform, domain.Retail, path, body).Code)
	assert.Equal(t, http.StatusConflict, send(t, mux, SetUserState, 7, "outdated", StateChange{"disable", 8}).Code)
	var replies [2]*httptest.ResponseRecorder
	var group sync.WaitGroup
	for i := range replies {
		group.Go(func() { replies[i] = send(t, mux, SetUserState, 7, "change", StateChange{"disable", 9}) })
	}
	group.Wait()
	require.Equal(t, http.StatusOK, replies[0].Code)
	require.Equal(t, http.StatusOK, replies[1].Code)
	assert.JSONEq(t, replies[0].Body.String(), replies[1].Body.String())
	assert.Contains(t, replies[0].Body.String(), `"version":10`)
	assert.Equal(t, http.StatusConflict, send(t, mux, SetUserState, 7, "change", StateChange{"enable", 10}).Code)
	var owner model.User
	require.NoError(t, db.First(&owner, 7).Error)
	assert.Equal(t, common.UserStatusDisabled, owner.Status)
	assert.Nil(t, owner.AccessToken)
	var count int64
	require.NoError(t, db.Model(&model.UserAccessToken{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, db.Model(&model.UserSession{}).Where("status = ?", model.UserSessionStatusActive).Count(&count).Error)
	assert.Zero(t, count)
	require.Equal(t, http.StatusOK, send(t, mux, SetUserState, 7, "restore", StateChange{"enable", 10}).Code)
	var token model.Token
	require.NoError(t, db.First(&token).Error)
	assert.Equal(t, common.TokenStatusDisabled, token.Status)
	require.NoError(t, db.Model(&ManagementReceipt{}).Where("action = ?", SetUserState).Count(&count).Error)
	assert.EqualValues(t, 2, count)
}

func testEnterprise(t *testing.T, mux *http.ServeMux) {
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Organization{}, &model.OrganizationMember{}, &model.OrganizationMemberGroup{}, &model.OrganizationWallet{}, &model.OrganizationAudit{}, &model.OrganizationLedger{}))
	orgID := 5
	require.NoError(t, db.Create(&model.Organization{ID: orgID, Name: "Acme", Status: "suspended"}).Error)
	require.NoError(t, db.Create(&model.Site{ID: 3, Kind: model.SiteOrganization, OrganizationID: &orgID, Status: "suspended", PathKey: []byte("acme")}).Error)
	require.NoError(t, db.Omit("AffCode").Create(&[]model.User{
		{Id: 23, Username: "member", AccountType: model.AccountOrganization, OrganizationID: 5},
		{Id: 24, Username: "unrelated", AccountType: model.AccountOrganization, OrganizationID: 6},
	}).Error)
	require.NoError(t, db.Create(&[]model.OrganizationMember{{UserID: 23, OrganizationID: 5}, {UserID: 24, OrganizationID: 6}}).Error)
	result := send(t, mux, ListMembers, orgID, "members", common.PageInfo{Page: 1, PageSize: 10})
	require.Equal(t, http.StatusOK, result.Code)
	assert.Contains(t, result.Body.String(), "member")
	assert.NotContains(t, result.Body.String(), "unrelated")
	require.NoError(t, db.Create(&model.OrganizationWallet{OrganizationID: orgID}).Error)
	for range 2 {
		require.Equal(t, http.StatusOK, send(t, mux, model.OrgCredit, orgID, "credit", Adjustment{Amount: 150}).Code)
	}
	var wallet model.OrganizationWallet
	require.NoError(t, db.First(&wallet).Error)
	assert.EqualValues(t, 150, wallet.Balance)
	assert.Equal(t, http.StatusConflict, send(t, mux, model.OrgCredit, orgID, "credit", Adjustment{Amount: 200}).Code)
}

func testAdministratorRecovery(t *testing.T, site *model.Site) {
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.AuthFlow{}))
	operator, err := model.InviteAdministrator(db, "reader", "reader@example.org")
	require.NoError(t, err)
	assert.Zero(t, operator.Quota)
	assert.Empty(t, operator.Password)
	assert.True(t, operator.InvitationDisabled)
	first, err := model.CreateAdministratorRecovery(operator)
	require.NoError(t, err)
	second, err := model.CreateAdministratorRecovery(operator)
	require.NoError(t, err)
	password := "Ab123456"
	foreign := *site
	foreign.ID++
	require.Error(t, model.RedeemAdministratorRecovery(&foreign, first, password))
	require.ErrorIs(t, model.RedeemAdministratorRecovery(site, first, "password123"), common.ErrAccountPasswordComplexity)
	require.NoError(t, model.RedeemAdministratorRecovery(site, first, password))
	require.Error(t, model.RedeemAdministratorRecovery(site, first, password))
	require.Error(t, model.RedeemAdministratorRecovery(site, second, "replacement fixture password!1"))
	require.NoError(t, db.First(operator, operator.Id).Error)
	assert.True(t, common.ValidatePasswordAndHash(password, operator.Password))
	assert.EqualValues(t, 2, operator.AuthVersion)
	expired, err := model.CreateAdministratorRecovery(operator)
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.AuthFlow{}).Where("user_id = ?", operator.Id).Update("expires_at", db.NowFunc()).Error)
	require.Error(t, model.RedeemAdministratorRecovery(site, expired, password))
	suspended, err := model.CreateAdministratorRecovery(operator)
	require.NoError(t, err)
	require.ErrorIs(t, model.UpdateAdministrator(db, operator.Id, 1, common.UserStatusDisabled), model.ErrOrganizationConflict)
	require.NoError(t, model.UpdateAdministrator(db, operator.Id, operator.AuthVersion, common.UserStatusDisabled))
	require.Error(t, model.RedeemAdministratorRecovery(site, suspended, "new fixture password!1"))
}
