package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
)

// Note: .agents/notes/implemented/architecture/2026-12-30-domain-migration.md
// Only domain-init requires DDL privileges. Version identifies the storage
// format, independently of any build or display version supplied at runtime.
const domainSchemaVersion = "1.0.0"

type domainOwner struct {
	ID             int    `gorm:"primaryKey;autoIncrement:false;check:id = 1"`
	Version        string `gorm:"not null"`
	Domain         string `gorm:"not null"`
	InstallationID string `gorm:"size:36;not null"`
	SeparateLog    bool   `gorm:"not null"`
}

var extraDomainTables = map[string][]any{}

// RegisterDomainTables lets the packages that own local receipts register
// their schemas at package initialization, without a model import cycle.
func RegisterDomainTables(name string, tables ...any) {
	extraDomainTables[name] = append(extraDomainTables[name], tables...)
}

func domainTables(name string) ([]any, error) {
	tables := []any{
		&domainOwner{}, &Site{}, &Setup{}, &Option{}, &User{}, &UserSession{}, &AuthFlow{},
		&TwoFA{}, &TwoFABackupCode{}, &PasskeyCredential{}, &LoginEncryptionKey{},
		&ExternalIdentityClaim{}, &UserOAuthBinding{}, &CustomOAuthProvider{}, &UserAccessToken{},
		&Channel{}, &Ability{}, &Model{}, &Vendor{}, &Token{}, &RiskRule{}, &RiskEvent{},
		&CasbinRule{}, &AuthzRole{}, &SystemTask{}, &SystemTaskLock{}, &PerfMetric{},
	}
	switch name {
	case domain.Platform:
		tables = append(tables, &OrganizationAudit{}, &ModelGroup{}, &ModelGroupModel{}, &ModelGroupChannel{}, &CPRGateway{}, &PrefillGroup{})
	case domain.Retail:
		tables = append(tables, &Redemption{}, &TopUp{}, &Invoice{}, &InvoiceFile{}, &ReferralRebate{}, &InvitationReward{},
			&GrowthEvent{}, &UserGrowth{}, &Checkin{}, &SubscriptionOrder{}, &UserSubscription{}, &SubscriptionPreConsumeRecord{}, &SubscriptionPlan{}, &WalletWriteReceipt{})
	case domain.Enterprise:
		tables = append(tables, &organizationDirectory{}, &Organization{}, &OrganizationMember{}, &organizationPrincipal{}, &OrganizationMemberGroup{}, &OrganizationAudit{}, &OrganizationWallet{}, &ModelGroup{}, &ModelGroupModel{}, &ModelGroupChannel{}, &OrganizationContract{}, &ContractGroup{}, &ContractModelOverride{}, &ContractPriceItem{}, &PriceRevision{}, &MemberUsagePeriod{}, &OrganizationCharge{}, &OrganizationLedger{}, &OrganizationLogDelivery{})
	default:
		return nil, errors.New("unsupported database owner")
	}
	if name != domain.Platform {
		tables = append(tables, &Task{}, &Midjourney{}, &QuotaData{}, &BatchUpdateReceipt{})
	}
	return append(tables, extraDomainTables[name]...), nil
}

func createDomainSchema(tx *gorm.DB, owner domainOwner) error {
	tables, err := domainTables(owner.Domain)
	if err != nil {
		return err
	}
	if !owner.SeparateLog {
		tables = append(tables, &AuditLog{}, &Log{})
	}
	if err = tx.Migrator().CreateTable(tables...); err != nil {
		return err
	}
	var guard string
	switch owner.Domain {
	case domain.Platform:
		guard = "role IN (10,100) AND quota=0 AND aff_quota=0 AND access_token IS NULL"
		if err = tx.Exec("ALTER TABLE tokens ADD CONSTRAINT no_platform_tokens CHECK (false)").Error; err != nil {
			return err
		}
	case domain.Retail:
		// Only ever reached by domain-init on empty databases. v1.0.0
		// stores retain their constrained default column for startup recovery.
		if err = tx.Exec("ALTER TABLE users DROP COLUMN role").Error; err != nil {
			return err
		}
		guard = "true"
	case domain.Enterprise:
		guard = "false"
		for _, sql := range []string{
			"CREATE SEQUENCE organization_principal_id_seq OWNED BY organization_principals.id",
			"ALTER TABLE organization_principals ALTER COLUMN id SET DEFAULT nextval('organization_principal_id_seq')",
			"ALTER TABLE organization_principals ADD CONSTRAINT enterprise_principals_only CHECK (organization_id>0 AND account_type='organization' AND role=1 AND auth_version>0)",
		} {
			if err = tx.Exec(sql).Error; err != nil {
				return err
			}
		}
	}
	if err = tx.Exec("ALTER TABLE users ADD CONSTRAINT users_domain_only CHECK ((account_type='personal' AND organization_id=0 AND " + guard + ") IS TRUE)").Error; err != nil {
		return err
	}
	if err = tx.Exec(`ALTER TABLE channels ADD CONSTRAINT no_upstream_keys CHECK (coalesce("key",'')='')`).Error; err != nil {
		return err
	}
	return tx.Create(&owner).Error
}

