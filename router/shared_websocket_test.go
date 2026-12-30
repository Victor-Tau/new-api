package router

import (
	"crypto/tls"
	"crypto/x509"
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
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/meshtest"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A browser-facing WS, the mTLS site-to-relay socket and the provider WSS
// are separate connections. Only the original site process has a database.
func TestSharedSocketCutover(t *testing.T) {
	if os.Getenv("TEST_DOMAIN_DATABASES") != "1" {
		t.Skip("requires isolated domain PostgreSQL databases")
	}
	owner := os.Getenv("TEST_SOCKET_OWNER")
	if owner == "" {
		for _, site := range []string{domain.Retail, domain.Enterprise} {
			t.Run(site, func(t *testing.T) {
				cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSharedSocketCutover$")
				cmd.Env = append(os.Environ(), "TEST_SOCKET_OWNER="+site)
				out, err := cmd.CombinedOutput()
				require.NoError(t, err, "%s", out)
			})
		}
		return
	}
	prefix, key := setupSharedSite(t, owner)
	var dials, turns atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dials.Add(1)
		assert.Equal(t, "Bearer provider-credential", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("Cookie"))
		assert.Empty(t, r.Header.Get("X-Api-Key"))
		assert.Empty(t, r.Header.Get("X-Relay-Operation"))
		up := websocket.Upgrader{}
		ws, err := up.Upgrade(w, r, nil)
		if !assert.NoError(t, err) {
			return
		}
		defer ws.Close()
		if r.URL.Path == "/v1/realtime" {
			assert.Equal(t, "X-live", r.URL.Query().Get("model"))
			_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.created","session":{"id":"session1","model":"X-live"}}`))
			_, message, err := ws.ReadMessage()
			if !assert.NoError(t, err) || !assert.Contains(t, string(message), "response.create") {
				return
			}
			_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","event_id":"live_1","response":{"usage":{"input_tokens":8,"output_tokens":1,"total_tokens":9,"input_token_details":{"text_tokens":8},"output_token_details":{"text_tokens":1}}}}`))
			_, _, _ = ws.ReadMessage()
			return
		}
		assert.Equal(t, "/v1/responses", r.URL.Path)
		for {
			kind, body, err := ws.ReadMessage()
			if err != nil {
				return
			}
			assert.Equal(t, websocket.TextMessage, kind)
			var create struct{ Type, Model, Input string }
			assert.NoError(t, common.Unmarshal(body, &create))
			assert.Equal(t, "response.create", create.Type)
			assert.Equal(t, "X", create.Model)
			assert.Equal(t, "hello", create.Input)
			index := turns.Add(1)
			var token model.Token
			assert.NoError(t, model.DB.First(&token, key.Id).Error)
			if owner == domain.Enterprise {
				assert.EqualValues(t, 100, token.ReservedQuota)
			} else {
				assert.EqualValues(t, 700-100*index, token.RemainQuota)
			}
			finished := fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_%d","status":"completed","model":"X","output":[],"usage":{"input_tokens":100,"output_tokens":1,"total_tokens":101}}}`, index)
			if err := ws.WriteMessage(websocket.TextMessage, []byte(finished)); err != nil {
				return
			}
		}
	}))
	t.Cleanup(upstream.Close)
	startChatExecutor(t, upstream, owner)
	engine := gin.New()
	engine.Use(middleware.RequestId(), middleware.I18n())
	site := httptest.NewServer(publication.Hold(DomainRouter(engine, owner, WebAssets{})))
	t.Cleanup(site.Close)
	dial := func(path string) *websocket.Conn {
		ws, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(site.URL, "http")+"/"+prefix+"/v1/"+path, http.Header{"Authorization": {"Bearer sk-" + key.Key}, "Cookie": {"site-secret"}})
		require.NoError(t, err, "handshake: %v", resp)
		t.Cleanup(func() { ws.Close() })
		require.NoError(t, ws.SetReadDeadline(time.Now().Add(15*time.Second)))
		return ws
	}
	client := dial("responses")
	for range 2 {
		require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"X","input":"hello"}`)))
		_, reply, err := client.ReadMessage()
		require.NoError(t, err)
		require.Contains(t, string(reply), `"response.completed"`)
	}
	require.EqualValues(t, 1, dials.Load())
	require.EqualValues(t, 2, turns.Load())
	var token model.Token
	require.NoError(t, model.DB.First(&token, key.Id).Error)
	require.Zero(t, token.ReservedQuota)
	if owner == domain.Enterprise {
		var wallet model.OrganizationWallet
		require.NoError(t, model.DB.First(&wallet, key.OrganizationID).Error)
		assert.EqualValues(t, 500, wallet.Balance)
		assert.Zero(t, wallet.Reserved)
	} else {
		assert.EqualValues(t, 500, token.RemainQuota)
	}
	client.Close()
	realtime := dial("realtime?model=X-live")
	_, reply, err := realtime.ReadMessage()
	require.NoError(t, err)
	require.Contains(t, string(reply), `"session.created"`)
	require.EqualValues(t, 2, dials.Load())
	require.NoError(t, realtime.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create"}`)))
	_, reply, err = realtime.ReadMessage()
	require.NoError(t, err)
	require.Contains(t, string(reply), `"response.done"`)
	require.NoError(t, realtime.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second)))
	require.Eventually(t, func() bool {
		if owner == domain.Enterprise {
			var wallet model.OrganizationWallet
			return model.DB.First(&wallet, key.OrganizationID).Error == nil && wallet.Balance < 500 && wallet.Reserved == 0
		}
		var token model.Token
		return model.DB.First(&token, key.Id).Error == nil && token.RemainQuota < 500
	}, 8*time.Second, 100*time.Millisecond)

	cpr := dial("responses")
	require.NoError(t, cpr.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"X-cpr","input":"hello"}`)))
	_, reply, err = cpr.ReadMessage()
	require.NoError(t, err)
	require.Contains(t, string(reply), `"response.completed"`)
	require.EqualValues(t, 2, dials.Load(), "CPR private mode must not connect to the direct origin")
}

// Simulate the private CPR transport, including capability negotiation over
// HTTP/2 and the subsequent binary, mutually authenticated WSS transfer.
// Only the separate relay worker receives the profile and its TLS files.
func addCPRSocketFixture(t *testing.T, cmd *exec.Cmd, origin *httptest.Server, root string, save func(string, []byte) string) {
	t.Helper()
	cert, key := meshtest.Identity(t, domain.Relay)
	trust := x509.NewCertPool()
	require.True(t, trust.AppendCertsFromPEM(cert))
	peer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NotEmpty(t, r.TLS.VerifiedChains)
		switch r.URL.Path {
		case "/transfer/v1/capabilities":
			assert.Equal(t, 2, r.ProtoMajor)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":1,"epoch":"0123456789abcdef0123456789abcdef","routes":["responses"],"codecs":["identity","zstd"],"max_raw_bytes":1048576,"max_frame_bytes":2097152,"max_zstd_bytes":1048576,"private_ws":true}`))
		case "/transfer/v1/ws":
			assert.Equal(t, "Bearer cpr-private", r.Header.Get("Authorization"))
			assert.Empty(t, r.Header.Get("Cookie"))
			up := websocket.Upgrader{}
			ws, err := up.Upgrade(w, r, nil)
			if !assert.NoError(t, err) {
				return
			}
			defer ws.Close()
			kind, packet, err := ws.ReadMessage()
			if !assert.NoError(t, err) || !assert.Equal(t, websocket.BinaryMessage, kind) || !assert.Greater(t, len(packet), 148) {
				return
			}
			assert.Contains(t, string(packet[148:]), `"model":"X-cpr"`)
			_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp_cpr","status":"completed","model":"X-cpr","output":[],"usage":{"input_tokens":30,"output_tokens":2,"total_tokens":32}}}`))
			_, _, _ = ws.ReadMessage()
		default:
			http.NotFound(w, r)
		}
	}))
	peer.EnableHTTP2 = true
	peer.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: trust}
	peer.StartTLS()
	t.Cleanup(peer.Close)
	manifest, err := common.Marshal(gin.H{"profiles": gin.H{"test": gin.H{
		"origin": origin.URL, "origin_dial": origin.Listener.Addr().String(), "transfer": peer.URL, "transfer_dial": peer.Listener.Addr().String(),
		"ca_file": root, "cert_file": save("cpr.crt", cert), "key_file": save("cpr.key", key),
	}}})
	require.NoError(t, err)
	cmd.Env = append(cmd.Env, "CPR_TRANSFER_PROFILES_FILE="+save("cpr.json", manifest), "RELAY_UPSTREAM_CHANNEL_11="+fmt.Sprintf(`{"type":65,"base_url":%q,"key":"cpr-private","cpr_profile":"test"}`, origin.URL))
}
