package controller

import (
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/meshtest"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/internal/sharedrelay"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The executing peer rebuilds the GET using a declared read route. A request
// cannot override the upstream URL or choose another channel's project.
func checkRelayPluginRead(t *testing.T, mux *http.ServeMux) {
	const source = `
export const meta = {apiVersion:1,key:"private-catalog",name:"Catalog",version:"1.0.0",author:{name:"test"},
  relay:[{incoming_path:"/v1/chat/completions",upstream_path:"/chat",models:["chat"]}],
  channelConfig:{type:"object",properties:{project:{type:"string",title:"Project"}}},
  routes:[{method:"GET",path:"/v/:project/voices",type:"read",source:"upstream",matchParam:"project",build:"voices",render:"show"}]};
export const native = {
  voices(ctx) {return {path:"/catalog/"+ctx.params.project+"?mode="+encodeURIComponent(ctx.query.mode[0])}},
  show(ctx,res) {return res.body}
};
export function login(ctx) { return {type:"done",credential:{token:"renewed-secret"},headers:{Authorization:"Bearer renewed-secret"},label:"renewed",accountId:"demo"} }
export function refresh(ctx) { return {credential:{token:"rotated-token"},headers:{Authorization:"Bearer rotated-token"},expiresAt:utils.unixNow()+600} }
`
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/catalog/team?mode=en", r.URL.RequestURI())
		assert.Equal(t, "Bearer rotated-token", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"items":["one"]}`)
	}))
	defer server.Close()
	pki := filepath.Join(t.TempDir(), "test.crt")
	require.NoError(t, os.WriteFile(pki, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600))
	t.Setenv("SSL_CERT_FILE", pki)
	cred := jsplugin.Credential{Plugin: "private-catalog", Headers: map[string]string{"Authorization": "Bearer old-token"}, Data: common.RawMessage(`{"token":"old-token"}`), ExpiresAt: 1}
	line, err := cred.Line()
	require.NoError(t, err)
	secret, err := common.Marshal(gin.H{"base_url": server.URL, "type": constant.ChannelTypeTaskPlugin, "key": line})
	require.NoError(t, err)
	t.Setenv("RELAY_UPSTREAM_CHANNEL_42", string(secret))
	channel := publication.Channel{ID: 42, Models: "chat", CredentialRef: "CHANNEL_42", Type: constant.ChannelTypeTaskPlugin, BaseURL: server.URL,
		Execution: &publication.Execution{Groups: []string{"VIP0"}, Setting: new(`{"task_plugin_key":"private-catalog"}`), Settings: `{"plugin_config":{"project":"team"}}`}}
	snapshot := publication.Snapshot{Version: 2, Target: domain.Relay, Channels: []publication.Channel{channel}, ExpiresAt: time.Now().Add(time.Hour).Unix(),
		Plugins: publication.PluginPolicy{Overrides: []publication.Override{{Key: "private-catalog", Version: "1.0.0", APIVersion: jsplugin.APIVersion1, Source: source, SourceHash: sharedrelay.Digest([]byte(source))}}}}
	data, err := common.Marshal(snapshot)
	require.NoError(t, err)
	payload, err := common.Marshal(gin.H{"payload": common.RawMessage(data), "checksum": sharedrelay.Digest(data)})
	require.NoError(t, err)
	res := meshtest.Call(t, mux, domain.Platform, domain.Relay, "/configuration/apply", payload)
	require.Equal(t, 200, res.Code, res.Body.String())
	require.True(t, constant.TaskPluginEnabled)
	op := pluginReadRequest{Version: 2, ChannelID: 42, Group: "VIP0", Plugin: "private-catalog", Template: "/v/:project/voices", Params: map[string]string{"project": "team"}, Query: url.Values{"mode": {"en"}}}
	call := func(op pluginReadRequest) *httptest.ResponseRecorder {
		raw, err := common.Marshal(op)
		require.NoError(t, err)
		return meshtest.Call(t, mux, domain.Retail, domain.Relay, pluginReadPath, raw)
	}
	for _, bad := range []string{"other", "team/../other", "team%2fother"} {
		op.Params["project"] = bad
		require.Equal(t, 403, call(op).Code)
	}
	op.Params["project"] = "team"
	bad := op
	bad.Template = "https://arbitrary.example/"
	require.Equal(t, 403, call(bad).Code)
	bad = op
	bad.Group = "unknown"
	require.Equal(t, 403, call(bad).Code)
	for range 2 {
		reply := call(op)
		require.Equal(t, 200, reply.Code, reply.Body.String())
		require.JSONEq(t, `{"items":["one"]}`, reply.Body.String())
	}
	row, err := publication.RelayPluginChannel(42)
	require.NoError(t, err)
	require.Contains(t, row.Key, "rotated-token")
	require.NotContains(t, row.Key, "old-token")
	files, err := filepath.Glob(filepath.Join(os.Getenv("RELAY_STATE_DIR"), "plugin-*.bin"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	raw, err := os.ReadFile(files[0])
	require.NoError(t, err)
	require.NotContains(t, string(raw), "rotated-token")
	require.NoError(t, os.WriteFile(files[0], []byte("invalid"), 0600))
	_, err = publication.RelayPluginChannel(42)
	require.Error(t, err)
	require.NoError(t, os.WriteFile(files[0], raw, 0600))
	service.DisablePluginCredentialForLogin(42, "", false, true, row.Key)
	_, err = publication.RelayPluginChannel(42)
	require.Error(t, err)

	// Login-backed credentials are only available after the platform has
	// confirmed consumption of its single-use auth flow.
	secret, err = common.Marshal(gin.H{"base_url": server.URL, "type": constant.ChannelTypeTaskPlugin, "plugin": "private-catalog", "login_secret": "0123456789abcdef1234567890abcdef"})
	require.NoError(t, err)
	t.Setenv("RELAY_UPSTREAM_CHANNEL_42", string(secret))
	_, err = publication.RelayPluginChannel(42)
	require.Error(t, err)
	auth := service.RelayLoginOperation{ID: 42, Variant: channel.ExecutionDigest(), Plugin: "private-catalog", Login: jsplugin.LoginContext{State: "example-single-use-login"}}
	login := func(action string) *httptest.ResponseRecorder {
		auth.Action = action
		payload, err := common.Marshal(auth)
		require.NoError(t, err)
		reply := meshtest.Call(t, mux, domain.Platform, domain.Relay, service.RelayLoginPath, payload)
		require.NotContains(t, reply.Body.String(), "renewed-secret")
		return reply
	}
	require.Equal(t, 200, login("step").Code)
	_, err = publication.RelayPluginChannel(42)
	require.Error(t, err)
	require.Equal(t, 200, login("commit").Code)
	require.NotEqual(t, 200, login("commit").Code)
	require.Contains(t, login("list").Body.String(), "renewed")
	row, err = publication.RelayPluginChannel(42)
	require.NoError(t, err)
	require.Contains(t, row.Key, "renewed-secret")
}
