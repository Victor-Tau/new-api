// Package mesh authenticates the private API independently of browser sessions.
// Note: .agents/notes/implemented/architecture/2026-12-30-domain-services.md
package mesh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/sharedrelay/engine"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

// Only the two small, length-prefixed headers count against the execution
// envelope allowance. The task planning protocol has its own JSON limit.
const RelayHeaderLimit = 1 << 20

func RelayPayloadLimit() int64 {
	mb := int64(constant.MaxRequestBodyMB)
	if mb <= 0 {
		mb = 128
	}
	if mb > 1<<40 {
		return 0
	}
	return mb << 20
}

func BodyLimit(path string) int64 {
	if path != "/relay/execute" && path != "/relay/task/plan" {
		return 32 << 20
	}
	raw := RelayPayloadLimit()
	if raw == 0 {
		return 0
	}
	if path == "/relay/execute" {
		return raw + 2*RelayHeaderLimit
	}
	b64 := func(n int64) int64 { return (n + 2) / 3 * 4 }
	return b64(b64(raw)+(1<<20)) + (1 << 20)
}

const lifetime = 30 * time.Second

type peerKey struct{}

func Peer(ctx context.Context) string {
	name, _ := ctx.Value(peerKey{}).(string)
	return name
}

func allowed(from, to, path string) bool {
	site := to == domain.Retail || to == domain.Enterprise
	switch from {
	case domain.Platform:
		return site && (strings.HasPrefix(path, "/management/") || path == "/demo/request") ||
			(site || to == domain.Relay) && path == "/configuration/apply" ||
			to == domain.Relay && (path == "/configuration/channel" || path == "/configuration/plugin-login")
	case domain.Retail, domain.Enterprise:
		return to == domain.Relay && strings.HasPrefix(path, "/relay/")
	}
	return false
}

func identity(cert *x509.Certificate) string {
	if len(cert.URIs) != 1 {
		return ""
	}
	for _, name := range []string{domain.Retail, domain.Platform, domain.Enterprise, domain.Relay} {
		if cert.URIs[0].String() == "spiffe://new-api/"+name {
			return name
		}
	}
	return ""
}

type endpoint struct {
	name      string
	key       ed25519.PrivateKey
	config    *tls.Config
	clients   sync.Map
	mu        sync.Mutex
	spent     map[string]int64
	nextSweep int64
}

var local = sync.OnceValues(func() (*endpoint, error) {
	ca, err := os.ReadFile(os.Getenv("INTERNAL_CA_FILE"))
	if err != nil {
		return nil, fmt.Errorf("read internal CA: %w", err)
	}
	cert, err := tls.LoadX509KeyPair(os.Getenv("INTERNAL_CERT_FILE"), os.Getenv("INTERNAL_KEY_FILE"))
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	key, ok := cert.PrivateKey.(ed25519.PrivateKey)
	if !ok || cert.Leaf == nil || !pool.AppendCertsFromPEM(ca) || domain.Current() == "" || identity(cert.Leaf) != domain.Current() {
		return nil, errors.New("invalid internal CA, Ed25519 key or service URI")
	}
	config := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pool, Certificates: []tls.Certificate{cert}}
	return &endpoint{name: domain.Current(), key: key, config: config, spent: map[string]int64{}}, nil
})

type grant struct {
	jwt.RegisteredClaims
	Digest string `json:"sha256"`
}

