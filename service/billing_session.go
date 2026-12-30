package service

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

// ---------------------------------------------------------------------------
// BillingSession — 统一计费会话
// ---------------------------------------------------------------------------

// BillingSession 封装单次请求的预扣费/结算/退款生命周期。
// 实现 relaycommon.BillingSettler 接口。
type BillingSession struct {
	relayInfo        *relaycommon.RelayInfo
	funding          FundingSource
	preConsumedQuota int    // 实际预扣额度（信任用户可能为 0）
	tokenConsumed    int    // 令牌额度实际扣减量
	extraReserved    int    // 发送前补充预扣的额度（订阅退款时需要单独回滚）
	trusted          bool   // 是否命中信任额度旁路
	settlementDelta  int    // 开始结算后固定差额，不能再追加预扣或退回预扣
	commitErr        error  // 提交结果不明时禁止重放非幂等增量
	settled          bool   // Settle 全部完成（资金 + 令牌）
	refunded         bool   // Refund 已调用
	lang             string // 请求声明的语言，为空表示未声明
	mu               sync.Mutex
}

// Settle 根据实际消耗额度进行结算。
// 事务回滚后可重试相同的差额。已交付的请求不能再按失败请求退款。
func (s *BillingSession) Settle(actualQuota int) error {
	return s.settle(actualQuota, false)
}

func (s *BillingSession) settle(actualQuota int, recordWalletUsage bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.funding.(*OrganizationFunding); ok {
		return s.settleOrganizationLocked(f, actualQuota, "")
	}
	if s.settled || s.refunded {
		return nil
	}
	if s.relayInfo.RealtimeCommitUnknown {
		return model.ErrSettlementCommitUnknown
	}
	if s.commitErr != nil {
		return s.commitErr
	}
	if actualQuota < 0 || actualQuota > common.MaxQuota {
		return errors.New("invalid settlement quota")
	}
	delta := actualQuota - s.GetPreConsumedQuota()
	if s.settlementDelta != 0 && delta != s.settlementDelta {
		return errors.New("cannot change quota during settlement retry")
	}
	if delta == 0 {
		s.settled = true
		return nil
	}
	s.settlementDelta = delta
	var err error
	switch {
	case recordWalletUsage && !s.relayInfo.IsPlayground:
		err = model.SettleWalletTokenUsage(s.relayInfo.RequestId, s.relayInfo.UserId, s.relayInfo.TokenId, s.relayInfo.TokenKey, delta, actualQuota)
	case recordWalletUsage:
		err = model.SettleWalletUsage(s.relayInfo.UserId, delta, actualQuota)
	default:
		err = s.funding.Settle(delta, settlementToken(s.relayInfo))
	}
	if err != nil {
		if errors.Is(err, model.ErrSettlementCommitUnknown) {
			s.commitErr = err
		}
		return err
	}
	if sub, ok := s.funding.(*SubscriptionFunding); ok {
		s.relayInfo.SubscriptionPostDelta += sub.settledDelta
	}
	s.settled = true
	return nil
}

// Refund 释放未交付请求的预扣费。企业同步写流水，个人异步退款。
func (s *BillingSession) Refund(c *gin.Context) {
	s.mu.Lock()
	if f, ok := s.funding.(*OrganizationFunding); ok {
		defer s.mu.Unlock()
		if s.settled || s.refunded {
			return
		}
		if f.review || f.segmented || s.relayInfo.RealtimeCommitUnknown {
			if err := s.reviewOrganizationLocked(f); err != nil {
				common.SysLog(common.LogText("error settling billing: %s", err.Error()))
			}
			return
		}
		// Synchronous release covers all three holds in a single operation.
		if err := f.Refund(); err != nil {
			common.SysLog(common.LogText("error refunding billing source: %s", err.Error()))
			if reviewErr := s.reviewOrganizationLocked(f); reviewErr != nil {
				common.SysLog(common.LogText("error settling billing: %s", reviewErr.Error()))
			}
			return
		}
		s.refunded = true
		return
	}
	if s.settled || s.refunded || !s.needsRefundLocked() {
		s.mu.Unlock()
		return
	}
	s.refunded = true
	s.mu.Unlock()

	logger.LogInfo(c, common.LogText("user %d request failed, refunding the pre-consumed quota (token_quota=%s, funding=%s)",
		s.relayInfo.UserId,
		logger.FormatQuota(s.tokenConsumed),
		s.funding.Source(),
	))

	// 复制需要的值到闭包中
	tokenId := s.relayInfo.TokenId
	tokenKey := s.relayInfo.TokenKey
	isPlayground := s.relayInfo.IsPlayground
	tokenConsumed := s.tokenConsumed
	extraReserved := s.extraReserved
	subscriptionId := s.relayInfo.SubscriptionId
	funding := s.funding

	common.RefundWorkers.Go(func() {
		// 1) 退还资金来源
		if err := funding.Refund(); err != nil {
			common.SysLog(common.LogText("error refunding billing source: %s", err.Error()))
		}
		if extraReserved > 0 && funding.Source() == BillingSourceSubscription && subscriptionId > 0 {
			if err := model.PostConsumeUserSubscriptionDelta(subscriptionId, -int64(extraReserved)); err != nil {
				common.SysLog(common.LogText("error refunding subscription extra reserved quota: %s", err.Error()))
			}
		}
		// 2) 退还令牌额度
		if tokenConsumed > 0 && !isPlayground {
			if err := model.IncreaseTokenQuota(tokenId, tokenKey, tokenConsumed); err != nil {
				common.SysLog(common.LogText("error refunding token quota: %s", err.Error()))
			}
		}
	})
}

