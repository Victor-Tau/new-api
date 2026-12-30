package model

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMemberActivationAndRevocation(t *testing.T) {
	db := useModelDatabase(t, &User{}, &Token{}, &UserSession{}, &AuthFlow{})
	require.NoError(t, migrateSites(db, ""))
	t.Setenv("ACCOUNT_PASSWORD_HASH_ALGORITHM", "argon2id")
	previous := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previous })

	var site, other *Site
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		site, err = createOrganizationSite(tx, "First", "first", nil)
		if err != nil {
			return err
		}
		other, err = createOrganizationSite(tx, "Second", "second", nil)
		return err
	}))
	user := User{AccountType: AccountOrganization, OrganizationID: *site.OrganizationID, Username: "new-member", Status: common.UserStatusDisabled, Role: common.RoleCommonUser}
	require.NoError(t, db.Create(&user).Error)
	member := OrganizationMember{OrganizationID: *site.OrganizationID, UserID: user.Id, Status: MemberPending}
	require.NoError(t, db.Create(&member).Error)
	binding := SiteBinding{SiteID: site.ID, OrganizationID: member.OrganizationID, MemberID: member.ID}
	issue := func() (string, error) {
		var token string
		err := db.Transaction(func(tx *gorm.DB) error {
			var err error
			token, err = IssueMemberActivation(tx, binding)
			return err
		})
		return token, err
	}
	first, err := issue()
	require.NoError(t, err)
	require.NotEmpty(t, first)
	_, err = issue()
	require.ErrorIs(t, err, ErrActivationRateLimited)
	const password = "valid new password1!"
	require.Error(t, ActivateMember(other, first, password))
	require.ErrorIs(t, ActivateMember(site, first, "short"), common.ErrAccountPasswordLength)
	require.ErrorIs(t, ActivateMember(site, first, "password123"), common.ErrAccountPasswordComplexity)
	var flow AuthFlow
	require.NoError(t, db.Where("user_id = ?", user.Id).Take(&flow).Error)
	assert.Nil(t, flow.ConsumedAt)
	assert.NotContains(t, flow.TokenHash, first)
	require.NoError(t, db.Model(&flow).Update("created_at", time.Now().Add(-2*time.Minute)).Error)
	second, err := issue()
	require.NoError(t, err)
	assert.NotEqual(t, first, second)
	require.ErrorIs(t, ActivateMember(site, first, password), ErrAuthFlowConsumed)
	require.NoError(t, db.Model(&AuthFlow{}).Where("user_id = ? AND consumed_at IS NULL", user.Id).
		Updates(map[string]any{"created_at": time.Now().Add(-time.Hour), "expires_at": time.Now().Add(-time.Minute)}).Error)
	require.ErrorIs(t, ActivateMember(site, second, password), ErrAuthFlowExpired)

	token, err := issue()
	require.NoError(t, err)
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- ActivateMember(site, token, password)
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	require.NoError(t, a)
	require.ErrorIs(t, b, ErrAuthFlowConsumed)
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, common.UserStatusEnabled, user.Status)
	assert.True(t, common.ValidatePasswordAndHash(password, user.Password))
	var audits []OrganizationAudit
	require.NoError(t, db.Find(&audits).Error)
	require.Len(t, audits, 1)
	raw, err := common.Marshal(audits)
	require.NoError(t, err)
	for _, secret := range []string{password, user.Password, first, second, token} {
		assert.NotContains(t, string(raw), secret)
	}

	key := Token{SiteID: site.ID, OrganizationID: member.OrganizationID, MemberID: member.ID, UserId: user.Id, Key: strings.Repeat("z", 48), Status: common.TokenStatusEnabled}
	require.NoError(t, db.Create(&key).Error)
	session := UserSession{SiteBinding: binding, SID: "test-session", UserID: user.Id, UserAuthVersion: user.AuthVersion,
		Status: UserSessionStatusActive, RefreshHash: strings.Repeat("f", 64), ExpiresAt: time.Now().Add(time.Hour).Unix()}
	require.NoError(t, db.Create(&session).Error)
	wrong := binding
	wrong.SiteID, wrong.OrganizationID = other.ID, *other.OrganizationID
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		return SetMemberEnabled(tx, wrong, false)
	}), gorm.ErrRecordNotFound)
	for _, enabled := range []bool{false, true} {
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			return SetMemberEnabled(tx, binding, enabled)
		}))
		require.NoError(t, db.First(&key, key.Id).Error)
		require.NoError(t, db.Where("sid = ?", session.SID).Take(&session).Error)
		require.NoError(t, db.First(&member, member.ID).Error)
		require.NoError(t, db.First(&user, user.Id).Error)
		assert.Equal(t, common.TokenStatusDisabled, key.Status)
		assert.Equal(t, UserSessionStatusRevoked, session.Status)
		assert.Greater(t, user.AuthVersion, session.UserAuthVersion)
		if enabled {
			assert.Equal(t, MemberActive, member.Status)
			assert.Equal(t, common.UserStatusEnabled, user.Status)
		} else {
			assert.Equal(t, MemberDisabled, member.Status)
			assert.Equal(t, common.UserStatusDisabled, user.Status)
		}
	}
}

