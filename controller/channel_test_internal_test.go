package controller

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	"github.com/QuantumNous/new-api/internal/cprtransfer/testprofile"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelTagPagination(t *testing.T) {
	db := modelManagementDB(t)
	channels := []model.Channel{
		{Id: 1, Tag: new("b"), Name: "hit-b", Models: "target", Group: "vip", Type: 1},
		{Id: 2, Tag: new("a"), Name: "hit-a", Models: "target", Group: "default,vip", Type: 1},
		{Id: 3, Tag: new("a"), Name: "sibling", Models: "other", Group: "vip", Type: 1},
		{Id: 4, Tag: new("a"), Name: "another type", Group: "vip", Type: 2},
		{Id: 5, Tag: new("a"), Name: "another group", Group: "default", Type: 1},
		{Id: 6, Tag: new("0-disabled"), Name: "hit-disabled", Models: "target", Group: "vip", Type: 1, Status: common.ChannelStatusAutoDisabled},
		{Id: 7, Tag: new("0-other"), Name: "hit-other", Models: "target", Group: "vip", Type: 2},
		{Id: 8, Tag: new("c"), Name: "hit-c", Models: "other", Group: "vip", Type: 1},
		{Id: 9, Tag: new(""), Name: "hit-empty", Models: "target", Group: "vip", Type: 1},
		{Id: 10, Name: "hit-untagged", Models: "target", Group: "vip", Type: 1},
	}
	require.NoError(t, db.Create(&channels).Error)

	const filters = "group=vip&status=enabled&type=1&sort_by=id"
	const search = "/api/channel/search?keyword=hit&model=target&" + filters
	const tags = search + "&tag_mode=true&page_size=1"
	tagCounts := map[int]int{1: 3, 2: 2}
	for _, tc := range []struct {
		name    string
		handler gin.HandlerFunc
		path    string
		total   int
		ids     []int
		counts  map[int]int
	}{
		{"list", GetAllChannels, "/api/channel/?" + filters + "&tag_mode=true&page_size=1", 3, []int{3, 2}, map[int]int{1: 6, 2: 2}},
		{"first tag", SearchChannels, tags + "&p=1", 2, []int{3, 2}, tagCounts},
		{"second tag", SearchChannels, tags + "&p=2", 2, []int{1}, tagCounts},
		{"past last tag", SearchChannels, tags + "&p=3", 2, []int{}, tagCounts},
		{"overflowing offset", SearchChannels, fmt.Sprintf("%s&tag_mode=true&page_size=2&p=%d", search, math.MaxInt), 2, []int{}, tagCounts},
		{"no matches", SearchChannels, "/api/channel/search?tag_mode=true&keyword=missing", 0, []int{}, map[int]int{}},
		{"sort within tags", SearchChannels, search + "&tag_mode=true&page_size=2&sort_order=asc", 2, []int{2, 3, 1}, tagCounts},
		{"individual channels", SearchChannels, search + "&page_size=1&p=2", 4, []int{9}, map[int]int{1: 4, 2: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var result struct {
				Success bool
				Data    struct {
					Total      int
					Items      []model.Channel
					TypeCounts map[int]int `json:"type_counts"`
				}
			}
			recorder := modelManagementRequest(t, tc.handler, http.MethodGet, tc.path, nil, &result)
			require.True(t, result.Success, recorder.Body.String())
			assert.Equal(t, tc.total, result.Data.Total)
			ids := make([]int, len(result.Data.Items))
			for i, item := range result.Data.Items {
				ids[i] = item.Id
			}
			assert.Equal(t, tc.ids, ids)
			assert.Equal(t, tc.counts, result.Data.TypeCounts)
		})
	}
}

