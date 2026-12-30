package model

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestOrganizationPath(t *testing.T) {
	for _, raw := range []string{"", " ", " A", "b ", "-", "ab-", "-ab", "a/b", "a\\b", ".", "..", "a?", "a#", "a%20", "a_", "a+", "\xff", "😀", strings.Repeat("𠀀", 33)} {
		_, err := OrganizationPath(raw, nil)
		assert.ErrorIs(t, err, ErrInvalidSitePath, raw)
	}
	for _, raw := range []string{"Platform", "RETAIL", "api", "v1", "v1beta", "pg", "mj", "dashboard", "oauth", "assets", "custom", "自定义"} {
		_, err := OrganizationPath(raw, []string{"/CUSTOM/x", "/自定义"})
		assert.ErrorIs(t, err, ErrSitePathConflict, raw)
	}
	for raw, want := range map[string]string{"A": "a", "企业1-A": "企业1-a", strings.Repeat("𠀀", 32): strings.Repeat("𠀀", 32), "\u212A": "k"} {
		got, err := OrganizationPath(raw, nil)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
}

func TestSiteMigrationAndOwnership(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&User{}))
	require.NoError(t, db.Exec("ALTER TABLE users DROP COLUMN account_type").Error)
	require.NoError(t, db.Exec("INSERT INTO users (username,password,quota) VALUES ('old','',42)").Error)
	require.NoError(t, db.AutoMigrate(&User{}))
	var user User
	require.NoError(t, db.First(&user).Error)
	assert.Equal(t, AccountPersonal, user.AccountType)
	assert.Equal(t, "old", user.Username)
	assert.Equal(t, 42, user.Quota)
	for range 2 {
		require.NoError(t, migrateSites(db, ""))
	}
	var sites []Site
	require.NoError(t, db.Find(&sites).Error)
	require.Len(t, sites, 2)
	for _, kind := range []string{"platform", "retail"} {
		site, err := SiteByPath(db, kind)
		require.NoError(t, err)
		assert.Nil(t, site.OrganizationID)
		assert.Equal(t, kind, site.Kind)
	}
	require.ErrorIs(t, migrateSites(db, "other"), ErrSitePathConflict)

	create := func(raw string) error {
		return db.Transaction(func(tx *gorm.DB) error {
			_, err := createOrganizationSite(tx, "测试", raw, nil)
			return err
		})
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, raw := range []string{"企业-A", "企业-a"} {
		go func() { <-start; results <- create(raw) }()
	}
	close(start)
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	require.NoError(t, a)
	require.ErrorIs(t, b, ErrSitePathConflict)
	site, err := SiteByPath(db, "企业-a")
	require.NoError(t, err)
	require.NotNil(t, site.OrganizationID)
	var org Organization
	require.NoError(t, db.First(&org, *site.OrganizationID).Error)
	assert.Equal(t, "Asia/Shanghai", org.BillingTimezone)
	require.NoError(t, db.Model(site).Update("status", "suspended").Error)
	require.ErrorIs(t, create("企业-a"), ErrSitePathConflict)
	fail := errors.New("provisioning failed")
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := createOrganizationSite(tx, "回滚", "other", nil)
		if err != nil {
			return err
		}
		return fail
	}), fail)
	var count int64
	require.NoError(t, db.Model(&Organization{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, db.Model(&Site{}).Count(&count).Error)
	assert.EqualValues(t, 3, count)
	member := OrganizationMember{OrganizationID: org.ID, UserID: 2}
	require.NoError(t, db.Create(&member).Error)
	assert.Zero(t, member.LimitQuota)
	assert.Equal(t, MemberPending, member.Status)
	require.Error(t, db.Create(&OrganizationMember{OrganizationID: org.ID + 1, UserID: member.UserID}).Error)
	grant := OrganizationMemberGroup{OrganizationID: org.ID, MemberID: member.ID, ModelGroupID: 3}
	require.NoError(t, db.Create(&grant).Error)
	require.Error(t, db.Create(&grant).Error)
}

func TestSiteBindingUpgrade(t *testing.T) {
	db := useModelDatabase(t, &User{}, &Token{}, &Task{}, &UserSession{}, &AuthFlow{})
	require.NoError(t, migrateSites(db, ""))
	retail, err := SiteByPath(db, SiteRetail)
	require.NoError(t, err)
	user := User{Username: "legacy", Password: "unused", Quota: 450}
	require.NoError(t, db.Create(&user).Error)
	key := Token{Key: "legacy", UserId: user.Id, RemainQuota: 225, Group: "auto"}
	require.NoError(t, db.Create(&key).Error)
	task := Task{UserId: user.Id, TaskID: "old-task"}
	require.NoError(t, db.Create(&task).Error)
	session := UserSession{SID: "old", UserID: user.Id, UserAuthVersion: 1, Status: UserSessionStatusActive, RefreshHash: "unused"}
	require.NoError(t, db.Create(&session).Error)
	for range 2 {
		require.NoError(t, migrateSiteBindings(db))
	}
	require.NoError(t, db.First(&session).Error)
	assert.Equal(t, UserSessionStatusRevoked, session.Status)
	require.NoError(t, db.First(&task).Error)
	assert.Equal(t, retail.ID, task.SiteID)
	token, err := ValidateSiteToken(WithSite(t.Context(), retail), key.Key)
	require.NoError(t, err)
	assert.Equal(t, retail.ID, token.SiteID)
	assert.Equal(t, 225, token.RemainQuota)
	assert.Equal(t, "auto", token.Group)
	platform, err := SiteByPath(db, SitePlatform)
	require.NoError(t, err)
	_, err = ValidateSiteToken(WithSite(t.Context(), platform), key.Key)
	assert.ErrorIs(t, err, ErrSiteMismatch)

	// Do not guess ownership for an orphan or silently move a user across tenants.
	orphan := User{Username: "orphan", AccountType: AccountOrganization, AffCode: "orphan"}
	require.NoError(t, db.Create(&orphan).Error)
	require.ErrorIs(t, migrateSiteBindings(db), ErrSiteMismatch)
	org, err := createOrganizationSite(db, "First", "first", nil)
	require.NoError(t, err)
	require.NoError(t, db.Create(&OrganizationMember{OrganizationID: *org.OrganizationID, UserID: orphan.Id}).Error)
	require.NoError(t, migrateSiteBindings(db))
	require.NoError(t, db.Exec("UPDATE users SET organization_id = ? WHERE id = ?", *org.OrganizationID+1, orphan.Id).Error)
	require.ErrorIs(t, migrateSiteBindings(db), ErrSiteMismatch)
	require.NoError(t, db.First(&orphan, orphan.Id).Error)
	assert.Equal(t, *org.OrganizationID+1, orphan.OrganizationID)
}

func TestOrganizationUsernameIndexMigration(t *testing.T) {
	db := testdb.Open(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("PostgreSQL imported indexes")
	}
	require.NoError(t, migrateUserIdentities(db))
	require.NoError(t, db.Exec("DROP INDEX idx_users_org_username").Error)
	require.NoError(t, db.Exec("CREATE UNIQUE INDEX imported_username ON users(username)").Error)
	require.NoError(t, db.Exec("CREATE INDEX idx_users_org_username ON users(email)").Error)
	require.Error(t, migrateUserIdentities(db))
	require.True(t, db.Migrator().HasIndex(&User{}, "imported_username"))
	require.NoError(t, db.Exec("DROP INDEX idx_users_org_username").Error)
	for range 2 {
		require.NoError(t, migrateUserIdentities(db))
	}
	assert.False(t, db.Migrator().HasIndex(&User{}, "imported_username"))
	create := func(orgID int) error {
		return db.Omit("AffCode").Create(&User{AccountType: AccountOrganization, OrganizationID: orgID, Username: "alice"}).Error
	}
	require.NoError(t, create(1))
	require.NoError(t, create(2))
	require.Error(t, create(2))
}

func setupOrganizationProvisioning(t *testing.T) (*gorm.DB, Actor) {
	t.Helper()
	db := useModelDatabase(t, &User{}, &AuthFlow{}, &UserSession{}, &Token{}, &OrganizationWallet{})
	require.NoError(t, migrateSites(db, ""))
	platform, err := SiteByPath(db, SitePlatform)
	require.NoError(t, err)
	root := User{Username: "root", AccountType: AccountPersonal, Role: common.RoleRootUser, Status: common.UserStatusEnabled,
		Email: "root@example.com", Quota: 1000}
	require.NoError(t, db.Create(&root).Error)
	old := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = old })
	return db, Actor{UserID: root.Id, SiteID: platform.ID, Reason: "onboarding", RequestID: "request-1"}
}

