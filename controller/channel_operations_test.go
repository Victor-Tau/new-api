package controller

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/meshtest"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/internal/sharedrelay"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPlatformChannelDraft(t *testing.T) {
	db := modelManagementDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	save := func(method, raw string) bool {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Set("role", common.RoleRootUser)
		c.Set("id", 1)
		c.Request = httptest.NewRequest(method, "/api/channel/", strings.NewReader(raw))
		SaveRouteDraft(c)
		if rec.Code != http.StatusOK {
			return false
		}
		var result struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
		if !result.Success {
			t.Log(rec.Body.String())
		}
		return result.Success
	}
	require.False(t, save("POST", `{"mode":"single","channel":{"name":"bad","group":"VIP0","type":14,"models":"test","key":"refuse"}}`))
	row := model.Channel{Name: "Claude", Type: constant.ChannelTypeAnthropic, Group: "VIP0", Models: "test", Setting: new(`{"request_types":["sse"]}`),
		OtherSettings: `{"allow_speed":true}`, HeaderOverride: new(`{"X-Example":"test"}`), ModelMapping: new(`{"test":"internal"}`),
		OpenAIOrganization: new("org"), Balance: 5, OtherInfo: "ignored", UsedQuota: 6}
	data, err := common.Marshal(AddChannelRequest{Mode: "multi_to_single", MultiKeyMode: constant.MultiKeyModePolling, Channel: &row})
	require.NoError(t, err)
	require.True(t, save("POST", string(data)))
	var saved model.Channel
	require.NoError(t, db.First(&saved).Error)
	require.Equal(t, constant.ChannelTypeAnthropic, saved.Type)
	require.Equal(t, model.UnassignedChannelGroup, saved.Group)
	require.NoError(t, db.AutoMigrate(&model.ModelGroupChannel{}))
	links := []model.ModelGroupChannel{{ModelGroupID: 1, ChannelID: saved.Id}, {ModelGroupID: 2, ChannelID: saved.Id}}
	require.NoError(t, db.Create(&links).Error)
	require.True(t, save("PUT", fmt.Sprintf(`{"id":%d,"group":"forged"}`, saved.Id)))
	var actual []model.ModelGroupChannel
	require.NoError(t, db.Order("model_group_id").Find(&actual).Error)
	assert.Equal(t, links, actual)
	require.NoError(t, db.First(&saved, saved.Id).Error)
	assert.Equal(t, model.UnassignedChannelGroup, saved.Group)
	require.True(t, saved.ChannelInfo.IsMultiKey)
	require.Equal(t, constant.MultiKeyModePolling, saved.ChannelInfo.MultiKeyMode)
	require.Empty(t, saved.Key)
	require.Zero(t, saved.Balance)
	require.Zero(t, saved.UsedQuota)
	require.Empty(t, saved.OtherInfo)
	require.False(t, save("PUT", fmt.Sprintf(`{"id":%d,"key":"forbidden"}`, saved.Id)))
	require.True(t, save("PUT", fmt.Sprintf(`{"id":%d,"name":"edited","weight":23,"multi_key_mode":"random"}`, saved.Id)))
	require.NoError(t, db.First(&saved, saved.Id).Error)
	require.Equal(t, "edited", saved.Name)
	require.Equal(t, constant.MultiKeyModeRandom, saved.ChannelInfo.MultiKeyMode)
	require.EqualValues(t, 23, saved.GetWeight())
	require.Equal(t, row.Setting, saved.Setting)
	require.Equal(t, row.OtherSettings, saved.OtherSettings)
	require.Equal(t, row.HeaderOverride, saved.HeaderOverride)
	require.Equal(t, row.OpenAIOrganization, saved.OpenAIOrganization)
	require.Equal(t, row.GetModelMapping(), saved.GetModelMapping())
}

