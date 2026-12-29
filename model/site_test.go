package model

import (
	"errors"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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

func TestProvisionOrganizationConcurrentPathAndRollback(t *testing.T) {
	db, actor := setupOrganizationProvisioning(t)
	for _, path := range []string{"retail", "PLATFORM", "api", "vendor"} {
		_, err := ProvisionOrganization(actor, "Reserved", path, MemberInput{Username: "reserved"}, []string{"/vendor/create"})
		require.ErrorIs(t, err, ErrSitePathConflict)
	}
	for _, admin := range []MemberInput{{Username: "root"}, {Username: "new-user", Email: " ROOT@EXAMPLE.COM "}} {
		result, err := ProvisionOrganization(actor, "Duplicate", "other", admin, nil)
		require.ErrorIs(t, err, ErrIdentityTaken)
		assert.Nil(t, result)
	}
	bad := actor
	bad.RequestID = ""
	_, err := ProvisionOrganization(bad, "Rollback", "other", MemberInput{Username: "unused"}, nil)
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
			result, err := ProvisionOrganization(actor, "Acme", path, input, nil)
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
	assert.NotEmpty(t, result.ActivationToken)
	var user User
	require.NoError(t, db.First(&user, result.Member.UserID).Error)
	assert.Equal(t, AccountOrganization, user.AccountType)
	assert.Equal(t, common.UserStatusDisabled, user.Status)
	assert.Equal(t, common.RoleCommonUser, user.Role)
	assert.Zero(t, user.Quota)
	assert.True(t, user.InvitationDisabled)
	assert.Empty(t, user.Password)
	assert.Empty(t, user.AffCode)
	var wallet OrganizationWallet
	require.NoError(t, db.First(&wallet, result.Organization.ID).Error)
	assert.Zero(t, wallet.Balance)
	assert.Zero(t, wallet.Reserved)
	for table, want := range map[any]int64{&User{}: 2, &Site{}: 3, &Organization{}: 1, &OrganizationMember{}: 1,
		&OrganizationWallet{}: 1, &OrganizationAudit{}: 1, &AuthFlow{}: 1, &OrganizationMemberGroup{}: 0} {
		var count int64
		require.NoError(t, db.Model(table).Count(&count).Error)
		assert.Equal(t, want, count, "%T", table)
	}
	var audit OrganizationAudit
	require.NoError(t, db.First(&audit).Error)
	raw, err := common.Marshal([]any{audit, result})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), result.ActivationToken)
	assert.NotContains(t, string(raw), user.Email)
}

func TestChangeOrganizationAdminAndSuspension(t *testing.T) {
	db, actor := setupOrganizationProvisioning(t)
	one, err := ProvisionOrganization(actor, "First", "first", MemberInput{Username: "first-user"}, nil)
	require.NoError(t, err)
	two, err := ProvisionOrganization(actor, "Second", "second", MemberInput{Username: "other-user"}, nil)
	require.NoError(t, err)
	id := one.Organization.ID
	wrong := actor
	wrong.SiteID = two.Site.ID
	_, err = ChangeOrganization(wrong, id, "suspend", MemberInput{})
	require.ErrorIs(t, err, ErrSiteMismatch)
	_, err = ChangeOrganization(actor, id, "replace_admin", MemberInput{Username: "other-user"})
	require.ErrorIs(t, err, ErrIdentityTaken)
	require.NoError(t, ActivateMember(&one.Site, one.ActivationToken, "valid password"))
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
	replacement, err := ChangeOrganization(actor, id, "replace_admin", MemberInput{Username: "next-user"})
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
	paused, err := ChangeOrganization(actor, id, "suspend", MemberInput{})
	require.NoError(t, err)
	assert.Equal(t, "suspended", paused.Organization.Status)
	assert.Equal(t, "suspended", paused.Site.Status)
	require.Error(t, ActivateMember(&paused.Site, replacement.ActivationToken, "valid password"))
	resumed, err := ChangeOrganization(actor, id, "resume", MemberInput{})
	require.NoError(t, err)
	assert.Equal(t, "active", resumed.Organization.Status)
	assert.Equal(t, "active", resumed.Site.Status)
	assert.Greater(t, resumed.Organization.PolicyVersion, paused.Organization.PolicyVersion)
	assert.Equal(t, one.Site.ID, resumed.Site.ID)
	require.NoError(t, ActivateMember(&resumed.Site, replacement.ActivationToken, "valid password"))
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
