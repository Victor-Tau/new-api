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
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/webhook"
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
			name:        "token amount preserves fractional price units",
			displayType: operation_setting.QuotaDisplayTypeTokens,
			amount:      2_147_500_001,
			wantQuota:   2_147_500_001,
		},
		{
			name:        "token amount above legacy int32 range",
			displayType: operation_setting.QuotaDisplayTypeTokens,
			amount:      4_294_500_000,
			wantQuota:   4_294_500_000,
		},
		{name: "wallet limit in tokens", displayType: operation_setting.QuotaDisplayTypeTokens, amount: common.MaxWalletQuota, wantQuota: common.MaxWalletQuota},
		{name: "one token over the wallet limit", displayType: operation_setting.QuotaDisplayTypeTokens, amount: common.MaxWalletQuota + 1, wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			operation_setting.GetGeneralSetting().QuotaDisplayType = tc.displayType
			quantity, err := parseTopUpQuantity(tc.amount)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantQuota, quantity.quota)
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

	_, err := parseTopUpQuantity(maxAmount)
	require.NoError(t, err)
	_, err = parseTopUpQuantity(maxAmount + 1)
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

func TestStripeMinimumInTokenMode(t *testing.T) {
	confirmPaymentComplianceForTest(t)
	oldQuota, oldDisplay := common.QuotaPerUnit, operation_setting.GetGeneralSetting().QuotaDisplayType
	oldMethods, oldMin := operation_setting.PayMethods, setting.StripeMinTopUp
	oldKey, oldSecret, oldPrice := setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId
	t.Cleanup(func() {
		common.QuotaPerUnit, operation_setting.GetGeneralSetting().QuotaDisplayType = oldQuota, oldDisplay
		operation_setting.PayMethods, setting.StripeMinTopUp = oldMethods, oldMin
		setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId = oldKey, oldSecret, oldPrice
	})
	common.QuotaPerUnit, operation_setting.GetGeneralSetting().QuotaDisplayType = 500000, operation_setting.QuotaDisplayTypeTokens
	setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId = "sk_test_fixture", "whsec_fixture", "price_local"
	setting.StripeMinTopUp = 2
	backend := stripe.GetBackend(stripe.APIBackend)
	t.Cleanup(func() { stripe.SetBackend(stripe.APIBackend, backend) })
	stripe.SetBackend(stripe.APIBackend, stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{HTTPClient: &http.Client{Transport: stripeTopUpTestTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"id":"price_local","currency":"usd","unit_amount":100,"billing_scheme":"per_unit"}`))}, nil
	})}}))
	for _, tc := range []struct{ configured, want string }{
		{"", "1000000"}, {"1", "1000000"}, {"2000000", "2000000"},
	} {
		operation_setting.PayMethods = nil
		if tc.configured != "" {
			operation_setting.PayMethods = []map[string]string{{"type": "stripe", "min_topup": tc.configured}}
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/user/topup/info", nil)
		GetTopUpInfo(c)
		var response struct {
			Data struct {
				StripeMin int64               `json:"stripe_min_topup"`
				Methods   []map[string]string `json:"pay_methods"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
		assert.Equal(t, int64(1000000), response.Data.StripeMin)
		require.NotEmpty(t, response.Data.Methods)
		assert.Equal(t, tc.want, response.Data.Methods[0]["min_topup"])
		if tc.configured != "" {
			assert.Equal(t, tc.configured, operation_setting.PayMethods[0]["min_topup"])
		}
	}
}

func TestWaffoTopUpQuotes(t *testing.T) {
	oldDB, oldLog, oldRedis := model.DB, model.LOG_DB, common.RedisEnabled
	oldQuota, oldDisplay := common.QuotaPerUnit, operation_setting.GetGeneralSetting().QuotaDisplayType
	oldPancakePrice, oldPancakeMin := setting.WaffoPancakeUnitPrice, setting.WaffoPancakeMinTopUp
	oldUnit, oldMin, oldCurrency := setting.WaffoUnitPrice, setting.WaffoMinTopUp, setting.WaffoCurrency
	oldDiscounts, oldRatio := operation_setting.GetPaymentSetting().AmountDiscount, common.TopupGroupRatio2JSONString()
	t.Cleanup(func() {
		model.DB, model.LOG_DB, common.RedisEnabled = oldDB, oldLog, oldRedis
		common.QuotaPerUnit, operation_setting.GetGeneralSetting().QuotaDisplayType = oldQuota, oldDisplay
		setting.WaffoUnitPrice, setting.WaffoMinTopUp, setting.WaffoCurrency = oldUnit, oldMin, oldCurrency
		setting.WaffoPancakeUnitPrice, setting.WaffoPancakeMinTopUp = oldPancakePrice, oldPancakeMin
		operation_setting.GetPaymentSetting().AmountDiscount = oldDiscounts
		require.NoError(t, common.UpdateTopupGroupRatioByJSONString(oldRatio))
	})
	common.QuotaPerUnit, operation_setting.GetGeneralSetting().QuotaDisplayType = 500000, operation_setting.QuotaDisplayTypeTokens
	setting.WaffoUnitPrice, setting.WaffoMinTopUp = 1, 200000
	setting.WaffoPancakeUnitPrice, setting.WaffoPancakeMinTopUp = 1, 500000
	operation_setting.GetPaymentSetting().AmountDiscount = nil
	require.NoError(t, common.UpdateTopupGroupRatioByJSONString(`{"default":1}`))
	db := setupModelListControllerTestDB(t)
	user := model.User{Username: "waffo-currency", Group: "default"}
	require.NoError(t, db.Create(&user).Error)
	request := func(handler gin.HandlerFunc, amount int) string {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Set("id", user.Id)
		c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(fmt.Sprintf(`{"amount":%d}`, amount)))
		handler(c)
		return rec.Body.String()
	}
	info := request(GetTopUpInfo, 0)
	assert.Contains(t, info, `"waffo_min_topup":200000`)
	assert.Contains(t, info, `"waffo_pancake_min_topup":500000`)
	assert.Contains(t, request(RequestWaffoPancakeAmount, 499999), "cannot be less than 500000")
	assert.Contains(t, request(RequestWaffoPancakeAmount, 500000), `"data":"1.00"`)
	// 1.005 must use the same cent rounding as the checkout request.
	assert.Contains(t, request(RequestWaffoPancakeAmount, 502500), `"data":"1.01"`)
	// Stop before the SDK call and inspect the order retained for reconciliation.
	confirmPaymentComplianceForTest(t)
	merchant, key := setting.WaffoPancakeMerchantID, setting.WaffoPancakePrivateKey
	product, store := setting.WaffoPancakeProductID, setting.WaffoPancakeStoreID
	t.Cleanup(func() {
		setting.WaffoPancakeMerchantID, setting.WaffoPancakePrivateKey = merchant, key
		setting.WaffoPancakeProductID, setting.WaffoPancakeStoreID = product, store
	})
	setting.WaffoPancakeMerchantID, setting.WaffoPancakePrivateKey = "local", "unused"
	setting.WaffoPancakeProductID, setting.WaffoPancakeStoreID = "test", ""
	require.NoError(t, db.AutoMigrate(&model.TopUp{}))
	request(RequestWaffoPancakePay, 502500)
	var order model.TopUp
	require.NoError(t, db.Where("user_id = ?", user.Id).First(&order).Error)
	assert.Equal(t, 1.01, order.Money)
	require.NotNil(t, order.CreditQuota)
	assert.Equal(t, 502500, *order.CreditQuota)

	setting.WaffoCurrency = "USD"
	assert.Contains(t, request(RequestWaffoAmount, 199999), "cannot be less than 200000")
	assert.Contains(t, request(RequestWaffoAmount, 750000), `"data":"1.50"`)
	setting.WaffoCurrency = "JPY"
	assert.Contains(t, request(RequestWaffoAmount, 750000), `"data":"2"`)
	assert.Contains(t, request(RequestWaffoAmount, 200000), "Payment amount is too low")
}

