package model

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type chargeFixture struct {
	db              *gorm.DB
	platform, admin Actor
	site            Site
	org             int
	groups          []int
}

func setupChargeFixture(t *testing.T, balance int64) *chargeFixture {
	t.Helper()
	db, actor := setupOrganizationProvisioning(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &Option{}, &OrganizationCharge{}, &OrganizationLedger{}, &MemberUsagePeriod{}))
	tenant, err := ProvisionOrganization(actor, "Acme", "acme", testAdmin(MemberInput{Username: "acmeadmin"}), nil)
	require.NoError(t, err)
	require.NoError(t, ActivateMember(&tenant.Site, testAdminToken(t, tenant), "valid passphrase1!"))
	f := &chargeFixture{db: db, platform: actor, site: tenant.Site, org: tenant.Organization.ID,
		admin: Actor{UserID: tenant.Member.UserID, SiteID: tenant.Site.ID, Reason: "assign", RequestID: "member"}}
	channel := Channel{Models: "X", Type: 1, Key: "never-copy-the-channel-key", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, db.Create(&Option{Key: "ModelRatio", Value: `{"X":1}`}).Error)
	draft := ContractDraft{Mode: "floating", EffectiveAt: 1, ExpiresAt: time.Now().AddDate(5, 0, 0).Unix()}
	for i, code := range []string{"standard", "premium"} {
		group, err := SaveModelGroup(actor, ModelGroupSpec{
			ModelGroup: ModelGroup{Code: code, Name: code, Enabled: true, BaseRatio: float64(i + 1)},
			Models:     []string{"X"}, ChannelIDs: []int{channel.Id},
		})
		require.NoError(t, err)
		f.groups = append(f.groups, group.ID)
		draft.Groups = append(draft.Groups, ContractGroup{ModelGroupID: group.ID, Enabled: true, Position: i})
	}
	preview, err := PreviewContract(actor, f.org, draft)
	require.NoError(t, err)
	draft.PreviewHash = preview.PreviewHash
	_, err = PublishContract(actor, f.org, draft)
	require.NoError(t, err)
	if balance > 0 {
		applyCharge(t, f.credit("opening", balance))
	}
	return f
}

func (f *chargeFixture) employee(t *testing.T, name, kind string, limit int64, keyLimit int) Token {
	t.Helper()
	activation, err := ManageMembers(f.admin, &f.site, "create_member", 0, MemberChange{
		MemberInput: MemberInput{Username: name, LimitType: kind, LimitQuota: limit}, GroupIDs: &f.groups,
	})
	require.NoError(t, err)
	require.NoError(t, ActivateMember(&f.site, activation, "valid passphrase1!"))
	var user User
	require.NoError(t, f.db.Where("username = ?", name).Take(&user).Error)
	binding, err := ResolveSiteUser(f.db, &f.site, user.Id)
	require.NoError(t, err)
	key := Token{SiteID: f.site.ID, OrganizationID: f.org, MemberID: binding.MemberID, UserId: user.Id,
		Key: "test-employee-key-" + name, Status: common.TokenStatusEnabled, ExpiredTime: -1,
		Group: "auto", CrossGroupRetry: true, UnlimitedQuota: keyLimit < 0, RemainQuota: max(keyLimit, 0)}
	require.NoError(t, ValidateOrganizationKey(f.db, &f.site, user.Id, &key))
	require.NoError(t, f.db.Create(&key).Error)
	return key
}

func (f *chargeFixture) attempt(t *testing.T, key Token, id string, group int) *OrganizationCharge {
	t.Helper()
	list, err := OrganizationCandidates(f.db, &f.site, key.UserId, key.Id, "X", "")
	require.NoError(t, err)
	require.Len(t, list, 2)
	c := list[group]
	require.Equal(t, f.groups[group], c.Group.ID)
	return &OrganizationCharge{
		OrganizationID: f.org, SiteID: f.site.ID, MemberID: key.MemberID, UserID: key.UserId, TokenID: key.Id,
		ModelGroupID: c.Group.ID, ContractID: c.Contract.ID, ContractVersion: c.Contract.Version,
		ChannelID: c.Route.ChannelID, Model: c.Route.Model, ChargeID: id, Price: c.Price,
	}
}

func (f *chargeFixture) reserve(t *testing.T, key Token, id string, amount int64) OrganizationOperation {
	t.Helper()
	return OrganizationOperation{OrganizationID: f.org, OperationID: "reserve-" + id, Kind: OrgReserve,
		ChargeID: id, Amount: amount, Attempt: f.attempt(t, key, id, 0)}
}

