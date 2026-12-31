package model

import (
	"math"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExplicitModelGroupRouting(t *testing.T) {
	db, actor := setupOrganizationProvisioning(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}))
	shared := Channel{Type: 1, Key: "private", Models: "X,Y", Group: "old", Status: common.ChannelStatusEnabled, Priority: new(int64(8)), Weight: new(uint(10))}
	legacy := Channel{Type: 1, Key: "private2", Models: "X,Y,Z", Group: "codex", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&shared).Error)
	require.NoError(t, db.Create(&legacy).Error)
	require.NoError(t, db.Create(&Ability{Group: "codex", Model: "Z", ChannelId: legacy.Id, Enabled: true}).Error)
	old := common.MemoryCacheEnabled
	t.Cleanup(func() { common.MemoryCacheEnabled = old })
	create := func(code, model string, channels []int) *ModelGroupSpec {
		spec, err := SaveModelGroup(actor, ModelGroupSpec{ModelGroup: ModelGroup{Code: code, Name: code, Enabled: true, BaseRatio: 1}, Models: []string{model}, ChannelIDs: channels})
		require.NoError(t, err)
		return spec
	}
	x := create("codex", "X", []int{shared.Id})
	y := create("claude", "Y", []int{shared.Id})
	empty := create("empty", "Z", []int{})
	check := func(spec *ModelGroupSpec, want string) {
		t.Helper()
		for _, cached := range []bool{false, true, true} {
			common.MemoryCacheEnabled = cached
			routes, err := ModelGroupRoutes(db, spec.ID)
			require.NoError(t, err)
			if want == "" {
				require.Empty(t, routes)
				continue
			}
			require.Len(t, routes, 1)
			assert.Equal(t, want, routes[0].Model)
			assert.Equal(t, shared.Id, routes[0].ChannelID)
			assert.EqualValues(t, 8, routes[0].Priority)
			routes[0].Model = "mutated"
		}
	}
	check(x, "X")
	check(y, "Y")
	check(empty, "")
	assert.Equal(t, []string{"Z"}, GetGroupEnabledModels("codex"))
	require.NoError(t, db.Model(&shared).Update("models", "X,Y,Z").Error)
	check(x, "X")
	require.NoError(t, db.Model(&shared).Update("status", common.ChannelStatusManuallyDisabled).Error)
	check(x, "")
	require.NoError(t, db.Model(&shared).Update("status", common.ChannelStatusEnabled).Error)
	check(x, "X")
	stale := *x
	x.Models = []string{"Y"}
	x.BaseRatio = 0
	updated, err := SaveModelGroup(actor, *x)
	require.NoError(t, err)
	assert.Zero(t, updated.BaseRatio)
	check(updated, "Y")
	_, err = SaveModelGroup(actor, stale)
	assert.ErrorIs(t, err, ErrModelGroupConflict)
	for _, invalid := range []float64{-1, math.NaN(), math.Inf(1)} {
		bad := *updated
		bad.BaseRatio = invalid
		_, err = SaveModelGroup(actor, bad)
		assert.Error(t, err)
	}
	check(updated, "Y")
	updated.Enabled = false
	disabled, err := SaveModelGroup(actor, *updated)
	require.NoError(t, err)
	check(disabled, "")
	groups, err := ListModelGroups(db)
	require.NoError(t, err)
	assert.Len(t, groups, 3)
}