func TestRequestAmountRejectsTopUpThatWouldOverflowWallet(t *testing.T) {
	oldQuotaPerUnit := common.QuotaPerUnit
	oldDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	oldDB := model.DB
	common.QuotaPerUnit = 500000
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD

	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	model.DB = db
	t.Cleanup(func() {
		common.QuotaPerUnit = oldQuotaPerUnit
		operation_setting.GetGeneralSetting().QuotaDisplayType = oldDisplayType
		model.DB = oldDB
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

func TestTokenTopUpSettlement(t *testing.T) {
	oldDB, oldLog, oldRedis := model.DB, model.LOG_DB, common.RedisEnabled
	oldQuota, oldDisplay := common.QuotaPerUnit, operation_setting.GetGeneralSetting().QuotaDisplayType
	oldPrice, oldMin := operation_setting.Price, operation_setting.MinTopUp
	oldDiscounts := operation_setting.GetPaymentSetting().AmountDiscount
	oldRatio := common.TopupGroupRatio2JSONString()
	t.Cleanup(func() {
		model.DB, model.LOG_DB, common.RedisEnabled = oldDB, oldLog, oldRedis
		common.QuotaPerUnit, operation_setting.GetGeneralSetting().QuotaDisplayType = oldQuota, oldDisplay
		operation_setting.Price, operation_setting.MinTopUp = oldPrice, oldMin
		operation_setting.GetPaymentSetting().AmountDiscount = oldDiscounts
		require.NoError(t, common.UpdateTopupGroupRatioByJSONString(oldRatio))
	})
	setupEpayCallbackTest(t)
	operation_setting.GetPaymentSetting().AmountDiscount = nil
	require.NoError(t, common.UpdateTopupGroupRatioByJSONString(`{"default":1}`))
	operation_setting.EpayKey = "test-key"
	operation_setting.GetPaymentSetting().EpaySignType = operation_setting.EpaySignTypeMD5
	operation_setting.Price, operation_setting.MinTopUp = 1, 1
	common.QuotaPerUnit = 500000
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeTokens
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.GrowthEvent{}, &model.UserGrowth{}, &model.TopUp{}, &model.Log{}))
	user := model.User{Username: "token-topup", Group: "default", Quota: 7}
	require.NoError(t, db.Create(&user).Error)
	submit := func(amount int64) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Set("id", user.Id)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/user/pay", strings.NewReader(fmt.Sprintf(`{"amount":%d,"payment_method":"alipay"}`, amount)))
		c.Request.Header.Set("Content-Type", "application/json")
		RequestEpay(c)
		return rec
	}
	for _, manual := range []bool{false, true} {
		before := user.Quota
		// The gateway charges 1.50 for 1.5018 units. Preserve the exact credit.
		rec := submit(750900)
		require.Contains(t, rec.Body.String(), `"money":"1.50"`)
		var order model.TopUp
		require.NoError(t, db.Last(&order).Error)
		assert.Equal(t, 1.5, order.Money)
		if manual {
			// The credit must not depend on a later change of the display type or rate.
			common.QuotaPerUnit = 1000000
			operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
			require.NoError(t, model.ManualCompleteTopUp(order.TradeNo, "127.0.0.1"))
		} else {
			done, err := model.RechargeEpay(order.TradeNo, "alipay", "127.0.0.1")
			require.NoError(t, err)
			assert.False(t, done)
		}
		done, err := model.RechargeEpay(order.TradeNo, "alipay", "127.0.0.1")
		require.NoError(t, err)
		assert.True(t, done)
		require.NoError(t, db.First(&user, user.Id).Error)
		assert.Equal(t, before+750900, user.Quota)
		require.NoError(t, db.First(&order, order.Id).Error)
		history, err := common.Marshal(topUpHistory([]*model.TopUp{&order}))
		require.NoError(t, err)
		var items []struct {
			Amount      float64 `json:"amount"`
			CreditQuota int     `json:"credit_quota"`
			TradeNo     string  `json:"trade_no"`
		}
		require.NoError(t, common.Unmarshal(history, &items))
		require.Len(t, items, 1)
		assert.Equal(t, 1.5018, items[0].Amount)
		assert.Equal(t, 750900, items[0].CreditQuota)
		assert.Equal(t, order.TradeNo, items[0].TradeNo)
	}
	common.QuotaPerUnit = 500000
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeTokens
	require.NoError(t, db.Model(&user).Update("quota", common.MaxWalletQuota-600000).Error)
	assert.Contains(t, submit(750000).Body.String(), "Top-up quota limit exceeded")
	var count int64
	require.NoError(t, db.Model(&model.TopUp{}).Count(&count).Error)
	assert.Equal(t, int64(2), count)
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
	oldQuota, oldDiscounts := common.QuotaPerUnit, operation_setting.GetPaymentSetting().AmountDiscount
	t.Cleanup(func() {
		common.QuotaPerUnit = oldQuota
		operation_setting.GetPaymentSetting().AmountDiscount = oldDiscounts
	})
	common.QuotaPerUnit = 500000
	operation_setting.GetPaymentSetting().AmountDiscount = map[int]float64{750000: 0.9}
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
			body = fmt.Sprintf(`{"id":"cs_test_fixture_%d","currency":"hkd","amount_subtotal":%d,"url":"https://checkout.stripe.com/test"}`, checkoutCount, checkoutMinor)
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
		tokens   bool
		stack    *bool
	}{
		{name: "existing installation does not charge a fee", user: vip, quantity: 10, subtotal: "11.45", fee: "0.00", total: "11.45", wallet: 10},
		{name: "below the default threshold is charged", user: vip, quantity: 9, settings: `{"amount":2.35,"waiver_cny":50}`, subtotal: "10.30", fee: "2.35", total: "12.65", wallet: 9},
		{name: "default threshold waives exactly fifty CNY", user: vip, quantity: 10, subtotal: "11.45", fee: "0.00", total: "11.45", wallet: 10},
		{name: "custom group pays the base price and is credited its ratio", user: partner, quantity: 20, subtotal: "23.60", fee: "0.00", total: "23.60", wallet: 30},
		{name: "custom group below the threshold is charged", user: partner, quantity: 3, subtotal: "3.54", fee: "2.35", total: "5.89", wallet: 4.5},
		{name: "custom threshold charges below the line", user: vip, quantity: 12, settings: `{"amount":2.35,"waiver_cny":60.50}`, subtotal: "13.74", fee: "2.35", total: "16.09", wallet: 12},
		{name: "custom threshold rounds up to a whole quantity", user: vip, quantity: 13, subtotal: "14.88", fee: "0.00", total: "14.88", wallet: 13},
		{name: "VIP and preset stack equally at quote and checkout", user: vip, quantity: 100, subtotal: "103.01", fee: "0.00", total: "103.01", wallet: 100, stack: new(true)},
		{name: "VIP and preset choose the cheaper checkout", user: vip, quantity: 100, subtotal: "106.20", fee: "0.00", total: "106.20", wallet: 100, stack: new(false)},
		{name: "fractional units with preset and custom wallet multiplier", user: partner, quantity: 750000, settings: `{"amount":0,"waiver_cny":50}`, subtotal: "1.59", fee: "0.00", total: "1.59", wallet: 2.25, tokens: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.stack != nil {
				payment := operation_setting.GetPaymentSetting()
				stack := payment.StackDiscounts
				payment.StackDiscounts = *tc.stack
				payment.AmountDiscount[100] = 0.9
				t.Cleanup(func() { delete(payment.AmountDiscount, 100); payment.StackDiscounts = stack })
			}
			if tc.tokens {
				operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeTokens
				t.Cleanup(func() { operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeCNY })
			}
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
			require.NotNil(t, stored.CreditQuota)
			assert.EqualValues(t, tc.wallet*common.QuotaPerUnit, *stored.CreditQuota)
			assert.Equal(t, tc.total, fmt.Sprintf("%.2f", stored.PaymentAmount()))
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

func useInvoiceStripeBackend(t *testing.T, transport stripeTopUpTestTransport) {
	t.Helper()
	confirmPaymentComplianceForTest(t)
	oldKey, oldSecret, oldPrice := setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId
	oldBackend := stripe.GetBackend(stripe.APIBackend)
	t.Cleanup(func() {
		setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId = oldKey, oldSecret, oldPrice
		stripe.SetBackend(stripe.APIBackend, oldBackend)
	})
	setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId = "sk_test_fixture", "whsec_fixture", "price_fixture"
	stripe.SetBackend(stripe.APIBackend, stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{
		HTTPClient: &http.Client{Transport: transport}, MaxNetworkRetries: stripe.Int64(0),
	}))
}

func TestInvoiceStripeReceiptOnSignedPayment(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TopUp{}, &model.SubscriptionOrder{}, &model.UserGrowth{}, &model.GrowthEvent{}))
	user := model.User{Username: "invoice-webhook", Quota: 7}
	require.NoError(t, db.Create(&user).Error)
	order := model.TopUp{
		UserId: user.Id, TradeNo: stripeTradeNo("cs_receipt"), CreditQuota: new(500), CheckoutMoney: new(1500.0),
		PaymentProvider: model.PaymentProviderStripe, PaymentMethod: model.PaymentMethodStripe, Status: common.TopUpStatusPending,
	}
	require.NoError(t, order.Insert())
	useInvoiceStripeBackend(t, func(req *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("unexpected payment request %s", req.URL.Path)
	})
	send := func(payload, secret string) int {
		t.Helper()
		signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: []byte(payload), Secret: secret})
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/api/stripe/webhook", strings.NewReader(payload))
		ctx.Request.Header.Set("Stripe-Signature", signed.Header)
		StripeWebhook(ctx)
		ctx.Writer.WriteHeaderNow()
		return recorder.Code
	}

	const paid = `{"type":"checkout.session.completed","livemode":true,"data":{"object":{"livemode":true,"id":"cs_receipt","customer":"cus_invoice","status":"complete","payment_status":"paid","payment_intent":"pi_receipt","currency":"cny","amount_total":120001}}}`
	require.Equal(t, http.StatusBadRequest, send(paid, "wrong-secret"))
	before := model.GetTopUpByTradeNo(order.TradeNo)
	require.NotNil(t, before)
	assert.Nil(t, before.StripePaidCents)
	assert.Equal(t, common.TopUpStatusPending, before.Status)
	for range 2 {
		require.Equal(t, http.StatusOK, send(paid, setting.StripeWebhookSecret))
	}
	stored := model.GetTopUpByTradeNo(order.TradeNo)
	require.NotNil(t, stored)
	require.NotNil(t, stored.StripePaidCents)
	assert.EqualValues(t, 120001, *stored.StripePaidCents)
	require.NotNil(t, stored.StripePaymentIntent)
	assert.Equal(t, "pi_receipt", *stored.StripePaymentIntent)
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, 507, user.Quota)
}