// NeedsRefund 返回是否存在需要退还的预扣状态。
func (s *BillingSession) NeedsRefund() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.needsRefundLocked()
}

func (s *BillingSession) needsRefundLocked() bool {
	if s.settled || s.refunded || s.settlementDelta != 0 || s.relayInfo.RealtimeCommitUnknown {
		return false
	}
	if f, ok := s.funding.(*OrganizationFunding); ok {
		// Explicitly free requests still have a reservation to close.
		return !f.review && !f.segmented
	}
	if s.tokenConsumed > 0 {
		return true
	}
	// 订阅可能在 tokenConsumed=0 时仍预扣了额度
	if sub, ok := s.funding.(*SubscriptionFunding); ok && sub.preConsumed > 0 {
		return true
	}
	return false
}

// GetPreConsumedQuota 返回实际预扣的额度。
func (s *BillingSession) GetPreConsumedQuota() int {
	if _, ok := s.funding.(*OrganizationFunding); ok {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.preConsumedQuota
	}
	return s.preConsumedQuota + s.relayInfo.RealtimeChargedQuota
}

func (s *BillingSession) Reserve(targetQuota int) error {
	return s.reserve(targetQuota, false)
}

// ReserveBeforeSubmit 在发起上游请求前补扣，钱包余额必须覆盖差额。
func (s *BillingSession) ReserveBeforeSubmit(targetQuota int) error {
	return s.reserve(targetQuota, true)
}

func (s *BillingSession) reserve(targetQuota int, requireAvailableQuota bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if f, ok := s.funding.(*OrganizationFunding); ok {
		if err := s.reserveOrganizationLocked(f, f.attempt, targetQuota); err != nil {
			return err
		}
		return nil
	}
	if s.relayInfo != nil {
		_, imageRequest := s.relayInfo.Request.(*dto.ImageRequest)
		requireAvailableQuota = requireAvailableQuota || imageRequest || s.relayInfo.ImageRequestCount > 0
	}
	if s.settled || s.refunded || s.settlementDelta != 0 || s.trusted && !requireAvailableQuota || targetQuota <= s.preConsumedQuota {
		return nil
	}

	delta := targetQuota - s.preConsumedQuota
	if delta <= 0 {
		return nil
	}

	if err := s.reserveFunding(delta, requireAvailableQuota); err != nil {
		return err
	}
	if err := s.reserveToken(delta); err != nil {
		s.rollbackFundingReserve(delta)
		return err
	}

	s.preConsumedQuota += delta
	s.tokenConsumed += delta
	s.extraReserved += delta
	if requireAvailableQuota {
		s.trusted = false
	}
	s.syncRelayInfo()
	return nil
}

// ---------------------------------------------------------------------------
// PreConsume — 统一预扣费入口（含信任额度旁路）
// ---------------------------------------------------------------------------