// Hold all initialization locks before issuing the first DDL statement.
// Inspect every user schema so an empty search_path cannot hide an old gateway.
func withEmptyDatabase(db *gorm.DB, create func(*gorm.DB) error) error {
	if db == nil {
		return create(nil)
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var locked, empty bool
		if err := tx.Raw(`SELECT pg_try_advisory_xact_lock(58841,1), cardinality(current_schemas(false))=1
 AND NOT EXISTS (SELECT FROM pg_namespace n WHERE n.nspname !~ '^pg_' AND n.nspname<>'information_schema'
 AND (EXISTS (SELECT FROM pg_class c WHERE c.relnamespace=n.oid)
 OR EXISTS (SELECT FROM pg_proc p WHERE p.pronamespace=n.oid)
 OR EXISTS (SELECT FROM pg_type t WHERE t.typnamespace=n.oid)))`).Row().Scan(&locked, &empty); err != nil {
			return err
		}
		if !locked {
			return errors.New("database initialization lock unavailable")
		}
		if !empty {
			return errors.New("domain-init requires an empty PostgreSQL database with one selected schema")
		}
		return create(tx)
	})
}

func storeName(db *gorm.DB) (string, error) {
	var name string
	err := db.Raw("SELECT current_database()").Row().Scan(&name)
	return name, err
}

func openDomainStores(name string) (primary, logs, directory *gorm.DB, err error) {
	if _, err = domainTables(name); err != nil {
		return
	}
	if name != domain.Enterprise && os.Getenv("ORG_SQL_DSN") != "" {
		err = errors.New("only enterprise may use ORG_SQL_DSN")
		return
	}
	seen := map[string]bool{}
	open := func(env string) (*gorm.DB, error) {
		db, e := openPostgres(env)
		if e != nil {
			return nil, e
		}
		key, e := storeName(db)
		if e == nil && seen[key] {
			e = errors.New("business, log and organization directory databases must have different names")
		}
		if e != nil {
			_ = closeDB(db)
			return nil, e
		}
		seen[key] = true
		pool, e := db.DB()
		if e != nil {
			return nil, e
		}
		if env == "LOG_SQL_DSN" {
			configureLogPool(pool)
		} else {
			configurePrimaryPool(pool)
		}
		return db, nil
	}
	defer func() {
		if err != nil {
			closeDomainStores(primary, logs, directory)
		}
	}()
	if primary, err = open("SQL_DSN"); err != nil {
		return
	}
	logs = primary
	if os.Getenv("LOG_SQL_DSN") != "" {
		if logs, err = open("LOG_SQL_DSN"); err != nil {
			return
		}
	}
	if name == domain.Enterprise {
		directory, err = open("ORG_SQL_DSN")
	}
	return
}

func closeDomainStores(primary, logs, directory *gorm.DB) {
	if directory != nil {
		_ = closeDB(directory)
	}
	if logs != nil && logs != primary {
		_ = closeDB(logs)
	}
	if primary != nil {
		_ = closeDB(primary)
	}
}

