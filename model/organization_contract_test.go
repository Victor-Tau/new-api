package model

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestContractFloatingAndLocked(t *testing.T) {
	db, actor := setupOrganizationProvisioning(t)
	// A local personal policy, even with the same model and numeric IDs,
	// cannot participate in contract estimates or settlements.
	previousRetail := retailPricing.Load()
	t.Cleanup(func() { retailPricing.Store(previousRetail) })
	retailPricing.Store(&RetailPricing{Prices: []RetailRate{{Name: "default", Global: 0.1}}, Discounts: []RetailRate{{Name: "VIP1", Global: 0.95}}})
	require.NoError(t, db.AutoMigrate(&Channel{}, &Option{}))
	ch := Channel{Models: "X,Y", Type: 1, Key: "never-snapshot-this", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&ch).Error)
	price := Option{Key: "ModelPrice", Value: `{"X":10,"Y":4}`}
	require.NoError(t, db.Create(&price).Error)
	require.NoError(t, db.Create(&Option{Key: "QuotaPerUnit", Value: "100"}).Error)
	group := func(code, model string) *ModelGroupSpec {
		g, err := SaveModelGroup(actor, ModelGroupSpec{ModelGroup: ModelGroup{Code: code, Name: code, Enabled: true, BaseRatio: 1.25}, Models: []string{model}, ChannelIDs: []int{ch.Id}})
		require.NoError(t, err)
		return g
	}
	x, y := group("codex", "X"), group("claude", "Y")
	create := func(name string) *ProvisionResult {
		o, err := ProvisionOrganization(actor, name, name, testAdmin(MemberInput{Username: name, LimitQuota: 5000}), nil)
		require.NoError(t, err)
		require.NoError(t, ActivateMember(&o.Site, testAdminToken(t, o), "long enough secret1!"))
		for _, g := range []int{x.ID, y.ID} {
			require.NoError(t, db.Create(&OrganizationMemberGroup{OrganizationID: o.Organization.ID, MemberID: o.Member.ID, ModelGroupID: g}).Error)
		}
		return o
	}
	a, b := create("alpha"), create("beta")
	now := time.Now().Unix()
	draft := ContractDraft{Mode: "floating", EffectiveAt: now - 60, ExpiresAt: now + 300, Groups: []ContractGroup{{ModelGroupID: x.ID, Enabled: true, Ratio: new(0.6)}, {ModelGroupID: y.ID, Enabled: true, Ratio: new(0.8), Position: 1}}}
	publish := func(id int, d ContractDraft) *ContractPreview {
		t.Helper()
		v, err := PreviewContract(actor, id, d)
		require.NoError(t, err)
		d.PreviewHash = v.PreviewHash
		saved, err := PublishContract(actor, id, d)
		require.NoError(t, err)
		assert.Equal(t, "published", saved.Contract.Status)
		_, err = PublishContract(actor, id, d)
		require.ErrorIs(t, err, ErrContractConflict)
		return saved
	}
	first := publish(a.Organization.ID, draft)
	require.Len(t, first.Prices, 2)
	assert.Equal(t, 0.8, first.Prices[1].Price.Ratio)
	require.NotNil(t, first.Prices[0].SampleQuota)
	assert.Equal(t, 600, *first.Prices[0].SampleQuota)
	unavailable := ContractPreview{Prices: []ContractQuote{{Price: ContractPrice{TaskUsageBilling: true}}, {Price: ContractPrice{}}}}
	unavailable.addSampleQuotas()
	assert.Nil(t, unavailable.Prices[0].SampleQuota)
	assert.Nil(t, unavailable.Prices[1].SampleQuota)
	locked := draft
	locked.Mode = "" // Omitted modes must not opt into future platform price changes.
	locked.Groups = []ContractGroup{{ModelGroupID: x.ID, Enabled: true, Ratio: new(0.75)}, {ModelGroupID: y.ID, Enabled: false}}
	locked.Overrides = []ContractModelOverride{{ModelGroupID: y.ID, Model: "Y", Enabled: true, Ratio: new(0.1)}}
	second := publish(b.Organization.ID, locked)
	require.Equal(t, "locked", second.Contract.Mode)
	require.Len(t, second.Prices, 1)
	var stored PriceRevision
	require.NoError(t, db.First(&stored).Error)
	assert.NotContains(t, stored.Content, ch.Key)
	check := func(p ContractPrice, cents int) {
		t.Helper()
		estimate, _, err := p.Estimate(30, billingexpr.RequestInput{})
		require.NoError(t, err)
		assert.Equal(t, cents, estimate.QuotaToPreConsume)
		assert.Nil(t, estimate.GroupRatioInfo.Retail)
		result, err := p.Settle(billingexpr.TokenParams{}, billingexpr.RequestInput{})
		require.NoError(t, err)
		assert.Equal(t, cents, result.ActualQuotaAfterGroup)
		assert.Equal(t, p.ModelPrice*p.QuotaPerUnit, result.ActualQuotaBeforeGroup)
	}
	quote := func(o *ProvisionResult) ContractPrice {
		t.Helper()
		candidates, err := OrganizationCandidates(db, &o.Site, o.Member.UserID, 0, "X", "auto")
		require.NoError(t, err)
		require.Len(t, candidates, 1)
		return candidates[0].Price
	}
	original := quote(a)
	check(original, 600)
	check(quote(b), 750)
	_, err := OrganizationCandidates(db, &b.Site, b.Member.UserID, 0, "Y", "auto")
	require.ErrorIs(t, err, ErrSiteMismatch)
	draft.ExpectedVersion = 1
	_, err = PreviewContract(actor, a.Organization.ID, draft)
	require.ErrorIs(t, err, ErrContractConflict)
	draft.EffectiveAt = draft.ExpiresAt
	draft.ExpiresAt += 300
	preview, err := PreviewContract(actor, a.Organization.ID, draft)
	require.NoError(t, err)
	draft.PreviewHash = preview.PreviewHash
	price.Value = `{"X":12,"Y":4}`
	require.NoError(t, db.Save(&price).Error)
	_, err = PublishContract(actor, a.Organization.ID, draft)
	require.ErrorIs(t, err, ErrContractConflict)
	check(quote(a), 720)
	check(original, 600)
	check(quote(b), 750)
	draft.Overrides = []ContractModelOverride{{ModelGroupID: x.ID, Model: "X", Enabled: true, Ratio: new(0.0)}, {ModelGroupID: y.ID, Model: "Y", Enabled: false}}
	next := publish(a.Organization.ID, draft)
	require.Len(t, next.Prices, 1)
	assert.Equal(t, "model", next.Prices[0].Price.RatioSource)
	check(next.Prices[0].Price, 0)
	require.NotNil(t, next.Prices[0].SampleQuota)
	assert.Zero(t, *next.Prices[0].SampleQuota)
	require.NotEmpty(t, next.PreviousPrices)
	require.NotNil(t, next.PreviousPrices[0].SampleQuota)
	current, err := CurrentContract(actor, a.Organization.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, current.Contract.Version)
	assert.EqualValues(t, 2, next.Contract.Version)
	check(quote(b), 750)

	// Use a per-session clock to check both ends of each published window.
	// Alpha renews at the very second Beta loses access.
	at := func(o *ProvisionResult, when int64, version int64) ContractPrice {
		t.Helper()
		clock := db.Session(&gorm.Session{NowFunc: func() time.Time { return time.Unix(when, 0) }})
		rows, err := OrganizationCandidates(clock, &o.Site, o.Member.UserID, 0, "X", "auto")
		if version == 0 {
			require.ErrorIs(t, err, ErrSiteMismatch)
			require.Empty(t, rows)
			return ContractPrice{}
		}
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, o.Organization.ID, rows[0].Contract.OrganizationID)
		assert.Equal(t, version, rows[0].Contract.Version)
		return rows[0].Price
	}
	transition := next.Contract.EffectiveAt
	require.Equal(t, first.Contract.ExpiresAt, transition)
	require.Equal(t, second.Contract.ExpiresAt, transition)
	inFlight := at(a, transition-1, 1)
	inFlightLocked := at(b, transition-1, 1)
	check(at(a, transition, 2), 0)
	at(b, transition, 0)
	check(at(a, next.Contract.ExpiresAt-1, 2), 0)
	at(a, next.Contract.ExpiresAt, 0)
	check(inFlight, 720)
	check(inFlightLocked, 750)
	check(original, 600)

	require.NoError(t, db.Model(&ch).Update("model_mapping", `{"X":"Y"}`).Error)
	_, err = OrganizationCandidates(db, &b.Site, b.Member.UserID, 0, "X", "")
	require.ErrorIs(t, err, ErrSiteMismatch)
	require.NoError(t, db.Model(&ch).Update("model_mapping", nil).Error)
	check(quote(b), 750)
	require.NoError(t, db.Model(&stored).Update("content", "{}").Error)
	_, err = OrganizationCandidates(db, &b.Site, b.Member.UserID, 0, "X", "")
	require.ErrorIs(t, err, ErrSiteMismatch)
	check(quote(a), 720)
}

