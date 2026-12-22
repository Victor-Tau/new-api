package router

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TestRelayLoad is opt-in. Use a disposable local PG instance and, optionally,
// a fresh Redis socket. Neither the application's DSNs nor its Redis client
// are used. Each invocation owns one schema in the relay_benchmark database.
func TestRelayLoad(t *testing.T) {
	engine, admin := newRelayLoadGateway(t, false)
	for _, mode := range []string{"db", "redis"} {
		t.Run(mode, func(t *testing.T) {
			var costs relayRedisCosts
			if mode == "redis" {
				addr := os.Getenv("TEST_RELAY_REDIS_SOCKET")
				if addr == "" {
					t.Skip("set TEST_RELAY_REDIS_SOCKET for warm cache tests")
				}
				require.True(t, filepath.IsAbs(addr))
				client := redis.NewClient(&redis.Options{Network: "unix", Addr: addr, PoolSize: 8})
				t.Cleanup(func() { common.RedisEnabled = false; assert.NoError(t, client.Close()) })
				n, err := client.DBSize(t.Context()).Result()
				require.NoError(t, err)
				require.Zero(t, n, "use an empty, disposable Redis instance")
				client.AddHook(&costs)
				common.RDB, common.RedisEnabled = client, true
			}
			cases := []relayLoadCase{
				{"paced_hot", 8, 96}, {"paced_users", 8, 96},
				{"hot", 8, 96}, {"tokens", 8, 96}, {"users", 8, 96}, {"channels", 8, 96},
				{"same_lane", 8, 96}, {"different_lanes", 8, 96}, {"messages", 8, 96},
				{"sse", 1, 1}, {"sse", 8, 8}, {"sse", 32, 32}, {"messages_sse", 8, 8},
				{"slow_reader", 8, 8}, {"cancel", 8, 8}, {"burst_finish", 16, 16}, {"burst_finish", 32, 32},
				{"hot", 32, 384}, {"users", 32, 384},
				{"mixed", 20, 200}, {"mixed", 40, 400}, {"trusted", 8, 96}, {"subscription", 8, 96},
			}
			if os.Getenv("TEST_RELAY_LONG_STREAM") == "1" {
				cases = append(cases, relayLoadCase{"sustained", 8, 8})
			}
			for _, test := range cases {
				t.Run(fmt.Sprintf("%s_%d", test.name, test.workers), func(t *testing.T) {
					test.run(t, engine, admin, &costs)
				})
			}
		})
	}
}