func TestOrganizationCandidates(t *testing.T) {
	db, actor := setupOrganizationProvisioning(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}, &OrganizationContract{}, &ContractGroup{}, &Option{}))
	require.NoError(t, db.Create(&Option{Key: "ModelPrice", Value: `{"X":1,"Y":2}`}).Error)
	one, err := ProvisionOrganization(actor, "First", "first", testAdmin(MemberInput{Username: "u1", LimitQuota: 1000}), nil)
	require.NoError(t, err)
	two, err := ProvisionOrganization(actor, "Second", "second", testAdmin(MemberInput{Username: "u2"}), nil)
	require.NoError(t, err)
	require.NoError(t, ActivateMember(&one.Site, testAdminToken(t, one), "valid passphrase1!"))
	userID, memberID, orgID := one.Member.UserID, one.Member.ID, one.Organization.ID
	now := time.Now().Unix()
	contract := OrganizationContract{OrganizationID: orgID, Version: 1, Status: "published", Mode: "floating", EffectiveAt: now - 60, ExpiresAt: now + 3600}
	require.NoError(t, db.Create(&contract).Error)
	channel := Channel{Type: 1, Key: "unused", Models: "X,Y,Z", Group: "codex", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, db.Create(&Ability{Group: "codex", Model: "Z", ChannelId: channel.Id, Enabled: true}).Error)
	group := func(code, model string, position int) *ModelGroupSpec {
		spec, err := SaveModelGroup(actor, ModelGroupSpec{
			ModelGroup: ModelGroup{Code: code, Name: code, Enabled: true, BaseRatio: 1},
			Models:     []string{model}, ChannelIDs: []int{channel.Id},
		})
		require.NoError(t, err)
		require.NoError(t, db.Create(&ContractGroup{ContractID: contract.ID, ModelGroupID: spec.ID, Enabled: true, Position: position}).Error)
		require.NoError(t, db.Create(&OrganizationMemberGroup{OrganizationID: orgID, MemberID: memberID, ModelGroupID: spec.ID}).Error)
		return spec
	}
	x, y := group("codex", "X", 2), group("claude", "Y", 1)
	require.NoError(t, validateMemberGroups(db, orgID, []int{x.ID, y.ID}))
	require.ErrorIs(t, validateMemberGroups(db, orgID, []int{x.ID, x.ID}), ErrOrganizationInput)
	key := Token{SiteID: one.Site.ID, OrganizationID: orgID, MemberID: memberID, UserId: userID,
		Key: "key", Status: common.TokenStatusEnabled, UnlimitedQuota: true}
	require.ErrorIs(t, ValidateOrganizationKey(db, &one.Site, userID, &key), ErrOrganizationInput)
	key.Group = "auto"
	for _, value := range []string{"[]", "null", "invalid", `["codex","unknown"]`, `["codex","codex"]`} {
		key.AutoGroups = value
		require.ErrorIs(t, ValidateOrganizationKey(db, &one.Site, userID, &key), ErrOrganizationInput)
	}
	key.Group, key.AutoGroups = "codex", ""
	require.NoError(t, ValidateOrganizationKey(db, &one.Site, userID, &key))
	require.NoError(t, db.Create(&key).Error)
	list := func(tokenID int, name, requested string) []OrganizationCandidate {
		t.Helper()
		rows, err := OrganizationCandidates(db, &one.Site, userID, tokenID, name, requested)
		require.NoError(t, err)
		return rows
	}
	denied := func(name string) {
		t.Helper()
		rows, err := OrganizationCandidates(db, &one.Site, userID, key.Id, name, "")
		require.ErrorIs(t, err, ErrSiteMismatch)
		require.Empty(t, rows)
	}
	fixed := list(key.Id, "", "")
	require.Len(t, fixed, 1)
	assert.Equal(t, "X", fixed[0].Route.Model)
	assert.Equal(t, x.ID, fixed[0].Group.ID)
	assert.False(t, fixed[0].Auto)
	denied("Y")
	denied("x")
	denied("Z")
	require.Len(t, list(0, "Y", "claude"), 1)
	_, err = OrganizationCandidates(db, &one.Site, userID, 0, "Y", "codex")
	require.ErrorIs(t, err, ErrSiteMismatch)
	_, err = OrganizationCandidates(db, &two.Site, userID, key.Id, "X", "")
	require.ErrorIs(t, err, ErrSiteMismatch)

	updateKey := func(values map[string]any) {
		t.Helper()
		require.NoError(t, db.Model(&key).Updates(values).Error)
	}
	updateKey(map[string]any{"group": "auto", "cross_group_retry": true})
	auto := list(key.Id, "", "")
	require.Len(t, auto, 2)
	assert.Equal(t, "claude", auto[0].Group.Code)
	assert.True(t, auto[0].Auto)
	assert.True(t, auto[0].CrossGroupRetry)
	updateKey(map[string]any{"auto_groups": `["codex","claude"]`})
	assert.Equal(t, "codex", list(key.Id, "", "")[0].Group.Code)
	updateKey(map[string]any{"model_limits_enabled": true, "model_limits": "Y"})
	denied("X")
	require.Len(t, list(key.Id, "", ""), 1)
	updateKey(map[string]any{"model_limits_enabled": false, "auto_groups": "[]"})
	denied("X")
	updateKey(map[string]any{"auto_groups": `["codex","claude"]`})
	require.NoError(t, db.Where("member_id = ? AND model_group_id = ?", memberID, x.ID).Delete(&OrganizationMemberGroup{}).Error)
	denied("X")
	require.Len(t, list(key.Id, "Y", ""), 1)
	updateKey(map[string]any{"auto_groups": `["codex"]`})
	denied("Y")
	updateKey(map[string]any{"auto_groups": "", "expired_time": now - 1})
	denied("Y")
	updateKey(map[string]any{"expired_time": -1, "status": common.TokenStatusDisabled})
	denied("Y")
	updateKey(map[string]any{"status": common.TokenStatusEnabled})
	require.NoError(t, db.Model(&ContractGroup{}).Where("contract_id = ? AND model_group_id = ?", contract.ID, y.ID).Update("enabled", false).Error)
	require.ErrorIs(t, validateMemberGroups(db, orgID, []int{y.ID}), ErrOrganizationInput)
	denied("Y")
	require.NoError(t, db.Model(&ContractGroup{}).Where("contract_id = ? AND model_group_id = ?", contract.ID, y.ID).Update("enabled", true).Error)
	require.NoError(t, db.Model(&contract).Update("expires_at", now).Error)
	denied("Y")
	require.NoError(t, db.Model(&contract).Update("expires_at", now+3600).Error)
	require.Len(t, list(key.Id, "Y", ""), 1)
	_, err = ChangeOrganization(actor, orgID, "suspend", AdministratorInput{})
	require.NoError(t, err)
	denied("Y")
}

