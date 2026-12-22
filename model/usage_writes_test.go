package model

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func usageWriteDB(t *testing.T, dialect, prefix string, tables ...any) *gorm.DB {
	t.Helper()
	var driver gorm.Dialector
	switch dialect {
	case "sqlite":
		driver = sqlite.Open(":memory:")
	case "mysql":
		dsn := os.Getenv("TEST_MYSQL_DSN")
		if dsn == "" {
			t.Skip("TEST_MYSQL_DSN is not configured")
		}
		driver = mysql.Open(dsn)
	case "postgres":
		dsn := os.Getenv("TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("TEST_POSTGRES_DSN is not configured")
		}
		driver = postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true})
	}
	db, err := gorm.Open(driver, &gorm.Config{
		NamingStrategy: schema.NamingStrategy{TablePrefix: prefix},
		PrepareStmt:    dialect != "postgres",
	})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	if dialect == "sqlite" {
		pool.SetMaxOpenConns(1)
	}
	t.Cleanup(func() {
		assert.NoError(t, db.Migrator().DropTable(tables...))
		assert.NoError(t, pool.Close())
	})
	require.NoError(t, db.AutoMigrate(tables...))
	return db
}

func setupUsageWrites(t *testing.T, dialect string) {
	t.Helper()
	oldDB, oldLogs := DB, LOG_DB
	mainType, logType := common.MainDatabaseType(), common.LogDatabaseType()
	batch, consume, export := common.BatchUpdateEnabled, common.LogConsumeEnabled, common.DataExportEnabled
	redis := common.RedisEnabled
	oldCache := CacheQuotaData
	t.Cleanup(func() {
		DB, LOG_DB = oldDB, oldLogs
		common.SetDatabaseTypes(mainType, logType)
		common.BatchUpdateEnabled, common.LogConsumeEnabled, common.DataExportEnabled = batch, consume, export
		common.RedisEnabled = redis
		CacheQuotaData = oldCache
		initCol()
	})
	DB = usageWriteDB(t, dialect, "usage_test_", &User{}, &Token{}, &Channel{}, &QuotaData{}, &UserSubscription{})
	LOG_DB = usageWriteDB(t, dialect, "usage_log_test_", &Log{})
	common.SetDatabaseTypes(common.DatabaseType(dialect), common.DatabaseType(dialect))
	common.BatchUpdateEnabled, common.LogConsumeEnabled, common.DataExportEnabled = false, true, true
	common.RedisEnabled = false
	CacheQuotaData = make(map[string]*QuotaData)
	initCol()
}

func TestConcurrentQuotaDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			setupUsageWrites(t, dialect)
			user := User{Username: "wallet", Quota: 100}
			require.NoError(t, DB.Create(&user).Error)
			token := Token{UserId: user.Id, Key: "wallet-fixture", RemainQuota: 100}
			require.NoError(t, DB.Create(&token).Error)
			var reservedUser, reservedToken atomic.Int32
			var group sync.WaitGroup
			for range 4 {
				group.Go(func() {
					ok, err := TryReserveUserQuota(user.Id, 40)
					assert.NoError(t, err)
					if ok {
						reservedUser.Add(1)
					}
					ok, err = TryReserveTokenQuota(token.Id, token.Key, 40, false)
					assert.NoError(t, err)
					if ok {
						reservedToken.Add(1)
					}
				})
			}
			group.Wait()
			require.EqualValues(t, 2, reservedUser.Load())
			require.EqualValues(t, 2, reservedToken.Load())
			// One request fails and is refunded. The other owes 5 more.
			require.NoError(t, IncreaseUserQuota(user.Id, 40, false))
			require.NoError(t, IncreaseTokenQuota(token.Id, token.Key, 40))
			require.NoError(t, DecreaseUserQuota(user.Id, 5, false))
			require.NoError(t, DecreaseTokenQuota(token.Id, token.Key, 5))
			require.NoError(t, DB.First(&user, user.Id).Error)
			require.NoError(t, DB.First(&token, token.Id).Error)
			assert.Equal(t, 55, user.Quota)
			assert.Equal(t, 55, token.RemainQuota)
			assert.Equal(t, 45, token.UsedQuota)
			// The cache-first path must detect a missing backing row.
			for _, isToken := range []bool{false, true} {
				id := user.Id
				if isToken {
					id = token.Id
				}
				ok, err := (&reservation{amount: 7, cached: true}).persist(id, isToken)
				require.NoError(t, err)
				require.True(t, ok)
				_, err = (&reservation{amount: 7, cached: true}).persist(id+1, isToken)
				require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			}
			require.NoError(t, DB.First(&user, user.Id).Error)
			require.NoError(t, DB.First(&token, token.Id).Error)
			assert.Equal(t, 48, user.Quota)
			assert.Equal(t, 48, token.RemainQuota)
			assert.Equal(t, 52, token.UsedQuota)
			// A purchase immediately changes the funding decision. Check
			// the SQL predicate again after cancellation and expiration.
			sub := UserSubscription{UserId: user.Id, Status: "active", EndTime: common.GetTimestamp() + 3600}
			require.NoError(t, DB.Create(&sub).Error)
			for _, tc := range []struct {
				status string
				end    int64
				want   bool
			}{
				{"active", sub.EndTime, false}, {"cancelled", sub.EndTime, true}, {"active", 1, true},
			} {
				require.NoError(t, DB.Model(&sub).Updates(map[string]any{"status": tc.status, "end_time": tc.end}).Error)
				ok, err := TryReserveWalletToken(user.Id, token.Id, token.Key, 5)
				require.NoError(t, err)
				assert.Equal(t, tc.want, ok)
			}
			require.NoError(t, DB.First(&token, token.Id).Error)
			assert.Equal(t, 38, token.RemainQuota)
			assert.Equal(t, 62, token.UsedQuota)
		})
	}
}

func TestUsageWritesDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			setupUsageWrites(t, dialect)
			query := "SELECT version()"
			if dialect == "sqlite" {
				query = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, DB.Raw(query).Scan(&version).Error)
			t.Logf("database version: %s", version)

			user := User{Username: "usage", Quota: 500, UsedQuota: 10, RequestCount: 2}
			channel := Channel{Name: "upstream", UsedQuota: 10}
			require.NoError(t, DB.Create(&user).Error)
			require.NoError(t, DB.Create(&channel).Error)
			var wg sync.WaitGroup
			for i, quota := range []int{50, 0, 75, 25} {
				wg.Go(func() {
					UpdateUserUsedQuotaAndRequestCount(user.Id, quota)
					UpdateChannelUsedQuota(channel.Id, quota)
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
					c.Set("username", "usage")
					c.Set(common.RequestIdKey, fmt.Sprintf("req-%d", i))
					other := NewLogOther()
					other.MergePublic(map[string]any{"cache_tokens": 2, "cache_write_tokens": 1})
					RecordConsumeLog(c, user.Id, RecordConsumeLogParams{
						ChannelId: channel.Id, ModelName: "chat", Group: "VIP0", Quota: quota,
						PromptTokens: 5, CompletionTokens: 3, Other: other,
					})
					value, _ := common.GetContextKey(c, constant.ContextKeyConsumeLog)
					if params, ok := value.(*RecordConsumeLogParams); assert.True(t, ok) {
						assert.Equal(t, quota, params.Quota)
					}
				})
			}
			wg.Wait()
			UpdateChannelUsedQuota(channel.Id, -5)
			require.NoError(t, DB.First(&user, user.Id).Error)
			require.NoError(t, DB.First(&channel, channel.Id).Error)
			assert.Equal(t, 500, user.Quota)
			assert.Equal(t, 160, user.UsedQuota)
			assert.Equal(t, 6, user.RequestCount)
			assert.EqualValues(t, 155, channel.UsedQuota)
			var logs []Log
			require.NoError(t, LOG_DB.Order("request_id").Find(&logs).Error)
			require.Len(t, logs, 4)
			for i, quota := range []int{50, 0, 75, 25} {
				assert.Equal(t, fmt.Sprintf("req-%d", i), logs[i].RequestId)
				assert.Equal(t, quota, logs[i].Quota)
				assert.Equal(t, "VIP0", logs[i].Group)
				assert.Equal(t, LogTypeConsume, logs[i].Type)
			}

			// Multiple charges on a request can legitimately share its ID.
			require.NoError(t, insertConsumeLogs(0, []*Log{
				{UserId: user.Id, Type: LogTypeConsume, RequestId: "shared", Quota: 12},
				{UserId: user.Id, Type: LogTypeConsume, RequestId: "shared", Quota: 13},
			}))
			var charges []int
			require.NoError(t, LOG_DB.Model(&Log{}).Where("request_id = ?", "shared").Order("id").Pluck("quota", &charges).Error)
			assert.Equal(t, []int{12, 13}, charges)

			SaveQuotaDataCache()
			var rows []QuotaData
			require.NoError(t, DB.Model(&QuotaData{}).Select("sum(count) as count, sum(quota) as quota, sum(token_used) as token_used, sum(cache_read_tokens) as cache_read_tokens, sum(cache_creation_tokens) as cache_creation_tokens").Find(&rows).Error)
			require.Len(t, rows, 1)
			row := rows[0]
			assert.Equal(t, 4, row.Count)
			assert.Equal(t, 150, row.Quota)
			assert.Equal(t, 32, row.TokenUsed)
			assert.EqualValues(t, 8, row.CacheReadTokens)
			assert.EqualValues(t, 4, row.CacheCreationTokens)

			// Two nodes can have created a row for the same hourly bucket.
			row = QuotaData{UserID: user.Id, CreatedAt: 3600, ModelName: "chat", Count: 4, Quota: 150}
			require.NoError(t, DB.Create(&row).Error)
			row.Id = 0
			require.NoError(t, DB.Create(&row).Error)
			LogQuotaData(QuotaDataLogParams{
				UserID: row.UserID, Username: row.Username, ModelName: row.ModelName, CreatedAt: row.CreatedAt,
				ChannelID: row.ChannelID, UseGroup: row.UseGroup, NodeName: row.NodeName, Quota: 17,
			})
			SaveQuotaDataCache()
			require.NoError(t, DB.Where("created_at = ?", row.CreatedAt).Find(&rows).Error)
			require.Len(t, rows, 2)
			assert.Equal(t, 9, rows[0].Count+rows[1].Count)
			assert.Equal(t, 317, rows[0].Quota+rows[1].Quota)
		})
	}
}

