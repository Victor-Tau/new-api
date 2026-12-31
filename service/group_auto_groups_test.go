package service

import (
	"fmt"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func configureRequestAutoGroupsTest(t *testing.T) {
	t.Helper()
	originalMax := setting.GetMaxTokenAutoGroups()
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("2"))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["vip","default","svip"]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP","svip":"SVIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1,"svip":1}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(fmt.Sprintf("%d", originalMax)))
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})
}

func newRequestAutoGroupsContext() *gin.Context {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	return ctx
}

func TestGetRequestAutoGroupsInheritedListIsNotLimited(t *testing.T) {
	configureRequestAutoGroupsTest(t)
	ctx := newRequestAutoGroupsContext()

	groups := GetRequestAutoGroups(ctx, "default")

	assert.Equal(t, []string{"vip", "default", "svip"}, groups)
}

func TestGetRequestAutoGroupsFiltersBeforeApplyingCurrentLimit(t *testing.T) {
	configureRequestAutoGroupsTest(t)
	ctx := newRequestAutoGroupsContext()
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"revoked", "vip", "default", "svip"})
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`[]`))

	groups := GetRequestAutoGroups(ctx, "default")

	assert.Equal(t, []string{"vip", "default"}, groups)
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("1"))
	assert.Equal(t, []string{"vip"}, GetRequestAutoGroups(ctx, "default"))
}

