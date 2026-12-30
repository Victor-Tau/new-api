package model

import (
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	AuthFlowPurposeMemberActivation = "member_activation"
	MemberActivationTTL             = 15 * time.Minute
	memberActivationCooldown        = time.Minute
	adminInitialPasswordTTL         = 24 * time.Hour
	adminPasswordIntent             = "initial_password"
)

var ErrActivationRateLimited = errors.New("member activation rate limited")

// Lock the persistent ownership chain before changing an employee's credentials.
// The caller holds the transaction through the related audit and status writes.
func lockActivationTarget(tx *gorm.DB, binding SiteBinding) (*Organization, *OrganizationMember, *User, error) {
	if binding.SiteID <= 0 || binding.OrganizationID <= 0 || binding.MemberID <= 0 {
		return nil, nil, nil, ErrSiteMismatch
	}
	var org Organization
	if err := lockForUpdate(tx).Where("id = ? AND status = ?", binding.OrganizationID, "active").Take(&org).Error; err != nil {
		return nil, nil, nil, err
	}
	var site Site
	if err := lockForUpdate(tx).Where("id = ? AND kind = ? AND organization_id = ? AND status = ?",
		binding.SiteID, SiteOrganization, org.ID, "active").Take(&site).Error; err != nil {
		return nil, nil, nil, err
	}
	var member OrganizationMember
	if err := lockForUpdate(tx).Where("id = ? AND organization_id = ?", binding.MemberID, org.ID).Take(&member).Error; err != nil {
		return nil, nil, nil, err
	}
	if organizationDB != nil {
		var p organizationPrincipal
		if err := lockForUpdate(tx).Where("id = ? AND organization_id = ?", member.UserID, org.ID).Take(&p).Error; err != nil {
			return nil, nil, nil, err
		}
		user, err := p.load(tx, true)
		return &org, &member, user, err
	}
	var user User
	if err := lockForUpdate(tx).Select("id", "status", "password", "created_at").
		Where("id = ? AND account_type = ? AND organization_id = ? AND role = ?", member.UserID, AccountOrganization, org.ID, common.RoleCommonUser).
		Take(&user).Error; err != nil {
		return nil, nil, nil, err
	}
	return &org, &member, &user, nil
}

