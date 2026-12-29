// Package testdb isolates each fixture in its own schema or database. Never fall
// back to the application's SQL_DSN, even for tests that restart the app.
package testdb

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func schemaDSN() (string, func() error, error) {
	if os.Getenv("TEST_SQLITE") == "1" {
		dir, err := os.MkdirTemp("", "newapi-test-")
		if err != nil {
			return "", nil, err
		}
		return "file:" + filepath.Join(dir, "test.db") + "?_pragma=busy_timeout(5000)&_txlock=immediate", func() error { return os.RemoveAll(dir) }, nil
	}
	if dsn := os.Getenv("TEST_MYSQL_DSN"); dsn != "" {
		return mysqlSchema(dsn)
	}
	u, err := url.Parse(os.Getenv("TEST_POSTGRES_DSN"))
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") ||
		(u.Hostname() != "127.0.0.1" && u.Hostname() != "::1") ||
		!strings.HasSuffix(u.Path, "_test") {
		return "", nil, errors.New("TEST_POSTGRES_DSN must point to a disposable loopback PostgreSQL database ending in _test")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) > 0 && (len(q) != 1 || !q.Has("sslmode")) {
		return "", nil, errors.New("only sslmode is supported in TEST_POSTGRES_DSN")
	}
	admin, err := connect(u.String())
	if err != nil {
		return "", nil, err
	}
	pool, err := admin.DB()
	if err != nil {
		return "", nil, err
	}
	name := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := admin.Exec("CREATE SCHEMA " + name).Error; err != nil {
		pool.Close()
		return "", nil, err
	}
	q.Set("search_path", name)
	u.RawQuery = q.Encode()
	return u.String(), func() error {
		defer pool.Close()
		return admin.Exec("DROP SCHEMA " + name + " CASCADE").Error
	}, nil
}

// DSN supports fixtures that reopen the same schema through application
// startup. Close those connections before the fixture is cleaned up.
func DSN(t testing.TB) string {
	t.Helper()
	dsn, cleanup, err := schemaDSN()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	return dsn
}

func connect(dsn string) (*gorm.DB, error) {
	if strings.HasPrefix(dsn, "mysql://") {
		return connectMySQL(dsn)
	}
	if strings.HasPrefix(dsn, "file:") {
		return gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Discard})
	}
	return gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Discard})
}

func Open(t testing.TB) *gorm.DB {
	t.Helper()
	db, err := connect(DSN(t))
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	return db
}

// OpenSuite is for package-level TestMain fixtures without a testing.TB.
func OpenSuite() (*gorm.DB, func(), error) {
	dsn, cleanup, err := schemaDSN()
	if err != nil {
		return nil, nil, err
	}
	db, err := connect(dsn)
	if err != nil {
		return nil, nil, errors.Join(err, cleanup())
	}
	pool, err := db.DB()
	if err != nil {
		return nil, nil, errors.Join(err, cleanup())
	}
	return db, func() {
		if err := errors.Join(pool.Close(), cleanup()); err != nil {
			panic(err)
		}
	}, nil
}
