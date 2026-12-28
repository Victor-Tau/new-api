package model

import (
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	filterdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/internal/cprtransfer/testprofile"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestChannelValidateSettingsRejectsInvalidHTTPTransport(t *testing.T) {
	tests := []struct {
		name    string
		setting dto.ChannelSettings
		wantErr string
	}{
		{
			name:    "auto with shards is valid",
			setting: dto.ChannelSettings{HTTPProtocol: "auto", HTTP2ConnectionShards: 4},
		},
		{
			name:    "http1 with shards greater than one rejected",
			setting: dto.ChannelSettings{HTTPProtocol: "http1", HTTP2ConnectionShards: 2},
			wantErr: "http2_connection_shards",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel := &Channel{}
			channel.SetSetting(tt.setting)
			err := channel.ValidateSettings()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestAdvancedCustomChannelRequiresModelListRouteOnlyWhenUpdateChecksEnabled(t *testing.T) {
	inferenceRoute := dto.AdvancedCustomRoute{
		IncomingPath: "/v1/chat/completions",
		UpstreamPath: "/v1/chat/completions",
		Converter:    "none",
	}

	tests := []struct {
		name          string
		checksEnabled bool
		routes        []dto.AdvancedCustomRoute
		wantErr       string
	}{
		{
			name:   "legacy channel without discovery route remains valid",
			routes: []dto.AdvancedCustomRoute{inferenceRoute},
		},
		{
			name:          "enabled checks require discovery route",
			checksEnabled: true,
			routes:        []dto.AdvancedCustomRoute{inferenceRoute},
			wantErr:       dto.AdvancedCustomModelListPath,
		},
		{
			name:          "enabled checks accept discovery route",
			checksEnabled: true,
			routes: []dto.AdvancedCustomRoute{
				inferenceRoute,
				{
					IncomingPath: dto.AdvancedCustomModelListPath,
					UpstreamPath: dto.AdvancedCustomModelListPath,
					Converter:    "none",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel := &Channel{Type: constant.ChannelTypeAdvancedCustom}
			channel.SetOtherSettings(dto.ChannelOtherSettings{
				UpstreamModelUpdateCheckEnabled: tt.checksEnabled,
				AdvancedCustom: &dto.AdvancedCustomConfig{
					Routes: tt.routes,
				},
			})

			err := channel.ValidateSettings()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestInferencePresetSettingsAndDatabaseRoundTrip(t *testing.T) {
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Open(t)
		table := db.Table("inference_preset_channels").Session(&gorm.Session{})
		require.NoError(t, table.AutoMigrate(&Channel{}))
		t.Run("RequestFilters", func(t *testing.T) {
			testprofile.Write(t)
			for _, kind := range []int{constant.ChannelTypeOpenAI, constant.ChannelTypeCPR} {
				ch := Channel{Type: kind, Name: "filtered", Key: "synthetic", BaseURL: common.GetPointer("https://origin.test")}
				if kind == constant.ChannelTypeCPR {
					ch.OtherSettings = `{"cpr":{"profile":"test"}}`
				}
				require.True(t, ch.AllowsRequest("sync", ""))
				require.NoError(t, table.Create(&ch).Error)
				original := ch.OtherSettings
				for _, mode := range []string{"allowlist", "denylist", ""} {
					setting := dto.ChannelSettings{PassThroughBodyEnabled: true}
					if mode != "" {
						setting.RequestTypes = []string{"sse", "websocket"}
						setting.UAFilterMode = mode
						setting.UAKeywords = []string{" 客户端 ", "Sdk.+"}
					}
					ch.SetSetting(setting)
					require.NoError(t, ch.ValidateSettings())
					require.NoError(t, table.Save(&ch).Error)
					var saved Channel
					require.NoError(t, table.First(&saved, ch.Id).Error)
					require.Equal(t, original, saved.OtherSettings)
					require.Equal(t, setting, saved.GetSetting())
					if mode == "" {
						assert.NotContains(t, *saved.Setting, "ua_filter_mode")
						assert.NotContains(t, *saved.Setting, "request_types")
						assert.NotContains(t, *saved.Setting, "ua_keywords")
					}
					assert.Equal(t, mode == "", saved.AllowsRequest("sync", "sdk.+"))
					assert.Equal(t, mode != "denylist", saved.AllowsRequest("sse", "Foo-SDK.+/2"))
					assert.Equal(t, mode != "allowlist", saved.AllowsRequest("websocket", ""))
				}
				ch.SetSetting(dto.ChannelSettings{RequestTypes: []string{"sse", "sse"}})
				var filterErr dto.RequestFilterError
				require.ErrorAs(t, ch.ValidateSettings(), &filterErr)
				assert.False(t, ch.AllowsRequest("sse", ""))
				ch.Setting = common.GetPointer(`{"ua_filter_mode":"allowlist","ua_keywords":"agent"}`)
				// Create and copy read plugin bindings before validating settings.
				_ = ch.GetSetting()
				require.Error(t, ch.ValidateSettings())
				assert.False(t, ch.AllowsRequest("sync", "agent"))
			}
		})
		t.Run("CPR65", func(t *testing.T) {
			testprofile.Write(t)
			ch := Channel{Type: constant.ChannelTypeCPR, BaseURL: common.GetPointer("https://origin.test"),
				Key: "test-client", Name: "CPR", Models: "synthetic", OtherSettings: `{"cpr":{"profile":"test"}}`}
			require.NoError(t, ch.ValidateSettings())
			require.NoError(t, table.Create(&ch).Error)
			for _, mode := range []string{"direct", "observe", "private", "direct"} {
				var loaded Channel
				require.NoError(t, table.First(&loaded, ch.Id).Error)
				require.NoError(t, loaded.ValidateSettings())
				cfg := loaded.GetOtherSettings()
				require.NotNil(t, cfg.CPR)
				require.NotNil(t, cfg.AdvancedCustom)
				assert.Equal(t, mode, cfg.CPR.Mode)
				assert.Equal(t, "reject", cfg.CPR.OnUnavailable)
				assert.Equal(t, mode != "direct", cfg.CPR.CacheRequests)
				assert.Equal(t, mode == "direct", cfg.AdvancedCustom.CPRZstd)
				assert.Equal(t, mode == "private", cfg.CPR.PrivateWS)
				assert.Equal(t, mode == "private", cfg.CPR.ChatJSON)
				assert.Equal(t, mode == "private", cfg.CPR.ChatSSE)
				assert.Equal(t, mode == "private", cfg.CPR.SyncResponses)
				assert.Equal(t, mode == "private", cfg.CPR.MovedImages)
				assert.Equal(t, mode == "private", cfg.CPR.MultiCopy)
				assert.NotContains(t, loaded.OtherSettings, "advanced_custom")
				for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/v1/alpha/search"} {
					route, ok := cfg.AdvancedCustom.MatchPath(path)
					require.True(t, ok)
					assert.Equal(t, "https://origin.test"+path, route.UpstreamPath)
					assert.True(t, route.CPRTransport)
					assert.True(t, route.IsNative())
					assert.Equal(t, "Bearer {api_key}", route.Auth.Value)
				}
				loaded.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: true})
				for _, filter := range []filterdto.ChannelFilter{
					{Kind: filterdto.FilterRequestPath, RequestPath: "/v1/responses"},
					{Kind: filterdto.FilterResponsesHTTP}, {Kind: filterdto.FilterResponsesWebSocket},
				} {
					ok, _ := ChannelSatisfiesFilters(&loaded, "synthetic", []filterdto.ChannelFilter{filter})
					assert.True(t, ok)
				}
				for _, path := range []string{"/v1/models", "/v1/images/edits", "/v1/responses/compact", "/v1/messages"} {
					ok, _ := ChannelSatisfiesFilters(&loaded, "synthetic", []filterdto.ChannelFilter{{Kind: filterdto.FilterRequestPath, RequestPath: path}})
					assert.False(t, ok)
				}
				var next string
				switch mode {
				case "direct":
					next = "observe"
					assert.Zero(t, cfg.CPR.SamplePermyriad)
				case "observe":
					next = "private"
					assert.Zero(t, cfg.CPR.SamplePermyriad)
				case "private":
					next = "direct"
					assert.Equal(t, 10000, cfg.CPR.SamplePermyriad)
				}
				enabled := next == "private"
				cfg.CPR = &dto.CPRChannelConfig{Mode: next, Profile: "test", CacheRequests: next != "direct", DirectZstd: common.GetPointer(next == "direct"),
					PrivateWS: enabled, ChatJSON: enabled, ChatSSE: enabled, SyncResponses: enabled, MultiCopy: enabled, MovedImages: enabled}
				if enabled {
					cfg.CPR.SamplePermyriad = 10000
				}
				cfg.UpstreamModelUpdateCheckEnabled = true
				loaded.SetOtherSettings(cfg)
				require.NoError(t, loaded.ValidateSettings())
				require.NoError(t, table.Save(&loaded).Error)
			}
		})
		t.Run("CPR", func(t *testing.T) {
			ch := &Channel{Type: constant.ChannelTypeAdvancedCustom, Name: "gateway", Key: "synthetic", Status: common.ChannelStatusEnabled}
			route := dto.AdvancedCustomRoute{IncomingPath: "/v1/responses", UpstreamPath: "https://example.invalid/v1/responses", PassThroughBodyEnabled: true}
			for _, enabled := range []bool{true, false} {
				route.CPRTransport = enabled
				search := dto.AdvancedCustomRoute{IncomingPath: "/v1/alpha/search", UpstreamPath: "https://example.invalid/v1/alpha/search", CPRTransport: enabled}
				cfg := &dto.AdvancedCustomConfig{CPRZstd: enabled, Routes: []dto.AdvancedCustomRoute{route, search}}
				ch.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: cfg})
				require.NoError(t, ch.ValidateSettings())
				require.NoError(t, table.Save(ch).Error)
				var loaded Channel
				require.NoError(t, table.First(&loaded, ch.Id).Error)
				require.Equal(t, cfg, loaded.GetOtherSettings().AdvancedCustom)
				// Read the stored JSON with the pre-v0.3.0 route fields
				// used by v0.2.5. A rollback must keep HTTPS and passthrough.
				var legacy struct {
					AdvancedCustom struct {
						Routes []struct {
							IncomingPath           string `json:"incoming_path"`
							UpstreamPath           string `json:"upstream_path"`
							PassThroughBodyEnabled bool   `json:"pass_through_body_enabled"`
						} `json:"advanced_routes"`
					} `json:"advanced_custom"`
				}
				require.NoError(t, common.UnmarshalJsonStr(loaded.OtherSettings, &legacy))
				require.Len(t, legacy.AdvancedCustom.Routes, 2)
				previous := legacy.AdvancedCustom.Routes[0]
				assert.Equal(t, route.IncomingPath, previous.IncomingPath)
				assert.Equal(t, route.UpstreamPath, previous.UpstreamPath)
				assert.True(t, previous.PassThroughBodyEnabled)
				loaded.SetSetting(dto.ChannelSettings{TLSInsecureSkipVerify: true})
				if enabled {
					assert.Error(t, loaded.ValidateSettings())
				} else {
					assert.NoError(t, loaded.ValidateSettings())
				}
			}
		})
		for _, channelType := range []int{constant.ChannelTypeVLLM, constant.ChannelTypeSGLang} {
			t.Run(fmt.Sprint(channelType), func(t *testing.T) {
				channel := &Channel{Type: channelType, Key: "EMPTY", Name: "inference", Status: common.ChannelStatusEnabled}
				require.NoError(t, channel.ValidateSettings())
				require.NotNil(t, channel.GetOtherSettings().AdvancedCustom)
				require.NoError(t, table.Create(channel).Error)
				for range 2 {
					var loaded Channel
					require.NoError(t, table.First(&loaded, channel.Id).Error)
					assert.Equal(t, channelType, loaded.Type)
					assert.Empty(t, loaded.OtherSettings)
					defaults := loaded.GetOtherSettings().AdvancedCustom
					require.NotNil(t, defaults)
					assert.True(t, defaults.SupportsPath("/v1/messages"))
					assert.Empty(t, loaded.OtherSettings, "reading defaults must not rewrite saved settings")
					defaults.Routes[0].UpstreamPath = "/changed-locally"
					assert.Equal(t, "/v1/chat/completions", loaded.GetOtherSettings().AdvancedCustom.Routes[0].UpstreamPath)
				}
				settings := dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/chat/completions", UpstreamPath: "/custom/chat", Models: []string{"allowed"}, Auth: &dto.AdvancedCustomRouteAuth{Type: "none"}}}}}
				channel.SetOtherSettings(settings)
				require.NoError(t, channel.ValidateSettings())
				require.NoError(t, table.Save(channel).Error)
				for range 2 {
					var loaded Channel
					require.NoError(t, table.First(&loaded, channel.Id).Error)
					actual := loaded.GetOtherSettings().AdvancedCustom
					require.Equal(t, common.GetAdvancedCustomPreset(channelType), actual, "named channels must ignore editable advanced_custom overrides")
					assert.Equal(t, channel.OtherSettings, loaded.OtherSettings)
					for _, tc := range []struct {
						path, model string
						allowed     bool
					}{
						{"/v1/chat/completions", "allowed", true},
						{"/v1/chat/completions", "other", true},
						{"/v1/messages", "allowed", true},
						{"/v1/images/generations", "allowed", false},
					} {
						ok, _ := ChannelSatisfiesFilters(&loaded, tc.model, []filterdto.ChannelFilter{{Kind: filterdto.FilterRequestPath, RequestPath: tc.path}})
						assert.Equal(t, tc.allowed, ok)
					}
					endpoints := getPricingEndpointTypesForAbility(AbilityWithChannel{ChannelType: channelType, Ability: Ability{Model: "allowed", ChannelId: loaded.Id}}, map[int]*dto.AdvancedCustomConfig{loaded.Id: actual})
					expectedEndpoints := []constant.EndpointType{constant.EndpointTypeOpenAI, constant.EndpointTypeOpenAIResponse, constant.EndpointTypeAnthropic, constant.EndpointTypeEmbeddings}
					if channelType == constant.ChannelTypeSGLang {
						expectedEndpoints = append(expectedEndpoints, constant.EndpointTypeJinaRerank)
					}
					assert.ElementsMatch(t, expectedEndpoints, endpoints)
				}
			})
		}
	})
}

func TestCPRChannelFailsClosed(t *testing.T) {
	testprofile.Write(t)
	valid := Channel{Type: constant.ChannelTypeCPR, Key: "key", BaseURL: common.GetPointer("https://origin.test"), OtherSettings: `{"cpr":{"profile":"test"}}`}
	require.NoError(t, valid.ValidateSettings())
	for _, raw := range []string{
		`{`, `{}`, `{"cpr":{"profile":"test","mode":"unknown"}}`, `{"cpr":{"profile":"test","sample_permyriad":-1}}`,
		`{"cpr":{"profile":"test","sample_permyriad":10001}}`, `{"cpr":{"profile":"test","cache_requests":null}}`,
		`{"cpr":{"profile":"test","on_unavailable":"public"}}`, `{"cpr":{"profile":"test","dial":"elsewhere"}}`,
		`{"cpr":{"profile":"test"},"advanced_custom":{}}`,
	} {
		ch := valid
		ch.OtherSettings = raw
		require.Error(t, ch.ValidateSettings())
		assert.Nil(t, ch.GetOtherSettings().AdvancedCustom)
		assert.Equal(t, raw, ch.OtherSettings)
	}
	for _, base := range []string{"http://origin.test", "https://elsewhere.test", "https://test@origin.test", "https://origin.test/x", "https://origin.test?", "https://origin.test#"} {
		ch := valid
		ch.BaseURL = &base
		assert.Error(t, ch.ValidateSettings())
	}
	for _, patch := range []Channel{
		{Setting: common.GetPointer(`{"tls_insecure_skip_verify":true}`)},
		{Setting: common.GetPointer(`{"responses_websocket_required":true}`)},
		{Setting: common.GetPointer(`{"proxy":"https://proxy.test"}`)},
		{Setting: common.GetPointer(`{"task_plugin_key":"test"}`)},
		{HeaderOverride: common.GetPointer(`{"Authorization":"not-the-channel-key"}`)},
		{ParamOverride: common.GetPointer(`{"operations":[{"mode":"copy_header","from":"Authorization","to":"x-foo"}]}`)},
		{OtherSettings: `{"cpr":{"profile":"wrong"}}`},
		{Type: constant.ChannelTypeOpenAI, OtherSettings: `{}`},
	} {
		assert.Error(t, patch.validateCPREdit(&valid, valid.Key))
	}
	other := valid
	other.Type = constant.ChannelTypeOpenAI
	assert.Error(t, other.ValidateSettings())
}

func TestCPRCustomRoutes(t *testing.T) {
	testprofile.Write(t)
	ch := Channel{Type: constant.ChannelTypeCPR, BaseURL: common.GetPointer("https://origin.test"), OtherSettings: `{"cpr":{"profile":"test"},"advanced_custom":{"advanced_routes":[{"incoming_path":"/v1/alpha/search","upstream_path":"/custom/search","models":["search-a"]},{"incoming_path":"/v1/models","upstream_path":"/custom/catalog"}]}}`}
	require.NoError(t, ch.ValidateSettings())
	ch.SetOtherSettings(ch.GetOtherSettings())
	require.NoError(t, ch.ValidateSettings())
	cfg := ch.GetOtherSettings().AdvancedCustom
	r, ok := cfg.MatchPathForModel("/v1/alpha/search", "search-a")
	require.True(t, ok)
	assert.Equal(t, "https://origin.test/custom/search", r.UpstreamPath)
	require.NotNil(t, r.Auth)
	assert.Equal(t, "Bearer {api_key}", r.Auth.Value)
	for _, tc := range []struct {
		path, model string
		ok          bool
	}{{"/v1/alpha/search", "search-a", true}, {"/v1/alpha/search", "other", false}, {"/v1/models", "search-a", false}, {"/v1/responses", "search-a", false}} {
		ok, _ := ChannelSatisfiesFilters(&ch, tc.model, []filterdto.ChannelFilter{{Kind: filterdto.FilterRequestPath, RequestPath: tc.path}})
		assert.Equal(t, tc.ok, ok)
	}
	for _, target := range []string{"//bad", "https://origin.test.evil.test/x", "/a/../b", "/a%2fb", "/x?key=1", "/a#b", "https://elsewhere.test/v1/responses"} {
		invalid := ch
		invalid.OtherSettings = strings.Replace(ch.OtherSettings, "/custom/search", target, 1)
		require.Error(t, invalid.ValidateSettings(), target)
	}
	cfg.Routes[0].Auth.Name = "X-Other"
	ch.SetOtherSettings(dto.ChannelOtherSettings{CPR: &dto.CPRChannelConfig{Profile: "test"}, AdvancedCustom: cfg})
	require.Error(t, ch.ValidateSettings())
}
