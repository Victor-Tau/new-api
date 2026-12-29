package model

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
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

	user := User{AccountType: AccountOrganization, Username: "new-member", Status: common.UserStatusDisabled, Role: common.RoleCommonUser}
	require.NoError(t, db.Create(&user).Error)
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
	const password = "valid new password"
	require.Error(t, ActivateMember(other, first, password))
	require.ErrorIs(t, ActivateMember(site, first, "short"), common.ErrAccountPasswordLength)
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