func (f *chargeFixture) credit(id string, amount int64) OrganizationOperation {
	return OrganizationOperation{OrganizationID: f.org, OperationID: id, Kind: OrgCredit, Amount: amount, Actor: f.platform}
}

func chargeStep(first OrganizationOperation, kind string, amount int64) OrganizationOperation {
	return OrganizationOperation{OrganizationID: first.OrganizationID, ChargeID: first.ChargeID,
		Kind: kind, OperationID: kind + "-" + first.ChargeID, Amount: amount}
}

func applyCharge(t *testing.T, op OrganizationOperation) *OrganizationLedger {
	t.Helper()
	receipt, err := ApplyOrganizationOperation(op)
	require.NoError(t, err)
	require.NotNil(t, receipt)
	require.Positive(t, receipt.ID)
	assert.Equal(t, op.OperationID, receipt.OperationID)
	return receipt
}

func rejectCharge(t *testing.T, op OrganizationOperation) {
	t.Helper()
	_, err := ApplyOrganizationOperation(op)
	require.Error(t, err)
}

func (f *chargeFixture) wallet(t *testing.T, balance, reserved int64) {
	t.Helper()
	var wallet OrganizationWallet
	require.NoError(t, f.db.First(&wallet, f.org).Error)
	assert.Equal(t, balance, wallet.Balance)
	assert.Equal(t, reserved, wallet.Reserved)
	var entries []OrganizationLedger
	require.NoError(t, f.db.Where("organization_id = ?", f.org).Order("id").Find(&entries).Error)
	var posted, pending int64
	for _, row := range entries {
		posted += row.BalanceDelta
		pending += row.ReservedDelta
		assert.Equal(t, posted, row.Balance, row.OperationID)
		assert.Equal(t, pending, row.Reserved, row.OperationID)
	}
	assert.Equal(t, balance, posted)
	assert.Equal(t, reserved, pending)
}

func (f *chargeFixture) employeeTotals(t *testing.T, initial Token, used, reserved int64) {
	t.Helper()
	var key Token
	require.NoError(t, f.db.First(&key, initial.Id).Error)
	assert.EqualValues(t, used, key.UsedQuota)
	assert.EqualValues(t, reserved, key.ReservedQuota)
	if initial.UnlimitedQuota {
		assert.Equal(t, initial.RemainQuota, key.RemainQuota)
	} else {
		assert.EqualValues(t, int64(initial.RemainQuota)-used, key.RemainQuota)
	}
	var periods []MemberUsagePeriod
	require.NoError(t, f.db.Where("organization_id = ? AND member_id = ?", f.org, key.MemberID).Find(&periods).Error)
	var posted, pending int64
	for _, p := range periods {
		posted += p.Used
		pending += p.Reserved
	}
	assert.Equal(t, used, posted)
	assert.Equal(t, reserved, pending)
	var personal User
	require.NoError(t, f.db.First(&personal, key.UserId).Error)
	assert.Zero(t, personal.Quota)
	assert.Zero(t, personal.UsedQuota)
}

func (f *chargeFixture) charge(t *testing.T, op OrganizationOperation, status string) OrganizationCharge {
	t.Helper()
	var c OrganizationCharge
	require.NoError(t, f.db.Where("organization_id = ? AND charge_id = ?", f.org, op.ChargeID).Take(&c).Error)
	assert.Equal(t, status, c.Status)
	assert.NotContains(t, c.PriceSnapshot, "never-copy-the-channel-key")
	assert.NotContains(t, c.CandidatesSnapshot, "test-employee-key-")
	return c
}