func newRelayLoadGateway(t *testing.T, peer bool) (*gin.Engine, *sql.DB) {
	t.Helper()
	socket := os.Getenv("TEST_RELAY_PG_SOCKET")
	if socket == "" {
		t.Skip("set TEST_RELAY_PG_SOCKET to the isolated PostgreSQL socket directory")
	}
	require.True(t, filepath.IsAbs(socket))
	dsn := "postgres:///relay_benchmark?sslmode=disable&host=" + url.QueryEscape(socket)
	admin, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	admin.SetMaxOpenConns(1)
	t.Cleanup(func() { assert.NoError(t, admin.Close()) })
	schema := fmt.Sprintf("relay_test_%d", os.Getpid())
	if peer {
		schema = fmt.Sprintf("relay_test_%d", os.Getppid())
	} else {
		_, err = admin.Exec("CREATE SCHEMA " + schema)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, err := admin.Exec("DROP SCHEMA " + schema + " CASCADE")
			assert.NoError(t, err)
		})
		bootstrap, err := gorm.Open(postgres.New(postgres.Config{Conn: admin}))
		require.NoError(t, err)
		require.NoError(t, bootstrap.Table(schema+".options").AutoMigrate(&model.Option{}))
	}
	dsn += "&search_path=" + schema
	t.Setenv("SQL_DSN", dsn)
	pools := os.Getenv("TEST_RELAY_POOLS")
	if pools == "" {
		pools = "8/8"
	}
	mainLimit, logLimit, ok := strings.Cut(pools, "/")
	require.True(t, ok)
	mainMax, err := strconv.Atoi(mainLimit)
	require.NoError(t, err)
	require.Positive(t, mainMax)
	logMax, err := strconv.Atoi(logLimit)
	require.NoError(t, err)
	require.GreaterOrEqual(t, logMax, 0)
	require.LessOrEqual(t, mainMax, 32)
	require.LessOrEqual(t, logMax, 8)
	t.Setenv("SQL_MAX_OPEN_CONNS", mainLimit)
	t.Setenv("SQL_MAX_IDLE_CONNS", mainLimit)
	t.Setenv("LOG_SQL_DSN", dsn)
	if logMax == 0 {
		t.Setenv("LOG_SQL_DSN", "")
	}
	t.Setenv("LOG_SQL_MAX_OPEN_CONNS", logLimit)
	t.Setenv("LOG_SQL_MAX_IDLE_CONNS", logLimit)

	oldReceipts := common.WalletWriteReceipts
	t.Cleanup(func() { common.WalletWriteReceipts = oldReceipts })
	common.WalletWriteReceipts = common.GetEnvOrDefaultBool("WALLET_WRITE_RECEIPTS", false)
	lanes, wait := common.ConsumeLogLanes, common.ConsumeLogWaitUS
	t.Cleanup(func() { common.ConsumeLogLanes, common.ConsumeLogWaitUS = lanes, wait })
	common.ConsumeLogLanes = common.GetEnvOrDefault("CONSUME_LOG_LANES", 4)
	common.ConsumeLogWaitUS = common.GetEnvOrDefault("CONSUME_LOG_WAIT_US", 0)
	require.GreaterOrEqual(t, common.ConsumeLogLanes, 1)
	require.LessOrEqual(t, common.ConsumeLogLanes, 4)
	require.GreaterOrEqual(t, common.ConsumeLogWaitUS, 0)
	require.LessOrEqual(t, common.ConsumeLogWaitUS, 1000)
	db, logs, cache := model.DB, model.LOG_DB, model.CacheQuotaData
	mainType, logType := common.MainDatabaseType(), common.LogDatabaseType()
	master, memory, batch := common.IsMasterNode, common.MemoryCacheEnabled, common.BatchUpdateEnabled
	consume, export, timeout := common.LogConsumeEnabled, common.DataExportEnabled, constant.StreamingTimeout
	trust, retries := operation_setting.GetQuotaSetting().TrustQuotaUSD, common.RetryTimes
	countTokens := constant.CountToken
	rdb, enabled, syncFrequency := common.RDB, common.RedisEnabled, common.SyncFrequency
	idle, idlePerHost := common.RelayMaxIdleConns, common.RelayMaxIdleConnsPerHost
	t.Cleanup(func() {
		model.DB, model.LOG_DB, model.CacheQuotaData = db, logs, cache
		common.SetDatabaseTypes(mainType, logType)
		common.IsMasterNode, common.MemoryCacheEnabled, common.BatchUpdateEnabled = master, memory, batch
		common.LogConsumeEnabled, common.DataExportEnabled, constant.StreamingTimeout = consume, export, timeout
		operation_setting.GetQuotaSetting().TrustQuotaUSD, common.RetryTimes = trust, retries
		constant.CountToken = countTokens
		common.RDB, common.RedisEnabled, common.SyncFrequency = rdb, enabled, syncFrequency
		common.RelayMaxIdleConns, common.RelayMaxIdleConnsPerHost = idle, idlePerHost
	})
	common.IsMasterNode, common.MemoryCacheEnabled, common.BatchUpdateEnabled = false, true, false
	common.LogConsumeEnabled, common.DataExportEnabled, constant.StreamingTimeout = true, true, 10
	operation_setting.GetQuotaSetting().TrustQuotaUSD, common.RetryTimes = 0, 0
	constant.CountToken = true
	tokenkit.Count(relayTestModel, "hello there")
	common.RDB, common.RedisEnabled, common.SyncFrequency = nil, false, 600
	common.RelayMaxIdleConns, common.RelayMaxIdleConnsPerHost = 500, 100
	model.CacheQuotaData = make(map[string]*model.QuotaData)
	require.NoError(t, model.InitDB())
	require.NoError(t, model.InitLogDB())
	limits := map[*gorm.DB]int{model.DB: mainMax}
	if logMax > 0 {
		require.NotSame(t, model.DB, model.LOG_DB)
		limits[model.LOG_DB] = logMax
	} else {
		require.Same(t, model.DB, model.LOG_DB)
	}
	for db, limit := range limits {
		pool, err := db.DB()
		require.NoError(t, err)
		require.Equal(t, limit, pool.Stats().MaxOpenConnections)
		t.Cleanup(func() { assert.NoError(t, pool.Close()) })
	}
	if !peer {
		require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.Log{}, &model.QuotaData{}, &model.Option{}, &model.UserSubscription{}, &model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}, &model.UserAccessToken{}))
		if common.WalletWriteReceipts {
			require.NoError(t, model.DB.AutoMigrate(&model.WalletWriteReceipt{}))
		}
	}
	require.NoError(t, i18n.Init())
	ratio_setting.InitRatioSettings()
	service.InitHttpClient()
	t.Cleanup(service.GetHttpClient().CloseIdleConnections)
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetRelayRouter(engine)
	return engine, admin
}

// Count logical client calls, including NOSCRIPT fallbacks. Internal driver
// retries are not visible to hooks. Do not capture keys or command arguments.
type relayRedisCosts struct {
	calls, commands, eval, evalsha atomic.Int64
}

func (r *relayRedisCosts) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	r.calls.Add(1)
	r.commands.Add(1)
	switch cmd.Name() {
	case "eval":
		r.eval.Add(1)
	case "evalsha":
		r.evalsha.Add(1)
	}
	return ctx, nil
}
func (*relayRedisCosts) AfterProcess(context.Context, redis.Cmder) error { return nil }
func (r *relayRedisCosts) BeforeProcessPipeline(ctx context.Context, cmds []redis.Cmder) (context.Context, error) {
	r.calls.Add(1)
	r.commands.Add(int64(len(cmds)))
	return ctx, nil
}
func (*relayRedisCosts) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

const relayLoadBalance = 1_000_000

type relayLoadCase struct {
	name              string
	workers, requests int
}

type relayLoadResult struct {
	requestID       string
	status          int
	userID, tokenID int
	dispatchDelay   time.Duration
	latency         time.Duration
	first           time.Time
	gaps            []time.Duration
	err             error
}

// Measure calls into net/http, including socket backpressure and scheduling.
// Flush time is a server observation, not an acknowledgement by the client.
type relayLoadWriter struct {
	http.ResponseWriter
	longest         time.Duration
	lastFlush, exit time.Time
}

func (w *relayLoadWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *relayLoadWriter) Write(p []byte) (int, error) {
	start := time.Now()
	n, err := w.ResponseWriter.Write(p)
	w.longest = max(w.longest, time.Since(start))
	return n, err
}

func (w *relayLoadWriter) Flush() {
	start := time.Now()
	w.ResponseWriter.(http.Flusher).Flush()
	w.lastFlush = time.Now()
	w.longest = max(w.longest, w.lastFlush.Sub(start))
}

// The fixed successful fixture reserves a small input charge and then pays a
// larger final charge. Measure both updates including GORM transaction time.
type quotaTiming struct {
	count  atomic.Int64
	micros atomic.Int64
}

