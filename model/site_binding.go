package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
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

// ResolveSiteUser consults the primary even if the caller already has a
// cached session. A missing membership or a stale role must fail closed.
// Note: .agents/notes/implemented/architecture/2026-12-29-site-boundaries.md
func ResolveSiteUser(tx *gorm.DB, site *Site, userID int) (SiteBinding, error) {
	if site == nil || site.ID <= 0 || userID <= 0 {
		return SiteBinding{}, ErrSiteMismatch
	}
	var user User
	if err := tx.Select("id", "account_type", "role", "status").First(&user, userID).Error; err != nil {
		return SiteBinding{}, err
	}
	if user.Status != common.UserStatusEnabled {
		return SiteBinding{}, ErrSiteMismatch
	}
	b := site.Binding()
	switch site.Kind {
	case SitePlatform, SiteRetail:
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
	if site == nil && b.SiteID == 0 {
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

func migrateSiteBindings(db *gorm.DB) error {
	var retail Site
	if err := db.Where("system_key = ?", SiteRetail).Take(&retail).Error; err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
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
