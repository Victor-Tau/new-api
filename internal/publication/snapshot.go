// Package publication projects approved platform drafts onto each subscriber.
// Each subscriber validates a complete version, never a sequence of patches.
package publication

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/modelmapping"
	"github.com/gorilla/websocket"
	"gorm.io/gorm"
)

type Channel struct {
	Execution     *Execution `json:"execution,omitempty"`
	Routing       *Routing   `json:"routing,omitempty"`
	ID            int        `json:"id"`
	Type          int        `json:"type"`
	Models        string     `json:"models"`
	ModelMapping  string     `json:"model_mapping,omitempty"`
	BaseURL       string     `json:"base_url,omitempty"`
	Variant       string     `json:"variant,omitempty"`
	CredentialRef string     `json:"credential_ref,omitempty"`
	Group         string     `json:"group,omitempty"`
	Priority      int64      `json:"priority,omitempty"`
	Weight        uint       `json:"weight,omitempty"`
}
type Snapshot struct {
	Target    string                   `json:"target"`
	Version   int64                    `json:"version"`
	ExpiresAt int64                    `json:"expires_at"`
	Channels  []Channel                `json:"channels"`
	Catalog   *model.PermissionCatalog `json:"catalog,omitempty"`
	Groups    []model.ModelGroupSpec   `json:"groups,omitempty"`
	Options   []model.Option           `json:"options,omitempty"`
}

type envelope struct {
	Checksum string            `json:"checksum"`
	Payload  common.RawMessage `json:"payload"`
}
type Receipt struct {
	Version  int64  `json:"version"`
	Checksum string `json:"checksum"`
}

type InstalledPolicy struct {
	ID   int    `gorm:"primaryKey;autoIncrement:false"`
	Body []byte `gorm:"not null"`
}

func init() {
	for _, site := range []string{domain.Retail, domain.Enterprise} {
		model.RegisterDomainTables(site, &InstalledPolicy{})
	}
}

func checksum(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

var (
	ValidateRoute  func(Channel) error
	active         atomic.Pointer[Snapshot]
	install        sync.Mutex
	gate           sync.RWMutex
	currentDigest  string
	retiredThrough int64 // floor retained when a legacy policy cannot be activated
	errInvalid     = errors.New("invalid configuration")
	errUnavailable = errors.New("no active configuration")
)

// Hold keeps the local authorization, pricing rules and route projection at a
// single version while a request uses them. Relay independently rechecks the
// version immediately before dispatch, including during a site rollout.
func Hold(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Responses acquires this lock per authenticated turn. Holding it
		// across an idle WebSocket would indefinitely block new policies.
		if websocket.IsWebSocketUpgrade(r) && r.Method == http.MethodGet && (strings.HasSuffix(r.URL.Path, "/v1/responses") || strings.HasSuffix(r.URL.Path, "/v1/realtime")) {
			next.ServeHTTP(w, r)
			return
		}
		release := HoldTurn()
		defer release()
		next.ServeHTTP(w, r)
	})
}

// HoldTurn pins the current policy for one turn of a persistent connection.
func HoldTurn() func() {
	gate.RLock()
	return gate.RUnlock
}

// Current returns an immutable snapshot. No synchronous platform dependency.
func Current() (*Snapshot, error) {
	s := active.Load()
	if s == nil || s.ExpiresAt <= time.Now().Unix() {
		return nil, errUnavailable
	}
	return s, nil
}

func (s *Snapshot) validate(target string) error {
	if s.Target != target || s.Version <= 0 || s.ExpiresAt <= 0 {
		return errInvalid
	}
	seen := map[int]bool{}
	for _, c := range s.Channels {
		if c.ID <= 0 || seen[c.ID] || !validType(c.Type) || c.Models == "" {
			return errInvalid
		}
		seen[c.ID] = true
		m, err := modelmapping.Parse(c.ModelMapping)
		if err != nil {
			return errInvalid
		}
		for _, name := range strings.Split(c.Models, ",") {
			if alias, err := modelmapping.Resolve(m, name); err != nil || name == "" || alias == "" {
				return errInvalid
			}
		}
		switch target {
		case domain.Relay:
			if c.Group != "" || c.Routing != nil || c.CredentialRef != fmt.Sprintf("CHANNEL_%d", c.ID) {
				return errInvalid
			}
		case domain.Retail, domain.Enterprise:
			row := c.siteChannel()
			settings, other := row.GetSetting(), row.GetOtherSettings()
			if c.CredentialRef != "" || c.BaseURL != "" || c.Execution != nil || c.Group == "" ||
				settings.ValidateRequestFilters() != nil || other.ForceServiceTier.Validate() != nil ||
				settings.ResponsesWebSocketRequired && !settings.ResponsesWebSocketEnabled ||
				constant.IsAdvancedCustomChannel(c.Type) && (other.AdvancedCustom == nil || len(other.AdvancedCustom.Routes) == 0) {
				return errInvalid
			}
		default:
			return errInvalid
		}
	}
	if target == domain.Relay && (len(s.Groups) != 0 || s.Catalog != nil) || target == domain.Retail && len(s.Groups) > 0 && s.Catalog == nil {
		return errInvalid
	}
	for _, g := range s.Groups {
		for _, id := range g.ChannelIDs {
			if !seen[id] {
				return errInvalid
			}
		}
	}
	if target == domain.Relay {
		if len(s.Options) > 0 {
			return errInvalid
		}
		return nil
	}
	return model.ValidatePublishedOptions(s.Options, target == domain.Retail)
}

