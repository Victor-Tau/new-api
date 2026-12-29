package model

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func invoicePaymentOrders(tx *gorm.DB, userID int) *gorm.DB {
	return tx.Model(&TopUp{}).
		Where("user_id = ? AND status = ?", userID, common.TopUpStatusSuccess).
		Where("payment_provider = ? AND payment_method = ?", PaymentProviderStripe, PaymentMethodStripe)
}

// Only checkout receipts captured in the settlement transaction or verified
// against Stripe are eligible. Wallet credit, quote and display units never
// enter the sum. PostgreSQL SUM(bigint) accumulates in arbitrary precision.
func invoicePayments(tx *gorm.DB, userID int) (paidCents, refundedCents int64, err error) {
	err = invoicePaymentOrders(tx, userID).
		Where("stripe_paid_cents > 0 AND stripe_refund_unverified IS NOT TRUE").
		Where("COALESCE(stripe_refunded_cents, 0) BETWEEN 0 AND stripe_paid_cents").
		Select("COALESCE(SUM(stripe_paid_cents), 0), COALESCE(SUM(stripe_refunded_cents), 0)").
		Row().Scan(&paidCents, &refundedCents)
	return
}

func (order *TopUp) recordStripeReceipt(payment WalletTopUpPayment) error {
	if id := payment.StripePaymentIntent; id != "" {
		if !strings.HasPrefix(id, "pi_") || len(id) > 255 || order.StripePaymentIntent != nil && *order.StripePaymentIntent != id {
			return ErrPaymentMethodMismatch
		}
		order.StripePaymentIntent = &id
	}
	order.StripePaidCents = new(int64)
	if payment.Currency != "CNY" || payment.StripePaymentIntent == "" {
		return nil
	}
	cents := payment.Amount.Shift(2)
	if cents.IsPositive() && cents.IsInteger() && !cents.GreaterThan(decimal.NewFromInt(common.MaxWalletQuota)) {
		*order.StripePaidCents = cents.IntPart()
	}
	return nil
}

// A refund can arrive before checkout completion. In that case the caller
// obtains the trade number from Stripe's session for the payment intent.
// Follow Recharge's lock order (order, then account). Invoice reservations
// only lock the account and never take an order lock.
func updateStripeInvoiceOrder(ctx context.Context, intent, tradeNo string, fn func(*TopUp) error) error {
	if !strings.HasPrefix(intent, "pi_") || len(intent) > 255 {
		return ErrPaymentMethodMismatch
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var order TopUp
		query := lockForUpdate(tx).Where("payment_provider = ? AND payment_method = ?", PaymentProviderStripe, PaymentMethodStripe)
		if tradeNo == "" {
			query = query.Where("stripe_payment_intent = ?", intent)
		} else {
			query = query.Where("trade_no = ?", tradeNo)
		}
		if err := query.Take(&order).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTopUpNotFound
			}
			return err
		}
		if order.StripePaymentIntent != nil && *order.StripePaymentIntent != intent {
			return ErrPaymentMethodMismatch
		}
		if err := lockForUpdate(tx).Unscoped().Select("id").Where("id = ?", order.UserId).Take(&User{}).Error; err != nil {
			return err
		}
		order.StripePaymentIntent = &intent
		if err := fn(&order); err != nil {
			return err
		}
		return tx.Model(&order).Select("stripe_payment_intent", "stripe_paid_cents", "stripe_refunded_cents", "stripe_refund_unverified").Updates(&order).Error
	})
}

// Stripe reports cumulative refunds. Replays and older snapshots cannot
// reduce an already recorded refund or restore an unverified balance.
type StripeInvoiceRefund struct {
	Cents      int64
	Unverified bool
}

func (r StripeInvoiceRefund) apply(order *TopUp) error {
	if r.Cents < 0 || r.Cents > common.MaxWalletQuota {
		return errors.New("invalid Stripe refund amount")
	}
	order.StripeRefundedCents = max(order.StripeRefundedCents, r.Cents)
	order.StripeRefundUnverified = order.StripeRefundUnverified || r.Unverified
	return nil
}

