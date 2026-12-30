package model

import (
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	organizationJoinPurpose = "organization_join"
	organizationJoinPrefix  = "join."
)

// This key lives only in the enterprise service's local options table.
// Never consult the personal registration switch or the process-wide cache.
func registrationKey(id int) string {
	return "OrganizationRegistration:" + strconv.Itoa(id)
}

func organizationRegistration(tx *gorm.DB, orgID int) (bool, error) {
	var option Option
	err := tx.Where(commonKeyCol+" = ?", registrationKey(orgID)).Limit(1).Find(&option).Error
	return option.Value == "true", err
}

func OrganizationRegistration(site *Site) (bool, error) {
	if site == nil || site.Kind != SiteOrganization || site.ID <= 0 || site.Binding().OrganizationID <= 0 {
		return false, ErrSiteMismatch
	}
	if site.Status != "active" {
		return false, nil
	}
	return organizationRegistration(DB, *site.OrganizationID)
}

func SetOrganizationRegistration(actor Actor, site *Site, enabled bool) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := RequireMemberAdmin(tx, actor, site); err != nil {
			return err
		}
		id := *site.OrganizationID
		before, err := organizationRegistration(tx, id)
		if err != nil {
			return err
		}
		option := Option{Key: registrationKey(id), Value: strconv.FormatBool(enabled)}
		if err := tx.Save(&option).Error; err != nil {
			return err
		}
		return WriteOrganizationAudit(tx, actor, id, id, "set_registration", strconv.FormatBool(before), option.Value)
	})
}

// Organization codes only create new, unprivileged members. They can never
// select an existing account or replace a member's personal activation code.
func IssueOrganizationCode(actor Actor, site *Site, mode string) (string, error) {
	if mode != "single" && mode != "multiple" {
		return "", ErrOrganizationInput
	}
	var code string
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := RequireMemberAdmin(tx, actor, site); err != nil {
			return err
		}
		token, _, err := createAuthFlowWithTx(tx, AuthFlowCreate{
			SiteBinding: site.Binding(), Purpose: organizationJoinPurpose, Intent: mode,
			UserId: actor.UserID, ExpiresAt: time.Now().Add(MemberActivationTTL),
		})
		if err != nil {
			return err
		}
		code = organizationJoinPrefix + token
		id := *site.OrganizationID
		return WriteOrganizationAudit(tx, actor, id, id, "issue_code", "", mode)
	})
	if err != nil {
		return "", err
	}
	return code, nil
}

// Serialize with registration changes, administrator handovers and account
// creation. A failed insert or audit rolls back a single-use claim as well.
func claimOrganizationCode(tx *gorm.DB, site *Site, token string, match AuthFlowMatch) error {
	if err := RequireMemberAdmin(tx, Actor{UserID: match.UserId, SiteID: site.ID}, site); err != nil {
		return err
	}
	var flow AuthFlow
	if err := applyAuthFlowMatch(lockForUpdate(tx), token, match).Take(&flow).Error; err != nil {
		return err
	}
	now := time.Now()
	if flow.ConsumedAt != nil || !flow.ExpiresAt.After(now) {
		return ErrAuthFlowInvalid
	}
	switch flow.Intent {
	case "single":
		return tx.Model(&flow).Update("consumed_at", now).Error
	case "multiple":
		return nil
	default:
		return ErrAuthFlowInvalid
	}
}

func RegisterOrganizationMember(site *Site, username, password, code, requestID string) error {
	if site == nil || site.Kind != SiteOrganization || site.ID <= 0 || site.Status != "active" || site.Binding().OrganizationID <= 0 {
		return ErrSiteMismatch
	}
	username = strings.TrimSpace(username)
	if !validOrganizationText(username, UserNameMaxLength) || !common.PasswordLoginEnabled {
		return ErrOrganizationInput
	}

	// Reject closed registrations and invalid codes before hashing. Recheck
	// authorization after obtaining the organization lock, before any insert.
	match := AuthFlowMatch{SiteBinding: site.Binding(), Purpose: organizationJoinPurpose}
	token := strings.TrimPrefix(code, organizationJoinPrefix)
	if code != "" {
		if token == code {
			return ErrAuthFlowInvalid
		}
		flow, err := GetAuthFlow(token, match)
		if err != nil {
			return err
		}
		match.UserId = flow.UserId
	} else if enabled, err := OrganizationRegistration(site); err != nil || !enabled {
		return ErrSiteMismatch
	}
	hash, err := common.HashAccountPassword(password)
	if err != nil {
		return err
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		action := "member.register"
		if code != "" {
			if err := claimOrganizationCode(tx, site, token, match); err != nil {
				return err
			}
			action = "member.join"
		} else {
			if _, err := lockMemberSite(tx, site); err != nil {
				return err
			}
			if enabled, err := organizationRegistration(tx, match.OrganizationID); err != nil || !enabled {
				return ErrSiteMismatch
			}
		}
		member, err := createPendingMember(tx, site, MemberInput{Username: username}, hash)
		if err != nil {
			return err
		}
		user := &User{Id: member.UserID, OrganizationID: member.OrganizationID}
		if err := updateMemberAccount(tx, user, common.UserStatusEnabled, nil); err != nil {
			return err
		}
		if err := updateMemberStatus(tx, member, MemberActive); err != nil {
			return err
		}
		actor := Actor{SiteID: site.ID, UserID: member.UserID, RequestID: requestID, Reason: action}
		return WriteOrganizationAudit(tx, actor, member.OrganizationID, member.ID, action, "", MemberActive)
	})
}