func observeRelaySQL(t *testing.T) (map[string]*quotaTiming, *atomic.Int64) {
	t.Helper()
	phases := map[string]*quotaTiming{"reserve_user": {}, "reserve_token": {}, "settle_user": {}, "settle_token": {}}
	reads := new(atomic.Int64)
	callbacks := model.DB.Callback()
	require.NoError(t, callbacks.Query().After("gorm:query").Register("load:reads", func(tx *gorm.DB) {
		// GORM also executes query callbacks when rendering a subquery
		// inside UPDATE. That step does not send a standalone SELECT.
		if !tx.DryRun {
			reads.Add(1)
		}
	}))
	require.NoError(t, callbacks.Update().Before("gorm:begin_transaction").Register("load:start", func(tx *gorm.DB) {
		tx.Statement.Settings.Store("load:start", time.Now())
	}))
	require.NoError(t, callbacks.Update().After("gorm:commit_or_rollback_transaction").Register("load:finish", func(tx *gorm.DB) {
		if tx.Statement.Table != "users" && tx.Statement.Table != "tokens" {
			return // quota_data also increments a column named quota.
		}
		values, _ := tx.Statement.Dest.(map[string]any)
		column, subject := "quota", "user"
		if tx.Statement.Table == "tokens" {
			column, subject = "remain_quota", "token"
		}
		expr, ok := values[column].(clause.Expr)
		if !ok || len(expr.Vars) == 0 {
			return
		}
		phase := "settle_"
		delta, _ := expr.Vars[0].(int)
		// Reservations use a balance predicate or a negative delta.
		// The fixed settlement fixture uses a positive subtraction.
		if strings.Contains(tx.Statement.SQL.String(), ">=") || delta < 0 {
			phase = "reserve_"
		}
		start, _ := tx.Statement.Settings.Load("load:start")
		timing := phases[phase+subject]
		timing.count.Add(1)
		timing.micros.Add(time.Since(start.(time.Time)).Microseconds())
	}))
	t.Cleanup(func() {
		assert.NoError(t, callbacks.Query().Remove("load:reads"))
		assert.NoError(t, callbacks.Update().Remove("load:start"))
		assert.NoError(t, callbacks.Update().Remove("load:finish"))
	})
	return phases, reads
}

// Flush only the private benchmark backends. Without that barrier a short
// scenario can inherit the previous scenario's delayed statistics. Dead
// tuples are estimates and may decrease as pages are pruned.
type relayTableStats struct {
	Updates int64 `json:"updates"`
	HOT     int64 `json:"hot"`
	Dead    int64 `json:"dead"`
}