// An initial password never authorizes a session. Only the current pending
// administrator can exchange it for a short-lived password change.
func startAdministratorPasswordChange(site *Site, matched *User) (string, error) {
	if site == nil || site.Kind != SiteOrganization || site.Status != "active" {
		return "", ErrInvalidCredentials
	}
	binding := site.Binding()
	var member OrganizationMember
	if err := DB.Select("id").Where("organization_id = ? AND user_id = ? AND status = ?",
		binding.OrganizationID, matched.Id, MemberPending).Take(&member).Error; err != nil {
		return "", ErrInvalidCredentials
	}
	binding.MemberID = member.ID
	var token string
	err := DB.Transaction(func(tx *gorm.DB) error {
		org, current, user, err := lockActivationTarget(tx, binding)
		if err != nil || org.AdminMemberID == nil || *org.AdminMemberID != member.ID || current.Status != MemberPending ||
			user.Id != matched.Id || user.Status != common.UserStatusDisabled || user.Password != matched.Password {
			return ErrInvalidCredentials
		}
		now := time.Now()
		expires := time.Unix(user.CreatedAt, 0).Add(adminInitialPasswordTTL)
		if !expires.After(now) {
			return ErrInvalidCredentials
		}
		if limit := now.Add(MemberActivationTTL); expires.After(limit) {
			expires = limit
		}
		token, _, err = createAuthFlowWithTx(tx, AuthFlowCreate{
			SiteBinding: binding, UserId: user.Id, Purpose: AuthFlowPurposeMemberActivation,
			Intent: adminPasswordIntent, ExpiresAt: expires,
		})
		return err
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// IssueMemberActivation runs in the provisioning or resend transaction. Return
// the token to the recipient only after commit. Reissuing invalidates old links.
func IssueMemberActivation(tx *gorm.DB, binding SiteBinding) (string, error) {
	_, member, user, err := lockActivationTarget(tx, binding)
	if err != nil {
		return "", err
	}
	if member.Status != MemberPending || user.Status != common.UserStatusDisabled || user.Password != "" {
		return "", ErrAuthFlowInvalid
	}
	now := time.Now()
	var count int64
	if err := tx.Model(&AuthFlow{}).Where("user_id = ? AND purpose = ? AND created_at > ?",
		user.Id, AuthFlowPurposeMemberActivation, now.Add(-memberActivationCooldown)).Count(&count).Error; err != nil {
		return "", err
	}
	if count > 0 {
		return "", ErrActivationRateLimited
	}
	if err := tx.Model(&AuthFlow{}).Where("user_id = ? AND purpose = ? AND consumed_at IS NULL",
		user.Id, AuthFlowPurposeMemberActivation).Update("consumed_at", now).Error; err != nil {
		return "", err
	}
	token, _, err := createAuthFlowWithTx(tx, AuthFlowCreate{
		SiteBinding: binding,
		Purpose:     AuthFlowPurposeMemberActivation,
		UserId:      user.Id,
		ExpiresAt:   now.Add(MemberActivationTTL),
	})
	return token, err
}

// ActivateMember checks the opaque credential before hashing an account
// password, then rechecks and consumes it in the same transaction as the write.
func ActivateMember(site *Site, token, password string) error {
	if site == nil || site.Kind != SiteOrganization || site.Status != "active" || site.ID <= 0 ||
		site.OrganizationID == nil || *site.OrganizationID <= 0 {
		return ErrSiteMismatch
	}
	match := AuthFlowMatch{
		SiteBinding: SiteBinding{SiteID: site.ID, OrganizationID: *site.OrganizationID},
		Purpose:     AuthFlowPurposeMemberActivation,
	}
	flow, err := GetAuthFlow(token, match)
	if err != nil {
		return err
	}
	if flow.UserId <= 0 || flow.MemberID <= 0 || flow.SiteID != site.ID || flow.OrganizationID != *site.OrganizationID {
		return ErrSiteMismatch
	}
	hash, err := common.HashAccountPassword(password)
	if err != nil {
		return err
	}
	match.UserId, match.MemberID = flow.UserId, flow.MemberID
	_, err = ConsumeAuthFlowWithAction(token, match, func(tx *gorm.DB, claim *AuthFlow) error {
		org, member, user, err := lockActivationTarget(tx, claim.SiteBinding)
		if err != nil {
			return err
		}
		if claim.UserId != user.Id || member.Status != MemberPending || user.Status != common.UserStatusDisabled ||
			!claim.ExpiresAt.After(time.Now()) {
			return ErrAuthFlowInvalid
		}
		if claim.Intent == adminPasswordIntent {
			if org.AdminMemberID == nil || *org.AdminMemberID != member.ID || user.Password == "" ||
				!time.Unix(user.CreatedAt, 0).Add(adminInitialPasswordTTL).After(time.Now()) {
				return ErrAuthFlowInvalid
			}
			if common.ValidatePasswordAndHash(password, user.Password) {
				return common.ErrAccountPasswordSame
			}
		} else if claim.Intent != "" || user.Password != "" {
			return ErrAuthFlowInvalid
		}
		if _, err := IncrementUserAuthVersionWithTx(tx, user.Id); err != nil {
			return err
		}
		if err := updateMemberAccount(tx, user, common.UserStatusEnabled, &hash); err != nil {
			return err
		}
		if err := updateMemberStatus(tx, member, MemberActive); err != nil {
			return err
		}
		return tx.Create(&OrganizationAudit{
			OrganizationID: org.ID, SiteID: site.ID, ActorID: user.Id, TargetID: member.ID,
			Action: "member.activate", BeforeValue: MemberPending, AfterValue: MemberActive,
			Reason: "activation", RequestID: "activation-" + strconv.FormatInt(claim.Id, 10),
		}).Error
	})
	if err != nil {
		return err
	}
	return PublishUserAuthCache(flow.UserId)
}

func updateMemberStatus(tx *gorm.DB, member *OrganizationMember, next string) error {
	result := tx.Model(&OrganizationMember{}).
		Where("id = ? AND organization_id = ? AND status = ? AND version = ?", member.ID, member.OrganizationID, member.Status, member.Version).
		Updates(map[string]any{"status": next, "version": gorm.Expr("version + 1")})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrUserAuthVersionConflict
	}
	return nil
}

// SetMemberEnabled runs inside the administrator's transaction. After commit,
// publish the user's authentication cache. A pending account still needs a new
// activation link after restoration. Never re-enable a revoked key or session.
func SetMemberEnabled(tx *gorm.DB, binding SiteBinding, enabled bool) error {
	org, member, user, err := lockActivationTarget(tx, binding)
	if err != nil {
		return err
	}
	if org.AdminMemberID != nil && *org.AdminMemberID == member.ID {
		return ErrSiteMismatch
	}
	next, status := MemberDisabled, common.UserStatusDisabled
	if enabled {
		if member.Status != MemberDisabled {
			return ErrAuthFlowInvalid
		}
		if user.Password == "" {
			next = MemberPending
		} else {
			next, status = MemberActive, common.UserStatusEnabled
		}
	} else if member.Status != MemberPending && member.Status != MemberActive {
		return ErrAuthFlowInvalid
	}
	if err := updateMemberStatus(tx, member, next); err != nil {
		return err
	}
	if _, err := IncrementUserAuthVersionWithTx(tx, user.Id); err != nil {
		return err
	}
	var password *string
	// A retired pending administrator may later be restored as an employee.
	// The initial credential must never become a regular employee password.
	if !enabled && member.Status == MemberPending {
		password = new(string)
	}
	if err := updateMemberAccount(tx, user, status, password); err != nil {
		return err
	}
	if enabled {
		return nil
	}
	now := time.Now()
	if err := tx.Model(&AuthFlow{}).Where("user_id = ? AND consumed_at IS NULL", user.Id).
		Update("consumed_at", now).Error; err != nil {
		return err
	}
	if err := tx.Model(&UserSession{}).Where("user_id = ? AND status = ?", user.Id, UserSessionStatusActive).
		Updates(map[string]any{"status": UserSessionStatusRevoked, "revoked_at": now.Unix(), "revoked_reason": "member_disabled"}).Error; err != nil {
		return err
	}
	if common.RedisEnabled {
		var tokens []Token
		if err := tx.Select(commonKeyCol).Where("user_id = ?", user.Id).Find(&tokens).Error; err != nil {
			return err
		}
		for _, token := range tokens {
			if err := invalidateTokenCacheForMutation(token.Key); err != nil {
				return err
			}
		}
	}
	return tx.Model(&Token{}).Where("user_id = ?", user.Id).Update("status", common.TokenStatusDisabled).Error
}
