package model

import (
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

// Note: .agents/notes/implemented/architecture/2026-12-29-site-cutover.md
// CI copies this file to both release trees. Only startup APIs and SQL are
// shared so each release creates and reopens its own schema.
func TestSiteReleaseUpgradePostgres(t *testing.T) {
	phase := os.Getenv("TEST_SITE_RELEASE_PHASE")
	if phase == "" {
		t.Skip("requires the isolated cross-release PostgreSQL job")
	}
	require.Equal(t, "true", os.Getenv("GITHUB_ACTIONS"))
	require.Contains(t, []string{"seed", "upgrade", "recover", "retry"}, phase)
	dsn := os.Getenv("TEST_SITE_RELEASE_DSN")
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") ||
		(u.Hostname() != "127.0.0.1" && u.Hostname() != "::1") ||
		(u.Path != "/site_upgrade_test" && u.Path != "/site_account_upgrade_test") ||
		u.Fragment != "" || (u.RawQuery != "" && u.RawQuery != "sslmode=disable") {
		t.Fatal("TEST_SITE_RELEASE_DSN must select a dedicated loopback site upgrade database")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 || port == 3000 {
		t.Fatal("the test database requires an explicit service port")
	}

	t.Setenv("SQL_DSN", dsn)
	t.Setenv("LOG_SQL_DSN", "")
	t.Setenv("REDIS_CONN_STRING", "")
	t.Setenv("RETAIL_SITE_PATH", "retail")
	t.Setenv("SKIP_64BIT_QUOTA_SCHEMA_CHECK", "false")
	previousDB, previousLogs := DB, LOG_DB
	previousRedis, previousOptions := common.RedisEnabled, common.OptionMap
	common.RedisEnabled, common.OptionMap = false, map[string]string{}
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogs
		common.RedisEnabled, common.OptionMap = previousRedis, previousOptions
	})

	t.Run(phase, func(t *testing.T) {
		for boot := range 2 {
			func() {
				require.NoError(t, InitDB())
				require.NoError(t, InitLogDB())
				defer func() { require.NoError(t, CloseDB()) }()
				require.Equal(t, "postgres", DB.Dialector.Name())
				var database, version string
				require.NoError(t, DB.Raw("SELECT current_database(), version()").Row().Scan(&database, &version))
				require.Equal(t, u.Path, "/"+database)
				t.Logf("%s %s startup %d on %s", database, phase, boot+1, version)
				if database == "site_account_upgrade_test" {
					checkAccountReleaseRows(t, phase, boot)
				} else {
					if phase == "seed" {
						require.False(t, DB.Migrator().HasTable("sites"))
						require.False(t, DB.Migrator().HasColumn("users", "account_type"))
						if boot == 0 {
							seedSiteReleaseRows(t)
						}
					}
					verifySiteReleaseRows(t, phase != "seed")
				}
				if phase == "recover" && boot == 0 {
					// The new version has not served traffic. The old application
					// must still be able to write a personal user, credential and task.
					var id int
					require.NoError(t, DB.Raw("INSERT INTO users(username,password,aff_code) VALUES ('recovery-user','','recover') RETURNING id").Row().Scan(&id))
					require.NoError(t, DB.Exec(`INSERT INTO tokens (user_id,"key") VALUES (?, 'recovery-key')`, id).Error)
					require.NoError(t, DB.Exec("INSERT INTO tasks (task_id,user_id) VALUES ('recovery-task',?)", id).Error)
				}
				if phase == "recover" || phase == "retry" {
					var total int
					require.NoError(t, DB.Raw(`SELECT count(*) FROM users u JOIN tasks j ON u.id=j.user_id JOIN tokens k ON u.id=k.user_id
       WHERE u.username='recovery-user' AND u.organization_id=0 AND j.task_id='recovery-task' AND k."key"='recovery-key'`).Row().Scan(&total))
					require.Equal(t, 1, total)
				}
			}()
		}
	})
}