func TestOrganizationChargeCompetingReservations(t *testing.T) {
	f := setupChargeFixture(t, 10)
	first := f.employee(t, "alice", "monthly", 20, 20)
	second := f.employee(t, "bob", "monthly", 20, 20)
	ops := []OrganizationOperation{f.reserve(t, first, "alice", 8), f.reserve(t, second, "bob", 8)}
	type outcome struct {
		index int
		err   error
	}
	start := make(chan struct{})
	ready := make(chan struct{}, 2)
	results := make(chan outcome, 2)
	for i, op := range ops {
		go func() {
			ready <- struct{}{}
			<-start
			_, err := ApplyOrganizationOperation(op)
			results <- outcome{i, err}
		}()
	}
	<-ready
	<-ready
	close(start)
	a, b := <-results, <-results
	if a.err != nil {
		a, b = b, a
	}
	require.NoError(t, a.err)
	require.ErrorIs(t, b.err, ErrOrganizationFunds)
	f.wallet(t, 10, 8)
	keys := []Token{first, second}
	f.employeeTotals(t, keys[a.index], 0, 8)
	f.employeeTotals(t, keys[b.index], 0, 0)
	var count int64
	require.NoError(t, f.db.Model(&OrganizationCharge{}).Where("organization_id = ?", f.org).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	applyCharge(t, chargeStep(ops[a.index], OrgRelease, 0))
	applyCharge(t, ops[b.index])
	applyCharge(t, chargeStep(ops[b.index], OrgSettle, 8))
	f.wallet(t, 2, 0)
	f.employeeTotals(t, keys[a.index], 0, 0)
	f.employeeTotals(t, keys[b.index], 8, 0)
}

func TestOrganizationChargeStreamOverrun(t *testing.T) {
	f := setupChargeFixture(t, 115)
	key := f.employee(t, "alice", "monthly", 20, -1)
	first := f.reserve(t, key, "first", 15)
	applyCharge(t, first)
	applyCharge(t, chargeStep(first, OrgSettle, 15))
	f.wallet(t, 100, 0)
	stream := f.reserve(t, key, "stream", 4)
	applyCharge(t, stream)
	f.wallet(t, 100, 4)
	f.employeeTotals(t, key, 15, 4)
	rejectCharge(t, f.reserve(t, key, "blocked", 2))
	settle := chargeStep(stream, OrgSettle, 7)
	receipt := applyCharge(t, settle)
	assert.Equal(t, receipt.ID, applyCharge(t, settle).ID)
	assert.EqualValues(t, 7, f.charge(t, stream, ChargeSettled).Charged)
	f.wallet(t, 93, 0)
	f.employeeTotals(t, key, 22, 0)
	rejectCharge(t, f.reserve(t, key, "over", 1))
	other := f.employee(t, "bob", "unlimited", 0, 10)
	allowed := f.reserve(t, other, "allowed", 1)
	applyCharge(t, allowed)
	applyCharge(t, chargeStep(allowed, OrgRelease, 0))
	_, err := ManageMembers(f.admin, &f.site, "update_member", key.MemberID, MemberChange{Limit: new(int64(25))})
	require.NoError(t, err)
	f.wallet(t, 93, 0)
	applyCharge(t, f.reserve(t, key, "raised", 3))
	f.wallet(t, 93, 3)
}

func TestOrganizationChargeRetryAndSegments(t *testing.T) {
	f := setupChargeFixture(t, 100)
	key := f.employee(t, "alice", "cumulative", 20, 10)
	first := f.reserve(t, key, "realtime", 4)
	premium := f.attempt(t, key, first.ChargeID, 1)
	receipt := applyCharge(t, first)
	assert.Equal(t, receipt.ID, applyCharge(t, first).ID)
	duplicate := first
	duplicate.OperationID = "another-reservation"
	rejectCharge(t, duplicate)
	assert.Equal(t, "cumulative", receipt.Period)
	conflict := first
	conflict.Amount = 5
	rejectCharge(t, conflict)

	// A retry keeps the prices frozen at admission, even on the other group.
	require.NoError(t, f.db.Model(&Option{}).Where(commonKeyCol+" = ?", "ModelRatio").Update("value", `{"X":3}`).Error)
	retry := chargeStep(first, OrgIncrease, 8)
	retry.Attempt = f.attempt(t, key, first.ChargeID, 1)
	rejectCharge(t, retry)
	retry.Attempt = premium
	increased := applyCharge(t, retry)
	assert.EqualValues(t, 4, increased.ReservedDelta)
	assert.Equal(t, increased.ID, applyCharge(t, retry).ID)
	premiumCharge := f.charge(t, first, ChargeReserved)
	assert.Equal(t, f.groups[1], premiumCharge.ModelGroupID)
	var activePrice ContractPrice
	require.NoError(t, common.UnmarshalJsonStr(premiumCharge.PriceSnapshot, &activePrice))
	require.NoError(t, activePrice.Validate())
	assert.Equal(t, 2.0, activePrice.Ratio)
	assert.Equal(t, 1.0, activePrice.ModelRatio)
	cheaper := chargeStep(first, OrgIncrease, 4)
	cheaper.OperationID = "cheaper"
	cheaper.Attempt = first.Attempt
	assert.Zero(t, applyCharge(t, cheaper).ReservedDelta)
	tooMuch := retry
	tooMuch.OperationID = "key-limit"
	tooMuch.Amount = 11
	rejectCharge(t, tooMuch)
	rejectCharge(t, f.reserve(t, key, "key-too-small", 3))
	_, err := ManageMembers(f.admin, &f.site, "update_member", key.MemberID, MemberChange{GroupIDs: &[]int{f.groups[0]}})
	require.NoError(t, err)
	retry.OperationID = "revoked"
	rejectCharge(t, retry)
	assert.Equal(t, f.groups[0], f.charge(t, first, ChargeReserved).ModelGroupID)
	f.wallet(t, 100, 8)
	f.employeeTotals(t, key, 0, 8)

	event := chargeStep(first, OrgSegment, 3)
	one := applyCharge(t, event)
	assert.Equal(t, one.ID, applyCharge(t, event).ID)
	event.Amount = 2
	rejectCharge(t, event)
	event.OperationID = "event-two"
	applyCharge(t, event)
	f.wallet(t, 95, 3)
	f.employeeTotals(t, key, 5, 3)
	rejectCharge(t, chargeStep(first, OrgRelease, 0))
	rejectCharge(t, chargeStep(first, OrgSettle, 4))
	final := chargeStep(first, OrgSettle, 7)
	last := applyCharge(t, final)
	assert.EqualValues(t, -2, last.BalanceDelta)
	assert.EqualValues(t, -3, last.ReservedDelta)
	assert.Equal(t, one.ID, applyCharge(t, OrganizationOperation{OrganizationID: f.org, Kind: OrgSegment,
		OperationID: one.OperationID, ChargeID: first.ChargeID, Amount: 3}).ID)
	assert.EqualValues(t, 7, f.charge(t, first, ChargeSettled).Charged)
	rejectCharge(t, chargeStep(first, OrgRelease, 0))
	final.OperationID = "second-final"
	rejectCharge(t, final)
	f.wallet(t, 93, 0)
	f.employeeTotals(t, key, 7, 0)
}

func TestOrganizationChargeReviewZeroAndRelease(t *testing.T) {
	f := setupChargeFixture(t, 10)
	key := f.employee(t, "alice", "unlimited", 0, 20)
	reserve := f.reserve(t, key, "delayed", 6)
	applyCharge(t, reserve)
	f.charge(t, reserve, ChargeReserved)
	review := chargeStep(reserve, OrgReview, 0)
	receipt := applyCharge(t, review)
	assert.Equal(t, receipt.ID, applyCharge(t, review).ID)
	f.charge(t, reserve, ChargeReview)
	f.wallet(t, 10, 6)
	f.employeeTotals(t, key, 0, 6)
	rejectCharge(t, f.reserve(t, key, "blocked", 5))
	zero := chargeStep(reserve, OrgSettle, 0)
	applyCharge(t, zero)
	closed := f.charge(t, reserve, ChargeSettled)
	assert.Zero(t, closed.Charged)
	assert.Zero(t, closed.Reserved)
	rejectCharge(t, chargeStep(reserve, OrgRelease, 0))
	f.wallet(t, 10, 0)
	f.employeeTotals(t, key, 0, 0)

	cancel := f.reserve(t, key, "cancel", 10)
	applyCharge(t, cancel)
	applyCharge(t, chargeStep(cancel, OrgReview, 0))
	release := chargeStep(cancel, OrgRelease, 0)
	released := applyCharge(t, release)
	assert.Equal(t, released.ID, applyCharge(t, release).ID)
	assert.Zero(t, f.charge(t, cancel, ChargeReleased).Reserved)
	rejectCharge(t, chargeStep(cancel, OrgSettle, 1))
	f.wallet(t, 10, 0)
	f.employeeTotals(t, key, 0, 0)
}

func TestOrganizationChargeOriginalBillingPeriod(t *testing.T) {
	f := setupChargeFixture(t, 100)
	key := f.employee(t, "alice", "monthly", 10, 100)
	asserted := func(op OrganizationOperation, now time.Time) *OrganizationLedger {
		t.Helper()
		r, err := applyOrganizationOperationAt(op, now)
		require.NoError(t, err)
		require.NotNil(t, r)
		return r
	}
	// Both instants fall on January 31 in UTC. Shanghai has crossed into February.
	before := time.Date(2026, time.January, 31, 15, 59, 59, 0, time.UTC)
	after := before.Add(2 * time.Second)
	old := f.reserve(t, key, "january", 10)
	oldPrice := old.Attempt.Price.Revision
	assert.Equal(t, "2026-01", asserted(old, before).Period)
	feb := f.reserve(t, key, "february", 10)
	assert.Equal(t, "2026-02", asserted(feb, after).Period)
	asserted(chargeStep(feb, OrgSettle, 4), after)
	f.wallet(t, 96, 10)

	// A changed floating price and a disabled member must stop new attempts.
	// They cannot change the payer, period or price of work already admitted.
	require.NoError(t, f.db.Model(&Option{}).Where(commonKeyCol+" = ?", "ModelRatio").Update("value", `{"X":8}`).Error)
	_, err := ManageMembers(f.admin, &f.site, "disable_member", key.MemberID, MemberChange{})
	require.NoError(t, err)
	retry := chargeStep(old, OrgIncrease, 11)
	retry.Attempt = old.Attempt
	rejectCharge(t, retry)
	settle := chargeStep(old, OrgSettle, 9)
	settle.Usage = `{"prompt_tokens":9}`
	receipt := asserted(settle, after)
	assert.Equal(t, receipt.ID, asserted(settle, after.Add(time.Hour)).ID)
	assert.Equal(t, "2026-01", receipt.Period)
	assert.Equal(t, after.Unix(), receipt.CreatedAt)
	c := f.charge(t, old, ChargeSettled)
	assert.Equal(t, "2026-01", c.Period)
	assert.Equal(t, key.MemberID, c.MemberID)
	assert.Equal(t, key.Id, c.TokenID)
	assert.Equal(t, settle.Usage, c.Usage)
	var saved ContractPrice
	require.NoError(t, common.UnmarshalJsonStr(c.PriceSnapshot, &saved))
	require.NoError(t, saved.Validate())
	assert.Equal(t, oldPrice, saved.Revision)
	f.wallet(t, 87, 0)
	f.employeeTotals(t, key, 13, 0)

	refund := chargeStep(old, OrgRefund, 5)
	refund.Actor = f.platform
	refund.Reference = settle.OperationID
	r := asserted(refund, after)
	assert.Equal(t, "2026-01", r.Period)
	assert.Equal(t, r.ID, asserted(refund, after).ID)
	refund.Amount = 4
	rejectCharge(t, refund)
	refund.OperationID = "refund-final"
	refund.Reference = "missing"
	rejectCharge(t, refund)
	refund.Reference = settle.OperationID
	refund.Amount = 5
	rejectCharge(t, refund)
	var periods []MemberUsagePeriod
	require.NoError(t, f.db.Where("organization_id = ? AND member_id = ?", f.org, key.MemberID).Order("period").Find(&periods).Error)
	require.Len(t, periods, 2)
	assert.Equal(t, "2026-01", periods[0].Period)
	assert.EqualValues(t, 4, periods[0].Used)
	assert.Equal(t, "2026-02", periods[1].Period)
	assert.EqualValues(t, 4, periods[1].Used)
	refund.Amount = 4
	asserted(refund, after)
	closed := f.charge(t, old, ChargeRefunded)
	assert.EqualValues(t, 9, closed.Refunded)
	f.wallet(t, 96, 0)
	f.employeeTotals(t, key, 4, 0)
	var member OrganizationMember
	require.NoError(t, f.db.First(&member, key.MemberID).Error)
	assert.Equal(t, MemberDisabled, member.Status)
}

func TestOrganizationChargeRollbackAndLostReceipt(t *testing.T) {
	f := setupChargeFixture(t, 20)
	key := f.employee(t, "alice", "monthly", 20, 20)
	reserve := f.reserve(t, key, "rollback", 7)
	// Abort the final ledger write after the three balances were updated.
	const callback = "test:reject_organization_ledger"
	injected := errors.New("ledger unavailable")
	require.NoError(t, f.db.Callback().Create().After("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "organization_ledger" {
			tx.AddError(injected)
		}
	}))
	_, err := ApplyOrganizationOperation(reserve)
	require.ErrorIs(t, err, injected)
	require.NoError(t, f.db.Callback().Create().Remove(callback))
	f.wallet(t, 20, 0)
	f.employeeTotals(t, key, 0, 0)
	var count int64
	require.NoError(t, f.db.Model(&OrganizationCharge{}).Where("organization_id = ?", f.org).Count(&count).Error)
	assert.Zero(t, count)
	applyCharge(t, reserve)
	f.wallet(t, 20, 7)

	sqlDB, err := f.db.DB()
	require.NoError(t, err)
	original, statement, logs := f.db.ConnPool, f.db.Statement.ConnPool, LOG_DB
	defer func() { f.db.ConnPool, f.db.Statement.ConnPool, LOG_DB = original, statement, logs }()
	lose := true
	pool := lostCommitResponsePool{ConnPool: sqlDB, lose: &lose}
	f.db.ConnPool, f.db.Statement.ConnPool, LOG_DB = pool, pool, nil
	settle := chargeStep(reserve, OrgSettle, 6)
	receipt := applyCharge(t, settle)
	assert.False(t, lose)
	assert.Equal(t, receipt.ID, applyCharge(t, settle).ID)
	f.wallet(t, 14, 0)
	f.employeeTotals(t, key, 6, 0)
}