func digest(parts ...[]byte) string {
	sum := sha256.New()
	for _, b := range parts {
		_, _ = sum.Write(b)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

func (e *endpoint) issue(target, path string, parts ...[]byte) (string, error) {
	now := time.Now()
	claims := grant{RegisteredClaims: jwt.RegisteredClaims{
		Issuer: e.name, Subject: path, Audience: jwt.ClaimStrings{target}, ID: uuid.NewString(),
		IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(lifetime)),
	}, Digest: digest(parts...)}
	return jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(e.key)
}

func (e *endpoint) peerTLS(target string) *tls.Config {
	cfg := e.config.Clone()
	cfg.VerifyConnection = func(state tls.ConnectionState) error {
		if len(state.VerifiedChains) == 0 || identity(state.VerifiedChains[0][0]) != target {
			return errors.New("wrong target service")
		}
		return nil
	}
	return cfg
}

func (e *endpoint) client(target string) *http.Client {
	if cached, ok := e.clients.Load(target); ok {
		return cached.(*http.Client)
	}
	cfg := e.peerTLS(target)
	client, _ := e.clients.LoadOrStore(target, &http.Client{
		Transport: &http.Transport{TLSClientConfig: cfg, TLSHandshakeTimeout: 10 * time.Second,
			DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			ResponseHeaderTimeout: 120 * time.Second, IdleConnTimeout: time.Minute, MaxIdleConnsPerHost: 16},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	})
	return client.(*http.Client)
}

// Do creates a fresh operation grant for each delivery. An application-level
// retry must reuse its original operation ID, never the bearer or user headers.
func Do(ctx context.Context, target, path string, body []byte) (*http.Response, error) {
	return do(ctx, target, path, "application/json", body)
}

// ExecuteRelay signs and sends the exact same sequence without building
// a second copy. Callers keep all three slices immutable until completion.
func ExecuteRelay(ctx context.Context, header, metadata, payload []byte) (*http.Response, error) {
	return do(ctx, domain.Relay, "/relay/execute", "application/octet-stream", header, metadata, payload)
}

func do(ctx context.Context, target, path, contentType string, parts ...[]byte) (*http.Response, error) {
	e, err := local()
	if err != nil {
		return nil, err
	}
	var size int64
	readers := make([]io.Reader, 0, len(parts))
	for _, part := range parts {
		if int64(len(part)) > BodyLimit(path)-size {
			return nil, errors.New("internal body too large")
		}
		size += int64(len(part))
		readers = append(readers, bytes.NewReader(part))
	}
	if !allowed(e.name, target, path) {
		return nil, errors.New("invalid internal operation")
	}
	root, err := url.Parse(os.Getenv("INTERNAL_" + strings.ToUpper(target) + "_URL"))
	if err != nil || root.Scheme != "https" || root.Hostname() == "" || root.User != nil || root.Path != "" || root.RawQuery != "" || root.Fragment != "" || root.ForceQuery {
		return nil, errors.New("invalid internal HTTPS origin")
	}
	root.Path = path
	reader := io.MultiReader(readers...)
	if len(readers) == 1 {
		reader = readers[0]
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, root.String(), reader)
	if err != nil {
		return nil, err
	}
	req.ContentLength = size
	token, err := e.issue(target, path, parts...)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)
	outgoing.record(target, path)
	return e.client(target).Do(req)
}

func (e *endpoint) consume(peer, path, token string, key ed25519.PublicKey, body []byte) bool {
	var g grant
	parsed, err := jwt.ParseWithClaims(token, &g, func(*jwt.Token) (any, error) { return key, nil },
		jwt.WithValidMethods([]string{"EdDSA"}), jwt.WithAudience(e.name), jwt.WithIssuer(peer), jwt.WithSubject(path), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if err != nil || !parsed.Valid || g.ID == "" || len(g.Audience) != 1 || g.IssuedAt == nil || g.ExpiresAt.Sub(g.IssuedAt.Time) > lifetime || g.Digest != digest(body) {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now().Unix()
	if now >= e.nextSweep {
		for id, exp := range e.spent {
			if exp <= now {
				delete(e.spent, id)
			}
		}
		e.nextSweep = now + 5
	}
	id := peer + ":" + g.ID
	if _, ok := e.spent[id]; ok || len(e.spent) >= 100000 || g.ExpiresAt.Unix() <= now {
		return false
	}
	e.spent[id] = g.ExpiresAt.Unix()
	return true
}

const RelaySocketPath = "/relay/websocket"
const socketHeader = "X-Relay-Operation"

// DialRelaySocket authenticates the exact handshake metadata with the same
// single-use grant and peer certificate checks as a POST. No caller-supplied
// URL or browser credential is accepted on this private connection.
func DialRelaySocket(ctx context.Context, body []byte) (*websocket.Conn, error) {
	e, err := local()
	if err != nil {
		return nil, err
	}
	root, err := url.Parse(os.Getenv("INTERNAL_RELAY_URL"))
	if err != nil || root.Scheme != "https" || root.Hostname() == "" || root.User != nil || root.Path != "" || root.RawQuery != "" || root.Fragment != "" || root.ForceQuery ||
		!allowed(e.name, domain.Relay, RelaySocketPath) || len(body) == 0 || len(body) > 16<<10 {
		return nil, errors.New("invalid internal socket")
	}
	root.Scheme, root.Path = "wss", RelaySocketPath
	token, err := e.issue(domain.Relay, RelaySocketPath, body)
	if err != nil {
		return nil, err
	}
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+token)
	headers.Set(socketHeader, base64.RawURLEncoding.EncodeToString(body))
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second, TLSClientConfig: e.peerTLS(domain.Relay)}
	outgoing.record(domain.Relay, RelaySocketPath)
	ws, response, err := dialer.DialContext(ctx, root.String(), headers)
	if err != nil && response != nil {
		response.Body.Close()
	}
	return ws, err
}

