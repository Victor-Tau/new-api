// Package cprtransfer owns the protected transports, wire format and short lived
// indexes. No routing, customer authentication or billing state lives here.
package cprtransfer

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gorilla/websocket"
)

var (
	ErrProfile        = errors.New("invalid CPR profile")
	ErrProtocol       = errors.New("CPR transfer rejected")
	ErrOffline        = errors.New("CPR transfer unavailable")
	ErrUnknownProfile = errors.New("CPR profile not found in the server inventory")
	ErrOrigin         = errors.New("Base URL does not match the selected CPR profile")
)

type config struct {
	Origin       string `json:"origin"`
	OriginDial   string `json:"origin_dial"`
	Transfer     string `json:"transfer"`
	TransferDial string `json:"transfer_dial"`
	CA           string `json:"ca_file"`
	Cert         string `json:"cert_file"`
	Key          string `json:"key_file"`
	AllowCache   bool   `json:"allow_cache"`
	MaxRawMiB    *int   `json:"max_raw_mib,omitempty"`
}

type endpoint struct {
	host, address string
	tls           *tls.Config
}

type Profile struct {
	config
	Generation                       string
	name                             string
	targetID                         string
	policy                           *TransportSettings
	fingerprint                      digest
	Direct                           *http.Client
	private                          *http.Client
	originEndpoint, transferEndpoint endpoint
	mu                               sync.Mutex
	caps                             capabilities
	checkAfter                       time.Time
	lastErr                          error
}

var profiles = struct {
	sync.Mutex
	current map[string]*Profile
}{current: make(map[string]*Profile)}

// Read the whole manifest and credentials before choosing a generation. A
// partial rotation fails closed. In-flight clients keep their old pools.
func Resolve(name, origin string) (*Profile, error) {
	return resolve(name, origin, false)
}

func resolve(name, origin string, managed bool) (*Profile, error) {
	profiles.Lock()
	defer profiles.Unlock()
	var cfg config
	var b, ca, cert, key []byte
	if installed != nil {
		p, ok := installed.Profiles[name]
		if !ok {
			return nil, ErrUnknownProfile
		}
		cfg = p.config
		ca, cert, key = []byte(p.CAPEM), []byte(p.CertPEM), []byte(p.KeyPEM)
		b, _ = common.Marshal(cfg)
	} else {
		var err error
		b, err = os.ReadFile(os.Getenv("CPR_TRANSFER_PROFILES_FILE"))
		var manifest struct {
			Profiles map[string]config `json:"profiles"`
		}
		if err != nil || len(b) > 1<<20 || name == "" || common.Unmarshal(b, &manifest) != nil {
			return nil, ErrProfile
		}
		var ok bool
		cfg, ok = manifest.Profiles[name]
		if !ok {
			return nil, ErrUnknownProfile
		}
		for k, v := range profiles.current {
			if _, exists := manifest.Profiles[k]; !exists {
				v.Direct.CloseIdleConnections()
				v.private.CloseIdleConnections()
				delete(profiles.current, k)
			}
		}
		if ca, err = os.ReadFile(cfg.CA); err != nil {
			return nil, ErrProfile
		}
		if cert, err = os.ReadFile(cfg.Cert); err != nil {
			return nil, ErrProfile
		}
		if key, err = os.ReadFile(cfg.Key); err != nil {
			return nil, ErrProfile
		}
	}
	if !managed && cfg.Origin != origin {
		return nil, ErrOrigin
	}
	if cfg.Origin == cfg.Transfer || cfg.MaxRawMiB != nil && !validRawMiB(*cfg.MaxRawMiB) {
		return nil, ErrProfile
	}
	id := targetID(cfg, ca, cert)
	policy, err := readPolicy(policyFile(name), id)
	if err != nil {
		return nil, err
	}
	data, _ := common.Marshal(policy)
	generation := scope(string(b), name, string(ca), string(cert), string(key), string(data))

	old := profiles.current[name]
	if old != nil && old.fingerprint == generation {
		return old, nil
	}
	pool := x509.NewCertPool()
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil || !pool.AppendCertsFromPEM(ca) {
		return nil, ErrProfile
	}
	instance := randomID()
	p := &Profile{config: cfg, name: name, policy: policy, targetID: id, fingerprint: generation, Generation: hex.EncodeToString(instance[:])}
	p.originEndpoint, err = target(cfg.Origin, cfg.OriginDial, pool, nil)
	if err != nil {
		return nil, err
	}
	p.transferEndpoint, err = target(cfg.Transfer, cfg.TransferDial, pool, []tls.Certificate{pair})
	if err != nil {
		return nil, err
	}
	p.Direct = p.originEndpoint.client(false)
	p.private = p.transferEndpoint.client(true)
	if old != nil {
		old.Direct.CloseIdleConnections()
		old.private.CloseIdleConnections()
	}
	profiles.current[name] = p
	return p, nil
}

func target(raw, addr string, pool *x509.CertPool, certs []tls.Certificate) (endpoint, error) {
	u, err := url.Parse(raw)
	ip, e := netip.ParseAddrPort(addr)
	if err != nil || e != nil || u.User != nil || u.ForceQuery || strings.ContainsAny(raw, "{}?#") || ip.Port() == 0 || ip.Addr().Zone() != "" || u.Scheme != "https" || u.Hostname() == "" || raw != "https://"+u.Host ||
		!(ip.Addr().IsPrivate() || ip.Addr().IsLoopback() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip.Addr())) {
		return endpoint{}, ErrProfile
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return endpoint{net.JoinHostPort(u.Hostname(), port), addr, &tls.Config{ServerName: u.Hostname(), RootCAs: pool, Certificates: certs, MinVersion: tls.VersionTLS13}}, nil
}