func TestRetiredContractPricesAreAuditOnly(t *testing.T) {
	// The old unit is dollars per task. Reinterpreting this fixed expression
	// as an ordinary price would divide the historical charge by a million.
	const payload = `{"schema":1,"revision":"","model":"archived","billing_model":"archived","channel_id":2,"channel_type":60,"variant":"legacy","plugin_key":"retired-provider","task_usage_billing":true,"ratio":1,"ratio_source":"group","billing_mode":"tiered_expr","quota_per_unit":100,"pre_consume_multiplier":1,"expression":"2","expression_version":1,"usage_fields":[{"name":"duration","type":"number","unit":"second"}]}`
	hash := sha256.Sum256([]byte(payload))
	raw := strings.Replace(payload, `"revision":""`, `"revision":"`+hex.EncodeToString(hash[:])+`"`, 1)
	var price organizationReportPrice
	require.NoError(t, common.UnmarshalJsonStr(raw, &price))
	assert.True(t, price.validReportSnapshot(raw))
	assert.False(t, price.validReportSnapshot(strings.Replace(raw, `"expression":"2"`, `"expression":"1"`, 1)))
	assert.Equal(t, map[string]any{"duration": float64(2)}, price.historicalTaskFacts([]any{float64(2)}))
	assert.Nil(t, price.historicalTaskFacts([]any{"unexpected"}))
	assert.Nil(t, price.historicalTaskFacts([]any{float64(3601)}))
	// Even a newly computed digest cannot turn an old tariff into a route.
	price.Revision = price.digest()
	assert.ErrorIs(t, price.Validate(), ErrContractPrice)
	_, _, err := price.Estimate(0, billingexpr.RequestInput{})
	assert.ErrorIs(t, err, ErrContractPrice)
	_, err = price.Settle(billingexpr.TokenParams{}, billingexpr.RequestInput{})
	assert.ErrorIs(t, err, ErrContractPrice)
}

