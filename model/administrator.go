package model

import (
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"gorm.io/gorm"
)

const administratorRecovery = "administrator_recovery"

// Operators are invited through their mailbox and set their own password.
// Never invoke the customer registration path or grant wallet assets.
func InviteAdministrator(tx *gorm.DB, username, email string) (*User, error) {
	if domain.Current() != domain.Platform || !validOrganizationText(username, UserNameMaxLength) ||
		strings.Contains(username, "@") || email == "" || email != NormalizeEmail(email) {
		return nil, ErrOrganizationInput
	}
	user := &User{Username: username, DisplayName: username, Email: email, Role: common.RoleAdminUser,
		Status: common.UserStatusEnabled, InvitationDisabled: true}
	err := withNormalizedEmailLock(tx, email, func(tx *gorm.DB) error {
		if err := ensureEmailAvailableWithTx(tx, email, 0); err != nil {
			return err
		}
		var count int64
		if err := tx.Unscoped().Model(&User{}).Where("LOWER(username) = ? OR username = ?", email, username).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return ErrIdentityTaken
		}
		return tx.Omit("AffCode", "VIPLevel").Create(user).Error
	})
	return user, err
}

// A permissions change invalidates login attempts, pending recovery links,
// proofs and existing sessions, even when the account remains enabled.
func UpdateAdministrator(tx *gorm.DB, id int, version int64, status int) error {
	if domain.Current() != domain.Platform || id <= 0 || version <= 0 || status != common.UserStatusEnabled && status != common.UserStatusDisabled {
		return ErrOrganizationInput
	}
	var user User
	if err := lockForUpdate(personalUsers(tx)).Where("role = ?", common.RoleAdminUser).First(&user, id).Error; err != nil {
		return err
	}
	if user.AuthVersion != version {
		return ErrOrganizationConflict
	}
	return invalidateAdministrator(tx, id, map[string]any{"status": status})
}

func invalidateAdministrator(tx *gorm.DB, id int, changes map[string]any) error {
	if _, err := IncrementUserAuthVersionWithTx(tx, id); err != nil {
		return err
	}
	if err := tx.Model(&User{}).Where("id = ?", id).Updates(changes).Error; err != nil {
		return err
	}
	return tx.Model(&UserSession{}).Where("user_id = ? AND status = ?", id, UserSessionStatusActive).
		Updates(map[string]any{"status": UserSessionStatusRevoked, "revoked_at": tx.NowFunc().Unix(), "revoked_reason": "administrator_security_changed"}).Error
}

func recoveryBinding(user *User) string {
	return common.GenerateHMAC("administrator-recovery:" + strconv.FormatInt(user.AuthVersion, 10) + ":" + NormalizeEmail(user.Email))
}

func CreateAdministratorRecovery(user *User) (string, error) {
	if domain.Current() != domain.Platform || user == nil || user.Id <= 0 || user.Role < common.RoleAdminUser ||
		user.Status != common.UserStatusEnabled || user.Email == "" || user.AuthVersion <= 0 {
		return "", ErrAuthFlowInvalid
	}
	var site Site
	if err := DB.Where("kind = ? AND status = ?", SitePlatform, "active").Take(&site).Error; err != nil {
		return "", err
	}
	token, _, err := CreateAuthFlow(AuthFlowCreate{SiteBinding: site.Binding(), Purpose: administratorRecovery, UserId: user.Id,
		Payload: recoveryBinding(user), ExpiresAt: time.Now().Add(time.Duration(common.VerificationValidMinutes) * time.Minute)})
	return token, err
}

// Only an active administrator with the original mailbox and security version
// may redeem the link. Password recovery cannot remove or reset any factor.
func RedeemAdministratorRecovery(site *Site, token, password string) error {
	if domain.Current() != domain.Platform || site == nil || site.Kind != SitePlatform || site.Status != "active" || site.ID <= 0 || strings.TrimSpace(password) == "" {
		return ErrAuthFlowInvalid
	}
	match := AuthFlowMatch{SiteBinding: site.Binding(), Purpose: administratorRecovery}
	if _, err := GetAuthFlow(token, match); err != nil {
		return err
	}
	hash, err := common.HashAccountPassword(password)
	if err != nil {
		return err
	}
	_, err = ConsumeAuthFlowWithAction(token, match, func(tx *gorm.DB, flow *AuthFlow) error {
		var user User
		if err := lockForUpdate(personalUsers(tx)).Where("status = ?", common.UserStatusEnabled).First(&user, flow.UserId).Error; err != nil {
			return err
		}
		if flow.Payload != recoveryBinding(&user) || common.ValidatePasswordAndHash(password, user.Password) {
			return ErrAuthFlowInvalid
		}
		return invalidateAdministrator(tx, user.Id, map[string]any{"password": hash})
	})
	return err
}