func TestManageMembersRejectsForeignTargetsAndSelfEscalation(t *testing.T) {
	db := useModelDatabase(t, &User{}, &Token{}, &UserSession{}, &AuthFlow{})
	require.NoError(t, migrateSites(db, ""))
	oldRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = oldRedis })

	fixture := func(name string) (*Site, Actor, OrganizationMember) {
		site, err := createOrganizationSite(db, name, name, nil)
		require.NoError(t, err)
		user := User{AccountType: AccountOrganization, OrganizationID: *site.OrganizationID, Username: name + "-admin", AffCode: name,
			Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
		require.NoError(t, db.Create(&user).Error)
		admin := OrganizationMember{OrganizationID: *site.OrganizationID, UserID: user.Id, Status: MemberActive}
		require.NoError(t, db.Create(&admin).Error)
		require.NoError(t, db.Model(&Organization{}).Where("id = ?", admin.OrganizationID).Update("admin_member_id", admin.ID).Error)
		return site, Actor{UserID: user.Id, SiteID: site.ID, Reason: "staffing", RequestID: "members-" + name}, admin
	}
	site, actor, admin := fixture("first")
	other, otherActor, _ := fixture("second")
	create := func(site *Site, actor Actor, name string) (OrganizationMember, string) {
		token, err := ManageMembers(actor, site, "create_member", 0, MemberChange{MemberInput: MemberInput{Username: name}})
		require.NoError(t, err)
		require.NotEmpty(t, token)
		var member OrganizationMember
		require.NoError(t, db.Where("organization_id = ? AND status = ?", *site.OrganizationID, MemberPending).Take(&member).Error)
		return member, token
	}
	member, activation := create(site, actor, "employee")
	foreign, _ := create(other, otherActor, "other-employee")
	views, err := ListMembers(actor, site, 0, 0, 10)
	require.NoError(t, err)
	require.Len(t, views, 2)
	assert.True(t, views[0].Admin)
	assert.False(t, views[1].Admin)
	assert.Equal(t, member.ID, views[1].ID)
	assert.Zero(t, views[1].LimitQuota)
	assert.Empty(t, views[1].GroupIDs)
	_, err = ListMembers(otherActor, site, 0, 0, 10)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	limit := int64(800)
	for _, target := range []int{foreign.ID, foreign.ID + 1000} {
		_, err = ListMembers(actor, site, target, 0, 10)
		assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
		_, err = ManageMembers(actor, site, "update_member", target, MemberChange{Limit: &limit})
		assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
		_, err = ManageMembers(actor, site, "batch_disable", 0, MemberChange{MemberIDs: []int{member.ID, target}})
		assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	}
	_, err = ManageMembers(actor, site, "update_member", admin.ID, MemberChange{Limit: &limit})
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = ManageMembers(actor, site, "update_member", member.ID, MemberChange{Limit: &limit, GroupIDs: &[]int{123}})
	assert.ErrorIs(t, err, ErrOrganizationInput)
	_, err = ManageMembers(actor, site, "resend_activation", member.ID, MemberChange{})
	assert.ErrorIs(t, err, ErrActivationRateLimited)
	var count int64
	require.NoError(t, db.Model(&OrganizationAudit{}).Where("organization_id = ?", admin.OrganizationID).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, db.First(&member, member.ID).Error)
	assert.Equal(t, MemberPending, member.Status)
	assert.Zero(t, member.LimitQuota)
	require.NoError(t, db.First(&foreign, foreign.ID).Error)
	assert.Zero(t, foreign.LimitQuota)
	assert.Equal(t, MemberPending, foreign.Status)

	_, err = ManageMembers(actor, site, "update_member", member.ID, MemberChange{Limit: &limit})
	require.NoError(t, err)
	views, err = ListMembers(actor, site, member.ID, 0, 10)
	require.NoError(t, err)
	require.Len(t, views, 1)
	assert.Equal(t, limit, views[0].LimitQuota)
	key := Token{SiteID: site.ID, OrganizationID: member.OrganizationID, MemberID: member.ID, UserId: member.UserID,
		Key: strings.Repeat("g", 48), Status: common.TokenStatusEnabled}
	require.NoError(t, db.Create(&key).Error)
	keys, err := ListMemberKeys(actor, site, member.ID)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.Equal(t, key.GetMaskedKey(), keys[0].Key)
	assert.NotEqual(t, key.Key, keys[0].Key)
	for _, id := range []int{admin.ID, foreign.ID, foreign.ID + 1000} {
		_, err = ListMemberKeys(actor, site, id)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	}
	_, err = ListMemberKeys(otherActor, other, member.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = ListMemberGroupOptions(otherActor, site)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = ManageMembers(otherActor, other, "disable_key", foreign.ID, MemberChange{KeyID: key.Id})
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.NoError(t, db.First(&key, key.Id).Error)
	assert.Equal(t, common.TokenStatusEnabled, key.Status)
	_, err = ManageMembers(actor, site, "disable_key", member.ID, MemberChange{KeyID: key.Id})
	require.NoError(t, err)
	require.NoError(t, db.First(&key, key.Id).Error)
	assert.Equal(t, common.TokenStatusDisabled, key.Status)
	_, err = ManageMembers(actor, site, "batch_disable", 0, MemberChange{MemberIDs: []int{member.ID}})
	require.NoError(t, err)
	_, err = ManageMembers(actor, site, "restore_member", member.ID, MemberChange{})
	require.NoError(t, err)
	require.NoError(t, db.First(&member, member.ID).Error)
	assert.Equal(t, MemberPending, member.Status)
	var audits []OrganizationAudit
	require.NoError(t, db.Where("organization_id = ?", member.OrganizationID).Find(&audits).Error)
	require.Len(t, audits, 5)
	raw, err := common.Marshal(audits)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), activation)
	assert.NotContains(t, string(raw), key.Key)
}

