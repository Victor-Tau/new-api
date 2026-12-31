package publication

import (
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/serviceconfig"
	"github.com/QuantumNous/new-api/model"
)

// Access to key material ends at the relay. A revocation remains authoritative
// even if the original environment is re-injected on the next boot.
type channelSlot struct {
	Revision   string
	Approved   string
	Blocked    bool
	Managed    bool
	Credential *credential
}

type CredentialInput struct {
	Keys           []string              `json:"keys"`
	AllowHTTP      bool                  `json:"allow_http"`
	AllowedOrigins []string              `json:"allowed_origins"`
	Disabled       []int                 `json:"disabled"`
	Mode           constant.MultiKeyMode `json:"mode"`
}

type CredentialState struct {
	Revision   string `json:"revision"`
	Origin     string `json:"origin"`
	Source     string `json:"source"`
	Count      int    `json:"count"`
	Blocked    bool   `json:"blocked"`
	Published  bool   `json:"published"`
	LocalBlock bool   `json:"local_block"`
}

func RelayDraft(row model.Channel) Channel { return projectChannel(row, domain.Relay) }
func slotName(id int) string               { return fmt.Sprintf("channel-%d", id) }

func readSlot(id int) (channelSlot, error) {
	var slot channelSlot
	if id <= 0 {
		return slot, errInvalid
	}
	if domain.Current() == domain.Relay && os.Getenv("RELAY_STATE_DIR") != "" {
		if _, err := serviceconfig.Load(slotName(id), &slot); err != nil {
			return slot, errInvalid
		}
	}
	return slot, nil
}

func (s channelSlot) secret(id int) (credential, error) {
	if s.Managed {
		if s.Credential == nil {
			return credential{}, errInvalid
		}
		return *s.Credential, nil
	}
	var secret credential
	if common.DecodeStrictJSON(strings.NewReader(os.Getenv(fmt.Sprintf("RELAY_UPSTREAM_CHANNEL_%d", id))), &secret) != nil {
		return credential{}, errInvalid
	}
	return secret, nil
}

func ManagedChannel(id int) bool {
	s, err := readSlot(id)
	return err == nil && s.Managed
}

func ChannelEnabled(id int) bool {
	s, err := readSlot(id)
	return err == nil && !s.Blocked && (!s.Managed || s.Credential != nil)
}

func credentialState(c Channel, s channelSlot) CredentialState {
	raw, _ := common.Marshal(c)
	state := CredentialState{Origin: c.relayChannel().GetBaseURL(), Revision: checksum(append(raw, s.Revision...)), Blocked: s.Blocked, Source: "missing"}
	if s.Managed {
		state.Source = "managed"
		if s.Credential == nil {
			state.Source = "revoked"
		}
	} else if os.Getenv("RELAY_UPSTREAM_"+c.CredentialRef) != "" {
		state.Source = "environment"
	}
	if secret, err := s.secret(c.ID); err == nil {
		if row, err := resolveCredential(c, secret); err == nil {
			state.Count = len(row.GetKeys())
		}
	}
	if snapshot, err := Current(); err == nil {
		for _, activeChannel := range snapshot.Channels {
			if c.ID == activeChannel.ID {
				other, _ := common.Marshal(activeChannel)
				state.Published = string(raw) == string(other)
				break
			}
		}
	}
	return state
}

func (input CredentialInput) bind(c Channel) (*credential, error) {
	row := c.relayChannel()
	if len(input.Keys) == 0 || len(input.Keys) > 65536 || input.Mode != "" && input.Mode != constant.MultiKeyModeRandom && input.Mode != constant.MultiKeyModePolling {
		return nil, errInvalid
	}
	for _, origin := range input.AllowedOrigins {
		u, err := url.Parse(origin)
		if err != nil || u.Hostname() == "" || u.User != nil || origin != u.Scheme+"://"+u.Host || u.Scheme != "https" && !(u.Scheme == "http" && input.AllowHTTP) {
			return nil, errInvalid
		}
	}
	secret := credential{BaseURL: row.GetBaseURL(), Type: c.Type, Keys: input.Keys, MultiKeyMode: input.Mode, AllowHTTP: input.AllowHTTP, AllowedOrigins: input.AllowedOrigins, Disabled: input.Disabled}
	if cpr := row.GetOtherSettings().CPR; cpr != nil {
		secret.CPRProfile = cpr.Profile
	}
	if _, err := resolveCredential(c, secret); err != nil {
		return nil, errInvalid
	}
	return &secret, nil
}

// Serialize mutations with background Codex rotations. Bind each approval to
// both the exact saved draft and the inventory revision seen by its author.
func ConfigureChannel(c Channel, action, revision string, input *CredentialInput) (CredentialState, error) {
	if domain.Current() != domain.Relay || os.Getenv("RELAY_STATE_DIR") == "" || c.ID <= 0 || !validType(c.Type) || c.CredentialRef != fmt.Sprintf("CHANNEL_%d", c.ID) || c.Routing != nil {
		return CredentialState{}, errInvalid
	}
	rotateCredential.Lock()
	defer rotateCredential.Unlock()
	s, err := readSlot(c.ID)
	if err != nil {
		return CredentialState{}, err
	}
	before := credentialState(c, s)
	if action == "inspect" {
		return before, nil
	}
	if revision != before.Revision || input != nil && action != "replace" {
		return CredentialState{}, errInvalid
	}
	switch action {
	case "replace":
		if input == nil {
			return CredentialState{}, errInvalid
		}
		s.Credential, err = input.bind(c)
		if err != nil {
			return CredentialState{}, err
		}
		s.Managed = true
		s.Approved = c.ExecutionDigest()
	case "revoke":
		s.Managed = true
		s.Credential = nil
	case "disable", "resume":
		s.Blocked = action == "disable"
	default:
		return CredentialState{}, errInvalid
	}
	s.Revision = common.NewRequestId()
	if err = serviceconfig.Store(slotName(c.ID), s); err != nil {
		return CredentialState{}, errInvalid
	}
	return credentialState(c, s), nil
}

// Only probe an already published route or the exact draft confirmed when
// this key was saved. A later draft editor cannot redirect a stored key.
func ProbeChannel(c Channel, revision string) (*model.Channel, error) {
	if domain.Current() != domain.Relay {
		return nil, errInvalid
	}
	slot, err := readSlot(c.ID)
	if err != nil || slot.Blocked {
		return nil, errInvalid
	}
	state := credentialState(c, slot)
	if state.Revision != revision || (!state.Published && (slot.Approved == "" || slot.Approved != c.ExecutionDigest())) {
		return nil, errInvalid
	}
	secret, err := slot.secret(c.ID)
	if err != nil {
		return nil, err
	}
	return resolveCredential(c, secret)
}