func TestOrdinaryReportWithHistoricalProvider(t *testing.T) {
	db := useModelDatabase(t, &OrganizationCharge{}, &OrganizationLedger{})
	scope := OrganizationReportScope{org: Organization{ID: 1}, manager: true}
	price := ContractPrice{Schema: 1, Model: "chat", BillingModel: "chat", ChannelID: 2,
		ChannelType: constant.ChannelTypeNewAPI, Variant: "original", Ratio: 0.75, RatioSource: "group",
		BillingMode: "per_call", ModelPrice: 2, QuotaPerUnit: 100, PreConsumeMultiplier: 1}
	data, err := common.Marshal(price)
	require.NoError(t, err)
	// The old provider ID followed variant in the canonical price.
	body := strings.Replace(string(data), `"task_usage_billing":`, `"plugin_key":"retired-provider","task_usage_billing":`, 1)
	sign := func(s string) string {
		hash := sha256.Sum256([]byte(s))
		return strings.Replace(s, `"revision":""`, `"revision":"`+hex.EncodeToString(hash[:])+`"`, 1)
	}
	raw := sign(body)
	require.NoError(t, common.UnmarshalJsonStr(raw, &price))
	require.ErrorIs(t, price.Validate(), ErrContractPrice)
	charge := OrganizationCharge{OrganizationID: 1, ChargeID: "ordinary", Model: price.Model,
		PriceSnapshot: raw, Charged: 150, Refunded: 25, Status: ChargeSettled}
	require.NoError(t, db.Create(&charge).Error)
	report := func() OrganizationReportItem {
		t.Helper()
		page, err := scope.Report(db, false, OrganizationReportFilter{}, 1, 10, 0, false)
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		row := page.Items[0]
		assert.EqualValues(t, 150, row.Charged)
		assert.EqualValues(t, 25, row.Refunded)
		assert.EqualValues(t, 125, row.Net)
		return row
	}
	row := report()
	require.NotNil(t, row.Ratio)
	assert.Equal(t, price.Ratio, *row.Ratio)
	assert.Equal(t, price.RatioSource, row.RatioSource)
	assert.Equal(t, price.BillingMode, row.BillingMode)
	assert.Equal(t, price.Revision, row.PriceRevision)
	encoded, err := common.Marshal(row)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "retired-provider")
	for _, invalid := range []string{
		strings.Replace(raw, "retired-provider", "different", 1),
		strings.Replace(raw, `"ratio":0.75`, `"ratio":1`, 1),
		sign(strings.Replace(body, `"ratio_source":"group"`, `"ratio_source":"invalid"`, 1)),
		sign(strings.Replace(body, `"channel_type":60`, `"channel_type":1`, 1)),
	} {
		require.NoError(t, db.Model(&charge).Update("price_snapshot", invalid).Error)
		row = report()
		assert.Nil(t, row.Ratio)
		assert.Empty(t, row.PriceRevision)
	}
}
