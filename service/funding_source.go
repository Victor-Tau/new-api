package service

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// ---------------------------------------------------------------------------
// FundingSource — 资金来源接口（个人钱包、订阅或企业钱包）
// ---------------------------------------------------------------------------

// FundingSource 抽象了预扣费的资金来源。
type FundingSource interface {
	// Source 返回资金来源标识："wallet"、"subscription" 或 "organization"
	Source() string
	// PreConsume 从该资金来源预扣 amount 额度
	PreConsume(amount int) error
	// Settle 在同一事务内调整资金来源和令牌（正数补扣，负数退还）
	Settle(delta int, token *model.SettlementToken) error
	// Refund 退还所有预扣费
	Refund() error
}

// OrganizationFunding is owned by one BillingSession. The session mutex
// serializes its fields, while the ledger enforces cross-process correctness.
type OrganizationFunding struct {
	chargeID  string
	requestID string
	attempt   model.OrganizationCharge
	sequence  int
	total     int // largest authorized total, including confirmed segments
	segmented bool
	review    bool
}

func (f *OrganizationFunding) Source() string { return BillingSourceOrganization }

func (f *OrganizationFunding) Settle(delta int, token *model.SettlementToken) error {
	if token != nil || delta < -f.total || delta > common.MaxQuota-f.total {
		return model.ErrOrganizationOperation
	}
	return f.settleTotal(f.total+delta, "")
}

func (f *OrganizationFunding) settleTotal(quota int, usage string) error {
	if f.review {
		return model.ErrOrganizationConflict
	}
	_, err := model.ApplyOrganizationOperation(f.operation(model.OrgSettle, quota, usage))
	return err
}

func (f *OrganizationFunding) Refund() error {
	if f.review || f.segmented {
		return model.ErrOrganizationConflict
	}
	_, err := model.ApplyOrganizationOperation(f.operation(model.OrgRelease, 0, ""))
	return err
}

// ---------------------------------------------------------------------------
// WalletFunding — 钱包资金来源实现
// ---------------------------------------------------------------------------

// ErrInsufficientWalletQuota 钱包原子预扣失败（余额不足），未发生任何扣减。
// BillingSession 据此映射为 ErrorCodeInsufficientUserQuota，
// 使 wallet_first 等计费偏好可以回退到订阅。
var ErrInsufficientWalletQuota = errors.New("wallet quota insufficient")

type WalletFunding struct {
	userId   int
	consumed int // 实际预扣的用户额度
}

func (w *WalletFunding) Source() string { return BillingSourceWallet }

func (w *WalletFunding) PreConsume(amount int) error {
	if amount <= 0 {
		return nil
	}
	reserved, err := model.TryReserveUserQuota(w.userId, amount)
	if err != nil {
		return err
	}
	if !reserved {
		return ErrInsufficientWalletQuota
	}
	// 发送前补扣会再次预扣，累加后退款才能退回全部预扣。
	w.consumed += amount
	return nil
}

func (w *WalletFunding) Settle(delta int, token *model.SettlementToken) error {
	return model.SettleWalletQuota(w.userId, delta, token)
}

func (w *WalletFunding) Refund() error {
	if w.consumed <= 0 {
		return nil
	}
	// IncreaseUserQuota 是 quota += N 的非幂等操作，不能重试，否则会多退额度。
	// 订阅的 RefundSubscriptionPreConsume 有 requestId 幂等保护所以可以重试。
	return model.IncreaseUserQuota(w.userId, w.consumed, false)
}

// ---------------------------------------------------------------------------
// SubscriptionFunding — 订阅资金来源实现
// ---------------------------------------------------------------------------

type SubscriptionFunding struct {
	requestId      string
	userId         int
	modelName      string
	amount         int64 // 预扣的订阅额度（subConsume）
	subscriptionId int
	preConsumed    int64
	settledDelta   int64
	// 以下字段在 PreConsume 成功后填充，供 RelayInfo 同步使用
	AmountTotal     int64
	AmountUsedAfter int64
	PlanId          int
	PlanTitle       string
}

func (s *SubscriptionFunding) Source() string { return BillingSourceSubscription }

func (s *SubscriptionFunding) PreConsume(_ int) error {
	// amount 参数被忽略，使用内部 s.amount（已在构造时根据 preConsumedQuota 计算）
	res, err := model.PreConsumeUserSubscription(s.requestId, s.userId, s.modelName, 0, s.amount)
	if err != nil {
		return err
	}
	s.subscriptionId = res.UserSubscriptionId
	s.preConsumed = res.PreConsumed
	s.AmountTotal = res.AmountTotal
	s.AmountUsedAfter = res.AmountUsedAfter
	// A new hold already loaded its plan for the reset check. A replay
	// can return before that check and still needs the original lookup.
	planInfo := res.PlanInfo
	if planInfo == nil {
		planInfo, _ = model.GetSubscriptionPlanInfoByUserSubscriptionId(res.UserSubscriptionId)
	}
	if planInfo != nil {
		s.PlanId = planInfo.PlanId
		s.PlanTitle = planInfo.PlanTitle
	}
	return nil
}

func (s *SubscriptionFunding) Settle(delta int, token *model.SettlementToken) error {
	applied, err := model.SettleSubscriptionQuota(s.subscriptionId, int64(delta), token)
	if err != nil {
		return err
	}
	s.settledDelta = applied
	return nil
}

func (s *SubscriptionFunding) Refund() error {
	if s.preConsumed <= 0 {
		return nil
	}
	return refundWithRetry(func() error {
		return model.RefundSubscriptionPreConsume(s.requestId)
	})
}

// refundWithRetry 尝试多次执行退款操作以提高成功率，只能用于基于事务的退款函数！！！！！！
// try to refund with retries, only for refund functions based on transactions!!!
func refundWithRetry(fn func() error) error {
	if fn == nil {
		return nil
	}
	const maxAttempts = 3
	var lastErr error
	for i := range maxAttempts {
		if err := fn(); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if i < maxAttempts-1 {
			time.Sleep(time.Duration(200*(i+1)) * time.Millisecond)
		}
	}
	return lastErr
}
