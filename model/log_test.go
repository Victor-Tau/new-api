package model

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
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
	ctx.Request = ctx.Request.WithContext(WithSite(ctx.Request.Context(), &Site{ID: 8, Kind: SiteRetail}))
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
		assert.Equal(t, 8, log.SiteID)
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

func TestOrganizationLogReplay(t *testing.T) {
	t.Setenv("ORGANIZATION_CLICKHOUSE_URL", "")
	f := setupChargeFixture(t, 100)
	require.NoError(t, f.db.AutoMigrate(&OrganizationLogDelivery{}))
	key := f.employee(t, "mirror", "monthly", 100, 100)
	old := LOG_DB
	LOG_DB = nil
	t.Cleanup(func() { LOG_DB = old })
	reserve := f.reserve(t, key, "subscription-free", 12)
	applyCharge(t, reserve)
	applyCharge(t, chargeStep(reserve, OrgSegment, 3))
	settle := chargeStep(reserve, OrgSettle, 10)
	settle.Usage = `{"client_ip":"192.0.2.79","prompt_tokens":7,"completion_tokens":2,"segments":1,"prompt":"private-input","admin_info":{"trace":"private-trace","quota_saturation":{"op":"QuotaRound","kind":"overflow","original":3000000000,"clamped":2147483647}}}`
	applyCharge(t, settle)
	refund := chargeStep(reserve, OrgRefund, 4)
	refund.Actor = f.platform
	refund.Reference = settle.OperationID
	applyCharge(t, refund)
	f.wallet(t, 94, 0)
	f.employeeTotals(t, key, 6, 0)

	// An unavailable log sink cannot abort a settlement. Failed deliveries
	// remain eligible independently of later changes to the member or price.
	n, err := ReplayOrganizationLogs(t.Context())
	require.Error(t, err)
	assert.Zero(t, n)
	retry := func(sink string) {
		t.Helper()
		result := f.db.Model(&OrganizationLogDelivery{}).Where("sink=? AND delivered_at=0", sink).Update("retry_after", 0)
		require.NoError(t, result.Error)
		require.EqualValues(t, 2, result.RowsAffected)
	}
	retry("sql")
	_, err = ManageMembers(f.admin, &f.site, "disable_member", key.MemberID, MemberChange{})
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&Option{}).Where(commonKeyCol+" = ?", "ModelRatio").Update("value", `{"X":99}`).Error)
	logs := useLogDatabase(t)
	require.NoError(t, logs.Create(&[]Log{{UserId: 1}, {UserId: 2}}).Error)
	// The insert commits but its reply is lost. The next pass must be safe.
	sqlDB, err := logs.DB()
	require.NoError(t, err)
	lose := true
	original, statement := logs.ConnPool, logs.Statement.ConnPool
	pool := lostCommitResponsePool{ConnPool: sqlDB, lose: &lose}
	logs.ConnPool, logs.Statement.ConnPool = pool, pool
	_, err = ReplayOrganizationLogs(t.Context())
	logs.ConnPool, logs.Statement.ConnPool = original, statement
	require.Error(t, err)
	require.False(t, lose)
	retry("sql")
	n, err = ReplayOrganizationLogs(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	n, err = ReplayOrganizationLogs(t.Context())
	require.NoError(t, err)
	assert.Zero(t, n)
	var rows []Log
	require.NoError(t, logs.Where("organization_id = ?", f.org).Order("id").Find(&rows).Error)
	require.Len(t, rows, 2)
	for i, row := range rows {
		assert.Equal(t, f.site.ID, row.SiteID)
		assert.Equal(t, key.UserId, row.UserId)
		assert.Equal(t, key.MemberID, row.MemberID)
		assert.Equal(t, key.Id, row.TokenId)
		assert.Equal(t, f.groups[0], row.ModelGroupID)
		assert.Equal(t, reserve.Attempt.ContractID, row.ContractID)
		assert.Equal(t, reserve.Attempt.ContractVersion, row.ContractVersion)
		assert.Equal(t, reserve.ChargeID, row.ChargeID)
		require.NotNil(t, row.OrganizationEventID)
		assert.Contains(t, row.Other, reserve.Attempt.Price.Revision)
		assert.NotContains(t, row.Other, "private-")
		assert.NotContains(t, row.Other, key.Key)
		assert.Equal(t, []int{LogTypeConsume, LogTypeRefund}[i], row.Type)
	}
	assert.NotEqual(t, *rows[0].OrganizationEventID, *rows[1].OrganizationEventID)
	assert.True(t, rows[0].IsStream)
	assert.Equal(t, "192.0.2.79", rows[0].Ip)
	assert.NotContains(t, rows[0].Other, "192.0.2.79")
	assert.Empty(t, rows[1].Ip)
	assert.Equal(t, 7, rows[0].PromptTokens)
	assert.Equal(t, 2, rows[0].CompletionTokens)
	assert.Equal(t, 10, rows[0].Quota)
	assert.Contains(t, rows[0].Other, "quota_saturation")
	assert.Zero(t, rows[1].PromptTokens)
	assert.Equal(t, 4, rows[1].Quota)
	var deliveries []OrganizationLogDelivery
	require.NoError(t, f.db.Where("sink=?", "sql").Find(&deliveries).Error)
	require.Len(t, deliveries, 2)
	for _, ack := range deliveries {
		assert.EqualValues(t, 3, ack.Attempts)
		assert.Positive(t, ack.DeliveredAt)
	}
	f.wallet(t, 94, 0)
	f.employeeTotals(t, key, 6, 0)
}