func TestOrganizationChargeCreditAndReverse(t *testing.T) {
	f := setupChargeFixture(t, 0)
	for _, n := range []int64{0, -1, math.MinInt64, common.MaxWalletQuota + 1, math.MaxInt64} {
		rejectCharge(t, f.credit("invalid", n))
	}
	unauthorized := f.credit("unauthorized", 100)
	unauthorized.Actor = f.admin
	rejectCharge(t, unauthorized)
	credit := f.credit("invoice", common.MaxWalletQuota)
	first := applyCharge(t, credit)
	credit.Actor.RequestID = "new-request"
	assert.Equal(t, first.ID, applyCharge(t, credit).ID)
	credit.Amount--
	rejectCharge(t, credit)
	rejectCharge(t, f.credit("overflow", 1))
	reversal := f.credit("correction", 10)
	reversal.Kind = OrgReverse
	reversal.Reference = "nonexistent"
	rejectCharge(t, reversal)
	reversal.Reference = first.OperationID
	partial := applyCharge(t, reversal)
	assert.EqualValues(t, -10, partial.BalanceDelta)
	assert.Equal(t, first.OperationID, partial.Reference)
	assert.Equal(t, f.platform.UserID, partial.ActorID)
	assert.Equal(t, partial.ID, applyCharge(t, reversal).ID)
	reversal.OperationID = "final-correction"
	reversal.Amount = common.MaxWalletQuota - 9
	rejectCharge(t, reversal)
	reversal.Amount--
	applyCharge(t, reversal)
	f.wallet(t, 0, 0)
	var count int64
	require.NoError(t, f.db.Model(&OrganizationAudit{}).Where("organization_id = ? AND action IN ?", f.org,
		[]string{"wallet.credit", "wallet.reverse"}).Count(&count).Error)
	assert.EqualValues(t, 3, count)
}

