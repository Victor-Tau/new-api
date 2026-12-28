package model

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBuildLogLikeConditionUsesStandardEscape(t *testing.T) {
	condition, pattern, err := buildLogLikeCondition("logs.model_name", "gpt_4%")

	require.NoError(t, err)
	assert.Equal(t, "logs.model_name LIKE ? ESCAPE '!'", condition)
	assert.Equal(t, "gpt!_4%", pattern)
}

func TestEnsureLogRequestId(t *testing.T) {
	empty := &Log{}
	ensureLogRequestId(empty)
	assert.NotEmpty(t, empty.RequestId, "empty request id should be backfilled")
	assert.True(t, strings.HasPrefix(empty.RequestId, "newapi_"))
	assert.LessOrEqual(t, len(empty.RequestId), 64)

	existing := &Log{RequestId: "fixed-request-id"}
	ensureLogRequestId(existing)
	assert.Equal(t, "fixed-request-id", existing.RequestId, "existing request id must be preserved")

	assert.NotPanics(t, func() { ensureLogRequestId(nil) })
}

func TestAssignDisplayLogIds(t *testing.T) {
	logs := []*Log{{}, {}, {}}

	assignDisplayLogIds(logs, 0)
	assert.Equal(t, []int{1, 2, 3}, []int{logs[0].Id, logs[1].Id, logs[2].Id})

	assignDisplayLogIds(logs, 20)
	assert.Equal(t, []int{21, 22, 23}, []int{logs[0].Id, logs[1].Id, logs[2].Id})

	assert.NotPanics(t, func() { assignDisplayLogIds(nil, 0) })
}

func useLogDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&Log{}))
	old := LOG_DB
	LOG_DB = db
	t.Cleanup(func() { LOG_DB = old })
	return db
}

func TestUserLogSearchEscapesAndFilters(t *testing.T) {
	db := useLogDatabase(t)
	rows := []Log{
		{UserId: 1, ModelName: "gpt_4-old", Group: "first", RequestId: "older"},
		{UserId: 1, ModelName: "gpt_4-new", Group: "first", RequestId: "newer"},
		{UserId: 1, ModelName: "gptX4", Group: "first", RequestId: "wildcard"},
		{UserId: 1, ModelName: "gpt_4", Group: "second", RequestId: "different-group"},
		{UserId: 2, ModelName: "gpt_4", Group: "first", RequestId: "different-user"},
	}
	require.NoError(t, db.Create(&rows).Error)
	logs, total, err := GetUserLogs(1, LogFilter{ModelName: "gpt_4%", Group: "first"}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, logs, 2)
	assert.Equal(t, "newer", logs[0].RequestId)
	assert.Equal(t, "older", logs[1].RequestId)
}

func TestInboundSessionLogVisibilityAndRequestSearch(t *testing.T) {
	useLogDatabase(t)
	enabled, export := common.LogConsumeEnabled, common.DataExportEnabled
	common.LogConsumeEnabled, common.DataExportEnabled = true, false
	t.Cleanup(func() { common.LogConsumeEnabled, common.DataExportEnabled = enabled, export })

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	session := strings.Repeat("a", 256)
	ctx.Request.Header.Set("Session_id", session)
	common.CaptureInboundSessionID(ctx)
	ctx.Request.Header.Set("Session_id", "changed-by-override")
	id := common.NewRequestId()
	ctx.Set(common.RequestIdKey, id)
	ctx.Set(common.UpstreamRequestIdKey, "provider-123")
	RecordConsumeLog(ctx, 17, RecordConsumeLogParams{TokenId: 42, Other: NewLogOther()})
	RecordErrorLog(ctx, 17, 0, "model", "token", "error", 42, 0, true, "default", NewLogOther())

	filter := LogFilter{RequestId: id, UpstreamRequestId: "provider-123"}
	own, _, err := GetUserLogs(17, filter, 0, 10)
	require.NoError(t, err)
	require.Len(t, own, 2)
	assert.Equal(t, LogTypeError, own[0].Type)
	assert.Equal(t, LogTypeConsume, own[1].Type)
	admin, _, err := GetAllLogs(filter, 0, 10)
	require.NoError(t, err)
	FormatAdminLogs(admin)
	require.Len(t, admin, 2)
	for _, log := range append(own, admin...) {
		assert.Equal(t, id, log.RequestId)
		assert.Equal(t, session, log.InboundSessionID)
		assert.Equal(t, "provider-123", log.UpstreamRequestId)
		assert.NotContains(t, log.Other, session)
	}
	other, _, err := GetUserLogs(18, filter, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, other)
	token, err := GetLogByTokenId(42)
	require.NoError(t, err)
	require.Len(t, token, 2)
	for _, log := range token {
		assert.Empty(t, log.InboundSessionID)
	}
}

func TestDeleteOldLogBatchHonorsCutoffAndLimit(t *testing.T) {
	db := useLogDatabase(t)
	rows := []Log{
		{CreatedAt: 20, RequestId: "newer"},
		{CreatedAt: 10, RequestId: "oldest"},
		{CreatedAt: 10, RequestId: "tied"},
		{CreatedAt: 30, RequestId: "cutoff"},
		{CreatedAt: 40, RequestId: "retained"},
	}
	require.NoError(t, db.Create(&rows).Error)
	deleted, err := DeleteOldLogBatch(t.Context(), 30, 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	var remaining []string
	require.NoError(t, db.Model(&Log{}).Order("id").Pluck("request_id", &remaining).Error)
	assert.Equal(t, []string{"newer", "tied", "cutoff", "retained"}, remaining)

	deleted, err = DeleteOldLogBatch(t.Context(), 30, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, deleted)
	require.NoError(t, db.Model(&Log{}).Order("id").Pluck("request_id", &remaining).Error)
	assert.Equal(t, []string{"cutoff", "retained"}, remaining)
}