// preConsume 执行预扣费：信任检查 -> 令牌预扣 -> 资金来源预扣。
// 任一步骤失败时原子回滚已完成的步骤。
func (s *BillingSession) preConsume(c *gin.Context, quota int) *types.NewAPIError {
	effectiveQuota := quota

	// ---- 信任额度旁路 ----
	if threshold, eligible := walletTrustThreshold(c, s.relayInfo); s.funding.Source() == BillingSourceWallet && eligible && float64(s.relayInfo.UserQuota) > threshold {
		s.trusted = true
		effectiveQuota = 0
		logger.LogInfo(c, common.LogText("user %d has enough quota, trusted without pre-consume (funding=%s)", s.relayInfo.UserId, s.funding.Source()))
	} else if effectiveQuota > 0 {
		logger.LogInfo(c, common.LogText("user %d needs pre-consume %s (funding=%s)", s.relayInfo.UserId, logger.FormatQuota(effectiveQuota), s.funding.Source()))
	}

	// ---- 1) 预扣令牌额度 ----
	if effectiveQuota > 0 {
		if err := PreConsumeTokenQuota(s.relayInfo, effectiveQuota); err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		s.tokenConsumed = effectiveQuota
	}

	// ---- 2) 预扣资金来源 ----
	if err := s.funding.PreConsume(effectiveQuota); err != nil {
		// 预扣费失败，回滚令牌额度
		if s.tokenConsumed > 0 && !s.relayInfo.IsPlayground {
			if rollbackErr := model.IncreaseTokenQuota(s.relayInfo.TokenId, s.relayInfo.TokenKey, s.tokenConsumed); rollbackErr != nil {
				common.SysLog(common.LogText("error rolling back token quota (userId=%d, tokenId=%d, amount=%d, fundingErr=%s): %s",
					s.relayInfo.UserId, s.relayInfo.TokenId, s.tokenConsumed, err.Error(), rollbackErr.Error()))
			}
			s.tokenConsumed = 0
		}
		// TODO: model 层应定义哨兵错误（如 ErrNoActiveSubscription），用 errors.Is 替代字符串匹配
		if errors.Is(err, ErrInsufficientWalletQuota) {
			userQuota, quotaErr := model.GetUserQuota(s.relayInfo.UserId, false)
			if quotaErr != nil {
				userQuota = 0
			}
			return types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgQuotaUserInsufficient, map[string]any{"Remaining": logger.FormatQuota(userQuota)})),
				types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
				types.ErrOptionWithSkipRetry())
		}
		errMsg := err.Error()
		if strings.Contains(errMsg, "no active subscription") || strings.Contains(errMsg, "subscription quota insufficient") {
			return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgQuotaSubscriptionInsufficient, map[string]any{"Error": errMsg})), types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}

	s.preConsumedQuota = effectiveQuota

	// ---- 同步 RelayInfo 兼容字段 ----
	s.syncRelayInfo()

	return nil
}

