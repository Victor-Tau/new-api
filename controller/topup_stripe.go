package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/checkout/session"
	"github.com/stripe/stripe-go/v81/price"
	"github.com/stripe/stripe-go/v81/webhook"
)

var stripeAdaptor = &StripeAdaptor{}

// StripePayRequest represents a payment request for Stripe checkout.
type StripePayRequest struct {
	// Amount is in display units, including raw tokens in TOKENS mode.
	Amount int64 `json:"amount"`
	// PaymentMethod specifies the payment method (e.g., "stripe").
	PaymentMethod string `json:"payment_method"`
	// SuccessURL is the optional custom URL to redirect after successful payment.
	// If empty, defaults to the server's console log page.
	SuccessURL string `json:"success_url,omitempty"`
	// CancelURL is the optional custom URL to redirect when payment is canceled.
	// If empty, defaults to the server's console topup page.
	CancelURL string `json:"cancel_url,omitempty"`
}

type StripeAdaptor struct {
}

func (*StripeAdaptor) RequestAmount(c *gin.Context, req *StripePayRequest) {
	id := c.GetInt("id")
	membership, err := model.GetUserVIPMembership(id)
	if err != nil {
		paymentError(c, common.NewMessage("Failed to get the user group"))
		return
	}
	quote, ok := checkedStripeQuote(c, id, req.Amount, membership.Group, membership.VIPLevel)
	if !ok {
		return
	}
	scale := stripeChargeScale(quote.Currency)
	c.JSON(http.StatusOK, gin.H{
		"message":     "success",
		"data":        quote.Total.StringFixed(scale),
		"subtotal":    quote.Subtotal.StringFixed(scale),
		"service_fee": quote.ServiceFee.StringFixed(scale),
		"currency":    strings.ToUpper(quote.Currency),
	})
}

func (*StripeAdaptor) RequestPay(c *gin.Context, req *StripePayRequest) {
	if req.PaymentMethod != model.PaymentMethodStripe {
		paymentError(c, common.NewMessage("Unsupported payment channel"))
		return
	}
	if req.SuccessURL != "" && common.ValidateRedirectURL(req.SuccessURL) != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Payment success redirect URL is not in the trusted domain list"), gin.H{"data": ""})
		return
	}

	if req.CancelURL != "" && common.ValidateRedirectURL(req.CancelURL) != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Payment cancel redirect URL is not in the trusted domain list"), gin.H{"data": ""})
		return
	}

	id := c.GetInt("id")
	user, err := model.GetUserById(id, false)
	if err != nil || user == nil {
		paymentError(c, common.NewMessage("User does not exist"))
		return
	}
	quote, ok := checkedStripeQuote(c, id, req.Amount, user.Group, user.VIPLevel)
	if !ok {
		return
	}
	checkout, err := createStripeTopUpSession(c.Request.Context(), user.StripeCustomer, user.Email, quote, req.SuccessURL, req.CancelURL)
	if err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Stripe failed to create Checkout Session user_id=%d amount=%d error=%q", id, req.Amount, err.Error()))
		paymentError(c, common.NewMessage("Failed to start payment"))
		return
	}

	referenceId := stripeTradeNo(checkout.ID)
	// Stripe stores the wallet amount separately from the fee-inclusive checkout.
	topUp := quote.quantity.pendingOrder(id, referenceId, model.PaymentProviderStripe, model.PaymentMethodStripe, quote.walletAmount.InexactFloat64())
	topUp.CheckoutMoney = new(quote.Total.InexactFloat64())
	err = topUp.Insert()
	if err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Stripe failed to create top-up order user_id=%d trade_no=%s amount=%d error=%q", id, referenceId, req.Amount, err.Error()))
		paymentError(c, common.NewMessage("Failed to create order"))
		return
	}
	total := decimal.NewFromInt(checkout.AmountSubtotal).Shift(-stripeChargeScale(string(checkout.Currency)))
	logger.LogInfo(c.Request.Context(), common.LogText("Stripe top-up order created user_id=%d trade_no=%s amount=%d money=%.2f", id, referenceId, req.Amount, total.InexactFloat64()))
	c.JSON(http.StatusOK, gin.H{
		"message": "success",
		"data": gin.H{
			"pay_link": checkout.URL,
		},
	})
}

func RequestStripeAmount(c *gin.Context) {
	var req StripePayRequest
	err := c.ShouldBindJSON(&req)
	if err != nil {
		paymentError(c, common.NewMessage("Invalid parameters"))
		return
	}
	stripeAdaptor.RequestAmount(c, &req)
}