type relayBytesKey struct{}

// RelayBytes borrows a verified execute body only until ServeHTTP returns.
// Other operations retain the normal Reader API.
func RelayBytes(ctx context.Context) []byte {
	b, _ := ctx.Value(relayBytesKey{}).([]byte)
	return b
}

func (e *endpoint) protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket := r.URL.Path == RelaySocketPath
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || (!socket && r.Method != http.MethodPost) ||
			(socket && (r.Method != http.MethodGet || !websocket.IsWebSocketUpgrade(r) || r.ContentLength != 0 || len(r.Header.Values(socketHeader)) != 1)) || r.RequestURI != r.URL.Path || len(r.Header.Values("Authorization")) != 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		cert := r.TLS.VerifiedChains[0][0]
		peer := identity(cert)
		key, ok := cert.PublicKey.(ed25519.PublicKey)
		token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !bearer || !allowed(peer, e.name, r.URL.Path) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var body []byte
		var err error
		if socket {
			body, err = base64.RawURLEncoding.DecodeString(r.Header.Get(socketHeader))
			if err != nil || len(body) == 0 || len(body) > 16<<10 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		} else if r.URL.Path == "/relay/execute" {
			// Refuse chunked and oversized bodies before allocating. The two
			// authenticated site clients always set an exact length.
			n := r.ContentLength
			if n <= 0 || n > BodyLimit(r.URL.Path) || int64(int(n)) != n {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			var release func()
			body, release = engine.Buffer(int(n))
			if body == nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			defer release()
			_, err = io.ReadFull(r.Body, body)
			if err == nil {
				var b [1]byte
				if n, readErr := r.Body.Read(b[:]); n != 0 || readErr != io.EOF {
					err = errors.New("invalid relay content length")
				}
			}
			r = r.WithContext(context.WithValue(r.Context(), relayBytesKey{}, body))
		} else {
			body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, BodyLimit(r.URL.Path)))
		}
		if err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		if !e.consume(peer, r.URL.Path, token, key, body) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if socket {
			r.Header = http.Header{"Connection": {"Upgrade"}, "Upgrade": {"websocket"},
				"Sec-Websocket-Key":     {r.Header.Get("Sec-WebSocket-Key")},
				"Sec-Websocket-Version": {r.Header.Get("Sec-WebSocket-Version")}}
		} else {
			r.Header = http.Header{"Content-Type": {"application/json"}}
			if r.URL.Path == "/relay/execute" {
				r.Header.Set("Content-Type", "application/octet-stream")
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), peerKey{}, peer)))
	})
}

func Serve(ctx context.Context, mux *http.ServeMux) error {
	e, err := local()
	if err != nil {
		return err
	}
	addr := os.Getenv("INTERNAL_LISTEN")
	if addr == "" {
		return errors.New("INTERNAL_LISTEN required")
	}
	cfg := e.config.Clone()
	cfg.ClientAuth = tls.RequireAndVerifyClientCert
	cfg.ClientCAs = cfg.RootCAs
	srv := http.Server{Addr: addr, Handler: Handler(e.name, mux), TLSConfig: cfg, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10}
	stopped := make(chan struct{})
	go func() {
		<-ctx.Done()
		stop, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if srv.Shutdown(stop) != nil {
			_ = srv.Close()
		}
		close(stopped)
	}()
	err = srv.ListenAndServeTLS("", "")
	if errors.Is(err, http.ErrServerClosed) {
		<-stopped
		return nil
	}
	return err
}

// Handler verifies service operations after the listener has validated the
// client certificate chain. Only mount it on a mutually authenticated listener.
func Handler(target string, next http.Handler) http.Handler {
	e := &endpoint{name: target, spent: map[string]int64{}}
	return e.protect(next)
}

// Validate checks the local service identity before accepting public traffic.
func Validate() error { _, err := local(); return err }