// CreateDomainDB refuses to import, adopt or upgrade pre-existing data.
// The primary commits last. An interrupted multi-store initialization cannot
// publish a usable primary before its directory and log store have committed.
func CreateDomainDB(name string) error {
	primary, logs, directory, err := openDomainStores(name)
	if err != nil {
		return err
	}
	defer closeDomainStores(primary, logs, directory)
	owner := domainOwner{ID: 1, Domain: name, Version: domainSchemaVersion, InstallationID: uuid.NewString(), SeparateLog: logs != primary}
	if logs == primary {
		logs = nil
	}
	return withEmptyDatabase(primary, func(tx *gorm.DB) error {
		return withEmptyDatabase(directory, func(profiles *gorm.DB) error {
			return withEmptyDatabase(logs, func(logTx *gorm.DB) error {
				return initializeDomain(tx, profiles, logTx, owner)
			})
		})
	})
}

func initializeDomain(tx, profiles, logs *gorm.DB, owner domainOwner) error {
	if err := createDomainSchema(tx, owner); err != nil {
		return err
	}
	if err := registerSystemSites(tx, os.Getenv("RETAIL_SITE_PATH")); err != nil {
		return err
	}
	if profiles != nil {
		if err := profiles.Migrator().CreateTable(&domainOwner{}, &organizationDirectory{}, &organizationUser{}); err != nil {
			return err
		}
		pair := organizationDirectory{ID: 1, Identifier: owner.InstallationID}
		if err := tx.Create(&pair).Error; err != nil {
			return err
		}
		if err := profiles.Create(&pair).Error; err != nil {
			return err
		}
		profileOwner := owner
		profileOwner.Domain += "-profiles"
		if err := profiles.Create(&profileOwner).Error; err != nil {
			return err
		}
	}
	if logs != nil {
		if err := logs.Migrator().CreateTable(&domainOwner{}, &AuditLog{}, &Log{}); err != nil {
			return err
		}
		logOwner := owner
		logOwner.Domain += "-log"
		return logs.Create(&logOwner).Error
	}
	return nil
}

func loadDomainOwner(db *gorm.DB) (domainOwner, error) {
	var o domainOwner
	err := db.Where("cardinality(current_schemas(false))=1").First(&o, 1).Error
	if err != nil || o.Version != domainSchemaVersion || o.InstallationID == "" {
		return domainOwner{}, errors.New("requires a PostgreSQL database initialized by domain-init for 1.0.0")
	}
	return o, nil
}

// A recognizable owner row alone does not make a partial restore usable.
// Validate the required tables without changing any of the stores.
func requireTables(db *gorm.DB, tables ...any) error {
	var names []string
	if err := db.Raw("SELECT relname FROM pg_class WHERE relnamespace=current_schema()::regnamespace AND relkind='r'").Scan(&names).Error; err != nil {
		return err
	}
	available := make(map[string]bool, len(names))
	for _, name := range names {
		available[name] = true
	}
	for _, table := range tables {
		st := gorm.Statement{DB: db}
		if err := st.Parse(table); err != nil {
			return err
		}
		if !available[st.Schema.Table] {
			return fmt.Errorf("incomplete domain database: missing %s", st.Schema.Table)
		}
	}
	return nil
}

func checkDirectory(primary, directory *gorm.DB, owner domainOwner) error {
	profileOwner, err := loadDomainOwner(directory)
	owner.Domain += "-profiles"
	if err != nil || profileOwner != owner {
		return errors.New("mismatched enterprise directory")
	}
	if err := requireTables(directory, &organizationDirectory{}, &organizationUser{}); err != nil {
		return err
	}
	for _, store := range []*gorm.DB{primary, directory} {
		var pair organizationDirectory
		if err := store.First(&pair, 1).Error; err != nil {
			return err
		}
		if pair.Identifier != owner.InstallationID {
			return errors.New("ORG_SQL_DSN belongs to a different installation")
		}
	}
	return verifyDirectoryProfiles(primary, directory)
}

var writerLock *pgx.Conn

func acquireWriterLock() error {
	if writerLock != nil {
		return errors.New("database writer is already initialized")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, os.Getenv("SQL_DSN"))
	if err != nil {
		return errors.New("cannot open database writer lock connection")
	}
	var ok bool
	if err = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(58841,1)").Scan(&ok); err != nil || !ok {
		_ = conn.Close(ctx)
		return errors.New("database writer lock unavailable")
	}
	writerLock = conn
	return nil
}

