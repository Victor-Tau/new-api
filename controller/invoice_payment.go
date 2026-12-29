package controller

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/charge"
	"github.com/stripe/stripe-go/v81/checkout/session"
	"golang.org/x/sync/singleflight"
)

// Keep presentment_details, which the pinned Stripe SDK does not expose.
type stripeInvoiceCharge struct {
	ID             string                `json:"id"`
	Object         string                `json:"object"`
	Livemode       bool                  `json:"livemode"`
	PaymentIntent  *stripe.PaymentIntent `json:"payment_intent"`
	Amount         int64                 `json:"amount"`
	AmountRefunded *int64                `json:"amount_refunded"`
	Currency       string                `json:"currency"`
	Presentment    *struct {
		Amount   int64  `json:"presentment_amount"`
		Currency string `json:"presentment_currency"`
	} `json:"presentment_details"`
}

func (c stripeInvoiceCharge) refund() (model.StripeInvoiceRefund, error) {
	if c.Object != "charge" || !strings.HasPrefix(c.ID, "ch_") || c.Amount <= 0 || c.AmountRefunded == nil ||
		*c.AmountRefunded < 0 || *c.AmountRefunded > c.Amount || c.Currency == "" {
		return model.StripeInvoiceRefund{}, errors.New("invalid Stripe charge")
	}
	if *c.AmountRefunded == 0 || strings.EqualFold(c.Currency, "CNY") {
		return model.StripeInvoiceRefund{Cents: *c.AmountRefunded}, nil
	}
	if *c.AmountRefunded == c.Amount && c.Presentment != nil && strings.EqualFold(c.Presentment.Currency, "CNY") && c.Presentment.Amount > 0 {
		return model.StripeInvoiceRefund{Cents: c.Presentment.Amount}, nil
	}
	// A refund in a different integration currency is not a CNY amount.
	// Exclude this order instead of estimating a partial refund at an FX rate.
	return model.StripeInvoiceRefund{Unverified: true}, nil
}

// The caller has already verified the Stripe webhook signature. Snapshot
// events include the Charge. Thin events require an authenticated retrieval.
func applyStripeInvoiceRefund(ctx context.Context, data *stripe.EventData, thin bool, chargeID string, live bool) error {
	if !live {
		return nil
	}
	if thin {
		client := charge.Client{B: stripe.GetBackend(stripe.APIBackend), Key: setting.StripeApiSecret}
		params := &stripe.ChargeParams{}
		params.Context = ctx
		receipt, err := client.Get(chargeID, params)
		if err != nil {
			return err
		}
		if receipt.ID != chargeID || receipt.LastResponse == nil {
			return errors.New("unexpected Stripe charge")
		}
		data = &stripe.EventData{Raw: receipt.LastResponse.RawJSON}
	}
	var c stripeInvoiceCharge
	if data == nil || common.Unmarshal(data.Raw, &c) != nil || !c.Livemode {
		return errors.New("invalid Stripe refund event")
	}
	if c.PaymentIntent == nil {
		return nil // Stripe also delivers unrelated charges for a shared account.
	}
	refund, err := c.refund()
	if err != nil {
		return err
	}
	intentID := c.PaymentIntent.ID
	err = model.RecordStripeInvoiceRefund(ctx, intentID, "", refund)
	if !errors.Is(err, model.ErrTopUpNotFound) {
		return err
	}

	// Before checkout fulfillment and on older orders the payment intent is
	// not yet saved locally. Ask Stripe for the one session bound to it.
	client := session.Client{B: stripe.GetBackend(stripe.APIBackend), Key: setting.StripeApiSecret}
	params := &stripe.CheckoutSessionListParams{PaymentIntent: stripe.String(intentID)}
	params.Context, params.Single, params.Limit = ctx, true, stripe.Int64(2)
	iter := client.List(params)
	if iter.Err() != nil {
		return iter.Err()
	}
	list := iter.CheckoutSessionList()
	if len(list.Data) == 0 {
		return nil
	}
	checkout := list.Data[0]
	if len(list.Data) != 1 || list.HasMore || !checkout.Livemode || !strings.HasPrefix(checkout.ID, "cs_") ||
		checkout.PaymentIntent == nil || checkout.PaymentIntent.ID != intentID {
		return errors.New("unexpected Stripe refund checkout")
	}
	err = model.RecordStripeInvoiceRefund(ctx, intentID, stripeTradeNo(checkout.ID), refund)
	if errors.Is(err, model.ErrTopUpNotFound) {
		return nil
	}
	return err
}

