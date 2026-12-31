package model

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestVIPDatabaseLifecycle(t *testing.T) {
	t.Run("postgres", func(t *testing.T) {
		mainDB := openMigrationDatabase(t)
		logDB := openMigrationDatabase(t)
		previousDB, previousLog := DB, LOG_DB
		previousRedis := common.RedisEnabled
		previousVIP, previousEmail := vipSettings.Load(), emailGroupSettings.Load()
		previousGroupRatio, previousTopupRatio := ratio_setting.GroupRatio2JSONString(), common.TopupGroupRatio2JSONString()
		common.OptionMapRWMutex.Lock()
		previousOptions := common.OptionMap
		common.OptionMap = make(map[string]string)
		common.OptionMapRWMutex.Unlock()
		common.RedisEnabled = false
		DB, LOG_DB = mainDB, logDB
		t.Cleanup(func() {
			DB, LOG_DB = previousDB, previousLog
			common.RedisEnabled = previousRedis
			vipSettings.Store(previousVIP)
			emailGroupSettings.Store(previousEmail)
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroupRatio))
			require.NoError(t, common.UpdateTopupGroupRatioByJSONString(previousTopupRatio))
			common.OptionMapRWMutex.Lock()
			common.OptionMap = previousOptions
			common.OptionMapRWMutex.Unlock()
		})
		require.NoError(t, migrateDB())
		require.NoError(t, migrateLOGDB())
		require.NoError(t, migrateDB())
		require.NoError(t, migrateLOGDB())
		assert.True(t, DB.Migrator().HasIndex(&GrowthEvent{}, "idx_growth_source_ref"))
		assert.True(t, DB.Migrator().HasIndex(&GrowthEvent{}, "idx_growth_user_time"))
		assert.True(t, DB.Migrator().HasIndex(&User{}, "VIPLevel"))

		// Recreate the pre-VIP membership schema with its existing user
		// data, and seed representative old orders before the upgrade.
		require.NoError(t, DB.Migrator().DropTable(&GrowthEvent{}, &UserGrowth{}))
		require.NoError(t, DB.Migrator().DropIndex(&User{}, "VIPLevel"))
		require.NoError(t, DB.Migrator().DropColumn(&User{}, "VIPLevel"))
		require.NoError(t, DB.Delete(&Option{}, commonKeyCol+" = ?", vipLevelBackfillKey).Error)
		user := User{Username: "student", Group: "vip0-大学生优惠", AffCode: "student"}
		require.NoError(t, DB.Omit("VIPLevel").Create(&user).Error)
		custom := User{Username: "custom", Group: "svip", AffCode: "custom"}
		require.NoError(t, DB.Omit("VIPLevel").Create(&custom).Error)
		now := common.GetTimestamp()
		orders := []TopUp{
			{UserId: user.Id, TradeNo: "historical-credit", Amount: 600, CompleteTime: now, Status: common.TopUpStatusSuccess, PaymentProvider: PaymentProviderEpay},
			{UserId: user.Id, TradeNo: "historical-subscription", Money: 2000, CompleteTime: now, Status: common.TopUpStatusSuccess, PaymentMethod: PaymentMethodStripe},
		}
		require.NoError(t, DB.Create(&orders).Error)
		require.NoError(t, DB.Create(&SubscriptionOrder{UserId: user.Id, TradeNo: "historical-subscription"}).Error)
		require.NoError(t, migrateDB())
		require.NoError(t, migrateDB())
		require.NoError(t, InitializeUserGrowth())
		require.NoError(t, InitializeUserGrowth())
		require.Error(t, DB.Create(&User{Username: user.Username, AffCode: "duplicate"}).Error)

		current, err := GetUserVIPMembership(user.Id)
		require.NoError(t, err)
		require.NotNil(t, current.VIPLevel)
		assert.Equal(t, 1, *current.VIPLevel)
		assert.Equal(t, "vip0-大学生优惠", current.Group)
		level, err := GetUserVIPLevel(custom.Id)
		require.NoError(t, err)
		assert.Nil(t, level)
		growth, err := GetUserGrowth(user.Id)
		require.NoError(t, err)
		assert.Equal(t, 600.0, GrowthAmount(growth.Quota).InexactFloat64())
		events, total, err := GetUserGrowthEvents(user.Id, growth.WindowStart, 0, 20)
		require.NoError(t, err)
		require.Len(t, events, 1)
		assert.EqualValues(t, 1, total)
		assert.Equal(t, "historical-credit", events[0].RefId)

		order := TopUp{UserId: user.Id, TradeNo: "next", Amount: 1600, Status: common.TopUpStatusPending, PaymentProvider: PaymentProviderEpay}
		require.NoError(t, DB.Create(&order).Error)
		duplicate, err := RechargeEpay(order.TradeNo, "", "")
		require.NoError(t, err)
		assert.False(t, duplicate)
		duplicate, err = RechargeEpay(order.TradeNo, "", "")
		require.NoError(t, err)
		assert.True(t, duplicate)
		level, err = GetUserVIPLevel(user.Id)
		require.NoError(t, err)
		require.NotNil(t, level)
		assert.Equal(t, 2, *level)

		// The unique event constraint must roll back a credit even after the wallet UPDATE.
		require.Error(t, DB.Transaction(func(tx *gorm.DB) error {
			return creditTopUpQuota(tx, user.Id, 1, nil, growthTopup, order.TradeNo, now)
		}))
		require.NoError(t, DB.First(&user, user.Id).Error)
		assert.EqualValues(t, 1600*common.QuotaPerUnit, user.Quota)

		expired := CurrentVIPSettings().windowStart(now) - 1
		require.NoError(t, DB.Model(&GrowthEvent{}).Where("ref_id = ?", order.TradeNo).Update("created_at", expired).Error)
		require.NoError(t, DB.Model(&UserGrowth{}).Where("user_id = ?", user.Id).Update("next_expiry", now).Error)
		require.NoError(t, RefreshUserGrowths(true, true))
		current, err = GetUserVIPMembership(user.Id)
		require.NoError(t, err)
		require.NotNil(t, current.VIPLevel)
		assert.Equal(t, 1, *current.VIPLevel)
		assert.Equal(t, "vip0-大学生优惠", current.Group)
		var logs int64
		require.NoError(t, LOG_DB.Model(&Log{}).Where("user_id = ? AND type = ?", user.Id, LogTypeSystem).Count(&logs).Error)
		assert.EqualValues(t, 3, logs)

		t.Run("manual_adjustments_follow_the_growth_window", func(t *testing.T) {
			managed := User{Username: "manual-growth", Group: "VIP0-大学生优惠", Quota: 12345, AffCode: "manual"}
			require.NoError(t, DB.Create(&managed).Error)
			require.NoError(t, DB.Model(&managed).Updates(userGroupColumns(managed.Group)).Error)

			adjustment, err := AdjustUserGrowth(managed.Id, common.RoleAdminUser, decimal.RequireFromString("600.25"))
			require.NoError(t, err)
			assert.Equal(t, 0.0, adjustment.Before)
			assert.Equal(t, 600.25, adjustment.Amount)
			assert.Equal(t, "VIP0-大学生优惠", adjustment.Group)
			require.NoError(t, DB.First(&managed, managed.Id).Error)
			require.NotNil(t, managed.VIPLevel)
			assert.Equal(t, 1, *managed.VIPLevel)

			// Applying the same value twice leaves the ledger unchanged.
			_, err = AdjustUserGrowth(managed.Id, common.RoleAdminUser, decimal.RequireFromString("600.25"))
			require.NoError(t, err)
			growth, err := GetUserGrowth(managed.Id)
			require.NoError(t, err)
			events, total, err := GetUserGrowthEvents(managed.Id, growth.WindowStart, 0, 10)
			require.NoError(t, err)
			require.Len(t, events, 1)
			assert.EqualValues(t, 1, total)
			assert.Equal(t, growthAdminAdjustment, events[0].Source)

			adjustment, err = AdjustUserGrowth(managed.Id, common.RoleAdminUser, decimal.Zero)
			require.NoError(t, err)
			assert.Equal(t, 600.25, adjustment.Before)
			assert.Zero(t, adjustment.Amount)
			assert.Equal(t, "VIP0-大学生优惠", adjustment.Group)
			require.NoError(t, DB.First(&managed, managed.Id).Error)
			assert.Equal(t, 12345, managed.Quota)

			// Once the positive event expires, the negative raw total is
			// presented as zero and a new adjustment still sets the exact total.
			require.NoError(t, DB.Model(&GrowthEvent{}).Where("id = ?", events[0].Id).Update("created_at", expired).Error)
			amounts, err := GetUserGrowthAmounts([]int{managed.Id, user.Id, custom.Id})
			require.NoError(t, err)
			assert.Zero(t, amounts[managed.Id])
			assert.Equal(t, 600.0, amounts[user.Id])
			assert.Zero(t, amounts[custom.Id])

			adjustment, err = AdjustUserGrowth(managed.Id, common.RoleAdminUser, decimal.NewFromInt(500))
			require.NoError(t, err)
			assert.Zero(t, adjustment.Before)
			assert.Equal(t, 500.0, adjustment.Amount)
			assert.Equal(t, "VIP0-大学生优惠", adjustment.Group)
			require.NoError(t, DB.First(&managed, managed.Id).Error)
			require.NotNil(t, managed.VIPLevel)
			assert.Equal(t, 1, *managed.VIPLevel)

			require.NoError(t, DB.Model(&GrowthEvent{}).Where("user_id = ?", managed.Id).Update("created_at", expired).Error)
			require.NoError(t, DB.Model(&UserGrowth{}).Where("user_id = ?", managed.Id).Update("next_expiry", now).Error)
			require.NoError(t, RefreshUserGrowths(true, true))
			growth, err = GetUserGrowth(managed.Id)
			require.NoError(t, err)
			assert.Zero(t, growth.Quota)
			require.NoError(t, DB.First(&managed, managed.Id).Error)
			assert.Equal(t, "VIP0-大学生优惠", managed.Group)

			// A displayed 500 can still be just below the actual VIP1 threshold.
			threshold, err := common.WalletQuotaFromDecimalStrict(decimal.NewFromInt(500).Mul(decimal.NewFromFloat(common.QuotaPerUnit)))
			require.NoError(t, err)
			require.NoError(t, DB.Create(&GrowthEvent{
				UserId: managed.Id, Quota: int64(threshold) - 1, Source: growthTopup,
				RefId: "just-below-vip1", CreatedAt: common.GetTimestamp(),
			}).Error)
			adjustment, err = AdjustUserGrowth(managed.Id, common.RoleAdminUser, decimal.NewFromInt(500))
			require.NoError(t, err)
			assert.Equal(t, 500.0, adjustment.Before)
			assert.Equal(t, "VIP0-大学生优惠", adjustment.Group)
			require.NoError(t, DB.First(&managed, managed.Id).Error)
			require.NotNil(t, managed.VIPLevel)
			assert.Equal(t, 1, *managed.VIPLevel)
		})

		t.Run("settings_and_email", func(t *testing.T) {
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"VIP0":1,"VIP1":1,"VIP1-大学生优惠":1,"VIP2-大学生优惠":1}`))
			require.NoError(t, DB.Create(&Option{Key: topupRatioOption, Value: `{"大学生优惠":0.8,"VIP2-大学生优惠":0.75}`}).Error)
			req := VIPOptionUpdate{
				Tiers: CurrentVIPSettings(),
				EmailGroups: EmailGroupSettings{Enabled: true, ApplyOnBind: true, Rules: []EmailGroupRule{
					{Suffix: "edu.cn", Group: "VIP2-大学生优惠"},
					{Suffix: "staff.edu.cn", Group: "VIP1"},
				}},
				TierRatios: map[string]float64{"VIP0": 1, "VIP1": 0.99, "VIP2": 0.97, "VIP3": 0.95, "VIP4": 0.92, "VIP5": 0.9},
			}
			require.NoError(t, SaveVIPOptions(req))
			assert.Empty(t, GroupForEmail("student@fakeedu.cn"))
			assert.Empty(t, GroupForEmail("teacher@staff.edu.cn"))
			assert.Equal(t, "大学生优惠", GroupForEmail("student@Pku.Edu.Cn"))

			// Binding a matching address grants the discount at the user's current level.
			require.NoError(t, DB.Model(&user).Updates(userGroupColumns("VIP1")).Error)
			require.NoError(t, ModifyUserSetting(user.Id, func(setting *dto.UserSetting) {
				setting.Language = "zh"
				setting.Pebble = &dto.PebbleAvatar{Palette: 4}
			}))
			require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
				_, err := changeEmailGroup(tx, user.Id, "student@pku.edu.cn", true)
				return err
			}))
			require.NoError(t, DB.First(&user, user.Id).Error)
			assert.Equal(t, "VIP1", user.Group)
			assert.Equal(t, "大学生优惠", user.GetSetting().EmailGroup)

			next := TopUp{UserId: user.Id, TradeNo: "student-upgrade", Amount: 1500, Status: common.TopUpStatusPending, PaymentProvider: PaymentProviderEpay}
			require.NoError(t, DB.Create(&next).Error)
			_, err := RechargeEpay(next.TradeNo, "", "")
			require.NoError(t, err)
			require.NoError(t, DB.First(&user, user.Id).Error)
			require.NotNil(t, user.VIPLevel)
			assert.Equal(t, 2, *user.VIPLevel)
			assert.Equal(t, "VIP1", user.Group)
			assert.Equal(t, "大学生优惠", user.GetSetting().EmailGroup)
			require.NoError(t, user.ClearBinding("email"))
			assert.Equal(t, "VIP1", user.Group)
			assert.Empty(t, user.GetSetting().EmailGroup)
			assert.Equal(t, "zh", user.GetSetting().Language)
			require.NotNil(t, user.GetSetting().Pebble)
			assert.Equal(t, 4, user.GetSetting().Pebble.Palette)

			assert.Equal(t, 0.75, common.GetTopupGroupRatio("VIP2-大学生优惠"))
			assert.InDelta(t, 0.99*0.8, common.GetTopupGroupRatio("VIP1-大学生优惠"), 1e-10)
			req.Tiers.Tiers = append([]VipTier(nil), req.Tiers.Tiers...)
			req.Tiers.Tiers[2].MinAmount = 1
			req.TierRatios["VIP1"] = 0.5
			require.Error(t, SaveVIPOptions(req))
			assert.Equal(t, 0.99, common.GetTopupGroupRatio("VIP1"))
			assert.Equal(t, 2000.0, CurrentVIPSettings().Tiers[2].MinAmount)
		})

		rollback := errors.New("test rollback")
		order = TopUp{UserId: user.Id, TradeNo: "rolled-back", Amount: 1, Status: common.TopUpStatusPending}
		require.ErrorIs(t, DB.Transaction(func(tx *gorm.DB) error {
			if err := creditTopUpQuota(tx, user.Id, 1, nil, growthTopup, order.TradeNo, now); err != nil {
				return err
			}
			return rollback
		}), rollback)
		require.NoError(t, DB.Model(&GrowthEvent{}).Where("ref_id = ?", order.TradeNo).Count(&total).Error)
		assert.Zero(t, total)
	})
}

func TestRetailPricingAndDiscountOrder(t *testing.T) {
	db := useModelDatabase(t, &User{}, &Option{}, &Model{})
	oldPolicy, oldEmail, oldUnit := retailPricing.Load(), emailGroupSettings.Load(), common.QuotaPerUnit
	common.OptionMapRWMutex.Lock()
	oldOptions := common.OptionMap
	common.OptionMap = make(map[string]string)
	common.OptionMapRWMutex.Unlock()
	common.QuotaPerUnit = 500000
	t.Cleanup(func() {
		retailPricing.Store(oldPolicy)
		emailGroupSettings.Store(oldEmail)
		common.QuotaPerUnit = oldUnit
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptions
		common.OptionMapRWMutex.Unlock()
	})
	require.NoError(t, db.Create(&Model{ModelName: "opus", VendorID: 77, Status: 1}).Error)
	require.NoError(t, db.Create(&Model{ModelName: "fable", VendorID: 77, Status: 1}).Error)
	user := User{Username: "retail-buyer", Group: "VIP1", Email: "me@univ.edu"}
	user.SetSetting(dto.UserSetting{VerifiedDiscountDomain: "univ.edu"})
	require.NoError(t, db.Create(&user).Error)
	emailGroupSettings.Store(&EmailGroupSettings{Enabled: true, Rules: []EmailGroupRule{{Suffix: "edu", Group: "student"}}})
	p := RetailPricing{
		Prices:    []RetailRate{{Name: "default", Global: 1}, {Name: "sale", Global: .3, Vendors: map[int]float64{77: .2}, Models: map[string]float64{"opus": .1}}},
		Discounts: []RetailRate{{Name: "VIP1", Global: .95}, {Name: "VIP2", Global: .6}, {Name: "student", Global: .9, Vendors: map[int]float64{77: .8}}, {Name: "extra", Global: .7}},
		Customers: map[int]RetailCustomer{user.Id: {Price: "sale"}},
	}
	save := func() {
		p.Version = retailPricing.Load().Version
		raw, err := common.Marshal(p)
		require.NoError(t, err)
		require.NoError(t, UpdateOptionsBulk(map[string]string{RetailPricingOption: string(raw)}))
	}
	save()
	price, err := RetailQuoteForUser(user.Id, "opus")
	require.NoError(t, err)
	require.Len(t, price.Steps, 3)
	assert.Equal(t, .076, price.Ratio)
	names, sources := CurrentRetailPricing().ActiveDiscounts(user)
	assert.Equal(t, []string{"VIP1", "student"}, names)
	assert.Equal(t, map[string]string{"VIP1": "VIP", "student": "student"}, sources)
	assert.Equal(t, "model", price.Steps[0].Source)
	assert.Equal(t, "vendor", price.Steps[2].Source)
	prices := []Pricing{{ModelName: "opus"}, {ModelName: "fable"}, {ModelName: "unlisted"}}
	require.NoError(t, ApplyRetailPricing(user.Id, prices))
	assert.Equal(t, price, prices[0].RetailQuote)
	assert.Equal(t, .2, prices[1].RetailQuote.Steps[0].Ratio)
	assert.Equal(t, .3, prices[2].RetailQuote.Steps[0].Ratio)
	other := NewLogOther()
	other.RecordRetailAmounts(price, decimal.NewFromInt(50000000), 3800000)
	fields := other.Snapshot()
	assert.Equal(t, "100", fields["base_usd"])
	assert.Equal(t, "7.6", fields["charged_usd"])
	steps := fields["retail_steps"].([]map[string]any)
	assert.Equal(t, "10", steps[0]["amount_usd"])
	assert.Equal(t, "9.5", steps[1]["amount_usd"])
	assert.Equal(t, "7.6", steps[2]["amount_usd"])
	p.Customers[user.Id] = RetailCustomer{Price: "sale", Order: []string{"student", "VIP2", "VIP1", "extra"}}
	save()
	reversed, err := RetailQuoteForUser(user.Id, "opus")
	require.NoError(t, err)
	require.Len(t, reversed.Steps, 3)
	assert.Equal(t, price.Ratio, reversed.Ratio)
	assert.Equal(t, "student", reversed.Steps[1].Name)
	other.RecordRetailAmounts(reversed, decimal.NewFromInt(50000000), 3800000)
	steps = other.Snapshot()["retail_steps"].([]map[string]any)
	assert.Equal(t, "8", steps[1]["amount_usd"])
	assert.Equal(t, "7.6", steps[2]["amount_usd"])
	assert.Equal(t, "VIP1", price.Steps[1].Name)
	require.NoError(t, db.Model(&user).Updates(map[string]any{"vip_level": 2, "email": "me@other.edu"}).Error)
	next, err := RetailQuoteForUser(user.Id, "opus")
	require.NoError(t, err)
	require.Len(t, next.Steps, 2)
	assert.Equal(t, "VIP2", next.Steps[1].Name)
	assert.Equal(t, .06, next.Ratio)
	require.NoError(t, db.First(&user).Error)
	assert.Equal(t, "VIP1", user.Group)
	names, sources = CurrentRetailPricing().ActiveDiscounts(user)
	assert.Equal(t, []string{"VIP2"}, names)
	assert.Equal(t, map[string]string{"VIP2": "VIP"}, sources)
	p.Customers[user.Id] = RetailCustomer{Price: "default", Discounts: []string{"extra"}}
	save()
	next, err = RetailQuoteForUser(user.Id, "opus")
	require.NoError(t, err)
	assert.Equal(t, .42, next.Ratio)
	names, sources = CurrentRetailPricing().ActiveDiscounts(user)
	assert.Equal(t, []string{"VIP2", "extra"}, names)
	assert.Equal(t, map[string]string{"VIP2": "VIP", "extra": "manual"}, sources)
	guest, err := RetailQuoteForUser(0, "opus")
	require.NoError(t, err)
	assert.Equal(t, 1., guest.Ratio)
	p.Version = retailPricing.Load().Version
	p.Customers[user.Id] = RetailCustomer{Price: "sale", Discounts: []string{"VIP1"}}
	raw, err := common.Marshal(p)
	require.NoError(t, err)
	require.Error(t, UpdateOptionsBulk(map[string]string{RetailPricingOption: string(raw)}))
	for _, bad := range []string{
		`{"prices":[{"name":"default","global":1}],"discounts":[{"name":"bad","global":1.1}],"customers":{}}`,
		`{"prices":[{"name":"default","global":-1}],"discounts":[],"customers":{}}`,
		`{"prices":[{"name":"default","global":1}],"discounts":[],"customers":{"2":{"price":"unknown"}}}`,
	} {
		require.Error(t, UpdateOptionsBulk(map[string]string{RetailPricingOption: bad}))
	}
}

func TestRetailMigrationFreezesLegacyDefaultRoute(t *testing.T) {
	db := useModelDatabase(t, &User{}, &Option{})
	oldPolicy, oldMap := retailPricing.Load(), common.OptionMap
	oldGroup, oldSpecial := ratio_setting.GroupRatio2JSONString(), ratio_setting.GroupGroupRatio2JSONString()
	common.OptionMap = map[string]string{}
	t.Cleanup(func() {
		common.OptionMap = oldMap
		retailPricing.Store(oldPolicy)
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroup))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(oldSpecial))
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"VIP0":1,"student":0.8,"free":0}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"VIP1-student":{"student":0.65}}`))
	user := User{Username: "current", Group: "VIP1-student"}
	user.SetSetting(dto.UserSetting{PermissionGroups: new([]string{"opus"})})
	free := User{Username: "free", Group: "free", AffCode: "free"}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&free).Error)
	require.NoError(t, InitializeRetailPricing())
	quote, err := RetailQuoteForUser(user.Id, "opus")
	require.NoError(t, err)
	assert.Equal(t, .65, quote.Ratio)
	zero, err := RetailQuoteForUser(free.Id, "opus")
	require.NoError(t, err)
	assert.Zero(t, zero.Ratio)
	old := common.OptionMap[RetailPricingOption]
	require.NoError(t, db.Model(&user).Update("group", "VIP0").Error)
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"VIP0":1,"student":0.5}`))
	require.NoError(t, InitializeRetailPricing())
	assert.Equal(t, old, common.OptionMap[RetailPricingOption])
	again, err := RetailQuoteForUser(user.Id, "opus")
	require.NoError(t, err)
	assert.Equal(t, quote, again)
	require.NoError(t, db.First(&user).Error)
	require.NotNil(t, user.GetSetting().PermissionGroups)
	assert.Equal(t, []string{"opus"}, *user.GetSetting().PermissionGroups)
	require.Error(t, UpdateOption(RetailPricingOption, old))
	rules, err := common.Marshal(map[string]any{"version": 0, "prices": CurrentRetailPricing().Prices})
	require.NoError(t, err)
	require.NoError(t, UpdateOption(RetailPricingOption, string(rules)))
	require.Error(t, UpdateOption(RetailPricingOption, string(rules)))
	for _, bad := range []string{
		`{"version":1,"prices":[{"name":"default"}]}`,
		`{"version":1,"prices":[]}`,
		`{"version":1,"prices":[{"name":"default","global":1}],"discounts":[]}`,
		`{"version":1,"discounts":[],"customers":{}}`,
		`{"version":1,"discounts":null}`,
		`{"discounts":[]}`,
	} {
		assert.Error(t, UpdateOption(RetailPricingOption, bad), bad)
	}
	assert.Equal(t, int64(1), CurrentRetailPricing().Version)
	assert.Equal(t, "legacy-VIP1-student", CurrentRetailPricing().Customer(user.Id).Price)
}