func TestContractExpressionAndLegacySnapshots(t *testing.T) {
	db, actor := setupOrganizationProvisioning(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &Option{}))
	account, err := ProvisionOrganization(actor, "Pricing", "pricing-test", testAdmin(MemberInput{Username: "pricing-test", LimitQuota: 1000}), nil)
	require.NoError(t, err)
	require.NoError(t, ActivateMember(&account.Site, testAdminToken(t, account), "test pricing access1!"))
	channel := Channel{Type: 1, Key: "unused", Models: "tier,flat", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)
	group, err := SaveModelGroup(actor, ModelGroupSpec{
		ModelGroup: ModelGroup{Code: "metered", Name: "Metered", Enabled: true, BaseRatio: 0.5},
		Models:     []string{"tier", "flat"}, ChannelIDs: []int{channel.Id},
	})
	require.NoError(t, err)
	orgID := account.Organization.ID
	now := time.Now().Unix()
	draft := ContractDraft{Mode: "locked", EffectiveAt: now - 60, ExpiresAt: now + 3600,
		Groups: []ContractGroup{{ModelGroupID: group.ID, Enabled: true}}}
	_, err = PreviewContract(actor, orgID, draft)
	require.ErrorIs(t, err, ErrContractPrice)

	options := []Option{
		{Key: "billing_setting.billing_mode", Value: `{"tier":"tiered_expr"}`},
		{Key: "billing_setting.billing_expr", Value: `{"tier":"tier(\"base\", p * 10 + c * 20 + cr * 2)"}`},
		{Key: "ModelRatio", Value: `{"flat":2}`},
		{Key: "CompletionRatio", Value: `{"flat":3}`},
		{Key: "CacheRatio", Value: `{"flat":0.25}`},
		{Key: "QuotaPerUnit", Value: "1000000"},
		{Key: "quota_setting.pre_consume_multiplier", Value: "1"},
	}
	require.NoError(t, db.Create(&options).Error)
	preview, err := PreviewContract(actor, orgID, draft)
	require.NoError(t, err)
	require.Len(t, preview.Prices, 2)
	draft.PreviewHash = preview.PreviewHash
	_, err = PublishContract(actor, orgID, draft)
	require.NoError(t, err)
	require.NoError(t, db.Create(&OrganizationMemberGroup{OrganizationID: orgID, MemberID: account.Member.ID, ModelGroupID: group.ID}).Error)
	check := func() {
		t.Helper()
		for model, want := range map[string]int{"tier": 104, "flat": 26} {
			rows, err := OrganizationCandidates(db, &account.Site, account.Member.UserID, 0, model, group.Code)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			price := rows[0].Price
			assert.Equal(t, 0.5, price.Ratio)
			assert.Equal(t, "group", price.RatioSource)
			assert.Equal(t, float64(1_000_000), price.QuotaPerUnit)
			result, err := price.Settle(billingexpr.TokenParams{P: 10, C: 5, CR: 4, Len: 14}, billingexpr.RequestInput{})
			require.NoError(t, err)
			assert.Equal(t, want, result.ActualQuotaAfterGroup, model)
			_, err = price.Settle(billingexpr.TokenParams{P: -1}, billingexpr.RequestInput{})
			assert.ErrorIs(t, err, ErrContractPrice)
			_, _, err = price.Estimate(-1, billingexpr.RequestInput{})
			assert.ErrorIs(t, err, ErrContractPrice)
			price.Ratio = 1
			assert.ErrorIs(t, price.Validate(), ErrContractPrice)
		}
	}
	check()
	for _, option := range options {
		require.NoError(t, db.Delete(&option).Error)
	}
	group.BaseRatio = 3
	_, err = SaveModelGroup(actor, *group)
	require.NoError(t, err)
	check()

	// Current prices would be usable on their own. They cannot repair a
	// damaged signed price, even if the external model name still matches.
	require.NoError(t, db.Create(&Option{Key: "ModelPrice", Value: `{"tier":1,"flat":1}`}).Error)
	require.NoError(t, db.Model(&PriceRevision{}).Where("id > 0").Update("content", "{}").Error)
	for _, model := range []string{"tier", "flat"} {
		rows, err := OrganizationCandidates(db, &account.Site, account.Member.UserID, 0, model, group.Code)
		require.Error(t, err)
		assert.Empty(t, rows)
	}
}