func TestLegacyStripeInvoiceCheckoutRequiresExactCreditLogAndPayment(t *testing.T) {
	t.Setenv("TEST_MANAGE_USER_SEPARATE_LOG_DB", "1")
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TopUp{}, &model.ReferralRebate{}))
	user := model.User{Username: "invoice-history", StripeCustomer: "cus_history"}
	require.NoError(t, db.Create(&user).Error)
	// Capture the actual serialized content_parts and admin_info written on
	// v0.5.4 and today, without depending on the time of a live payment.
	model.RecordTopupLog(user.Id, common.NewMessage("Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}",
		map[string]any{"quota": "5000", "amount": 999.0}), "", model.PaymentMethodStripe, model.PaymentProviderStripe)
	var original model.Log
	require.NoError(t, model.LOG_DB.Where("user_id = ? AND type = ?", user.Id, model.LogTypeTopup).First(&original).Error)
	log := original.Other
	for i, details := range []string{log, strings.Replace(log, `"amount":999`, `"amount":888`, 1), strings.Replace(log, "stripe", "admin", 2), log, log} {
		at := int64(1700000000 + i)
		order := model.TopUp{
			UserId: user.Id, TradeNo: stripeTradeNo(fmt.Sprintf("cs_%d", i)), CreateTime: at - 25, CompleteTime: at, CheckoutMoney: new(999.0),
			PaymentMethod: model.PaymentMethodStripe, PaymentProvider: model.PaymentProviderStripe, Status: common.TopUpStatusSuccess,
		}
		require.NoError(t, order.Insert())
		logUser := user.Id
		if i == 4 {
			logUser++
		}
		entry := model.Log{UserId: logUser, Type: model.LogTypeTopup, CreatedAt: at, Other: details}
		require.NoError(t, model.LOG_DB.Create(&entry).Error)
		if i == 3 {
			entry.Id = 0
			require.NoError(t, model.LOG_DB.Create(&entry).Error)
		}
	}

	candidates, err := model.LegacyStripeInvoiceOrders(t.Context(), user.Id)
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	require.Equal(t, stripeTradeNo("cs_0"), candidates[0].TradeNo)
	assert.Nil(t, candidates[0].StripePaidCents)
	lookups := 0
	useInvoiceStripeBackend(t, func(req *http.Request) (*http.Response, error) {
		lookups++
		assert.Equal(t, "/v1/checkout/sessions", req.URL.Path)
		assert.Equal(t, "cus_history", req.URL.Query().Get("customer"))
		assert.Empty(t, req.URL.Query().Get("expand[0]"))
		const checkout = `{"id":"cs_0","livemode":true,"customer":"cus_history","status":"complete","payment_status":"paid","amount_total":81230,"currency":"cny","payment_intent":"pi_history"}`
		body := `{"data":[` + strings.Replace(checkout, "cs_0", "cs_1", 1) + `,` + checkout + `]}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})
	for range 2 {
		require.NoError(t, reconcileStripeInvoicePayments(t.Context(), user.Id))
	}
	assert.Equal(t, 1, lookups)
	paid := model.GetTopUpByTradeNo(stripeTradeNo("cs_0"))
	require.NotNil(t, paid)
	require.NotNil(t, paid.StripePaidCents)
	assert.EqualValues(t, 81230, *paid.StripePaidCents)
	require.NotNil(t, paid.StripePaymentIntent)
	assert.Equal(t, "pi_history", *paid.StripePaymentIntent)
	unverified := model.GetTopUpByTradeNo(stripeTradeNo("cs_1"))
	require.NotNil(t, unverified)
	assert.Nil(t, unverified.StripePaidCents)
}

func TestInvoiceStripePresentmentRequiresPaidLiveCheckout(t *testing.T) {
	const checkout = `{"livemode":true,"payment_status":"paid","payment_intent":"pi_cny","currency":"usd","amount_total":10000,"presentment_details":{"presentment_currency":"cny","presentment_amount":72550}}`
	receipt := stripeWalletPayment([]byte(checkout))
	assert.Equal(t, "CNY", receipt.Currency)
	assert.Equal(t, "725.5", receipt.Amount.String())
	assert.Equal(t, "pi_cny", receipt.StripePaymentIntent)
	for _, ineligible := range []string{strings.Replace(checkout, "true", "false", 1), strings.Replace(checkout, "paid", "unpaid", 1)} {
		assert.Empty(t, stripeWalletPayment([]byte(ineligible)).StripePaymentIntent)
	}
}

func TestTopUpDiscountStacking(t *testing.T) {
	waffo, pancake := setting.WaffoUnitPrice, setting.WaffoPancakeUnitPrice
	setting.WaffoUnitPrice, setting.WaffoPancakeUnitPrice = 1, 1
	t.Cleanup(func() { setting.WaffoUnitPrice, setting.WaffoPancakeUnitPrice = waffo, pancake })
	payment := operation_setting.GetPaymentSetting()
	original := *payment
	t.Cleanup(func() { *payment = original })
	for _, tc := range []struct {
		name                string
		group, preset, want float64
		stack               bool
	}{
		{"stack", .99, .9, 89.10, true},
		{"best preset", .99, .9, 90, false},
		{"best group", .85, .9, 85, false},
		{"group only", .99, 0, 99, false},
		{"preset only", 1, .9, 90, false},
		{"none", 1, 0, 100, false},
		{"stack group only", .99, 0, 99, true},
		{"stack preset only", 1, .9, 90, true},
		{"stack none", 1, 0, 100, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payment.AmountDiscount = map[int]float64{100: tc.preset}
			payment.StackDiscounts = tc.stack
			q := topUpQuantity{requested: 100, units: decimal.NewFromInt(100), quota: 50000000}
			amount, checkout := q.gatewayAmount(1, tc.group, 2)
			assert.Equal(t, tc.want, checkout)
			assert.Equal(t, fmt.Sprintf("%.2f", tc.want), amount)
			assert.Equal(t, tc.want, q.payMoney(1, tc.group))
			waffoPrice, waffoMoney := q.waffoAmount(tc.group, "USD")
			assert.Equal(t, amount, waffoPrice)
			assert.Equal(t, tc.want, waffoMoney)
			assert.Equal(t, tc.want, q.payMoney(setting.WaffoPancakeUnitPrice, tc.group))
			order := q.pendingOrder(1, "discount", "provider", "gateway", checkout)
			payment.StackDiscounts = !tc.stack
			assert.Equal(t, tc.want, order.Money)
			require.NotNil(t, order.CreditQuota)
			assert.Equal(t, q.quota, *order.CreditQuota)
		})
	}
}

func TestCreemDiscountQuoteAndCheckout(t *testing.T) {
	confirmPaymentComplianceForTest(t)
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TopUp{}, &model.Option{}))
	user := model.User{Username: "creem-buyer", Group: "VIP1"}
	require.NoError(t, db.Create(&user).Error)
	oldPrice, oldProducts, oldKey := common.QuotaPerUnit, setting.CreemProducts, setting.CreemApiKey
	oldDisplay, oldClient, oldSetting := operation_setting.GetQuotaDisplayType(), creemHTTPClient, *operation_setting.GetPaymentSetting()
	oldOptions, oldRatios := common.OptionMap, common.TopupGroupRatio2JSONString()
	t.Cleanup(func() {
		common.QuotaPerUnit, setting.CreemProducts, setting.CreemApiKey = oldPrice, oldProducts, oldKey
		operation_setting.GetGeneralSetting().QuotaDisplayType, creemHTTPClient, *operation_setting.GetPaymentSetting() = oldDisplay, oldClient, oldSetting
		common.OptionMap = oldOptions
		require.NoError(t, common.UpdateTopupGroupRatioByJSONString(oldRatios))
	})
	common.OptionMap = map[string]string{}
	common.QuotaPerUnit = 500000
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	setting.CreemProducts = `[{"productId":"pack","name":"wallet","currency":"USD","price":100,"quota":50000000}]`
	setting.CreemApiKey = "test-only"
	attempts := 0
	discountMinor := int64(0)
	failDiscount := false
	creemHTTPClient = &http.Client{Transport: stripeTopUpTestTransport(func(req *http.Request) (*http.Response, error) {
		attempts++
		result := `{"code":"single-use"}`
		code := http.StatusOK
		switch req.URL.Path {
		case "/v1/discounts":
			var body struct {
				Amount   int64    `json:"amount"`
				Limit    int      `json:"max_redemptions"`
				Products []string `json:"applies_to_products"`
			}
			require.NoError(t, common.DecodeJson(req.Body, &body))
			assert.Equal(t, 1, body.Limit)
			assert.Equal(t, []string{"pack"}, body.Products)
			discountMinor = body.Amount
			if failDiscount {
				code = http.StatusBadRequest
			}
		case "/v1/checkouts":
			var body CreemCheckoutRequest
			require.NoError(t, common.DecodeJson(req.Body, &body))
			assert.Equal(t, "single-use", body.DiscountCode)
			result = `{"checkout_url":"https://example.org/checkout"}`
		default:
			t.Fatalf("unexpected Creem endpoint %s", req.URL.Path)
		}
		return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(result))}, nil
	})}
	checkout := func() string {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/user/creem/pay", nil)
		c.Set("id", user.Id)
		creemAdaptor.RequestPay(c, &CreemPayRequest{ProductId: "pack", PaymentMethod: model.PaymentMethodCreem})
		return recorder.Body.String()
	}
	for _, tc := range []struct {
		stack    bool
		amount   float64
		discount int64
	}{{true, 89.1, 1090}, {false, 90, 1000}} {
		request := fmt.Sprintf(`{"stack":%t,"ratios":{"VIP1":0.99},"discounts":{"100":0.9},"options":[100]}`, tc.stack)
		require.NoError(t, model.UpdateOption(model.TopUpDiscountOption, request))
		preview, err := quotedCreemProducts(user.Id)
		require.NoError(t, err)
		var items []CreemProduct
		require.NoError(t, common.UnmarshalJsonStr(preview, &items))
		require.Len(t, items, 1)
		assert.Equal(t, tc.amount, items[0].Price)
		assert.Contains(t, checkout(), "https://example.org/checkout")
		assert.Equal(t, tc.discount, discountMinor)
		var order model.TopUp
		require.NoError(t, db.Last(&order).Error)
		assert.Equal(t, tc.amount, order.PaymentAmount())
		require.NotNil(t, order.CreditQuota)
		assert.Equal(t, 50000000, *order.CreditQuota)
	}
	var first model.TopUp
	require.NoError(t, db.First(&first).Error)
	assert.Equal(t, 89.1, first.PaymentAmount())
	failDiscount = true
	assert.NotContains(t, checkout(), "https://example.org/checkout")
	assert.Equal(t, 5, attempts)
}