func TestDashboardFlushRetainsOnlyFailedDeltas(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		setupUsageWrites(t, "sqlite")
		before := GetUsageWriteStats()
		first := QuotaDataLogParams{UserID: 1, ModelName: "chat", CreatedAt: 3600, Quota: 12, CacheReadTokens: 5}
		LogQuotaData(first)
		LogQuotaData(QuotaDataLogParams{UserID: 2, CreatedAt: 3600, Quota: 7})
		blocked, resume := make(chan struct{}), make(chan struct{})
		fail := true
		require.NoError(t, DB.Callback().Create().Before("gorm:create").Register("test:pause_dashboard", func(tx *gorm.DB) {
			if row, ok := tx.Statement.Dest.(*QuotaData); ok && row.UserID == 1 && fail {
				fail = false
				close(blocked)
				<-resume
				tx.AddError(errors.New("dashboard write failed"))
			}
		}))
		go SaveQuotaDataCache()
		<-blocked
		first.Quota = 3
		LogQuotaData(first)
		close(resume)
		synctest.Wait()
		retrying := GetUsageWriteStats()
		assert.EqualValues(t, 1, retrying.DashboardRetried-before.DashboardRetried)
		assert.Equal(t, 1, retrying.DashboardPending)
		SaveQuotaDataCache()
		assert.Zero(t, GetUsageWriteStats().DashboardPending)
		var rows []QuotaData
		require.NoError(t, DB.Order("user_id").Find(&rows).Error)
		require.Len(t, rows, 2)
		assert.Equal(t, 15, rows[0].Quota)
		assert.Equal(t, 2, rows[0].Count)
		assert.EqualValues(t, 10, rows[0].CacheReadTokens)
		assert.Equal(t, 7, rows[1].Quota)
		assert.Equal(t, 1, rows[1].Count)
	})
}

func TestUsageCommitErrorDoesNotReplayAppliedWrites(t *testing.T) {
	setupUsageWrites(t, "sqlite")
	before := GetUsageWriteStats()
	// Commit before GORM gets its acknowledgement. The outer Commit then
	// returns ErrTxDone even though the rows are already durable.
	for _, db := range []*gorm.DB{DB, LOG_DB} {
		require.NoError(t, db.Callback().Create().After("gorm:create").Register("test:commit_early", func(tx *gorm.DB) {
			require.NoError(t, tx.Statement.ConnPool.(gorm.TxCommitter).Commit())
		}))
	}
	LogQuotaData(QuotaDataLogParams{UserID: 1, CreatedAt: 3600, Quota: 12})
	SaveQuotaDataCache()
	SaveQuotaDataCache()
	var row QuotaData
	require.NoError(t, DB.First(&row).Error)
	assert.Equal(t, 12, row.Quota)
	assert.Equal(t, 1, row.Count)
	err := insertConsumeLogs(0, []*Log{
		{Type: LogTypeConsume, RequestId: "one"},
		{Type: LogTypeConsume, RequestId: "two"},
	})
	require.ErrorIs(t, err, sql.ErrTxDone)
	after := GetUsageWriteStats()
	assert.EqualValues(t, 1, after.DashboardUncertain-before.DashboardUncertain)
	assert.EqualValues(t, 2, after.LogUncertainItems-before.LogUncertainItems)
	assert.Equal(t, before.LogFallbackItems, after.LogFallbackItems)
	var count int64
	require.NoError(t, LOG_DB.Model(&Log{}).Count(&count).Error)
	assert.EqualValues(t, 2, count)
}