func TestPermissionGroupsResolveBeforeUnionAndPreserveLegacyPricing(t *testing.T) {
	db, actor := setupOrganizationProvisioning(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}, &Model{}, &Vendor{}))
	require.NoError(t, db.Create(&[]Vendor{{Id: 1, Name: "Claude"}, {Id: 2, Name: "Other"}}).Error)
	require.NoError(t, db.Create(&[]Model{{ModelName: "opus", VendorID: 1}, {ModelName: "fable", VendorID: 1}, {ModelName: "claude-guess", VendorID: 2}}).Error)
	channels := []Channel{{Id: 1, Type: 1, Models: "opus,fable,claude-guess", Group: "old", Status: common.ChannelStatusEnabled}, {Id: 2, Type: 1, Models: "opus,fable", Group: "old", Status: common.ChannelStatusEnabled}}
	require.NoError(t, db.Create(&channels).Error)
	first, err := SaveModelGroup(actor, ModelGroupSpec{ModelGroup: ModelGroup{Code: "A", Name: "A", BaseRatio: 0.75, Enabled: true}, Models: []string{"opus"}, ChannelIDs: []int{1}})
	require.NoError(t, err)
	first.GroupScope = GroupScope{VendorID: 1, RetailDefault: true, Blacklist: []string{"fable"}}
	first.BaseRatio = 1
	_, err = SaveModelGroup(actor, *first)
	require.ErrorIs(t, err, ErrOrganizationInput)
	first.Whitelist = []string{"opus", "fable"}
	first, err = SaveModelGroup(actor, *first)
	require.NoError(t, err)
	assert.Equal(t, 0.75, first.BaseRatio)
	assert.Equal(t, []string{"opus"}, first.Models)
	b := ModelGroupSpec{ModelGroup: ModelGroup{Code: "B", Name: "B", Enabled: true, BaseRatio: 1}, GroupScope: GroupScope{VendorID: 1, Whitelist: []string{"claude-guess"}}, ChannelIDs: []int{2}}
	_, err = SaveModelGroup(actor, b)
	require.ErrorIs(t, err, ErrOrganizationInput)
	b.Whitelist = []string{"fable"}
	b.ChannelIDs = []int{1, 2}
	_, err = SaveModelGroup(actor, b)
	require.NoError(t, err)
	groups, err := ListModelGroups(db)
	require.NoError(t, err)
	require.NoError(t, db.Create(&Option{Key: "ModelPrice", Value: `{"opus":0,"fable":1}`}).Error)
	cat, err := ReadPermissionCatalog(db)
	require.NoError(t, err)
	legacy := []Ability{{Group: "old", Model: "opus", ChannelId: 1, Enabled: true}}
	require.NoError(t, InstallRetailAbilities(db, channels, groups, legacy, cat))
	assert.False(t, isChannelEnabledForGroupModelDB("A", "fable", 1))
	assert.True(t, isChannelEnabledForGroupModelDB("B", "fable", 2))
	assert.True(t, isChannelEnabledForGroupModelDB("old", "opus", 1))
	assert.False(t, isChannelEnabledForGroupModelDB("old", "fable", 1))
	require.True(t, groups[0].RetailDefault)
	require.False(t, groups[0].Public)
	require.False(t, groups[1].RetailDefault)
	matrix, err := RetailMatrix(db)
	require.NoError(t, err)
	require.Len(t, matrix, 3)
	for _, row := range matrix {
		if row.Model == "opus" {
			require.NotNil(t, row.Base)
			assert.Zero(t, *row.Base)
		}
		if row.Model == "claude-guess" {
			assert.Nil(t, row.Base)
		}
	}
	groups[0].ChannelIDs = []int{}
	_, err = SaveModelGroup(actor, groups[0])
	require.NoError(t, err)
	groups, err = ListModelGroups(db)
	require.NoError(t, err)
	require.NoError(t, InstallRetailAbilities(db, channels, groups, legacy, cat))
	assert.False(t, isChannelEnabledForGroupModelDB("A", "opus", 1))
	assert.True(t, isChannelEnabledForGroupModelDB("B", "fable", 1))
	aRoutes, err := ModelGroupRoutes(db, groups[0].ID)
	require.NoError(t, err)
	assert.Empty(t, aRoutes)
	bRoutes, err := ModelGroupRoutes(db, groups[1].ID)
	require.NoError(t, err)
	assert.Len(t, bRoutes, 2)
	require.NoError(t, db.Model(&Model{}).Where("model_name=?", "fable").Update("vendor_id", 2).Error)
	groups, err = ListModelGroups(db)
	require.NoError(t, err)
	require.Len(t, groups, 2)
	assert.Empty(t, groups[1].Models)
	require.NoError(t, InstallRetailAbilities(db, channels, groups, nil, cat))
	assert.False(t, isChannelEnabledForGroupModelDB("B", "fable", 2))
}

