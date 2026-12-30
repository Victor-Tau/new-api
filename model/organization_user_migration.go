package model

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrOrganizationDatabase = errors.New("ORG_SQL_DSN is required for enterprise accounts")
var errOrganizationRevisionMismatch = errors.New("missing or mismatched enterprise user revision")

// Initialized once before background writers and HTTP traffic. Without a
// directory the service can run a retail-only installation.
var organizationDB *gorm.DB
var organizationDisabled bool
var stagedOrganizationUsers map[int]string

type organizationDirectory struct {
	ID         int    `gorm:"primaryKey;autoIncrement:false"`
	Identifier string `gorm:"size:36;not null"`
}

func bindOrganizationDirectory(primary, directory *gorm.DB) error {
	// Pair the stores once. A DSN pointing at another installation must not
	// cause a second installation to read its users or collect its revisions.
	if err := primary.AutoMigrate(&organizationDirectory{}); err != nil {
		return err
	}
	if err := directory.AutoMigrate(&organizationDirectory{}, &organizationUser{}); err != nil {
		return err
	}
	id := organizationDirectory{ID: 1, Identifier: uuid.NewString()}
	if err := primary.Clauses(clause.OnConflict{DoNothing: true}).Create(&id).Error; err != nil {
		return err
	}
	var expected organizationDirectory
	if err := primary.First(&expected, 1).Error; err != nil {
		return err
	}
	return directory.Transaction(func(tx *gorm.DB) error {
		var stored organizationDirectory
		err := tx.First(&stored, 1).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// Never adopt or collect unpaired data after a partial restore.
			var count int64
			if err := tx.Model(&organizationUser{}).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return errors.New("refusing to pair a nonempty enterprise user database")
			}
			return tx.Create(&expected).Error
		}
		if err != nil {
			return err
		}
		if stored.Identifier == "" || expected.Identifier != stored.Identifier {
			return errors.New("ORG_SQL_DSN belongs to a different installation")
		}
		return nil
	})
}

// Note: .agents/notes/implemented/architecture/2026-12-30-organization-database.md
func PrepareOrganizationUsers() error {
	organizationDisabled = true
	if strings.TrimSpace(os.Getenv("ORG_SQL_DSN")) == "" {
		var members int64
		if err := DB.Model(&OrganizationMember{}).Count(&members).Error; err != nil {
			return err
		}
		if members != 0 {
			return ErrOrganizationDatabase
		}
		return nil
	}
	directory, err := openPostgres("ORG_SQL_DSN")
	if err != nil {
		return err
	}
	defer func() {
		if organizationDB != directory {
			_ = closeDB(directory)
		}
	}()
	var name string
	if err := directory.Raw("SELECT current_database()").Row().Scan(&name); err != nil {
		return err
	}
	for _, other := range []*gorm.DB{DB, LOG_DB} {
		var otherName string
		if err := other.Raw("SELECT current_database()").Row().Scan(&otherName); err != nil {
			return err
		}
		if name == otherName {
			return errors.New("ORG_SQL_DSN must use a different database name from both SQL_DSN and LOG_SQL_DSN")
		}
	}
	pool, err := directory.DB()
	if err != nil {
		return err
	}
	configurePrimaryPool(pool)
	if err := checkLegacyStore(directory); err != nil {
		return err
	}
	if err := bindOrganizationDirectory(DB, directory); err != nil {
		return err
	}
	if err := configureOrganizationSequence(); err != nil {
		return err
	}
	if err := verifyPublishedProfiles(directory); err != nil {
		return err
	}
	staged := make(map[int]string)
	if err := copyOrganizationUsers(DB, directory, staged, false); err != nil {
		return fmt.Errorf("stage enterprise users: %w", err)
	}
	stagedOrganizationUsers = staged
	organizationDB = directory
	return nil
}

// Imports may include explicit IDs beyond the state of the sequence. Advance
// it under both table locks before personal or enterprise inserts can resume.
func configureOrganizationSequence() error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("LOCK TABLE users, organization_principals IN SHARE ROW EXCLUSIVE MODE").Error; err != nil {
			return err
		}
		var high, next int64
		err := tx.Raw(`SELECT greatest(coalesce((SELECT max(id) FROM users),0),
			coalesce((SELECT max(id) FROM organization_principals),0)),
			coalesce(nextval(pg_get_serial_sequence('users','id')),0)`).Row().Scan(&high, &next)
		if err != nil {
			return err
		}
		if next <= 0 {
			return errors.New("users.id requires a PostgreSQL sequence")
		}
		if next < high {
			if err := tx.Exec("SELECT setval(pg_get_serial_sequence('users','id'), ?)", high).Error; err != nil {
				return err
			}
		}
		return tx.Exec("ALTER TABLE organization_principals ALTER COLUMN id SET DEFAULT nextval(pg_get_serial_sequence('users','id'))").Error
	})
}

func verifyPublishedProfiles(directory *gorm.DB) error {
	return verifyDirectoryProfiles(DB, directory)
}