// MonitorDomainWriter shuts down a domain worker on loss of the session
// holding its PostgreSQL advisory lock. It never reacquires the lock in place.
func MonitorDomainWriter(ctx context.Context) error {
	conn := writerLock
	if conn == nil {
		return errors.New("database writer lock unavailable")
	}
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			probe, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Ping(probe)
			cancel()
			if err != nil && ctx.Err() == nil {
				return errors.New("lost database writer lock")
			}
		}
	}
}

func releaseWriterLock() {
	if writerLock != nil {
		_ = writerLock.Close(context.Background())
		writerLock = nil
	}
}

func checkLegacyStore(db *gorm.DB) error {
	var owned bool
	if err := db.Raw("SELECT to_regclass('domain_owners') IS NOT NULL").Row().Scan(&owned); err != nil {
		return err
	}
	if owned {
		return errors.New("cannot use domain data outside the matching service")
	}
	return nil
}

// InitDomainDB performs no DDL, implicit rebinding or cross-domain fallback.
func InitDomainDB(name string) (err error) {
	primary, logs, directory, err := openDomainStores(name)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			closeDomainStores(primary, logs, directory)
		}
	}()
	if err = acquireWriterLock(); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			releaseWriterLock()
		}
	}()
	owner, err := loadDomainOwner(primary)
	if err != nil {
		return err
	}
	if owner.Domain != name || owner.SeparateLog != (logs != primary) {
		return errors.New("wrong database owner or log configuration")
	}
	if logs != primary {
		marker, e := loadDomainOwner(logs)
		logOwner := owner
		logOwner.Domain += "-log"
		if e != nil || marker != logOwner {
			return errors.New("mismatched log database")
		}
	}
	tables, err := domainTables(name)
	if err != nil {
		return err
	}
	if err = requireTables(primary, tables...); err != nil {
		return err
	}
	if err = requireTables(logs, &AuditLog{}, &Log{}); err != nil {
		return err
	}
	if err = ensureUserQuotaColumns(primary); err != nil {
		return err
	}
	var retail Site
	if err = primary.Where("system_key = ?", SiteRetail).Take(&retail).Error; err != nil {
		return err
	}
	key, err := NormalizeSitePath(string(retail.PathKey))
	if err != nil || key != string(retail.PathKey) || retail.Kind != SiteRetail {
		return ErrSitePathConflict
	}
	if env := strings.TrimSpace(os.Getenv("RETAIL_SITE_PATH")); env != "" {
		if expected, e := NormalizeSitePath(env); e != nil || expected != key {
			return ErrSitePathConflict
		}
	}
	if directory != nil {
		if err = checkDirectory(primary, directory, owner); err != nil {
			return fmt.Errorf("verify enterprise pair: %w", err)
		}
		if err = verifyOrganizationAccounts(primary); err != nil {
			return err
		}
	}
	if err = disableRetiredChannels(primary); err != nil {
		return err
	}
	if err = cleanRetiredSettings(primary, &User{}); err != nil {
		return err
	}
	if directory != nil {
		if err = cleanRetiredSettings(directory, &organizationUser{}); err != nil {
			return err
		}
	}
	DB, LOG_DB, organizationDB = primary, logs, directory
	organizationDisabled = directory == nil
	if directory != nil {
		if err = removeUnusedOrganizationProfiles(); err != nil {
			DB, LOG_DB, organizationDB = nil, nil, nil
			return err
		}
	}
	common.SetRetailSitePath(key)
	return nil
}

// Keep original rows for inspection and retain all existing task holds.
// This upgrade runs under the domain writer lock, requires no DDL and can
// be repeated on an empty schema or after a partially completed upgrade.
func disableRetiredChannels(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var channels []Channel
		return tx.Select("id", "type", "setting", "settings").FindInBatches(&channels, 256, func(batch *gorm.DB, _ int) error {
			var ids []int
			for i := range channels {
				if channels[i].HasRetiredBindings() {
					ids = append(ids, channels[i].Id)
				}
			}
			if len(ids) == 0 {
				return nil
			}
			if err := batch.Model(&Channel{}).Where("id IN ? AND status <> ?", ids, common.ChannelStatusManuallyDisabled).UpdateColumn("status", common.ChannelStatusManuallyDisabled).Error; err != nil {
				return err
			}
			return batch.Model(&Ability{}).Where("channel_id IN ? AND enabled = ?", ids, true).UpdateColumn("enabled", false).Error
		}).Error
	})
}
