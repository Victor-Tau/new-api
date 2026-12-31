package mesh

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServiceAndOperationAreBothRequired(t *testing.T) {
	key, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	from := &endpoint{name: domain.Platform, key: private}
	body := []byte(`{"user_id":12}`)
	const path = "/management/Retail.SetUserState"
	handler := Handler(domain.Retail, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, domain.Platform, Peer(r.Context()))
		assert.Empty(t, r.Header.Get("Cookie"))
		assert.Empty(t, r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusNoContent)
	}))
	run := func(service, token, route string, content []byte) int {
		req := httptest.NewRequest("POST", route, bytes.NewReader(content))
		req.Header.Set("Cookie", "browser=invalid")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Service", domain.Platform)
		if service != "" {
			u, err := url.Parse("spiffe://new-api/" + service)
			require.NoError(t, err)
			req.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{URIs: []*url.URL{u}, PublicKey: key}}}}
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w.Code
	}
	token, err := from.issue(domain.Retail, path, body)
	require.NoError(t, err)
	assert.Equal(t, 403, run("", token, path, body))
	assert.Equal(t, 403, run(domain.Enterprise, token, path, body))
	assert.Equal(t, 403, run(domain.Platform, token, path, []byte(`{"user_id":13}`)))
	assert.Equal(t, 403, run(domain.Platform, token, path+"2", body))
	wrong, err := from.issue(domain.Enterprise, path, body)
	require.NoError(t, err)
	assert.Equal(t, 403, run(domain.Platform, wrong, path, body))
	now := time.Now().Unix()
	for _, expiry := range []int64{now - 1, now + 90} {
		expired, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{"iss": domain.Platform, "aud": domain.Retail, "sub": path, "sha256": digest(body), "iat": now - 10, "exp": expiry, "jti": "test"}).SignedString(private)
		require.NoError(t, err)
		assert.Equal(t, 403, run(domain.Platform, expired, path, body))
	}
	assert.Equal(t, 204, run(domain.Platform, token, path, body))
	assert.Equal(t, 403, run(domain.Platform, token, path, body))
	assert.False(t, allowed(domain.Platform, domain.Relay, "/relay/execute"))
	assert.False(t, allowed(domain.Enterprise, domain.Retail, path))
	assert.False(t, allowed(domain.Retail, domain.Relay, "/configuration/apply"))
	assert.True(t, allowed(domain.Retail, domain.Relay, "/relay/execute"))
}

func TestMeshBodyLimit(t *testing.T) {
	before := constant.MaxRequestBodyMB
	t.Cleanup(func() { constant.MaxRequestBodyMB = before })
	for _, size := range []int{0, 128, 256} {
		constant.MaxRequestBodyMB = size
		raw := size
		if raw == 0 {
			raw = 128
		}
		assert.EqualValues(t, raw<<20+2*RelayHeaderLimit, BodyLimit("/relay/execute"))
		for _, path := range []string{"/relay/task/plan"} {
			assert.Greater(t, BodyLimit(path), int64(raw<<20)*16/9)
			assert.Less(t, BodyLimit(path), int64(raw<<20)*2)
		}
		for _, path := range []string{"/relay/plan", "/configuration/apply", "/relay/plugin/read"} {
			assert.EqualValues(t, 32<<20, BodyLimit(path))
		}
	}
}

func TestCallCountersByDestination(t *testing.T) {
	var counters callCounters
	counters.record(domain.Retail, "/management/Retail.Architecture")
	counters.record(domain.Enterprise, "/management/Org.Architecture")
	counters.record(domain.Retail, "/management/Retail.Logs")
	counters.record(domain.Relay, "/configuration/apply")
	counters.record(domain.Relay, RelaySocketPath)
	counters.record(domain.Relay, "/relay/execute")
	assert.EqualValues(t, 1, counters.retail.Load())
	assert.Zero(t, counters.enterprise.Load())
	assert.EqualValues(t, 3, counters.relay.Load())
}
