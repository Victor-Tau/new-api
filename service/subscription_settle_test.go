package service

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupSubscriptionSettleTables(t *testing.T) {
	t.Helper()
	truncate(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}))
	t.Cleanup(func() {
		model.DB.Exec("DELETE FROM subscription_pre_consume_records")
		model.DB.Exec("DELETE FROM subscription_plans")
		_ = model.PurgeSubscriptionPlanCache()
	})
}

func seedSubscriptionPlanAndInstance(t *testing.T, userID int, total int64, used int64, allowWalletOverflow bool, endOffset time.Duration) *model.UserSubscription {
	t.Helper()
	plan := &model.SubscriptionPlan{
		Title:               fmt.Sprintf("Plan-%d", total),
		DurationUnit:        model.SubscriptionDurationDay,
		DurationValue:       1,
		TotalAmount:         total,
		QuotaResetPeriod:    model.SubscriptionResetNever,
		AllowWalletOverflow: common.GetPointer(allowWalletOverflow),
		Enabled:             true,
	}
	require.NoError(t, model.DB.Create(plan).Error)

	now := model.GetDBTimestamp()
	sub := &model.UserSubscription{
		UserId:              userID,
		PlanId:              plan.Id,
		AmountTotal:         total,
		AmountUsed:          used,
		StartTime:           now,
		EndTime:             now + int64(endOffset.Seconds()),
		Status:              "active",
		AllowWalletOverflow: allowWalletOverflow,
	}
	require.NoError(t, model.DB.Create(sub).Error)
	return sub
}

func newBillingTestContext(t *testing.T) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	return c
}

func TestSettleUserSubscriptionDelta(t *testing.T) {
	setupSubscriptionSettleTables(t)

	const userID = 901
	seedUser(t, userID, 0)

	t.Run("finite plan caps overrun and floors refund", func(t *testing.T) {
		sub := seedSubscriptionPlanAndInstance(t, userID, 100, 0, false, time.Hour)

		steps := []struct {
			name        string
			delta       int64
			wantApplied int64
			wantUsed    int64
		}{
			{name: "normal charge", delta: 40, wantApplied: 40, wantUsed: 40},
			{name: "overrun capped at total", delta: 75, wantApplied: 60, wantUsed: 100},
			{name: "full plan avoids int64 overflow", delta: math.MaxInt64, wantApplied: 0, wantUsed: 100},
			{name: "refund clamped at zero", delta: -500, wantApplied: -100, wantUsed: 0},
			{name: "zero delta is no-op", delta: 0, wantApplied: 0, wantUsed: 0},
		}

		for _, tc := range steps {
			applied, err := model.SettleUserSubscriptionDelta(sub.Id, tc.delta)
			require.NoError(t, err, tc.name)
			assert.Equal(t, tc.wantApplied, applied, tc.name)
			assert.Equal(t, tc.wantUsed, getSubscriptionUsed(t, sub.Id), tc.name)
		}
	})

	t.Run("unlimited plan saturates at MaxInt64 without overflow", func(t *testing.T) {
		sub := seedSubscriptionPlanAndInstance(t, userID, 0, math.MaxInt64-10, false, time.Hour)

		applied, err := model.SettleUserSubscriptionDelta(sub.Id, 100)
		require.NoError(t, err)
		assert.Equal(t, int64(10), applied)
		assert.Equal(t, int64(math.MaxInt64), getSubscriptionUsed(t, sub.Id))

		applied, err = model.SettleUserSubscriptionDelta(sub.Id, 1)
		require.NoError(t, err)
		assert.Zero(t, applied)
		assert.Equal(t, int64(math.MaxInt64), getSubscriptionUsed(t, sub.Id))
	})

	t.Run("invalid subscription id returns error", func(t *testing.T) {
		for _, id := range []int{0, -1} {
			applied, err := model.SettleUserSubscriptionDelta(id, 10)
			require.Error(t, err)
			assert.Zero(t, applied)
		}
	})
}

