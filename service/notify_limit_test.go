package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 限流窗口必须由 NOTIFICATION_LIMIT_DURATION_MINUTE 决定，不能在整点被重置
func TestCheckNotificationLimitWindowSpansClockHours(t *testing.T) {
	originalRedis := common.RedisEnabled
	originalCount := constant.NotifyLimitCount
	originalMinute := constant.NotificationLimitDurationMinute
	t.Cleanup(func() {
		common.RedisEnabled = originalRedis
		constant.NotifyLimitCount = originalCount
		constant.NotificationLimitDurationMinute = originalMinute
	})
	common.RedisEnabled = false
	constant.NotifyLimitCount = 2
	constant.NotificationLimitDurationMinute = 720

	tests := []struct {
		name        string
		windowStart time.Duration
		expected    bool
	}{
		{name: "limit reached two hours ago still blocks", windowStart: 2 * time.Hour, expected: false},
		{name: "limit reached after window expired allows", windowStart: 721 * time.Minute, expected: true},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			userId := 900001 + i
			key := fmt.Sprintf("%d:%s", userId, dto.NotifyTypeQuotaExceed)
			notifyLimitStore.Store(key, limitCount{Count: 2, Timestamp: time.Now().Add(-tt.windowStart)})
			t.Cleanup(func() { notifyLimitStore.Delete(key) })

			canSend, err := CheckNotificationLimit(userId, dto.NotifyTypeQuotaExceed)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, canSend)
		})
	}
}

func TestCheckNotificationLimitRedisWindowSpansClockHours(t *testing.T) {
	originalRedis := common.RedisEnabled
	originalRDB := common.RDB
	originalCount := constant.NotifyLimitCount
	originalMinute := constant.NotificationLimitDurationMinute
	server := miniredis.RunT(t)
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() {
		_ = common.RDB.Close()
		common.RDB = originalRDB
		common.RedisEnabled = originalRedis
		constant.NotifyLimitCount = originalCount
		constant.NotificationLimitDurationMinute = originalMinute
	})
	common.RedisEnabled = true
	constant.NotifyLimitCount = 2
	constant.NotificationLimitDurationMinute = 720

	// 窗口在 2 小时前开始并已发满，剩余 10 小时
	userId := 900010
	key := fmt.Sprintf("notify_limit:%d:%s", userId, dto.NotifyTypeQuotaExceed)
	require.NoError(t, server.Set(key, "2"))
	server.SetTTL(key, 10*time.Hour)

	steps := []struct {
		name     string
		elapse   time.Duration
		expected bool
	}{
		{name: "limit reached two hours ago still blocks", expected: false},
		{name: "new window opens after the old one ends", elapse: 10*time.Hour + time.Minute, expected: true},
		{name: "second notification in the new window", expected: true},
		{name: "third notification in the new window is blocked", expected: false},
		{name: "new window ends after the configured duration", elapse: 720 * time.Minute, expected: true},
	}
	for _, step := range steps {
		server.FastForward(step.elapse)
		canSend, err := CheckNotificationLimit(userId, dto.NotifyTypeQuotaExceed)
		require.NoError(t, err, step.name)
		assert.Equal(t, step.expected, canSend, step.name)
	}
}