func TestOrganizationLogClickHouseIsolation(t *testing.T) {
	f := setupChargeFixture(t, 100)
	require.NoError(t, f.db.AutoMigrate(&OrganizationLogDelivery{}))
	logs := useLogDatabase(t)
	key := f.employee(t, "click", "monthly", 100, 100)
	reserve := f.reserve(t, key, "mirrored", 9)
	applyCharge(t, reserve)
	applyCharge(t, chargeStep(reserve, OrgSettle, 7))
	received := make(chan string, 3)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username, password, ok := r.BasicAuth()
		if !ok || username != "ci" || password != "private-password" || r.Method != "POST" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Query().Get("query") {
		case organizationClickHouseTable, organizationClickHouseView:
			return
		case "INSERT INTO organization_consume_events FORMAT JSONEachRow":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			received <- string(body)
			if calls.Add(1) == 1 {
				http.Error(w, "private-error", http.StatusServiceUnavailable)
			}
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	t.Setenv("ORGANIZATION_CLICKHOUSE_URL", strings.Replace(server.URL, "://", "://ci:private-password@", 1))
	n, err := ReplayOrganizationLogs(t.Context())
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "private-")
	assert.Equal(t, 1, n)
	require.EqualValues(t, 1, calls.Load())
	first := <-received
	assert.NotContains(t, first, key.Key)
	assert.NotContains(t, first, "private-")
	require.NoError(t, f.db.Model(&OrganizationLogDelivery{}).Where("sink=? AND delivered_at=0", "clickhouse").Update("retry_after", 0).Error)
	n, err = ReplayOrganizationLogs(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	require.EqualValues(t, 2, calls.Load())
	assert.JSONEq(t, first, <-received)
	n, err = ReplayOrganizationLogs(t.Context())
	require.NoError(t, err)
	assert.Zero(t, n)
	var rows []Log
	require.NoError(t, logs.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].OrganizationEventID)
	assert.Contains(t, first, *rows[0].OrganizationEventID)
	f.wallet(t, 93, 0)
	f.employeeTotals(t, key, 7, 0)
}

func TestOrganizationLogClickHouseLive(t *testing.T) {
	endpoint := os.Getenv("TEST_ORGANIZATION_CLICKHOUSE_URL")
	if endpoint == "" {
		t.Skip("requires an isolated CI ClickHouse service")
	}
	u, err := url.Parse(endpoint)
	require.True(t, err == nil && u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1") && u.Port() != "" && u.Port() != "3000")
	client := &organizationClickHouse{endpoint: endpoint}
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(common.NewRequestId())))
	events := []Log{{OrganizationEventID: &id, OrganizationID: 5, SiteID: 8, MemberID: 12, UserId: 21, TokenId: 34, ChargeID: "ci-charge",
		ContractID: 1, ModelGroupID: 2, ContractVersion: 3, ModelName: "ci-model", CreatedAt: common.GetTimestamp(), Type: LogTypeConsume, Quota: 7}}
	for range 2 {
		require.NoError(t, client.store(t.Context(), events))
	}
	count, err := client.query(t.Context(), "SELECT count() FROM organization_consume_logs WHERE event_id='"+id+"'", nil)
	require.NoError(t, err)
	assert.Equal(t, "1", count)
}

func TestOrganizationRequestLogScope(t *testing.T) {
	f := setupChargeFixture(t, 100)
	key := f.employee(t, "logowner", "monthly", 100, 100)
	logs := useLogDatabase(t)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	ctx.Request = ctx.Request.WithContext(WithSite(ctx.Request.Context(), &f.site))
	ctx.Set("id", key.UserId)
	RecordConsumeLog(ctx, key.UserId, RecordConsumeLogParams{TokenId: key.Id, Other: NewLogOther()})
	RecordErrorLog(ctx, key.UserId+1, 0, "X", "", "error", 0, 0, false, "", NewLogOther())
	RecordErrorLog(ctx, key.UserId, 0, "X", "", "error", key.Id, 0, false, "", NewLogOther())
	var rows []Log
	require.NoError(t, logs.Find(&rows).Error)
	require.Len(t, rows, 1)
	assert.Equal(t, LogTypeError, rows[0].Type)
	assert.Equal(t, key.SiteID, rows[0].SiteID)
	assert.Equal(t, key.OrganizationID, rows[0].OrganizationID)
	assert.Equal(t, key.MemberID, rows[0].MemberID)
	assert.Nil(t, rows[0].OrganizationEventID)
}
