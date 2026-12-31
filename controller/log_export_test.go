package controller

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// callLogHandler runs a log handler as the given user and returns the JSON
// lines of the response.
func callLogHandler(t *testing.T, handler gin.HandlerFunc, userId int, role int, query string) []map[string]any {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/log?"+query, nil)
	ctx.Set("id", userId)
	ctx.Set("role", role)
	handler(ctx)
	var lines []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(recorder.Body.String()), "\n") {
		var value map[string]any
		require.NoError(t, common.UnmarshalJsonStr(line, &value))
		lines = append(lines, value)
	}
	return lines
}

func exportedRequestIds(lines []map[string]any) []any {
	ids := make([]any, 0, len(lines))
	for _, line := range lines[:len(lines)-1] {
		ids = append(ids, line["request_id"])
	}
	return ids
}

const logOtherWithModelRouting = `{
	"model_price": 0.01,
	"frt": 9,
	"timing": {"first_event_ms": 12.25, "first_text_ms": 90, "elapsed_ms": 123, "stream_max_gap_ms": 4},
	"is_model_mapped": true,
	"upstream_model_name": "private-upstream",
	"response_model": {
		"requested_model": "gpt-a",
		"upstream_model": "private-upstream",
		"returned_model": "private-revision"
	},
	"po": ["set model = private-upstream"],
	"admin_info": {"use_channel": ["9"], "timing": {"queue_ms": 5}}
}`

const userLogOther = `{"model_price":0.01,"timing":{"first_event_ms":12.25,"first_text_ms":90,"elapsed_ms":123}}`

// seedExportLogs stores logs of two users: three in the last hour and one
// from 400 days ago.
func seedExportLogs(t *testing.T, mainDB *gorm.DB, logDB *gorm.DB, now int64) {
	t.Helper()
	require.NoError(t, mainDB.Create(&model.Channel{Id: 9, Name: "primary"}).Error)
	logs := []model.Log{
		{UserId: 1, Username: "alice", CreatedAt: now - 3600, Type: model.LogTypeConsume, ModelName: "gpt-a", TokenId: 11, ChannelId: 9, Quota: 10, RequestId: "a-1", IsStream: true, Other: logOtherWithModelRouting},
		{UserId: 2, Username: "bob", CreatedAt: now - 1800, Type: model.LogTypeConsume, ModelName: "gpt-b", ChannelId: 9, Quota: 20, RequestId: "b-1"},
		{UserId: 1, Username: "alice", CreatedAt: now - 60, Type: model.LogTypeError, ModelName: "gpt-a", RequestId: "a-2"},
		{UserId: 1, Username: "alice", CreatedAt: now - 400*24*3600, Type: model.LogTypeConsume, ModelName: "gpt-a", RequestId: "a-old"},
	}
	for i := range logs {
		require.NoError(t, logDB.Create(&logs[i]).Error)
	}
}

func useLogExportDatabases(t *testing.T, mainDB *gorm.DB, logDB *gorm.DB) {
	t.Helper()
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousRedis, previousMemory := common.RedisEnabled, common.MemoryCacheEnabled
	model.DB, model.LOG_DB = mainDB, logDB
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.RedisEnabled, common.MemoryCacheEnabled = previousRedis, previousMemory
	})
}

