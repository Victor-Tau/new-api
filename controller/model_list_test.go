package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type listModelsResponse struct {
	Success bool               `json:"success"`
	Data    []dto.OpenAIModels `json:"data"`
	Object  string             `json:"object"`
}

type userModelsResponse struct {
	Success bool     `json:"success"`
	Data    []string `json:"data"`
}

func setupModelListControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	previousDB, previousLogDB, previousRedis := model.DB, model.LOG_DB, common.RedisEnabled
	model.DB, model.LOG_DB, common.RedisEnabled = db, db, false
	t.Cleanup(func() {
		model.DB, model.LOG_DB, common.RedisEnabled = previousDB, previousLogDB, previousRedis
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Channel{}, &model.Ability{}, &model.Model{}, &model.Vendor{}))
	return db
}

func withTieredBillingConfig(t *testing.T, modes map[string]string, exprs map[string]string) {
	t.Helper()

	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		if strings.HasPrefix(key, "billing_setting.") {
			saved[key] = value
		}
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
		model.InvalidatePricingCache()
	})

	modeBytes, err := common.Marshal(modes)
	require.NoError(t, err)
	exprBytes, err := common.Marshal(exprs)
	require.NoError(t, err)

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": string(modeBytes),
		"billing_setting.billing_expr": string(exprBytes),
	}))
	model.InvalidatePricingCache()
}

func withSelfUseModeDisabled(t *testing.T) {
	t.Helper()

	original := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = false
	t.Cleanup(func() {
		operation_setting.SelfUseModeEnabled = original
	})
}

func withSelfUseModeEnabled(t *testing.T) {
	t.Helper()

	original := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = true
	t.Cleanup(func() {
		operation_setting.SelfUseModeEnabled = original
	})
}

func decodeListModelsPayload(t *testing.T, recorder *httptest.ResponseRecorder) listModelsResponse {
	t.Helper()

	require.Equal(t, http.StatusOK, recorder.Code)
	var payload listModelsResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.True(t, payload.Success)
	require.Equal(t, "list", payload.Object)
	return payload
}

func decodeListModelsResponse(t *testing.T, recorder *httptest.ResponseRecorder) map[string]struct{} {
	t.Helper()

	payload := decodeListModelsPayload(t, recorder)
	ids := make(map[string]struct{}, len(payload.Data))
	for _, item := range payload.Data {
		ids[item.Id] = struct{}{}
	}
	return ids
}

func pricingByModelName(pricings []model.Pricing) map[string]model.Pricing {
	byName := make(map[string]model.Pricing, len(pricings))
	for _, pricing := range pricings {
		byName[pricing.ModelName] = pricing
	}
	return byName
}