func TestBillingSessionSubscriptionSettleOverrunSwitchesPlanAndRejects(t *testing.T) {
	setupSubscriptionSettleTables(t)

	const (
		userID            = 902
		tokenID           = 902
		tokenInitialQuota = 40_000_000
		planTotal         = int64(15_000_000)
		preConsume        = 5_000
		actualQuota       = 2_250_375
		fullDelta         = int64(actualQuota - preConsume)
		requestsPerPlan   = 7
		lastAppliedDelta  = planTotal - int64(requestsPerPlan-1)*int64(actualQuota) - int64(preConsume)
	)

	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-overrun-switch", tokenInitialQuota)
	subA := seedSubscriptionPlanAndInstance(t, userID, planTotal, 0, false, time.Hour)
	subB := seedSubscriptionPlanAndInstance(t, userID, planTotal, 0, false, 2*time.Hour)

	runRequest := func(seq int) (*relaycommon.RelayInfo, *types.NewAPIError) {
		c := newBillingTestContext(t)
		info := &relaycommon.RelayInfo{
			RequestId:       fmt.Sprintf("req-sub-overrun-%d", seq),
			UserId:          userID,
			TokenId:         tokenID,
			TokenKey:        "sk-sub-overrun-switch",
			OriginModelName: "test-model",
			UserSetting: dto.UserSetting{
				BillingPreference:   "subscription_first",
				QuotaWarningEnabled: common.GetPointer(false),
			},
		}
		if apiErr := PreConsumeBilling(c, preConsume, info); apiErr != nil {
			return info, apiErr
		}
		require.NoError(t, SettleBilling(c, info, actualQuota))
		return info, nil
	}

	// Requests 1..7 exhaust subscription A; request 7 caps at planTotal.
	for i := range requestsPerPlan {
		info, apiErr := runRequest(i + 1)
		require.Nil(t, apiErr, "request %d should succeed on sub A", i+1)
		assert.Equal(t, subA.Id, info.SubscriptionId)
		if i < requestsPerPlan-1 {
			assert.Equal(t, fullDelta, info.SubscriptionPostDelta)
		} else {
			assert.Equal(t, lastAppliedDelta, info.SubscriptionPostDelta)
			require.NoError(t, info.Billing.Settle(actualQuota), "repeated settle must be idempotent")
			assert.Equal(t, lastAppliedDelta, info.SubscriptionPostDelta)

			other := model.NewLogOther()
			appendBillingInfo(info, other)
			snap := other.Snapshot()
			assert.Equal(t, int64(preConsume)+lastAppliedDelta, snap["subscription_consumed"])
			assert.Equal(t, int64(0), snap["subscription_remain"])
			assert.Equal(t, planTotal, snap["subscription_used"])
		}
	}
	assert.Equal(t, planTotal, getSubscriptionUsed(t, subA.Id))
	assert.Zero(t, getSubscriptionUsed(t, subB.Id))

	// Requests 8..14 automatically switch to subscription B and exhaust it.
	for i := range requestsPerPlan {
		info, apiErr := runRequest(requestsPerPlan + i + 1)
		require.Nil(t, apiErr, "request %d should succeed on sub B", requestsPerPlan+i+1)
		assert.Equal(t, subB.Id, info.SubscriptionId)
		if i == requestsPerPlan-1 {
			assert.Equal(t, lastAppliedDelta, info.SubscriptionPostDelta)
		}
	}
	assert.Equal(t, planTotal, getSubscriptionUsed(t, subB.Id))

	// Request 15 is rejected at pre-consume because both plans are full and wallet overflow is disabled.
	_, apiErr := runRequest(2*requestsPerPlan + 1)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeInsufficientUserQuota, apiErr.GetErrorCode())

	// Token quota still accounts for the full actual cost of all 14 completed requests.
	assert.Equal(t, tokenInitialQuota-2*requestsPerPlan*actualQuota, getTokenRemainQuota(t, tokenID))
}

func TestPostConsumeQuotaRejectsSubscriptionOverrun(t *testing.T) {
	setupSubscriptionSettleTables(t)

	const (
		userID      = 903
		tokenID     = 903
		tokenRemain = 10_000
	)
	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-strict-post", tokenRemain)
	sub := seedSubscriptionPlanAndInstance(t, userID, 100, 90, false, time.Hour)

	info := &relaycommon.RelayInfo{
		UserId:         userID,
		TokenId:        tokenID,
		TokenKey:       "sk-sub-strict-post",
		BillingSource:  BillingSourceSubscription,
		SubscriptionId: sub.Id,
	}

	// PostConsumeQuota backs Realtime PreWssConsumeQuota and must stay strict.
	err := PostConsumeQuota(info, 25, 0, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "subscription used exceeds total")
	assert.Equal(t, int64(90), getSubscriptionUsed(t, sub.Id))
	assert.Zero(t, info.SubscriptionPostDelta)
	assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
}

