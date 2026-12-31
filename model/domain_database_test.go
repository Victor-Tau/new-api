package model

import (
	"net/url"
	"os"
	"os/exec"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/types"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDomainDatabase(t *testing.T) {
	if os.Getenv("TEST_DOMAIN_DATABASES") != "1" {
		t.Skip("requires isolated domain PostgreSQL databases")
	}
	base, err := url.Parse(os.Getenv("TEST_POSTGRES_DSN"))
	require.NoError(t, err)
	require.Equal(t, "/newapi_test", base.Path)
	schema := func(t *testing.T, database string) string {
		t.Helper()
		u := *base
		u.Path = "/" + database + "_test"
		t.Setenv("TEST_POSTGRES_DSN", u.String())
		return testdb.DSN(t)
	}
	connect := func(t *testing.T, env string) *gorm.DB {
		t.Helper()
		db, err := openPostgres(env)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, closeDB(db)) })
		return db
	}
	previous, logs, oldKey := DB, LOG_DB, common.RetailSiteKey()
	t.Cleanup(func() { DB, LOG_DB = previous, logs; common.SetRetailSitePath(oldKey) })
	t.Setenv("RETAIL_SITE_PATH", "shop")
	t.Setenv("LOG_SQL_DSN", "")
	t.Setenv("ORG_SQL_DSN", "")
	role := "domain_" + common.GetUUID()
	require.NoError(t, previous.Exec("CREATE ROLE "+role).Error)
	t.Cleanup(func() { require.NoError(t, previous.Exec("DROP ROLE "+role).Error) })
	runtime := func(t *testing.T, env string) {
		t.Helper()
		db := connect(t, env)
		u, err := url.Parse(os.Getenv(env))
		require.NoError(t, err)
		query := u.Query()
		schema := query.Get("search_path")
		require.NoError(t, db.Exec("GRANT USAGE ON SCHEMA "+schema+" TO "+role).Error)
		require.NoError(t, db.Exec("GRANT SELECT,INSERT,UPDATE,DELETE ON ALL TABLES IN SCHEMA "+schema+" TO "+role).Error)
		require.NoError(t, db.Exec("GRANT USAGE ON ALL SEQUENCES IN SCHEMA "+schema+" TO "+role).Error)
		require.NoError(t, db.Exec("REVOKE INSERT,UPDATE,DELETE ON domain_owners FROM "+role).Error)
		if env == "ORG_SQL_DSN" || env == "SQL_DSN" && os.Getenv("ORG_SQL_DSN") != "" {
			require.NoError(t, db.Exec("REVOKE INSERT,UPDATE,DELETE ON organization_directories FROM "+role).Error)
		}
		if env == "ORG_SQL_DSN" {
			require.NoError(t, db.Exec("REVOKE UPDATE ON organization_users FROM "+role).Error)
		}
		query.Set("role", role)
		u.RawQuery = query.Encode()
		t.Setenv(env, u.String())
	}
	for _, name := range []string{domain.Platform, domain.Retail, domain.Enterprise} {
		t.Run(name, func(t *testing.T) {
			// A process selects its service once. Exercise real retail hooks
			// without changing the owner of other tests in this process.
			if name == domain.Retail {
				if os.Getenv("TEST_RETAIL_PROCESS") != "1" {
					cmd := exec.Command(os.Args[0], "-test.run=^TestDomainDatabase$/^retail$")
					cmd.Env = append(os.Environ(), "TEST_RETAIL_PROCESS=1")
					out, err := cmd.CombinedOutput()
					require.NoError(t, err, "%s", out)
					return
				}
				domain.Set(domain.Retail)
			}
			t.Setenv("SQL_DSN", schema(t, name))
			t.Setenv("LOG_SQL_DSN", schema(t, "organization_logs"))
			if name == domain.Enterprise {
				t.Setenv("ORG_SQL_DSN", schema(t, "organization_users"))
			}
			require.Error(t, InitDomainDB(name))
			require.NoError(t, CreateDomainDB(name))
			require.ErrorContains(t, CreateDomainDB(name), "empty PostgreSQL database")
			require.Error(t, InitDB())
			if name == domain.Enterprise {
				runtime(t, "ORG_SQL_DSN")
			}
			runtime(t, "LOG_SQL_DSN")
			runtime(t, "SQL_DSN")
			for boot := range 2 {
				require.NoError(t, InitDomainDB(name))
				require.Equal(t, "shop", common.RetailSiteKey())
				owner, err := loadDomainOwner(DB)
				require.NoError(t, err)
				assert.Equal(t, "1.0.0", owner.Version)
				assert.Equal(t, name, owner.Domain)
				assert.Error(t, DB.Model(&domainOwner{}).Where("id=1").UpdateColumn("version", "fake").Error)
				assert.NotSame(t, DB, LOG_DB)
				assert.True(t, LOG_DB.Migrator().HasIndex(&AuditLog{}, "idx_audit_time_event"))
				assert.False(t, DB.Migrator().HasTable(&Log{}))
				assert.False(t, DB.Migrator().HasTable("task_plugins"))
				assert.False(t, DB.Migrator().HasTable("task_dispatches"))

				assert.Equal(t, name == domain.Enterprise, DB.Migrator().HasTable(&OrganizationWallet{}))
				assert.Equal(t, name == domain.Retail, DB.Migrator().HasTable(&TopUp{}))
				assert.Error(t, DB.Omit("AffCode").Create(&User{Username: "wrong", Role: common.RoleAdminUser, Quota: 10}).Error)
				assert.Error(t, DB.Create(&Channel{Key: "upstream"}).Error)
				if name == domain.Retail {
					assert.False(t, DB.Migrator().HasColumn(&User{}, "role"))
					checkRetailMJ(t, boot)
					var customer User
					require.NoError(t, DB.First(&customer).Error)
					assert.Equal(t, common.RoleCommonUser, customer.Role)
					profile, err := GetSelfUserById(customer.Id)
					require.NoError(t, err)
					assert.Equal(t, common.RoleCommonUser, profile.Role)
					state, err := GetUserVerificationState(customer.Id)
					require.NoError(t, err)
					assert.Equal(t, common.RoleCommonUser, state.Role)
					assert.False(t, IsAdmin(customer.Id))
					byID, err := GetUserById(customer.Id, false)
					require.NoError(t, err)
					assert.Equal(t, common.RoleCommonUser, byID.Role)
					managed, err := GetPersonalUserByID(customer.Id)
					require.NoError(t, err)
					assert.Equal(t, customer.Id, managed.Id)
					page, total, err := SearchRetailUsers(DB, customer.Username, "", nil, 0, 5, NewUserSortOptions("id", "asc"))
					require.NoError(t, err)
					require.Len(t, page, 1)
					assert.EqualValues(t, 1, total)
					assert.Equal(t, customer.Id, page[0].Id)
				}
				if boot == 0 {
					require.NoError(t, LOG_DB.Create(&Log{RequestId: "initial"}).Error)
				} else {
					var record Log
					require.NoError(t, LOG_DB.First(&record, "request_id=?", "initial").Error)
				}
				if name == domain.Enterprise {
					require.NotNil(t, organizationDB)
					assert.Error(t, DB.Create(&User{Username: "personal", Role: common.RoleCommonUser}).Error)
					assert.True(t, organizationDB.Migrator().HasIndex(&organizationUser{}, "idx_org_login"))
					var next int
					require.NoError(t, DB.Raw("SELECT nextval(pg_get_serial_sequence('organization_principals','id'))").Row().Scan(&next))
					assert.Equal(t, boot+1, next)
				}
				require.NoError(t, CloseDB())
			}
			t.Setenv("LOG_SQL_DSN", "")
			require.Error(t, InitDomainDB(name))
		})
	}
	t.Run("immutable enterprise profiles", func(t *testing.T) {
		t.Setenv("SQL_DSN", schema(t, domain.Enterprise))
		t.Setenv("ORG_SQL_DSN", schema(t, "organization_users"))
		require.NoError(t, CreateDomainDB(domain.Enterprise))
		primary, directory := connect(t, "SQL_DSN"), connect(t, "ORG_SQL_DSN")
		org := Organization{Name: "Acme", Status: "active"}
		require.NoError(t, primary.Create(&org).Error)
		const legacy = `{"record_ip_log":false,"accept_unset_model_ratio_model":true,"permission_groups":[],"external":{"id":9007199254740993,"rate":0.1234567890123456789}}`
		var original []organizationUser
		for i, name := range []string{"active", "deleted", "unchanged"} {
			u := &User{Id: i + 1, OrganizationID: org.ID, AuthVersion: 7, Status: common.UserStatusEnabled,
				Username: name, DisplayName: name + " user", Email: name + "@example.org", Password: "hash-" + name,
				Group: "default", Remark: "retain", Setting: legacy}
			if name == "unchanged" {
				u.Setting = `{"extension":{"record_ip_log":true}}`
			}
			p := newOrganizationPrincipal(u)
			require.NoError(t, primary.Create(&p).Error)
			require.NoError(t, primary.Create(&OrganizationMember{OrganizationID: org.ID, UserID: u.Id}).Error)
			if name == "deleted" {
				require.NoError(t, primary.Delete(&p).Error)
			}
			profile := organizationProfile(p, u)
			require.NoError(t, directory.Create(&profile).Error)
			original = append(original, profile)
		}
		runtime(t, "ORG_SQL_DSN")
		runtime(t, "SQL_DSN")
		// A reference to another organization blocks both copying and GC.
		wrong := original[0]
		wrong.Revision, wrong.OrganizationID = common.GetUUID(), org.ID+1
		require.NoError(t, directory.Create(&wrong).Error)
		setRevision := func(revision string) {
			t.Helper()
			require.NoError(t, primary.Model(&organizationPrincipal{}).Where("id=?", wrong.UserID).UpdateColumn("revision", revision).Error)
		}
		setRevision(wrong.Revision)
		require.ErrorIs(t, InitDomainDB(domain.Enterprise), errOrganizationRevisionMismatch)
		var count int64
		require.NoError(t, directory.Model(&organizationUser{}).Count(&count).Error)
		assert.EqualValues(t, 4, count)
		setRevision(original[0].Revision)
		// A failed publication must not make the staged credentials visible.
		require.NoError(t, primary.Exec("REVOKE UPDATE ON organization_principals FROM "+role).Error)
		var denied *pgconn.PgError
		require.ErrorAs(t, InitDomainDB(domain.Enterprise), &denied)
		require.Equal(t, "42501", denied.Code)
		require.NoError(t, directory.Model(&organizationUser{}).Count(&count).Error)
		assert.EqualValues(t, 6, count)
		var current []string
		require.NoError(t, primary.Unscoped().Model(&organizationPrincipal{}).Order("id").Pluck("revision", &current).Error)
		assert.Equal(t, []string{original[0].Revision, original[1].Revision, original[2].Revision}, current)
		require.NoError(t, primary.Exec("GRANT UPDATE ON organization_principals TO "+role).Error)
		var migrated []organizationPrincipal
		for boot := range 2 {
			require.NoError(t, InitDomainDB(domain.Enterprise))
			require.ErrorAs(t, organizationDB.Exec("UPDATE organization_users SET setting=setting WHERE false").Error, &denied)
			require.Equal(t, "42501", denied.Code)
			require.NoError(t, organizationDB.Model(&organizationUser{}).Count(&count).Error)
			assert.EqualValues(t, len(original), count)
			var principals []organizationPrincipal
			require.NoError(t, DB.Unscoped().Order("id").Find(&principals).Error)
			require.Len(t, principals, len(original))
			for i, p := range principals {
				assert.Equal(t, i == 1, p.DeletedAt.Valid)
				assert.EqualValues(t, 7, p.AuthVersion)
				expected := original[i]
				var row organizationUser
				require.NoError(t, organizationDB.Where("revision=?", p.Revision).Take(&row).Error)
				if i < 2 {
					assert.NotEqual(t, expected.Revision, p.Revision)
					assert.JSONEq(t, `{"permission_groups":[],"external":{"id":9007199254740993,"rate":0.1234567890123456789}}`, row.Setting)
					assert.Contains(t, row.Setting, "9007199254740993")
					assert.Contains(t, row.Setting, "0.1234567890123456789")
					expected.Revision, expected.Setting = p.Revision, row.Setting
				}
				assert.Equal(t, expected, row)
				_, err := p.load(DB, true)
				require.NoError(t, err)
			}
			if boot == 0 {
				migrated = principals
			} else {
				assert.Equal(t, migrated, principals)
			}
			require.NoError(t, CloseDB())
		}
	})
	t.Run("partial restore cannot be silently repaired", func(t *testing.T) {
		t.Setenv("SQL_DSN", schema(t, domain.Retail))
		require.NoError(t, CreateDomainDB(domain.Retail))
		db := connect(t, "SQL_DSN")
		require.NoError(t, db.Migrator().RenameTable(&Token{}, "incomplete_tokens"))
		require.ErrorContains(t, InitDomainDB(domain.Retail), "missing tokens")
		assert.False(t, db.Migrator().HasTable(&Token{}))
		assert.True(t, db.Migrator().HasTable("incomplete_tokens"))
	})
	t.Run("old database is neither upgraded nor adopted through another schema", func(t *testing.T) {
		t.Setenv("SQL_DSN", schema(t, domain.Retail))
		db := connect(t, "SQL_DSN")
		require.NoError(t, db.Exec("CREATE TABLE users (id integer PRIMARY KEY, username text)").Error)
		require.NoError(t, db.Exec("INSERT INTO users VALUES (7,'previous')").Error)
		require.Error(t, InitDomainDB(domain.Retail))
		require.Error(t, CreateDomainDB(domain.Retail))
		assert.False(t, db.Migrator().HasTable(&domainOwner{}))
		t.Setenv("SQL_DSN", schema(t, domain.Retail))
		require.ErrorContains(t, CreateDomainDB(domain.Retail), "empty PostgreSQL database")
		var name string
		require.NoError(t, db.Raw("SELECT username FROM users WHERE id=7").Row().Scan(&name))
		assert.Equal(t, "previous", name)
	})
	t.Run("nonempty log database leaves both enterprise stores untouched", func(t *testing.T) {
		t.Setenv("SQL_DSN", schema(t, domain.Enterprise))
		t.Setenv("ORG_SQL_DSN", schema(t, "organization_users"))
		t.Setenv("LOG_SQL_DSN", schema(t, "organization_logs"))
		old := connect(t, "LOG_SQL_DSN")
		require.NoError(t, old.Exec("CREATE TABLE existing (id bigint)").Error)
		require.ErrorContains(t, CreateDomainDB(domain.Enterprise), "empty PostgreSQL database")
		assert.False(t, connect(t, "SQL_DSN").Migrator().HasTable(&domainOwner{}))
		assert.False(t, connect(t, "ORG_SQL_DSN").Migrator().HasTable(&organizationDirectory{}))
		assert.True(t, old.Migrator().HasTable("existing"))
	})
	t.Run("version and store mismatches never repair ownership", func(t *testing.T) {
		primary, directory := schema(t, domain.Enterprise), schema(t, "organization_users")
		t.Setenv("SQL_DSN", primary)
		t.Setenv("ORG_SQL_DSN", primary)
		require.Error(t, CreateDomainDB(domain.Enterprise))
		t.Setenv("ORG_SQL_DSN", directory)
		require.NoError(t, CreateDomainDB(domain.Enterprise))
		db := connect(t, "SQL_DSN")
		require.NoError(t, db.Model(&domainOwner{}).Where("id=1").UpdateColumn("version", "0.8.0").Error)
		require.ErrorContains(t, InitDomainDB(domain.Enterprise), "domain-init")
		var owner domainOwner
		require.NoError(t, db.First(&owner, 1).Error)
		assert.Equal(t, "0.8.0", owner.Version)
		require.NoError(t, db.Model(&domainOwner{}).Where("id=1").UpdateColumn("version", domainSchemaVersion).Error)
		other := connect(t, "ORG_SQL_DSN")
		require.NoError(t, other.Model(&organizationDirectory{}).Where("id=1").UpdateColumn("identifier", "foreign").Error)
		require.ErrorContains(t, InitDomainDB(domain.Enterprise), "different installation")
		var pair organizationDirectory
		require.NoError(t, other.First(&pair, 1).Error)
		assert.Equal(t, "foreign", pair.Identifier)
		t.Setenv("ORG_SQL_DSN", "")
		require.Error(t, InitDomainDB(domain.Enterprise))
		require.Error(t, InitDomainDB(domain.Platform))
	})
}

