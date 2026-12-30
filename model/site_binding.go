package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"gorm.io/gorm"
)

var ErrSiteMismatch = errors.New("credential does not belong to this site")

type SiteBinding struct {
	SiteID         int `json:"-" gorm:"not null;default:0"`
	OrganizationID int `json:"-" gorm:"not null;default:0"`
	MemberID       int `json:"-" gorm:"not null;default:0"`
}

func (s *Site) Binding() SiteBinding {
	if s == nil {
		return SiteBinding{}
	}
	b := SiteBinding{SiteID: s.ID}
	if s.OrganizationID != nil {
		b.OrganizationID = *s.OrganizationID
	}
	return b
}

// Even a stale site record or a valid credential cannot change the owner
// of an identity. The original gateway retains the pre-cutover policy.
func ownsIdentity(kind string) bool {
	switch domain.Current() {
	case "":
		return true
	case domain.Platform:
		return kind == SitePlatform
	case domain.Retail:
		return kind == SiteRetail
	case domain.Enterprise:
		return kind == SiteOrganization
	}
	return false
}

// ResolveSiteUser consults the primary even if the caller already has a
// cached session. A missing membership or a stale role must fail closed.
// Note: .agents/notes/implemented/architecture/2026-12-29-site-boundaries.md
func ResolveSiteUser(tx *gorm.DB, site *Site, userID int) (SiteBinding, error) {
	if site == nil || site.ID <= 0 || userID <= 0 || !ownsIdentity(site.Kind) {
		return SiteBinding{}, ErrSiteMismatch
	}
	var user User
	accounts := tx.Model(&User{})
	if site.Kind == SiteOrganization {
		accounts = organizationAccounts(tx)
	}
	if err := accounts.Select("id", "account_type", "organization_id", accountRoleColumn(), "status").First(&user, userID).Error; err != nil {
		return SiteBinding{}, err
	}
	b := site.Binding()
	if user.Status != common.UserStatusEnabled || user.OrganizationID != b.OrganizationID {
		return SiteBinding{}, ErrSiteMismatch
	}
	switch site.Kind {
	case SitePlatform, SiteRetail:
		if domain.Current() == domain.Retail && user.Role != common.RoleCommonUser {
			return SiteBinding{}, ErrSiteMismatch
		}
		if user.AccountType != AccountPersonal || b.OrganizationID != 0 || site.Kind == SitePlatform && user.Role < common.RoleAdminUser {
			return SiteBinding{}, ErrSiteMismatch
		}
	case SiteOrganization:
		if user.AccountType != AccountOrganization || user.Role != common.RoleCommonUser || b.OrganizationID <= 0 {
			return SiteBinding{}, ErrSiteMismatch
		}
		var member OrganizationMember
		if err := tx.Where("organization_id = ? AND user_id = ? AND status = ?", b.OrganizationID, userID, MemberActive).Take(&member).Error; err != nil {
			return SiteBinding{}, ErrSiteMismatch
		}
		var org Organization
		if err := tx.Select("id", "admin_member_id", "status").First(&org, b.OrganizationID).Error; err != nil {
			return SiteBinding{}, ErrSiteMismatch
		}
		if org.Status != "active" || site.Status != "active" {
			if (org.Status != "suspended" && org.Status != "active") || org.AdminMemberID == nil || *org.AdminMemberID != member.ID {
				return SiteBinding{}, ErrSiteMismatch
			}
		}
		b.MemberID = member.ID
	default:
		return SiteBinding{}, ErrSiteMismatch
	}
	return b, nil
}

func (b SiteBinding) Check(ctx context.Context, userID int) error {
	site := RequestSite(ctx)
	if site == nil && b.SiteID == 0 && domain.Current() == "" {
		return nil
	}
	if site == nil || b.SiteID != site.ID {
		return ErrSiteMismatch
	}
	current, err := ResolveSiteUser(DB.WithContext(ctx), site, userID)
	if err != nil || b != current {
		return ErrSiteMismatch
	}
	return nil
}

func (t *Token) Binding() SiteBinding {
	return SiteBinding{SiteID: t.SiteID, OrganizationID: t.OrganizationID, MemberID: t.MemberID}
}

func (t *Token) BindToSite(ctx context.Context) error {
	site := RequestSite(ctx)
	if domain.Current() != "" && (site == nil || site.Kind == SitePlatform) {
		return ErrSiteMismatch
	}
	if site == nil {
		return nil
	}
	binding, err := ResolveSiteUser(DB.WithContext(ctx), site, t.UserId)
	if err != nil {
		return err
	}
	t.SiteID, t.OrganizationID, t.MemberID = binding.SiteID, binding.OrganizationID, binding.MemberID
	return nil
}