func TestLogExportDatabaseMatrix(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, separateLog := range []bool{false, true} {
		t.Run(fmt.Sprintf("separate_log=%t", separateLog), func(t *testing.T) {
			mainDB, _ := openAuditSchema(t)
			useLogExportDatabases(t, mainDB, mainDB)
			require.NoError(t, mainDB.AutoMigrate(&model.Channel{}))
			if separateLog {
				t.Setenv("LOG_SQL_DSN", testdb.DSN(t))
			} else {
				t.Setenv("LOG_SQL_DSN", "")
				require.NoError(t, mainDB.AutoMigrate(&model.Log{}))
			}
			initAuditLogDB(t)
			now := time.Now().Unix()
			seedExportLogs(t, mainDB, model.LOG_DB, now)
			query := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-2*24*3600, now+3600)

			listed := callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, query)[0]
			require.Equal(t, true, listed["success"])
			listData := listed["data"].(map[string]any)
			assert.EqualValues(t, 2, listData["total"])
			userItems := listData["items"].([]any)
			require.Len(t, userItems, 2)
			userItem := userItems[1].(map[string]any)
			assert.Equal(t, "gpt-a", userItem["model_name"])
			assert.JSONEq(t, userLogOther, userItem["other"].(string))

			tokenResult := callLogHandler(t, func(c *gin.Context) {
				c.Set("token_id", 11)
				GetLogByKey(c)
			}, 1, common.RoleCommonUser, "")[0]
			require.Equal(t, true, tokenResult["success"])
			tokenItems := tokenResult["data"].([]any)
			require.Len(t, tokenItems, 1)
			tokenItem := tokenItems[0].(map[string]any)
			assert.Equal(t, "gpt-a", tokenItem["model_name"])
			assert.JSONEq(t, userLogOther, tokenItem["other"].(string))

			listed = callLogHandler(t, GetAllLogs, 3, common.RoleAdminUser, query+"&username=alice")[0]
			require.Equal(t, true, listed["success"])
			listData = listed["data"].(map[string]any)
			assert.EqualValues(t, 2, listData["total"])
			adminItems := listData["items"].([]any)
			require.Len(t, adminItems, 2)
			assert.JSONEq(t, logOtherWithModelRouting, adminItems[1].(map[string]any)["other"].(string))

			own := callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, query)
			require.Len(t, own, 3)
			assert.Equal(t, []any{"a-2", "a-1"}, exportedRequestIds(own))
			assert.Equal(t, map[string]any{"success": true, "message": "", "data": map[string]any{"count": float64(2)}}, own[2])
			assert.Equal(t, float64(1), own[0]["id"], "user exports carry list positions, not row ids")
			assert.Empty(t, own[1]["channel_name"])
			assert.Equal(t, "gpt-a", own[1]["model_name"])
			assert.JSONEq(t, userLogOther, own[1]["other"].(string))

			all := callLogHandler(t, ExportAllLogs, 3, common.RoleAdminUser, query+"&model_name=gpt-%25")
			require.Len(t, all, 4)
			assert.Equal(t, []any{"a-2", "b-1", "a-1"}, exportedRequestIds(all))
			assert.Equal(t, "primary", all[2]["channel_name"])
			assert.JSONEq(t, logOtherWithModelRouting, all[2]["other"].(string))
			assert.Equal(t, true, all[3]["success"])

			t.Run("usage statistics", verifyLogStatsUserScope)

			t.Run("database outage", func(t *testing.T) {
				verifyDatabaseOutageResponses(t, query)
			})
		})
	}
}

func verifyLogStatsUserScope(t *testing.T) {
	const username = "usage%"
	now := time.Now().Unix()
	logs := []model.Log{
		{UserId: 41, Username: "before-rename", Type: model.LogTypeConsume, CreatedAt: now - 300, Quota: 11},
		{UserId: 41, Username: username, Type: model.LogTypeConsume, CreatedAt: now, Quota: 2, PromptTokens: 3, CompletionTokens: 4},
		{UserId: 42, Username: "usage-team", Type: model.LogTypeConsume, CreatedAt: now - 300, Quota: 23},
		{UserId: 42, Username: "usage-team", Type: model.LogTypeConsume, CreatedAt: now, Quota: 5, PromptTokens: 8, CompletionTokens: 2},
	}
	require.NoError(t, model.LOG_DB.Create(&logs).Error)

	selfStat := func(c *gin.Context) {
		c.Set("username", username)
		GetLogsSelfStat(c)
	}
	historical := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-600, now-120)
	own := callLogHandler(t, selfStat, 41, common.RoleCommonUser, historical)[0]
	require.Equal(t, true, own["success"])
	assert.Equal(t, map[string]any{"quota": 11.0, "rpm": 1.0, "tpm": 7.0}, own["data"])

	missingID := callLogHandler(t, selfStat, 0, common.RoleCommonUser, "")[0]
	assert.Equal(t, false, missingID["success"])

	admin := callLogHandler(t, GetLogsStat, 3, common.RoleAdminUser, "username=usage%25")[0]
	require.Equal(t, true, admin["success"])
	assert.Equal(t, map[string]any{"quota": 30.0, "rpm": 2.0, "tpm": 17.0}, admin["data"])
}

// Return the same transport error a driver reports during an outage, including
// for the raw Rows path used by Scan. The other pool operations stay available.
type unavailableQueryPool struct {
	gorm.ConnPool
	cause error
}

func (p unavailableQueryPool) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	return nil, p.cause
}