func TestRecalculateTaskQuota_SubscriptionOverrunCapsPlan(t *testing.T) {
	setupSubscriptionSettleTables(t)
	ctx := context.Background()

	const (
		userID      = 904
		tokenID     = 904
		channelID   = 904
		preConsumed = 50
		actualQuota = 200
		tokenRemain = 500
	)

	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-task-overrun", tokenRemain)
	seedChannel(t, channelID)
	sub := seedSubscriptionPlanAndInstance(t, userID, 1000, 950, false, time.Hour)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceSubscription, sub.Id)
	require.NoError(t, model.DB.Create(task).Error)

	RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("subscription overrun settle"))

	assert.Equal(t, int64(1000), getSubscriptionUsed(t, sub.Id))
	assert.Equal(t, actualQuota, task.Quota)
	assert.Equal(t, actualQuota, getTaskQuota(t, task.ID))
	assert.Equal(t, tokenRemain-(actualQuota-preConsumed), getTokenRemainQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeConsume, log.Type)
	assert.Equal(t, actualQuota-preConsumed, log.Quota)
}

func TestWalletProbeRechecksStaleIngressQuota(t *testing.T) {
	setupSubscriptionSettleTables(t)
	const id = 942
	seedUser(t, id, 100)
	seedToken(t, id, id, "stale-ingress", 300)
	c := newBillingTestContext(t)
	c.Set("token_quota", 300)
	setting := operation_setting.GetQuotaSetting()
	previous := setting.TrustQuotaUSD
	t.Cleanup(func() { setting.TrustQuotaUSD = previous })
	setting.TrustQuotaUSD = 150 / common.QuotaPerUnit
	request := func(name string, snapshot int, force bool) *relaycommon.RelayInfo {
		return &relaycommon.RelayInfo{RequestId: name, UserId: id, TokenId: id, TokenKey: "stale-ingress", UserQuota: snapshot, ForcePreConsume: force, UserSetting: dto.UserSetting{BillingPreference: "subscription_first"}}
	}
	// An inflated snapshot cannot grant trust or authorize an overdraft.
	first := request("no-trust", 200, false)
	require.Nil(t, PreConsumeBilling(c, 40, first))
	assert.Equal(t, 40, first.FinalPreConsumedQuota)
	rejected := PreConsumeBilling(c, 70, request("insufficient", 200, true))
	require.NotNil(t, rejected)
	assert.Equal(t, types.ErrorCodeInsufficientUserQuota, rejected.GetErrorCode())
	assert.Equal(t, 60, getUserQuota(t, id))
	assert.Equal(t, 260, getTokenRemainQuota(t, id))
	require.Nil(t, PreConsumeBilling(c, 10, request("recovered", 1, true)))
	assert.Equal(t, 50, getUserQuota(t, id))
	assert.Equal(t, 250, getTokenRemainQuota(t, id))
}

func TestSubscriptionFirstWalletSwitch(t *testing.T) {
	setupSubscriptionSettleTables(t)
	checkSubscriptionFirstWalletSwitch(t)
}

