package model

import (
	"math"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInvoiceMigrationAndReservations(t *testing.T) {
	for _, mode := range []string{"fresh", "upgrade"} {
		t.Run(mode, func(t *testing.T) {
			oldDB, oldLogDB, oldOptions := DB, LOG_DB, common.OptionMap
			t.Cleanup(func() { DB, LOG_DB, common.OptionMap = oldDB, oldLogDB, oldOptions })
			DB = openMigrationDatabase(t)
			LOG_DB = DB
			common.OptionMap = map[string]string{}
			if mode == "upgrade" {
				LOG_DB = openMigrationDatabase(t)
				// v0.5.4 top-ups have the price and wallet fields but no
				// receipt, payment intent or refund history.
				require.NoError(t, DB.AutoMigrate(&TopUp{}))
				for _, field := range []string{"StripePaymentIntent", "StripePaidCents", "StripeRefundedCents", "StripeRefundUnverified"} {
					require.NoError(t, DB.Migrator().DropColumn(&TopUp{}, field))
				}
				require.NoError(t, DB.Table("top_ups").Create(map[string]any{
					"user_id": 1, "trade_no": "old", "payment_method": PaymentMethodStripe, "payment_provider": PaymentProviderStripe,
					"status": common.TopUpStatusSuccess, "money": 2000, "checkout_money": 2000,
				}).Error)
			}
			for range 2 {
				require.NoError(t, migrateDB())
				require.NoError(t, migrateLOGDB())
			}
			if mode == "upgrade" {
				var old TopUp
				require.NoError(t, DB.Where("trade_no = ?", "old").Take(&old).Error)
				assert.Nil(t, old.StripePaidCents)
				require.NotNil(t, old.CheckoutMoney)
				assert.Equal(t, 2000.0, *old.CheckoutMoney)
				assert.False(t, LOG_DB.Migrator().HasTable(&Invoice{}))
			}
			require.True(t, DB.Migrator().HasIndex(&Invoice{}, "idx_invoice_number"))
			require.True(t, DB.Migrator().HasIndex(&Invoice{}, "idx_invoice_account_status"))
			require.Error(t, DB.Create(&Invoice{AmountCents: 0, Status: InvoicePending}).Error)
			require.Error(t, DB.Create(&Invoice{AmountCents: 10, Status: "unknown"}).Error)
			exerciseInvoiceReservations(t)
		})
	}
}

func exerciseInvoiceReservations(t *testing.T) {
	t.Helper()
	user := User{Username: "applicant", AffCode: "inv-owner", Quota: 9876}
	require.NoError(t, DB.Create(&user).Error)
	id := user.Id
	order := TopUp{UserId: id, TradeNo: "verified", Status: common.TopUpStatusSuccess,
		PaymentMethod: PaymentMethodStripe, PaymentProvider: PaymentProviderStripe,
		StripePaidCents: new(int64(200000)), StripeRefundedCents: 10000, StripePaymentIntent: new("pi_invoice")}
	require.NoError(t, DB.Create(&order).Error)
	balance := func() InvoiceBalance {
		t.Helper()
		b, err := GetInvoiceBalance(id)
		require.NoError(t, err)
		return b
	}
	latest := func() Invoice {
		t.Helper()
		var row Invoice
		require.NoError(t, DB.Where("user_id = ?", id).Last(&row).Error)
		return row
	}
	b := balance()
	assert.EqualValues(t, 50000, b.MinimumCents)
	assert.EqualValues(t, 190000, b.AvailableCents)
	a := InvoiceApplication{TitleType: "individual", Title: " 李明 ", Version: b.Version}
	for _, amount := range []int64{math.MinInt64, 0, 49999, 190001, math.MaxInt64} {
		a.AmountCents = amount
		assert.ErrorIs(t, ApplyInvoice(id, a), errInvoiceAmount)
	}
	a.AmountCents = 50000
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- ApplyInvoice(id, a) }()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, errInvoiceVersion)
	issued := latest()
	assert.Equal(t, "李明", issued.Title)
	require.Error(t, IssueInvoice(9, issued.ID, "not-a-number", nil))
	require.NoError(t, IssueInvoice(9, issued.ID, "00001234", nil))
	assert.Error(t, WithdrawInvoice(id, issued.ID))
	assert.Error(t, RejectInvoice(9, issued.ID, "too late"))
	assert.Error(t, IssueInvoice(9, issued.ID, "", nil))

	a.Version = balance().Version
	a.AmountCents = 60000
	require.NoError(t, ApplyInvoice(id, a))
	pending := latest()
	b = balance()
	assert.EqualValues(t, 80000, b.AvailableCents)
	assert.EqualValues(t, 50000, b.IssuedCents)
	assert.EqualValues(t, 60000, b.PendingCents)
	assert.ErrorIs(t, IssueInvoice(9, pending.ID, "00001234", []byte("attachment")), errInvoiceDuplicate)
	require.Equal(t, InvoicePending, latest().Status)
	assert.Error(t, WithdrawInvoice(id+1, pending.ID))
	require.NoError(t, WithdrawInvoice(id, pending.ID))
	assert.EqualValues(t, 140000, balance().AvailableCents)
	assert.ErrorIs(t, ApplyInvoice(id, a), errInvoiceVersion)
	a.Version = balance().Version
	require.NoError(t, ApplyInvoice(id, a))
	pending = latest()
	require.NoError(t, RecordStripeInvoiceRefund(t.Context(), "pi_invoice", "", StripeInvoiceRefund{Cents: 100000}))
	assert.Zero(t, balance().AvailableCents)
	assert.ErrorIs(t, IssueInvoice(9, pending.ID, "", nil), errInvoiceRefund)
	assert.Error(t, RejectInvoice(9, pending.ID, "  "))
	require.NoError(t, RejectInvoice(9, pending.ID, "  请核实抬头  "))
	assert.Equal(t, "请核实抬头", latest().Reason)
	assert.EqualValues(t, 50000, balance().AvailableCents)
	require.NoError(t, UpdateOption(invoiceMinimumOption, "350.25"))
	assert.EqualValues(t, 35025, balance().MinimumCents)
	for _, value := range []string{"0", "-1", "1e10", "1.0001", "NaN", "10000000000"} {
		assert.Error(t, UpdateOption(invoiceMinimumOption, value))
	}
	var saved User
	require.NoError(t, DB.First(&saved, id).Error)
	assert.Equal(t, user.Quota, saved.Quota)
}

func TestInvoiceTitleValidation(t *testing.T) {
	for _, bad := range []InvoiceApplication{
		{TitleType: "company", Title: "Company"},
		{TitleType: "individual", Title: "  "},
		{TitleType: "other", Title: "Name"},
		{TitleType: "individual", Title: "A\nB"},
		{TitleType: "organization", Title: strings.Repeat("中", 201)},
		{TitleType: "individual", Title: "A", Email: "A <a@example.com>"},
		{TitleType: "organization", Title: "A", TaxID: "bad"},
	} {
		assert.Error(t, bad.validate())
	}
	valid := InvoiceApplication{TitleType: "company", Title: "公司", TaxID: " 12345678901234567x ", Email: "a@example.org"}
	require.NoError(t, valid.validate())
	assert.Equal(t, "12345678901234567X", valid.TaxID)
}
