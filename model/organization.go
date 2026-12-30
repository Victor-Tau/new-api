package model

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrOrganizationInput = errors.New("invalid organization input")
	ErrIdentityTaken     = errors.New("identity unavailable")
	ErrInitialPassword   = errors.New("invalid administrator initial password")
)

type OrganizationWallet struct {
	OrganizationID int   `gorm:"primaryKey;autoIncrement:false" json:"organization_id"`
	Balance        int64 `gorm:"not null;default:0" json:"balance"`
	Reserved       int64 `gorm:"not null;default:0" json:"reserved"`
	Version        int64 `gorm:"not null;default:1" json:"version"`
}

// Actor comes from the authenticated request. Only Reason is supplied by the operator.
type Actor struct {
	remote            *delegation
	UserID, SiteID    int
	Reason, RequestID string
}

type MemberInput struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	LimitType   string `json:"limit_type"`
	LimitQuota  int64  `json:"limit_quota"`
}

type AdministratorInput struct {
	MemberInput
	InitialPassword string `json:"-"`
}

type ProvisionResult struct {
	Site         Site
	Organization Organization
	Member       OrganizationMember
}

func validOrganizationText(value string, limit int) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= limit &&
		strings.IndexFunc(value, unicode.IsControl) == -1
}

func ValidateMemberLimit(kind string, quota int64) error {
	if quota < 0 || quota > common.MaxWalletQuota {
		return ErrOrganizationInput
	}
	switch kind {
	case "monthly", "cumulative":
		return nil
	case "unlimited":
		if quota == 0 {
			return nil
		}
	}
	return ErrOrganizationInput
}