func TestOrganizationChargeAdmissionAndDebt(t *testing.T) {
	f := setupChargeFixture(t, 10)
	key := f.employee(t, "alice", "monthly", 10, 10)
	other := f.employee(t, "bob", "unlimited", 0, -1)
	reserve := f.reserve(t, key, "overrun", 8)
	for _, n := range []int64{-1, common.MaxQuota, common.MaxQuota + 1, math.MaxInt64} {
		bad := reserve
		bad.Amount = n
		_, err := ApplyOrganizationOperation(bad)
		require.ErrorIs(t, err, ErrOrganizationOperation)
	}
	for _, mutate := range []func(*OrganizationCharge){
		func(c *OrganizationCharge) { c.TokenID = other.Id },
		func(c *OrganizationCharge) { c.MemberID = other.MemberID },
		func(c *OrganizationCharge) { c.SiteID = f.platform.SiteID },
		func(c *OrganizationCharge) { c.ContractVersion++ },
		func(c *OrganizationCharge) { c.Price.Ratio = 0 },
		func(c *OrganizationCharge) { c.ModelGroupID = f.groups[1] },
	} {
		bad := reserve
		copy := *reserve.Attempt
		mutate(&copy)
		bad.Attempt = &copy
		rejectCharge(t, bad)
	}
	f.wallet(t, 10, 0)
	f.employeeTotals(t, key, 0, 0)
	f.employeeTotals(t, other, 0, 0)
	next := f.reserve(t, other, "next", 1)
	_, err := ManageMembers(f.admin, &f.site, "update_member", key.MemberID, MemberChange{Limit: new(int64(0))})
	require.NoError(t, err)
	zero := reserve
	zero.Amount = 0
	rejectCharge(t, zero)
	_, err = ManageMembers(f.admin, &f.site, "update_member", key.MemberID, MemberChange{Limit: new(int64(10))})
	require.NoError(t, err)
	applyCharge(t, reserve)
	rejectCharge(t, chargeStep(reserve, OrgSettle, -1))
	rejectCharge(t, chargeStep(reserve, OrgSettle, common.MaxQuota+1))
	f.wallet(t, 10, 8)
	applyCharge(t, chargeStep(reserve, OrgSettle, 13))
	f.wallet(t, -3, 0)
	f.employeeTotals(t, key, 13, 0)
	rejectCharge(t, next)
	applyCharge(t, f.credit("debt", 3))
	rejectCharge(t, next)
	applyCharge(t, f.credit("restore", 1))
	assert.Equal(t, "unlimited", applyCharge(t, next).Period)
	applyCharge(t, chargeStep(next, OrgSettle, 1))
	f.wallet(t, 0, 0)
	f.employeeTotals(t, other, 1, 0)
}