func checkAccountReleaseRows(t *testing.T, phase string, boot int) {
	t.Helper()
	count := func(expected int, query string) {
		t.Helper()
		var actual int
		require.NoError(t, DB.Raw(query).Row().Scan(&actual))
		require.Equal(t, expected, actual, query)
	}
	const globalUsername = `SELECT count(*) FROM pg_index WHERE indrelid='users'::regclass
		AND indisunique AND indnatts=1 AND pg_get_indexdef(indexrelid,1,true)='username'`
	if phase == "seed" {
		require.False(t, DB.Migrator().HasColumn("users", "organization_id"))
		count(1, globalUsername)
		if boot == 0 {
			var orgID int
			require.NoError(t, DB.Raw("INSERT INTO organizations (name,status) VALUES ('Existing','active') RETURNING id").Row().Scan(&orgID))
			require.NoError(t, DB.Exec("INSERT INTO sites(kind,path_key,organization_id,status) VALUES ('organization',?,?,'active')", []byte("existing"), orgID).Error)
			require.NoError(t, DB.Exec("INSERT INTO organization_wallets(organization_id) VALUES (?)", orgID).Error)
			require.NoError(t, DB.Exec(`INSERT INTO users(username,password,account_type,email,status) VALUES
				('consumer','','personal','personal@example.com',?),
				('owner','','organization','owner@example.com',?),
				('employee','','organization','employee@example.com',?)`,
				common.UserStatusEnabled, common.UserStatusEnabled, common.UserStatusDisabled).Error)
			require.NoError(t, DB.Exec(`INSERT INTO organization_members(organization_id,user_id,status)
				SELECT ?,id,CASE WHEN username='owner' THEN 'active' ELSE 'pending' END FROM users WHERE account_type='organization'`, orgID).Error)
			require.NoError(t, DB.Exec(`UPDATE organizations SET admin_member_id=(
				SELECT m.id FROM organization_members m JOIN users u ON m.user_id=u.id WHERE u.username='owner') WHERE id=?`, orgID).Error)
		}
	}
	count(1, "SELECT count(*) FROM users WHERE account_type='personal' AND username='consumer' AND email='personal@example.com'")
	count(2, `SELECT count(*) FROM organization_members m JOIN users u ON u.id=m.user_id JOIN organizations o ON o.id=m.organization_id
		WHERE u.account_type='organization' AND o.name='Existing' AND
		((m.id=o.admin_member_id AND u.username='owner' AND m.status='active') OR
		(m.id<>o.admin_member_id AND u.username='employee' AND m.status='pending'))`)
	if phase == "seed" {
		return
	}
	count(1, "SELECT count(*) FROM users WHERE username='consumer' AND organization_id=0")
	count(2, `SELECT count(*) FROM organization_members m JOIN users u ON u.id=m.user_id
		WHERE u.username IN ('owner','employee') AND u.organization_id=m.organization_id AND u.organization_id>0`)
	if phase == "recover" && boot == 0 {
		// v0.6.1 records ownership only in organization_members.
		require.NoError(t, DB.Exec(`WITH added AS (
			INSERT INTO users(username,password,account_type,status) VALUES ('new-employee','','organization',?) RETURNING id)
			INSERT INTO organization_members(organization_id,user_id,status)
			SELECT o.id,added.id,'pending' FROM organizations o CROSS JOIN added WHERE o.name='Existing'`, common.UserStatusDisabled).Error)
	}
	if phase == "recover" || phase == "retry" {
		count(1, `SELECT count(*) FROM organization_members m JOIN users u ON u.id=m.user_id
			WHERE u.username='new-employee' AND u.account_type='organization' AND m.status='pending'`)
	}
	if phase == "upgrade" || phase == "retry" {
		count(0, `SELECT count(*) FROM organization_members m JOIN users u ON u.id=m.user_id
			WHERE u.organization_id IS DISTINCT FROM m.organization_id`)
		count(0, globalUsername)
		count(1, `SELECT count(*) FROM pg_index WHERE indrelid='users'::regclass AND indexrelid=to_regclass('idx_users_org_username')
			AND indisvalid AND indisunique AND indpred IS NULL AND indnatts=2
			AND pg_get_indexdef(indexrelid,1,true)='organization_id' AND pg_get_indexdef(indexrelid,2,true)='username'`)
	}
}

func seedSiteReleaseRows(t *testing.T) {
	t.Helper()
	var userID int
	require.NoError(t, DB.Raw(`INSERT INTO users
		(username, password, role, status, quota, used_quota, request_count, "group", vip_level, email, aff_code)
		VALUES ('site-release-user','',?,?,123456,678,90,'VIP2-edu',2,'release@example.edu','release')
		RETURNING id`, common.RoleRootUser, common.UserStatusEnabled).Row().Scan(&userID))
	for _, group := range []string{"", "auto", "VIP2-edu"} {
		auto := ""
		if group == "auto" {
			auto = `["VIP2-edu","VIP0"]`
		}
		require.NoError(t, DB.Exec(`INSERT INTO tokens
			(user_id,"key","group",auto_groups,cross_group_retry,status,remain_quota,used_quota)
			VALUES (?,?,?,?,?,?,1024,41)`, userID, "release-"+group, group, auto, group == "auto", common.TokenStatusEnabled).Error)
	}
	require.NoError(t, DB.Exec(`INSERT INTO tasks (task_id,user_id,quota,status)
		VALUES ('release-task',?,121,'SUCCESS')`, userID).Error)
	require.NoError(t, DB.Exec(`INSERT INTO user_sessions
		(sid,user_id,user_auth_version,status,refresh_hash,login_method,last_active_at,expires_at)
		VALUES ('release-session',?,1,'active',?,'password',100,4102444800)`, userID, strings.Repeat("a", 64)).Error)
	require.NoError(t, DB.Exec(`INSERT INTO auth_flows (token_hash,purpose,user_id,expires_at)
		VALUES (?,'oauth',?,?)`, strings.Repeat("b", 64), userID, time.Now().UTC().Add(time.Hour)).Error)
	require.NoError(t, DB.Exec(`INSERT INTO user_subscriptions (user_id,plan_id,amount_total,amount_used,status)
		VALUES (?,4,1000,450,'active')`, userID).Error)
	require.NoError(t, DB.Exec(`INSERT INTO top_ups (user_id,trade_no,payment_method,payment_provider,status,stripe_paid_cents,stripe_payment_intent)
		VALUES (?,'site-release-payment','stripe','stripe','success',80000,'pi_site_release')`, userID).Error)
	require.NoError(t, DB.Exec(`INSERT INTO invoices (user_id,amount_cents,title_type,title,status,has_pdf)
		VALUES (?,50000,'personal','Sample','pending',false)`, userID).Error)
	require.NoError(t, LOG_DB.Exec(`INSERT INTO logs (user_id,request_id,type,quota)
		VALUES (?,'site-release-request',2,13)`, userID).Error)
	require.NoError(t, LOG_DB.Exec(`INSERT INTO audit_logs (event_id,user_id,actor_role)
		VALUES ('site-release-audit',?,?)`, userID, common.RoleRootUser).Error)
}

