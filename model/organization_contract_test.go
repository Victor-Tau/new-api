package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContractFloatingAndLocked(t *testing.T) {
	db, actor := setupOrganizationProvisioning(t)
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
		o, err := ProvisionOrganization(actor, name, name, MemberInput{Username: name, LimitQuota: 5000}, nil)
		require.NoError(t, err)
		require.NoError(t, ActivateMember(&o.Site, o.ActivationToken, "long enough secret"))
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
	locked.Mode = "locked"
	locked.Groups = []ContractGroup{{ModelGroupID: x.ID, Enabled: true, Ratio: new(0.75)}, {ModelGroupID: y.ID, Enabled: false}}
	locked.Overrides = []ContractModelOverride{{ModelGroupID: y.ID, Model: "Y", Enabled: true, Ratio: new(0.1)}}
	second := publish(b.Organization.ID, locked)
	require.Len(t, second.Prices, 1)
	var stored PriceRevision
	require.NoError(t, db.First(&stored).Error)
	assert.NotContains(t, stored.Content, ch.Key)
	check := func(p ContractPrice, cents int) {
		t.Helper()
		estimate, _, err := p.Estimate(30, billingexpr.RequestInput{})
		require.NoError(t, err)
		assert.Equal(t, cents, estimate.QuotaToPreConsume)
		result, err := p.Settle(billingexpr.TokenParams{}, billingexpr.RequestInput{})
		require.NoError(t, err)
		assert.Equal(t, cents, result.ActualQuotaAfterGroup)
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