func TestSharedChannelOperations(t *testing.T) {
	// A relay has a fixed identity for its lifetime and no site DB.
	if os.Getenv("TEST_RELAY_OPERATIONS") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSharedChannelOperations$")
		cmd.Env = append(os.Environ(), "TEST_RELAY_OPERATIONS=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return
	}
	domain.Set(domain.Relay)
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	gin.SetMode(gin.ReleaseMode)
	require.NoError(t, i18n.Init())
	service.InitHttpClient()
	ratio_setting.InitRatioSettings()
	mux := http.NewServeMux()
	t.Setenv("RELAY_STATE_DIR", t.TempDir())
	t.Setenv("RELAY_DISABLED_CHANNELS_FILE", "")
	const key = "provider-only-secret"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer "+key, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"example"}]}`)
		case "/v1/dashboard/billing/subscription":
			_, _ = io.WriteString(w, `{"hard_limit_usd":30}`)
		case "/v1/dashboard/billing/usage":
			_, _ = io.WriteString(w, `{"total_usage":100}`)
		case "/v1/chat/completions":
			_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","model":"example","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":2,"total_tokens":4}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	t.Setenv("RELAY_UPSTREAM_CHANNEL_3", fmt.Sprintf(`{"base_url":%q,"allow_http":true,"key":%q}`, upstream.URL, key))
	publication.ValidateRoute = sharedrelay.ValidateRoute
	require.NoError(t, publication.Register(mux))
	RegisterChannelOperations(mux)
	route := publication.Channel{ID: 3, Models: "example", Type: constant.ChannelTypeOpenAI, BaseURL: upstream.URL, CredentialRef: "CHANNEL_3", Execution: &publication.Execution{}}
	snapshot := publication.Snapshot{Version: 1, Target: domain.Relay, ExpiresAt: time.Now().Add(time.Hour).Unix(), Channels: []publication.Channel{route}}
	data, err := common.Marshal(snapshot)
	require.NoError(t, err)
	payload, err := common.Marshal(gin.H{"payload": common.RawMessage(data), "checksum": sharedrelay.Digest(data)})
	require.NoError(t, err)
	require.Equal(t, 200, meshtest.Call(t, mux, domain.Platform, domain.Relay, "/configuration/apply", payload).Code)
	for _, action := range []string{"inventory", "models", "balance", "test"} {
		t.Run(action, func(t *testing.T) {
			body, err := common.Marshal(channelOperation{Action: action, ID: 3, Type: constant.ChannelTypeOpenAI, Variant: route.ExecutionDigest(), Model: "example"})
			require.NoError(t, err)
			call := func(peer string, raw []byte) *httptest.ResponseRecorder {
				return meshtest.Call(t, mux, peer, domain.Relay, channelOperationPath, raw)
			}
			require.Equal(t, 403, call(domain.Retail, body).Code)
			require.Equal(t, 403, call(domain.Enterprise, body).Code)
			require.Equal(t, 409, call(domain.Platform, bytes.Replace(body, []byte(route.ExecutionDigest()), []byte("stale"), 1)).Code)
			res := call(domain.Platform, body)
			require.Equal(t, 200, res.Code)
			require.NotContains(t, res.Body.String(), key)
			var result channelOperationResult
			require.NoError(t, common.DecodeStrictJSON(res.Body, &result))
			switch action {
			case "balance":
				require.NotNil(t, result.Balance)
				require.EqualValues(t, 29, *result.Balance)
			case "inventory":
				require.Equal(t, 1, result.KeyCount)
			case "models":
				require.Equal(t, []string{"example"}, result.Models)
			}
		})
	}

	RegisterServiceConfiguration(mux)
	change := func(from, action, revision string, input *publication.CredentialInput, status int) publication.CredentialState {
		t.Helper()
		raw, err := common.Marshal(configMessage{Command: configCommand{Service: domain.Relay, ChannelID: 3, Action: action, Revision: revision, Credential: input}, Draft: &route})
		require.NoError(t, err)
		res := meshtest.Call(t, mux, from, domain.Relay, configurationPath, raw)
		require.Equal(t, status, res.Code)
		require.NotContains(t, res.Body.String(), key)
		var state publication.CredentialState
		if status == 200 {
			require.NoError(t, common.DecodeStrictJSON(res.Body, &state))
		}
		return state
	}
	state := change(domain.Platform, "inspect", "", nil, 200)
	require.Equal(t, "environment", state.Source)
	require.True(t, state.Published)
	input := &publication.CredentialInput{Keys: []string{key}}
	change(domain.Retail, "replace", state.Revision, input, 403)
	change(domain.Enterprise, "replace", state.Revision, input, 403)
	change(domain.Platform, "replace", state.Revision, input, 409)
	input.AllowHTTP = true
	before := state
	state = change(domain.Platform, "replace", state.Revision, input, 200)
	require.Equal(t, "managed", state.Source)
	require.Equal(t, 1, state.Count)
	change(domain.Platform, "revoke", before.Revision, nil, 409)
	change(domain.Platform, "probe", state.Revision, nil, 200)
	state = change(domain.Platform, "disable", state.Revision, nil, 200)
	require.False(t, sharedrelay.ChannelAllowed(3))
	change(domain.Platform, "probe", state.Revision, nil, 409)
	state = change(domain.Platform, "resume", state.Revision, nil, 200)
	require.True(t, sharedrelay.ChannelAllowed(3))
	input.Keys = []string{"replacement"}
	state = change(domain.Platform, "replace", state.Revision, input, 200)
	row, err := publication.ResolveChannel(route)
	require.NoError(t, err)
	require.Equal(t, "replacement", row.Key)
	changed := route
	changed.BaseURL = "https://other.example"
	_, err = publication.ResolveChannel(changed)
	require.Error(t, err)
	state = change(domain.Platform, "revoke", state.Revision, nil, 200)
	require.Equal(t, "revoked", state.Source)
	_, err = publication.ResolveChannel(route)
	require.Error(t, err)
	require.False(t, sharedrelay.ChannelAllowed(3))
}