// Replace username uniqueness in one transaction. AutoMigrate handles
// constraints, but PostgreSQL imports can also use standalone unique indexes.
func migrateUserIdentities(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() != "postgres" {
			return tx.AutoMigrate(&User{})
		}
		var legacy []string
		if err := tx.Raw(`SELECT c.relname FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid
			WHERE i.indrelid=to_regclass('users') AND i.indisunique AND NOT i.indisprimary
			AND i.indnatts=1 AND i.indpred IS NULL AND i.indexprs IS NULL
			AND pg_get_indexdef(i.indexrelid,1,true)='username'
			AND NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conindid=i.indexrelid)`).Scan(&legacy).Error; err != nil {
			return err
		}
		for _, name := range legacy {
			if err := tx.Migrator().DropIndex(&User{}, name); err != nil {
				return err
			}
		}
		if err := tx.AutoMigrate(&User{}); err != nil {
			return err
		}
		var valid bool
		if err := tx.Raw(`SELECT EXISTS (
			SELECT 1 FROM pg_index WHERE indrelid=to_regclass('users')
			AND indexrelid=to_regclass('idx_users_org_username') AND indisunique AND indisvalid AND indisready
			AND indpred IS NULL AND indexprs IS NULL AND indnatts=2
			AND pg_get_indexdef(indexrelid,1,true)='organization_id' AND pg_get_indexdef(indexrelid,2,true)='username'
		) AND NOT EXISTS (
			SELECT 1 FROM pg_index WHERE indrelid=to_regclass('users') AND indisunique
			AND indnatts=1 AND indpred IS NULL AND pg_get_indexdef(indexrelid,1,true)='username'
		)`).Row().Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return errors.New("invalid organization username index idx_users_org_username")
		}
		return nil
	})
}

// A v0.6.x process restored before readiness can still create members with
// the column default. Backfill only those rows, never reassign an existing ID.
// Note: .agents/notes/implemented/architecture/2026-12-30-organization-accounts.md
func migrateOrganizationAccounts(tx *gorm.DB) error {
	if err := tx.Exec(`UPDATE users SET organization_id =
		(SELECT m.organization_id FROM organization_members m WHERE m.user_id = users.id)
		WHERE account_type = ? AND organization_id = 0
		AND EXISTS (SELECT 1 FROM organization_members m WHERE m.user_id = users.id)`, AccountOrganization).Error; err != nil {
		return err
	}
	return verifyOrganizationAccounts(tx)
}

func verifyOrganizationAccounts(tx *gorm.DB) error {
	var invalid bool
	if err := tx.Raw(`SELECT EXISTS (
		SELECT 1 FROM users u LEFT JOIN organization_members m ON m.user_id = u.id
		WHERE (u.account_type = ? AND (u.organization_id <= 0 OR m.id IS NULL OR m.organization_id <> u.organization_id))
		   OR (u.account_type = ? AND (u.organization_id <> 0 OR m.id IS NOT NULL))
		   OR u.account_type NOT IN (?, ?)
	) OR EXISTS (
		SELECT 1 FROM organization_members m
		LEFT JOIN users u ON u.id = m.user_id LEFT JOIN organizations o ON o.id = m.organization_id
		LEFT JOIN organization_principals p ON p.id = m.user_id
		WHERE (u.id IS NULL AND p.id IS NULL) OR (u.id IS NOT NULL AND p.id IS NOT NULL) OR o.id IS NULL
	) OR EXISTS (
		SELECT 1 FROM organization_principals p LEFT JOIN organization_members m ON m.user_id = p.id
		WHERE m.id IS NULL OR p.organization_id <> m.organization_id OR p.organization_id <= 0
		   OR p.account_type <> ? OR p.role <> ? OR p.auth_version <= 0
	)`, AccountOrganization, AccountPersonal, AccountOrganization, AccountPersonal, AccountOrganization, common.RoleCommonUser).Row().Scan(&invalid); err != nil {
		return err
	}
	if invalid {
		return ErrSiteMismatch
	}
	return nil
}

func migrateSiteBindings(db *gorm.DB) error {
	var retail Site
	if err := db.Where("system_key = ?", SiteRetail).Take(&retail).Error; err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := migrateOrganizationAccounts(tx); err != nil {
			return err
		}
		for _, table := range []any{&Token{}, &Task{}} {
			if err := tx.Model(table).Where("site_id = 0 AND organization_id = 0 AND member_id = 0 AND user_id IN (?)", tx.Model(&User{}).Select("id").Where("account_type = ?", AccountPersonal)).UpdateColumn("site_id", retail.ID).Error; err != nil {
				return err
			}
		}
		// Pre-cutover sessions and unfinished ceremonies have no trusted site.
		if err := tx.Model(&UserSession{}).Where("site_id = 0 AND status = ?", UserSessionStatusActive).Updates(map[string]any{"status": UserSessionStatusRevoked, "revoked_at": common.GetTimestamp(), "revoked_reason": "site_cutover"}).Error; err != nil {
			return err
		}
		return tx.Model(&AuthFlow{}).Where("site_id = 0 AND consumed_at IS NULL").UpdateColumn("consumed_at", tx.NowFunc()).Error
	})
}