func verifyDatabaseOutageResponses(t *testing.T, query string) {
	t.Helper()
	mainDB, logDB := model.DB, model.LOG_DB
	t.Cleanup(func() { model.DB, model.LOG_DB = mainDB, logDB })
	outage := &net.OpError{Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(10, 23, 47, 81), Port: 5900}, Err: os.ErrDeadlineExceeded}
	unavailable := logDB.Session(&gorm.Session{Context: t.Context()})
	unavailable.Statement.ConnPool = unavailableQueryPool{unavailable.Statement.ConnPool, outage}

	const message = "Database error, please contact the administrator"
	want := map[string]any{"success": false, "message": message, "message_key": message}
	model.DB = unavailable
	// The log query succeeds, then reading the channel names fails.
	assert.Equal(t, want, callLogHandler(t, GetAllLogs, 3, common.RoleAdminUser, query)[0])
	assert.Equal(t, want, callLogHandler(t, GetUserQuotaDates, 1, common.RoleCommonUser, query)[0])
	assert.Equal(t, want, callLogHandler(t, GetDashboardPerfMetricsSummary, 3, common.RoleAdminUser, query)[0])
	model.DB, model.LOG_DB = mainDB, unavailable
	assert.Equal(t, want, callLogHandler(t, GetAllLogs, 3, common.RoleAdminUser, query)[0])
	invalid := callLogHandler(t, GetAllLogs, 3, common.RoleAdminUser, "model_name=%25%25")[0]
	assert.Equal(t, "The search pattern cannot contain consecutive % wildcards", invalid["message_key"])

	var count int
	err := unavailable.Raw("SELECT 1").Scan(&count).Error
	require.ErrorIs(t, err, outage)
	assert.EqualError(t, err, message)
}

func TestLogExportRules(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	useLogExportDatabases(t, db, db)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Log{}, &model.QuotaData{}))
	now := time.Now().Unix()
	seedExportLogs(t, db, db, now)
	logSetting := operation_setting.GetLogSetting()
	previousSetting := *logSetting
	t.Cleanup(func() { *logSetting = previousSetting })
	recent := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-2*24*3600, now)
	tooLong := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-366*24*3600, now)

	t.Run("time range", func(t *testing.T) {
		rejected := callLogHandler(t, ExportAllLogs, 3, common.RoleAdminUser, tooLong)
		require.Len(t, rejected, 1)
		assert.Equal(t, false, rejected[0]["success"])
		assert.Equal(t, "The time range cannot exceed {{days}} days", rejected[0]["message_key"])
		assert.Equal(t, map[string]any{"days": float64(365)}, rejected[0]["message_params"])

		assert.Equal(t, false, callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, tooLong)[0]["success"])
		assert.Equal(t, false, callLogHandler(t, GetLogsSelfStat, 1, common.RoleCommonUser, tooLong)[0]["success"])
		assert.Equal(t, true, callLogHandler(t, GetUserLogs, 3, common.RoleAdminUser, tooLong)[0]["success"], "administrators search their own logs without a limit")

		// The dashboard follows the same range instead of its old one-month limit.
		fortyDays := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-40*24*3600, now)
		for _, handler := range []gin.HandlerFunc{GetUserQuotaDates, GetUserFlowQuotaDates} {
			assert.Equal(t, "The time range cannot exceed {{days}} days", callLogHandler(t, handler, 1, common.RoleCommonUser, tooLong)[0]["message_key"])
			assert.Equal(t, true, callLogHandler(t, handler, 1, common.RoleCommonUser, fortyDays)[0]["success"])
		}

		// Without a start, a user's search reaches back the whole range.
		listed := callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, "")[0]
		assert.Equal(t, true, listed["success"])
		assert.EqualValues(t, 2, listed["data"].(map[string]any)["total"])

		logSetting.MaxRangeDays = 400
		assert.Equal(t, true, callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, tooLong)[0]["success"])
		logSetting.MaxRangeDays = previousSetting.MaxRangeDays
	})

	t.Run("user export switch", func(t *testing.T) {
		logSetting.UserExportEnabled = false
		t.Cleanup(func() { logSetting.UserExportEnabled = previousSetting.UserExportEnabled })
		disabled := callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, recent)
		require.Len(t, disabled, 1)
		assert.Equal(t, "Log export is disabled", disabled[0]["message_key"])
		assert.Equal(t, true, callLogHandler(t, ExportUserLogs, 3, common.RoleAdminUser, recent)[0]["success"], "administrators export their own logs even when users cannot")
	})

	t.Run("one export per user", func(t *testing.T) {
		release, ok := service.AcquireLogExportLock(1)
		require.True(t, ok)
		busy := callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, recent)
		require.Len(t, busy, 1)
		assert.Equal(t, "Another log export is running. Try again after it finishes.", busy[0]["message_key"])
		other := callLogHandler(t, ExportUserLogs, 2, common.RoleCommonUser, recent)
		assert.Equal(t, true, other[len(other)-1]["success"], "other users are not blocked")
		release()
		assert.Len(t, callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, recent), 3)
	})
}