func (e endpoint) dial(ctx context.Context, network, address string) (net.Conn, error) {
	if address != e.host {
		return nil, ErrProfile
	}
	d := net.Dialer{Timeout: 3 * time.Second}
	return d.DialContext(ctx, "tcp", e.address)
}

func (e endpoint) client(private bool) *http.Client {
	protocols := new(http.Protocols)
	protocols.SetHTTP2(true)
	protocols.SetHTTP1(!private)
	tr := &http.Transport{
		Protocols: protocols, DialContext: e.dial, TLSClientConfig: e.tls.Clone(),
		TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 95 * time.Second,
		IdleConnTimeout: 60 * time.Second, DisableCompression: true, MaxConnsPerHost: 2,
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type capabilities struct {
	Managed     bool               `json:"managed_policy"`
	Transport   *TransportSettings `json:"transport"`
	Version     int                `json:"version"`
	Epoch       string             `json:"epoch"`
	MaxRaw      int                `json:"max_raw_bytes"`
	MaxFrame    int                `json:"max_frame_bytes"`
	MaxZstd     int                `json:"max_zstd_bytes"`
	TTL         int                `json:"snapshot_ttl_ms"`
	Cache       bool               `json:"cache_enabled"`
	Routes      []string           `json:"routes"`
	Codecs      []string           `json:"codecs"`
	Multi       bool               `json:"multi_copy"`
	WS          bool               `json:"private_ws"`
	WSDelta     bool               `json:"ws_delta"`
	MovedImages bool               `json:"moved_images"`

	legacyTransport bool
}

func (p *Profile) Health(ctx context.Context) error {
	_, err := p.capabilities(ctx, true)
	return err
}

func (p *Profile) trip(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastErr = err
	p.checkAfter = time.Now().Add(2 * time.Second)
}

func (p *Profile) capabilities(ctx context.Context, force bool) (capabilities, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !force && time.Now().Before(p.checkAfter) {
		return p.caps, p.lastErr
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	p.lastErr = ErrProtocol
	p.checkAfter = time.Now().Add(2 * time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.Transfer+"/transfer/v1/capabilities", nil)
	if err != nil {
		return capabilities{}, ErrProfile
	}
	resp, err := p.private.Do(req)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			p.lastErr = ErrOffline
		}
		return capabilities{}, p.lastErr
	}
	defer resp.Body.Close()
	var c capabilities
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8193))
	if err != nil || resp.ProtoMajor != 2 || resp.StatusCode != 200 || len(b) > 8192 || common.Unmarshal(b, &c) != nil ||
		c.Version != 1 || !validID(c.Epoch) || !slices.Contains(c.Routes, "responses") || !slices.Contains(c.Codecs, "identity") || !slices.Contains(c.Codecs, "zstd") || c.MaxRaw < 1 || c.MaxFrame < 149 || c.MaxZstd <= 0 || (c.Cache && c.TTL <= 0) {
		return capabilities{}, ErrProtocol
	}
	if c.Transport != nil {
		if c.Transport.MaxRawMiB == 0 {
			c.legacyTransport = true
			c.Transport.MaxRawMiB = defaultRawMiB
		}
		if !c.Transport.Valid() {
			return capabilities{}, ErrProtocol
		}
	}
	// An interrupted sync or a manually changed receiver cannot expand
	// permissions. Keep the actual remote settings visible for reconciliation.
	if !p.MatchesTransport(c.Transport, c.Managed) {
		c.Cache = false
	}
	if p.policy != nil {
		c.Multi = c.Multi && p.policy.MultiCopy
		c.MovedImages = c.MovedImages && p.policy.MovedImages
		c.WS = c.WS && p.policy.PrivateWS
		if !p.policy.Chat {
			c.Routes = slices.DeleteFunc(c.Routes, func(route string) bool { return route == "chat/completions" })
		}
	}
	p.caps, p.lastErr, p.checkAfter = c, nil, time.Now().Add(10*time.Second)
	return c, nil
}

func validID(s string) bool {
	_, err := hex.DecodeString(s)
	return len(s) == 32 && err == nil && strings.ToLower(s) == s && s != strings.Repeat("0", 32)
}

func (p *Profile) WebSocket(ctx context.Context, private, fallback bool) (*websocket.Dialer, string, string, error) {
	e, raw, epoch := p.originEndpoint, p.Origin+"/v1/responses", ""
	if private {
		caps, err := p.capabilities(ctx, false)
		if err != nil && !(fallback && errors.Is(err, ErrOffline)) {
			return nil, "", "", err
		}
		if err == nil && caps.WS {
			e, raw, epoch = p.transferEndpoint, p.Transfer+"/transfer/v1/ws", caps.Epoch
		}
	}
	cfg := e.tls.Clone()
	cfg.NextProtos = []string{"http/1.1"}
	return &websocket.Dialer{NetDialContext: e.dial, TLSClientConfig: cfg, HandshakeTimeout: 5 * time.Second}, "wss" + raw[5:], epoch, nil
}

func randomID() (v [16]byte) { rand.Read(v[:]); return }