func (s *BillingSession) reserveFunding(delta int, requireAvailableQuota bool) error {
	switch funding := s.funding.(type) {
	case *WalletFunding:
		if requireAvailableQuota {
			// Image quantities and task retry prices are known before
			// submission. Reserve atomically instead of admitting wallet debt.
			if err := funding.PreConsume(delta); err != nil {
				if errors.Is(err, ErrInsufficientWalletQuota) {
					return types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry())
				}
				return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
			}
			return nil
		}
		// 与结算补扣（SettleBilling 正差额 → WalletFunding.Settle）语义一致：
		// 全额无条件扣减，余额不足的部分记为欠费（余额可为负），不中断请求，
		// 保证日志记录的预扣额度与用户余额的实际变动始终对账一致。
		// DecreaseUserQuota 仅在数据库错误时失败。
		if err := model.DecreaseUserQuota(funding.userId, delta, false); err != nil {
			return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}
		funding.consumed += delta
		return nil
	case *SubscriptionFunding:
		if err := model.PostConsumeUserSubscriptionDelta(funding.subscriptionId, int64(delta)); err != nil {
			return types.NewErrorWithStatusCode(
				errors.New(i18n.Translate(s.lang, i18n.MsgQuotaSubscriptionInsufficient, map[string]any{"Error": err.Error()})),
				types.ErrorCodeInsufficientUserQuota,
				http.StatusForbidden,
				types.ErrOptionWithSkipRetry(),
			)
		}
		return nil
	default:
		return types.NewError(fmt.Errorf("unsupported funding source: %s", s.funding.Source()), types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
}

func (s *BillingSession) rollbackFundingReserve(delta int) {
	switch funding := s.funding.(type) {
	case *WalletFunding:
		if err := model.IncreaseUserQuota(funding.userId, delta, false); err != nil {
			common.SysLog(common.LogText("error rolling back wallet funding reserve: %s", err.Error()))
		} else {
			funding.consumed -= delta
		}
	case *SubscriptionFunding:
		if err := model.PostConsumeUserSubscriptionDelta(funding.subscriptionId, -int64(delta)); err != nil {
			common.SysLog(common.LogText("error rolling back subscription funding reserve: %s", err.Error()))
		}
	}
}

func (s *BillingSession) reserveToken(delta int) error {
	if delta <= 0 || s.relayInfo.IsPlayground {
		return nil
	}
	if err := PreConsumeTokenQuota(s.relayInfo, delta); err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	return nil
}

// Only the wallet may skip a hold. Subscriptions always need a positive
// pre-consumption record, and asynchronous tasks force a full reservation.
func walletTrustThreshold(c *gin.Context, info *relaycommon.RelayInfo) (float64, bool) {
	if info.ForcePreConsume {
		return 0, false
	}
	threshold := operation_setting.GetQuotaSetting().TrustQuotaUSD * common.QuotaPerUnit
	if threshold <= 0 || math.IsNaN(threshold) || math.IsInf(threshold, 0) {
		return 0, false
	}
	return threshold, info.TokenUnlimited || float64(c.GetInt("token_quota")) > threshold
}

// syncRelayInfo 将 BillingSession 的状态同步到 RelayInfo 的兼容字段上。
func (s *BillingSession) syncRelayInfo() {
	info := s.relayInfo
	info.FinalPreConsumedQuota = s.preConsumedQuota
	info.BillingSource = s.funding.Source()

	if sub, ok := s.funding.(*SubscriptionFunding); ok {
		info.SubscriptionId = sub.subscriptionId
		info.SubscriptionPreConsumed = sub.preConsumed + int64(s.extraReserved)
		info.SubscriptionPostDelta = 0
		info.SubscriptionAmountTotal = sub.AmountTotal
		info.SubscriptionAmountUsedAfterPreConsume = sub.AmountUsedAfter + int64(s.extraReserved)
		info.SubscriptionPlanId = sub.PlanId
		info.SubscriptionPlanTitle = sub.PlanTitle
	} else {
		info.SubscriptionId = 0
		info.SubscriptionPreConsumed = 0
	}
}

// ---------------------------------------------------------------------------
// NewBillingSession 工厂 — 根据计费偏好创建会话并处理回退
// ---------------------------------------------------------------------------

// Only a hint to check the database before a speculative wallet hold.
// A collision evicts a hint, never an entitlement. No negative caching:
// the guarded hold still checks for new subscriptions in its transaction.
var subscriptionHints [8192]atomic.Int64

// NewBillingSession 根据用户计费偏好创建 BillingSession，处理 subscription_first / wallet_first 的回退。
func NewBillingSession(c *gin.Context, relayInfo *relaycommon.RelayInfo, preConsumedQuota int) (*BillingSession, *types.NewAPIError) {
	if relayInfo == nil {
		return nil, types.NewError(fmt.Errorf("relayInfo is nil"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	if requiresOrganizationBilling(c, relayInfo) {
		return reserveOrganizationBilling(c, relayInfo, preConsumedQuota)
	}
	pref := common.NormalizeBillingPreference(relayInfo.UserSetting.BillingPreference)

	// 钱包路径需要先检查用户额度
	// With probe=true, nil/nil means no charge was made and the caller
	// must run the full preference decision. Never bypass a subscription
	// on the strength of a cached wallet balance.
	tryWallet := func(probe bool) (*BillingSession, *types.NewAPIError) {
		// A sufficient ingress snapshot is only a hint to attempt the
		// guarded hold. Never grant trust or reject on a stale balance.
		userQuota := relayInfo.UserQuota
		threshold, eligible := walletTrustThreshold(c, relayInfo)
		var err error
		if !probe || eligible || userQuota < preConsumedQuota {
			userQuota, err = model.GetUserQuota(relayInfo.UserId, false)
		}
		if probe && (err != nil || userQuota < preConsumedQuota) {
			return nil, nil
		}
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if userQuota <= 0 {
			return nil, types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgQuotaUserInsufficient, map[string]any{"Remaining": logger.FormatQuota(userQuota)})),
				types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
				types.ErrOptionWithSkipRetry())
		}
		if userQuota-preConsumedQuota < 0 {
			return nil, types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgQuotaPreConsumeInsufficient, map[string]any{"Remaining": logger.FormatQuota(userQuota), "Required": logger.FormatQuota(preConsumedQuota)})),
				types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
				types.ErrOptionWithSkipRetry())
		}
		wallet := &WalletFunding{userId: relayInfo.UserId}
		session := &BillingSession{
			relayInfo: relayInfo,
			funding:   wallet,
			lang:      i18n.StatedLang(c),
		}
		if probe {
			if eligible && float64(userQuota) > threshold {
				return nil, nil
			}
			reserved, reserveErr := model.TryReserveWalletUsage(relayInfo.RequestId, relayInfo.UserId, relayInfo.TokenId, relayInfo.TokenKey, preConsumedQuota)
			if reserveErr != nil {
				return nil, types.NewError(reserveErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
			}
			if !reserved {
				return nil, nil
			}
			session.tokenConsumed = preConsumedQuota
			session.preConsumedQuota = preConsumedQuota
			wallet.consumed = preConsumedQuota
			relayInfo.UserQuota = userQuota
			session.syncRelayInfo()
			return session, nil
		}
		relayInfo.UserQuota = userQuota
		if apiErr := session.preConsume(c, preConsumedQuota); apiErr != nil {
			return nil, apiErr
		}
		return session, nil
	}

	trySubscription := func() (*BillingSession, *types.NewAPIError) {
		subConsume := int64(preConsumedQuota)
		if subConsume <= 0 {
			subConsume = 1
		}
		session := &BillingSession{
			relayInfo: relayInfo,
			lang:      i18n.StatedLang(c),
			funding: &SubscriptionFunding{
				requestId: relayInfo.RequestId,
				userId:    relayInfo.UserId,
				modelName: relayInfo.GetBillingModelName(),
				amount:    subConsume,
			},
		}
		// 必须传 subConsume 而非 preConsumedQuota，保证 SubscriptionFunding.amount、
		// preConsume 参数和 FinalPreConsumedQuota 三者一致，避免订阅多扣费。
		if apiErr := session.preConsume(c, int(subConsume)); apiErr != nil {
			return nil, apiErr
		}
		return session, nil
	}

	switch pref {
	case "subscription_only":
		return trySubscription()
	case "wallet_only":
		return tryWallet(false)
	case "wallet_first":
		session, err := tryWallet(false)
		if err != nil {
			if err.GetErrorCode() == types.ErrorCodeInsufficientUserQuota {
				return trySubscription()
			}
			return nil, err
		}
		return session, nil
	case "subscription_first":
		fallthrough
	default:
		userID := relayInfo.UserId
		canProbe := userID > 0 && relayInfo.TokenId > 0 && preConsumedQuota > 0 && !relayInfo.IsPlayground && !relayInfo.TokenUnlimited && !common.BatchUpdateEnabled
		hint := &subscriptionHints[uint(userID)%uint(len(subscriptionHints))]
		var hasSub bool
		var err error
		if canProbe && hint.Load() == int64(userID) {
			hasSub, err = model.HasActiveUserSubscription(userID)
			if err != nil {
				return nil, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
			}
			if !hasSub {
				// An expired hint must not bypass paired holds or receipts.
				hint.CompareAndSwap(int64(userID), 0)
			}
		}
		if !hasSub {
			if canProbe {
				if session, err := tryWallet(true); session != nil || err != nil {
					return session, err
				}
			}
			// Even a previously inactive subscription may have changed
			// during the hold. Recheck before using the fallback wallet.
			hasSub, err = model.HasActiveUserSubscription(userID)
			if err != nil {
				return nil, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
			}
			if !hasSub {
				return tryWallet(false)
			}
			hint.Store(int64(userID))
		}
		session, apiErr := trySubscription()
		if apiErr != nil {
			if apiErr.GetErrorCode() == types.ErrorCodeInsufficientUserQuota {
				// 仅当用户的活跃订阅允许钱包回退时才回退到钱包，否则返回订阅额度不足错误
				allowOverflow, overflowErr := model.UserActiveSubscriptionsAllowWalletOverflow(relayInfo.UserId)
				if overflowErr != nil {
					return nil, types.NewError(overflowErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
				}
				if allowOverflow {
					return tryWallet(false)
				}
				return nil, apiErr
			}
			return nil, apiErr
		}
		return session, nil
	}
}

// Settled distinguishes a confirmed posting from an ambiguous commit. A
// failed settlement can also report NeedsRefund=false after delivery.
func (s *BillingSession) Settled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settled
}