func TestGetChannelDefaultBaseURLsUsesBuiltInDefaults(t *testing.T) {
	originalBaseURLs := constant.ChannelBaseURLs
	constant.ChannelBaseURLs = append([]string(nil), originalBaseURLs...)
	constant.ChannelBaseURLs[constant.ChannelTypeDeepSeek] = "https://deepseek.server.example"
	t.Cleanup(func() {
		constant.ChannelBaseURLs = originalBaseURLs
	})

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/channel/default_base_urls", nil)
	GetChannelDefaultBaseURLs(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Success bool           `json:"success"`
		Data    map[int]string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	assert.Equal(t, "https://deepseek.server.example", response.Data[constant.ChannelTypeDeepSeek])
	assert.Equal(t, "https://api.openai.com", response.Data[constant.ChannelTypeOpenAI])
	assert.NotContains(t, response.Data, constant.ChannelTypeAzure)
	assert.NotContains(t, response.Data, constant.ChannelTypeNewAPI)
	assert.NotContains(t, response.Data, constant.ChannelTypeTaskPlugin)
	assert.Equal(t, "https://opencode.ai/inference/openai", response.Data[constant.ChannelTypeOpenCode])
}

func TestValidateChannelProxy(t *testing.T) {
	tests := []struct {
		name    string
		proxy   string
		wantErr bool
	}{
		{name: "empty"},
		{name: "http", proxy: "http://proxy.example:8080"},
		{name: "https", proxy: "https://proxy.example:8443"},
		{name: "socks5", proxy: "socks5://proxy.example"},
		{name: "socks5h", proxy: "socks5h://proxy.example:1080/"},
		{name: "unsupported", proxy: "ftp://proxy.example", wantErr: true},
		{name: "path", proxy: "socks5://proxy.example:1080/path", wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setting, err := common.Marshal(dto.ChannelSettings{Proxy: test.proxy})
			require.NoError(t, err)
			channel := &model.Channel{
				Type:    constant.ChannelTypeOpenAI,
				Setting: common.GetPointer(string(setting)),
			}

			err = validateChannel(channel, false)

			if test.wantErr {
				require.ErrorContains(t, err, "invalid channel proxy")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateChannelRequiresNewAPIBaseURL(t *testing.T) {
	tests := []struct {
		name    string
		baseURL *string
		wantErr bool
	}{
		{name: "missing", wantErr: true},
		{name: "blank", baseURL: common.GetPointer("  "), wantErr: true},
		{name: "configured", baseURL: common.GetPointer("https://new-api.example")},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			channel := &model.Channel{
				Type:    constant.ChannelTypeNewAPI,
				BaseURL: test.baseURL,
			}

			err := validateChannel(channel, false)

			if test.wantErr {
				require.ErrorContains(t, err, "New API channel base URL cannot be empty")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestNewAPIChannelRegistration(t *testing.T) {
	apiType, ok := common.ChannelType2APIType(constant.ChannelTypeNewAPI)

	require.True(t, ok)
	assert.Equal(t, constant.APITypeNewAPI, apiType)
	assert.Equal(t, "New API", constant.GetChannelTypeName(constant.ChannelTypeNewAPI))
	require.Greater(t, len(constant.ChannelBaseURLs), constant.ChannelTypeNewAPI)
	assert.Empty(t, constant.ChannelBaseURLs[constant.ChannelTypeNewAPI])
}

func TestOpenCodeChannelRegistration(t *testing.T) {
	apiType, ok := common.ChannelType2APIType(constant.ChannelTypeOpenCode)

	require.True(t, ok)
	assert.Equal(t, constant.APITypeOpenCode, apiType)
	// The startup model catalog reads adaptor metadata before request initialization.
	adaptor := relay.GetAdaptor(apiType)
	require.NotNil(t, adaptor)
	assert.Equal(t, "opencode", adaptor.GetChannelName())
	assert.Empty(t, adaptor.GetModelList())
	assert.Equal(t, "OpenCode", constant.GetChannelTypeName(constant.ChannelTypeOpenCode))
	assert.Equal(t, "https://opencode.ai/inference/openai", constant.GetChannelBaseURL(constant.ChannelTypeOpenCode))
	assert.Equal(t, "opencode", channelOwnerName(constant.ChannelTypeOpenCode))
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
	}, common.GetEndpointTypesByChannelType(constant.ChannelTypeOpenCode, "deepseek-v4.1-flash"))
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAIResponse,
	}, common.GetEndpointTypesByChannelType(constant.ChannelTypeOpenCode, "o3-pro"))
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeImageGeneration,
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
	}, common.GetEndpointTypesByChannelType(constant.ChannelTypeOpenCode, "gpt-image-2.5-sunburst"))
}

func TestResponsesCompactChannelSupport(t *testing.T) {
	tests := []struct {
		name        string
		channelType int
		apiType     int
		want        bool
	}{
		{name: "OpenAI", channelType: constant.ChannelTypeOpenAI, apiType: constant.APITypeOpenAI, want: true},
		{name: "Azure", channelType: constant.ChannelTypeAzure, apiType: constant.APITypeOpenAI, want: true},
		{name: "Codex", channelType: constant.ChannelTypeCodex, apiType: constant.APITypeCodex, want: true},
		{name: "Advanced Custom", channelType: constant.ChannelTypeAdvancedCustom, apiType: constant.APITypeAdvancedCustom, want: true},
		{name: "Sub2API", channelType: constant.ChannelTypeSub2API, apiType: constant.APITypeSub2API, want: true},
		{name: "New API", channelType: constant.ChannelTypeNewAPI, apiType: constant.APITypeNewAPI, want: true},
		{name: "OpenCode", channelType: constant.ChannelTypeOpenCode, apiType: constant.APITypeOpenCode, want: false},
		{name: "Anthropic", channelType: constant.ChannelTypeAnthropic, apiType: constant.APITypeAnthropic, want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, common.SupportsResponsesCompact(test.channelType, test.apiType))
		})
	}
}