func TestRetiredSettingsCleanupPreservesExtensionsAndExplicitRevocation(t *testing.T) {
	db := useModelDatabase(t, &User{})
	u := User{Username: "legacy", Setting: `{"record_ip_log":false,"accept_unset_model_ratio_model":true,"permission_groups":[],"external":{"id":9007199254740993}}`}
	require.NoError(t, db.Create(&u).Error)
	for range 2 {
		require.NoError(t, cleanRetiredSettings(db))
	}
	require.NoError(t, db.First(&u, u.Id).Error)
	assert.Contains(t, u.Setting, "9007199254740993")
	assert.NotContains(t, u.Setting, "record_ip_log")
	assert.NotContains(t, u.Setting, "accept_unset_model_ratio_model")
	require.NotNil(t, u.GetSetting().PermissionGroups)
	assert.Empty(t, *u.GetSetting().PermissionGroups)
}

func TestFreezeInheritedGroupPriceOnce(t *testing.T) {
	db := useModelDatabase(t, &ModelGroup{}, &ContractGroup{})
	group := ModelGroup{Code: "old", Name: "old", BaseRatio: 0.75, Enabled: true}
	require.NoError(t, db.Create(&group).Error)
	override := 0.25
	terms := []ContractGroup{{ContractID: 1, ModelGroupID: group.ID, Enabled: true}, {ContractID: 2, ModelGroupID: group.ID, Enabled: true, Ratio: &override}}
	require.NoError(t, db.Create(&terms).Error)
	require.NoError(t, persistInheritedContractRatios(db))
	require.NoError(t, db.Model(&group).Update("base_ratio", 1).Error)
	require.NoError(t, persistInheritedContractRatios(db))
	require.NoError(t, db.Order("contract_id").Find(&terms).Error)
	require.Len(t, terms, 2)
	require.NotNil(t, terms[0].Ratio)
	assert.Equal(t, 0.75, *terms[0].Ratio)
	require.NotNil(t, terms[1].Ratio)
	assert.Equal(t, override, *terms[1].Ratio)
}
