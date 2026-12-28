package cprtransfer

import (
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCPRPolicyActivationRequiresMatchingNewReceiver(t *testing.T) {
	dir := t.TempDir()
	next := TransportSettings{AllowCache: true, MaxCacheMiB: 64, TTLSeconds: 30, MultiCopy: true, PrivateWS: true}
	var applied atomic.Bool
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/transfer/v1/capabilities", r.URL.Path)
		assert.Empty(t, r.Header.Get("Authorization"))
		c := capabilities{Version: 1, Epoch: strings.Repeat("a", 32), Transport: &TransportSettings{MaxCacheMiB: 128, TTLSeconds: 60}, MaxRaw: maxRaw, MaxFrame: maxRaw + headerSize, MaxZstd: maxEncoded, Routes: []string{"responses"}, Codecs: []string{"zstd", "identity"}}
		if applied.Load() {
			c.Epoch = strings.Repeat("b", 32)
			c.Cache = true
			c.TTL = 30000
			c.Multi = true
			c.WS = true
			c.Transport = &next
			c.Managed = true
		}
		b, err := common.Marshal(c)
		if assert.NoError(t, err) {
			_, _ = w.Write(b)
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	pair := server.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(dir+"/cert", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}), 0600))
	require.NoError(t, os.WriteFile(dir+"/key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600))
	cfg := config{Origin: "https://origin.test", OriginDial: "127.0.0.1:443", Transfer: "https://example.com", TransferDial: server.Listener.Addr().String(), Cert: dir + "/cert", CA: dir + "/cert", Key: dir + "/key"}
	data, err := common.Marshal(map[string]map[string]config{"profiles": {"west": cfg}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(dir+"/profiles", data, 0600))
	t.Setenv("CPR_TRANSFER_PROFILES_FILE", dir+"/profiles")
	ctx := t.Context()
	assert.Equal(t, "unknown_profile", ChannelOptions(ctx, "east", cfg.Origin).Status)
	assert.Equal(t, "origin_mismatch", ChannelOptions(ctx, "west", "https://wrong.test").Status)
	p, err := ResolveGateway("west")
	require.NoError(t, err)
	path := dir + "/policy"
	assert.Equal(t, "rolled_back", p.syncPolicy(ctx, path, next, func(string) string { return "rolled_back" }))
	assert.Equal(t, "sync_failed", p.syncPolicy(ctx, path, next, func(string) string { return "success" }))
	assert.NoFileExists(t, path)
	require.Equal(t, "success", p.syncPolicy(ctx, path, next, func(epoch string) string {
		assert.Equal(t, strings.Repeat("a", 32), epoch)
		applied.Store(true)
		return "success"
	}))
	saved, err := readPolicy(path, p.targetID)
	require.NoError(t, err)
	require.Equal(t, &next, saved)
	assert.False(t, p.CacheAllowed(), "the old profile must not inherit the new approval")
	assert.Equal(t, "out_of_sync", ChannelOptions(ctx, "west", cfg.Origin).Status)
	foreign, err := readPolicy(path, "another target")
	require.NoError(t, err)
	assert.Nil(t, foreign)
}