func TestMultiprotocolGatewayEndpointTypes(t *testing.T) {
	want := []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
		constant.EndpointTypeOpenAIResponseCompact,
		constant.EndpointTypeAnthropic,
		constant.EndpointTypeGemini,
		constant.EndpointTypeOpenAIAlphaSearch,
	}

	assert.Equal(t, want, common.GetEndpointTypesByChannelType(constant.ChannelTypeNewAPI, "gpt-5"))
	assert.Equal(t, want, common.GetEndpointTypesByChannelType(constant.ChannelTypeSub2API, "gpt-5"))
}

func TestCopyChannelRejectsInvalidLegacyProxySettings(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	settingBytes, err := common.Marshal(dto.ChannelSettings{
		Proxy: "socks5://proxy.example/legacy-path",
	})
	require.NoError(t, err)
	setting := string(settingBytes)
	origin := &model.Channel{
		Type:    constant.ChannelTypeOpenAI,
		Name:    "legacy proxy channel",
		Key:     "test-key",
		Models:  "gpt-test",
		Group:   "default",
		Setting: &setting,
	}
	require.NoError(t, db.Create(origin).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprintf("%d", origin.Id)}}
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/copy", nil)

	CopyChannel(ctx)

	assert.Contains(t, recorder.Body.String(), "invalid channel settings")
	var channelCount int64
	require.NoError(t, db.Model(&model.Channel{}).Count(&channelCount).Error)
	assert.Equal(t, int64(1), channelCount)
}

func TestDeleteChannelResetsProxyCacheWhenPreReadFails(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.AuditLog{}))
	service.ResetProxyClientCache()
	t.Cleanup(service.ResetProxyClientCache)

	proxyURL := "http://proxy.example:8080"
	beforeDelete, err := service.GetHttpClientWithProxy(proxyURL)
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Params = gin.Params{{Key: "id", Value: "999999"}}
	ctx.Request = httptest.NewRequest(http.MethodDelete, "/api/channel/999999", nil)

	DeleteChannel(ctx)

	assert.Contains(t, recorder.Body.String(), `"success":true`)
	afterDelete, err := service.GetHttpClientWithProxy(proxyURL)
	require.NoError(t, err)
	assert.NotSame(t, beforeDelete, afterDelete)
}