func TestOrganizationRequestLimits(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.Site{}, &model.Organization{}, &model.OrganizationMember{}))
	oldDB, oldLimits := model.DB, organizationRequestLimits
	t.Cleanup(func() { model.DB, organizationRequestLimits = oldDB, oldLimits })
	model.DB = db
	now := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	organizationRequestLimits = newOrganizationLimiter(func() time.Time { return now })
	newSite := func(name string, limits bool) *model.Site {
		org := model.Organization{Name: name, Status: "active"}
		if limits {
			org.MaxConcurrent, org.RPM, org.TPM = 2, 4, 20
		}
		require.NoError(t, db.Create(&org).Error)
		site := &model.Site{Kind: model.SiteOrganization, Status: "active", PathKey: []byte(name), OrganizationID: &org.ID}
		require.NoError(t, db.Create(site).Error)
		return site
	}
	newMember := func(site *model.Site, id, concurrent, rpm, tpm int) *gin.Context {
		member := model.OrganizationMember{OrganizationID: *site.OrganizationID, UserID: id,
			Status: model.MemberActive, MaxConcurrent: concurrent, RPM: rpm, TPM: tpm}
		require.NoError(t, db.Create(&member).Error)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		c.Request = req.WithContext(model.WithSite(req.Context(), site))
		c.Set("id", id)
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{})
		return c
	}
	site := newSite("alpha", true)
	a := newMember(site, 1, 1, 2, 9)
	b := newMember(site, 2, 2, 3, 16)
	c := newMember(site, 3, 0, 0, 0)
	d := newMember(newSite("beta", false), 4, 0, 0, 0)
	policy, err := loadOrganizationLimitPolicy(d, &relaycommon.RelayInfo{UserId: 4})
	require.NoError(t, err)
	assert.Equal(t, organizationLimits{32, 240, 1000000}, policy.Organization)
	assert.Equal(t, organizationLimits{4, 60, 200000}, policy.Member)
	_, err = loadOrganizationLimitPolicy(a, &relaycommon.RelayInfo{UserId: 2})
	assert.ErrorIs(t, err, model.ErrSiteMismatch)

	start := func(ctx *gin.Context, tokens int) *relaycommon.RelayInfo {
		info := &relaycommon.RelayInfo{UserId: ctx.GetInt("id")}
		require.Nil(t, AdmitOrganizationRequest(ctx, info, tokens))
		return info
	}
	deny := func(ctx *gin.Context, tokens int) {
		info := &relaycommon.RelayInfo{UserId: ctx.GetInt("id")}
		problem := AdmitOrganizationRequest(ctx, info, tokens)
		require.NotNil(t, problem)
		assert.Equal(t, http.StatusTooManyRequests, problem.StatusCode)
		FinishOrganizationRequest(ctx, info)
	}
	first := start(a, 2)
	require.Nil(t, AdmitOrganizationRequest(a, first, 2))
	deny(a, 1) // Member concurrency.
	second := start(b, 3)
	deny(c, 1) // Organization concurrency.
	first.PerformanceOutputTokens = 3
	FinishOrganizationRequest(a, first)
	FinishOrganizationRequest(a, first)
	deny(a, 5) // Failed response released its slot, but its output counts.
	FinishOrganizationRequest(a, start(a, 4))
	deny(b, 9)
	FinishOrganizationRequest(b, start(b, 8)) // Exactly 20 tokens for alpha.
	FinishOrganizationRequest(b, second)
	deny(c, 1)
	FinishOrganizationRequest(d, start(d, 20))
	now = now.Add(59 * time.Second)
	deny(c, 0) // Four RPM still count across midnight.
	now = now.Add(time.Second)
	socket := start(a, 2)
	require.NoError(t, OrganizationRealtimeLimit(a, socket, 1, false))
	require.NoError(t, OrganizationRealtimeLimit(a, socket, 1, true))
	assert.ErrorIs(t, OrganizationRealtimeLimit(a, socket, 0, true), errOrganizationRateLimit)
	assert.ErrorIs(t, OrganizationRealtimeLimit(b, socket, 1, false), model.ErrSiteMismatch)
	assert.ErrorIs(t, OrganizationRealtimeLimit(a, socket, -1, false), model.ErrOrganizationOperation)

	// Four estimated tokens, five actual inputs and two actual outputs.
	const usage = `{"prompt_tokens":5,"completion_tokens":2}`
	organizationRequestLimits.measured(socket, "event", usage)
	organizationRequestLimits.measured(socket, "event", usage)
	organizationRequestLimits.measured(socket, "", usage)
	require.NoError(t, OrganizationRealtimeLimit(a, socket, 2, false))
	assert.ErrorIs(t, OrganizationRealtimeLimit(a, socket, 1, false), errOrganizationRateLimit)
	socket.PerformanceOutputTokens = 2
	FinishOrganizationRequest(a, socket)
	assert.ErrorIs(t, OrganizationRealtimeLimit(a, socket, 0, false), model.ErrSiteMismatch)
	FinishOrganizationRequest(b, start(b, 11))
	deny(c, 1)
	last := start(c, 0)
	deny(b, 0) // A new turn takes RPM, audio chunks do not.
	now = now.Add(time.Minute)
	require.NoError(t, OrganizationRealtimeLimit(c, last, 1, true))
	assert.Len(t, organizationRequestLimits.windows, 2) // Only active buckets survive.
	FinishOrganizationRequest(c, last)
	assert.Empty(t, organizationRequestLimits.active)
}