func RecordStripeInvoiceRefund(ctx context.Context, intent, tradeNo string, r StripeInvoiceRefund) error {
	return updateStripeInvoiceOrder(ctx, intent, tradeNo, r.apply)
}

func BackfillStripeInvoiceReceipt(ctx context.Context, userID int, tradeNo string, payment WalletTopUpPayment, refund StripeInvoiceRefund) error {
	return updateStripeInvoiceOrder(ctx, payment.StripePaymentIntent, tradeNo, func(order *TopUp) error {
		if order.UserId != userID || order.Status != common.TopUpStatusSuccess {
			return ErrTopUpStatusInvalid
		}
		if order.StripePaidCents == nil {
			if err := order.recordStripeReceipt(payment); err != nil {
				return err
			}
		}
		return refund.apply(order)
	})
}

// Earlier v0.5.4 logs only identify the checkout quote. Require an exact
// Stripe callback log for this account, timestamp and quote, or a referral
// settlement keyed to the original order. Neither is used as the paid amount.
// The caller still has to match the server-bound Checkout Session ID and
// verify its actual payment and refunds before persisting a receipt.
func LegacyStripeInvoiceOrders(ctx context.Context, userID int) ([]TopUp, error) {
	var orders []TopUp
	db := DB.WithContext(ctx)
	err := invoicePaymentOrders(db, userID).
		Where("stripe_paid_cents IS NULL AND complete_time > 0 AND trade_no ~ '^stripe_[a-f0-9]{32}$'").
		Order("create_time DESC").Find(&orders).Error
	if err != nil || len(orders) == 0 {
		return nil, err
	}

	var settledIDs []int
	err = db.Model(&ReferralRebate{}).Where("top_up_id IN (?) AND redemption_id IS NULL AND paid_currency = ?",
		invoicePaymentOrders(db, userID).Select("id").Where("stripe_paid_cents IS NULL"), "CNY").
		Pluck("top_up_id", &settledIDs).Error
	if err != nil {
		return nil, err
	}
	settled := make(map[int]bool, len(settledIDs))
	for _, id := range settledIDs {
		settled[id] = true
	}

	var logs []Log
	err = LOG_DB.WithContext(ctx).Select("created_at", "other").
		Where("user_id = ? AND type = ?", userID, LogTypeTopup).Find(&logs).Error
	if err != nil {
		return nil, err
	}
	byTime := make(map[int64][]Log)
	for _, log := range logs {
		byTime[log.CreatedAt] = append(byTime[log.CreatedAt], log)
	}
	counts := make(map[int64]int)
	for _, order := range orders {
		counts[order.CompleteTime]++
	}
	var eligible []TopUp
	for _, order := range orders {
		matches := byTime[order.CompleteTime]
		if settled[order.Id] || counts[order.CompleteTime] == 1 && len(matches) == 1 && stripeCreditLogMatches(order, matches[0]) {
			eligible = append(eligible, order)
		}
	}
	return eligible, nil
}

func stripeCreditLogMatches(order TopUp, entry Log) bool {
	var meta struct {
		Admin struct {
			Method   string `json:"payment_method"`
			Callback string `json:"callback_payment_method"`
		} `json:"admin_info"`
		Parts []struct {
			Key    string `json:"key"`
			Params struct {
				Amount float64 `json:"amount"`
			} `json:"params"`
		} `json:"content_parts"`
	}
	if common.UnmarshalJsonStr(entry.Other, &meta) != nil || meta.Admin.Method != PaymentMethodStripe ||
		meta.Admin.Callback != PaymentProviderStripe || len(meta.Parts) != 1 ||
		meta.Parts[0].Key != "Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}" {
		return false
	}
	quote := float64(order.Amount)
	if order.CheckoutMoney != nil {
		quote = *order.CheckoutMoney
	}
	return quote > 0 && meta.Parts[0].Params.Amount == quote
}