const testInitialPassword = "First login only 2026"

func testAdmin(input MemberInput) AdministratorInput {
	return AdministratorInput{MemberInput: input, InitialPassword: testInitialPassword}
}

func testAdminToken(t *testing.T, result *ProvisionResult) string {
	t.Helper()
	var user User
	require.NoError(t, DB.First(&user, result.Member.UserID).Error)
	login := User{Username: user.Username, Password: testInitialPassword}
	token, err := login.ValidateSitePassword(&result.Site)
	require.NoError(t, err)
	require.NotEmpty(t, token)
	return token
}

func TestOrganizationScopedLoginAndInitialPassword(t *testing.T) {
	db, actor := setupOrganizationProvisioning(t)
	input := testAdmin(MemberInput{Username: "root", Email: "ROOT@example.com"})
	first, err := ProvisionOrganization(actor, "First", "first", input, nil)
	require.NoError(t, err)
	input.InitialPassword = "separate password for second1!"
	second, err := ProvisionOrganization(actor, "Second", "second", input, nil)
	require.NoError(t, err)
	require.NotEqual(t, first.Member.UserID, second.Member.UserID)
	personal, err := GetUniqueUserByEmail(input.Email)
	require.NoError(t, err)
	assert.Equal(t, actor.UserID, personal.Id)
	require.NoError(t, ResetUserPasswordByEmail(input.Email, "personal only password1!"))
	for _, result := range []*ProvisionResult{first, second} {
		var user User
		require.NoError(t, db.First(&user, result.Member.UserID).Error)
		assert.False(t, common.ValidatePasswordAndHash("personal only password1!", user.Password))
	}
	for _, duplicate := range []MemberInput{{Username: "root"}, {Username: "new-user", Email: input.Email}, {Username: input.Email}} {
		_, err = ChangeOrganization(actor, first.Organization.ID, "replace_admin", testAdmin(duplicate))
		require.ErrorIs(t, err, ErrIdentityTaken)
	}
	login := func(site *Site, name, password string) (string, error) {
		u := User{Username: name, Password: password}
		return u.ValidateSitePassword(site)
	}
	for _, site := range []*Site{nil, &second.Site} {
		_, err = login(site, "root", testInitialPassword)
		assert.ErrorIs(t, err, ErrInvalidCredentials)
	}
	token, err := login(&first.Site, input.Email, testInitialPassword)
	require.NoError(t, err)
	require.NotEmpty(t, token)
	require.Error(t, ActivateMember(&second.Site, token, "my new password1!"))
	require.ErrorIs(t, ActivateMember(&first.Site, token, testInitialPassword), common.ErrAccountPasswordSame)
	require.NoError(t, ActivateMember(&first.Site, token, "my new password1!"))
	require.ErrorIs(t, ActivateMember(&first.Site, token, "not accepted1!"), ErrAuthFlowConsumed)
	_, err = login(&first.Site, "root", testInitialPassword)
	require.ErrorIs(t, err, ErrInvalidCredentials)
	for _, name := range []string{"root", input.Email} {
		token, err = login(&first.Site, name, "my new password1!")
		require.NoError(t, err)
		assert.Empty(t, token)
	}
	owner := Actor{SiteID: first.Site.ID, UserID: first.Member.UserID}
	rows, err := ListMembers(owner, &first.Site, 0, 0, 20)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.True(t, rows[0].Admin)
	assert.Equal(t, first.Member.ID, rows[0].ID)
	_, err = ProvisionOrganization(owner, "Third", "third", input, nil)
	require.ErrorIs(t, err, ErrSiteMismatch)
	oldToken, err := login(&second.Site, "root", input.InitialPassword)
	require.NoError(t, err)
	require.NotEmpty(t, oldToken)
	require.NoError(t, db.Model(&User{}).Where("id = ?", second.Member.UserID).UpdateColumn("created_at", time.Now().Add(-25*time.Hour).Unix()).Error)
	_, err = login(&second.Site, "root", input.InitialPassword)
	require.ErrorIs(t, err, ErrInvalidCredentials)
	require.Error(t, ActivateMember(&second.Site, oldToken, "new admin secret1!"))
	_, err = ChangeOrganization(actor, second.Organization.ID, "replace_admin", testAdmin(MemberInput{Username: "new-owner"}))
	require.NoError(t, err)
	var previous User
	require.NoError(t, db.First(&previous, second.Member.UserID).Error)
	assert.Empty(t, previous.Password)
	assert.Equal(t, common.UserStatusDisabled, previous.Status)
}

