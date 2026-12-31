package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Only the principal is locked by membership, session and settlement transactions.
// Only the legacy gateway allocates its ID from the personal sequence.
type organizationPrincipal struct {
	ID             int    `gorm:"primaryKey;autoIncrement:false;default:(-)"`
	OrganizationID int    `gorm:"not null;index"`
	Revision       string `gorm:"size:36;not null;uniqueIndex"`
	AccountType    string `gorm:"size:24;not null"`
	Role           int    `gorm:"not null"`
	Status         int    `gorm:"not null"`
	HasPassword    bool   `gorm:"not null"`
	AuthVersion    int64  `gorm:"not null"`
	CreatedAt      int64  `gorm:"autoCreateTime:false"`
	LastLoginAt    int64
	DeletedAt      gorm.DeletedAt
}

// A revision is immutable. Only the exact (organization, user, revision)
// published by the primary transaction is eligible for login or display.
type organizationUser struct {
	Revision       string `gorm:"size:36;primaryKey"`
	OrganizationID int    `gorm:"not null;index:idx_org_login,priority:1;index:idx_org_email,priority:1"`
	UserID         int    `gorm:"not null;index"`
	Username       string `gorm:"not null;index:idx_org_login,priority:2"`
	DisplayName    string
	Email          string `gorm:"index:idx_org_email,priority:2"`
	Password       string `gorm:"not null" json:"-"`
	Setting        string
	Group          string
	Remark         string
}

func newOrganizationPrincipal(u *User) organizationPrincipal {
	return organizationPrincipal{
		ID: u.Id, OrganizationID: u.OrganizationID, Revision: uuid.NewString(),
		AccountType: AccountOrganization, Role: common.RoleCommonUser, Status: u.Status,
		HasPassword: u.Password != "", AuthVersion: u.AuthVersion, CreatedAt: u.CreatedAt,
		LastLoginAt: u.LastLoginAt, DeletedAt: u.DeletedAt,
	}
}

func organizationProfile(p organizationPrincipal, u *User) organizationUser {
	return organizationUser{
		Revision: p.Revision, OrganizationID: p.OrganizationID, UserID: p.ID,
		Username: u.Username, DisplayName: u.DisplayName, Email: u.Email, Password: u.Password,
		Setting: u.Setting, Group: u.Group, Remark: u.Remark,
	}
}

func (p organizationPrincipal) user(row organizationUser) (*User, error) {
	if p.ID <= 0 || p.OrganizationID <= 0 || row.UserID != p.ID || row.OrganizationID != p.OrganizationID ||
		p.Revision == "" || p.Revision != row.Revision || p.AccountType != AccountOrganization || p.Role != common.RoleCommonUser {
		return nil, ErrSiteMismatch
	}
	return &User{
		Id: p.ID, AccountType: p.AccountType, OrganizationID: p.OrganizationID, Role: p.Role, Status: p.Status,
		AuthVersion: p.AuthVersion, CreatedAt: p.CreatedAt, LastLoginAt: p.LastLoginAt, DeletedAt: p.DeletedAt,
		Username: row.Username, DisplayName: row.DisplayName, Password: row.Password, HasPassword: p.HasPassword,
		Email: row.Email, Setting: row.Setting, Group: row.Group, Remark: row.Remark, InvitationDisabled: true,
	}, nil
}

func (p organizationPrincipal) load(tx *gorm.DB, password bool) (*User, error) {
	var row organizationUser
	query := organizationDB.WithContext(tx.Statement.Context)
	if !password {
		query = query.Omit("password")
	}
	if err := query.Where("organization_id = ? AND user_id = ? AND revision = ?", p.OrganizationID, p.ID, p.Revision).Take(&row).Error; err != nil {
		return nil, err
	}
	if password && (row.Password != "") != p.HasPassword {
		return nil, ErrSiteMismatch
	}
	return p.user(row)
}