func RequestStripePay(c *gin.Context) {
	var req StripePayRequest
	err := c.ShouldBindJSON(&req)
	if err != nil {
		paymentError(c, common.NewMessage("Invalid parameters"))
		return
	}
	stripeAdaptor.RequestPay(c, &req)
}

func StripeWebhook(c *gin.Context) {
	ctx := c.Request.Context()
	if !isStripeWebhookEnabled() {
		logger.LogWarn(ctx, common.LogText("Stripe webhook rejected reason=webhook_disabled path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		c.AbortWithStatus(http.StatusForbidden)
		return
	}

	payload, err := io.ReadAll(c.Request.Body)
	if err != nil {
		logger.LogError(ctx, common.LogText("Stripe webhook failed to read request body path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}

	callerIp := c.ClientIP()
	if err := webhook.ValidatePayload(payload, c.GetHeader("Stripe-Signature"), setting.StripeWebhookSecret); err != nil {
		logger.LogWarn(ctx, common.LogText("Stripe webhook signature verification failed path=%q client_ip=%s error=%q", c.Request.RequestURI, callerIp, err.Error()))
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}

	// Snapshot and thin events use different types for created. The handler only needs the fields below.
	var notification struct {
		ID            string            `json:"id"`
		Object        string            `json:"object"`
		Type          stripe.EventType  `json:"type"`
		Livemode      bool              `json:"livemode"`
		Data          *stripe.EventData `json:"data"`
		RelatedObject struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"related_object"`
	}
	if err := common.Unmarshal(payload, &notification); err != nil {
		logger.LogWarn(ctx, common.LogText("Stripe webhook failed to parse event path=%q client_ip=%s error=%q", c.Request.RequestURI, callerIp, err.Error()))
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}

	thin := notification.Object == "v2.core.event"
	event := stripe.Event{ID: notification.ID, Type: notification.Type, Data: notification.Data}
	if thin {
		event.Type = stripe.EventType(strings.TrimPrefix(string(event.Type), "v1."))
	}
	switch event.Type {
	case stripe.EventTypeChargeRefunded:
		if thin && (notification.RelatedObject.Type != "charge" || !strings.HasPrefix(notification.RelatedObject.ID, "ch_")) {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		if err := applyStripeInvoiceRefund(ctx, event.Data, thin, notification.RelatedObject.ID, notification.Livemode); err != nil {
			logger.LogError(ctx, common.LogText("Stripe invoice refund processing failed event_id=%s", event.ID))
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		c.Status(http.StatusOK)
		return
	case stripe.EventTypeCheckoutSessionCompleted, stripe.EventTypeCheckoutSessionExpired,
		stripe.EventTypeCheckoutSessionAsyncPaymentSucceeded, stripe.EventTypeCheckoutSessionAsyncPaymentFailed:
	default:
		logger.LogInfo(ctx, common.LogText("Stripe webhook ignored event event_type=%s client_ip=%s", string(notification.Type), callerIp))
		c.Status(http.StatusOK)
		return
	}

	if thin {
		sessionID := notification.RelatedObject.ID
		if notification.RelatedObject.Type != "checkout.session" || !strings.HasPrefix(sessionID, "cs_") {
			logger.LogWarn(ctx, common.LogText("Stripe thin webhook missing related Checkout Session event_id=%s event_type=%s", event.ID, string(notification.Type)))
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		event.Data, err = fetchStripeCheckoutSessionData(ctx, sessionID, notification.Livemode)
		if err != nil {
			logger.LogError(ctx, common.LogText("Stripe webhook failed to retrieve Checkout Session event_id=%s session_id=%s error=%q", event.ID, sessionID, err.Error()))
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		paid := event.GetObjectValue("payment_status") == string(stripe.CheckoutSessionPaymentStatusPaid)
		if event.Type == stripe.EventTypeCheckoutSessionAsyncPaymentSucceeded && !paid {
			logger.LogWarn(ctx, common.LogText("Stripe Checkout Session is not yet paid event_id=%s session_id=%s", event.ID, sessionID))
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		if event.Type == stripe.EventTypeCheckoutSessionAsyncPaymentFailed && paid {
			logger.LogInfo(ctx, common.LogText("Stripe webhook ignored event event_type=%s client_ip=%s", string(notification.Type), callerIp))
			c.Status(http.StatusOK)
			return
		}
	} else if event.Data == nil || event.Data.Object == nil {
		logger.LogWarn(ctx, common.LogText("Stripe snapshot webhook missing Checkout Session event_id=%s event_type=%s", event.ID, string(event.Type)))
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}

	logger.LogInfo(ctx, common.LogText("Stripe webhook processing event event_id=%s event_type=%s client_ip=%s", event.ID, string(notification.Type), callerIp))
	sessionID, _ := event.Data.Object["id"].(string)
	if !strings.HasPrefix(sessionID, "cs_") {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	tradeNo := stripeTradeNo(sessionID)
	switch event.Type {
	case stripe.EventTypeCheckoutSessionCompleted:
		err = sessionCompleted(ctx, event, tradeNo, callerIp)
	case stripe.EventTypeCheckoutSessionExpired:
		sessionExpired(ctx, event, tradeNo)
	case stripe.EventTypeCheckoutSessionAsyncPaymentSucceeded:
		err = sessionAsyncPaymentSucceeded(ctx, event, tradeNo, callerIp)
	case stripe.EventTypeCheckoutSessionAsyncPaymentFailed:
		sessionAsyncPaymentFailed(ctx, tradeNo, callerIp)
	}
	// A paid event is only acknowledged after the transaction commits. Stripe
	// also sends events for unrelated orders when an account is shared.
	if err != nil && !errors.Is(err, model.ErrTopUpNotFound) &&
		!errors.Is(err, model.ErrPaymentMethodMismatch) && !errors.Is(err, model.ErrTopUpStatusInvalid) &&
		!errors.Is(err, model.ErrSubscriptionOrderStatusInvalid) {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	c.Status(http.StatusOK)
}

func fetchStripeCheckoutSessionData(ctx context.Context, sessionID string, liveMode bool) (*stripe.EventData, error) {
	client := session.Client{B: stripe.GetBackend(stripe.APIBackend), Key: setting.StripeApiSecret}
	params := &stripe.CheckoutSessionParams{}
	params.Context = ctx
	checkout, err := client.Get(sessionID, params)
	if err != nil {
		return nil, err
	}
	if checkout.ID != sessionID || checkout.Object != "checkout.session" || checkout.Livemode != liveMode || checkout.LastResponse == nil {
		return nil, errors.New("Stripe returned an unexpected Checkout Session")
	}

	// Keep the raw response so fulfillment can read fields such as presentment_details.
	data := &stripe.EventData{Raw: checkout.LastResponse.RawJSON}
	if err := common.Unmarshal(data.Raw, &data.Object); err != nil {
		return nil, err
	}
	return data, nil
}

func sessionCompleted(ctx context.Context, event stripe.Event, referenceId, callerIp string) error {
	customerId := event.GetObjectValue("customer")
	status := event.GetObjectValue("status")
	if "complete" != status {
		logger.LogWarn(ctx, common.LogText("Stripe checkout.completed has unexpected status, ignored trade_no=%s status=%s client_ip=%s", referenceId, status, callerIp))
		return nil
	}

	paymentStatus := event.GetObjectValue("payment_status")
	if paymentStatus != "paid" {
		logger.LogInfo(ctx, common.LogText("Stripe Checkout payment not completed, waiting for async result trade_no=%s payment_status=%s client_ip=%s", referenceId, paymentStatus, callerIp))
		return nil
	}

	return fulfillOrder(ctx, event, referenceId, customerId, callerIp)
}

// sessionAsyncPaymentSucceeded handles delayed payment methods (bank transfer, SEPA, etc.)
// that confirm payment after the checkout session completes.
func sessionAsyncPaymentSucceeded(ctx context.Context, event stripe.Event, referenceId, callerIp string) error {
	customerId := event.GetObjectValue("customer")
	logger.LogInfo(ctx, common.LogText("Stripe async payment succeeded trade_no=%s client_ip=%s", referenceId, callerIp))

	return fulfillOrder(ctx, event, referenceId, customerId, callerIp)
}

// sessionAsyncPaymentFailed marks orders as failed when delayed payment methods
// ultimately fail (e.g. bank transfer not received, SEPA rejected).
func sessionAsyncPaymentFailed(ctx context.Context, referenceId, callerIp string) {
	logger.LogWarn(ctx, common.LogText("Stripe async payment failed trade_no=%s client_ip=%s", referenceId, callerIp))

	if len(referenceId) == 0 {
		logger.LogWarn(ctx, common.LogText("Stripe async payment failed event missing order number client_ip=%s", callerIp))
		return
	}

	LockOrder(referenceId)
	defer UnlockOrder(referenceId)

	topUp := model.GetTopUpByTradeNo(referenceId)
	if topUp == nil {
		logger.LogWarn(ctx, common.LogText("Stripe async payment failed but local order not found trade_no=%s client_ip=%s", referenceId, callerIp))
		return
	}

	if topUp.PaymentProvider != model.PaymentProviderStripe {
		logger.LogWarn(ctx, common.LogText("Stripe async payment failed but order payment gateway mismatch trade_no=%s payment_provider=%s client_ip=%s", referenceId, topUp.PaymentProvider, callerIp))
		return
	}

	if topUp.Status != common.TopUpStatusPending {
		logger.LogInfo(ctx, common.LogText("Stripe async payment failed but order not pending, ignored trade_no=%s status=%s client_ip=%s", referenceId, topUp.Status, callerIp))
		return
	}

	topUp.Status = common.TopUpStatusFailed
	if err := topUp.Update(); err != nil {
		logger.LogError(ctx, common.LogText("Stripe failed to mark top-up order as failed trade_no=%s client_ip=%s error=%q", referenceId, callerIp, err.Error()))
		return
	}
	logger.LogInfo(ctx, common.LogText("Stripe top-up order marked as failed trade_no=%s client_ip=%s", referenceId, callerIp))
}

// fulfillOrder is the shared logic for crediting quota after payment is confirmed.
func fulfillOrder(ctx context.Context, event stripe.Event, referenceId string, customerId string, callerIp string) error {
	if len(referenceId) == 0 {
		logger.LogWarn(ctx, common.LogText("Stripe order completion missing order number client_ip=%s", callerIp))
		return nil
	}

	LockOrder(referenceId)
	defer UnlockOrder(referenceId)
	payload := map[string]any{
		"customer":     customerId,
		"amount_total": event.GetObjectValue("amount_total"),
		"currency":     strings.ToUpper(event.GetObjectValue("currency")),
		"event_type":   string(event.Type),
	}
	if err := model.CompleteSubscriptionOrder(referenceId, common.GetJsonString(payload), model.PaymentProviderStripe, ""); err == nil {
		logger.LogInfo(ctx, common.LogText("Stripe subscription order processed trade_no=%s event_type=%s client_ip=%s", referenceId, string(event.Type), callerIp))
		return nil
	} else if err != nil && !errors.Is(err, model.ErrSubscriptionOrderNotFound) {
		logger.LogError(ctx, common.LogText("Stripe subscription order processing failed trade_no=%s event_type=%s client_ip=%s error=%q", referenceId, string(event.Type), callerIp, err.Error()))
		return err
	}

	payment := stripeWalletPayment(event.Data.Raw)
	err := model.Recharge(referenceId, customerId, callerIp, payment)
	if err != nil {
		logger.LogError(ctx, common.LogText("Stripe top-up processing failed trade_no=%s event_type=%s client_ip=%s error=%q", referenceId, string(event.Type), callerIp, err.Error()))
		return err
	}

	logger.LogInfo(ctx, common.LogText("Stripe top-up succeeded trade_no=%s amount_total=%.2f currency=%s event_type=%s client_ip=%s", referenceId, payment.Amount.InexactFloat64(), payment.Currency, string(event.Type), callerIp))
	return nil
}

func stripeWalletPayment(data []byte) model.WalletTopUpPayment {
	var checkout struct {
		Amount        int64                 `json:"amount_total"`
		Currency      string                `json:"currency"`
		LiveMode      bool                  `json:"livemode"`
		PaymentStatus string                `json:"payment_status"`
		PaymentIntent *stripe.PaymentIntent `json:"payment_intent"`
		Presentment   *struct {
			Amount   int64  `json:"presentment_amount"`
			Currency string `json:"presentment_currency"`
		} `json:"presentment_details"`
	}
	if err := common.Unmarshal(data, &checkout); err != nil {
		return model.WalletTopUpPayment{}
	}
	amount, currency := checkout.Amount, strings.ToUpper(checkout.Currency)
	if checkout.Presentment != nil && checkout.Presentment.Currency != "" {
		amount, currency = checkout.Presentment.Amount, strings.ToUpper(checkout.Presentment.Currency)
	}
	payment := model.ParseWalletTopUpPayment(decimal.NewFromInt(amount).Shift(-stripeChargeScale(currency)).String(), currency)
	if checkout.LiveMode && checkout.PaymentStatus == "paid" && checkout.PaymentIntent != nil {
		payment.StripePaymentIntent = checkout.PaymentIntent.ID
	}
	return payment
}

func stripeChargeScale(currency string) int32 {
	// These currencies have zero-decimal Stripe charge amounts. ISK and
	// UGX still use two decimals for backward compatibility.
	switch strings.ToUpper(currency) {
	case "BIF", "CLP", "DJF", "GNF", "JPY", "KMF", "KRW", "MGA", "PYG", "RWF", "VND", "VUV", "XAF", "XOF", "XPF":
		return 0
	}
	return 2
}

func sessionExpired(ctx context.Context, event stripe.Event, referenceId string) {
	status := event.GetObjectValue("status")
	if "expired" != status {
		logger.LogWarn(ctx, common.LogText("Stripe checkout.expired has unexpected status, ignored trade_no=%s status=%s", referenceId, status))
		return
	}

	if len(referenceId) == 0 {
		logger.LogWarn(ctx, common.LogText("Stripe checkout.expired missing order number"))
		return
	}

	// Subscription order expiration
	LockOrder(referenceId)
	defer UnlockOrder(referenceId)
	if err := model.ExpireSubscriptionOrder(referenceId, model.PaymentProviderStripe); err == nil {
		logger.LogInfo(ctx, common.LogText("Stripe subscription order expired trade_no=%s", referenceId))
		return
	} else if err != nil && !errors.Is(err, model.ErrSubscriptionOrderNotFound) {
		logger.LogError(ctx, common.LogText("Stripe subscription order expiry processing failed trade_no=%s error=%q", referenceId, err.Error()))
		return
	}

	err := model.UpdatePendingTopUpStatus(referenceId, model.PaymentProviderStripe, common.TopUpStatusExpired)
	if errors.Is(err, model.ErrTopUpNotFound) {
		logger.LogWarn(ctx, common.LogText("Stripe top-up order not found, cannot mark as expired trade_no=%s", referenceId))
		return
	}
	if err != nil {
		logger.LogError(ctx, common.LogText("Stripe top-up order expiry processing failed trade_no=%s error=%q", referenceId, err.Error()))
		return
	}

	logger.LogInfo(ctx, common.LogText("Stripe top-up order expired trade_no=%s", referenceId))
}

// The order key binds one local order to one server-created Checkout Session
// without exposing the session ID in wallet history.
func stripeTradeNo(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	return fmt.Sprintf("stripe_%x", common.Sha256Raw([]byte(sessionID))[:16])
}

func createStripeTopUpSession(ctx context.Context, customerId, email string, quote stripeTopUpQuote, successURL, cancelURL string) (*stripe.CheckoutSession, error) {
	if !strings.HasPrefix(setting.StripeApiSecret, "sk_") && !strings.HasPrefix(setting.StripeApiSecret, "rk_") {
		return nil, errors.New("invalid Stripe API key")
	}

	// Use custom URLs if provided, otherwise use defaults
	if successURL == "" {
		successURL = paymentReturnPath("/usage-logs")
	}
	if cancelURL == "" {
		cancelURL = paymentReturnPath("/wallet")
	}

	params := &stripe.CheckoutSessionParams{
		SuccessURL:          stripe.String(successURL),
		CancelURL:           stripe.String(cancelURL),
		LineItems:           quote.items,
		Mode:                stripe.String(string(stripe.CheckoutSessionModePayment)),
		AllowPromotionCodes: stripe.Bool(setting.StripePromotionCodesEnabled),
	}
	params.Context = ctx

	checkout, err := createStripeCheckoutSession(params, customerId, email)
	if err != nil {
		return nil, err
	}
	subtotal := decimal.NewFromInt(checkout.AmountSubtotal).Shift(-stripeChargeScale(quote.Currency))
	if string(checkout.Currency) != quote.Currency || !subtotal.Equal(quote.Total) {
		return nil, errors.New("Stripe Checkout subtotal or currency differs from quote")
	}
	return checkout, nil
}

func createStripeCheckoutSession(params *stripe.CheckoutSessionParams, customerId, email string) (*stripe.CheckoutSession, error) {
	if customerId == "" {
		if email != "" {
			params.CustomerEmail = stripe.String(email)
		}
		params.CustomerCreation = stripe.String(string(stripe.CheckoutSessionCustomerCreationAlways))
	} else {
		params.Customer = stripe.String(customerId)
	}

	client := session.Client{B: stripe.GetBackend(stripe.APIBackend), Key: setting.StripeApiSecret}
	checkout, err := client.New(params)
	if err != nil {
		return nil, err
	}
	if checkout.ID == "" || checkout.URL == "" {
		return nil, errors.New("Stripe returned an incomplete Checkout Session")
	}
	return checkout, nil
}

// stripeSmallTopUpFeePolicy is the small top-up service fee in the Stripe charge
// currency and the smallest top-up quantity (the unit of StripePayRequest.Amount)
// for which the fee is waived.
type stripeSmallTopUpFeePolicy struct {
	Amount       decimal.Decimal
	WaiverAmount int64
}

func loadStripeSmallTopUpFeePolicy() (stripeSmallTopUpFeePolicy, error) {
	common.OptionMapRWMutex.RLock()
	raw := common.OptionMap[setting.StripeSmallTopUpFeeOption]
	exchangeRate := operation_setting.USDExchangeRate
	displayType := operation_setting.GetQuotaDisplayType()
	quotaPerUnit := common.QuotaPerUnit
	common.OptionMapRWMutex.RUnlock()
	if raw == "" {
		raw = setting.DefaultStripeSmallTopUpFeeOption
	}
	settings, err := setting.ParseStripeTopUpFeeSettings(raw)
	if err != nil || settings.Amount.IsZero() {
		return stripeSmallTopUpFeePolicy{}, err
	}
	if exchangeRate <= 0 || math.IsNaN(exchangeRate) || math.IsInf(exchangeRate, 0) {
		return stripeSmallTopUpFeePolicy{}, errors.New("invalid USD to CNY exchange rate")
	}
	// A quantity is worth quantity * exchangeRate CNY (divided by QuotaPerUnit in token display).
	threshold := settings.WaiverCNY
	if displayType == operation_setting.QuotaDisplayTypeTokens {
		if quotaPerUnit <= 0 || math.IsNaN(quotaPerUnit) || math.IsInf(quotaPerUnit, 0) {
			return stripeSmallTopUpFeePolicy{}, errors.New("invalid quota per unit")
		}
		threshold = threshold.Mul(decimal.NewFromFloat(quotaPerUnit))
	}
	// The waiver is inclusive: the smallest whole quantity whose CNY value reaches WaiverCNY.
	// The multiplication check keeps the ceiling exact when the division is rounded.
	rate := decimal.NewFromFloat(exchangeRate)
	waiver := threshold.Div(rate).Floor()
	if waiver.Mul(rate).LessThan(threshold) {
		waiver = waiver.Add(decimal.NewFromInt(1))
	}
	if waiver.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
		waiver = decimal.NewFromInt(math.MaxInt64)
	}
	return stripeSmallTopUpFeePolicy{Amount: settings.Amount, WaiverAmount: waiver.IntPart()}, nil
}

func stripeSmallTopUpFee(amount int64) (decimal.Decimal, error) {
	policy, err := loadStripeSmallTopUpFeePolicy()
	if err != nil || amount >= policy.WaiverAmount {
		return decimal.Zero, err
	}
	return policy.Amount, nil
}

// stripeServiceFeeInfo is the service fee hint returned by GET /api/user/topup/info.
// The quote endpoint stays authoritative for the amount actually charged.
func stripeServiceFeeInfo(ctx context.Context) gin.H {
	if !isStripeTopUpEnabled() {
		return nil
	}
	policy, err := loadStripeSmallTopUpFeePolicy()
	if err != nil {
		logger.LogError(ctx, common.LogText("Failed to load Stripe top-up service fee settings error=%q", err.Error()))
		return nil
	}
	base, err := getStripeTopUpPrice(ctx)
	if err != nil {
		return nil
	}
	currency := string(base.Currency)
	return gin.H{
		"enabled":          policy.Amount.IsPositive(),
		"amount":           policy.Amount.StringFixed(stripeChargeScale(currency)),
		"currency":         strings.ToUpper(currency),
		"waiver_amount":    policy.WaiverAmount,
		"waiver_inclusive": true,
	}
}

const (
	stripeTopUpPriceCacheTTL      = 10 * time.Minute
	stripeTopUpPriceErrorCacheTTL = 30 * time.Second
	stripeTopUpPriceFetchTimeout  = 5 * time.Second
)

// stripeTopUpPriceCache holds the configured top-up Price. Stripe Price amounts and
// currencies are immutable, and the entry is keyed by the API key and Price ID, so
// changing either setting takes effect on the next request.
var stripeTopUpPriceCache struct {
	sync.Mutex
	key     string
	price   *stripe.Price
	err     error
	expires time.Time
}

// getStripeTopUpPrice returns the configured top-up Price, which must be a fixed
// one-time per-unit price so quotes can reproduce the Checkout amount.
func getStripeTopUpPrice(ctx context.Context) (*stripe.Price, error) {
	priceID, apiKey := setting.StripePriceId, setting.StripeApiSecret
	key := apiKey + "\x00" + priceID
	cache := &stripeTopUpPriceCache
	cache.Lock()
	if cache.key == key && time.Now().Before(cache.expires) {
		base, err := cache.price, cache.err
		cache.Unlock()
		return base, err
	}
	cache.Unlock()

	fetchCtx, cancel := context.WithTimeout(ctx, stripeTopUpPriceFetchTimeout)
	defer cancel()
	client := price.Client{B: stripe.GetBackend(stripe.APIBackend), Key: apiKey}
	params := &stripe.PriceParams{}
	params.Context = fetchCtx
	base, err := client.Get(priceID, params)
	if err == nil && (base.Currency == "" || base.Recurring != nil || base.TransformQuantity != nil ||
		base.BillingScheme == stripe.PriceBillingSchemeTiered || !stripePriceUnitAmount(base).IsPositive()) {
		base, err = nil, errors.New("Stripe top-up requires a fixed one-time per-unit price")
	}
	if err != nil {
		logger.LogError(ctx, common.LogText("Stripe failed to load top-up price price_id=%s error=%q", priceID, err.Error()))
		if ctx.Err() != nil {
			// The caller went away; do not cache its cancellation for other requests.
			return nil, err
		}
	}
	ttl := stripeTopUpPriceCacheTTL
	if err != nil {
		ttl = stripeTopUpPriceErrorCacheTTL
	}
	cache.Lock()
	cache.key, cache.price, cache.err, cache.expires = key, base, err, time.Now().Add(ttl)
	cache.Unlock()
	return base, err
}

// stripeTopUpQuote is what Checkout charges for a top-up, in major units of Currency.
type stripeTopUpQuote struct {
	quantity     topUpQuantity
	walletAmount decimal.Decimal
	items        []*stripe.CheckoutSessionLineItemParams
	Subtotal     decimal.Decimal
	ServiceFee   decimal.Decimal
	Total        decimal.Decimal
	// Currency is the lowercase Stripe currency code of the configured Price.
	Currency string
}

// VIP discounts reduce the charge. Custom groups scale only the wallet
// credit. Preset discounts never change the credited quantity.
func checkedStripeQuote(c *gin.Context, id int, amount int64, group string, level *int) (stripeTopUpQuote, bool) {
	if !isStripeTopUpEnabled() {
		paymentError(c, common.NewMessage("Unsupported payment channel"))
		return stripeTopUpQuote{}, false
	}
	if minimum := minimumTopUp(setting.StripeMinTopUp); amount < minimum {
		paymentError(c, common.NewMessage("Top-up amount cannot be less than {{min}}", map[string]any{"min": minimum}))
		return stripeTopUpQuote{}, false
	}
	q, err := unroundedTopUpQuantity(amount)
	if err != nil {
		paymentError(c, err)
		return stripeTopUpQuote{}, false
	}
	maxAmount := decimal.NewFromInt(10000)
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		maxAmount = maxAmount.Mul(decimal.NewFromFloat(common.QuotaPerUnit)).Floor()
	}
	if decimal.NewFromInt(amount).GreaterThan(maxAmount) {
		paymentError(c, common.NewMessage("Top-up amount cannot exceed {{max}}", map[string]any{"max": maxAmount.IntPart()}))
		return stripeTopUpQuote{}, false
	}
	ratio := common.GetUserTopupGroupRatio(group, level)
	if !(ratio > 0) || math.IsInf(ratio, 0) {
		paymentError(c, common.NewMessage("Invalid top-up amount"))
		return stripeTopUpQuote{}, false
	}
	chargeRatio := decimal.NewFromInt(1)
	walletAmount := q.units
	if level == nil {
		walletAmount = walletAmount.Mul(decimal.NewFromFloat(ratio))
		q.unroundedQuota = q.unroundedQuota.Mul(decimal.NewFromFloat(ratio))
	} else {
		chargeRatio = decimal.NewFromFloat(ratio)
	}
	q.quota, err = validateCreditedQuota(q.unroundedQuota)
	if err == nil {
		err = model.ValidateTopUpQuotaCapacity(id, q.quota)
	}
	if err != nil {
		paymentError(c, err)
		return stripeTopUpQuote{}, false
	}
	if discount := operation_setting.GetPaymentSetting().AmountDiscount[int(amount)]; discount > 0 && !math.IsInf(discount, 0) {
		chargeRatio = chargeRatio.Mul(decimal.NewFromFloat(discount))
	}
	fee, err := stripeSmallTopUpFee(amount)
	var quote stripeTopUpQuote
	if err == nil {
		quote, err = stripeTopUpCheckoutItems(c.Request.Context(), q.units, chargeRatio, fee)
	}
	if err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Failed to calculate Stripe top-up quote user_id=%d error=%q", id, err.Error()))
		paymentError(c, common.NewMessage("Failed to calculate payment amount"))
		return stripeTopUpQuote{}, false
	}
	quote.quantity, quote.walletAmount = q, walletAmount
	return quote, true
}

func stripeTopUpCheckoutItems(ctx context.Context, quantity, ratio, fee decimal.Decimal) (stripeTopUpQuote, error) {
	base, err := getStripeTopUpPrice(ctx)
	if err != nil {
		return stripeTopUpQuote{}, err
	}
	currency := string(base.Currency)
	scale := stripeChargeScale(currency)
	subtotalMinor := stripePriceUnitAmount(base).Mul(quantity).Mul(ratio).Round(0)
	if !subtotalMinor.IsPositive() || subtotalMinor.GreaterThan(decimal.NewFromInt(math.MaxInt64)) ||
		((currency == "isk" || currency == "ugx") && !subtotalMinor.Shift(-scale).IsInteger()) {
		return stripeTopUpQuote{}, errors.New("invalid Stripe checkout amount")
	}
	var item *stripe.CheckoutSessionLineItemParams
	if ratio.Equal(decimal.NewFromInt(1)) && quantity.IsInteger() {
		item = &stripe.CheckoutSessionLineItemParams{Price: stripe.String(base.ID), Quantity: stripe.Int64(quantity.IntPart())}
	} else {
		item, err = stripeMembershipLineItem(base, subtotalMinor.IntPart())
		if err != nil {
			return stripeTopUpQuote{}, err
		}
	}
	items := []*stripe.CheckoutSessionLineItemParams{item}
	quote := stripeTopUpQuote{Subtotal: subtotalMinor.Shift(-scale), ServiceFee: decimal.Zero, Currency: currency}
	if fee.IsPositive() {
		feeMinor := fee.Shift(scale)
		if feeMinor.Add(subtotalMinor).GreaterThan(decimal.NewFromInt(math.MaxInt64)) || !feeMinor.IsInteger() || (currency == "isk" || currency == "ugx") && !fee.IsInteger() {
			return stripeTopUpQuote{}, errors.New("invalid Stripe top-up service fee precision for " + currency)
		}
		items = append(items, &stripe.CheckoutSessionLineItemParams{
			Quantity: stripe.Int64(1),
			PriceData: &stripe.CheckoutSessionLineItemPriceDataParams{
				Currency:   stripe.String(currency),
				UnitAmount: stripe.Int64(feeMinor.IntPart()),
				ProductData: &stripe.CheckoutSessionLineItemPriceDataProductDataParams{
					Name: stripe.String("Small top-up service fee"),
				},
			},
		})
		quote.ServiceFee = fee
	}
	quote.Total = quote.Subtotal.Add(quote.ServiceFee)
	quote.items = items
	return quote, nil
}

func stripePriceUnitAmount(base *stripe.Price) decimal.Decimal {
	if base.UnitAmountDecimal > 0 {
		return decimal.NewFromFloat(base.UnitAmountDecimal)
	}
	return decimal.NewFromInt(base.UnitAmount)
}

// Use the configured Stripe price's currency, product and tax behavior.
func stripeMembershipLineItem(base *stripe.Price, subtotalMinor int64) (*stripe.CheckoutSessionLineItemParams, error) {
	if base.Product == nil {
		return nil, errors.New("Stripe VIP pricing requires a price with a product")
	}
	data := &stripe.CheckoutSessionLineItemPriceDataParams{
		Currency:   stripe.String(string(base.Currency)),
		Product:    stripe.String(base.Product.ID),
		UnitAmount: stripe.Int64(subtotalMinor),
	}
	if base.TaxBehavior != "" {
		data.TaxBehavior = stripe.String(string(base.TaxBehavior))
	}
	return &stripe.CheckoutSessionLineItemParams{
		Quantity:  stripe.Int64(1),
		PriceData: data,
	}, nil
}