var invoiceReceiptLookups singleflight.Group

// Only the balance page triggers this best-effort, single-page backfill.
// No Stripe request is issued while holding an invoice transaction open.
func reconcileStripeInvoicePayments(ctx context.Context, userID int) error {
	if !isStripeTopUpEnabled() {
		return nil
	}
	_, err, _ := invoiceReceiptLookups.Do(strconv.Itoa(userID), func() (any, error) {
		return nil, reconcileLegacyStripeOrders(ctx, userID)
	})
	return err
}

func reconcileLegacyStripeOrders(ctx context.Context, userID int) error {
	var user model.User
	if err := model.DB.WithContext(ctx).Select("stripe_customer").Where("id = ?", userID).Take(&user).Error; err != nil {
		return err
	}
	if !strings.HasPrefix(user.StripeCustomer, "cus_") {
		return nil
	}
	orders, err := model.LegacyStripeInvoiceOrders(ctx, userID)
	if err != nil || len(orders) == 0 {
		return err
	}
	trades := make(map[string]bool, len(orders))
	for _, order := range orders {
		trades[order.TradeNo] = true
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	client := session.Client{B: stripe.GetBackend(stripe.APIBackend), Key: setting.StripeApiSecret}
	params := &stripe.CheckoutSessionListParams{
		Customer: stripe.String(user.StripeCustomer), Status: stripe.String("complete"),
		CreatedRange: &stripe.RangeQueryParams{LesserThanOrEqual: orders[0].CreateTime + 60},
	}
	params.Context, params.Single, params.Limit = lookupCtx, true, stripe.Int64(100)
	params.AddExpand("data.payment_intent.latest_charge")
	iter := client.List(params)
	if iter.Err() != nil || iter.CheckoutSessionList().LastResponse == nil {
		logger.LogWarn(ctx, common.LogText("Stripe invoice receipt lookup failed user_id=%d", userID))
		return nil // Keep already verified orders available during provider failures.
	}
	var page struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := common.Unmarshal(iter.CheckoutSessionList().LastResponse.RawJSON, &page); err != nil {
		return err
	}
	for _, raw := range page.Data {
		var checkout struct {
			ID            string `json:"id"`
			Customer      string `json:"customer"`
			Status        string `json:"status"`
			PaymentIntent struct {
				ID     string              `json:"id"`
				Charge stripeInvoiceCharge `json:"latest_charge"`
			} `json:"payment_intent"`
		}
		if common.Unmarshal(raw, &checkout) != nil || checkout.Customer != user.StripeCustomer ||
			checkout.Status != "complete" || !strings.HasPrefix(checkout.ID, "cs_") {
			continue
		}
		tradeNo := stripeTradeNo(checkout.ID)
		if !trades[tradeNo] {
			continue
		}
		payment := stripeWalletPayment(raw)
		receipt := checkout.PaymentIntent.Charge
		if !strings.HasPrefix(payment.StripePaymentIntent, "pi_") || !receipt.Livemode ||
			receipt.PaymentIntent == nil || receipt.PaymentIntent.ID != payment.StripePaymentIntent {
			continue
		}
		refund, err := receipt.refund()
		if err != nil {
			continue
		}
		if err := model.BackfillStripeInvoiceReceipt(ctx, userID, tradeNo, payment, refund); err != nil {
			return err
		}
	}
	return nil
}