func TestProvisionOrganizationConcurrentPathAndRollback(t *testing.T) {
	db, actor := setupOrganizationProvisioning(t)
	for _, path := range []string{"retail", "PLATFORM", "api", "vendor"} {
		_, err := ProvisionOrganization(actor, "Reserved", path, testAdmin(MemberInput{Username: "reserved"}), []string{"/vendor/create"})
		require.ErrorIs(t, err, ErrSitePathConflict)
	}
	for _, password := range []string{"", "short", strings.Repeat(" ", 20), strings.Repeat("a", 129)} {
		input := AdministratorInput{MemberInput: MemberInput{Username: "owner"}, InitialPassword: password}
		_, err := ProvisionOrganization(actor, "Invalid", "other", input, nil)
		require.ErrorIs(t, err, ErrInitialPassword)
	}
	bad := actor
	bad.RequestID = ""
	_, err := ProvisionOrganization(bad, "Rollback", "other", testAdmin(MemberInput{Username: "unused"}), nil)
	require.ErrorIs(t, err, ErrOrganizationInput)

	type outcome struct {
		result *ProvisionResult
		err    error
	}
	start := make(chan struct{})
	results := make(chan outcome, 2)
	for i, path := range []string{"甲-A", "甲-a"} {
		go func() {
			<-start
			input := MemberInput{Username: []string{"account-a", "account-b"}[i], Email: "admin@example.com", LimitQuota: 500}
			result, err := ProvisionOrganization(actor, "Acme", path, testAdmin(input), nil)
			results <- outcome{result, err}
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a.err != nil {
		a, b = b, a
	}
	require.NoError(t, a.err)
	require.ErrorIs(t, b.err, ErrSitePathConflict)
	require.Nil(t, b.result)
	result := a.result
	require.NotNil(t, result)
	require.NotNil(t, result.Organization.AdminMemberID)
	assert.Equal(t, result.Member.ID, *result.Organization.AdminMemberID)
	assert.Equal(t, result.Organization.ID, result.Member.OrganizationID)
	assert.Equal(t, "甲-a", string(result.Site.PathKey))
	assert.Equal(t, MemberPending, result.Member.Status)
	assert.EqualValues(t, 500, result.Member.LimitQuota)
	assert.Equal(t, result.Organization.ID, *result.Site.OrganizationID)
	var user User
	require.NoError(t, db.First(&user, result.Member.UserID).Error)
	assert.Equal(t, AccountOrganization, user.AccountType)
	assert.Equal(t, common.UserStatusDisabled, user.Status)
	assert.Equal(t, common.RoleCommonUser, user.Role)
	assert.Zero(t, user.Quota)
	assert.True(t, user.InvitationDisabled)
	assert.Equal(t, result.Organization.ID, user.OrganizationID)
	assert.True(t, common.ValidatePasswordAndHash(testInitialPassword, user.Password))
	assert.Empty(t, user.AffCode)
	var wallet OrganizationWallet
	require.NoError(t, db.First(&wallet, result.Organization.ID).Error)
	assert.Zero(t, wallet.Balance)
	assert.Zero(t, wallet.Reserved)
	for table, want := range map[any]int64{&User{}: 2, &Site{}: 3, &Organization{}: 1, &OrganizationMember{}: 1,
		&OrganizationWallet{}: 1, &OrganizationAudit{}: 1, &AuthFlow{}: 0, &OrganizationMemberGroup{}: 0} {
		var count int64
		require.NoError(t, db.Model(table).Count(&count).Error)
		assert.Equal(t, want, count, "%T", table)
	}
	var audit OrganizationAudit
	require.NoError(t, db.First(&audit).Error)
	raw, err := common.Marshal([]any{audit, result})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), testInitialPassword)
	assert.NotContains(t, string(raw), user.Password)
	assert.NotContains(t, string(raw), user.Email)
}