func TestLogErrorDetailsAfterRoleFiltering(t *testing.T) {
	db := testdb.Open(t)
	useLogExportDatabases(t, db, db)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Log{}))
	now := time.Now().Unix()
	log := model.Log{
		UserId: 7, TokenId: 11, CreatedAt: now, Type: model.LogTypeError, IsStream: true,
		Content: "status_code=502, Upstream stream did not complete",
		Other: `{"status_code":502,"error_code":"cyber_policy","error_type":"new_api_error",
			"frt":4,"timing":{"elapsed_ms":87,"first_text_ms":75,"first_reasoning_ms":60},
			"stream_status":{"status":"error","response_status":"failed","end_reason":"done","upstream_error_type":"invalid_request"},
			"admin_info":{"reject_reason":"admin only"},"root_info":{"secret":"root only"}}`,
	}
	require.NoError(t, db.Create(&log).Error)
	for _, tc := range []struct {
		name    string
		handler gin.HandlerFunc
		role    int
	}{
		{"admin", GetAllLogs, common.RoleAdminUser},
		{"self", GetUserLogs, common.RoleCommonUser},
		{"token", func(c *gin.Context) { c.Set("token_id", 11); GetLogByKey(c) }, common.RoleCommonUser},
		{"export", ExportUserLogs, common.RoleCommonUser},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := callLogHandler(t, tc.handler, 7, tc.role, "type=5")[0]
			item := result
			switch tc.name {
			case "admin", "self":
				item = result["data"].(map[string]any)["items"].([]any)[0].(map[string]any)
			case "token":
				item = result["data"].([]any)[0].(map[string]any)
			}
			assert.Equal(t, log.Content, item["content"])
			assert.NotContains(t, item["other"], "root only")
			if tc.role == common.RoleCommonUser {
				assert.NotContains(t, item["other"], "admin only")
				assert.NotContains(t, item["other"], "first_reasoning_ms")
				assert.NotContains(t, item["other"], "frt")
			} else {
				assert.Contains(t, item["other"], "first_reasoning_ms")
			}
			assert.Contains(t, item["other"], "elapsed_ms")
			assert.Contains(t, item["other"], "first_text_ms")
			assert.Equal(t, map[string]any{
				"status_code": float64(502), "error_code": "cyber_policy", "error_type": "new_api_error",
				"message":       "Upstream stream did not complete",
				"stream_status": map[string]any{"status": "error", "response_status": "failed", "end_reason": "done", "upstream_error_type": "invalid_request"},
			}, item["error_detail"])
		})
	}
}

func TestLogResponseLegacyErrorFallback(t *testing.T) {
	for _, other := range []string{"", "{", `{"message":"untrusted","status_code":"bad"}`} {
		item := logForResponse(&model.Log{Type: model.LogTypeError, Content: "legacy error", Other: other})
		require.NotNil(t, item.ErrorDetail)
		assert.Equal(t, "legacy error", item.ErrorDetail.Message)
	}
	assert.Nil(t, logForResponse(&model.Log{Type: model.LogTypeConsume, Other: `{"error_code":"unrelated"}`}).ErrorDetail)
}

