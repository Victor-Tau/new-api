package model

import (
	"database/sql"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const (
	commonGroupCol = `"group"`
	commonKeyCol   = `"key"`
)

// jsonScanBytes 归一化 json 列的驱动返回值:不同驱动/协议模式下同一列可能
// 以 []byte 或 string 返回,静默丢弃 string 会导致字段被清零而不报错。
func jsonScanBytes(value any) []byte {
	switch v := value.(type) {
	case []byte:
		return v
	case string:
		return []byte(v)
	default:
		return nil
	}
}

var DB *gorm.DB

var LOG_DB *gorm.DB

func createRootAccountIfNeed() error {
	var user User
	//if user.Status != common.UserStatusEnabled {
	if err := DB.First(&user).Error; err != nil {
		common.SysLog(common.LogText("no user exists, create a root user for you: username is root, password is 123456"))
		hashedPassword, err := common.Password2Hash("123456")
		if err != nil {
			return err
		}
		rootUser := User{
			Username:    "root",
			Password:    hashedPassword,
			Role:        common.RoleRootUser,
			Status:      common.UserStatusEnabled,
			DisplayName: "Root User",
			AccessToken: nil,
			Quota:       100000000,
		}
		DB.Create(&rootUser)
	}
	return nil
}

func CheckSetup() {
	setup := GetSetup()
	if setup == nil {
		// No setup record exists, check if we have a root user
		if RootUserExists() {
			common.SysLog(common.LogText("system is not initialized, but root user exists"))
			// Create setup record
			newSetup := Setup{
				Version:       common.Version,
				InitializedAt: time.Now().Unix(),
			}
			err := DB.Create(&newSetup).Error
			if err != nil {
				common.SysLog(common.LogText("failed to create setup record: %s", err.Error()))
			}
			constant.Setup = true
		} else {
			common.SysLog(common.LogText("system is not initialized and no root user exists"))
			constant.Setup = false
		}
	} else {
		// Setup record exists, system is initialized
		common.SysLog(common.LogText("system is already initialized at: %s", time.Unix(setup.InitializedAt, 0).String()))
		constant.Setup = true
	}
}

func openPostgres(envName string) (*gorm.DB, error) {
	dsn := strings.TrimSpace(os.Getenv(envName))
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") ||
		!strings.HasPrefix(dsn, u.Scheme+"://") || (u.Host == "" && u.Path == "" && u.RawQuery == "") {
		return nil, fmt.Errorf("%s must be a PostgreSQL URL (postgres:// or postgresql://)", envName)
	}
	common.SysLog(common.LogText("using PostgreSQL as database"))
	// Avoid named prepared statements on transaction-pooling proxies.
	return OpenDatabase(postgresMigrationDialector{postgres.Dialector{Config: &postgres.Config{
		DSN: dsn, PreferSimpleProtocol: true,
	}}})
}

func InitDB() error {
	if err := OpenPrimaryDatabase(); err != nil {
		return err
	}
	if err := checkLegacyStore(DB); err != nil {
		_ = closeDB(DB)
		return err
	}
	return MigratePrimaryDatabase()
}

// MigratePrimaryDatabase applies the same startup migrations when the caller
// already owns an isolated connection. The server always uses openPostgres.
func MigratePrimaryDatabase() error {
	common.SysLog(common.LogText("database migration started"))
	return migrateDB()
}

// OpenPrimaryDatabase initializes the PostgreSQL pool without running migrations.
func OpenPrimaryDatabase() error {
	db, err := openPostgres("SQL_DSN")
	if err != nil {
		return err
	}

	if common.DebugEnabled {
		db = db.Debug()
	}
	if err := ensureUserQuotaColumns(db); err != nil {
		_ = closeDB(db)
		return err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	configurePrimaryPool(sqlDB)
	DB = db
	return nil
}

func configurePrimaryPool(sqlDB *sql.DB) {
	sqlDB.SetMaxIdleConns(common.GetEnvOrDefault("SQL_MAX_IDLE_CONNS", 100))
	sqlDB.SetMaxOpenConns(common.GetEnvOrDefault("SQL_MAX_OPEN_CONNS", 1000))
	sqlDB.SetConnMaxLifetime(time.Second * time.Duration(common.GetEnvOrDefault("SQL_MAX_LIFETIME", 60)))
}

// Only a separate log DSN owns a pool. Unspecified limits inherit each
// primary setting individually, including explicit zero values.
func configureLogPool(pool *sql.DB) {
	pool.SetMaxOpenConns(common.GetEnvOrDefault("LOG_SQL_MAX_OPEN_CONNS", common.GetEnvOrDefault("SQL_MAX_OPEN_CONNS", 1000)))
	pool.SetMaxIdleConns(common.GetEnvOrDefault("LOG_SQL_MAX_IDLE_CONNS", common.GetEnvOrDefault("SQL_MAX_IDLE_CONNS", 100)))
	lifetime := common.GetEnvOrDefault("LOG_SQL_MAX_LIFETIME", common.GetEnvOrDefault("SQL_MAX_LIFETIME", 60))
	pool.SetConnMaxLifetime(time.Second * time.Duration(lifetime))
}

func InitLogDB() error {
	if os.Getenv("LOG_SQL_DSN") == "" {
		LOG_DB = DB
		return MigrateAuditLogs()
	}
	db, err := openPostgres("LOG_SQL_DSN")
	if err != nil {
		return err
	}
	if common.DebugEnabled {
		db = db.Debug()
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	if err := checkLegacyStore(db); err != nil {
		_ = closeDB(db)
		return err
	}
	configureLogPool(sqlDB)
	LOG_DB = db
	common.SysLog(common.LogText("database migration started"))
	return migrateLOGDB()
}

var userQuotaColumns = []string{"quota", "used_quota", "aff_quota", "aff_history"}

// ensureUserQuotaColumns rejects a legacy 32-bit wallet schema before any
// migrations run. The 64-bit-only build intentionally does not auto-upgrade
// an existing wallet; operators must migrate it explicitly before starting.
func ensureUserQuotaColumns(db *gorm.DB) error {
	if common.GetEnvOrDefaultBool("SKIP_64BIT_QUOTA_SCHEMA_CHECK", false) {
		common.SysLog(common.LogText("SKIP_64BIT_QUOTA_SCHEMA_CHECK=true; skipping user quota schema check"))
		return nil
	}
	if db == nil {
		return nil
	}
	if !db.Migrator().HasTable(&User{}) {
		return nil
	}
	columnTypes, err := db.Migrator().ColumnTypes(&User{})
	if err != nil {
		return fmt.Errorf("failed to inspect users schema: %w", err)
	}
	for _, expected := range userQuotaColumns {
		for _, actual := range columnTypes {
			if !strings.EqualFold(actual.Name(), expected) {
				continue
			}
			dataType := actual.DatabaseTypeName()
			if !strings.EqualFold(dataType, "bigint") && !strings.EqualFold(dataType, "int8") {
				return fmt.Errorf("users.%s uses %s; 32-bit is not supported", expected, dataType)
			}
		}
	}
	return nil
}

func migrateDB() error {
	if err := migrateTokenKeyUniqueness(DB); err != nil {
		return err
	}
	if err := migratePrefillGroupUniqueness(DB); err != nil {
		return err
	}
	// Legacy ALTER COLUMN and catalog inspection are PostgreSQL-specific.
	// SQLite and MySQL test databases reconcile these columns via AutoMigrate.
	if DB.Dialector.Name() == "postgres" {
		migrateSubscriptionPlanPriceAmount()
		if err := migrateTokenModelLimitsToText(); err != nil {
			return err
		}
	}
	if err := migrateOptionPrimaryKey(DB); err != nil {
		common.SysError(common.LogText("failed to migrate options primary key: %s", err.Error()))
	}

	if err := migrateUserIdentities(DB); err != nil {
		return fmt.Errorf("migrate user identities: %w", err)
	}
	err := DB.AutoMigrate(
		&Channel{},
		&CPRGateway{},
		&RiskRule{},
		&RiskEvent{},
		&Token{},
		&UserSession{},
		&AuthFlow{},
		&ExternalIdentityClaim{},
		&PasskeyCredential{},
		&Option{},
		&LoginEncryptionKey{},
		&Redemption{},
		&Ability{},
		&Log{},
		&Midjourney{},
		&TopUp{},
		&Invoice{},
		&InvoiceFile{},
		&ReferralRebate{},
		&InvitationReward{},
		&GrowthEvent{},
		&UserGrowth{},
		&QuotaData{},
		&BatchUpdateReceipt{},
		&Task{},
		&TaskPlugin{},
		&Model{},
		&Vendor{},
		&PrefillGroup{},
		&Setup{},
		&TwoFA{},
		&TwoFABackupCode{},
		&Checkin{},
		&SubscriptionOrder{},
		&UserSubscription{},
		&SubscriptionPreConsumeRecord{},
		&CustomOAuthProvider{},
		&UserOAuthBinding{},
		&PerfMetric{},
		&SystemTask{},
		&SystemTaskLock{},
		&CasbinRule{},
		&AuthzRole{},
		&UserAccessToken{},
	)
	if err != nil {
		return err
	}
	if err := migrateSites(DB, os.Getenv("RETAIL_SITE_PATH")); err != nil {
		return fmt.Errorf("initialize site registry: %w", err)
	}
	if err := migrateSiteBindings(DB); err != nil {
		return err
	}
	if common.WalletWriteReceipts {
		if err := DB.AutoMigrate(&WalletWriteReceipt{}); err != nil {
			return err
		}
	}
	if err := cancelInvitationRewardsForDeletedInvitees(DB); err != nil {
		return fmt.Errorf("cancel pending invitation rewards for deleted invitees: %w", err)
	}
	if err := migrateUserVIPLevels(); err != nil {
		return err
	}
	if err := InitializeUserAuthVersions(); err != nil {
		return err
	}
	if err := EnsureLegacyAccessTokenRetireAt(common.GetTimestamp()); err != nil {
		return fmt.Errorf("initialize legacy access token deadline: %w", err)
	}
	if err := InitializeExternalIdentityClaims(); err != nil {
		return err
	}
	return DB.AutoMigrate(&SubscriptionPlan{})
}

func migrateLOGDB() error {
	if err := MigrateAuditLogs(); err != nil {
		return err
	}
	return LOG_DB.AutoMigrate(&Log{})
}

// migrateTokenModelLimitsToText migrates model_limits column from varchar(1024) to text
// This is safe to run multiple times - it checks the column type first
func migrateTokenModelLimitsToText() error {
	tableName := "tokens"
	columnName := "model_limits"

	if !DB.Migrator().HasTable(tableName) {
		return nil
	}

	if !DB.Migrator().HasColumn(&Token{}, columnName) {
		return nil
	}

	var dataType string
	if err := DB.Raw(`SELECT data_type FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`,
		tableName, columnName).Scan(&dataType).Error; err != nil {
		common.SysLog(common.LogText("Warning: failed to query metadata for %s.%s: %v", tableName, columnName, err))
	} else if dataType == "text" {
		return nil
	}
	alterSQL := fmt.Sprintf(`ALTER TABLE %s ALTER COLUMN %s TYPE text`, tableName, columnName)
	if err := DB.Exec(alterSQL).Error; err != nil {
		return fmt.Errorf("failed to migrate %s.%s to text: %w", tableName, columnName, err)
	}
	common.SysLog(common.LogText("Successfully migrated %s.%s to text", tableName, columnName))
	return nil
}

// migrateSubscriptionPlanPriceAmount migrates price_amount column from float/double to decimal(10,6)
// This is safe to run multiple times - it checks the column type first
func migrateSubscriptionPlanPriceAmount() {
	tableName := "subscription_plans"
	columnName := "price_amount"

	// Check if table exists first
	if !DB.Migrator().HasTable(tableName) {
		return
	}

	// Check if column exists
	if !DB.Migrator().HasColumn(&SubscriptionPlan{}, columnName) {
		return
	}

	var dataType string
	if err := DB.Raw(`SELECT data_type FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`,
		tableName, columnName).Scan(&dataType).Error; err != nil {
		common.SysLog(common.LogText("Warning: failed to query metadata for %s.%s: %v", tableName, columnName, err))
	} else if dataType == "numeric" {
		return // Already decimal/numeric
	}
	alterSQL := fmt.Sprintf(`ALTER TABLE %s ALTER COLUMN %s TYPE decimal(10,6) USING %s::decimal(10,6)`,
		tableName, columnName, columnName)
	if err := DB.Exec(alterSQL).Error; err != nil {
		common.SysLog(common.LogText("Warning: failed to migrate %s.%s to decimal: %v", tableName, columnName, err))
	} else {
		common.SysLog(common.LogText("Successfully migrated %s.%s to decimal(10,6)", tableName, columnName))
	}
}

func closeDB(db *gorm.DB) error {
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	err = sqlDB.Close()
	return err
}

func CloseDB() error {
	defer releaseWriterLock()
	if organizationDB != nil {
		err := closeDB(organizationDB)
		organizationDB, stagedOrganizationUsers = nil, nil
		if err != nil {
			return err
		}
	}
	organizationDisabled = false
	if LOG_DB != DB {
		err := closeDB(LOG_DB)
		if err != nil {
			return err
		}
	}
	return closeDB(DB)
}

var (
	lastPingTime time.Time
	pingMutex    sync.Mutex
)

func PingDB() error {
	pingMutex.Lock()
	defer pingMutex.Unlock()

	if time.Since(lastPingTime) < time.Second*10 {
		return nil
	}

	sqlDB, err := DB.DB()
	if err != nil {
		log.Print(common.LogText("Error getting sql.DB from GORM: %v", err))
		return protectDatabaseError(err)
	}

	err = sqlDB.Ping()
	if err != nil {
		log.Print(common.LogText("Error pinging DB: %v", err))
		return protectDatabaseError(err)
	}

	lastPingTime = time.Now()
	common.SysLog(common.LogText("Database pinged successfully"))
	return nil
}