func modelSquareData[T any](t *testing.T, handler gin.HandlerFunc, path, userGroup string) T {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, path, nil)
	if userGroup != "" {
		common.SetContextKey(ctx, constant.ContextKeyUserGroup, userGroup)
	}
	handler(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Success bool `json:"success"`
		Data    T    `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	return response.Data
}

func TestModelSquareGroupVisibility(t *testing.T) {
	originalGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})

	t.Run("postgres", func(t *testing.T) {
		db := modelManagementDB(t)
		withCatalogPrices(t, "shared", "private-only", "wildcard")
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Public"}`))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"internal":2}`))
		require.NoError(t, db.Create(&[]model.Ability{
			{Model: "shared", Group: "default", ChannelId: 1, Enabled: true},
			{Model: "shared", Group: "internal", ChannelId: 1, Enabled: true},
			{Model: "private-only", Group: "internal", ChannelId: 1, Enabled: true},
			{Model: "wildcard", Group: "all", ChannelId: 1, Enabled: true},
			{Model: "wildcard", Group: "internal", ChannelId: 1, Enabled: true},
		}).Error)
		model.InvalidatePricingCache()
		t.Cleanup(model.InvalidatePricingCache)

		guest := pricingByModelName(modelSquareData[[]model.Pricing](t, GetPricing, "/api/pricing", ""))
		assert.Equal(t, []string{"default"}, guest["shared"].EnableGroup)
		assert.Equal(t, []string{"all"}, guest["wildcard"].EnableGroup)
		assert.NotContains(t, guest, "private-only")
		member := pricingByModelName(modelSquareData[[]model.Pricing](t, GetPricing, "/api/pricing", "internal"))
		assert.ElementsMatch(t, []string{"default", "internal"}, member["shared"].EnableGroup)
		assert.Equal(t, []string{"internal"}, member["private-only"].EnableGroup)

		require.NoError(t, db.AutoMigrate(&model.PerfMetric{}))
		ts := time.Now().Add(-time.Hour).Unix()
		require.NoError(t, db.Create(&[]model.PerfMetric{
			{ModelName: "shared", Group: "default", BucketTs: ts, RequestCount: 1, SuccessCount: 1},
			{ModelName: "shared", Group: "internal", BucketTs: ts, RequestCount: 1},
			{ModelName: "private-only", Group: "internal", BucketTs: ts, RequestCount: 1},
		}).Error)
		const detailPath = "/api/perf-metrics?model=shared"
		const summaryPath = "/api/perf-metrics/summary?recent_model=private-only"
		detail := modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath, "")
		require.Len(t, detail.Groups, 1)
		assert.Equal(t, "default", detail.Groups[0].Group)
		denied := modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath+"&group=internal", "")
		assert.Empty(t, denied.Groups)
		summary := modelSquareData[perfmetrics.SummaryAllResult](t, GetPerfMetricsSummary, summaryPath, "")
		require.Len(t, summary.Models, 1)
		assert.Equal(t, "shared", summary.Models[0].ModelName)
		assert.Equal(t, 100.0, summary.Models[0].SuccessRate)
		assert.NotContains(t, summary.RecentSuccessSeries, "private-only")
		allowed := modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath+"&group=internal", "internal")
		require.Len(t, allowed.Groups, 1)
		assert.Equal(t, "internal", allowed.Groups[0].Group)

		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{}`))
		assert.Empty(t, modelSquareData[[]model.Pricing](t, GetPricing, "/api/pricing", ""))
		assert.Empty(t, modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath, "").Groups)
		assert.Empty(t, modelSquareData[perfmetrics.SummaryAllResult](t, GetPerfMetricsSummary, summaryPath, "").Models)
		dashboard := modelSquareData[perfmetrics.SummaryAllResult](t, GetDashboardPerfMetricsSummary, "/api/data/perf-metrics/summary", "")
		assert.Len(t, dashboard.Models, 2)
		require.NotNil(t, dashboard.Summary)
		assert.Equal(t, 33.33, dashboard.Summary.SuccessRate)
	})
}