// Run after verifying the database pair, under the startup writer lock.
// Stage immutable copies before publishing their references. A failed
// publication leaves only unreferenced rows for the next startup to collect.
func cleanOrganizationSettings(primary, directory *gorm.DB) error {
	var page []organizationPrincipal
	return primary.Unscoped().FindInBatches(&page, 500, func(_ *gorm.DB, _ int) error {
		revisions := make([]string, len(page))
		owners := make(map[string]organizationPrincipal, len(page))
		for i, p := range page {
			revisions[i], owners[p.Revision] = p.Revision, p
		}
		var rows []organizationUser
		if err := withRetiredSettings(directory.Where("revision IN ?", revisions)).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		previous := make([]string, len(rows))
		for i, row := range rows {
			p := owners[row.Revision]
			if _, err := p.user(row); err != nil || p.HasPassword != (row.Password != "") {
				return errOrganizationRevisionMismatch
			}
			setting, err := mergeUserSetting(row.Setting, dto.UserSetting{}, dto.UserSetting{})
			if err != nil {
				return err
			}
			previous[i], rows[i].Revision, rows[i].Setting = row.Revision, uuid.NewString(), setting
		}
		if err := directory.Create(&rows).Error; err != nil {
			return err
		}
		return primary.Transaction(func(tx *gorm.DB) error {
			for i, row := range rows {
				result := tx.Unscoped().Model(&organizationPrincipal{}).
					Where("id = ? AND organization_id = ? AND revision = ?", row.UserID, row.OrganizationID, previous[i]).
					UpdateColumn("revision", row.Revision)
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 1 {
					return errOrganizationRevisionMismatch
				}
			}
			return nil
		})
	}).Error
}

// Common authentication APIs know only the globally unique user ID. The
// caller's transaction still owns all locks, including version increments.
func authAccount(tx *gorm.DB, id int) *gorm.DB {
	if organizationDB != nil {
		if domain.Current() == domain.Enterprise {
			return tx.Model(&organizationPrincipal{})
		}
		var count int64
		if err := tx.Unscoped().Model(&organizationPrincipal{}).Where("id = ?", id).Count(&count).Error; err != nil {
			query := tx.Session(&gorm.Session{})
			query.AddError(err)
			return query
		}
		if count != 0 {
			return tx.Model(&organizationPrincipal{})
		}
	}
	return tx.Model(&User{})
}

func organizationAccounts(tx *gorm.DB) *gorm.DB {
	if organizationDB != nil {
		return tx.Model(&organizationPrincipal{}).Table("organization_principals AS users")
	}
	return tx.Model(&User{})
}

// Query aliases in the enterprise database. Discard uncommitted or retired
// revisions before considering conflicts, email ambiguity or a password.
func matchingOrganizationAccounts(tx *gorm.DB, orgID int, match *gorm.DB, deleted bool) ([]organizationPrincipal, error) {
	var hits []organizationUser
	if err := organizationDB.WithContext(tx.Statement.Context).Select("revision", "user_id").
		Where("organization_id = ?", orgID).Where(match).Find(&hits).Error; err != nil || len(hits) == 0 {
		return nil, err
	}
	ids := make(map[string]int, len(hits))
	revisions := make([]string, 0, len(hits))
	for _, hit := range hits {
		ids[hit.Revision] = hit.UserID
		revisions = append(revisions, hit.Revision)
	}
	if deleted {
		tx = tx.Unscoped()
	}
	var accounts []organizationPrincipal
	if err := tx.Where("organization_id = ? AND revision IN ?", orgID, revisions).Find(&accounts).Error; err != nil {
		return nil, err
	}
	for _, p := range accounts {
		if ids[p.Revision] != p.ID {
			return nil, ErrSiteMismatch
		}
	}
	return accounts, nil
}