func TestConcurrentUsageWritesWaitForOwnBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		setupUsageWrites(t, "sqlite")
		before := GetUsageWriteStats()
		assert.False(t, before.SharedPool)
		assert.NotNil(t, before.LogPool)
		user := User{Username: "hot", Quota: 1000}
		require.NoError(t, DB.Create(&user).Error)
		var updates, inserts, finished atomic.Int32
		unblockUpdate, unblockInsert := make(chan struct{}), make(chan struct{})
		require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:count_updates", func(tx *gorm.DB) {
			if updates.Add(1) == 1 {
				<-unblockUpdate
			}
		}))
		require.NoError(t, LOG_DB.Callback().Create().Before("gorm:create").Register("test:count_inserts", func(tx *gorm.DB) {
			if inserts.Add(1) == 1 {
				<-unblockInsert
			}
		}))

		for i, quota := range []int{10, 20, 0, 30} {
			go func() {
				UpdateUserUsedQuotaAndRequestCount(user.Id, quota)
				finished.Add(1)
			}()
			go func() {
				err := createLog(&Log{UserId: user.Id, Type: LogTypeConsume, RequestId: fmt.Sprintf("id-%d", i), Quota: quota})
				assert.NoError(t, err)
				finished.Add(1)
			}()
			synctest.Wait()
			// Advance the virtual clock: the three queued requests
			// will have waited 3, 2 and 1 ms when the first write ends.
			<-time.After(time.Millisecond)
		}
		assert.Zero(t, finished.Load())
		waiting := GetUsageWriteStats()
		for _, stats := range []WriteBatchStats{waiting.User, waiting.Log} {
			assert.Equal(t, 1, stats.ActiveBatches)
			assert.Equal(t, 3, stats.WaitingItems)
			assert.Equal(t, 1, stats.WaitingBatches)
		}
		close(unblockUpdate)
		close(unblockInsert)
		synctest.Wait()
		require.EqualValues(t, 8, finished.Load())
		after := GetUsageWriteStats()
		assert.EqualValues(t, 4, after.User.Items-before.User.Items)
		assert.EqualValues(t, 2, after.Log.Batches-before.Log.Batches)
		assert.EqualValues(t, 6000, after.User.WaitMicros-before.User.WaitMicros)
		assert.EqualValues(t, 6000, after.Log.WaitMicros-before.Log.WaitMicros)
		assert.EqualValues(t, 4000, after.Log.WriteMicros-before.Log.WriteMicros)
		assert.Zero(t, after.Log.WaitingItems+after.User.WaitingItems)
		assert.EqualValues(t, 2, updates.Load())
		assert.EqualValues(t, 2, inserts.Load())
		require.NoError(t, DB.First(&user, user.Id).Error)
		assert.Equal(t, 60, user.UsedQuota)
		assert.Equal(t, 4, user.RequestCount)
		assert.Equal(t, 1000, user.Quota)
		var logs []Log
		require.NoError(t, LOG_DB.Order("request_id").Find(&logs).Error)
		require.Len(t, logs, 4)
		for i, quota := range []int{10, 20, 0, 30} {
			assert.Equal(t, fmt.Sprintf("id-%d", i), logs[i].RequestId)
			assert.Equal(t, quota, logs[i].Quota)
		}
	})
}

func TestConsumeLogBatchIsolatesFailedRows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		setupUsageWrites(t, "sqlite")
		before := GetUsageWriteStats()
		resume := make(chan struct{})
		bad := errors.New("invalid log")
		require.NoError(t, LOG_DB.Callback().Create().Before("gorm:create").Register("test:reject_invalid", func(tx *gorm.DB) {
			if log, ok := tx.Statement.Dest.(*Log); ok {
				switch log.RequestId {
				case "first":
					<-resume
				case "invalid":
					tx.AddError(bad)
				}
			}
		}))
		// Fail after INSERT to exercise rollback of populated database IDs.
		require.NoError(t, LOG_DB.Callback().Create().After("gorm:create").Register("test:reject_batch", func(tx *gorm.DB) {
			if tx.RowsAffected > 1 {
				tx.AddError(bad)
			}
		}))
		var errs [3]error
		for i, id := range []string{"first", "invalid", "valid"} {
			go func() {
				errs[i] = createLog(&Log{UserId: 1, Type: LogTypeConsume, RequestId: id})
			}()
			synctest.Wait()
		}
		close(resume)
		synctest.Wait()
		assert.NoError(t, errs[0])
		assert.ErrorIs(t, errs[1], bad)
		assert.NoError(t, errs[2])
		after := GetUsageWriteStats()
		assert.EqualValues(t, 2, after.LogFallbackItems-before.LogFallbackItems)
		assert.EqualValues(t, 1, after.LogFailedItems-before.LogFailedItems)
		assert.EqualValues(t, 1, after.Log.FailedBatches-before.Log.FailedBatches)
		var ids []string
		require.NoError(t, LOG_DB.Model(&Log{}).Order("id").Pluck("request_id", &ids).Error)
		assert.Equal(t, []string{"first", "valid"}, ids)
	})
}

func TestQueuedReservationsPreserveIndividualResults(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprintf("error=%t", failed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				setupUsageWrites(t, "sqlite")
				user := User{Username: "queued", Quota: 100}
				require.NoError(t, DB.Create(&user).Error)
				release := make(chan struct{})
				var updates atomic.Int32
				injected := errors.New("confirmation lost")
				require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:block", func(tx *gorm.DB) {
					if updates.Add(1) == 1 {
						<-release
					}
				}))
				require.NoError(t, DB.Callback().Update().After("gorm:update").Register("test:lost", func(tx *gorm.DB) {
					if failed && updates.Load() == 2 {
						tx.AddError(injected)
					}
				}))
				amounts := []int{10, 70, 40, 20}
				if failed {
					amounts = []int{10, 20, 30}
				}
				results := make([]bool, len(amounts))
				errs := make([]error, len(amounts))
				for i, amount := range amounts {
					go func() { results[i], errs[i] = TryReserveUserQuota(user.Id, amount) }()
					synctest.Wait()
				}
				assert.Equal(t, len(amounts)-1, GetUsageWriteStats().UserReserves.WaitingItems)
				close(release)
				synctest.Wait()
				require.NoError(t, DB.First(&user, user.Id).Error)
				require.NoError(t, errs[0])
				if failed {
					assert.Equal(t, 40, user.Quota, "the committed batch must not be replayed")
					assert.Equal(t, []bool{true, false, false}, results)
					require.ErrorIs(t, errs[1], injected)
					require.ErrorIs(t, errs[2], injected)
					return
				}
				for _, err := range errs {
					require.NoError(t, err)
				}
				assert.Equal(t, []bool{true, true, false, true}, results)
				assert.Zero(t, user.Quota)
			})
		})
	}
}

