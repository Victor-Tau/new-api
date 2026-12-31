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
	next := TransportSettings{AllowCache: true, MaxRawMiB: 32, MaxCacheMiB: 64, TTLSeconds: 30, MultiCopy: true, PrivateWS: true}
	var applied, legacy atomic.Bool
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/transfer/v1/capabilities", r.URL.Path)
		assert.Empty(t, r.Header.Get("Authorization"))
		c := capabilities{Version: 1, Epoch: strings.Repeat("a", 32), Transport: &TransportSettings{MaxRawMiB: defaultRawMiB, MaxCacheMiB: 128, TTLSeconds: 60}, MaxRaw: defaultRaw, MaxFrame: defaultRaw + headerSize, MaxZstd: maxEncoded, Routes: []string{"responses"}, Codecs: []string{"zstd", "identity"}}
		if applied.Load() {
			c.Epoch = strings.Repeat("b", 32)
			c.Cache = true
			c.TTL = 30000
			c.Multi = true
			c.WS = true
			c.Transport = &next
			c.MaxRaw = next.MaxRawMiB << 20
			c.MaxFrame = c.MaxRaw + headerSize
			c.Managed = true
		}
		b, err := common.Marshal(c)
		if legacy.Load() {
			b = []byte(strings.Replace(string(b), `"max_raw_mib":24,`, "", 1))
		}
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
	caData, err := os.ReadFile(dir + "/cert")
	require.NoError(t, err)
	keyData, err := os.ReadFile(dir + "/key")
	require.NoError(t, err)
	inline := managedProfile{config: cfg, CAPEM: string(caData), CertPEM: string(caData), KeyPEM: string(keyData)}
	encode := func() string {
		b, e := common.Marshal(managedManifest{Profiles: map[string]managedProfile{"west": inline}})
		require.NoError(t, e)
		return string(b)
	}
	require.False(t, ValidManifest(encode()))
	inline.CA, inline.Cert, inline.Key = "", "", ""
	require.NoError(t, InstallManifest(encode()))
	t.Cleanup(func() { installed = nil })
	_, err = Resolve("west", cfg.Origin)
	require.NoError(t, err)
	inline.KeyPEM = ""
	require.False(t, ValidManifest(encode()))
	installed = nil
	ctx := t.Context()
	assert.Equal(t, "unknown_profile", ChannelOptions(ctx, "east", cfg.Origin).Status)
	assert.Equal(t, "origin_mismatch", ChannelOptions(ctx, "west", "https://wrong.test").Status)
	p, err := ResolveGateway("west")
	require.NoError(t, err)
	path := dir + "/policy"
	legacy.Store(true)
	remote, epoch, _, err := p.RemoteTransport(ctx)
	require.NoError(t, err)
	assert.NotEmpty(t, epoch)
	assert.Nil(t, remote, "old receivers reject new configuration fields")
	assert.Equal(t, "ready", ChannelOptions(ctx, "west", cfg.Origin).Status)
	assert.Equal(t, "preflight_failed", p.syncPolicy(ctx, path, next, func(string) string {
		t.Fatal("must update the legacy gateway before writing policy")
		return ""
	}))
	legacy.Store(false)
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

func TestCPRLegacyApprovalDefaultsTo24MiB(t *testing.T) {
	path := t.TempDir() + "/policy"
	const before = `{"target":"west","settings":{"allow_cache":true,"max_cache_mib":32,"ttl_seconds":10}}`
	require.NoError(t, os.WriteFile(path, []byte(before), 0600))
	saved, err := readPolicy(path, "west")
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.Equal(t, 24, saved.MaxRawMiB)
	assert.True(t, saved.AllowCache)
	for _, value := range []string{"0", "-1", "65", "1.5"} {
		updated := strings.Replace(before, `"allow_cache"`, `"max_raw_mib":`+value+`,"allow_cache"`, 1)
		require.NoError(t, os.WriteFile(path, []byte(updated), 0600))
		_, err := readPolicy(path, "west")
		assert.ErrorIs(t, err, ErrProfile)
	}
}
