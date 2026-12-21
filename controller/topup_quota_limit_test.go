package controller

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/webhook"
	"gorm.io/gorm"
)

func TestTopUpQuotaValidation(t *testing.T) {
	oldQuotaPerUnit := common.QuotaPerUnit
	oldDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	common.QuotaPerUnit = 500000
	t.Cleanup(func() {
		common.QuotaPerUnit = oldQuotaPerUnit
		operation_setting.GetGeneralSetting().QuotaDisplayType = oldDisplayType
	})

	testCases := []struct {
		name        string
		displayType string
		amount      int64
		wantQuota   int
		wantErr     bool
	}{
		{
			name:        "currency amount below limit",
			displayType: operation_setting.QuotaDisplayTypeUSD,
			amount:      4294,
			wantQuota:   2_147_000_000,
		},
		{
			name:        "currency amount above limit",
			displayType: operation_setting.QuotaDisplayTypeUSD,
			amount:      4295,
			wantQuota:   2_147_500_000,
		},
		{
			name:        "token amount preserves settlement truncation",
			displayType: operation_setting.QuotaDisplayTypeTokens,
			amount:      2_147_500_000,
			wantQuota:   2_147_500_000,
		},
		{
			name:        "token amount above legacy int32 range",
			displayType: operation_setting.QuotaDisplayTypeTokens,
			amount:      4_294_500_000,
			wantQuota:   4_294_500_000,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			operation_setting.GetGeneralSetting().QuotaDisplayType = tc.displayType
			quota, err := getTopUpQuota(tc.amount)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantQuota, quota)
		})
	}
}

func TestValidateTopUpQuotaReturnsMaximumAmount(t *testing.T) {
	oldQuotaPerUnit := common.QuotaPerUnit
	oldDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	common.QuotaPerUnit = 500000
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	t.Cleanup(func() {
		common.QuotaPerUnit = oldQuotaPerUnit
		operation_setting.GetGeneralSetting().QuotaDisplayType = oldDisplayType
	})

	maxAmount := decimal.NewFromInt(common.MaxWalletQuota).
		Div(decimal.NewFromFloat(common.QuotaPerUnit)).
		Floor().IntPart()

	_, err := validateTopUpQuota(maxAmount)
	require.NoError(t, err)
	_, err = validateTopUpQuota(maxAmount + 1)
	require.EqualError(t, err, fmt.Sprintf("Top-up amount cannot exceed %d", maxAmount))
}

func TestRequestAmountRejectsTopUpThatCannotBeSettled(t *testing.T) {
	oldQuotaPerUnit := common.QuotaPerUnit
	oldDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	common.QuotaPerUnit = 500000
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	t.Cleanup(func() {
		common.QuotaPerUnit = oldQuotaPerUnit
		operation_setting.GetGeneralSetting().QuotaDisplayType = oldDisplayType
	})

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	maxAmount := decimal.NewFromInt(common.MaxWalletQuota).
		Div(decimal.NewFromFloat(common.QuotaPerUnit)).
		Floor().IntPart()
	ctx.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/user/amount",
		strings.NewReader(fmt.Sprintf(`{"amount":%d}`, maxAmount+1)),
	)
	ctx.Request.Header.Set("Content-Type", "application/json")

	RequestAmount(ctx)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, fmt.Sprintf(`{"message":"error","data":"Top-up amount cannot exceed %d","message_key":"Top-up amount cannot exceed {{max}}","message_params":{"max":%d}}`, maxAmount, maxAmount), recorder.Body.String())
}