func checkSubscriptionFirstWalletSwitch(t *testing.T) {
	t.Helper()
	const id = 907
	seedUser(t, id, 100)
	t.Cleanup(func() { assert.NoError(t, model.DB.Unscoped().Delete(&model.User{}, id).Error) })
	seedToken(t, id, id, "funding-switch", 100)
	t.Cleanup(func() { assert.NoError(t, model.DB.Unscoped().Delete(&model.Token{}, id).Error) })
	c := newBillingTestContext(t)
	request := func(name string) *relaycommon.RelayInfo {
		return &relaycommon.RelayInfo{RequestId: name, UserId: id, TokenId: id, TokenKey: "funding-switch", ForcePreConsume: true, OriginModelName: "test-model", UserSetting: dto.UserSetting{BillingPreference: "subscription_first", QuotaWarningEnabled: common.GetPointer(false)}}
	}
	wallet := request("wallet")
	require.Nil(t, PreConsumeBilling(c, 10, wallet))
	assert.Equal(t, BillingSourceWallet, wallet.BillingSource)
	require.NoError(t, SettleBilling(c, wallet, 15))
	assert.Equal(t, 85, getUserQuota(t, id))
	assert.Equal(t, 85, getTokenRemainQuota(t, id))
	sub := seedSubscriptionPlanAndInstance(t, id, 12, 0, false, time.Hour)
	t.Cleanup(func() {
		assert.NoError(t, model.DB.Where("user_subscription_id = ?", sub.Id).Delete(&model.SubscriptionPreConsumeRecord{}).Error)
		assert.NoError(t, model.DB.Delete(sub).Error)
		assert.NoError(t, model.DB.Delete(&model.SubscriptionPlan{}, sub.PlanId).Error)
		assert.NoError(t, model.PurgeSubscriptionPlanCache())
	})
	subscribed := request("subscription")
	require.Nil(t, PreConsumeBilling(c, 10, subscribed))
	assert.Equal(t, BillingSourceSubscription, subscribed.BillingSource)
	assert.Equal(t, sub.PlanId, subscribed.SubscriptionPlanId)
	assert.Equal(t, "Plan-12", subscribed.SubscriptionPlanTitle)
	replay := &SubscriptionFunding{requestId: subscribed.RequestId, userId: id, amount: 10}
	require.NoError(t, replay.PreConsume(10))
	assert.Equal(t, sub.PlanId, replay.PlanId)
	assert.Equal(t, "Plan-12", replay.PlanTitle)
	assert.EqualValues(t, 10, getSubscriptionUsed(t, sub.Id))
	require.NoError(t, SettleBilling(c, subscribed, 12))
	assert.EqualValues(t, 12, getSubscriptionUsed(t, sub.Id))
	var saved model.UserSubscription
	require.NoError(t, model.DB.First(&saved, sub.Id).Error)
	assert.Equal(t, sub.EndTime, saved.EndTime)
	assert.Equal(t, sub.PlanId, saved.PlanId)
	assert.Equal(t, "active", saved.Status)
	holds := model.GetUsageWriteStats().WalletHolds.Items
	rejected := PreConsumeBilling(c, 10, request("exhausted"))
	require.NotNil(t, rejected)
	assert.Equal(t, types.ErrorCodeInsufficientUserQuota, rejected.GetErrorCode())
	assert.Equal(t, 85, getUserQuota(t, id))
	assert.Equal(t, 73, getTokenRemainQuota(t, id))
	// A known subscriber with a strict plan must not incur another
	// speculative wallet hold, even after exhausting that plan.
	assert.Equal(t, holds, model.GetUsageWriteStats().WalletHolds.Items)
	require.NoError(t, model.DB.Model(sub).Update("allow_wallet_overflow", true).Error)
	overflow := request("overflow")
	require.Nil(t, PreConsumeBilling(c, 5, overflow))
	assert.Equal(t, BillingSourceWallet, overflow.BillingSource)
	assert.Equal(t, 80, getUserQuota(t, id))
	assert.Equal(t, 68, getTokenRemainQuota(t, id))
	overflow.Billing.Refund(c)
	require.NoError(t, common.WaitForBillingWorkers(t.Context()))
	require.NoError(t, model.DB.Model(sub).Update("status", "cancelled").Error)
	aborted := request("cancelled")
	require.Nil(t, PreConsumeBilling(c, 10, aborted))
	assert.Equal(t, BillingSourceWallet, aborted.BillingSource)
	assert.Equal(t, holds+1, model.GetUsageWriteStats().WalletHolds.Items)
	aborted.Billing.Refund(c)
	aborted.Billing.Refund(c)
	require.NoError(t, common.WaitForBillingWorkers(t.Context()))
	assert.Equal(t, 85, getUserQuota(t, id))
	assert.Equal(t, 73, getTokenRemainQuota(t, id))
}

func TestBillingSessionFailedSettlement(t *testing.T) {
	setupSubscriptionSettleTables(t)
	seedUser(t, 929, 80)
	session := &BillingSession{relayInfo: &relaycommon.RelayInfo{UserId: 929, TokenId: 930, RequestId: "failed-settlement"},
		funding: &WalletFunding{userId: 929, consumed: 20}, preConsumedQuota: 20, tokenConsumed: 20}
	require.Error(t, session.Settle(-1))
	require.Error(t, session.Settle(35))
	assert.False(t, session.NeedsRefund())
	assert.Equal(t, 80, getUserQuota(t, 929), "token failure rolls back the wallet debit")
	seedToken(t, 930, 929, "failed-settlement", 80)
	require.NoError(t, session.Settle(35))
	session.Refund(newBillingTestContext(t))
	require.NoError(t, common.WaitForBillingWorkers(t.Context()))
	assert.Equal(t, 65, getUserQuota(t, 929))
	assert.Equal(t, 65, getTokenRemainQuota(t, 930))
}