func checkRetailMJ(t *testing.T, boot int) {
	t.Helper()
	site, err := SiteByPath(DB, "shop")
	require.NoError(t, err)
	if boot == 0 {
		user := User{Username: "mj-user", Role: common.RoleCommonUser, Quota: 75}
		require.NoError(t, DB.Create(&user).Error)
		key := Token{UserId: user.Id, SiteID: site.ID, Key: "mj-test", RemainQuota: 50}
		require.NoError(t, DB.Create(&key).Error)
		channel := Channel{Name: "mj", Type: 2, Models: "mj_imagine", PublishedVariant: "variant"}
		require.NoError(t, DB.Create(&channel).Error)
		price, err := common.Marshal(types.PriceData{ModelPrice: 5, UsePrice: true, Quota: 50, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: .1, Retail: &types.RetailQuote{QuotaPerUnit: 100, Ratio: .1, Steps: []types.RetailStep{{Name: "sale", Ratio: .1, Source: "global"}}}}})
		require.NoError(t, err)
		task := Midjourney{SiteID: site.ID, UserId: user.Id, TokenId: key.Id, ChannelId: channel.Id,
			MjId: "public", PlanID: "test-plan", ModelName: "mj_imagine", Quota: 50, RequestID: "request", PolicyVersion: 1, ChannelVariant: "variant", PriceSnapshot: string(price)}
		invalid := task
		invalid.Quota = 51
		require.Error(t, ReserveMidjourney(site, &invalid))
		invalid = task
		invalid.SiteID++
		require.Error(t, ReserveMidjourney(site, &invalid))
		duplicate := task
		require.NoError(t, ReserveMidjourney(site, &task))
		require.Error(t, ReserveMidjourney(site, &duplicate))
		return
	}
	var task Midjourney
	require.NoError(t, DB.Where("mj_id=?", "public").Take(&task).Error)
	require.Equal(t, MJReserved, task.Posting)
	check := func(balance, remain, used int) {
		var user User
		var token Token
		var channel Channel
		require.NoError(t, DB.First(&user, task.UserId).Error)
		require.NoError(t, DB.First(&token, task.TokenId).Error)
		require.NoError(t, DB.First(&channel, task.ChannelId).Error)
		assert.Equal(t, balance, user.Quota)
		assert.Equal(t, remain, token.RemainQuota)
		assert.Equal(t, used, user.UsedQuota)
		assert.EqualValues(t, used, channel.UsedQuota)
	}
	check(25, 0, 0)
	task.UpstreamID = "private-ref"
	task.Status = "SUBMITTED"
	late := task
	won, err := PostMidjourney(&task, MJReserved, true)
	require.NoError(t, err)
	require.True(t, won)
	check(25, 0, 50)
	for range 2 {
		require.NoError(t, WriteMJLog(&task, LogTypeConsume))
	}
	won, err = PostMidjourney(&late, MJReserved, false)
	require.NoError(t, err)
	require.False(t, won)
	late = task
	won, err = PostMidjourney(&task, MJAccepted, false)
	require.NoError(t, err)
	require.True(t, won)
	check(75, 50, 0)
	for _, ok := range []bool{true, false} {
		won, err = PostMidjourney(&late, MJAccepted, ok)
		require.NoError(t, err)
		assert.False(t, won)
	}
	check(75, 50, 0)
	for range 2 {
		require.NoError(t, WriteMJLog(&task, LogTypeRefund))
	}
	var count int64
	require.NoError(t, LOG_DB.Model(&Log{}).Where("site_id=? AND type=? AND quota=?", site.ID, LogTypeRefund, 50).Count(&count).Error)
	require.EqualValues(t, 1, count)
	var logs []Log
	require.NoError(t, LOG_DB.Where("site_id=? AND request_id=?", site.ID, task.RequestID).Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	assert.Equal(t, LogTypeConsume, logs[0].Type)
	assert.Equal(t, LogTypeRefund, logs[1].Type)
	for _, log := range logs {
		var amounts map[string]any
		require.NoError(t, common.UnmarshalJsonStr(log.Other, &amounts))
		assert.Equal(t, "5", amounts["base_usd"])
		assert.Equal(t, "0.5", amounts["charged_usd"])
	}
}