func TestOrganizationAdminGrantRequiresCurrentTarget(t *testing.T) {
	db, actor := setupOrganizationProvisioning(t)
	o, err := ProvisionOrganization(actor, "Acme", "acme", testAdmin(MemberInput{Username: "owner"}), nil)
	require.NoError(t, err)
	grant := func(who Actor, target int, groups []int) error {
		_, err := SetOrganizationAdminGrants(who, o.Organization.ID, target, "cumulative", 120, groups)
		return err
	}
	orgActor := Actor{SiteID: o.Site.ID, UserID: o.Member.UserID, Reason: "self", RequestID: "self-grant"}
	require.ErrorIs(t, grant(orgActor, o.Member.ID, []int{}), ErrSiteMismatch)
	require.ErrorIs(t, grant(actor, o.Member.ID, []int{7}), ErrOrganizationInput)
	require.NoError(t, grant(actor, o.Member.ID, []int{}))
	require.NoError(t, ActivateMember(&o.Site, testAdminToken(t, o), "valid owner password1!"))
	var user User
	require.NoError(t, db.First(&user, o.Member.UserID).Error)
	require.NoError(t, grant(actor, o.Member.ID, []int{}))
	previousVersion := user.AuthVersion
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Greater(t, user.AuthVersion, previousVersion)
	_, err = ChangeOrganization(actor, o.Organization.ID, "replace_admin", testAdmin(MemberInput{Username: "new-owner"}))
	require.NoError(t, err)
	require.ErrorIs(t, grant(actor, o.Member.ID, []int{}), gorm.ErrRecordNotFound)
	var count int64
	require.NoError(t, db.Model(&OrganizationAudit{}).Where("organization_id = ? AND action = ?", o.Organization.ID, "organization.admin_grants").Count(&count).Error)
	assert.EqualValues(t, 2, count)
}