func TestRequestAmountRejectsTopUpThatWouldOverflowWallet(t *testing.T) {
	oldQuotaPerUnit := common.QuotaPerUnit
	oldDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	oldDB := model.DB
	common.QuotaPerUnit = 500000
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	model.DB = db
	t.Cleanup(func() {
		common.QuotaPerUnit = oldQuotaPerUnit
		operation_setting.GetGeneralSetting().QuotaDisplayType = oldDisplayType
		model.DB = oldDB
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			require.NoError(t, sqlDB.Close())
		}
	})

	require.NoError(t, model.DB.Create(&model.User{
		Id:       42,
		Username: "topup_capacity_user",
		Quota:    common.MaxWalletQuota - 100_000,
		Status:   common.UserStatusEnabled,
	}).Error)

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Set("id", 42)
	ctx.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/user/amount",
		strings.NewReader(`{"amount":1}`),
	)
	ctx.Request.Header.Set("Content-Type", "application/json")

	RequestAmount(ctx)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"message":"error","data":"Top-up quota limit exceeded","message_key":"Top-up quota limit exceeded"}`, recorder.Body.String())
}

func TestValidateCreditedQuotaRejectsOverflow(t *testing.T) {
	_, err := validateCreditedQuota(decimal.NewFromInt(int64(common.MaxWalletQuota / 2)))
	require.NoError(t, err)
	_, err = validateCreditedQuota(decimal.Zero)
	require.EqualError(t, err, "Top-up quota must be greater than 0")
	_, err = validateCreditedQuota(decimal.NewFromInt(common.MaxWalletQuota + 1))
	require.EqualError(
		t,
		err,
		"Top-up quota exceeds the range the system can represent",
	)
}

func TestStripeVIPDiscountChangesCheckoutPriceAndPreservesCredit(t *testing.T) {
	oldQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldQuotaPerUnit })

	base := &stripe.Price{Product: &stripe.Product{ID: "prod_wallet"}, Currency: "usd", UnitAmount: 500}
	item, err := stripeMembershipLineItem(base, 4, 0.97)
	require.NoError(t, err)
	assert.EqualValues(t, 1940, *item.PriceData.UnitAmount)
	assert.EqualValues(t, 1, *item.Quantity)
	assert.Equal(t, "prod_wallet", *item.PriceData.Product)
	level := 2
	assert.True(t, decimal.NewFromInt(2000000).Equal(getStripeCreditedQuota(stripeWalletAmount(4, 0.97, &level))))
	assert.True(t, decimal.NewFromInt(1940000).Equal(getStripeCreditedQuota(stripeWalletAmount(4, 0.97, nil))))

	_, err = validateCreditedQuota(getStripeCreditedQuota(decimal.NewFromInt(common.MaxWalletQuota)))
	require.Error(t, err)
}

type stripeTopUpTestTransport func(*http.Request) (*http.Response, error)

func (transport stripeTopUpTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestStripeSmallTopUpFeePreviewAndCheckout(t *testing.T) {
	confirmPaymentComplianceForTest(t)
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.TopUp{}))
	level := 2
	vip := model.User{Username: "stripe-topup", Group: "VIP2", VIPLevel: &level}
	require.NoError(t, db.Create(&vip).Error)
	partner := model.User{Username: "stripe-topup-partner", Group: "partner", AffCode: "stripe-partner"}
	require.NoError(t, db.Create(&partner).Error)
	previousOptions := common.OptionMap
	previousRate := operation_setting.USDExchangeRate
	previousDisplay := operation_setting.GetQuotaDisplayType()
	previousRatios := common.TopupGroupRatio2JSONString()
	previousPrice, previousKey, previousWebhook, previousUnitPrice := setting.StripePriceId, setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripeUnitPrice
	previousBackend := stripe.GetBackend(stripe.APIBackend)
	resetPriceCache := func() {
		stripeTopUpPriceCache.Lock()
		stripeTopUpPriceCache.key = ""
		stripeTopUpPriceCache.Unlock()
	}
	t.Cleanup(func() {
		common.OptionMap = previousOptions
		operation_setting.USDExchangeRate = previousRate
		operation_setting.GetGeneralSetting().QuotaDisplayType = previousDisplay
		require.NoError(t, common.UpdateTopupGroupRatioByJSONString(previousRatios))
		setting.StripePriceId, setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripeUnitPrice = previousPrice, previousKey, previousWebhook, previousUnitPrice
		stripe.SetBackend(stripe.APIBackend, previousBackend)
		resetPriceCache()
	})
	common.OptionMap = map[string]string{}
	operation_setting.USDExchangeRate = 5
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeCNY
	ratios, err := common.ParseTopupGroupRatios(previousRatios)
	require.NoError(t, err)
	ratios["partner"] = 1.5
	ratioJSON, err := common.Marshal(ratios)
	require.NoError(t, err)
	require.NoError(t, common.UpdateTopupGroupRatioByJSONString(string(ratioJSON)))
	// StripeUnitPrice is display-only; the Stripe Price (HK$1.18) decides the charge.
	setting.StripePriceId, setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripeUnitPrice = "price_test", "sk_test_fixture", "whsec_fixture", 1.19
	resetPriceCache()

	require.Error(t, model.UpdateOption(setting.StripeSmallTopUpFeeOption, `{"amount":-1,"waiver_cny":50}`))
	require.Error(t, model.UpdateOption(setting.StripeSmallTopUpFeeOption, `{"amount":1,"waiver_cny":50.001}`))

	var checkoutCount int
	var checkoutMinor int64
	transport := stripeTopUpTestTransport(func(req *http.Request) (*http.Response, error) {
		var body string
		switch req.URL.Path {
		case "/v1/prices/price_test":
			body = `{"id":"price_test","currency":"hkd","unit_amount":118,"billing_scheme":"per_unit","product":"prod_wallet"}`
		case "/v1/checkout/sessions":
			require.NoError(t, req.ParseForm())
			quantity, err := strconv.ParseInt(req.Form.Get("line_items[0][quantity]"), 10, 64)
			require.NoError(t, err)
			if req.Form.Get("line_items[0][price]") == "price_test" {
				checkoutMinor = 118 * quantity
			} else {
				checkoutMinor, err = strconv.ParseInt(req.Form.Get("line_items[0][price_data][unit_amount]"), 10, 64)
				require.NoError(t, err)
				checkoutMinor *= quantity
			}
			if fee := req.Form.Get("line_items[1][price_data][unit_amount]"); fee != "" {
				assert.Equal(t, "hkd", req.Form.Get("line_items[1][price_data][currency]"))
				assert.Equal(t, "Small top-up service fee", req.Form.Get("line_items[1][price_data][product_data][name]"))
				feeMinor, err := strconv.ParseInt(fee, 10, 64)
				require.NoError(t, err)
				checkoutMinor += feeMinor
			}
			checkoutCount++
			assert.Empty(t, req.Form.Get("client_reference_id"))
			body = fmt.Sprintf(`{"id":"cs_test_fixture_%d","currency":"hkd","url":"https://checkout.stripe.com/test"}`, checkoutCount)
		default:
			return nil, fmt.Errorf("unexpected Stripe request: %s", req.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})
	stripe.SetBackend(stripe.APIBackend, stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{
		HTTPClient:        &http.Client{Transport: transport},
		MaxNetworkRetries: stripe.Int64(0),
	}))

	// USDExchangeRate is 5, so a quantity of 10 is worth exactly 50 CNY.
	for _, tc := range []struct {
		name     string
		user     model.User
		quantity int
		settings string
		subtotal string
		fee      string
		total    string
		wallet   float64
	}{
		{name: "existing installation does not charge a fee", user: vip, quantity: 10, subtotal: "11.45", fee: "0.00", total: "11.45", wallet: 10},
		{name: "below the default threshold is charged", user: vip, quantity: 9, settings: `{"amount":2.35,"waiver_cny":50}`, subtotal: "10.30", fee: "2.35", total: "12.65", wallet: 9},
		{name: "default threshold waives exactly fifty CNY", user: vip, quantity: 10, subtotal: "11.45", fee: "0.00", total: "11.45", wallet: 10},
		{name: "custom group pays the base price and is credited its ratio", user: partner, quantity: 20, subtotal: "23.60", fee: "0.00", total: "23.60", wallet: 30},
		{name: "custom group below the threshold is charged", user: partner, quantity: 3, subtotal: "3.54", fee: "2.35", total: "5.89", wallet: 4.5},
		{name: "custom threshold charges below the line", user: vip, quantity: 12, settings: `{"amount":2.35,"waiver_cny":60.50}`, subtotal: "13.74", fee: "2.35", total: "16.09", wallet: 12},
		{name: "custom threshold rounds up to a whole quantity", user: vip, quantity: 13, subtotal: "14.88", fee: "0.00", total: "14.88", wallet: 13},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.settings != "" {
				require.NoError(t, model.UpdateOption(setting.StripeSmallTopUpFeeOption, tc.settings))
				var option model.Option
				require.NoError(t, db.First(&option, &model.Option{Key: setting.StripeSmallTopUpFeeOption}).Error)
				assert.Equal(t, tc.settings, option.Value)
			}
			body := fmt.Sprintf(`{"amount":%d,"payment_method":"stripe"}`, tc.quantity)
			preview := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(preview)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/stripe/amount", strings.NewReader(body))
			ctx.Set("id", tc.user.Id)
			RequestStripeAmount(ctx)
			var quote struct {
				Message    string
				Data       string
				Subtotal   string
				ServiceFee string `json:"service_fee"`
				Currency   string
			}
			require.NoError(t, common.Unmarshal(preview.Body.Bytes(), &quote), preview.Body.String())
			assert.Equal(t, "success", quote.Message)
			assert.Equal(t, tc.total, quote.Data)
			assert.Equal(t, tc.subtotal, quote.Subtotal)
			assert.Equal(t, tc.fee, quote.ServiceFee)
			assert.Equal(t, "HKD", quote.Currency)

			checkoutMinor = 0
			start := httptest.NewRecorder()
			ctx, _ = gin.CreateTestContext(start)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/stripe/pay", strings.NewReader(body))
			ctx.Set("id", tc.user.Id)
			RequestStripePay(ctx)
			require.Contains(t, start.Body.String(), "https://checkout.stripe.com/test")
			assert.Equal(t, quote.Data, decimal.NewFromInt(checkoutMinor).Shift(-2).StringFixed(2), "quote must equal the Checkout charge")
			var stored model.TopUp
			require.NoError(t, db.Last(&stored).Error)
			assert.Equal(t, tc.wallet, stored.Money)
			assert.Equal(t, common.TopUpStatusPending, stored.Status)
		})
	}

	for _, tc := range []struct {
		settings string
		want     string
	}{
		{settings: `{"amount":2.35,"waiver_cny":50}`, want: `{"amount":"2.35","currency":"HKD","enabled":true,"waiver_amount":10,"waiver_inclusive":true}`},
		{settings: `{"amount":0,"waiver_cny":50}`, want: `{"amount":"0.00","currency":"HKD","enabled":false,"waiver_amount":0,"waiver_inclusive":true}`},
	} {
		require.NoError(t, model.UpdateOption(setting.StripeSmallTopUpFeeOption, tc.settings))
		info := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(info)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/user/topup/info", nil)
		GetTopUpInfo(ctx)
		var response struct {
			Data struct {
				StripeServiceFee json.RawMessage `json:"stripe_service_fee"`
			}
		}
		require.NoError(t, common.Unmarshal(info.Body.Bytes(), &response), info.Body.String())
		assert.JSONEq(t, tc.want, string(response.Data.StripeServiceFee))
	}

	status := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(status)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)
	GetStatus(ctx)
	var statusResponse struct {
		Data struct {
			StripeUnitPrice float64 `json:"stripe_unit_price"`
			StripeCurrency  string  `json:"stripe_currency"`
		}
	}
	require.NoError(t, common.Unmarshal(status.Body.Bytes(), &statusResponse), status.Body.String())
	assert.Equal(t, 1.18, statusResponse.Data.StripeUnitPrice)
	assert.Equal(t, "HKD", statusResponse.Data.StripeCurrency)
}

func TestStripeWebhookCheckoutEvents(t *testing.T) {
	confirmPaymentComplianceForTest(t)
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TopUp{}, &model.SubscriptionOrder{}, &model.GrowthEvent{}, &model.UserGrowth{}))
	previousKey, previousSecret, previousPrice := setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId
	previousBackend := stripe.GetBackend(stripe.APIBackend)
	previousQuotaPerUnit := common.QuotaPerUnit
	t.Cleanup(func() {
		setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId = previousKey, previousSecret, previousPrice
		stripe.SetBackend(stripe.APIBackend, previousBackend)
		common.QuotaPerUnit = previousQuotaPerUnit
	})
	setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId = "sk_test_fixture", "whsec_fixture", "price_fixture"
	common.QuotaPerUnit = 500000

	for i, tc := range []struct {
		name, eventType, sessionStatus, paymentStatus string
		stripeError, snapshot, wrongSecret, stale     bool
		deliveries, wantLookups, wantHTTP             int
		wantOrderStatus                               string
	}{
		{name: "paid thin event and duplicate", eventType: "checkout.session.completed", sessionStatus: "complete", paymentStatus: "paid", deliveries: 2, wantLookups: 2, wantHTTP: 200, wantOrderStatus: common.TopUpStatusSuccess},
		{name: "paid snapshot event", eventType: "checkout.session.completed", sessionStatus: "complete", paymentStatus: "paid", snapshot: true, deliveries: 1, wantHTTP: 200, wantOrderStatus: common.TopUpStatusSuccess},
		{name: "unpaid checkout waits for async payment", eventType: "checkout.session.completed", sessionStatus: "complete", paymentStatus: "unpaid", deliveries: 1, wantLookups: 1, wantHTTP: 200, wantOrderStatus: common.TopUpStatusPending},
		{name: "async payment succeeds", eventType: "checkout.session.async_payment_succeeded", sessionStatus: "complete", paymentStatus: "paid", deliveries: 1, wantLookups: 1, wantHTTP: 200, wantOrderStatus: common.TopUpStatusSuccess},
		{name: "async payment fails", eventType: "checkout.session.async_payment_failed", sessionStatus: "complete", paymentStatus: "unpaid", deliveries: 1, wantLookups: 1, wantHTTP: 200, wantOrderStatus: common.TopUpStatusFailed},
		{name: "async failure arrives after payment", eventType: "checkout.session.async_payment_failed", sessionStatus: "complete", paymentStatus: "paid", deliveries: 1, wantLookups: 1, wantHTTP: 200, wantOrderStatus: common.TopUpStatusPending},
		{name: "checkout expires", eventType: "checkout.session.expired", sessionStatus: "expired", paymentStatus: "unpaid", deliveries: 1, wantLookups: 1, wantHTTP: 200, wantOrderStatus: common.TopUpStatusExpired},
		{name: "invalid signature", eventType: "checkout.session.completed", wrongSecret: true, deliveries: 1, wantHTTP: 400, wantOrderStatus: common.TopUpStatusPending},
		{name: "stale signature", eventType: "checkout.session.completed", stale: true, deliveries: 1, wantHTTP: 400, wantOrderStatus: common.TopUpStatusPending},
		{name: "Stripe lookup fails", eventType: "checkout.session.completed", stripeError: true, deliveries: 1, wantLookups: 1, wantHTTP: 503, wantOrderStatus: common.TopUpStatusPending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const initialQuota = 42
			user := model.User{Username: fmt.Sprintf("stripe-webhook-%d", i), AffCode: fmt.Sprintf("wh%04d", i), Quota: initialQuota}
			require.NoError(t, db.Create(&user).Error)
			sessionID := fmt.Sprintf("cs_test_fixture_%d", i)
			order := model.TopUp{
				UserId: user.Id, TradeNo: stripeTradeNo(sessionID), Amount: 10, Money: 10,
				PaymentMethod: model.PaymentMethodStripe, PaymentProvider: model.PaymentProviderStripe, Status: common.TopUpStatusPending,
			}
			require.NoError(t, order.Insert())

			checkout := fmt.Sprintf(`{"id":%q,"object":"checkout.session","client_reference_id":%q,"customer":"cus_fixture","status":%q,"payment_status":%q,"amount_total":1345,"currency":"hkd"}`,
				sessionID, "unrelated_reference", tc.sessionStatus, tc.paymentStatus)
			payload := fmt.Sprintf(`{"id":"evt_fixture","object":"v2.core.event","type":"v1.%s","created":"2026-11-27T02:12:49.662Z","livemode":false,"related_object":{"id":%q,"type":"checkout.session","url":"/v1/checkout/sessions/%s"}}`,
				tc.eventType, sessionID, sessionID)
			if tc.snapshot {
				payload = fmt.Sprintf(`{"id":"evt_fixture","object":"event","type":%q,"created":1795745569,"livemode":false,"data":{"object":%s}}`, tc.eventType, checkout)
			}

			lookups := 0
			transport := stripeTopUpTestTransport(func(req *http.Request) (*http.Response, error) {
				lookups++
				assert.Equal(t, http.MethodGet, req.Method)
				assert.Equal(t, "/v1/checkout/sessions/"+sessionID, req.URL.Path)
				if tc.stripeError {
					return nil, fmt.Errorf("Stripe is temporarily unavailable")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(checkout)), Header: http.Header{}}, nil
			})
			stripe.SetBackend(stripe.APIBackend, stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{
				HTTPClient: &http.Client{Transport: transport}, MaxNetworkRetries: stripe.Int64(0),
			}))
			secret, timestamp := setting.StripeWebhookSecret, time.Now()
			if tc.wrongSecret {
				secret = "whsec_other"
			}
			if tc.stale {
				timestamp = timestamp.Add(-2 * webhook.DefaultTolerance)
			}
			signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: []byte(payload), Secret: secret, Timestamp: timestamp})
			for range tc.deliveries {
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodPost, "/api/stripe/webhook", strings.NewReader(payload))
				ctx.Request.Header.Set("Stripe-Signature", signed.Header)
				StripeWebhook(ctx)
				require.Equal(t, tc.wantHTTP, recorder.Code)
			}
			assert.Equal(t, tc.wantLookups, lookups)

			storedOrder := model.GetTopUpByTradeNo(order.TradeNo)
			require.NotNil(t, storedOrder)
			assert.Equal(t, tc.wantOrderStatus, storedOrder.Status)
			storedUser, err := model.GetUserById(user.Id, false)
			require.NoError(t, err)
			wantQuota := initialQuota
			if tc.wantOrderStatus == common.TopUpStatusSuccess {
				wantQuota += 5_000_000
				assert.Equal(t, "cus_fixture", storedUser.StripeCustomer)
			}
			assert.Equal(t, wantQuota, storedUser.Quota)
		})
	}
}

func TestStripeReferralRebateUsesCapturedPayment(t *testing.T) {
	_, _, invitee := setupAdminUserTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TopUp{}, &model.SubscriptionOrder{}, &model.ReferralRebate{}, &model.GrowthEvent{}, &model.UserGrowth{}))
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
	compliance := operation_setting.GetPaymentSetting()
	original := *compliance
	compliance.ComplianceConfirmed = true
	compliance.ComplianceTermsVersion = operation_setting.CurrentComplianceTermsVersion
	t.Cleanup(func() { *compliance = original })

	rate := 2500
	inviter := model.User{
		Username: "stripe-referrer", AffCode: "stripe-aff", ReferralRebateEnabled: true,
		ReferralRebateRate: &rate,
	}
	require.NoError(t, model.DB.Create(&inviter).Error)
	require.NoError(t, model.DB.Model(invitee).UpdateColumn("inviter_id", inviter.Id).Error)
	order := model.TopUp{
		UserId: invitee.Id, TradeNo: "stripe-referral-checkout", Amount: 10, Money: 10,
		PaymentProvider: model.PaymentProviderStripe, Status: common.TopUpStatusPending,
	}
	require.NoError(t, order.Insert())

	// Credit 10 wallet units for the order, but the customer paid only $4.
	var data stripe.EventData
	require.NoError(t, common.Unmarshal([]byte(`{"object":{"amount_total":400,"currency":"usd"}}`), &data))
	event := stripe.Event{Type: stripe.EventTypeCheckoutSessionCompleted, Data: &data}
	fulfillOrder(t.Context(), event, order.TradeNo, "", "")
	fulfillOrder(t.Context(), event, order.TradeNo, "", "")
	stored, err := model.GetUserById(inviter.Id, false)
	require.NoError(t, err)
	assert.Equal(t, common.QuotaFromFloat(common.QuotaPerUnit), stored.Quota)

	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/log/self?p=1&type=1", nil)
	c.Set("id", inviter.Id)
	c.Set("role", common.RoleCommonUser)
	GetUserLogs(c)
	require.Equal(t, http.StatusOK, response.Code)
	assert.Contains(t, response.Body.String(), "Referral rebate / Invited user managed-user")
	assert.Contains(t, response.Body.String(), `"type":1`)
}