// Old submissions and dispatch evidence remain readable. Removing a binding
// cannot silently enable a channel on a later boot.
func TestRetiredChannelUpgradePreservesHistory(t *testing.T) {
	db := useModelDatabase(t, &Channel{}, &Ability{}, &Option{}, &Task{}, &OrganizationWallet{})
	live := Channel{Type: 60, Name: "ordinary", Group: "main", Models: "chat", Status: common.ChannelStatusEnabled, Setting: common.GetPointer(`{"request_plugins":[]}`)}
	require.NoError(t, db.Create(&live).Error)
	require.NoError(t, live.AddAbilities(db))
	var retiredIDs []int
	for _, ch := range []Channel{
		{Type: 36}, {Type: 50}, {Type: 52}, {Type: 54}, {Type: 55}, {Type: 61},
		{Type: 60, Setting: common.GetPointer(`{"task_extend_plugin_keys":["provider"]}`)},
		{Type: 1, Setting: common.GetPointer(`{"request_\u0070lugins":["required"]}`)},
		{Type: 1, OtherSettings: `{"plugin_config":{"source":"do not execute"}}`},
	} {
		ch.Models, ch.Group, ch.Status = "legacy", "main", common.ChannelStatusEnabled
		require.NoError(t, db.Create(&ch).Error)
		retiredIDs = append(retiredIDs, ch.Id)
		require.NoError(t, db.Create(&Ability{Group: ch.Group, Model: ch.Models, ChannelId: ch.Id, Enabled: true}).Error)
		require.Error(t, ch.ValidateSettings())
		ok, _ := ChannelSatisfiesFilters(&ch, ch.Models, nil)
		assert.False(t, ok)
	}
	require.NoError(t, db.Exec("CREATE TABLE task_dispatches (state text, reserved int)").Error)
	require.NoError(t, db.Exec("INSERT INTO task_dispatches VALUES ('pending',200)").Error)
	require.NoError(t, db.Create(&OrganizationWallet{OrganizationID: 1, Balance: 700, Reserved: 200}).Error)
	task := Task{TaskID: "old", Platform: "old-driver", Status: TaskStatusInProgress, Quota: 200, UserId: 7, ChannelId: retiredIDs[0], PrivateData: TaskPrivateData{UpstreamTaskID: "provider-job", Key: "legacy-private"}}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, db.Create(&[]Option{
		{Key: "TaskPluginEnabled", Value: "true"},
		{Key: "billing_setting.plugin_billing_expr", Value: "malformed-old-value"},
		{Key: "request_plugin_setting.instances", Value: "private-old-configuration"},
		{Key: "ModelPrice", Value: `{"chat":1}`},
	}).Error)
	for range 2 {
		require.NoError(t, disableRetiredChannels(db))
		var channels []Channel
		require.NoError(t, db.Where("status=?", common.ChannelStatusEnabled).Find(&channels).Error)
		require.Len(t, channels, 1)
		assert.Equal(t, live.Id, channels[0].Id)
		rows, err := AllOption()
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, "ModelPrice", rows[0].Key)
		assert.Error(t, UpdateOption("TaskPluginEnabled", "true"))
		assert.Error(t, UpdateOptionsBulk(map[string]string{"request_plugin_setting.instances": "[]"}))
		var count int64
		require.NoError(t, db.Model(&Ability{}).Where("enabled=?", true).Count(&count).Error)
		assert.EqualValues(t, 1, count)
		require.NoError(t, db.Table("task_dispatches").Where("state=? AND reserved=?", "pending", 200).Count(&count).Error)
		assert.EqualValues(t, 1, count)
		var wallet OrganizationWallet
		require.NoError(t, db.First(&wallet, 1).Error)
		assert.EqualValues(t, 200, wallet.Reserved)
		assert.EqualValues(t, 700, wallet.Balance)
		rowsHistory := TaskGetAllUserTask(7, 0, 10, SyncTaskQueryParams{})
		require.Len(t, rowsHistory, 1)
		assert.Equal(t, TaskStatus(TaskStatusInProgress), rowsHistory[0].Status)
		assert.EqualValues(t, 200, rowsHistory[0].Quota)
		assert.Empty(t, rowsHistory[0].PrivateData)
		admin := TaskGetAllTasks(0, 10, SyncTaskQueryParams{})
		require.Len(t, admin, 1)
		assert.Equal(t, "provider-job", admin[0].PrivateData.UpstreamTaskID)
		assert.False(t, UpdateChannelStatus(retiredIDs[0], "", common.ChannelStatusEnabled, "test"))
		for i, typ := range []int{36, 50, 52, 54, 55, 61} {
			_, err := SaveRouteDraft(retiredIDs[i], func(Channel) (Channel, error) {
				return Channel{Type: 1, Models: "chat", Group: "main"}, nil
			})
			require.ErrorIs(t, err, ErrOrganizationInput)
			var preserved Channel
			require.NoError(t, db.First(&preserved, retiredIDs[i]).Error)
			assert.Equal(t, typ, preserved.Type)
			assert.Equal(t, "legacy", preserved.Models)
		}
	}
}