func organizationLogin(orgID int, name string) (*User, error) {
	match := organizationDB.Where("username = ?", name)
	rows, err := matchingOrganizationAccounts(DB, orgID, match, false)
	byEmail := len(rows) == 0 && strings.Contains(name, "@")
	if err == nil && byEmail {
		rows, err = matchingOrganizationAccounts(DB, orgID, organizationDB.Where("LOWER(email) = ?", NormalizeEmail(name)), false)
	}
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, gorm.ErrRecordNotFound
	}
	u, err := rows[0].load(DB, true)
	if err != nil {
		return nil, err
	}
	if byEmail && NormalizeEmail(u.Email) != NormalizeEmail(name) || !byEmail && u.Username != name {
		return nil, gorm.ErrRecordNotFound
	}
	return u, nil
}

func insertOrganizationUser(tx *gorm.DB, u *User, identity *gorm.DB) error {
	existing, err := matchingOrganizationAccounts(tx, u.OrganizationID, identity, true)
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		return ErrIdentityTaken
	}
	u.Group, u.AuthVersion, u.CreatedAt = common.BaseVIPGroup, 1, tx.NowFunc().Unix()
	p := newOrganizationPrincipal(u)
	if err = tx.Create(&p).Error; err != nil {
		return err
	}
	if p.ID <= 0 {
		return ErrSiteMismatch
	}
	u.Id = p.ID
	row := organizationProfile(p, u)
	return organizationDB.WithContext(tx.Statement.Context).Create(&row).Error
}

// The caller locks the principal before reading the old password. A rollback
// leaves the previous revision authoritative, including for an initial password.
func updateMemberAccount(tx *gorm.DB, user *User, status int, password *string) error {
	updates := map[string]any{"status": status}
	if organizationDB == nil {
		if password != nil {
			updates["password"] = *password
		}
		return tx.Model(user).Updates(updates).Error
	}
	if password != nil {
		user.Password = *password
		p := newOrganizationPrincipal(user)
		row := organizationProfile(p, user)
		if err := organizationDB.WithContext(tx.Statement.Context).Create(&row).Error; err != nil {
			return err
		}
		updates["revision"], updates["has_password"] = p.Revision, p.HasPassword
	}
	result := tx.Model(&organizationPrincipal{}).Where("id = ? AND organization_id = ?", user.Id, user.OrganizationID).Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrSiteMismatch
	}
	return nil
}

func loadMemberNames(tx *gorm.DB, orgID int, page []PlatformMemberView) error {
	if organizationDB == nil || len(page) == 0 {
		return nil
	}
	revisions := make([]string, len(page))
	for i := range page {
		revisions[i] = page[i].Revision
	}
	var rows []organizationUser
	err := organizationDB.WithContext(tx.Statement.Context).Select("user_id", "revision", "username", "display_name").
		Where("organization_id = ? AND revision IN ?", orgID, revisions).Find(&rows).Error
	if err != nil {
		return err
	}
	names := make(map[string]organizationUser, len(rows))
	for _, row := range rows {
		names[row.Revision] = row
	}
	for i := range page {
		row, ok := names[page[i].Revision]
		if !ok || row.UserID != page[i].UserID {
			return errors.New("incomplete organization user directory")
		}
		page[i].Username, page[i].DisplayName = row.Username, row.DisplayName
	}
	return nil
}

// A miss in the primary index identifies a personal ID. A missing remote
// revision is an error, never a reason to try a different account.
func organizationUserByID(id int, password bool) (*User, error) {
	if organizationDB == nil {
		return nil, nil
	}
	var p organizationPrincipal
	result := DB.Unscoped().Where("id = ?", id).Limit(1).Find(&p)
	if result.Error != nil || result.RowsAffected == 0 {
		if result.Error == nil && domain.Current() == domain.Enterprise {
			return nil, gorm.ErrRecordNotFound
		}
		return nil, result.Error
	}
	if p.DeletedAt.Valid {
		return nil, gorm.ErrRecordNotFound
	}
	return p.load(DB, password)
}