func TestDeleteChannelBatchReportsAndAuditsActualDeletedCount(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.AuditLog{}))
	channel := &model.Channel{Name: "existing", Key: "test-key"}
	require.NoError(t, db.Create(channel).Error)

	requestBody, err := common.Marshal(ChannelBatch{Ids: []int{channel.Id, 999999}})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodDelete, "/api/channel/batch", bytes.NewReader(requestBody))
	ctx.Request.Header.Set("Content-Type", "application/json")

	DeleteChannelBatch(ctx)

	var response struct {
		Success bool  `json:"success"`
		Data    int64 `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.True(t, response.Success)
	assert.Equal(t, int64(1), response.Data)

	var auditLog model.AuditLog
	require.NoError(t, db.Order("id desc").First(&auditLog).Error)
	var auditData struct {
		Operation struct {
			Params map[string]any `json:"params"`
		} `json:"op"`
	}
	encodedAudit, err := common.Marshal(auditLog.Other)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(encodedAudit, &auditData))
	assert.Equal(t, float64(1), auditData.Operation.Params["count"])
}

func TestSettleTestQuotaUsesTieredBilling(t *testing.T) {
	info := &relaycommon.RelayInfo{
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:   "tiered_expr",
			ExprString:    `param("stream") == true ? tier("stream", p * 3) : tier("base", p * 2)`,
			ExprHash:      billingexpr.ExprHashString(`param("stream") == true ? tier("stream", p * 3) : tier("base", p * 2)`),
			GroupRatio:    1,
			EstimatedTier: "stream",
			QuotaPerUnit:  common.QuotaPerUnit,
			ExprVersion:   1,
		},
		BillingRequestInput: &billingexpr.RequestInput{
			Body: []byte(`{"stream":true}`),
		},
	}

	quota, result := settleTestQuota(info, types.PriceData{
		ModelRatio:      1,
		CompletionRatio: 2,
	}, &dto.Usage{
		PromptTokens: 1000,
	})

	require.Equal(t, 1500, quota)
	require.NotNil(t, result)
	require.Equal(t, "stream", result.MatchedTier)
}

func TestBuildTestLogOtherInjectsTieredInfo(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())

	info := &relaycommon.RelayInfo{
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode: "tiered_expr",
			ExprString:  `tier("base", p * 2)`,
		},
		ChannelMeta: &relaycommon.ChannelMeta{},
	}
	priceData := types.PriceData{
		GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1},
	}
	usage := &dto.Usage{
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 12,
		},
	}

	requestRules := []billingexpr.RequestRuleTrace{{
		Cond:       `param("service_tier") == "fast"`,
		Multiplier: 2,
		Matched:    true,
	}}
	other := buildTestLogOther(ctx, info, priceData, usage, &billingexpr.TieredResult{
		MatchedTier:  "base",
		RequestRules: requestRules,
	})

	fields := other.Snapshot()
	require.Equal(t, "tiered_expr", fields["billing_mode"])
	require.Equal(t, "base", fields["matched_tier"])
	require.Equal(t, requestRules, fields["request_rules"])
	require.NotEmpty(t, fields["expr_b64"])
}

func TestResolveChannelTestUserIDUsesRequestUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Set("id", 2)

	userID, err := resolveChannelTestUserID(ctx)

	require.NoError(t, err)
	require.Equal(t, 2, userID)
}

func TestSelectChannelsForAutomaticTestPassiveRecoveryOnlyUsesAutoDisabled(t *testing.T) {
	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled},
		{Id: 2, Status: common.ChannelStatusAutoDisabled},
		{Id: 3, Status: common.ChannelStatusManuallyDisabled},
	}

	selected := selectChannelsForAutomaticTest(channels, operation_setting.ChannelTestModePassiveRecovery)

	require.Len(t, selected, 1)
	require.Equal(t, 2, selected[0].Id)
}

func TestSelectChannelsForAutomaticTestScheduledSkipsManualDisabled(t *testing.T) {
	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled},
		{Id: 2, Status: common.ChannelStatusAutoDisabled},
		{Id: 3, Status: common.ChannelStatusManuallyDisabled},
	}

	selected := selectChannelsForAutomaticTest(channels, operation_setting.ChannelTestModeScheduledAll)

	require.Len(t, selected, 2)
	require.Equal(t, 1, selected[0].Id)
	require.Equal(t, 2, selected[1].Id)
}

func TestSelectChannelsForAutomaticTestAutoBanOnlyUsesEligibleChannels(t *testing.T) {
	autoBanEnabled := 1
	autoBanDisabled := 0
	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled, AutoBan: &autoBanEnabled},
		{Id: 2, Status: common.ChannelStatusEnabled, AutoBan: &autoBanDisabled},
		{Id: 3, Status: common.ChannelStatusAutoDisabled, AutoBan: &autoBanEnabled},
		{Id: 4, Status: common.ChannelStatusManuallyDisabled, AutoBan: &autoBanEnabled},
		{Id: 5, Status: common.ChannelStatusEnabled},
	}

	selected := selectChannelsForAutomaticTest(channels, operation_setting.ChannelTestModeAutoBanOnly)

	require.Len(t, selected, 2)
	require.Equal(t, 1, selected[0].Id)
	require.Equal(t, 3, selected[1].Id)
}

func TestRunChannelTestWorkersHonorsConfiguredConcurrency(t *testing.T) {
	originalInterval := common.RequestInterval
	common.RequestInterval = 0
	t.Cleanup(func() { common.RequestInterval = originalInterval })

	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled},
		{Id: 2, Status: common.ChannelStatusEnabled},
		{Id: 3, Status: common.ChannelStatusEnabled},
		{Id: 4, Status: common.ChannelStatusEnabled},
	}
	started := make(chan struct{}, len(channels))
	release := make(chan struct{})
	var active atomic.Int32
	var maxActive atomic.Int32
	progress := make([]int, 0, len(channels)+1)
	summaryResult := make(chan channelTestSummary, 1)

	go func() {
		summaryResult <- runChannelTestWorkers(
			context.Background(),
			channels,
			2,
			func(_ context.Context, _ *model.Channel) channelTestSummary {
				current := active.Add(1)
				defer active.Add(-1)
				for {
					observed := maxActive.Load()
					if current <= observed || maxActive.CompareAndSwap(observed, current) {
						break
					}
				}
				started <- struct{}{}
				<-release
				return channelTestSummary{Tested: 1, Succeeded: 1}
			},
			func(processed, _ int) {
				progress = append(progress, processed)
			},
		)
	}()

	<-started
	<-started
	select {
	case <-started:
		t.Fatal("started more channel tests than the configured concurrency")
	default:
	}
	close(release)

	summary := <-summaryResult

	assert.Equal(t, int32(2), maxActive.Load())
	assert.Equal(t, channelTestSummary{Tested: 4, Succeeded: 4}, summary)
	assert.Equal(t, []int{0, 1, 2, 3, 4}, progress)
}

func TestRunChannelTestWorkersStopsAfterCancellation(t *testing.T) {
	originalInterval := common.RequestInterval
	common.RequestInterval = 0
	t.Cleanup(func() { common.RequestInterval = originalInterval })

	ctx, cancel := context.WithCancel(context.Background())
	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled},
		{Id: 2, Status: common.ChannelStatusEnabled},
		{Id: 3, Status: common.ChannelStatusEnabled},
		{Id: 4, Status: common.ChannelStatusEnabled},
	}
	started := make(chan struct{}, len(channels))
	progress := make([]int, 0, 1)
	summaryResult := make(chan channelTestSummary, 1)

	go func() {
		summaryResult <- runChannelTestWorkers(
			ctx,
			channels,
			2,
			func(ctx context.Context, _ *model.Channel) channelTestSummary {
				started <- struct{}{}
				<-ctx.Done()
				return channelTestSummary{Tested: 1, Succeeded: 1}
			},
			func(processed, _ int) {
				progress = append(progress, processed)
			},
		)
	}()

	<-started
	<-started
	cancel()

	summary := <-summaryResult

	select {
	case <-started:
		t.Fatal("started another channel test after cancellation")
	default:
	}
	assert.Equal(t, channelTestSummary{Tested: 2, Succeeded: 2}, summary)
	assert.Equal(t, []int{0}, progress)
}

func TestTestAllChannelsRejectsExistingActiveTask(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))

	existing, err := model.CreateSystemTask(model.SystemTaskTypeChannelTest, nil, nil)
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/test", nil)

	TestAllChannels(ctx)

	require.Equal(t, http.StatusConflict, recorder.Code)
	require.Contains(t, recorder.Body.String(), existing.TaskID)
	require.Contains(t, recorder.Body.String(), "A channel test task is already running or queued")
}

func TestCPRChannelManagement(t *testing.T) {
	setupChannelManagementTest(t)
	testprofile.Write(t)
	for _, cache := range []bool{true, false} {
		t.Run(fmt.Sprintf("cache=%t", cache), func(t *testing.T) {
			common.MemoryCacheEnabled = cache
			creation := postAddChannel(t, 1, common.RoleRootUser, `{"mode":"single","channel":{"name":"synthetic CPR","type":65,"key":"synthetic-secret","models":"served-model","group":"default","base_url":"https://origin.test","settings":"{\"cpr\":{\"profile\":\"test\"}}"}}`)
			var result struct {
				Success bool `json:"success"`
				Data    struct {
					ID int `json:"id"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(creation.Body.Bytes(), &result))
			require.True(t, result.Success, creation.Body.String())
			id := result.Data.ID
			require.Positive(t, id)
			ch, err := model.CacheGetChannel(id)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, ch.Delete()); model.InitChannelCache() })
			assert.Equal(t, "direct", ch.GetOtherSettings().CPR.Mode)
			assert.Empty(t, ch.GetOtherSettings().CPR.ForwardHeaders)
			assert.Empty(t, channelId2Models[constant.ChannelTypeCPR])
			assert.Equal(t, "cpr", channelOwnerName(constant.ChannelTypeCPR))
			assert.Equal(t, string(constant.EndpointTypeOpenAIResponse), cprTestEndpoint(ch, "served-model", ""))
			assert.True(t, common.SupportsResponsesCompact(ch.Type, constant.APITypeAdvancedCustom))
			assert.Empty(t, cprTestEndpoint(ch, "served-model", "openai-response-compact"))
			assert.Equal(t, "openai-alpha-search", cprTestEndpoint(ch, "served-model", "openai-alpha-search"))
			for _, preview := range []fetchModelsRequest{
				{ChannelID: id, Type: constant.ChannelTypeCPR, BaseURL: common.GetPointer("https://elsewhere.test")},
				{ChannelID: id, Type: constant.ChannelTypeCPR, CPRProfile: "unknown"},
				{ChannelID: id, Type: constant.ChannelTypeCPR, Key: "unexpected-key"},
				{ChannelID: id, Type: constant.ChannelTypeCPR, Proxy: common.GetPointer("http://proxy.test")},
				{ChannelID: id, Type: constant.ChannelTypeCPR, AdvancedCustom: common.GetPointer("{}")},
				{Type: constant.ChannelTypeCPR, Key: "preview", CPRProfile: "test", BaseURL: common.GetPointer("https://origin.test@elsewhere.test")},
			} {
				candidate, err := buildCPRModelPreviewChannel(preview)
				require.Error(t, err)
				assert.Nil(t, candidate)
			}
			candidate, err := buildCPRModelPreviewChannel(fetchModelsRequest{ChannelID: id, Type: constant.ChannelTypeCPR, CPRProfile: "test", BaseURL: ch.BaseURL})
			require.NoError(t, err)
			require.Equal(t, ch.Key, candidate.Key)
			_, err = buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{ChannelID: id, Type: constant.ChannelTypeAdvancedCustom, BaseURL: common.GetPointer("https://elsewhere.test")})
			require.Error(t, err)
			for _, patch := range []string{
				`"setting":"{\"tls_insecure_skip_verify\":true}"`,
				`"base_url":"https://elsewhere.test"`,
				`"type":1,"settings":"{}"`,
				`"header_override":"{\"Host\":\"elsewhere.test\"}"`,
				`"settings":"{\"cpr\":{\"profile\":\"test\",\"transfer\":\"untrusted\"}}"`,
				`"settings":"{\"cpr\":{\"profile\":\"test\",\"forward_headers\":[\"authorization\"]}}"`,
				`"settings":"{\"cpr\":{\"profile\":\"test\",\"forward_headers\":[\"*\"]}}"`,
				`"settings":"{\"cpr\":{\"profile\":\"test\",\"forward_headers\":[\"user-agent\",\"user-agent\"]}}"`,
				`"settings":"{\"cpr\":{\"profile\":\"test\",\"forward_headers\":null}}"`,
			} {
				reply := putUpdateChannel(t, 1, common.RoleRootUser, fmt.Sprintf(`{"id":%d,%s}`, id, patch))
				assert.Contains(t, reply.Body.String(), `"success":false`)
				assert.NotContains(t, reply.Body.String(), "synthetic-secret")
			}
			update := putUpdateChannel(t, 1, common.RoleRootUser, fmt.Sprintf(`{"id":%d,"settings":"{\"cpr\":{\"profile\":\"test\",\"mode\":\"observe\",\"direct_zstd\":false,\"sample_permyriad\":0,\"forward_headers\":[\"session-id\",\"user-agent\"]}}"}`, id))
			require.Contains(t, update.Body.String(), `"success":true`)
			assert.NotContains(t, update.Body.String(), "synthetic-secret")
			current, err := model.CacheGetChannel(id)
			require.NoError(t, err)
			cfg := current.GetOtherSettings()
			require.NotNil(t, cfg.CPR)
			assert.Equal(t, "observe", cfg.CPR.Mode)
			assert.Equal(t, []string{"session-id", "user-agent"}, cfg.CPR.ForwardHeaders)
			assert.False(t, cfg.AdvancedCustom.CPRZstd)
			assert.Equal(t, "synthetic-secret", current.Key)
			assert.NotContains(t, current.OtherSettings, "advanced_custom")
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Set("id", 1)
			c.Set("role", common.RoleRootUser)
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(id)}}
			CopyChannel(c)
			result.Success = false
			result.Data.ID = 0
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
			require.True(t, result.Success, recorder.Body.String())
			require.NotEqual(t, id, result.Data.ID)
			copy, err := model.CacheGetChannel(result.Data.ID)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, copy.Delete()); model.InitChannelCache() })
			assert.Equal(t, current.OtherSettings, copy.OtherSettings)
			assert.Equal(t, current.Key, copy.Key)
			assert.Equal(t, current.GetBaseURL(), copy.GetBaseURL())
			assert.NotContains(t, recorder.Body.String(), "synthetic-secret")
			stale := model.Channel{Id: id, OtherSettings: ch.OtherSettings}
			assert.ErrorIs(t, stale.UpdateCPR(ch, ch.Key), model.ErrChannelKeyChanged)
			oldDiscovery := *ch
			oldDiscovery.Models = "obsolete"
			assert.ErrorIs(t, updateChannelUpstreamModelSettings(&oldDiscovery, ch.GetOtherSettings(), ch.Models), model.ErrChannelKeyChanged)
			discovery := *current
			discovery.Models = "served-model,new-model"
			require.NoError(t, updateChannelUpstreamModelSettings(&discovery, cfg, current.Models))
			stored, err := model.GetChannelById(id, true)
			require.NoError(t, err)
			assert.Equal(t, discovery.Models, stored.Models)
			assert.Equal(t, "observe", stored.GetOtherSettings().CPR.Mode)
			assert.Equal(t, cfg.CPR.ForwardHeaders, stored.GetOtherSettings().CPR.ForwardHeaders)
			assert.NotContains(t, stored.OtherSettings, "advanced_custom")
		})
	}
}