func relayTables(t *testing.T) map[string]relayTableStats {
	t.Helper()
	pool, err := model.DB.DB()
	require.NoError(t, err)
	var supported bool
	require.NoError(t, pool.QueryRow("SELECT to_regprocedure('pg_catalog.pg_stat_force_next_flush()') IS NOT NULL").Scan(&supported))
	if !supported {
		return nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var conns []*sql.Conn
	for range pool.Stats().OpenConnections {
		conn, err := pool.Conn(ctx)
		require.NoError(t, err)
		defer conn.Close()
		conns = append(conns, conn)
	}
	for _, conn := range conns {
		_, err = conn.ExecContext(ctx, "SELECT pg_stat_force_next_flush()")
		require.NoError(t, err)
	}
	rows, err := conns[0].QueryContext(ctx, "SELECT relname,n_tup_upd,n_tup_hot_upd,n_dead_tup FROM pg_stat_user_tables WHERE schemaname=current_schema() AND relname IN ('users','tokens','channels')")
	require.NoError(t, err)
	defer rows.Close()
	stats := make(map[string]relayTableStats)
	for rows.Next() {
		var name string
		var row relayTableStats
		require.NoError(t, rows.Scan(&name, &row.Updates, &row.HOT, &row.Dead))
		stats[name] = row
	}
	require.NoError(t, rows.Err())
	require.Len(t, stats, 3)
	return stats
}

func (test relayLoadCase) run(t *testing.T, engine *gin.Engine, admin *sql.DB, costs *relayRedisCosts) {
	// Each streaming worker opens one stream. Short-request workers run
	// sequential calls, with either an open schedule or a closed loop.
	stream := test.requests == test.workers
	trusted := test.name == "trusted"
	subscription := test.name == "subscription"
	if trusted {
		setting := operation_setting.GetQuotaSetting()
		old := setting.TrustQuotaUSD
		setting.TrustQuotaUSD = 0.01
		t.Cleanup(func() { setting.TrustQuotaUSD = old })
	}
	paced := strings.HasPrefix(test.name, "paced_")
	frames, interval, sampleInterval := 4, 12*time.Millisecond, 3*time.Millisecond
	if test.name == "sustained" {
		frames, interval, sampleInterval = 61, time.Second, time.Second
	}
	idleGoroutines := runtime.NumGoroutine()
	claude := strings.HasPrefix(test.name, "messages")
	path, channelType := "/v1/chat/completions", constant.ChannelTypeOpenAI
	if claude {
		path, channelType = "/v1/messages", constant.ChannelTypeAnthropic
	}
	// The mock identifies its frames through the standard upstream request ID.
	// This pairs client timestamps with the correct generation even out of order.
	var issued, upstreamConns atomic.Int64
	sent := make([]time.Time, test.requests)
	finished := make([]time.Time, test.requests)
	var started atomic.Int64
	allStarted := make(chan struct{})
	release := make(chan struct{})
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		streaming := stream
		if test.name == "mixed" {
			var request struct {
				Stream bool `json:"stream"`
			}
			if err := common.DecodeJson(r.Body, &request); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			streaming = request.Stream
		} else {
			_, _ = io.Copy(io.Discard, r.Body)
		}
		idx := int(issued.Add(1)) - 1
		if idx >= test.requests {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set(common.RequestIdKey, strconv.Itoa(idx+1))
		time.Sleep(2 * time.Millisecond)
		if !streaming {
			w.Header().Set("Content-Type", "application/json")
			finished[idx] = time.Now()
			if claude {
				_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"gpt-4o-mini","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":1000,"output_tokens":2000}}`)
			} else {
				_, _ = io.WriteString(w, chatReply)
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		frame, tail, _ := strings.Cut(chatStream, "\n\n")
		if claude {
			_, _ = fmt.Fprint(w, "data: "+`{"type":"message_start","message":{"id":"msg_1","type":"message","model":"gpt-4o-mini","role":"assistant","content":[],"usage":{"input_tokens":1000,"output_tokens":0}}}`+"\n\n")
			frame = "data: " + `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`
			tail = "data: " + `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2000}}` + "\n\ndata: " + `{"type":"message_stop"}` + "\n\n"
		}
		if test.name == "slow_reader" {
			// A handful of tiny frames fit in the kernel buffers even when
			// the client stops reading. Pad a non-billable JSON field.
			frame = strings.Replace(frame, "{", `{"padding":"`+strings.Repeat("x", 48<<10)+`",`, 1)
		}
		sent[idx] = time.Now()
		_, _ = io.WriteString(w, frame+"\n\n")
		flusher.Flush()
		if started.Add(1) == int64(test.workers) {
			close(allStarted)
		}
		if test.name == "burst_finish" {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		for range frames - 1 {
			select {
			case <-time.After(interval):
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, frame+"\n\n")
			flusher.Flush()
		}
		finished[idx] = time.Now()
		_, _ = io.WriteString(w, tail)
	}))
	upstream.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			upstreamConns.Add(1)
		}
	}
	upstream.Start()
	defer upstream.Close()
	if test.name == "burst_finish" {
		// Flush an actual previous-hour bucket while all new streams are open.
		model.LogQuotaData(model.QuotaDataLogParams{UserID: 0, ModelName: "prior", CreatedAt: 3600, Quota: 1})
	}
	require.NoError(t, model.DB.Where("1=1").Delete(&model.Ability{}).Error)
	require.NoError(t, model.DB.Where("1=1").Delete(&model.Channel{}).Error)
	nchannels := 1
	if test.name == "channels" {
		nchannels = 4
	}
	for range nchannels {
		channel := model.Channel{Type: channelType, Key: "fixture", Name: "load", Models: relayTestModel, Group: common.BaseVIPGroup, Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL}
		require.NoError(t, model.DB.Create(&channel).Error)
		require.NoError(t, channel.AddAbilities(nil))
	}
	model.InitChannelCache()
	users := make([]model.User, test.workers)
	tokens := make([]model.Token, test.workers)
	var lastID int
	require.NoError(t, model.DB.Model(&model.User{}).Select("COALESCE(MAX(id),0)").Scan(&lastID).Error)
	for i := range users {
		name := fmt.Sprintf("load%d", lastID+i+1)
		users[i] = model.User{Username: name, AffCode: name, Group: "VIP2", Status: common.UserStatusEnabled, Quota: relayLoadBalance}
		require.NoError(t, model.DB.Create(&users[i]).Error)
		uid := users[i].Id
		if test.name == "tokens" {
			uid = users[0].Id
		}
		tokens[i] = model.Token{UserId: uid, Key: "fixture" + name, Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: relayLoadBalance}
		require.NoError(t, model.DB.Create(&tokens[i]).Error)
		if common.RedisEnabled {
			_, err := model.GetUserCache(uid)
			require.NoError(t, err)
			_, err = model.GetTokenByKey(tokens[i].Key, false)
			require.NoError(t, err)
		}
	}
	if subscription {
		plan := model.SubscriptionPlan{Title: "load", Enabled: true, TotalAmount: relayLoadBalance, QuotaResetPeriod: model.SubscriptionResetNever}
		require.NoError(t, model.DB.Create(&plan).Error)
		now := common.GetTimestamp()
		require.NoError(t, model.DB.Create(&model.UserSubscription{UserId: users[0].Id, PlanId: plan.Id, AmountTotal: relayLoadBalance, StartTime: now, EndTime: now + 3600, Status: "active"}).Error)
		t.Cleanup(func() { _ = model.PurgeSubscriptionPlanCache() })
	}
	var completed sync.Map
	gateway := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probe := &relayLoadWriter{ResponseWriter: w}
		engine.ServeHTTP(probe, r)
		probe.exit = time.Now()
		completed.Store(w.Header().Get(common.RequestIdKey), probe)
	}))
	if test.name == "slow_reader" {
		gateway.Config.ConnState = func(conn net.Conn, state http.ConnState) {
			if state == http.StateNew {
				assert.NoError(t, conn.(*net.TCPConn).SetWriteBuffer(4096))
			}
		}
	}
	gateway.Start()
	defer gateway.Close()
	client := gateway.Client()
	client.Timeout = 12*time.Second + time.Duration(frames)*interval
	transport := client.Transport.(*http.Transport)
	transport.MaxIdleConnsPerHost = test.workers
	if test.name == "slow_reader" {
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := new(net.Dialer).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if err := conn.(*net.TCPConn).SetReadBuffer(8192); err != nil {
				conn.Close()
				return nil, err
			}
			return conn, nil
		}
	}
	body := strings.Replace(relayTestBody, "hello there", strings.Repeat("hello there ", 16), 1)
	streamBody := strings.TrimSuffix(body, "}") + `,"stream":true}`
	results := make([]relayLoadResult, test.requests)
	tablesBefore := relayTables(t)
	var walStart string
	require.NoError(t, admin.QueryRow("select pg_current_wal_insert_lsn()").Scan(&walStart))
	var locks, samples atomic.Int64
	sampleCtx, stop := context.WithCancel(t.Context())
	var sampler sync.WaitGroup
	sampler.Go(func() {
		ticker := time.NewTicker(sampleInterval)
		defer ticker.Stop()
		for {
			select {
			case <-sampleCtx.Done():
				return
			case <-ticker.C:
				var n int64
				if err := admin.QueryRow("SELECT count(*) FROM pg_locks JOIN pg_stat_activity USING (pid) WHERE datname = current_database() AND NOT granted AND locktype IN ('tuple','transactionid')").Scan(&n); err != nil {
					t.Error(err)
					return
				}
				locks.Add(n)
				samples.Add(1)
			}
		}
	})
	calls, commands := costs.calls.Load(), costs.commands.Load()
	eval, evalsha := costs.eval.Load(), costs.evalsha.Load()
	before := model.GetUsageWriteStats()
	phases, reads := observeRelaySQL(t)
	var mem, live, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&mem)
	goroutines := runtime.NumGoroutine()
	var group sync.WaitGroup
	start := time.Now()
	for worker := range test.workers {
		key := 0
		switch test.name {
		case "mixed":
			// 10% of workers share the hot account. Each other worker has its own.
			key = max(worker-test.workers/10+1, 0)
		case "tokens", "users", "channels", "paced_users":
			key = worker
		case "same_lane":
			key = (worker % 2) * 4
		case "different_lanes":
			key = worker % 2
		}
		group.Go(func() {
			for i := worker; i < test.requests; i += test.workers {
				var delay time.Duration
				if paced {
					// 125 requests/s with at most eight in flight. Report missed
					// deadlines instead of creating unlimited catch-up goroutines.
					due := start.Add(time.Duration(i) * 8 * time.Millisecond)
					time.Sleep(time.Until(due))
					delay = time.Since(due)
				}
				streaming := stream || test.name == "mixed" && (i/test.workers+worker)%10 < 7
				payload := body
				if streaming {
					payload = streamBody
				}
				result := test.send(client, gateway.URL+path, payload, tokens[key].Key, streaming, frames)
				result.userID, result.tokenID = tokens[key].UserId, tokens[key].Id
				result.dispatchDelay = delay
				results[i] = result
			}
		})
	}
	peak := 0
	var heapSamples, workerSamples []int64
	if test.name == "sustained" {
		select {
		case <-allStarted:
			// Sample only after all streams are live and well before the
			// final frame. Use the same GC boundary as the idle measurement.
			for range 5 {
				time.Sleep(10 * time.Second)
				runtime.GC()
				runtime.ReadMemStats(&live)
				heapSamples = append(heapSamples, (int64(live.Alloc)-int64(mem.Alloc))/int64(test.workers))
				workerSamples = append(workerSamples, int64(runtime.NumGoroutine()-goroutines))
			}
		case <-time.After(5 * time.Second):
			t.Error("not all sustained streams opened")
		}
	}
	if test.name == "burst_finish" {
		select {
		case <-allStarted:
			model.SaveQuotaDataCache()
			runtime.GC()
			runtime.ReadMemStats(&live)
			peak = runtime.NumGoroutine() - goroutines
		case <-time.After(5 * time.Second):
			t.Error("streams did not reach the upstream")
		}
		close(release)
	}
	group.Wait()
	elapsed := time.Since(start)
	var settled time.Duration
	gateway.Close()
	upstream.Close()
	stop()
	sampler.Wait()
	require.Eventually(t, func() bool { return gopool.WorkerCount() == 0 }, 5*time.Second, time.Millisecond)
	if test.name == "sustained" {
		runtime.GC()
	}
	runtime.ReadMemStats(&after)
	redisCosts := map[string]int64{"calls": costs.calls.Load() - calls, "commands": costs.commands.Load() - commands, "eval": costs.eval.Load() - eval, "evalsha": costs.evalsha.Load() - evalsha}
	stats := model.GetUsageWriteStats()
	readCount := reads.Load()
	model.SaveQuotaDataCache()
	var wal int64
	require.NoError(t, admin.QueryRow("select pg_wal_lsn_diff(pg_current_wal_insert_lsn(),$1)::bigint", walStart).Scan(&wal))
	tables := relayTables(t)
	for name, row := range tables {
		prev := tablesBefore[name]
		row.Updates -= prev.Updates
		row.HOT -= prev.HOT
		row.Dead -= prev.Dead
		tables[name] = row
	}
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("user_id > ? AND type = ?", lastID, model.LogTypeConsume).Find(&logs).Error)
	byRequest := map[string]model.Log{}
	for _, row := range logs {
		byRequest[row.RequestId] = row
	}
	var latency, gaps, lag, settle, dispatch []time.Duration
	var short, streams, streamTail, clientWrite, postFlush []time.Duration
	for _, result := range results {
		require.NoError(t, result.err)
		require.Equal(t, http.StatusOK, result.status)
		row, found := byRequest[result.requestID]
		require.True(t, found, "missing charge %s", result.requestID)
		delete(byRequest, result.requestID)
		require.Equal(t, result.userID, row.UserId)
		require.Equal(t, result.tokenID, row.TokenId)
		if paced {
			dispatch = append(dispatch, result.dispatchDelay)
		}
		idx, err := strconv.Atoi(row.UpstreamRequestId)
		require.NoError(t, err)
		require.Greater(t, idx, 0)
		require.LessOrEqual(t, idx, len(sent))
		value, ok := completed.Load(result.requestID)
		require.True(t, ok)
		probe := value.(*relayLoadWriter)
		settled = max(settled, probe.exit.Sub(start))
		if !finished[idx-1].IsZero() {
			settle = append(settle, probe.exit.Sub(finished[idx-1]))
		}
		if sent[idx-1].IsZero() {
			short = append(short, result.latency)
		} else {
			require.False(t, probe.lastFlush.IsZero())
			clientWrite = append(clientWrite, probe.longest)
			streams = append(streams, result.latency)
			if !finished[idx-1].IsZero() {
				streamTail = append(streamTail, probe.exit.Sub(finished[idx-1]))
				postFlush = append(postFlush, probe.exit.Sub(probe.lastFlush))
			}
			require.False(t, result.first.IsZero())
			lag = append(lag, result.first.Sub(sent[idx-1]))
			gaps = append(gaps, result.gaps...)
		}
		if test.name != "cancel" {
			require.Equal(t, 1000, row.PromptTokens)
			require.Equal(t, 2000, row.CompletionTokens)
			// With this fixture's default gpt-4o-mini ratios and no
			// group discount, (1000 + 4*2000) * 0.075 = 675 units.
			// Check independently of the ledger sums below.
			require.Equal(t, 675, row.Quota, "request %s", result.requestID)
		}
		latency = append(latency, result.latency)
	}
	require.Len(t, logs, test.requests)
	require.EqualValues(t, test.requests, issued.Load())
	if test.name == "mixed" {
		require.Len(t, lag, test.requests*7/10)
		require.Len(t, short, test.requests*3/10)
	}
	verifyRelayCharges(t, lastID, logs, subscription)
	if common.WalletWriteReceipts && !subscription && test.name != "cancel" {
		verifyRelayReceipts(t, lastID, logs, trusted)
	}
	for _, stat := range []model.WriteBatchStats{stats.User, stats.Channel, stats.Log, stats.UserReserves, stats.TokenReserves, stats.UserDebits, stats.TokenDebits, stats.WalletSettlements, stats.WalletCharges, stats.WalletHolds} {
		require.Zero(t, stat.WaitingItems+stat.WaitingBatches+stat.ActiveBatches)
	}
	var logWait, logCount int64
	var logMax int
	if stats.LogPool != nil {
		logWait = stats.LogPool.WaitMicros - before.LogPool.WaitMicros
		logCount = stats.LogPool.WaitCount - before.LogPool.WaitCount
		logMax = stats.LogPool.MaxOpen
	}
	metrics := map[string]any{
		"receipts":  common.WalletWriteReceipts,
		"log_lanes": common.ConsumeLogLanes, "log_wait_target_us": common.ConsumeLogWaitUS, "main_limit": stats.MainPool.MaxOpen, "log_limit": logMax, "shared_pool": stats.SharedPool,
		"redis": redisCosts, "streams": len(lag), "reads": readCount, "dispatch_us": relayPercentiles(dispatch), "settled_qps": float64(len(logs)) / settled.Seconds(),
		"case": t.Name(), "ok": len(logs), "qps": float64(len(logs)) / elapsed.Seconds(),
		"latency_us": relayPercentiles(latency), "first_lag_us": relayPercentiles(lag), "gap_us": relayPercentiles(gaps), "tail_us": relayPercentiles(settle),
		"short_us": relayPercentiles(short), "stream_us": relayPercentiles(streams), "stream_tail_us": relayPercentiles(streamTail),
		"max_write_us": relayPercentiles(clientWrite), "post_flush_us": relayPercentiles(postFlush), "hold": batchWindow(before.WalletHolds, stats.WalletHolds),
		"user": batchWindow(before.WalletCharges, stats.WalletCharges), "channel": batchWindow(before.Channel, stats.Channel), "log": batchWindow(before.Log, stats.Log),
		"main_wait_us": stats.MainPool.WaitMicros - before.MainPool.WaitMicros, "main_waits": stats.MainPool.WaitCount - before.MainPool.WaitCount,
		"log_wait_us": logWait, "log_waits": logCount,
		"tables": tables, "wal": wal, "lock_wait_samples": locks.Load(), "samples": samples.Load(), "connections": upstreamConns.Load(),
		"alloc_per_req": (after.TotalAlloc - mem.TotalAlloc) / uint64(len(logs)), "gc": after.NumGC - mem.NumGC, "goroutines_after_delta": runtime.NumGoroutine() - idleGoroutines,
	}
	if test.name != "cancel" && !subscription {
		for name, window := range map[string][]int64{
			"reserve_user":  batchWindow(before.WalletHolds, stats.WalletHolds),
			"reserve_token": batchWindow(before.WalletHolds, stats.WalletHolds),
			"settle_user":   batchWindow(before.WalletCharges, stats.WalletCharges),
			"settle_token":  batchWindow(before.WalletCharges, stats.WalletCharges),
		} {
			expected := test.requests
			if trusted && strings.HasPrefix(name, "reserve_") {
				expected = 0
			}
			require.EqualValues(t, expected, window[0], name)
			require.Equal(t, window[1], phases[name].count.Load(), name)
		}
		if common.RedisEnabled {
			// burst_finish explicitly flushes one prior-hour dashboard row
			// inside the timed window while the upstream is paused.
			var expectedReads int64
			if trusted {
				expectedReads = int64(test.requests)
			} else if test.name == "burst_finish" {
				expectedReads = 1
			}
			require.Equal(t, expectedReads, readCount)
		}
	}
	for name, phase := range phases {
		metrics[name] = []int64{phase.count.Load(), phase.micros.Load()}
		if test.name != "cancel" && !subscription && !(trusted && strings.HasPrefix(name, "reserve_")) {
			require.Positive(t, phase.count.Load(), name)
			require.LessOrEqual(t, phase.count.Load(), int64(test.requests), name)
		}
	}
	if peak > 0 {
		metrics["live_bytes_per_stream"] = (int64(live.Alloc) - int64(mem.Alloc)) / int64(test.workers)
		metrics["live_goroutines"] = peak
	}
	if len(heapSamples) > 0 {
		metrics["live_bytes_samples_per_stream"] = heapSamples
		metrics["live_goroutines_samples"] = workerSamples
		metrics["heap_after_delta"] = int64(after.Alloc) - int64(mem.Alloc)
	}
	data, err := common.Marshal(metrics)
	require.NoError(t, err)
	t.Logf("RELAY_RESULT %s", data)
}

func (test relayLoadCase) send(client *http.Client, target, body, key string, stream bool, frames int) (result relayLoadResult) {
	start := time.Now()
	req, err := http.NewRequest(http.MethodPost, target, strings.NewReader(body))
	if err != nil {
		result.err = err
		return
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		result.err = err
		return
	}
	defer resp.Body.Close()
	result.status = resp.StatusCode
	result.requestID = resp.Header.Get(common.RequestIdKey)
	if resp.StatusCode != http.StatusOK {
		result.err = fmt.Errorf("gateway HTTP %d, request %s", result.status, result.requestID)
		return
	}
	if stream {
		scanner := bufio.NewScanner(resp.Body)
		var last time.Time
		var terminals int
		for scanner.Scan() {
			line := scanner.Text()
			if line == "data: [DONE]" || (strings.HasPrefix(line, "data:") && strings.Contains(line, `"type":"message_stop"`)) {
				terminals++
			}
			if !strings.HasPrefix(line, "data:") || !strings.Contains(line, `"hi"`) {
				continue
			}
			now := time.Now()
			if last.IsZero() {
				result.first = now
			} else {
				result.gaps = append(result.gaps, now.Sub(last))
			}
			last = now
			if test.name == "cancel" {
				break
			}
			if test.name == "slow_reader" {
				time.Sleep(20 * time.Millisecond)
			}
		}
		result.err = scanner.Err()
		if test.name != "cancel" && (len(result.gaps) != frames-1 || terminals != 1) {
			result.err = fmt.Errorf("expected %d content frames and one terminal, got %d and %d", frames, len(result.gaps)+1, terminals)
		}
	} else {
		var data []byte
		data, result.err = io.ReadAll(resp.Body)
		if result.err == nil && !strings.Contains(string(data), `"hi"`) {
			result.err = fmt.Errorf("missing short reply for %s", result.requestID)
		}
	}
	result.latency = time.Since(start)
	return
}

func verifyRelayCharges(t *testing.T, lastID int, logs []model.Log, subscription bool) {
	t.Helper()
	userCost, userCount, tokenCost, channelCost := map[int]int{}, map[int]int{}, map[int]int{}, map[int]int64{}
	var total, tokens int
	for _, log := range logs {
		require.Positive(t, log.Quota)
		userCost[log.UserId] += log.Quota
		userCount[log.UserId]++
		tokenCost[log.TokenId] += log.Quota
		channelCost[log.ChannelId] += int64(log.Quota)
		total += log.Quota
		tokens += log.PromptTokens + log.CompletionTokens
	}
	var users []model.User
	require.NoError(t, model.DB.Where("id > ?", lastID).Find(&users).Error)
	require.NotEmpty(t, users)
	for _, u := range users {
		if subscription && u.RequestCount > 0 {
			var sub model.UserSubscription
			require.NoError(t, model.DB.Where("user_id = ?", u.Id).First(&sub).Error)
			assert.EqualValues(t, userCost[u.Id], sub.AmountUsed)
			assert.Equal(t, relayLoadBalance, u.Quota)
		} else {
			assert.Equal(t, userCost[u.Id], relayLoadBalance-u.Quota)
		}
		assert.Equal(t, userCost[u.Id], u.UsedQuota)
		assert.Equal(t, userCount[u.Id], u.RequestCount)
		if common.RedisEnabled && u.RequestCount > 0 {
			cached, err := model.GetUserCache(u.Id)
			require.NoError(t, err)
			assert.Equal(t, u.Quota, cached.Quota)
		}
	}
	var keys []model.Token
	require.NoError(t, model.DB.Where("user_id > ?", lastID).Find(&keys).Error)
	require.Len(t, keys, len(users))
	for _, token := range keys {
		assert.Equal(t, tokenCost[token.Id], relayLoadBalance-token.RemainQuota)
		assert.Equal(t, tokenCost[token.Id], token.UsedQuota)
		if common.RedisEnabled {
			cached, err := model.GetTokenByKey(token.Key, false)
			require.NoError(t, err)
			assert.Equal(t, token.RemainQuota, cached.RemainQuota)
		}
	}
	var channels []model.Channel
	require.NoError(t, model.DB.Find(&channels).Error)
	for _, channel := range channels {
		assert.EqualValues(t, channelCost[channel.Id], channel.UsedQuota)
	}
	var rows []model.QuotaData
	require.NoError(t, model.DB.Where("user_id > ?", lastID).Find(&rows).Error)
	var count, charged, used int
	for _, row := range rows {
		count += row.Count
		charged += row.Quota
		used += row.TokenUsed
	}
	assert.Equal(t, len(logs), count)
	assert.Equal(t, total, charged)
	assert.Equal(t, tokens, used)
}

func relayPercentiles(values []time.Duration) []int64 {
	if len(values) == 0 {
		return nil
	}
	slices.Sort(values)
	result := make([]int64, 0, 3)
	for _, p := range []int{50, 95, 99} {
		result = append(result, values[(len(values)*p-1)/100].Microseconds())
	}
	return result
}

func batchWindow(before, after model.WriteBatchStats) []int64 {
	return []int64{after.Items - before.Items, after.Batches - before.Batches, after.WaitMicros - before.WaitMicros, after.WriteMicros - before.WriteMicros}
}

func verifyRelayReceipts(t *testing.T, lastID int, logs []model.Log, trusted bool) {
	t.Helper()
	var receipts []model.WalletWriteReceipt
	require.NoError(t, model.DB.Where("user_id > ?", lastID).Find(&receipts).Error)
	byID := make(map[string]model.WalletWriteReceipt, len(receipts))
	for _, r := range receipts {
		byID[r.ID] = r
	}
	expected := len(logs)
	if !trusted {
		expected *= 2
	}
	require.Len(t, receipts, expected)
	for _, row := range logs {
		settle := byID["settle:"+row.RequestId]
		hold, exists := byID["hold:"+row.RequestId]
		require.Equal(t, !trusted, exists)
		if exists {
			require.Equal(t, row.UserId, hold.UserID)
			require.Equal(t, row.TokenId, hold.TokenID)
		}
		require.Equal(t, row.UserId, settle.UserID)
		require.Equal(t, row.TokenId, settle.TokenID)
		require.EqualValues(t, row.Quota, settle.Debit+hold.Debit)
		require.EqualValues(t, row.Quota, settle.Usage)
	}
}

// Two processes use independently initialized pools, write queues and
// in-memory caches. The parent owns the schema and simulated upstream.
func TestRelaySharedWallet(t *testing.T) {
	addr := os.Getenv("TEST_RELAY_REDIS_SOCKET")
	if runtime.GOOS != "linux" || addr == "" || os.Getenv("TEST_RELAY_PG_SOCKET") == "" {
		t.Skip("requires Linux and disposable PostgreSQL and Redis sockets")
	}
	require.True(t, filepath.IsAbs(addr))
	t.Setenv("TEST_RELAY_POOLS", "4/0")
	t.Setenv("WALLET_WRITE_RECEIPTS", "true")
	peer := os.Getenv("TEST_RELAY_PARENT_PID") == strconv.Itoa(os.Getppid())
	engine, _ := newRelayLoadGateway(t, peer)
	secret := common.CryptoSecret
	client := redis.NewClient(&redis.Options{Network: "unix", Addr: addr, DB: 1, PoolSize: 4})
	t.Cleanup(func() {
		common.CryptoSecret = secret
		assert.NoError(t, client.Close())
	})
	common.RDB, common.RedisEnabled, common.CryptoSecret = client, true, "shared-wallet-test-fixture"
	const key = "sharedwalletfixture"
	const perPeer = 32
	if peer {
		model.InitChannelCache()
		ready := os.NewFile(3, "ready")
		require.NotNil(t, ready)
		_, err := ready.Write([]byte{1})
		require.NoError(t, err)
		require.NoError(t, ready.Close())
		_, err = io.ReadFull(os.Stdin, make([]byte, 1))
		require.NoError(t, err)
		body := strings.Replace(relayTestBody, "hello there", strings.Repeat("hello there ", 16), 1)
		var workers sync.WaitGroup
		for range 4 {
			workers.Go(func() {
				for range perPeer / 4 {
					req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
					req.Header.Set("Authorization", "Bearer "+key)
					req.Header.Set("Content-Type", "application/json")
					w := httptest.NewRecorder()
					engine.ServeHTTP(w, req)
					assert.Equal(t, http.StatusOK, w.Code)
					assert.Contains(t, w.Body.String(), `"hi"`)
				}
			})
		}
		workers.Wait()
		require.NoError(t, common.WaitForBillingWorkers(t.Context()))
		model.SaveQuotaDataCache()
		return
	}
	n, err := client.DBSize(t.Context()).Result()
	require.NoError(t, err)
	require.Zero(t, n, "use an empty disposable Redis DB 1")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, chatReply)
	}))
	defer upstream.Close()
	channel := model.Channel{Type: constant.ChannelTypeOpenAI, Key: "fixture", Name: "shared", Models: relayTestModel, Group: common.BaseVIPGroup, Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL}
	require.NoError(t, model.DB.Create(&channel).Error)
	require.NoError(t, channel.AddAbilities(nil))
	user := model.User{Username: "shared-wallet", AffCode: "shared", Group: "VIP2", Status: common.UserStatusEnabled, Quota: relayLoadBalance}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: key, Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: relayLoadBalance}
	require.NoError(t, model.DB.Create(&token).Error)
	_, err = model.GetUserCache(user.Id)
	require.NoError(t, err)
	_, err = model.GetTokenByKey(key, false)
	require.NoError(t, err)
	runRelayPeers(t)
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
	require.Len(t, logs, 2*perPeer)
	for _, row := range logs {
		require.Equal(t, 675, row.Quota)
	}
	verifyRelayCharges(t, 0, logs, false)
	verifyRelayReceipts(t, 0, logs, false)
}

// Release both gateways only when both can serve requests. Close the
// parent's ready writer so startup failures produce EOF, not a hung test.
func runRelayPeers(t *testing.T) {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	startRead, startWrite, err := os.Pipe()
	require.NoError(t, err)
	defer startRead.Close()
	defer startWrite.Close()
	readyRead, readyWrite, err := os.Pipe()
	require.NoError(t, err)
	defer readyRead.Close()
	defer readyWrite.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()
	errs := make(chan error, 2)
	for range 2 {
		cmd := exec.CommandContext(ctx, exe, "-test.run", "^TestRelaySharedWallet$", "-test.timeout", "40s")
		cmd.Env = append(os.Environ(), "TEST_RELAY_PARENT_PID="+strconv.Itoa(os.Getpid()))
		cmd.Stdin = startRead
		cmd.ExtraFiles = []*os.File{readyWrite}
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		require.NoError(t, cmd.Start())
		workers.Go(func() { errs <- cmd.Wait() })
	}
	require.NoError(t, readyWrite.Close())
	_, err = io.ReadFull(readyRead, make([]byte, 2))
	require.NoError(t, err)
	_, err = startWrite.Write([]byte{1, 1})
	require.NoError(t, err)
	for range 2 {
		require.NoError(t, <-errs)
	}
}