// createPendingUser avoids the personal registration flow, which issues
// referral codes, applies email group discounts and credits signup quota.
func createPendingUser(tx *gorm.DB, orgID int, input MemberInput, passwordHash string) (*User, error) {
	user := User{
		Username: strings.TrimSpace(input.Username), DisplayName: strings.TrimSpace(input.DisplayName),
		Email: NormalizeEmail(input.Email), AccountType: AccountOrganization, OrganizationID: orgID, Password: passwordHash,
		Status: common.UserStatusDisabled, Role: common.RoleCommonUser, InvitationDisabled: true,
	}
	if user.DisplayName == "" {
		user.DisplayName = user.Username
	}
	if !validOrganizationText(user.Username, UserNameMaxLength) || !validOrganizationText(user.DisplayName, 20) ||
		user.Email != "" && common.Validate.Var(user.Email, "email,max=50") != nil {
		return nil, ErrOrganizationInput
	}

	// The caller owns the new organization or holds its row lock. Keep all
	// aliases, including soft-deleted accounts, inside that organization.
	if organizationDisabled {
		return nil, ErrOrganizationDatabase
	}
	store := tx
	if organizationDB != nil {
		store = organizationDB
	}
	identity := store.Where("username = ?", user.Username)
	if strings.Contains(user.Username, "@") {
		identity = identity.Or("LOWER(email) = ?", NormalizeEmail(user.Username))
	}
	if user.Email != "" {
		identity = identity.Or("LOWER(email) = ? OR LOWER(username) = ?", user.Email, user.Email)
	}
	if organizationDB != nil {
		if err := insertOrganizationUser(tx, &user, identity); err != nil {
			return nil, err
		}
		return &user, nil
	}
	query := tx.Unscoped().Model(&User{}).Select("id").Where("organization_id = ?", orgID).Where(identity)
	var existing User
	if err := query.Take(&existing).Error; err == nil {
		return nil, ErrIdentityTaken
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	result := tx.Omit("AffCode", "VIPLevel").Clauses(clause.OnConflict{DoNothing: true}).Create(&user)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 || user.Id == 0 {
		return nil, ErrIdentityTaken
	}
	return &user, nil
}

func createPendingMember(tx *gorm.DB, site *Site, input MemberInput, passwordHash string) (*OrganizationMember, error) {
	if site == nil || site.Kind != SiteOrganization || site.ID <= 0 || site.Status != "active" ||
		site.OrganizationID == nil || *site.OrganizationID <= 0 {
		return nil, ErrSiteMismatch
	}
	if input.LimitType == "" {
		input.LimitType = "monthly"
	}
	if err := ValidateMemberLimit(input.LimitType, input.LimitQuota); err != nil {
		return nil, err
	}
	user, err := createPendingUser(tx, *site.OrganizationID, input, passwordHash)
	if err != nil {
		return nil, err
	}
	member := OrganizationMember{OrganizationID: *site.OrganizationID, UserID: user.Id, Status: MemberPending,
		LimitType: input.LimitType, LimitQuota: input.LimitQuota}
	if err := tx.Create(&member).Error; err != nil {
		return nil, err
	}
	return &member, nil
}

func createAdministrator(tx *gorm.DB, site *Site, admin AdministratorInput) (*OrganizationMember, error) {
	if strings.TrimSpace(admin.InitialPassword) == "" || utf8.RuneCountInString(admin.InitialPassword) < 15 {
		return nil, ErrInitialPassword
	}
	hash, err := common.HashAccountPassword(admin.InitialPassword)
	if errors.Is(err, common.ErrAccountPasswordLength) {
		return nil, ErrInitialPassword
	}
	if err != nil {
		return nil, err
	}
	return createPendingMember(tx, site, admin.MemberInput, hash)
}

var auditCredential = regexp.MustCompile(`(?i)(?:password|token|secret|authorization|recovery[_ -]?code|activation[_ -]?code)\s*[:=]\s*\S+|[a-z0-9_-]{43,}`)

func ManagementReason(reason string) string {
	return auditCredential.ReplaceAllString(common.MaskSensitiveInfo(reason), "***")
}

// Before and after contain only the changed management fields. Never pass a
// request body, User, session, activation link or key as an audit projection.
func WriteOrganizationAudit(tx *gorm.DB, actor Actor, orgID, targetID int, action, before, after string) error {
	reason := strings.TrimSpace(actor.Reason)
	if actor.UserID <= 0 || actor.SiteID <= 0 || orgID <= 0 || targetID <= 0 ||
		!validOrganizationText(reason, 512) || !validOrganizationText(actor.RequestID, 128) || !validOrganizationText(action, 64) {
		return ErrOrganizationInput
	}
	return tx.Create(&OrganizationAudit{
		OrganizationID: orgID, SiteID: actor.SiteID, ActorID: actor.UserID, TargetID: targetID,
		Action: action, BeforeValue: before, AfterValue: after, RequestID: actor.RequestID,
		Reason: ManagementReason(reason),
	}).Error
}

func requirePlatformActor(tx *gorm.DB, actor Actor) error {
	if actor.remote != nil {
		if actor.remote.adminID != actor.UserID || actor.remote.siteID != actor.SiteID || actor.remote.tx.Statement.ConnPool != tx.Statement.ConnPool {
			return ErrSiteMismatch
		}
		return nil
	}
	var site Site
	if err := tx.Where("id = ? AND kind = ? AND system_key = ? AND status = ?", actor.SiteID, SitePlatform, SitePlatform, "active").Take(&site).Error; err != nil {
		return ErrSiteMismatch
	}
	_, err := ResolveSiteUser(tx, &site, actor.UserID)
	return err
}

func ProvisionOrganization(actor Actor, name, path string, admin AdministratorInput, routes []string) (*ProvisionResult, error) {
	name = strings.TrimSpace(name)
	if !validOrganizationText(name, 128) {
		return nil, ErrOrganizationInput
	}
	var result ProvisionResult
	err := actor.db().Transaction(func(tx *gorm.DB) error {
		if err := requirePlatformActor(tx, actor); err != nil {
			return err
		}
		site, err := createOrganizationSite(tx, name, path, routes)
		if err != nil {
			return err
		}
		orgID := *site.OrganizationID
		if err := tx.Create(&OrganizationWallet{OrganizationID: orgID}).Error; err != nil {
			return err
		}
		member, err := createAdministrator(tx, site, admin)
		if err != nil {
			return err
		}
		if err := tx.Model(&Organization{}).Where("id = ?", orgID).Update("admin_member_id", member.ID).Error; err != nil {
			return err
		}
		if err := tx.First(&result.Organization, orgID).Error; err != nil {
			return err
		}
		result.Site, result.Member = *site, *member
		return WriteOrganizationAudit(tx, actor, orgID, orgID, "organization.create", "", strconv.Itoa(member.ID))
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func ChangeOrganization(actor Actor, orgID int, action string, admin AdministratorInput) (*ProvisionResult, error) {
	if orgID <= 0 {
		return nil, gorm.ErrRecordNotFound
	}
	var result ProvisionResult
	var retiredUser int
	err := actor.db().Transaction(func(tx *gorm.DB) error {
		if err := requirePlatformActor(tx, actor); err != nil {
			return err
		}
		org, site := &result.Organization, &result.Site
		if err := lockForUpdate(tx).First(org, orgID).Error; err != nil {
			return err
		}
		if err := lockForUpdate(tx).Where("organization_id = ? AND kind = ?", orgID, SiteOrganization).Take(site).Error; err != nil {
			return err
		}
		if org.AdminMemberID == nil || org.Status != site.Status {
			return ErrSiteMismatch
		}
		before, after := org.Status, org.Status
		updates := map[string]any{"policy_version": gorm.Expr("policy_version + 1")}
		switch action {
		case "replace_admin":
			var old OrganizationMember
			if err := lockForUpdate(tx).Where("id = ? AND organization_id = ?", *org.AdminMemberID, orgID).Take(&old).Error; err != nil {
				return err
			}
			member, err := createAdministrator(tx, site, admin)
			if err != nil {
				return err
			}
			retiredUser = old.UserID
			result.Member = *member
			before, after = strconv.Itoa(old.ID), strconv.Itoa(member.ID)
			updates["admin_member_id"] = member.ID
		case "suspend", "resume":
			after = "suspended"
			if action == "resume" {
				after = "active"
			}
			if before == after || (before != "active" && before != "suspended") {
				return ErrOrganizationInput
			}
			updates["status"] = after
			if err := tx.Model(site).Updates(map[string]any{"status": after, "version": gorm.Expr("version + 1")}).Error; err != nil {
				return err
			}
		default:
			return ErrOrganizationInput
		}

		oldAdminID := *org.AdminMemberID
		if err := tx.Model(org).Updates(updates).Error; err != nil {
			return err
		}
		if retiredUser > 0 {
			binding := site.Binding()
			binding.MemberID = oldAdminID
			if err := SetMemberEnabled(tx, binding, false); err != nil {
				return err
			}
		}
		if err := tx.First(org, orgID).Error; err != nil {
			return err
		}
		if err := tx.First(site, site.ID).Error; err != nil {
			return err
		}
		return WriteOrganizationAudit(tx, actor, orgID, orgID, "organization."+action, before, after)
	})
	if err != nil {
		return nil, err
	}
	if retiredUser > 0 {
		if err := actor.refreshAuth(retiredUser); err != nil {
			return nil, err
		}
	}
	return &result, nil
}