func TestModelSquareOrderFollowsSavedSetting(t *testing.T) {
	originalGroups := setting.UserUsableGroups2JSONString()
	originalOrder := *operation_setting.GetModelSquareSetting()
	originalDataExport := common.DataExportEnabled
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalGroups))
		*operation_setting.GetModelSquareSetting() = originalOrder
		common.DataExportEnabled = originalDataExport
	})

	t.Run("postgres", func(t *testing.T) {
		db := modelManagementDB(t)
		withCatalogPrices(t, "alpha", "gamma", "vip-only")
		// The service caches usage across databases, so usage ordering is
		// covered in the service tests and the query is checked directly below.
		common.DataExportEnabled = false
		*operation_setting.GetModelSquareSetting() = operation_setting.ModelSquareSetting{SortMode: "manual", SortMetric: "tokens", SortDays: 7, SortModels: []string{}}
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Public"}`))
		vendor := model.Vendor{Name: "Acme", Icon: "Acme.Color"}
		require.NoError(t, db.Create(&vendor).Error)
		require.NoError(t, db.Create(&model.Model{ModelName: "vip-only", Icon: "Vip.Color", VendorID: vendor.Id, Status: 1}).Error)
		require.NoError(t, db.Create(&[]model.Ability{
			{Model: "alpha", Group: "default", ChannelId: 1, Enabled: true},
			{Model: "gamma", Group: "default", ChannelId: 1, Enabled: true},
			{Model: "vip-only", Group: "vip", ChannelId: 1, Enabled: true},
		}).Error)
		model.InvalidatePricingCache()
		t.Cleanup(model.InvalidatePricingCache)

		manual := []string{"gamma", "alpha"}
		for _, step := range []struct {
			key, value string
			rejected   bool
			want       []string
		}{
			{want: []string{}},
			{key: "model_square_setting.sort_models", value: `["gamma","vip-only","alpha","gamma"]`, want: manual},
			{key: "model_square_setting.sort_mode", value: "random", rejected: true, want: manual},
			{key: "model_square_setting.sort_metric", value: "cost", rejected: true, want: manual},
			{key: "model_square_setting.sort_days", value: "3", rejected: true, want: manual},
			{key: "model_square_setting.sort_models", value: `"gamma"`, rejected: true, want: manual},
		} {
			if step.key != "" {
				err := model.UpdateOption(step.key, step.value)
				if step.rejected {
					require.Error(t, err, step.key)
				} else {
					require.NoError(t, err, step.key)
				}
			}
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/api/pricing", nil)
			GetPricing(ctx)
			require.Equal(t, http.StatusOK, recorder.Code)
			var response struct {
				ModelOrder map[string][]string `json:"model_order"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.Equal(t, map[string][]string{"recommended": step.want, "requests": {}, "tokens": {}}, response.ModelOrder, step.key)
		}

		// The admin preview offers the models of every group.
		assert.ElementsMatch(t, []modelSquareUsage{
			{ModelName: "alpha"},
			{ModelName: "gamma"},
			{ModelName: "vip-only", Icon: "Vip.Color", VendorName: "Acme", VendorIcon: "Acme.Color"},
		}, modelSquareData[[]modelSquareUsage](t, GetModelSquareUsage, "/api/models/square_usage?days=7", ""))

		require.NoError(t, db.AutoMigrate(&model.QuotaData{}))
		now := time.Now().Unix()
		require.NoError(t, db.Create(&[]model.QuotaData{
			{UserID: 1, Username: "a", ModelName: "alpha", CreatedAt: now - 3600, Count: 3, TokenUsed: 100},
			{UserID: 2, Username: "b", ModelName: "alpha", CreatedAt: now - 7200, Count: 2},
			{UserID: 1, Username: "a", ModelName: "vip-only", CreatedAt: now - 3600, Count: 1},
			{UserID: 1, Username: "a", ModelName: "gamma", CreatedAt: now - 8*24*3600, Count: 9, TokenUsed: 900},
			{UserID: 1, Username: "a", ModelName: "", CreatedAt: now - 3600, Count: 4, TokenUsed: 40},
		}).Error)
		totals, err := model.GetModelUsageTotals(now-7*24*3600, now)
		require.NoError(t, err)
		assert.ElementsMatch(t, []model.ModelUsageTotal{
			{ModelName: "alpha", Requests: 5, Tokens: 100},
			{ModelName: "vip-only", Requests: 1},
		}, totals)
	})
}

func decodeUserModelsResponse(t *testing.T, recorder *httptest.ResponseRecorder) []string {
	t.Helper()

	require.Equal(t, http.StatusOK, recorder.Code)
	var payload userModelsResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.True(t, payload.Success)
	return payload.Data
}

func TestGetUserModelsFiltersByRequestedGroup(t *testing.T) {
	withCatalogPrices(t, "zz-default-only-model", "zz-disabled-model")
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&model.User{
		Id:       1002,
		Username: "playground-model-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "zz-default-only-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-disabled-model", ChannelId: 1, Enabled: false},
	}).Error)

	defaultRecorder := httptest.NewRecorder()
	defaultContext, _ := gin.CreateTestContext(defaultRecorder)
	defaultContext.Request = httptest.NewRequest(http.MethodGet, "/api/user/models?group=default", nil)
	defaultContext.Set("id", 1002)

	GetUserModels(defaultContext)

	defaultModels := decodeUserModelsResponse(t, defaultRecorder)
	require.ElementsMatch(t, []string{"zz-default-only-model"}, defaultModels)

	vipRecorder := httptest.NewRecorder()
	vipContext, _ := gin.CreateTestContext(vipRecorder)
	vipContext.Request = httptest.NewRequest(http.MethodGet, "/api/user/models?group=vip", nil)
	vipContext.Set("id", 1002)

	GetUserModels(vipContext)

	require.Empty(t, decodeUserModelsResponse(t, vipRecorder))
}

func TestGetUserModelsExpandsAutoGroupsInConfiguredOrder(t *testing.T) {
	withCatalogPrices(t, "zz-vip-model", "zz-shared-model", "zz-default-model", "zz-unavailable-model")
	originalRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1,"unavailable":1}`))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios)) })
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalSpecialGroups := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup.ReadAll()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		specialGroups := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
		specialGroups.Clear()
		specialGroups.AddAll(originalSpecialGroups)
	})

	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["vip","default","unavailable"]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"auto":"自动分组","default":"默认分组","unavailable":"不可用分组"}`))
	specialGroups := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	specialGroups.Clear()
	specialGroups.Set("default", map[string]string{
		"+:vip":         "VIP 分组",
		"-:unavailable": "",
	})

	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&model.User{
		Id:       1003,
		Username: "playground-auto-model-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "vip", Model: "zz-vip-model", ChannelId: 1, Enabled: true},
		{Group: "vip", Model: "zz-shared-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-default-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-shared-model", ChannelId: 2, Enabled: true},
		{Group: "unavailable", Model: "zz-unavailable-model", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodGet, "/api/user/models?group=auto", nil)
	context.Set("id", 1003)

	GetUserModels(context)

	models := decodeUserModelsResponse(t, recorder)
	require.Len(t, models, 3)
	assert.ElementsMatch(t, []string{"zz-vip-model", "zz-shared-model"}, models[:2])
	assert.Equal(t, "zz-default-model", models[2])
}

func TestListModelsIncludesTieredBillingModel(t *testing.T) {
	withSelfUseModeDisabled(t)
	withTieredBillingConfig(t, map[string]string{
		"zz-tiered-visible-model":      "tiered_expr",
		"zz-tiered-empty-expr-model":   "tiered_expr",
		"zz-tiered-missing-expr-model": "tiered_expr",
	}, map[string]string{
		"zz-tiered-visible-model":    `tier("base", p * 1 + c * 2)`,
		"zz-tiered-empty-expr-model": "   ",
	})

	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&model.User{
		Id:       1001,
		Username: "model-list-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "zz-tiered-visible-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-tiered-empty-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-tiered-missing-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-unpriced-model", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	ctx.Set("id", 1001)

	ListModels(ctx, constant.ChannelTypeOpenAI)

	ids := decodeListModelsResponse(t, recorder)
	require.Contains(t, ids, "zz-tiered-visible-model")
	require.NotContains(t, ids, "zz-tiered-empty-expr-model")
	require.NotContains(t, ids, "zz-tiered-missing-expr-model")
	require.NotContains(t, ids, "zz-unpriced-model")

	pricingByName := pricingByModelName(model.GetPricing())
	visiblePricing, ok := pricingByName["zz-tiered-visible-model"]
	require.True(t, ok)
	require.Equal(t, "tiered_expr", visiblePricing.BillingMode)
	require.NotEmpty(t, visiblePricing.BillingExpr)

	emptyExprPricing, ok := pricingByName["zz-tiered-empty-expr-model"]
	require.True(t, ok)
	require.Empty(t, emptyExprPricing.BillingMode)
	require.Empty(t, emptyExprPricing.BillingExpr)

	missingExprPricing, ok := pricingByName["zz-tiered-missing-expr-model"]
	require.True(t, ok)
	require.Empty(t, missingExprPricing.BillingMode)
	require.Empty(t, missingExprPricing.BillingExpr)
}

func TestListModelsUsesAdvancedCustomEndpointTypesFromPricingCache(t *testing.T) {
	withCatalogPrices(t, "gemini-3.5-flash")
	withSelfUseModeEnabled(t)
	db := setupModelListControllerTestDB(t)

	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() {
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		model.InvalidatePricingCache()
	})

	require.NoError(t, db.Create(&model.User{
		Id:       1003,
		Username: "advanced-custom-model-list-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)

	channel := &model.Channel{
		Id:     701,
		Type:   constant.ChannelTypeAdvancedCustom,
		Key:    "advanced-custom-key",
		Status: common.ChannelStatusEnabled,
		Name:   "advanced-custom-channel",
		Group:  "default",
		Models: "gemini-3.5-flash",
	}
	channel.SetOtherSettings(dto.ChannelOtherSettings{
		AdvancedCustom: &dto.AdvancedCustomConfig{
			Routes: []dto.AdvancedCustomRoute{
				{
					IncomingPath: "/v1/chat/completions",
					UpstreamPath: "/v1/chat/completions",
				},
				{
					IncomingPath: "/v1/responses",
					UpstreamPath: "/v1beta/models/{model}:generateContent",
					Converter:    "openai_responses_to_gemini_generate_content",
					Models:       []string{"re:^gemini-"},
				},
			},
		},
	})
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     "default",
		Model:     "gemini-3.5-flash",
		ChannelId: 701,
		Enabled:   true,
	}).Error)

	model.InitChannelCache()
	model.GetPricing()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	ctx.Set("id", 1003)

	ListModels(ctx, constant.ChannelTypeOpenAI)

	payload := decodeListModelsPayload(t, recorder)
	require.Len(t, payload.Data, 1)
	require.Equal(t, "gemini-3.5-flash", payload.Data[0].Id)
	require.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
	}, payload.Data[0].SupportedEndpointTypes)
}

func TestListModelsTokenLimitIncludesTieredBillingModel(t *testing.T) {
	withSelfUseModeDisabled(t)
	withTieredBillingConfig(t, map[string]string{
		"zz-token-tiered-visible-model":      "tiered_expr",
		"zz-token-tiered-empty-expr-model":   "tiered_expr",
		"zz-token-tiered-missing-expr-model": "tiered_expr",
	}, map[string]string{
		"zz-token-tiered-visible-model":    `tier("base", p * 1 + c * 2)`,
		"zz-token-tiered-empty-expr-model": "",
	})
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "zz-token-tiered-visible-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-token-tiered-empty-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-token-tiered-missing-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-token-unpriced-model", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimit, map[string]bool{
		"zz-token-tiered-visible-model":      true,
		"zz-token-tiered-empty-expr-model":   true,
		"zz-token-tiered-missing-expr-model": true,
		"zz-token-unpriced-model":            true,
	})

	ListModels(ctx, constant.ChannelTypeOpenAI)

	ids := decodeListModelsResponse(t, recorder)
	require.Contains(t, ids, "zz-token-tiered-visible-model")
	require.NotContains(t, ids, "zz-token-tiered-empty-expr-model")
	require.NotContains(t, ids, "zz-token-tiered-missing-expr-model")
	require.NotContains(t, ids, "zz-token-unpriced-model")
}

func TestListModelsTokenLimitUsesResolvedCustomAutoGroups(t *testing.T) {
	withCatalogPrices(t, "zz-vip-allowed", "zz-vip-denied", "zz-default-outside-snapshot")
	withSelfUseModeEnabled(t)
	originalMax := setting.GetMaxTokenAutoGroups()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("5"))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(fmt.Sprintf("%d", originalMax)))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})

	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "vip", Model: "zz-vip-allowed", ChannelId: 1, Enabled: true},
		{Group: "vip", Model: "zz-vip-denied", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-default-outside-snapshot", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenGroup, "auto")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip"})
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimit, map[string]bool{
		"zz-vip-allowed":              true,
		"zz-default-outside-snapshot": true,
		"zz-not-enabled":              true,
	})

	ListModels(ctx, constant.ChannelTypeOpenAI)
	ids := decodeListModelsResponse(t, recorder)
	require.Equal(t, map[string]struct{}{"zz-vip-allowed": {}}, ids)

	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default"}`))
	emptyRecorder := httptest.NewRecorder()
	emptyCtx, _ := gin.CreateTestContext(emptyRecorder)
	emptyCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	common.SetContextKey(emptyCtx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenGroup, "auto")
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenAutoGroups, []string{"vip"})
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenModelLimit, map[string]bool{"zz-vip-allowed": true})

	require.NotPanics(t, func() {
		ListModels(emptyCtx, constant.ChannelTypeAnthropic)
	})
	var anthropicResponse struct {
		Data    []dto.AnthropicModel `json:"data"`
		FirstID string               `json:"first_id"`
		LastID  string               `json:"last_id"`
	}
	require.NoError(t, common.Unmarshal(emptyRecorder.Body.Bytes(), &anthropicResponse))
	require.Empty(t, anthropicResponse.Data)
	require.Empty(t, anthropicResponse.FirstID)
	require.Empty(t, anthropicResponse.LastID)
}

