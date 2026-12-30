// Package meshtest supplies verified, signed requests for handler tests.
// Production listeners derive VerifiedChains exclusively from mTLS.
package meshtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func Call(t testing.TB, handler http.Handler, from, to, path string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	u, err := url.Parse("spiffe://new-api/" + from)
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	r.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{PublicKey: pub, URIs: []*url.URL{u}}}}}
	token, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{
		"iss": from, "aud": to, "sub": path, "jti": uuid.NewString(), "iat": time.Now().Unix(), "exp": time.Now().Unix() + 25, "sha256": fmt.Sprintf("%x", sha256.Sum256(body)),
	}).SignedString(private)
	require.NoError(t, err)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	mesh.Handler(to, handler).ServeHTTP(w, r)
	return w
}