func TestOrganizationChargeFreezesAutoCandidates(t *testing.T) {
	f := setupChargeFixture(t, 100)
	key := f.employee(t, "alice", "monthly", 100, 20)
	first := f.reserve(t, key, "auto", 5)
	old := f.attempt(t, key, "auto", 1)
	applyCharge(t, first)
	require.NoError(t, f.db.Model(&Option{}).Where(commonKeyCol+" = ?", "ModelRatio").Update("value", `{"X":3}`).Error)
	retry := chargeStep(first, OrgIncrease, 10)
	retry.Attempt = f.attempt(t, key, "auto", 1)
	require.NotEqual(t, old.Price.Revision, retry.Attempt.Price.Revision)
	_, err := ApplyOrganizationOperation(retry)
	require.ErrorIs(t, err, ErrContractPrice)
	f.wallet(t, 100, 5)
	retry.Attempt = old
	applyCharge(t, retry)
	f.wallet(t, 100, 10)
	require.NoError(t, key.Delete())
	applyCharge(t, chargeStep(first, OrgSettle, 7))
	var archived Token
	require.NoError(t, f.db.Unscoped().First(&archived, key.Id).Error)
	assert.Zero(t, archived.ReservedQuota)
	assert.Equal(t, 7, archived.UsedQuota)
	assert.Equal(t, 13, archived.RemainQuota)
	f.wallet(t, 93, 0)
}