func TestListCodexModelsReturnsOnlyAuthorizedChannelModels(t *testing.T) {
	require.NoError(t, i18n.Init())
	t.Run("postgres", func(t *testing.T) {
		db := modelManagementDB(t)
		withCatalogPrices(t, "gpt-5.6-sol", "gpt-6.2-sol", "internal-model", "unlisted-model", "disabled-model", "chat-only-model")
		withSelfUseModeEnabled(t)
		require.NoError(t, db.AutoMigrate(&model.Token{}))

		user := &model.User{Username: "codex-user", Password: "test-password", Group: "default", Status: common.UserStatusEnabled}
		require.NoError(t, db.Create(user).Error)
		require.NoError(t, db.Create(&[]model.Token{
			{UserId: user.Id, Key: "codexfull", UnlimitedQuota: true},
			{UserId: user.Id, Key: "codexlimited", UnlimitedQuota: true, ModelLimitsEnabled: true, ModelLimits: "gpt-5.6-sol,internal-model,unlisted-model"},
			{UserId: user.Id, Key: "codexempty", UnlimitedQuota: true, ModelLimitsEnabled: true, ModelLimits: "not-configured"},
		}).Error)

		upstreamModels := make([]common.RawMessage, 0, 12)
		for _, slug := range []string{
			"gpt-6.2-sol", "unlisted-model", "internal-model", "disabled-model", "chat-only-model",
			"unused-1", "unused-2", "unused-3", "unused-4", "unused-5", "unused-6", "unused-7",
		} {
			name := slug
			if slug == "gpt-6.2-sol" {
				name = "GPT-6.2-Sol"
			}
			entry := fmt.Appendf(nil, `{
					"slug":%q,"display_name":%q,"visibility":"list","shell_type":"unified_exec",
					"supported_in_api":true,"priority":0,"support_verbosity":false,
					"supported_reasoning_levels":[{"effort":"high","description":"High"}],
					"truncation_policy":{"mode":"tokens","limit":10000},"experimental_supported_tools":[],
					"base_instructions":"You are an assistant.","future_metadata":{"value":9007199254740993}
				}`, slug, name)
			upstreamModels = append(upstreamModels, common.RawMessage(entry))
		}
		body, err := common.Marshal(gin.H{"models": upstreamModels})
		require.NoError(t, err)

		var upstreamCalls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			assert.Equal(t, "Bearer channel-secret", r.Header.Get("Authorization"))
			assert.Equal(t, "0.174.0", r.URL.Query().Get("client_version"))
			assert.Empty(t, r.URL.Query().Get("untrusted"))
			switch r.URL.Path {
			case "/v1/models":
				_, _ = w.Write(body)
			case "/wrong-format":
				_, _ = w.Write([]byte(`{"data":[{"id":"channel-secret"}]}`))
			default:
				t.Errorf("unexpected upstream path %q", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer upstream.Close()
		for _, item := range []struct {
			group, models, path, responseRoute string
			status                             int
		}{
			{"default", "gpt-5.6-sol,gpt-6.2-sol", "/v1/models", "/v1/responses", common.ChannelStatusEnabled},
			{"internal", "internal-model", "/internal", "/v1/responses", common.ChannelStatusEnabled},
			{"default", "disabled-model", "/disabled", "/v1/responses", common.ChannelStatusManuallyDisabled},
			{"default", "chat-only-model", "/chat-only", "/v1/chat/completions", common.ChannelStatusEnabled},
		} {
			channel := &model.Channel{
				Type: constant.ChannelTypeAdvancedCustom, Status: item.status, Name: item.models, Group: item.group,
				Models: item.models, BaseURL: &upstream.URL, Key: "channel-secret",
				ModelMapping: common.GetPointer(`{"gpt-5.6-sol":"gpt-6.2-sol"}`),
			}
			channel.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{
				Routes: []dto.AdvancedCustomRoute{
					{IncomingPath: dto.AdvancedCustomCodexModelsPath, UpstreamPath: item.path},
					{IncomingPath: item.responseRoute, UpstreamPath: item.responseRoute},
				},
			}})
			require.NoError(t, db.Create(channel).Error)
			require.NoError(t, channel.AddAbilities(nil))
		}

		engine := gin.New()
		engine.GET(dto.AdvancedCustomCodexModelsPath, middleware.TokenAuth(), ListCodexModels)
		for _, tc := range []struct {
			token string
			code  int
			slugs []string
			calls int32
		}{
			{"", http.StatusUnauthorized, nil, 0},
			{"codexempty", http.StatusOK, []string{}, 0},
			{"codexfull", http.StatusOK, []string{"gpt-5.6-sol", "gpt-6.2-sol"}, 1},
			{"codexlimited", http.StatusOK, []string{"gpt-5.6-sol"}, 1},
		} {
			req := httptest.NewRequest(http.MethodGet, dto.AdvancedCustomCodexModelsPath+"?client_version=0.174.0&untrusted=ignored", nil)
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer sk-"+tc.token)
			}
			w := httptest.NewRecorder()
			upstreamCalls.Store(0)
			engine.ServeHTTP(w, req)
			require.Equal(t, tc.code, w.Code, w.Body.String())
			assert.Equal(t, tc.calls, upstreamCalls.Load())
			if tc.code != http.StatusOK {
				continue
			}
			assert.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
			var catalog struct {
				Models []struct {
					Slug     string            `json:"slug"`
					Name     string            `json:"display_name"`
					Metadata common.RawMessage `json:"future_metadata"`
				} `json:"models"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &catalog))
			require.NotNil(t, catalog.Models)
			slugs := make([]string, 0, len(catalog.Models))
			for _, entry := range catalog.Models {
				slugs = append(slugs, entry.Slug)
				assert.Contains(t, string(entry.Metadata), "9007199254740993")
				switch entry.Slug {
				case "gpt-5.6-sol":
					assert.Equal(t, "GPT-5.6-Sol", entry.Name)
				case "gpt-6.2-sol":
					assert.Equal(t, "GPT-6.2-Sol", entry.Name)
				}
			}
			assert.Equal(t, tc.slugs, slugs)
		}

		var channel model.Channel
		require.NoError(t, db.Where("name = ?", "gpt-5.6-sol,gpt-6.2-sol").First(&channel).Error)
		for _, rules := range []dto.ChannelSettings{
			{RequestTypes: []string{"sse"}},
			{UAFilterMode: "denylist", UAKeywords: []string{"desktop"}},
		} {
			channel.SetSetting(rules)
			require.NoError(t, db.Save(&channel).Error)
			req := httptest.NewRequest(http.MethodGet, dto.AdvancedCustomCodexModelsPath+"?client_version=0.174.0", nil)
			req.Header.Set("Authorization", "Bearer sk-codexfull")
			req.Header.Set("User-Agent", "Desktop/2")
			w := httptest.NewRecorder()
			upstreamCalls.Store(0)
			engine.ServeHTTP(w, req)
			assert.Equal(t, http.StatusOK, w.Code)
			assert.Zero(t, upstreamCalls.Load())
		}
		channel.Setting = nil
		other := channel.GetOtherSettings()
		other.AdvancedCustom.Routes[0].UpstreamPath = "/wrong-format"
		channel.SetOtherSettings(other)
		require.NoError(t, db.Save(&channel).Error)
		req := httptest.NewRequest(http.MethodGet, dto.AdvancedCustomCodexModelsPath+"?client_version=0.174.0", nil)
		req.Header.Set("Authorization", "Bearer sk-codexfull")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		assert.Equal(t, http.StatusBadGateway, w.Code)
		assert.NotContains(t, w.Body.String(), "channel-secret")

		other.AdvancedCustom.Routes[0].UpstreamPath = "/v1/models"
		channel.SetOtherSettings(other)
		channel.ModelMapping = common.GetPointer(`{"gpt-5.6-sol":"gpt-6.2-sol","gpt-6.2-sol":"gpt-5.6-sol"}`)
		require.NoError(t, db.Save(&channel).Error)
		w = httptest.NewRecorder()
		upstreamCalls.Store(0)
		engine.ServeHTTP(w, req)
		assert.Equal(t, http.StatusBadGateway, w.Code)
		assert.Zero(t, upstreamCalls.Load())
	})
}

func TestSetupLoginDoesNotTouchPasswordWhenPasswordFieldOmitted(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.AuditLog{}, &model.UserSession{}, &model.TwoFA{}, &model.PasskeyCredential{}))

	hashedPassword, err := common.Password2Hash("CurrentPassword123")
	require.NoError(t, err)
	user := &model.User{
		Username: "twofa-user",
		Password: hashedPassword,
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
	}
	require.NoError(t, db.Create(user).Error)

	router := gin.New()
	router.GET("/", func(c *gin.Context) {
		setupLogin(&model.User{
			Id:          user.Id,
			AuthVersion: user.AuthVersion,
			Username:    user.Username,
			Role:        user.Role,
			Status:      user.Status,
			Group:       user.Group,
		}, nil, c)
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	var stored model.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.Equal(t, hashedPassword, stored.Password)
}

func withCatalogPrices(t *testing.T, names ...string) {
	t.Helper()
	old := ratio_setting.ModelPrice2JSONString()
	prices := ratio_setting.GetModelPriceCopy()
	for _, name := range names {
		prices[name] = 0
	}
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(common.GetJsonString(prices)))
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(old))
		model.InvalidatePricingCache()
	})
}

func TestCatalogAndDetailRequirePriceAndKeyScope(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	withSelfUseModeEnabled(t)
	withCatalogPrices(t, "opus", "fable")
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "claude_opus", Model: "opus", ChannelId: 1, Enabled: true},
		{Group: "claude_opus", Model: "unpriced", ChannelId: 1, Enabled: true},
		{Group: "claude_fable", Model: "fable", ChannelId: 2, Enabled: true},
	}).Error)
	for _, name := range []string{"opus", "fable", "unpriced", "gpt-4"} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/v1/models/"+name, nil)
		c.Params = gin.Params{{Key: "model", Value: name}}
		common.SetContextKey(c, constant.ContextKeyTokenGroup, "claude_opus")
		RetrieveModel(c, constant.ChannelTypeOpenAI)
		if name == "opus" {
			require.Equal(t, 200, w.Code)
			assert.Contains(t, w.Body.String(), `"id":"opus"`)
		} else {
			assert.Equal(t, 404, w.Code, name)
		}
	}
}

func TestRetailCatalogEndpointsFollowSelectedGroups(t *testing.T) {
	// A test process may select only one domain.
	if os.Getenv("TEST_RETAIL_ENDPOINTS") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRetailCatalogEndpointsFollowSelectedGroups$")
		cmd.Env = append(os.Environ(), "TEST_RETAIL_ENDPOINTS=1")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return
	}
	domain.Set(domain.Retail)
	db := setupModelListControllerTestDB(t)
	const name = "shared-model"
	withCatalogPrices(t, name)
	common.MemoryCacheEnabled = false
	require.NoError(t, db.Create(&model.Model{ModelName: name, Status: 1, Endpoints: `{"custom":"/unauthorized"}`}).Error)
	for _, route := range []struct{ group, path string }{{"A", "/v1/chat/completions"}, {"B", "/v1/responses"}, {"C", "/v1/chat/completions"}} {
		channel := model.Channel{Group: route.group, Models: name, Type: constant.ChannelTypeAdvancedCustom, Status: common.ChannelStatusEnabled, Name: route.group}
		channel.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: route.path, UpstreamPath: route.path}}}})
		require.NoError(t, db.Create(&channel).Error)
		require.NoError(t, db.Create(&model.Ability{Group: route.group, Model: name, ChannelId: channel.Id, Enabled: true}).Error)
	}
	model.InvalidatePricingCache()
	// Start with the API before anyone opens the UI. Repeated switches must not
	// splice a shared slice or carry over another reader's endpoints.
	for _, tc := range []struct {
		code string
		want constant.EndpointType
	}{{"A", constant.EndpointTypeOpenAI}, {"B", constant.EndpointTypeOpenAIResponse}, {"A", constant.EndpointTypeOpenAI}} {
		for _, detail := range []bool{false, true} {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			common.SetContextKey(c, constant.ContextKeyTokenGroup, tc.code)
			var response dto.OpenAIModels
			if detail {
				c.Params = gin.Params{{Key: "model", Value: name}}
				RetrieveModel(c, constant.ChannelTypeOpenAI)
				require.Equal(t, http.StatusOK, w.Code)
				require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
			} else {
				ListModels(c, constant.ChannelTypeOpenAI)
				list := decodeListModelsPayload(t, w)
				require.Len(t, list.Data, 1)
				response = list.Data[0]
			}
			assert.Equal(t, name, response.Id)
			assert.Equal(t, []constant.EndpointType{tc.want}, response.SupportedEndpointTypes)
		}
		view := filterPricingByUsableGroups(model.GetPricing(), map[string]string{tc.code: tc.code})
		require.Len(t, view, 1)
		assert.Equal(t, []constant.EndpointType{tc.want}, view[0].SupportedEndpointTypes)
	}
	all := filterPricingByUsableGroups(model.GetPricing(), map[string]string{"A": "A", "B": "B", "C": "C"})
	require.Len(t, all, 1)
	assert.ElementsMatch(t, []constant.EndpointType{constant.EndpointTypeOpenAI, constant.EndpointTypeOpenAIResponse}, all[0].SupportedEndpointTypes)
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIResponse, constant.EndpointTypeOpenAI}, model.GetModelSupportEndpointTypes(name, "B", "C", "A"))
	assert.Empty(t, model.GetModelSupportEndpointTypes(name))
	assert.Empty(t, model.GetModelSupportEndpointTypes(name, "revoked"))
	require.NoError(t, db.Model(&model.Channel{}).Where("name = ?", "B").Update("status", common.ChannelStatusManuallyDisabled).Error)
	model.InvalidatePricingCache()
	assert.Empty(t, model.GetModelSupportEndpointTypes(name, "B"))
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, model.GetModelSupportEndpointTypes(name, "A", "B"))

}