func TestChangeOrganizationAdminAndSuspension(t *testing.T) {
	db, actor := setupOrganizationProvisioning(t)
	one, err := ProvisionOrganization(actor, "First", "first", testAdmin(MemberInput{Username: "first-user"}), nil)
	require.NoError(t, err)
	two, err := ProvisionOrganization(actor, "Second", "second", testAdmin(MemberInput{Username: "other-user"}), nil)
	require.NoError(t, err)
	id := one.Organization.ID
	wrong := actor
	wrong.SiteID = two.Site.ID
	_, err = ChangeOrganization(wrong, id, "suspend", AdministratorInput{})
	require.ErrorIs(t, err, ErrSiteMismatch)
	_, err = ChangeOrganization(actor, id, "replace_admin", testAdmin(MemberInput{Username: "first-user"}))
	require.ErrorIs(t, err, ErrIdentityTaken)
	require.NoError(t, ActivateMember(&one.Site, testAdminToken(t, one), "valid password1!"))
	_, err = ResolveSiteUser(db, &one.Site, one.Member.UserID)
	require.NoError(t, err)
	_, err = ResolveSiteUser(db, &two.Site, one.Member.UserID)
	require.ErrorIs(t, err, ErrSiteMismatch)
	binding := one.Site.Binding()
	binding.MemberID = one.Member.ID
	session := UserSession{SiteBinding: binding, SID: "departed", UserID: one.Member.UserID, UserAuthVersion: 2,
		Status: UserSessionStatusActive, RefreshHash: "unused"}
	require.NoError(t, db.Create(&session).Error)
	key := Token{SiteID: one.Site.ID, OrganizationID: id, MemberID: one.Member.ID, UserId: one.Member.UserID, Key: "departed"}
	require.NoError(t, db.Create(&key).Error)
	actor.Reason = "handover"
	replacement, err := ChangeOrganization(actor, id, "replace_admin", testAdmin(MemberInput{Username: "next-user"}))
	require.NoError(t, err)
	require.NotNil(t, replacement.Organization.AdminMemberID)
	assert.Equal(t, replacement.Member.ID, *replacement.Organization.AdminMemberID)
	assert.NotEqual(t, one.Member.ID, replacement.Member.ID)
	assert.Equal(t, MemberPending, replacement.Member.Status)
	assert.Zero(t, replacement.Member.LimitQuota)
	_, err = ResolveSiteUser(db, &one.Site, one.Member.UserID)
	require.ErrorIs(t, err, ErrSiteMismatch)
	require.NoError(t, db.First(&session).Error)
	require.NoError(t, db.First(&key).Error)
	assert.Equal(t, UserSessionStatusRevoked, session.Status)
	assert.Equal(t, common.TokenStatusDisabled, key.Status)
	token := testAdminToken(t, replacement)
	paused, err := ChangeOrganization(actor, id, "suspend", AdministratorInput{})
	require.NoError(t, err)
	assert.Equal(t, "suspended", paused.Organization.Status)
	assert.Equal(t, "suspended", paused.Site.Status)
	require.Error(t, ActivateMember(&paused.Site, token, "valid password1!"))
	resumed, err := ChangeOrganization(actor, id, "resume", AdministratorInput{})
	require.NoError(t, err)
	assert.Equal(t, "active", resumed.Organization.Status)
	assert.Equal(t, "active", resumed.Site.Status)
	assert.Greater(t, resumed.Organization.PolicyVersion, paused.Organization.PolicyVersion)
	assert.Equal(t, one.Site.ID, resumed.Site.ID)
	require.NoError(t, ActivateMember(&resumed.Site, token, "valid password1!"))
	var untouched Organization
	require.NoError(t, db.First(&untouched, two.Organization.ID).Error)
	assert.Equal(t, two.Organization, untouched)
}

