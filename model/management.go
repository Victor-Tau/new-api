package model

import (
	"context"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"gorm.io/gorm"
)

// Serialize first-time setup on the platform site row. Two concurrent setup
// forms must never bootstrap independent superusers.
func CreatePlatformRoot(root *User) error {
	if domain.Current() != domain.Platform || root == nil || root.Role != common.RoleRootUser || root.Quota != 0 || root.Password == "" || root.Username == "" {
		return ErrSiteMismatch
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var site Site
		if err := lockForUpdate(tx).Where("system_key = ? AND kind = ?", SitePlatform, SitePlatform).Take(&site).Error; err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&User{}).Unscoped().Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return ErrSiteMismatch
		}
		return tx.Omit("AffCode", "VIPLevel").Create(root).Error
	})
}

// A remote administrator has no local user row. This reference can only be
// constructed from the authenticated mesh, after the operation has been
// authorized. Its transaction also owns the durable command receipt.
type delegation struct {
	tx          *gorm.DB
	adminID     int
	siteID      int
	refreshUser int
}

func DelegatedActor(ctx context.Context, tx *gorm.DB, actor Actor) (Actor, error) {
	if tx == nil || actor.UserID <= 0 || actor.SiteID <= 0 || mesh.Peer(ctx) != domain.Platform ||
		(domain.Current() != domain.Enterprise && domain.Current() != domain.Retail) {
		return Actor{}, ErrSiteMismatch
	}
	var site Site
	if err := tx.Where("id = ? AND kind = ? AND system_key = ? AND status = ?", actor.SiteID, SitePlatform, SitePlatform, "active").Take(&site).Error; err != nil {
		return Actor{}, ErrSiteMismatch
	}
	actor.remote = &delegation{tx: tx, adminID: actor.UserID, siteID: actor.SiteID}
	return actor, nil
}

func (a Actor) db() *gorm.DB {
	if a.remote != nil {
		return a.remote.tx
	}
	return DB
}

func (a Actor) refreshAuth(userID int) error {
	if a.remote != nil {
		a.remote.refreshUser = userID
		return nil
	}
	return PublishUserAuthCache(userID)
}

func (a Actor) PublishCommittedAuth() error {
	if a.remote == nil || a.remote.refreshUser == 0 {
		return nil
	}
	if err := PublishUserAuthCache(a.remote.refreshUser); err != nil {
		return err
	}
	return InvalidateUserTokensCache(a.remote.refreshUser)
}

// SetRetailUserState revokes sessions and credentials in the same transaction
// as the version change. Restoring service never reactivates old credentials.
func SetRetailUserState(actor Actor, id int, expected int64, action string) (int, int64, error) {
	if domain.Current() != domain.Retail || actor.remote == nil || requirePlatformActor(actor.db(), actor) != nil {
		return 0, 0, ErrSiteMismatch
	}
	if id <= 0 || expected <= 0 || expected == math.MaxInt64 || (action != "disable" && action != "enable") {
		return 0, 0, ErrOrganizationInput
	}
	tx := actor.db()
	var user User
	if err := lockForUpdate(personalUsers(tx)).Select("id", "role", "status", "auth_version").First(&user, id).Error; err != nil {
		return 0, 0, err
	}
	status := common.UserStatusDisabled
	if action == "enable" {
		status = common.UserStatusEnabled
	}
	if user.AuthVersion != expected || user.Status == status {
		return 0, 0, ErrOrganizationConflict
	}
	version, err := IncrementUserAuthVersionWithTx(tx, id)
	if err != nil {
		return 0, 0, err
	}
	result := tx.Model(&User{}).Where("id = ? AND auth_version = ?", id, version).Updates(map[string]any{"status": status, "access_token": nil, "access_token_created_at": nil})
	if result.Error != nil {
		return 0, 0, result.Error
	}
	if result.RowsAffected != 1 {
		return 0, 0, ErrOrganizationConflict
	}
	if _, err := DeleteUserAccessTokensWithTx(tx, id); err != nil {
		return 0, 0, err
	}
	if err := tx.Model(&UserSession{}).Where("user_id = ? AND status = ?", id, UserSessionStatusActive).
		Updates(map[string]any{"status": UserSessionStatusRevoked, "revoked_at": tx.NowFunc().Unix(), "revoked_reason": "platform_state_change"}).Error; err != nil {
		return 0, 0, err
	}
	if err := tx.Model(&Token{}).Where("user_id = ? AND organization_id = 0", id).UpdateColumn("status", common.TokenStatusDisabled).Error; err != nil {
		return 0, 0, err
	}
	return status, version, actor.refreshAuth(id)
}

// A retail API key creation or update serializes with a possible suspension.
func (t *Token) saveRetail(create bool) error {
	if domain.Current() != domain.Retail || t.UserId <= 0 || t.SiteID <= 0 || t.OrganizationID != 0 || t.MemberID != 0 {
		return ErrSiteMismatch
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var site Site
		if err := tx.Where("id = ? AND kind = ? AND status = ?", t.SiteID, SiteRetail, "active").Take(&site).Error; err != nil {
			return ErrSiteMismatch
		}
		var user User
		if err := lockForUpdate(personalUsers(tx)).Select("id").Where("status = ?", common.UserStatusEnabled).First(&user, t.UserId).Error; err != nil {
			return err
		}
		if create {
			return tx.Create(t).Error
		}
		return t.updateWithDB(tx.Where("site_id = ? AND user_id = ?", site.ID, t.UserId))
	})
}