func verifyDirectoryProfiles(primary, directory *gorm.DB) error {
	var page []organizationPrincipal
	return primary.Unscoped().FindInBatches(&page, 500, func(_ *gorm.DB, _ int) error {
		revisions := make([]string, len(page))
		for i, p := range page {
			revisions[i] = p.Revision
		}
		var rows []organizationUser
		if err := directory.Select("revision, organization_id, user_id").Where("revision IN ?", revisions).Find(&rows).Error; err != nil {
			return err
		}
		byRevision := make(map[string]organizationUser, len(rows))
		for _, row := range rows {
			byRevision[row.Revision] = row
		}
		for _, p := range page {
			if _, err := p.user(byRevision[p.Revision]); err != nil {
				return errOrganizationRevisionMismatch
			}
		}
		return nil
	}).Error
}

// Stage immutable profiles in bounded batches. The old process may still
// recover and change credentials, so never reuse an earlier boot's copy.
func copyOrganizationUsers(tx, directory *gorm.DB, staged map[int]string, publish bool) error {
	var users []User
	seen := 0
	err := tx.Unscoped().Where("account_type = ?", AccountOrganization).FindInBatches(&users, 250, func(_ *gorm.DB, _ int) error {
		profiles := make([]organizationUser, len(users))
		principals := make([]organizationPrincipal, len(users))
		keys := make([]string, len(users))
		for i := range users {
			u := &users[i]
			if u.OrganizationID <= 0 || u.Role != common.RoleCommonUser || u.AuthVersion <= 0 || u.Username == "" ||
				u.Quota != 0 || u.AffQuota != 0 || u.AffHistoryQuota != 0 || u.UsedQuota != 0 || u.AccessToken != nil {
				return ErrSiteMismatch
			}
			p := newOrganizationPrincipal(u)
			if publish {
				p.Revision = staged[u.Id]
				if p.Revision == "" {
					return ErrSiteMismatch
				}
			} else {
				staged[u.Id] = p.Revision
			}
			principals[i], profiles[i], keys[i] = p, organizationProfile(p, u), p.Revision
		}
		if !publish {
			if err := directory.Create(&profiles).Error; err != nil {
				return err
			}
		}
		var stored []organizationUser
		if err := directory.Where("revision IN ?", keys).Find(&stored).Error; err != nil {
			return err
		}
		byID := make(map[int]organizationUser, len(stored))
		for _, row := range stored {
			byID[row.UserID] = row
		}
		for _, row := range profiles {
			if byID[row.UserID] != row {
				return ErrSiteMismatch
			}
		}
		seen += len(users)
		if publish {
			return tx.Create(&principals).Error
		}
		return nil
	}).Error
	if err != nil {
		return err
	}
	if seen != len(staged) {
		return ErrSiteMismatch
	}
	return nil
}

// Finish every migration check before the supervisor records readiness.
// If it rejects the handoff, rollback restores the old users table. Only
// after readiness may the primary commit hide those rows from the old worker.
func ActivateOrganizationUsers(markReady func() error) error {
	if markReady == nil {
		markReady = func() error { return nil }
	}
	if organizationDB == nil {
		return markReady()
	}
	if err := removeUnusedOrganizationProfiles(); err != nil {
		return err
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if len(stagedOrganizationUsers) != 0 {
			if err := tx.Exec("LOCK TABLE users, organization_members IN SHARE ROW EXCLUSIVE MODE").Error; err != nil {
				return err
			}
			if err := copyOrganizationUsers(tx, organizationDB, stagedOrganizationUsers, true); err != nil {
				return err
			}
			result := tx.Unscoped().Where("account_type = ?", AccountOrganization).Delete(&User{})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != int64(len(stagedOrganizationUsers)) {
				return ErrSiteMismatch
			}
			if err := migrateOrganizationAccounts(tx); err != nil {
				return err
			}
		}
		// Even a new write path that omits the directory must fail closed.
		var guarded bool
		if err := tx.Raw(`SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='users'::regclass
			AND conname='users_personal_only' AND contype='c' AND convalidated)`).Row().Scan(&guarded); err != nil {
			return err
		}
		if !guarded {
			if err := tx.Exec("ALTER TABLE users ADD CONSTRAINT users_personal_only CHECK (account_type = 'personal' AND organization_id = 0)").Error; err != nil {
				return err
			}
		}
		return markReady()
	})
	if err != nil {
		return err
	}
	stagedOrganizationUsers = nil
	organizationDisabled = false
	return nil
}

// Single-instance startup only. No writer can publish references during
// collection. Failed attempts and superseded hashes need not survive restart.
func removeUnusedOrganizationProfiles() error {
	var page []organizationUser
	return organizationDB.Select("user_id", "revision").FindInBatches(&page, 500, func(_ *gorm.DB, _ int) error {
		keys := make([]string, 0, len(page))
		for _, row := range page {
			if stagedOrganizationUsers[row.UserID] != row.Revision {
				keys = append(keys, row.Revision)
			}
		}
		if len(keys) == 0 {
			return nil
		}
		var live []string
		if err := DB.Unscoped().Model(&organizationPrincipal{}).Where("revision IN ?", keys).Pluck("revision", &live).Error; err != nil {
			return err
		}
		if len(live) == len(keys) {
			return nil
		}
		query := organizationDB.Where("revision IN ?", keys)
		if len(live) > 0 {
			query = query.Where("revision NOT IN ?", live)
		}
		return query.Delete(&organizationUser{}).Error
	}).Error
}