func TestWalletProbeCompensatesActiveSubscription(t *testing.T) {
	setupUsageWrites(t, "sqlite")
	useUserCacheMiniRedis(t)
	token := createReserveTestToken(t, 30)
	require.NoError(t, DB.Create(&UserSubscription{UserId: token.UserId, EndTime: common.GetTimestamp() + 3600, Status: "active"}).Error)
	_, err := GetTokenByKey(token.Key, true)
	require.NoError(t, err)
	ok, err := TryReserveWalletToken(token.UserId, token.Id, token.Key, 30)
	require.NoError(t, err)
	require.False(t, ok)
	cached, err := cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	assert.Equal(t, 30, cached.RemainQuota)
	assert.Zero(t, cached.UsedQuota)
	assert.Equal(t, 30, getTokenFromDB(t, token.Id).RemainQuota)
	ok, err = TryReserveTokenQuota(token.Id, token.Key, 30, false)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Zero(t, getTokenFromDB(t, token.Id).RemainQuota)
}

func TestWalletSettlementDebitsOnlyDifference(t *testing.T) {
	setupUsageWrites(t, "sqlite")
	user := User{Username: "settled", Quota: 20}
	require.NoError(t, DB.Create(&user).Error)
	// The first 80 units have already been reserved. An overrun after
	// generation can leave debt, but counts the complete request once.
	require.NoError(t, SettleWalletUsage(user.Id, 30, 110))
	require.Error(t, SettleWalletUsage(user.Id, -10, 10))
	require.Error(t, SettleWalletUsage(user.Id, 20, 10))
	require.ErrorIs(t, SettleWalletUsage(user.Id+1, 1, 1), gorm.ErrRecordNotFound)
	require.NoError(t, DB.First(&user, user.Id).Error)
	assert.Equal(t, -10, user.Quota)
	assert.Equal(t, 110, user.UsedQuota)
	assert.Equal(t, 1, user.RequestCount)
}

func TestQuotaFailureDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			setupUsageWrites(t, dialect)
			server := useUserCacheMiniRedis(t)
			user := createReserveTestUser(t, 100)
			token := createReserveTestToken(t, 100)
			injected := errors.New("lost update acknowledgement")
			var before, after bool
			require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:before", func(tx *gorm.DB) {
				if before {
					tx.AddError(injected)
				}
			}))
			require.NoError(t, DB.Callback().Update().After("gorm:update").Register("test:after", func(tx *gorm.DB) {
				if after {
					tx.AddError(injected)
				}
			}))
			for _, committed := range []bool{false, true} {
				before, after = !committed, committed
				require.NoError(t, populateUserCache(user))
				_, err := GetTokenByKey(token.Key, true)
				require.NoError(t, err)
				ok, err := TryReserveUserQuota(user.Id, 60)
				require.ErrorIs(t, err, injected)
				assert.False(t, ok)
				ok, err = TryReserveTokenQuota(token.Id, token.Key, 60, false)
				require.ErrorIs(t, err, injected)
				assert.False(t, ok)
				assert.False(t, server.Exists(getUserCacheKey(user.Id)))
				assert.False(t, server.Exists(getTokenCacheKey(token.Key)))
				server.FastForward((tokenCacheFenceSeconds + 1) * time.Second)
				want := 100
				if committed {
					want = 40
				}
				cached, err := GetUserCache(user.Id)
				require.NoError(t, err)
				assert.Equal(t, want, cached.Quota)
				key, err := GetTokenByKey(token.Key, false)
				require.NoError(t, err)
				assert.Equal(t, want, key.RemainQuota)
				assert.Equal(t, 100-want, key.UsedQuota)
			}
			before, after = false, false
			// A stale high cache after a Redis outage cannot authorize debt.
			require.NoError(t, common.RDB.HSet(t.Context(), getUserCacheKey(user.Id), "Quota", 100).Err())
			require.NoError(t, common.RDB.HSet(t.Context(), getTokenCacheKey(token.Key), "RemainQuota", 100).Err())
			ok, err := TryReserveUserQuota(user.Id, 50)
			require.NoError(t, err)
			assert.False(t, ok)
			ok, err = TryReserveTokenQuota(token.Id, token.Key, 50, false)
			require.NoError(t, err)
			assert.False(t, ok)
			assert.Equal(t, 40, getUserQuotaFromDB(t, user.Id))
			assert.Equal(t, 40, getTokenFromDB(t, token.Id).RemainQuota)
			for _, adjust := range []func(int, string, int) error{IncreaseTokenQuota, DecreaseTokenQuota} {
				server.FastForward((tokenCacheFenceSeconds + 1) * time.Second)
				_, err = GetTokenByKey(token.Key, true)
				require.NoError(t, err)
				before = true
				require.ErrorIs(t, adjust(token.Id, token.Key, 5), injected)
				require.NoError(t, common.WaitForBillingWorkers(t.Context()))
				assert.False(t, server.Exists(getTokenCacheKey(token.Key)))
				assert.Equal(t, 40, getTokenFromDB(t, token.Id).RemainQuota)
				before = false
				require.ErrorIs(t, adjust(token.Id+100, "", 5), gorm.ErrRecordNotFound)
			}
		})
	}
}

func TestLogPoolDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			setupUsageWrites(t, dialect)
			pool, err := LOG_DB.DB()
			require.NoError(t, err)
			t.Setenv("SQL_MAX_OPEN_CONNS", "5")
			t.Setenv("SQL_MAX_IDLE_CONNS", "3")
			t.Setenv("LOG_SQL_MAX_OPEN_CONNS", "")
			t.Setenv("LOG_SQL_MAX_IDLE_CONNS", "")
			t.Setenv("LOG_SQL_MAX_LIFETIME", "")
			configureLogPool(pool)
			require.Equal(t, 5, GetUsageWriteStats().LogPool.MaxOpen)
			t.Setenv("LOG_SQL_MAX_OPEN_CONNS", "2")
			t.Setenv("LOG_SQL_MAX_IDLE_CONNS", "1")
			t.Setenv("LOG_SQL_MAX_LIFETIME", "120")
			configureLogPool(pool)
			require.Equal(t, 2, GetUsageWriteStats().LogPool.MaxOpen)
			require.NoError(t, createLog(&Log{UserId: 1, Type: LogTypeConsume, RequestId: "pool-check"}))
			var row Log
			require.NoError(t, LOG_DB.Where("request_id = ?", "pool-check").First(&row).Error)
			assert.Equal(t, 1, row.UserId)
			assert.Equal(t, 1, pool.Stats().Idle)
		})
	}
}

func TestWalletBatchDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			setupUsageWrites(t, dialect)
			users := []User{{Username: "batch-a", AffCode: "ba", Quota: 100}, {Username: "batch-b", AffCode: "bb", Quota: 200}}
			require.NoError(t, DB.Create(&users).Error)
			keys := []Token{{UserId: users[0].Id, Key: "batch-a1", RemainQuota: 100}, {UserId: users[1].Id, Key: "batch-b", RemainQuota: 200}, {UserId: users[0].Id, Key: "batch-a2", RemainQuota: 100}}
			require.NoError(t, DB.Create(&keys).Error)
			a := &walletCharge{user: users[0].Id, token: keys[0].Id, debit: 10, usage: 12}
			b := &walletCharge{user: users[1].Id, token: keys[1].Id, debit: 15, usage: 17}
			c := &walletCharge{user: users[0].Id, token: keys[2].Id, debit: 3, usage: 5}
			require.NoError(t, writeWalletCharges(0, []*walletCharge{b, c, a}))
			wrong := &walletCharge{user: users[1].Id, token: keys[2].Id, debit: 8, usage: 9}
			require.ErrorIs(t, writeWalletCharges(0, []*walletCharge{a, wrong}), gorm.ErrRecordNotFound)
			require.NoError(t, a.err)
			require.ErrorIs(t, wrong.err, gorm.ErrRecordNotFound)
			var got []User
			require.NoError(t, DB.Order("id").Find(&got).Error)
			require.Len(t, got, 2)
			assert.Equal(t, []int{77, 29, 3}, []int{got[0].Quota, got[0].UsedQuota, got[0].RequestCount})
			assert.Equal(t, []int{185, 17, 1}, []int{got[1].Quota, got[1].UsedQuota, got[1].RequestCount})
			for i, want := range []int{20, 15, 3} {
				key := getTokenFromDB(t, keys[i].Id)
				assert.Equal(t, want, key.UsedQuota)
				assert.Equal(t, keys[i].RemainQuota-want, key.RemainQuota)
			}
			// The second statement fails. No user charge can escape the transaction.
			failure := errors.New("token update rejected")
			commit := false
			require.NoError(t, DB.Callback().Update().After("gorm:update").Register("test:token_failure", func(tx *gorm.DB) {
				if tx.Statement.Schema.ModelType.Name() != "Token" {
					return
				}
				if commit {
					require.NoError(t, tx.Statement.ConnPool.(gorm.TxCommitter).Commit())
					return
				}
				tx.AddError(failure)
			}))
			require.ErrorIs(t, writeWalletCharges(0, []*walletCharge{a, b}), failure)
			assert.Equal(t, 77, getUserQuotaFromDB(t, a.user))
			assert.Equal(t, 185, getUserQuotaFromDB(t, b.user))
			assert.Equal(t, 80, getTokenFromDB(t, a.token).RemainQuota)
			commit = true
			require.ErrorIs(t, writeWalletCharges(0, []*walletCharge{a, b}), sql.ErrTxDone)
			assert.Equal(t, 67, getUserQuotaFromDB(t, a.user))
			assert.Equal(t, 170, getUserQuotaFromDB(t, b.user))
			assert.Equal(t, 70, getTokenFromDB(t, a.token).RemainQuota)
			assert.Equal(t, 170, getTokenFromDB(t, b.token).RemainQuota)
		})
	}
}

func TestWalletSettlementCacheDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			setupUsageWrites(t, dialect)
			useUserCacheMiniRedis(t)
			user := User{Username: "settle", Quota: 100}
			require.NoError(t, DB.Create(&user).Error)
			keys := []Token{{UserId: user.Id, Key: "one", RemainQuota: 100}, {UserId: user.Id, Key: "two", RemainQuota: 100}}
			require.NoError(t, DB.Create(&keys).Error)
			_, err := GetUserCache(user.Id)
			require.NoError(t, err)
			for _, key := range keys {
				_, err = GetTokenByKey(key.Key, true)
				require.NoError(t, err)
			}
			charge := func(key Token, debit int) *walletCharge {
				return &walletCharge{user: user.Id, token: key.Id, tokenKey: key.Key, debit: debit, usage: debit + 1}
			}
			missing := Token{Id: keys[1].Id + 1, Key: "missing"}
			for _, tc := range []struct {
				items                 []*walletCharge
				wallet, first, second int
				partial               bool
			}{
				{[]*walletCharge{charge(keys[0], 10), charge(keys[0], 7)}, 83, 83, 100, false},
				{[]*walletCharge{charge(keys[0], 3), charge(keys[1], 8)}, 72, 80, 92, false},
				{[]*walletCharge{charge(keys[1], 2), charge(missing, 12)}, 70, 80, 90, true},
			} {
				err := writeWalletSettlements(0, tc.items)
				if tc.partial {
					require.ErrorIs(t, err, gorm.ErrRecordNotFound)
					require.ErrorIs(t, tc.items[1].err, gorm.ErrRecordNotFound)
				} else {
					require.NoError(t, err)
				}
				var workers sync.WaitGroup
				for _, item := range tc.items {
					if item.err == nil {
						workers.Go(item.syncCache)
					}
				}
				workers.Wait()
				require.NoError(t, common.WaitForBillingWorkers(t.Context()))
				cached, err := cacheGetUserBase(user.Id)
				require.NoError(t, err)
				assert.Equal(t, tc.wallet, cached.Quota)
				assert.Equal(t, tc.wallet, getUserQuotaFromDB(t, user.Id))
				for i, remaining := range []int{tc.first, tc.second} {
					token, err := cacheGetTokenByKey(keys[i].Key)
					require.NoError(t, err)
					assert.Equal(t, remaining, token.RemainQuota)
					assert.Equal(t, 100-remaining, token.UsedQuota)
					assert.Equal(t, remaining, getTokenFromDB(t, keys[i].Id).RemainQuota)
				}
			}
		})
	}
}

func TestConsumeLogWindowPreservesEachRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		setupUsageWrites(t, "sqlite")
		old := common.ConsumeLogWaitUS
		common.ConsumeLogWaitUS = 500
		defer func() { common.ConsumeLogWaitUS = old }()
		before := GetUsageWriteStats()
		var group sync.WaitGroup
		for i := range 3 {
			group.Go(func() {
				assert.NoError(t, createLog(&Log{Type: LogTypeConsume, UserId: i + 1, RequestId: fmt.Sprintf("window-%d", i), Quota: i + 1}))
			})
		}
		group.Wait()
		var logs []Log
		require.NoError(t, LOG_DB.Order("user_id").Find(&logs).Error)
		require.Len(t, logs, 3)
		for i, row := range logs {
			assert.Equal(t, i+1, row.Quota)
			assert.Equal(t, fmt.Sprintf("window-%d", i), row.RequestId)
		}
		after := GetUsageWriteStats()
		assert.EqualValues(t, 1, after.Log.Batches-before.Log.Batches)
		assert.Zero(t, after.Log.WaitingItems)
	})
}

func TestWalletHoldDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			setupUsageWrites(t, dialect)
			users := []User{{Username: "hold-a", AffCode: "ha", Quota: 80, AuthVersion: 1}, {Username: "hold-b", AffCode: "hb", Quota: 90, AuthVersion: 1}}
			require.NoError(t, DB.Create(&users).Error)
			keys := []Token{{UserId: users[0].Id, Key: "hold-a", RemainQuota: 100}, {UserId: users[1].Id, Key: "hold-b", RemainQuota: 20}}
			require.NoError(t, DB.Create(&keys).Error)
			a := &walletCharge{user: users[0].Id, token: keys[0].Id, debit: 30}
			b := &walletCharge{user: users[1].Id, token: keys[1].Id, debit: 21}
			require.ErrorIs(t, writeWalletCharges(0, []*walletCharge{b, a}), errWalletCondition)
			require.NoError(t, a.err)
			require.ErrorIs(t, b.err, errWalletCondition)
			assert.Equal(t, 90, getUserQuotaFromDB(t, b.user))
			assert.Equal(t, 20, getTokenFromDB(t, b.token).RemainQuota)
			// The combined amount exceeds the remaining wallet, so only the
			// first request is eligible after the full transaction rolls back.
			c := &walletCharge{user: a.user, token: a.token, debit: 25}
			require.ErrorIs(t, writeWalletCharges(0, []*walletCharge{a, c}), errWalletCondition)
			require.NoError(t, a.err)
			require.ErrorIs(t, c.err, errWalletCondition)
			assert.Equal(t, 20, getUserQuotaFromDB(t, a.user))
			assert.Equal(t, 40, getTokenFromDB(t, a.token).RemainQuota)
			useUserCacheMiniRedis(t)
			_, err := GetUserCache(a.user)
			require.NoError(t, err)
			_, err = GetTokenByKey(keys[0].Key, true)
			require.NoError(t, err)
			sub := UserSubscription{UserId: a.user, Status: "active", EndTime: common.GetTimestamp() + 3600}
			require.NoError(t, DB.Create(&sub).Error)
			ok, err := TryReserveWalletUsage("switch", a.user, a.token, keys[0].Key, 15)
			require.NoError(t, err)
			assert.False(t, ok)
			require.NoError(t, DB.Model(&sub).Update("status", "cancelled").Error)
			ok, err = TryReserveWalletUsage("switch", a.user, a.token, keys[0].Key, 15)
			require.NoError(t, err)
			assert.True(t, ok)
			cached, err := cacheGetUserBase(a.user)
			require.NoError(t, err)
			assert.Equal(t, 5, cached.Quota)
			token, err := cacheGetTokenByKey(keys[0].Key)
			require.NoError(t, err)
			assert.Equal(t, 25, token.RemainQuota)
			require.NoError(t, DB.First(&users[0], a.user).Error)
			assert.Equal(t, 5, users[0].Quota)
			assert.Zero(t, users[0].RequestCount)
			assert.Zero(t, users[0].UsedQuota)
			assert.Equal(t, 25, getTokenFromDB(t, a.token).RemainQuota)
		})
	}
}

func TestWalletReceiptDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			setupUsageWrites(t, dialect)
			previous := common.WalletWriteReceipts
			common.WalletWriteReceipts = true
			t.Cleanup(func() { common.WalletWriteReceipts = previous })
			require.NoError(t, DB.AutoMigrate(&WalletWriteReceipt{}))
			t.Cleanup(func() { assert.NoError(t, DB.Migrator().DropTable(&WalletWriteReceipt{})) })
			user := createReserveTestUser(t, 100)
			key := Token{Key: "receipt-fixture", UserId: user.Id, RemainQuota: 100}
			require.NoError(t, DB.Create(&key).Error)
			// Rejecting the token part of the hold must also remove its receipt.
			ok, err := TryReserveWalletUsage("same-id", user.Id, key.Id+1, "", 10)
			require.NoError(t, err)
			require.False(t, ok)
			ok, err = TryReserveWalletUsage("same-id", user.Id, key.Id, key.Key, 10)
			require.NoError(t, err)
			require.True(t, ok)
			ok, err = TryReserveWalletUsage("same-id", user.Id, key.Id, key.Key, 10)
			require.Error(t, err)
			require.False(t, ok)
			// Commit succeeds but the driver reports an error. The matching
			// primary-database receipt resolves the outcome without replay.
			var lost atomic.Bool
			require.NoError(t, DB.Callback().Update().After("gorm:update").Register("test:receipt", func(tx *gorm.DB) {
				if tx.Statement.Schema.ModelType.Name() == "Token" && lost.CompareAndSwap(false, true) {
					require.NoError(t, tx.Statement.ConnPool.(gorm.TxCommitter).Commit())
				}
			}))
			before := GetUsageWriteStats()
			require.NoError(t, SettleWalletTokenUsage("same-id", user.Id, key.Id, key.Key, 5, 15))
			assert.Equal(t, before.WalletConfirmedAfterError+1, GetUsageWriteStats().WalletConfirmedAfterError)
			require.Error(t, SettleWalletTokenUsage("same-id", user.Id, key.Id, key.Key, 5, 15))
			require.Error(t, SettleWalletTokenUsage("same-id", user.Id, key.Id, key.Key, 15, 25))
			duplicate := &walletCharge{requestID: "same-id", user: user.Id, token: key.Id, debit: 5, usage: 15}
			next := &walletCharge{requestID: "new-id", user: user.Id, token: key.Id, debit: 8, usage: 8}
			require.Error(t, writeWalletCharges(0, []*walletCharge{duplicate, next}))
			require.Error(t, duplicate.err)
			require.NoError(t, next.err)
			var receipts []WalletWriteReceipt
			require.NoError(t, DB.Find(&receipts).Error)
			require.Len(t, receipts, 3)
			require.NoError(t, DB.First(&user, user.Id).Error)
			assert.Equal(t, 77, user.Quota)
			assert.Equal(t, 23, user.UsedQuota)
			assert.Equal(t, 2, user.RequestCount)
			assert.Equal(t, 77, getTokenFromDB(t, key.Id).RemainQuota)
		})
	}
}