func TestRetailEmailDiscountRetainsVIPLevel(t *testing.T) {
	db := useModelDatabase(t, &User{})
	previous, ratios := emailGroupSettings.Load(), ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		emailGroupSettings.Store(previous)
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(ratios))
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"VIP1":1,"VIP2-edu":0.75}`))
	emailGroupSettings.Store(&EmailGroupSettings{Enabled: true, ApplyOnBind: true, Rules: []EmailGroupRule{{Suffix: "example.edu", Group: "VIP2-edu"}}})
	user := User{Username: "student", Group: "VIP1", Quota: 120}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := changeEmailGroup(tx, user.Id, "a@school.example.edu", true)
		return err
	}))
	require.NoError(t, db.First(&user).Error)
	assert.Equal(t, "VIP1-edu", user.Group)
	assert.Equal(t, "edu", user.GetSetting().EmailGroup)
	assert.Equal(t, 120, user.Quota)
}

// TestSiteSchemaMatrix exercises the same tenant migration and binding code on
// all three dialects. The upgrade fixture reconstructs the pre-site columns.
// The separate release test uses the unmodified v0.5.5 PostgreSQL initializer.
func TestSiteSchemaMatrix(t *testing.T) {
	for _, mode := range []string{"fresh", "upgrade"} {
		t.Run(mode, func(t *testing.T) {
			db, logs := testdb.Open(t), testdb.Open(t)
			previous := common.RetailSiteKey()
			t.Cleanup(func() { common.SetRetailSitePath(previous) })
			query := "SELECT version()"
			if db.Dialector.Name() == "sqlite" {
				query = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(query).Row().Scan(&version))
			t.Logf("primary and independent log store: %s %s", db.Dialector.Name(), version)
			require.Equal(t, db.Dialector.Name(), logs.Dialector.Name())
			require.False(t, db.Migrator().HasTable(&Site{}))
			require.False(t, logs.Migrator().HasTable(&Log{}))

			base := func() {
				t.Helper()
				require.NoError(t, db.AutoMigrate(&User{}, &Token{}, &Task{}, &UserSession{}, &AuthFlow{}, &TopUp{}, &UserSubscription{}, &Log{}))
				require.NoError(t, logs.AutoMigrate(&Log{}, &AuditLog{}))
			}
			if mode == "upgrade" {
				base()
				seedPreSiteTables(t, db, logs)
			}
			start := func() {
				t.Helper()
				base()
				require.NoError(t, migrateSites(db, ""))
				require.NoError(t, migrateSiteBindings(db))
				verifySiteDDL(t, db, logs)
			}
			start()
			var count int64
			for _, table := range []any{&Organization{}, &OrganizationMember{}, &OrganizationWallet{}, &OrganizationLedger{}, &OrganizationCharge{}} {
				require.NoError(t, db.Model(table).Count(&count).Error)
				assert.Zero(t, count, "%T", table)
			}
			retail, err := SiteByPath(db, SiteRetail)
			require.NoError(t, err)
			platform, err := SiteByPath(db, SitePlatform)
			require.NoError(t, err)
			assert.NotEqual(t, retail.ID, platform.ID)
			if mode == "upgrade" {
				verifyPreSiteRows(t, db, logs, retail.ID)
			}

			// A second startup must leave new credentials, funds and the longest
			// valid path (32 four-byte characters) intact.
			path := strings.Repeat("𠀀", 32)
			tenant, err := createOrganizationSite(db, "Registered", path, nil)
			require.NoError(t, err)
			orgID := *tenant.OrganizationID
			user := User{Username: "assigned", AccountType: AccountOrganization, AffCode: "assigned", Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&user).Error)
			member := OrganizationMember{OrganizationID: orgID, UserID: user.Id, Status: MemberActive, LimitQuota: 355}
			require.NoError(t, db.Create(&member).Error)
			binding := tenant.Binding()
			binding.MemberID = member.ID
			session := UserSession{SiteBinding: binding, SID: "current", UserID: user.Id, UserAuthVersion: 1, Status: UserSessionStatusActive, RefreshHash: strings.Repeat("e", 64)}
			require.NoError(t, db.Create(&session).Error)
			flow := AuthFlow{SiteBinding: binding, UserId: user.Id, TokenHash: strings.Repeat("f", 64), Purpose: "current", ExpiresAt: time.Now().Add(time.Hour)}
			require.NoError(t, db.Create(&flow).Error)
			key := Token{SiteID: tenant.ID, OrganizationID: orgID, MemberID: member.ID, UserId: user.Id,
				Key: "tenant-key", Group: "auto", RemainQuota: 220, UsedQuota: 4, ReservedQuota: 15}
			require.NoError(t, db.Create(&key).Error)
			task := Task{SiteBinding: binding, UserId: user.Id, TaskID: "current", OrganizationChargeID: "held"}
			require.NoError(t, db.Create(&task).Error)
			require.NoError(t, db.Create(&OrganizationWallet{OrganizationID: orgID, Balance: 400, Reserved: 15}).Error)
			start()
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, orgID, user.OrganizationID)
			stored, err := SiteByPath(db, path)
			require.NoError(t, err)
			assert.Equal(t, tenant, stored)
			for _, previous := range []*Site{platform, retail} {
				current, err := SiteByPath(db, string(previous.PathKey))
				require.NoError(t, err)
				assert.Equal(t, previous, current)
			}
			require.NoError(t, db.Model(&Site{}).Count(&count).Error)
			assert.EqualValues(t, 3, count)
			var persisted Token
			require.NoError(t, db.First(&persisted, key.Id).Error)
			assert.Equal(t, binding, persisted.Binding())
			assert.Equal(t, 220, persisted.RemainQuota)
			assert.Equal(t, 4, persisted.UsedQuota)
			assert.EqualValues(t, 15, persisted.ReservedQuota)
			var pending Task
			require.NoError(t, db.First(&pending, task.ID).Error)
			assert.Equal(t, binding, pending.SiteBinding)
			assert.Equal(t, "held", pending.OrganizationChargeID)
			var active UserSession
			require.NoError(t, db.Where("sid = ?", session.SID).Take(&active).Error)
			assert.Equal(t, binding, active.SiteBinding)
			assert.Equal(t, UserSessionStatusActive, active.Status)
			var open AuthFlow
			require.NoError(t, db.First(&open, flow.Id).Error)
			assert.Nil(t, open.ConsumedAt)
			assert.Equal(t, binding, open.SiteBinding)
			var wallet OrganizationWallet
			require.NoError(t, db.First(&wallet, orgID).Error)
			assert.EqualValues(t, 400, wallet.Balance)
			assert.EqualValues(t, 15, wallet.Reserved)
			if mode == "upgrade" {
				verifyPreSiteRows(t, db, logs, retail.ID)
			}
			verifySiteConstraints(t, db, logs, *tenant, member)
		})
	}
}

func seedPreSiteTables(t *testing.T, db, logs *gorm.DB) {
	t.Helper()
	user := User{Username: "legacy-matrix", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AffCode: "old",
		Email: "legacy@example.edu", Group: "VIP2-edu", Quota: 123456, UsedQuota: 678, RequestCount: 90}
	require.NoError(t, db.Create(&user).Error)
	for _, group := range []string{"", "auto", "VIP2-edu"} {
		key := Token{Key: "old-" + group, UserId: user.Id, Group: group, CrossGroupRetry: group == "auto", RemainQuota: 1024, UsedQuota: 41}
		if group == "auto" {
			require.NoError(t, key.SetAutoGroups([]string{"VIP2-edu", "VIP0"}))
		}
		require.NoError(t, db.Create(&key).Error)
	}
	require.NoError(t, db.Create(&Task{UserId: user.Id, TaskID: "legacy-task", Quota: 121}).Error)
	require.NoError(t, db.Create(&TopUp{UserId: user.Id, TradeNo: "legacy-pay", Amount: 40, Money: 19, Status: common.TopUpStatusSuccess}).Error)
	require.NoError(t, db.Create(&UserSubscription{UserId: user.Id, PlanId: 4, AmountTotal: 1000, AmountUsed: 450, Status: "active"}).Error)
	require.NoError(t, db.Create(&UserSession{SID: "legacy", UserID: user.Id, UserAuthVersion: 1, Status: UserSessionStatusActive, RefreshHash: strings.Repeat("a", 64)}).Error)
	require.NoError(t, db.Create(&AuthFlow{UserId: user.Id, TokenHash: strings.Repeat("b", 64), Purpose: "legacy", ExpiresAt: time.Now().Add(time.Hour)}).Error)
	require.NoError(t, logs.Create(&Log{UserId: user.Id, RequestId: "legacy-request", Type: LogTypeConsume, Quota: 13}).Error)
	require.NoError(t, logs.Create(&AuditLog{EventId: "legacy-event", UserId: user.Id, ActorRole: common.RoleRootUser}).Error)

	drop := func(store *gorm.DB, table string, columns ...string) {
		t.Helper()
		for _, col := range columns {
			require.NoError(t, store.Exec("ALTER TABLE ? DROP COLUMN ?", clause.Table{Name: table}, clause.Column{Name: col}).Error)
			require.False(t, store.Migrator().HasColumn(table, col))
		}
	}
	drop(db, "users", "account_type")
	drop(db, "tokens", "site_id", "organization_id", "member_id", "reserved_quota")
	drop(db, "tasks", "site_id", "organization_id", "member_id", "organization_charge_id")
	for _, table := range []string{"user_sessions", "auth_flows"} {
		drop(db, table, "site_id", "organization_id", "member_id")
	}
	for _, store := range []*gorm.DB{db, logs} {
		for _, idx := range []string{"idx_log_organization_event", "idx_logs_org_time", "idx_logs_org_member_time", "idx_log_site_user_time"} {
			require.NoError(t, store.Migrator().DropIndex(&Log{}, idx))
		}
		drop(store, "logs", "organization_event_id", "site_id", "organization_id", "member_id", "model_group_id", "contract_id", "contract_version", "charge_id")
	}
}

func verifyPreSiteRows(t *testing.T, db, logs *gorm.DB, retailID int) {
	t.Helper()
	var user User
	require.NoError(t, db.Where("username = ?", "legacy-matrix").First(&user).Error)
	assert.Equal(t, AccountPersonal, user.AccountType)
	assert.Equal(t, common.RoleRootUser, user.Role)
	assert.Equal(t, "legacy@example.edu", user.Email)
	assert.Equal(t, "VIP2-edu", user.Group)
	require.NotNil(t, user.VIPLevel)
	assert.Equal(t, 2, *user.VIPLevel)
	assert.Equal(t, 123456, user.Quota)
	assert.Equal(t, 678, user.UsedQuota)
	assert.Equal(t, 90, user.RequestCount)
	var keys []Token
	require.NoError(t, db.Where("user_id = ?", user.Id).Order("id").Find(&keys).Error)
	require.Len(t, keys, 3)
	for i, group := range []string{"", "auto", "VIP2-edu"} {
		key := keys[i]
		assert.Equal(t, SiteBinding{SiteID: retailID}, key.Binding())
		assert.Equal(t, "old-"+group, key.Key)
		assert.Equal(t, group, key.Group)
		assert.Equal(t, group == "auto", key.CrossGroupRetry)
		assert.Equal(t, 1024, key.RemainQuota)
		assert.Equal(t, 41, key.UsedQuota)
		assert.Zero(t, key.ReservedQuota)
	}
	assert.JSONEq(t, `["VIP2-edu","VIP0"]`, keys[1].AutoGroups)
	var task Task
	require.NoError(t, db.Where("task_id = ?", "legacy-task").Take(&task).Error)
	assert.Equal(t, SiteBinding{SiteID: retailID}, task.SiteBinding)
	assert.Empty(t, task.OrganizationChargeID)
	assert.Equal(t, 121, task.Quota)
	var paid TopUp
	require.NoError(t, db.Where("trade_no = ?", "legacy-pay").Take(&paid).Error)
	assert.Equal(t, user.Id, paid.UserId)
	assert.Equal(t, common.TopUpStatusSuccess, paid.Status)
	assert.EqualValues(t, 40, paid.Amount)
	assert.EqualValues(t, 19, paid.Money)
	var plan UserSubscription
	require.NoError(t, db.Where("user_id = ?", user.Id).Take(&plan).Error)
	assert.Equal(t, "active", plan.Status)
	assert.EqualValues(t, 1000, plan.AmountTotal)
	assert.EqualValues(t, 450, plan.AmountUsed)
	var session UserSession
	require.NoError(t, db.Where("sid = ?", "legacy").Take(&session).Error)
	assert.Equal(t, UserSessionStatusRevoked, session.Status)
	assert.Equal(t, "site_cutover", session.RevokedReason)
	assert.Positive(t, session.RevokedAt)
	var flow AuthFlow
	require.NoError(t, db.Where("purpose = ?", "legacy").Take(&flow).Error)
	assert.NotNil(t, flow.ConsumedAt)
	var log Log
	require.NoError(t, logs.Where("request_id = ?", "legacy-request").Take(&log).Error)
	assert.Nil(t, log.OrganizationEventID)
	assert.Zero(t, log.OrganizationID)
	assert.Equal(t, 13, log.Quota)
	var event AuditLog
	require.NoError(t, logs.Where("event_id = ?", "legacy-event").Take(&event).Error)
	assert.Equal(t, user.Id, event.UserId)
	assert.Equal(t, common.RoleRootUser, event.ActorRole)
}

func verifySiteDDL(t *testing.T, db, logs *gorm.DB) {
	t.Helper()
	m := db.Migrator()
	for _, table := range []any{
		&Site{}, &Organization{}, &OrganizationWallet{}, &OrganizationAudit{}, &OrganizationMember{}, &OrganizationMemberGroup{},
		&ModelGroup{}, &ModelGroupModel{}, &ModelGroupChannel{}, &OrganizationContract{}, &ContractGroup{}, &ContractModelOverride{},
		&PriceRevision{}, &ContractPriceItem{}, &MemberUsagePeriod{}, &OrganizationCharge{}, &OrganizationLedger{}, &OrganizationLogDelivery{},
	} {
		require.True(t, m.HasTable(table), "%T", table)
		require.False(t, logs.Migrator().HasTable(table), "log DB acquired primary table %T", table)
	}
	for table, names := range map[any][]string{
		&Site{}:                 {"idx_sites_path_key", "idx_sites_system_key", "idx_sites_organization_id"},
		&OrganizationMember{}:   {"idx_organization_members_user_id"},
		&OrganizationAudit{}:    {"idx_org_audit_time"},
		&OrganizationContract{}: {"idx_contract_version", "idx_contract_window"},
		&MemberUsagePeriod{}:    {"idx_member_usage_period"},
		&OrganizationCharge{}:   {"idx_org_charge", "idx_org_charge_time", "idx_org_member_charge_time", "idx_charge_review"},
		&OrganizationLedger{}:   {"idx_org_operation", "idx_org_ledger_charge", "idx_org_ledger_time", "idx_org_ledger_kind_id"},
		&Token{}:                {"idx_tokens_key"},
	} {
		for _, name := range names {
			require.True(t, m.HasIndex(table, name), "%T.%s", table, name)
		}
	}
	for _, table := range []any{&Token{}, &Task{}, &UserSession{}, &AuthFlow{}} {
		for _, col := range []string{"site_id", "organization_id", "member_id"} {
			require.True(t, m.HasColumn(table, col), "%T.%s", table, col)
		}
	}
	require.True(t, m.HasColumn(&User{}, "account_type"))
	require.True(t, m.HasColumn(&User{}, "organization_id"))
	require.True(t, m.HasIndex(&User{}, "idx_users_org_username"))
	require.True(t, m.HasColumn(&Token{}, "reserved_quota"))
	require.True(t, m.HasColumn(&Task{}, "organization_charge_id"))
	columns, err := m.ColumnTypes(&Site{})
	require.NoError(t, err)
	var pathType string
	for _, col := range columns {
		if col.Name() == "path_key" {
			pathType = strings.ToLower(col.DatabaseTypeName())
		}
	}
	expected := map[string]string{"postgres": "bytea", "mysql": "varbinary", "sqlite": "blob"}
	require.Contains(t, expected, db.Dialector.Name())
	assert.Equal(t, expected[db.Dialector.Name()], pathType)
	for _, store := range []*gorm.DB{db, logs} {
		for _, name := range []string{"idx_log_organization_event", "idx_logs_org_time", "idx_logs_org_member_time", "idx_logs_request_id"} {
			require.True(t, store.Migrator().HasIndex(&Log{}, name), name)
		}
	}
	require.True(t, logs.Migrator().HasIndex(&AuditLog{}, "idx_audit_time_event"))
}

func verifySiteConstraints(t *testing.T, db, logs *gorm.DB, tenant Site, member OrganizationMember) {
	t.Helper()
	org := *tenant.OrganizationID
	other, err := createOrganizationSite(db, "Other", "other", nil)
	require.NoError(t, err)
	second := *other.OrganizationID
	// Each statement violates just one constraint. Do not reuse a generated ID.
	require.Error(t, db.Create(&Site{Kind: SiteOrganization, PathKey: tenant.PathKey, Status: "active"}).Error)
	require.Error(t, db.Create(&Site{Kind: SiteOrganization, PathKey: []byte("another"), OrganizationID: &org, Status: "active"}).Error)
	require.Error(t, db.Create(&Site{Kind: SiteRetail, PathKey: []byte("duplicate-system"), SystemKey: new(SiteRetail), Status: "active"}).Error)
	require.ErrorIs(t, db.Create(&Site{Kind: SiteOrganization, Status: "active"}).Error, ErrInvalidSitePath)
	require.Error(t, db.Exec("INSERT INTO sites(kind,path_key,status) VALUES ('organization',NULL,'active')").Error)
	require.Error(t, db.Create(&OrganizationWallet{OrganizationID: org}).Error)
	require.Error(t, db.Create(&OrganizationMember{OrganizationID: second, UserID: member.UserID}).Error)

	group := ModelGroup{Code: "standard", Name: "Standard", Enabled: true, BaseRatio: 1}
	require.NoError(t, db.Create(&group).Error)
	require.Error(t, db.Create(&ModelGroup{Code: group.Code, Name: "Duplicate", Enabled: true, BaseRatio: 1}).Error)
	for _, modelName := range []string{"X", "x"} {
		require.NoError(t, db.Create(&ModelGroupModel{ModelGroupID: group.ID, Model: modelName}).Error)
	}
	require.Error(t, db.Create(&ModelGroupModel{ModelGroupID: group.ID, Model: "X"}).Error)
	grant := OrganizationMemberGroup{OrganizationID: org, MemberID: member.ID, ModelGroupID: group.ID}
	require.NoError(t, db.Create(&grant).Error)
	require.Error(t, db.Create(&grant).Error)

	for _, id := range []int{org, second} {
		contract := OrganizationContract{OrganizationID: id, Version: 1, Mode: "floating", Status: "published", EffectiveAt: 100, ExpiresAt: 200}
		require.NoError(t, db.Create(&contract).Error)
		contract.ID = 0
		require.Error(t, db.Create(&contract).Error)
		ledger := OrganizationLedger{OrganizationID: id, OperationID: "same-op", Kind: OrgCredit, Amount: 1, Fingerprint: "fingerprint"}
		require.NoError(t, db.Create(&ledger).Error)
		ledger.ID = 0
		require.Error(t, db.Create(&ledger).Error)
		charge := OrganizationCharge{OrganizationID: id, ChargeID: "same-charge", Status: ChargeReserved, PriceSnapshot: "{}", CandidatesSnapshot: "[]"}
		require.NoError(t, db.Create(&charge).Error)
		charge.ID = 0
		require.Error(t, db.Create(&charge).Error)
	}
	period := MemberUsagePeriod{OrganizationID: org, MemberID: member.ID, Period: "2026-12"}
	require.NoError(t, db.Create(&period).Error)
	period.ID = 0
	require.Error(t, db.Create(&period).Error)
	period.ID, period.Period = 0, "2027-01"
	require.NoError(t, db.Create(&period).Error)
	for range 2 {
		require.NoError(t, logs.Create(&Log{Type: LogTypeConsume, RequestId: "personal"}).Error)
	}
	id := strings.Repeat("0", 64)
	require.NoError(t, logs.Create(&Log{OrganizationID: org, OrganizationEventID: &id, Type: LogTypeConsume}).Error)
	require.Error(t, logs.Create(&Log{OrganizationID: org, OrganizationEventID: &id, Type: LogTypeConsume}).Error)
	var count int64
	require.NoError(t, db.Model(&Log{}).Count(&count).Error)
	assert.Zero(t, count, "independent log writes leaked into primary")
}

// Run all SQL generators offline as well as the live per-dialect matrix.
// The configured connection only supplies a pool. No foreign SQL is executed.
func TestSiteSQLDialects(t *testing.T) {
	db := testdb.Open(t)
	pool, err := db.DB()
	require.NoError(t, err)
	for _, dialect := range []gorm.Dialector{
		mysql.New(mysql.Config{Conn: pool, SkipInitializeWithVersion: true}),
		postgres.New(postgres.Config{Conn: pool, PreferSimpleProtocol: true}),
	} {
		t.Run(dialect.Name(), func(t *testing.T) {
			dry, err := gorm.Open(dialect, &gorm.Config{DisableAutomaticPing: true, DryRun: true, SkipDefaultTransaction: true})
			require.NoError(t, err)
			read := lockForUpdate(dry).Where("organization_id = ?", 17).Take(&OrganizationWallet{})
			require.NoError(t, read.Error)
			assert.Contains(t, read.Statement.SQL.String(), "FOR UPDATE")
			change := dry.Model(&OrganizationWallet{}).Where("organization_id = ? AND version = ?", 17, 3).UpdateColumns(map[string]any{"balance": 12, "reserved": 8, "version": 4})
			require.NoError(t, change.Error)
			assert.Contains(t, change.Statement.SQL.String(), "AND version = ")
			assert.Len(t, change.Statement.Vars, 5)
			for _, spec := range []struct {
				table any
				field string
				size  int
			}{
				{&Site{}, "PathKey", 128}, {&ModelGroupModel{}, "ModelKey", 32}, {&ContractModelOverride{}, "ModelKey", 32}, {&ContractPriceItem{}, "ModelKey", 32},
			} {
				stmt := &gorm.Statement{DB: dry}
				require.NoError(t, stmt.Parse(spec.table))
				field := stmt.Schema.LookUpField(spec.field)
				require.NotNil(t, field)
				want := "bytea"
				if dialect.Name() == "mysql" {
					want = fmt.Sprintf("varbinary(%d)", spec.size)
				}
				assert.Equal(t, want, dialect.DataTypeOf(field))
				indexes := stmt.Schema.ParseIndexes()
				assert.True(t, field.PrimaryKey || len(indexes) > 0)
			}
		})
	}
}
