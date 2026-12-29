package controller

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/checkout/session"
	"golang.org/x/sync/singleflight"
)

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
			ID       string `json:"id"`
			Customer string `json:"customer"`
			Status   string `json:"status"`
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
		if !strings.HasPrefix(payment.StripePaymentIntent, "pi_") {
			continue
		}
		if err := model.BackfillStripeInvoiceReceipt(ctx, userID, tradeNo, payment); err != nil {
			return err
		}
	}
	return nil
}
