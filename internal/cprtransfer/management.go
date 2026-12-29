package cprtransfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/QuantumNous/new-api/common"
)

// TransportSettings is the only writable subset of a managed profile. Origin,
// dial addresses and trust material always come from the read-only inventory.
type TransportSettings struct {
	AllowCache  bool `json:"allow_cache"`
	MaxRawMiB   int  `json:"max_raw_mib"`
	MaxCacheMiB int  `json:"max_cache_mib"`
	TTLSeconds  int  `json:"ttl_seconds"`
	MultiCopy   bool `json:"multi_copy"`
	MovedImages bool `json:"moved_images"`
	Chat        bool `json:"chat"`
	PrivateWS   bool `json:"private_ws"`
}

func validRawMiB(n int) bool {
	return n >= 1 && n <= 64
}

func (s TransportSettings) Valid() bool {
	return validRawMiB(s.MaxRawMiB) && s.MaxCacheMiB >= 1 && s.MaxCacheMiB <= 128 && s.TTLSeconds >= 1 && s.TTLSeconds <= 60
}

type approval struct {
	Target   string            `json:"target"`
	Settings TransportSettings `json:"settings"`
}

func policyFile(name string) string {
	key := sha256.Sum256([]byte(name))
	return filepath.Join("/data/cpr-policies", hex.EncodeToString(key[:])+".json")
}

func targetID(cfg config, ca, cert []byte) string {
	data, _ := common.Marshal(cfg)
	h := sha256.New()
	h.Write(data)
	h.Write(ca)
	h.Write(cert)
	return hex.EncodeToString(h.Sum(nil))
}

func readPolicy(path, target string) (*TransportSettings, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var a approval
	// Older approvals predate the configurable raw limit.
	a.Settings.MaxRawMiB = defaultRawMiB
	if err != nil || len(b) > 2048 || common.Unmarshal(b, &a) != nil || !a.Settings.Valid() {
		return nil, ErrProfile
	}
	if a.Target != target {
		return nil, nil
	}
	return &a.Settings, nil
}

func (p *Profile) maxRawBytes() int {
	if p.policy != nil {
		return p.policy.MaxRawMiB << 20
	}
	if p.MaxRawMiB != nil {
		return *p.MaxRawMiB << 20
	}
	return defaultRaw
}

func (p *Profile) CacheAllowed() bool {
	if p.policy != nil {
		return p.policy.AllowCache
	}
	return p.AllowCache
}

// A remote policy cannot grant local cache permission. Older standalone
// receivers advertise only the effective cache bit, without managed settings.
func (p *Profile) MatchesTransport(remote *TransportSettings, managed bool) bool {
	if managed != (p.policy != nil) {
		return false
	}
	if managed {
		return remote != nil && *p.policy == *remote
	}
	return remote == nil || (p.AllowCache == remote.AllowCache && p.maxRawBytes() == remote.MaxRawMiB<<20)
}

func (p *Profile) Policy() (TransportSettings, bool) {
	if p.policy == nil {
		return TransportSettings{}, false
	}
	return *p.policy, true
}

// Stage the local approval before touching the remote service. A failed
// install leaves the existing generation intact. Recheck the actual mTLS
// receiver and the operator profile before atomically activating the policy.
func (p *Profile) Sync(ctx context.Context, next TransportSettings, apply func(epoch string) string) string {
	return p.syncPolicy(ctx, policyFile(p.name), next, apply)
}

func (p *Profile) syncPolicy(ctx context.Context, path string, next TransportSettings, apply func(string) string) string {
	before, err := p.capabilities(ctx, true)
	if err != nil || before.Transport == nil || before.legacyTransport || !next.Valid() {
		return "preflight_failed"
	}
	data, err := common.Marshal(approval{p.targetID, next})
	dir := filepath.Dir(path)
	if err != nil || os.MkdirAll(dir, 0700) != nil {
		return "local_failed"
	}
	tmp, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return "local_failed"
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err != nil || closeErr != nil {
		return "local_failed"
	}
	if result := apply(before.Epoch); result != "success" {
		return result
	}
	after, err := p.capabilities(ctx, true)
	if err != nil || !after.Managed || after.Epoch == before.Epoch || after.Transport == nil || after.legacyTransport || *after.Transport != next || after.MaxRaw != next.MaxRawMiB<<20 {
		return "sync_failed"
	}
	current, err := Resolve(p.name, p.Origin)
	if err != nil || current != p || os.Rename(tmp.Name(), path) != nil {
		return "sync_failed"
	}
	return "success"
}

// ResolveGateway derives its origin exclusively from the deployment profile.
func ResolveGateway(name string) (*Profile, error) {
	return resolve(name, "", true)
}

func (p *Profile) RemoteTransport(ctx context.Context) (*TransportSettings, string, bool, error) {
	c, err := p.capabilities(ctx, true)
	// Older gateways reject unknown policy fields. Keep serving traffic, but
	// require an update before exposing configuration writes.
	if c.legacyTransport {
		return nil, c.Epoch, c.Managed, err
	}
	return c.Transport, c.Epoch, c.Managed, err
}

type ChannelCapabilities struct {
	Status      string `json:"status"`
	Cache       bool   `json:"cache"`
	Observe     bool   `json:"observe"`
	MultiCopy   bool   `json:"multi_copy"`
	MovedImages bool   `json:"moved_images"`
	Chat        bool   `json:"chat"`
	PrivateWS   bool   `json:"private_ws"`
	WSDelta     bool   `json:"ws_delta"`
}

func ChannelOptions(ctx context.Context, name, origin string) ChannelCapabilities {
	p, err := Resolve(name, origin)
	switch {
	case errors.Is(err, ErrOrigin):
		return ChannelCapabilities{Status: "origin_mismatch"}
	case errors.Is(err, ErrUnknownProfile):
		return ChannelCapabilities{Status: "unknown_profile"}
	case err != nil:
		return ChannelCapabilities{Status: "invalid_profile"}
	}
	c, err := p.capabilities(ctx, false)
	options := ChannelCapabilities{Observe: p.CacheAllowed(), Status: "unavailable"}
	if err != nil {
		return options
	}
	options.Status = "ready"
	options.Cache = options.Observe && c.Cache
	options.Chat = slices.Contains(c.Routes, "chat/completions")
	options.PrivateWS = c.WS
	options.MultiCopy = options.Cache && c.Multi
	options.MovedImages = options.Cache && c.MovedImages
	options.WSDelta = options.Cache && c.WSDelta
	if !p.MatchesTransport(c.Transport, c.Managed) {
		options.Status = "out_of_sync"
	}
	return options
}
