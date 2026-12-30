package model

import (
	"errors"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func init() {
	prepareReleaseOrganizationUsers = PrepareOrganizationUsers
	activateReleaseOrganizationUsers = ActivateOrganizationUsers
}

// Use three actual databases, each with a disposable internal/testdb schema.
func TestOrganizationUserDatabase(t *testing.T) {
	if os.Getenv("TEST_ORGANIZATION_DATABASES") != "1" {
		t.Skip("requires the three PostgreSQL databases created by the tenant matrix")
	}
	require.True(t, testdb.MatrixEnabled(), "use isolated databases in CI or with TEST_LOCAL_MATRIX=1")
	base, err := url.Parse(os.Getenv("TEST_POSTGRES_DSN"))
	require.NoError(t, err)
	require.Equal(t, "/newapi_test", base.Path)
	schema := func(path string) string {
		t.Helper()
		u := *base
		u.Path = path
		t.Setenv("TEST_POSTGRES_DSN", u.String())
		return testdb.DSN(t)
	}
	primary, logs, directory := schema(base.Path), schema("/organization_logs_test"), schema("/organization_users_test")
	t.Setenv("SQL_DSN", primary)
	t.Setenv("LOG_SQL_DSN", logs)
	t.Setenv("ORG_SQL_DSN", "")
	t.Setenv("RETAIL_SITE_PATH", "retail")
	t.Setenv("REDIS_CONN_STRING", "")
	previous, previousLog := DB, LOG_DB
	oldOptions, oldRedis := common.OptionMap, common.RedisEnabled
	common.OptionMap, common.RedisEnabled = map[string]string{}, false
	t.Cleanup(func() {
		DB, LOG_DB = previous, previousLog
		common.OptionMap, common.RedisEnabled = oldOptions, oldRedis
	})
	start := func() {
		t.Helper()
		require.NoError(t, InitDB())
		require.NoError(t, InitLogDB())
		var version string
		require.NoError(t, DB.Raw("SELECT version()").Row().Scan(&version))
		t.Log(version)
	}
	start()
	defer func() { require.NoError(t, CloseDB()) }()
	require.NoError(t, PrepareOrganizationUsers())
	require.NoError(t, ActivateOrganizationUsers(nil))
	site, err := SiteByPath(DB, SitePlatform)
	require.NoError(t, err)
	root := User{Id: 1009, Username: "owner", Email: "owner@example.com", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Quota: 123}
	require.NoError(t, DB.Create(&root).Error)
	actor := Actor{UserID: root.Id, SiteID: site.ID, RequestID: "open", Reason: "create"}
	admin := testAdmin(MemberInput{Username: root.Username, Email: root.Email})
	_, err = ProvisionOrganization(actor, "Acme", "acme", admin, nil)
	require.ErrorIs(t, err, ErrOrganizationDatabase)
	for _, same := range []string{primary, logs} {
		t.Setenv("ORG_SQL_DSN", same)
		require.ErrorContains(t, PrepareOrganizationUsers(), "different database")
	}
	t.Setenv("ORG_SQL_DSN", directory)
	require.NoError(t, PrepareOrganizationUsers())
	require.NoError(t, ActivateOrganizationUsers(nil))
	require.Error(t, DB.Omit("AffCode").Create(&User{
		AccountType: AccountOrganization, OrganizationID: 1, Username: "wrong-store",
	}).Error)
	assert.False(t, DB.Migrator().HasTable(&organizationUser{}))
	assert.False(t, LOG_DB.Migrator().HasTable(&organizationUser{}))
	assert.False(t, organizationDB.Migrator().HasTable(&User{}))
	assert.False(t, organizationDB.Migrator().HasTable(&OrganizationWallet{}))
	assert.True(t, organizationDB.Migrator().HasIndex(&organizationUser{}, "idx_org_login"))
	assert.True(t, organizationDB.Migrator().HasIndex(&organizationUser{}, "idx_org_email"))

	// A late audit failure must not leave a usable organization or reserve
	// a username, even though the immutable profile was already written.
	bad := actor
	bad.Reason = ""
	_, err = ProvisionOrganization(bad, "Acme", "acme", admin, nil)
	require.ErrorIs(t, err, ErrOrganizationInput)
	a, err := ProvisionOrganization(actor, "Acme", "acme", admin, nil)
	require.NoError(t, err)
	b, err := ProvisionOrganization(actor, "Beta", "beta", admin, nil)
	require.NoError(t, err)
	assert.Greater(t, a.Member.UserID, root.Id)
	assert.NotEqual(t, a.Member.UserID, b.Member.UserID)
	_, err = ChangeOrganization(actor, a.Organization.ID, "replace_admin", admin)
	require.ErrorIs(t, err, ErrIdentityTaken)
	login := func(site *Site, name, password string) (string, error) {
		account := User{Username: name, Password: password}
		return account.ValidateSitePassword(site)
	}
	change, err := login(&a.Site, root.Email, testInitialPassword)
	require.NoError(t, err)
	require.NotEmpty(t, change)
	require.Error(t, ActivateMember(&b.Site, change, "wrong organization1!"))
	require.NoError(t, ActivateMember(&a.Site, change, "alpha new credential1!"))
	require.ErrorIs(t, ActivateMember(&a.Site, change, "not reusable1!"), ErrAuthFlowConsumed)
	_, err = login(&a.Site, root.Username, testInitialPassword)
	assert.ErrorIs(t, err, ErrInvalidCredentials)
	for _, other := range []*Site{nil, site, &b.Site} {
		_, err = login(other, root.Username, "alpha new credential1!")
		assert.ErrorIs(t, err, ErrInvalidCredentials)
	}
	self, err := GetSelfUserById(a.Member.UserID)
	require.NoError(t, err)
	assert.Equal(t, root.Username, self.Username)
	assert.Empty(t, self.Password)
	assert.True(t, self.HasPassword)
	state, err := GetUserVerificationState(self.Id)
	require.NoError(t, err)
	assert.True(t, state.HasPassword)
	assert.Equal(t, self.AuthVersion, state.AuthVersion)
	binding, err := ResolveSiteUser(DB, &a.Site, self.Id)
	require.NoError(t, err)
	assert.Equal(t, a.Member.ID, binding.MemberID)
	_, err = ResolveSiteUser(DB, &b.Site, self.Id)
	require.ErrorIs(t, err, ErrSiteMismatch)

	adminActor := Actor{UserID: self.Id, SiteID: a.Site.ID, Reason: "manage", RequestID: "staff"}
	activation, err := ManageMembers(adminActor, &a.Site, "create_member", 0, MemberChange{MemberInput: MemberInput{Username: "employee"}})
	require.NoError(t, err)
	require.NoError(t, ActivateMember(&a.Site, activation, "employee new credential1!"))
	rows, err := ListPlatformMembers(t.Context(), actor, a.Organization.ID, 0, 20)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, self.Id, rows[0].UserID)
	assert.True(t, rows[0].Admin)
	assert.Equal(t, "employee", rows[1].Username)
	staff := rows[1]
	_, err = ManageMembers(adminActor, &a.Site, "disable_member", staff.ID, MemberChange{})
	require.NoError(t, err)
	_, err = login(&a.Site, "employee", "employee new credential1!")
	assert.ErrorIs(t, err, ErrInvalidCredentials)
	_, err = ManageMembers(adminActor, &a.Site, "restore_member", staff.ID, MemberChange{})
	require.NoError(t, err)
	_, err = login(&a.Site, "employee", "employee new credential1!")
	require.NoError(t, err)

	change, err = login(&b.Site, root.Username, testInitialPassword)
	require.NoError(t, err)
	require.NoError(t, ActivateMember(&b.Site, change, "beta new credential1!"))
	// Both tenants can use the same operation number without sharing money.
	for i, tenant := range []*ProvisionResult{a, b} {
		amount := int64((i + 1) * 100)
		receipt, err := ApplyOrganizationOperation(OrganizationOperation{
			OrganizationID: tenant.Organization.ID, Actor: actor, Kind: OrgCredit, Amount: amount, OperationID: "opening",
		})
		require.NoError(t, err)
		assert.Equal(t, amount, receipt.Balance)
	}
	verifySharedOrganizationChannel(t, actor, a, b)
	_, err = OrganizationReportAccess(DB, adminActor, b.Organization.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	consumer, err := GetPersonalUserByID(root.Id)
	require.NoError(t, err)
	assert.Equal(t, 123, consumer.Quota)
	_, err = GetPersonalUserByID(self.Id)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	var count int64
	require.NoError(t, DB.Unscoped().Model(&User{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)

	// A failed transaction publishing a replacement password cannot change
	// which password is accepted. Restart must preserve that decision.
	rollback := errors.New("rollback")
	require.ErrorIs(t, DB.Transaction(func(tx *gorm.DB) error {
		_, _, u, err := lockActivationTarget(tx, binding)
		if err != nil {
			return err
		}
		if err := updateMemberAccount(tx, u, common.UserStatusEnabled, new(string)); err != nil {
			return err
		}
		return rollback
	}), rollback)
	require.NoError(t, CloseDB())
	start()
	t.Setenv("ORG_SQL_DSN", "")
	require.ErrorIs(t, PrepareOrganizationUsers(), ErrOrganizationDatabase)
	t.Setenv("ORG_SQL_DSN", directory)
	require.NoError(t, PrepareOrganizationUsers())
	require.NoError(t, ActivateOrganizationUsers(nil))
	_, err = login(&a.Site, root.Username, "alpha new credential1!")
	require.NoError(t, err)
	require.NoError(t, organizationDB.Model(&organizationUser{}).Count(&count).Error)
	assert.EqualValues(t, 3, count)
	var principal organizationPrincipal
	require.NoError(t, DB.First(&principal, self.Id).Error)
	require.NoError(t, organizationDB.Where("revision = ?", principal.Revision).Delete(&organizationUser{}).Error)
	_, err = ListPlatformMembers(t.Context(), actor, a.Organization.ID, 0, 20)
	require.Error(t, err)
	_, err = login(&a.Site, root.Username, "alpha new credential1!")
	require.Error(t, err)
	require.NoError(t, CloseDB())
	start()
	// GORM sanitizes the message while retaining the cause for errors.Is.
	require.ErrorIs(t, PrepareOrganizationUsers(), errOrganizationRevisionMismatch)
}

func verifySharedOrganizationChannel(t *testing.T, actor Actor, a, b *ProvisionResult) {
	t.Helper()
	channel := Channel{Type: 1, Models: "X", Status: common.ChannelStatusEnabled, Key: "shared-fixture"}
	require.NoError(t, DB.Create(&channel).Error)
	require.NoError(t, DB.Save(&Option{Key: "ModelPrice", Value: `{"X":1}`}).Error)
	require.NoError(t, DB.Save(&Option{Key: "QuotaPerUnit", Value: "100"}).Error)
	group, err := SaveModelGroup(actor, ModelGroupSpec{
		ModelGroup: ModelGroup{Code: "shared", Name: "Shared", Enabled: true, BaseRatio: 1},
		Models:     []string{"X"}, ChannelIDs: []int{channel.Id},
	})
	require.NoError(t, err)
	for i, tenant := range []*ProvisionResult{a, b} {
		orgID := tenant.Organization.ID
		ratio := []float64{0.5, 0.8}[i]
		draft := ContractDraft{EffectiveAt: 1, ExpiresAt: time.Now().Unix() + 3600,
			Groups: []ContractGroup{{ModelGroupID: group.ID, Enabled: true, Ratio: &ratio}}}
		preview, err := PreviewContract(actor, orgID, draft)
		require.NoError(t, err)
		draft.PreviewHash = preview.PreviewHash
		_, err = PublishContract(actor, orgID, draft)
		require.NoError(t, err)
		_, err = SetOrganizationAdminGrants(actor, orgID, tenant.Member.ID, "monthly", 1000, []int{group.ID})
		require.NoError(t, err)
	}
	// Neither locked contract follows a subsequent public base price change.
	require.NoError(t, DB.Save(&Option{Key: "ModelPrice", Value: `{"X":2}`}).Error)
	for i, tenant := range []*ProvisionResult{a, b} {
		list, err := OrganizationCandidates(DB, &tenant.Site, tenant.Member.UserID, 0, "X", "auto")
		require.NoError(t, err)
		require.Len(t, list, 1)
		c := list[0]
		assert.Equal(t, channel.Id, c.Route.ChannelID)
		assert.Equal(t, tenant.Organization.ID, c.Contract.OrganizationID)
		assert.Equal(t, []float64{0.5, 0.8}[i], c.Price.Ratio)
		assert.Equal(t, float64(1), c.Price.ModelPrice)
		charge := &OrganizationCharge{
			OrganizationID: tenant.Organization.ID, SiteID: tenant.Site.ID, MemberID: tenant.Member.ID, UserID: tenant.Member.UserID,
			ModelGroupID: group.ID, ContractID: c.Contract.ID, ContractVersion: c.Contract.Version,
			ChannelID: channel.Id, Model: "X", ChargeID: "shared-request", Price: c.Price,
		}
		amount := []int64{50, 80}[i]
		op := OrganizationOperation{OrganizationID: tenant.Organization.ID, OperationID: "reserve", Kind: OrgReserve,
			ChargeID: charge.ChargeID, Amount: amount, Attempt: charge}
		applyCharge(t, op)
		receipt := applyCharge(t, chargeStep(op, OrgSettle, amount))
		assert.Equal(t, []int64{50, 120}[i], receipt.Balance)
		assert.Zero(t, receipt.Reserved)
	}
}