func TestPlatformLogPagesAndExport(t *testing.T) {
	assert.Equal(t, []string{"retail", "enterprise"}, permittedLogOrigins("", true, true))
	assert.Equal(t, []string{"enterprise"}, permittedLogOrigins("all", false, true))
	assert.Empty(t, permittedLogOrigins("enterprise", true, false))
	assert.Empty(t, permittedLogOrigins("", false, false))
	var origins []*logOrigin
	var expected []*model.Log
	for _, name := range []string{"retail", "enterprise"} {
		var rows []*model.Log
		for i := 107; i > 0; i-- {
			row := &model.Log{Id: i, UserId: 7, Username: "same", CreatedAt: int64(i / 3), Source: name, RequestId: fmt.Sprintf("%s-%d", name, i)}
			if name == "enterprise" {
				row.OrganizationID = 1 + i%2
				row.Type = model.LogTypeError
			} else {
				row.Type = model.LogTypeConsume
			}
			rows = append(rows, row)
			expected = append(expected, row)
		}
		o := &logOrigin{name: name, read: func(q url.Values) (int, []byte) {
			n, _ := strconv.Atoi(q.Get("log_limit"))
			from, _ := strconv.Atoi(q.Get("log_offset"))
			assert.LessOrEqual(t, n, 100)
			if cursor := q.Get("log_before_id"); cursor != "" {
				id, _ := strconv.Atoi(cursor)
				from = len(rows) - id + 1
			}
			result, err := common.Marshal(gin.H{"success": true, "data": logWindow{rows[from:min(from+n, len(rows))], int64(len(rows)), 107}})
			require.NoError(t, err)
			return 200, result
		}}
		origins = append(origins, o)
	}
	slices.SortFunc(expected, compareLog)
	for _, size := range []int{1, 17, 100} {
		for _, o := range origins {
			o.initial, _ = o.load(0, size, nil)
		}
		for offset := 0; offset <= len(expected)+size; offset += size {
			got, err := logPage(origins, offset, size)
			require.NoError(t, err)
			assert.Equal(t, expected[min(offset, len(expected)):min(offset+size, len(expected))], got)
		}
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	exportPlatformLogs(c, origins)
	lines := strings.Split(w.Body.String(), "\n")
	require.Len(t, lines, len(expected)+1)
	for i, log := range expected {
		var row model.Log
		require.NoError(t, common.UnmarshalJsonStr(lines[i], &row))
		assert.Equal(t, log.Source, row.Source)
		assert.Equal(t, log.RequestId, row.RequestId)
	}
	assert.Contains(t, lines[len(expected)], `"count":214`)
}

func TestLogWindowIsolationAndWatermark(t *testing.T) {
	db := testdb.Open(t)
	old := model.LOG_DB
	model.LOG_DB = db
	t.Cleanup(func() { model.LOG_DB = old })
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	seed := []model.Log{
		{SiteID: 1, OrganizationID: 1, Username: "same", UserId: 7, CreatedAt: 100, Type: model.LogTypeError},
		{SiteID: 2, OrganizationID: 2, Username: "same", UserId: 7, CreatedAt: 100, Type: model.LogTypeConsume, Quota: 400},
		{SiteID: 1, OrganizationID: 1, Username: "same", UserId: 7, CreatedAt: 100, Type: model.LogTypeConsume, Quota: 9},
	}
	require.NoError(t, db.Create(&seed).Error)
	filter := model.LogFilter{SiteID: 1, UserID: 7, OrganizationID: 1, Username: "same"}
	rows, total, high, err := model.LogWindow(t.Context(), filter, 0, 0, 1, 0, 0)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, rows, 1)
	assert.Equal(t, 9, rows[0].Quota)
	require.NoError(t, db.Create(&model.Log{SiteID: 1, OrganizationID: 1, Username: "same", UserId: 7, CreatedAt: 105, Type: model.LogTypeRequest}).Error)
	older, _, _, err := model.LogWindow(t.Context(), filter, high, 0, 10, 100, rows[0].Id)
	require.NoError(t, err)
	require.Len(t, older, 1)
	assert.Equal(t, model.LogTypeError, older[0].Type)
	stat, err := model.FilteredUsageStats(filter)
	require.NoError(t, err)
	assert.Equal(t, 9, stat.Quota)
}

func TestUnmeteredRequestLogging(t *testing.T) {
	old := model.LOG_DB
	model.LOG_DB = testdb.Open(t)
	t.Cleanup(func() { model.LOG_DB = old })
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
	site := &model.Site{ID: 9, Kind: model.SiteRetail, Status: "active"}
	engine := gin.New()
	engine.POST("/v1/tasks/:key", func(c *gin.Context) {
		if c.Param("key") != "anonymous" {
			c.Set("id", 17)
			c.Set("username", "reader")
		}
		c.Set("request_logged", c.Param("key") == "settled")
		c.Set(common.RequestIdKey, common.NewRequestId())
		if c.Param("key") == "rejected" {
			c.Status(http.StatusForbidden)
		}
		model.RecordUnmeteredRequest(c)
	})
	for _, key := range []string{"anonymous", "settled", "rejected", "success"} {
		req := httptest.NewRequestWithContext(model.WithSite(t.Context(), site), http.MethodPost, "/v1/tasks/"+key+"?key=private-token", strings.NewReader("private-body"))
		engine.ServeHTTP(httptest.NewRecorder(), req)
	}
	var rows []model.Log
	require.NoError(t, model.LOG_DB.Order("id").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.Equal(t, model.LogTypeError, rows[0].Type)
	assert.Equal(t, model.LogTypeRequest, rows[1].Type)
	for _, row := range rows {
		assert.Equal(t, 17, row.UserId)
		assert.Equal(t, site.ID, row.SiteID)
		assert.NotEmpty(t, row.RequestId)
		assert.Equal(t, "192.0.2.1", row.Ip)
		assert.Contains(t, row.Other, "/v1/tasks/:key")
		assert.NotContains(t, row.Other, "private-")
	}
}