func TestCPRLocalCapacitySkipsChannelTest(t *testing.T) {
	if os.Getenv("CPR_TEST_GATEWAY") == "" {
		t.Skip("requires standalone gateway")
	}
	require.NoError(t, i18n.Init())
	fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, nil)
	var calls atomic.Int32
	fixture.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}
	testprofile.Start(t, fixture.upstream.URL, fixture.upstream.Listener.Addr().String())
	ch := fixture.channel
	ch.Type = constant.ChannelTypeCPR
	ch.BaseURL = common.GetPointer("https://origin.test")
	ch.SetOtherSettings(dto.ChannelOtherSettings{CPR: &dto.CPRChannelConfig{Profile: "test", Mode: "private"}})
	// Only compressible-size requests compete for the encoder now.
	ch.ParamOverride = common.GetPointer(`{"instructions":"` + strings.Repeat("x", 40<<10) + `"}`)
	require.NoError(t, ch.ValidateSettings())
	require.NoError(t, model.DB.Model(ch).Updates(map[string]any{
		"type": ch.Type, "base_url": *ch.BaseURL, "settings": ch.OtherSettings, "param_override": *ch.ParamOverride,
	}).Error)

	health := func(status string) int {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(ch.Id)}}
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		GetCPRHealth(c)
		var response struct {
			Success bool `json:"success"`
			Data    struct {
				Status   string `json:"transport_status"`
				Rejected int    `json:"preflight_rejected"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
		require.True(t, response.Success)
		require.Equal(t, status, response.Data.Status)
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		return response.Data.Rejected
	}
	before := health("ready")
	require.True(t, cprtransfer.TryEncoder())
	defer cprtransfer.EndEncoder()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set("id", fixture.user.Id)
	c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(ch.Id)}}
	c.Request = httptest.NewRequest(http.MethodGet, "/?model=ws-billing&stream=true", nil)
	TestChannel(c)
	var result struct {
		Success bool `json:"success"`
		Busy    bool `json:"cpr_local_busy"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
	assert.False(t, result.Success)
	require.True(t, result.Busy)
	assert.Equal(t, channelTestSummary{}, testChannelForHealthCheck(t.Context(), ch, fixture.user.Id, true, 1000))
	assert.Zero(t, calls.Load())
	t.Setenv("CPR_TRANSFER_PROFILES_FILE", "")
	assert.Equal(t, before+2, health("invalid_profile"))
}

func TestCPRTestEndpointRespectsModelRoutesAndNeverAutoSearches(t *testing.T) {
	ch := &model.Channel{
		Type: constant.ChannelTypeCPR, BaseURL: common.GetPointer("https://origin.test"),
		OtherSettings: `{"cpr":{"profile":"test"},"advanced_custom":{"advanced_routes":[
			{"incoming_path":"/v1/chat/completions","upstream_path":"/v1/chat/completions","models":["chat"]},
			{"incoming_path":"/v1/messages","upstream_path":"/v1/alpha/search","models":["search-one"]},
			{"incoming_path":"/v1/responses/compact","upstream_path":"/v1/responses/compact","models":["compact"]},
			{"incoming_path":"/v1/alpha/search","upstream_path":"/v1/alpha/search","models":["re:^search-"]},
			{"incoming_path":"/v1/models","upstream_path":"/v1/models"}
		]}}`,
	}
	assert.Equal(t, "openai", cprTestEndpoint(ch, "chat", ""))
	assert.Empty(t, cprTestEndpoint(ch, "chat", "openai-response"))
	assert.Equal(t, "openai-response-compact", cprTestEndpoint(ch, "compact", "openai-response-compact"))
	assert.Empty(t, cprTestEndpoint(ch, "search-one", ""))
	assert.Empty(t, cprTestEndpoint(ch, "chat", "openai-alpha-search"))
	assert.Equal(t, "openai-alpha-search", cprTestEndpoint(ch, "search-one", "openai-alpha-search"))
	assert.Empty(t, cprTestEndpoint(ch, "search-one", "/v1/models"))
	ch.TestModel = common.GetPointer("search-one")
	assert.Equal(t, channelTestSummary{}, testChannelForHealthCheck(t.Context(), ch, 0, true, 10))
}

func TestCPRManualAlphaSearchUsesMappedModelAndChecksReply(t *testing.T) {
	if os.Getenv("CPR_TEST_GATEWAY") == "" {
		t.Skip("requires standalone gateway")
	}
	require.NoError(t, i18n.Init())
	fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, nil)
	var calls atomic.Int32
	fixture.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/alpha/search", r.URL.Path)
		assert.Empty(t, r.Header.Get("Content-Encoding"))
		data, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		var body struct {
			Model    string `json:"model"`
			Commands struct {
				Queries []struct {
					Query string `json:"q"`
				} `json:"search_query"`
			} `json:"commands"`
		}
		assert.NoError(t, common.Unmarshal(data, &body))
		assert.Equal(t, "gpt-4o", body.Model)
		if assert.Len(t, body.Commands.Queries, 1) {
			assert.NotEmpty(t, body.Commands.Queries[0].Query)
		}
		w.Header().Set("Content-Type", "application/json")
		switch calls.Add(1) {
		case 1:
			_, _ = io.WriteString(w, `{"results":[]}`)
		case 2:
			_, _ = io.WriteString(w, `{"error":{"message":"search rejected"}}`)
		default:
			_, _ = io.WriteString(w, `<html>error</html>`)
		}
	}
	testprofile.Start(t, fixture.upstream.URL, fixture.upstream.Listener.Addr().String())
	ch := fixture.channel
	ch.Type = constant.ChannelTypeCPR
	ch.BaseURL = common.GetPointer("https://origin.test")
	ch.SetOtherSettings(dto.ChannelOtherSettings{CPR: &dto.CPRChannelConfig{Profile: "test", Mode: "private"}})
	require.NoError(t, ch.ValidateSettings())
	for i := 0; i < 3; i++ {
		result := testChannel(t.Context(), ch, fixture.user.Id, "ws-billing", "openai-alpha-search", false)
		if i == 0 {
			require.NoError(t, result.localErr)
			assert.Equal(t, "private", result.context.GetString("cpr_path"))
		} else {
			assert.Error(t, result.localErr)
		}
	}
	assert.EqualValues(t, 3, calls.Load())
}