func (s *Snapshot) routes() []model.Channel {
	channels := make([]model.Channel, 0, len(s.Channels))
	for _, c := range s.Channels {
		channels = append(channels, c.siteChannel())
	}
	return channels
}

func policyPath() string { return filepath.Join(os.Getenv("RELAY_STATE_DIR"), "policy.json") }

func persistFile(body []byte) error {
	return persistPrivateFile(policyPath(), body)
}

func persistPrivateFile(path string, body []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".policy-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(body); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func installVersion(target string, e envelope, restore bool) (Receipt, error) {
	var s Snapshot
	if checksum(e.Payload) != e.Checksum || common.DecodeStrictJSON(bytes.NewReader(e.Payload), &s) != nil {
		return Receipt{}, errInvalid
	}
	receipt := Receipt{s.Version, e.Checksum}
	install.Lock()
	defer install.Unlock()
	if s.Version <= retiredThrough || !restore && s.ExpiresAt <= time.Now().Unix() {
		return Receipt{}, errInvalid
	}
	if old := active.Load(); old != nil && s.Version <= old.Version {
		if old.Version == s.Version && currentDigest == e.Checksum {
			return receipt, nil
		}
		return Receipt{}, errInvalid
	}
	if s.validate(target) != nil {
		return Receipt{}, errInvalid
	}
	body, err := common.Marshal(e)
	if err != nil {
		return Receipt{}, err
	}
	var options []model.Option
	if target == domain.Relay {
		for _, c := range s.Channels {
			// A live revocation or replacement may outlast an older policy.
			// Restore its routing metadata so operators can still repair the slot.
			// Every execution resolves the key and exact destination afresh.
			if restore && ManagedChannel(c.ID) {
				continue
			}
			if ValidateRoute == nil || ValidateRoute(c) != nil {
				return Receipt{}, errInvalid
			}
		}
	} else {
		options, err = model.CompletePublishedOptions(s.Options, s.Target == domain.Retail)
		if err != nil {
			return Receipt{}, err
		}
	}
	gate.Lock()
	defer gate.Unlock()
	if !restore {
		if target == domain.Relay {
			err = persistFile(body)
		} else {
			err = model.DB.Transaction(func(tx *gorm.DB) error {
				if err := model.InstallPublishedPolicy(tx, s.routes(), s.Groups, options, s.Target == domain.Retail, s.Catalog); err != nil {
					return err
				}
				return tx.Save(&InstalledPolicy{ID: 1, Body: body}).Error
			})
		}
		if err != nil {
			return Receipt{}, err
		}
	}
	if target != domain.Relay {
		if err = model.ApplyPublishedOptions(options); err != nil {
			active.Store(nil)
			return Receipt{}, err
		}
	}
	active.Store(&s)
	currentDigest = e.Checksum
	return receipt, nil
}

func Register(mux *http.ServeMux) error {
	var body []byte
	switch domain.Current() {
	case domain.Relay:
		if os.Getenv("RELAY_STATE_DIR") == "" {
			return errInvalid
		}
		data, err := os.ReadFile(policyPath())
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		body = data
	case domain.Retail, domain.Enterprise:
		var row InstalledPolicy
		result := model.DB.Where("id = ?", 1).Limit(1).Find(&row)
		if result.Error != nil {
			return result.Error
		}
		body = row.Body
	default:
		return errInvalid
	}
	if len(body) != 0 {
		var e envelope
		if err := common.Unmarshal(body, &e); err != nil {
			return err
		}
		// Earlier releases always shipped executable extensions. Start the
		// management listener without activating that policy, so the platform
		// can replace it. Corrupt or otherwise invalid snapshots still fail.
		var previous struct {
			Target  string
			Version int64
			Plugins common.RawMessage
		}
		if checksum(e.Payload) == e.Checksum && common.Unmarshal(e.Payload, &previous) == nil && len(previous.Plugins) > 0 && previous.Target == domain.Current() && previous.Version > 0 {
			retiredThrough = previous.Version
			common.SysLog(common.LogText("Previous policy is incompatible. Publish a new configuration before serving traffic."))
		} else if _, err := installVersion(domain.Current(), e, true); err != nil {
			return err
		}
	}
	mux.HandleFunc("POST /configuration/apply", func(w http.ResponseWriter, r *http.Request) {
		var e envelope
		if mesh.Peer(r.Context()) != domain.Platform || common.DecodeStrictJSON(r.Body, &e) != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		ack, err := installVersion(domain.Current(), e, false)
		if err != nil {
			w.WriteHeader(http.StatusConflict)
			return
		}
		data, _ := common.Marshal(ack)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	})
	return nil
}
