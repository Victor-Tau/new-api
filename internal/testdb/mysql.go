package testdb

import (
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"

	driver "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// MatrixEnabled requires an explicit opt-in outside GitHub Actions.
// Each fixture still checks its own database name and loopback connection.
func MatrixEnabled() bool {
	return os.Getenv("GITHUB_ACTIONS") == "true" || os.Getenv("TEST_LOCAL_MATRIX") == "1"
}

// The disposable service permits creating a new database for every fixture. Neither
// the default database nor a database supplied by the application is dropped.
func mysqlSchema(dsn string) (string, func() error, error) {
	u, err := url.Parse(dsn)
	if err != nil || !MatrixEnabled() || u.Path != "/newapi_test" {
		return "", nil, errors.New("TEST_MYSQL_DSN requires an isolated newapi_test database in CI or TEST_LOCAL_MATRIX=1")
	}
	admin, err := connectMySQL(dsn)
	if err != nil {
		return "", nil, err
	}
	pool, err := admin.DB()
	if err != nil {
		return "", nil, err
	}
	name := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := admin.Exec("CREATE DATABASE " + name + " CHARACTER SET utf8mb4 COLLATE utf8mb4_bin").Error; err != nil {
		pool.Close()
		return "", nil, err
	}
	u.Path = "/" + name
	return u.String(), func() error {
		defer pool.Close()
		return admin.Exec("DROP DATABASE " + name).Error
	}, nil
}

func connectMySQL(dsn string) (*gorm.DB, error) {
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme != "mysql" || u.User == nil || (u.Hostname() != "127.0.0.1" && u.Hostname() != "::1") || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("expected a disposable MySQL loopback service without connection options")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 || port == 3000 {
		return nil, errors.New("expected an explicit MySQL service port")
	}
	cfg := driver.NewConfig()
	cfg.User = u.User.Username()
	cfg.Passwd, _ = u.User.Password()
	cfg.Net, cfg.Addr, cfg.DBName = "tcp", u.Host, strings.TrimPrefix(u.Path, "/")
	cfg.ParseTime = true
	cfg.Collation = "utf8mb4_bin"
	// commonGroupCol and commonKeyCol use standard SQL double quotes.
	cfg.Params = map[string]string{"sql_mode": "'ANSI_QUOTES,STRICT_TRANS_TABLES,ONLY_FULL_GROUP_BY,NO_ENGINE_SUBSTITUTION'"}
	return gorm.Open(mysql.Open(cfg.FormatDSN()), &gorm.Config{Logger: logger.Discard})
}
