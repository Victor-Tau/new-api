package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelPricingSnapshotListsUsedBuiltinPrices(t *testing.T) {
	resetPricingEndpointTestTables(t)
	require.NoError(t, DB.AutoMigrate(&Option{}))
	clearPricing := func() {
		require.NoError(t, DB.Where(commonKeyCol+" IN ?", modelPricingOptionKeys).Delete(&Option{}).Error)
	}
	clearPricing()
	t.Cleanup(clearPricing)
	require.NoError(t, DB.Create(&Option{Key: "billing_setting.billing_mode", Value: `{"deepseek-v4-pro":"tiered_expr"}`}).Error)
	insertPricingEndpointAbility(t, 950, "gpt-image-2")
	require.NoError(t, DB.Create(&Ability{Group: "default", Model: "gpt-image-2.5-flare", ChannelId: 950, Enabled: false}).Error)

	full, err := GetModelPricingSnapshot(nil)
	require.NoError(t, err)
	listed := make(map[string]bool, len(full.Entries))
	for _, entry := range full.Entries {
		listed[entry.ModelName] = true
	}
	var modes, expressions, namedExpressions map[string]string
	require.NoError(t, common.UnmarshalJsonStr(full.Options["billing_setting.billing_mode"], &modes))
	require.NoError(t, common.UnmarshalJsonStr(full.Options["billing_setting.billing_expr"], &expressions))
	named, err := GetModelPricingSnapshot([]string{"deepseek-v4-pro"})
	require.NoError(t, err)
	require.NoError(t, common.UnmarshalJsonStr(named.Options["billing_setting.billing_expr"], &namedExpressions))
	for _, tc := range []struct {
		name   string
		listed bool
	}{
		{"deepseek-v4-pro", true},
		{"gpt-image-2", true},
		{"gpt-image-2.5-flare", false},
		{"gpt-6-astra", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			builtin, ok := billing_setting.GetBuiltinBillingExpr(tc.name)
			require.True(t, ok)
			assert.Equal(t, tc.listed, listed[tc.name])
			if tc.listed {
				assert.Equal(t, billing_setting.BillingModeTieredExpr, modes[tc.name])
				assert.Equal(t, builtin, expressions[tc.name])
			} else {
				assert.NotContains(t, modes, tc.name)
				assert.NotContains(t, expressions, tc.name)
			}
			assert.Equal(t, builtin, namedExpressions[tc.name])
		})
	}
}
