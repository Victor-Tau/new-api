package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"math"
	"testing"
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