func verifySiteReleaseRows(t *testing.T, upgraded bool) {
	t.Helper()
	var userID int
	require.NoError(t, DB.Raw(`SELECT id FROM users
		WHERE username='site-release-user' AND role=? AND status=? AND quota=123456 AND used_quota=678
		AND request_count=90 AND "group"='VIP2-edu' AND vip_level=2 AND email='release@example.edu'`,
		common.RoleRootUser, common.UserStatusEnabled).Row().Scan(&userID))
	count := func(expected int64, statement string, args ...any) {
		t.Helper()
		var actual int64
		require.NoError(t, DB.Raw(statement, args...).Row().Scan(&actual))
		require.Equal(t, expected, actual, statement)
	}
	count(3, `SELECT count(*) FROM tokens WHERE user_id=? AND remain_quota=1024 AND used_quota=41
		AND "key"='release-'||"group" AND "group" IN ('','auto','VIP2-edu') AND cross_group_retry=("group"='auto')`, userID)
	count(1, `SELECT count(*) FROM tokens WHERE user_id=? AND "group"='auto' AND auto_groups=?`, userID, `["VIP2-edu","VIP0"]`)
	count(1, "SELECT count(*) FROM user_subscriptions WHERE user_id=? AND plan_id=4 AND amount_total=1000 AND amount_used=450 AND status='active'", userID)
	count(1, "SELECT count(*) FROM top_ups WHERE user_id=? AND stripe_payment_intent='pi_site_release' AND stripe_paid_cents=80000 AND status='success'", userID)
	count(1, "SELECT count(*) FROM invoices WHERE user_id=? AND amount_cents=50000 AND status='pending'", userID)
	count(1, "SELECT count(*) FROM logs WHERE user_id=? AND request_id='site-release-request' AND quota=13", userID)
	count(1, "SELECT count(*) FROM audit_logs WHERE user_id=? AND event_id='site-release-audit' AND actor_role=?", userID, common.RoleRootUser)
	if !upgraded {
		count(1, "SELECT count(*) FROM user_sessions WHERE sid='release-session' AND status='active'")
		count(1, "SELECT count(*) FROM auth_flows WHERE user_id=? AND consumed_at IS NULL", userID)
		count(1, "SELECT count(*) FROM tasks WHERE user_id=? AND task_id='release-task' AND quota=121", userID)
		return
	}
	count(2, "SELECT count(*) FROM sites")
	for _, kind := range []string{"retail", "platform"} {
		count(1, "SELECT count(*) FROM sites WHERE kind=? AND system_key=? AND path_key=? AND status='active'", kind, kind, []byte(kind))
	}
	count(0, "SELECT count(*) FROM organizations")
	count(0, "SELECT count(*) FROM organization_wallets")
	count(0, "SELECT count(*) FROM organization_members")
	count(1, "SELECT count(*) FROM users WHERE id=? AND account_type='personal'", userID)
	count(3, `SELECT count(*) FROM tokens t JOIN sites s ON t.site_id=s.id
		WHERE s.kind='retail' AND t.user_id=? AND t.organization_id=0 AND t.member_id=0 AND t.reserved_quota=0`, userID)
	count(1, `SELECT count(*) FROM tasks t JOIN sites s ON t.site_id=s.id
		WHERE s.kind='retail' AND t.user_id=? AND t.task_id='release-task' AND t.quota=121 AND t.organization_id=0 AND t.member_id=0`, userID)
	count(1, "SELECT count(*) FROM user_sessions WHERE sid='release-session' AND status='revoked' AND revoked_reason='site_cutover'")
	count(1, "SELECT count(*) FROM auth_flows WHERE user_id=? AND consumed_at IS NOT NULL", userID)
	count(1, "SELECT count(*) FROM logs WHERE request_id='site-release-request' AND organization_event_id IS NULL")
	for _, index := range []string{"idx_sites_path_key", "idx_org_operation", "idx_org_charge", "idx_tokens_key", "idx_invoice_number", "idx_log_organization_event"} {
		count(1, "SELECT count(*) FROM pg_catalog.pg_index WHERE indexrelid=to_regclass(?) AND indisvalid AND indisunique", index)
	}
}