func TestOrganizationReportsAndReconciliation(t *testing.T) {
	f := setupChargeFixture(t, 0)
	alice := f.employee(t, "alice", "cumulative", 50, 60)
	bob := f.employee(t, "bob", "monthly", 70, 80)
	at := func(op OrganizationOperation, timestamp int64) {
		t.Helper()
		_, err := applyOrganizationOperationAt(op, time.Unix(timestamp, 0))
		require.NoError(t, err)
	}
	at(f.credit("credit-1", 100), 100)
	first := f.reserve(t, alice, "alpha", 12)
	first.Actor = Actor{UserID: alice.UserId, SiteID: f.site.ID, RequestID: "request-alpha"}
	at(first, 101)
	at(chargeStep(first, OrgSegment, 4), 102)
	settle := chargeStep(first, OrgSettle, 10)
	settle.Usage = `{"prompt_tokens":2,"completion_tokens":3,"admin_info":{"private":"secret-admin"},"credentials":"provider-key","task":{"private":"task-provider-key"},"task_facts":["secret-admin"]}`
	at(settle, 103)
	refund := chargeStep(first, OrgRefund, 3)
	refund.Actor, refund.Reference = f.platform, settle.OperationID
	at(refund, 104)
	at(refund, 105)
	other := f.reserve(t, bob, "beta", 5)
	at(other, 106)
	at(chargeStep(other, OrgReview, 0), 107)
	at(OrganizationOperation{OrganizationID: f.org, OperationID: "reverse-1", Kind: OrgReverse, Amount: 9, Reference: "credit-1", Actor: f.platform}, 108)
	f.wallet(t, 84, 5)
	admin, err := OrganizationReportAccess(f.db, f.admin, f.org)
	require.NoError(t, err)
	all, err := admin.Report(f.db, false, OrganizationReportFilter{}, 1, 1, 0, false)
	require.NoError(t, err)
	require.Len(t, all.Items, 1)
	assert.EqualValues(t, 2, all.Total)
	assert.EqualValues(t, 10, all.Charged)
	assert.EqualValues(t, 3, all.Refunded)
	assert.EqualValues(t, 5, all.Review)
	assert.Equal(t, "beta", all.Items[0].ChargeID)
	detail, err := admin.Report(f.db, false, OrganizationReportFilter{MemberID: alice.MemberID, TokenID: &alice.Id, ModelGroupID: f.groups[0], Model: "X", Period: "cumulative", Start: 101, End: 102}, 1, 10, 0, false)
	require.NoError(t, err)
	require.Len(t, detail.Items, 1)
	row := detail.Items[0]
	require.NotNil(t, row.Usage)
	require.NotNil(t, row.Ratio)
	assert.Equal(t, "request-alpha", row.RequestID)
	assert.EqualValues(t, 7, row.Net)
	assert.Equal(t, 2, row.Usage.PromptTokens)
	assert.Equal(t, 1.0, *row.Ratio)
	assert.Equal(t, first.Attempt.Price.Revision, row.PriceRevision)
	encoded, err := common.Marshal(row)
	require.NoError(t, err)
	for _, hidden := range []string{"secret-admin", "provider-key", "channel_id", "price_snapshot", "expression", "actor_id"} {
		assert.NotContains(t, string(encoded), hidden)
	}
	page, err := admin.Report(f.db, true, OrganizationReportFilter{}, 1, 3, 0, true)
	require.NoError(t, err)
	require.Len(t, page.Items, 3)
	require.NotNil(t, page.Items[0].Balance)
	assert.EqualValues(t, 84, *page.Items[0].Balance)
	next, err := admin.Report(f.db, true, OrganizationReportFilter{}, 1, 3, page.Items[2].ID, true)
	require.NoError(t, err)
	require.Len(t, next.Items, 3)
	assert.Equal(t, refund.OperationID, next.Items[0].OperationID)
	me := Actor{UserID: alice.UserId, SiteID: f.site.ID}
	employee, err := OrganizationReportAccess(f.db, me, f.org)
	require.NoError(t, err)
	private, err := employee.Report(f.db, true, OrganizationReportFilter{}, 1, 100, 0, false)
	require.NoError(t, err)
	require.Len(t, private.Items, 4)
	for _, item := range private.Items {
		assert.Equal(t, alice.MemberID, item.MemberID)
		assert.Nil(t, item.Balance)
		assert.Nil(t, item.WalletReserved)
	}
	_, err = employee.Report(f.db, true, OrganizationReportFilter{MemberID: bob.MemberID}, 1, 10, 0, true)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = OrganizationReportAccess(f.db, me, f.org+1)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = employee.Reconcile(f.db, 0, 0)
	assert.ErrorIs(t, err, ErrSiteMismatch)
	overview, err := employee.Overview(f.db)
	require.NoError(t, err)
	assert.Nil(t, overview.Wallet)
	require.NotNil(t, overview.Remaining)
	assert.EqualValues(t, 43, *overview.Remaining)
	overview, err = admin.Overview(f.db)
	require.NoError(t, err)
	require.NotNil(t, overview.Available)
	assert.EqualValues(t, 79, *overview.Available)
	r, err := admin.Reconcile(f.db, 0, 0)
	require.NoError(t, err)
	assert.True(t, r.Balanced)
	assert.EqualValues(t, 100, r.Credits)
	assert.EqualValues(t, 9, r.Reversals)
	assert.EqualValues(t, 10, r.Consumption)
	assert.EqualValues(t, 3, r.Refunds)
	assert.EqualValues(t, 84, r.Closing)
	assert.EqualValues(t, 5, r.ClosingReserved)
	r, err = admin.Reconcile(f.db, 103, 108)
	require.NoError(t, err)
	assert.True(t, r.Balanced)
	assert.EqualValues(t, 96, r.Opening)
	assert.EqualValues(t, 8, r.OpeningReserved)
	assert.EqualValues(t, 6, r.Consumption)
	assert.EqualValues(t, 93, r.Closing)
	assert.EqualValues(t, 5, r.ClosingReserved)
	_, err = ChangeOrganization(f.platform, f.org, "suspend", AdministratorInput{})
	require.NoError(t, err)
	suspended, err := OrganizationReportAccess(f.db, f.admin, f.org)
	require.NoError(t, err)
	assert.True(t, admin.SameViewer(suspended))
	_, err = OrganizationReportAccess(f.db, me, f.org)
	assert.ErrorIs(t, err, ErrSiteMismatch)
	require.NoError(t, f.db.Model(&OrganizationWallet{}).Where("organization_id = ?", f.org).UpdateColumn("balance", 88).Error)
	r, err = suspended.Reconcile(f.db, 0, 0)
	require.NoError(t, err)
	assert.False(t, r.Balanced)
}