func TestOrganizationEnrollment(t *testing.T) {
	db, owner := setupOrganizationProvisioning(t)
	require.NoError(t, db.AutoMigrate(&Option{}))
	// Use separate stores for the member and the immutable password profile.
	directory := testdb.Open(t)
	require.NoError(t, bindOrganizationDirectory(db, directory))
	require.NoError(t, configureOrganizationSequence())
	previousDirectory, previousDisabled := organizationDB, organizationDisabled
	organizationDB, organizationDisabled = directory, false
	t.Cleanup(func() { organizationDB, organizationDisabled = previousDirectory, previousDisabled })
	previous := common.PasswordLoginEnabled
	common.PasswordLoginEnabled = true
	t.Cleanup(func() { common.PasswordLoginEnabled = previous })
	const password = "Member92!"
	a, err := ProvisionOrganization(owner, "First", "first", testAdmin(MemberInput{Username: "admin"}), nil)
	require.NoError(t, err)
	b, err := ProvisionOrganization(owner, "Second", "second", testAdmin(MemberInput{Username: "admin"}), nil)
	require.NoError(t, err)
	initial := User{Username: "admin", Password: testInitialPassword}
	change, err := initial.ValidateSitePassword(&a.Site)
	require.NoError(t, err)
	require.NoError(t, ActivateMember(&a.Site, change, password))
	admin := Actor{SiteID: a.Site.ID, UserID: a.Member.UserID, RequestID: "manage", Reason: "hiring"}
	register := func(site *Site, username, code string) error {
		return RegisterOrganizationMember(site, username, password, code, "join")
	}

	// Registration is disabled unless the current administrator opens it.
	require.Error(t, register(&a.Site, "alice", ""))
	require.Error(t, SetOrganizationRegistration(admin, &b.Site, true))
	require.NoError(t, SetOrganizationRegistration(admin, &a.Site, true))
	require.NoError(t, register(&a.Site, "alice", ""))
	require.Error(t, register(&a.Site, "alice", ""))
	require.Error(t, register(&b.Site, "bob", ""))
	require.Error(t, register(&Site{Kind: SiteRetail}, "mallory", ""))
	login := User{Username: "alice", Password: password}
	flow, err := login.ValidateSitePassword(&a.Site)
	require.NoError(t, err)
	assert.Empty(t, flow)
	employee := admin
	employee.UserID = login.Id
	require.Error(t, SetOrganizationRegistration(employee, &a.Site, false))
	_, err = IssueOrganizationCode(employee, &a.Site, "multiple")
	require.Error(t, err)
	require.NoError(t, SetOrganizationRegistration(admin, &a.Site, false))
	require.Error(t, register(&a.Site, "bob", ""))

	_, err = IssueOrganizationCode(admin, &a.Site, "unknown")
	require.Error(t, err)
	single, err := IssueOrganizationCode(admin, &a.Site, "single")
	require.NoError(t, err)
	require.NotEmpty(t, single)
	require.Error(t, register(&b.Site, "bob", single))
	require.Error(t, register(&a.Site, "alice", single))
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, name := range []string{"bob", "charlie"} {
		go func() {
			<-start
			results <- register(&a.Site, name, single)
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.Error(t, second)
	require.Error(t, register(&a.Site, "delta", single))

	multiple, err := IssueOrganizationCode(admin, &a.Site, "multiple")
	require.NoError(t, err)
	require.Error(t, register(&b.Site, "delta", multiple))
	require.NoError(t, register(&a.Site, "delta", multiple))
	require.NoError(t, register(&a.Site, "echo", multiple))
	require.Error(t, register(&a.Site, "echo", multiple))
	require.Error(t, ActivateMember(&a.Site, multiple, password))
	views, err := ListMembers(admin, &a.Site, 0, 0, 10)
	require.NoError(t, err)
	require.Len(t, views, 5)
	for _, member := range views[1:] {
		assert.Equal(t, MemberActive, member.Status)
		assert.False(t, member.Admin)
		assert.Zero(t, member.LimitQuota)
		assert.Empty(t, member.GroupIDs)
	}
	var audits []OrganizationAudit
	require.NoError(t, db.Find(&audits).Error)
	raw, err := common.Marshal(audits)
	require.NoError(t, err)
	for _, secret := range []string{single, multiple, password} {
		assert.NotContains(t, string(raw), secret)
	}
	require.NoError(t, db.Model(&AuthFlow{}).Where("purpose = ?", organizationJoinPurpose).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	require.Error(t, register(&a.Site, "expired", multiple))
	oldCode, err := IssueOrganizationCode(admin, &a.Site, "multiple")
	require.NoError(t, err)
	_, err = ChangeOrganization(owner, a.Organization.ID, "replace_admin", testAdmin(MemberInput{Username: "new-admin"}))
	require.NoError(t, err)
	require.Error(t, register(&a.Site, "late", oldCode))
	require.NoError(t, verifyDirectoryProfiles(db, directory))
}