func TestGetRequestAutoGroupsDoesNotFallBackAfterPermissionChange(t *testing.T) {
	configureRequestAutoGroupsTest(t)
	ctx := newRequestAutoGroupsContext()
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip"})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default"}`))

	groups := GetRequestAutoGroups(ctx, "default")

	assert.Empty(t, groups)
}

func TestRetailPermissionGrantIntersection(t *testing.T) {
	configureRequestAutoGroupsTest(t)
	snapshot := &publication.Snapshot{Catalog: &model.PermissionCatalog{}, Groups: []model.ModelGroupSpec{
		{ModelGroup: model.ModelGroup{Code: "claude_opus", Enabled: true}, GroupScope: model.GroupScope{Public: true}},
		{ModelGroup: model.ModelGroup{Code: "claude_fable", Enabled: true}},
		{ModelGroup: model.ModelGroup{Code: "disabled"}, GroupScope: model.GroupScope{Public: true}},
	}}
	selected := []string{"claude_opus", "claude_fable"}
	guest := resolveRetailAccess(snapshot, 0, "vip", &selected, nil)
	assert.Equal(t, selected[:1], guest.Order)
	for _, grants := range [][]string{selected[:1], selected, {}} {
		access := resolveRetailAccess(snapshot, 1, "vip", &grants, nil)
		assert.Equal(t, grants, access.Select(selected))
		assert.Equal(t, grants, access.Order)
		assert.Equal(t, len(grants) > 0, access.Allows("auto"))
		assert.False(t, access.Allows("vip"))
		assert.False(t, access.Allows("disabled"))
	}
	assert.Empty(t, resolveRetailAccess(snapshot, 1, "vip", nil, nil).Groups)
}

func TestFreezeLegacyPermissionsOnce(t *testing.T) {
	configureRequestAutoGroupsTest(t)
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	users := []model.User{
		{Username: "original", Group: "vip", Setting: `{"email_group":"school","extra":9007199254740993}`},
		{Username: "revoked", Group: "svip", Setting: `{"permission_groups":[]}`},
	}
	require.NoError(t, db.Omit("AffCode").Create(&users).Error)
	require.NoError(t, FreezeLegacyPermissions(db))
	require.NoError(t, db.Model(&model.User{}).Where("id=?", users[0].Id).Update("group", "svip").Error)
	require.NoError(t, FreezeLegacyPermissions(db))
	require.NoError(t, db.Order("id").Find(&users).Error)
	require.Len(t, users, 2)
	frozen := users[0].GetSetting().LegacyPermissions
	require.NotNil(t, frozen)
	assert.Equal(t, "vip", frozen.Default)
	assert.Contains(t, users[0].Setting, "9007199254740993")
	assert.Equal(t, "school", users[0].GetSetting().EmailGroup)
	s := &publication.Snapshot{Catalog: &model.PermissionCatalog{}, Groups: []model.ModelGroupSpec{{ModelGroup: model.ModelGroup{Code: "svip", Enabled: true}}}}
	access := resolveRetailAccess(s, users[0].Id, users[0].Group, nil, frozen)
	assert.Equal(t, "vip", access.Default)
	assert.Equal(t, []string{"vip", "default"}, access.Order)
	assert.False(t, access.Allows("svip"))
	assert.Nil(t, users[1].GetSetting().LegacyPermissions)
	assert.NotNil(t, users[1].GetSetting().PermissionGroups)
}

func TestRetailPermissionFiltersMatchAppliedAccess(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	rows := []model.User{
		{Username: "new", Setting: `{"permission_groups":[],"permission_preferences":{}}`},
		{Username: "unreviewed", Setting: `{"permission_groups":[]}`},
		{Username: "closed", Setting: `{"permission_groups":[],"permission_preferences":{"closed":true}}`},
		{Username: "explicit", Setting: `{"permission_groups":["A"]}`},
		{Username: "both", Setting: `{"permission_groups":["B"]}`},
		{Username: "excluded", Setting: `{"permission_groups":["B"],"permission_preferences":{"excluded":["A"]}}`},
		{Username: "restored", Setting: `{"permission_groups":[],"permission_preferences":{"closed":true,"inherited":["A"]}}`},
	}
	require.NoError(t, db.Omit("AffCode").Create(&rows).Error)
	s := &publication.Snapshot{Catalog: &model.PermissionCatalog{}, Groups: []model.ModelGroupSpec{
		{ModelGroup: model.ModelGroup{Code: "A", Name: "Auto A", Enabled: true}, GroupScope: model.GroupScope{RetailDefault: true}},
		{ModelGroup: model.ModelGroup{Code: "B", Name: "B", Enabled: true}, GroupScope: model.GroupScope{Public: true}},
	}}
	legacy := model.User{Username: "frozen", AccountType: model.AccountPersonal, Setting: `{"legacy_permissions":{"groups":["auto","B"]},"permission_preferences":{"closed":true}}`}
	require.NoError(t, db.Omit("AffCode").Create(&legacy).Error)
	codes, err := LegacyRetailFilters(db, s)
	require.NoError(t, err)
	assert.Equal(t, []string{"auto"}, codes)
	assert.Equal(t, []string{"B"}, RetailAccessForUser(s, 0, "", rows[0].GetSetting()).Order)
	for i, scenario := range []struct {
		enabled, open bool
		names         []string
	}{
		{true, true, []string{"new", "explicit", "both", "restored"}},
		{true, false, []string{"explicit"}},
		{false, true, []string{}},
		{true, true, []string{"new", "explicit", "both", "restored"}},
	} {
		s.Groups[0].Enabled = scenario.enabled
		s.Groups[0].RetailDefault = scenario.open
		var names []string
		require.NoError(t, FilterRetailPermission(db.Model(&model.User{}), s, "A").Pluck("username", &names).Error)
		assert.ElementsMatch(t, scenario.names, names, i)
		for _, user := range rows {
			access := RetailAccessForUser(s, user.Id, user.Group, user.GetSetting())
			assert.Equal(t, slices.Contains(scenario.names, user.Username), access.Allows("A"), user.Username)
			if user.Username == "both" {
				assert.Equal(t, []string{"B"}, access.Select([]string{"B"}))
				assert.Contains(t, access.Models(map[string][]string{"A": {"shared", "a"}, "B": {"shared"}}), "shared")
			}
		}
	}
}
