package publication

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
)

// A login-backed provider has an approved origin and a relay-only storage
// secret before the first browser authorization. No traffic can use that
// channel until at least one credential is available.
var ErrLoginRequired = errors.New("provider login required")

func loginInventory(row *model.Channel, secret credential) ([]string, error) {
	if row.Type != constant.ChannelTypeTaskPlugin || secret.Type != row.Type || len(secret.LoginSecret) < 32 || secret.Plugin == "" ||
		secret.Plugin != row.GetSetting().TaskPluginKey || secret.BaseURL != row.GetBaseURL() || secret.Key != "" || len(secret.Keys) != 0 {
		return nil, errInvalid
	}
	path, aead, err := credentialSlot(row, -1, secret.LoginSecret)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || len(data) > 16<<20 {
		return nil, errInvalid
	}
	plain, err := aead.Open(nil, nil, data, nil)
	var lines []string
	if err != nil || common.Unmarshal(plain, &lines) != nil {
		return nil, errInvalid
	}
	for _, line := range lines {
		value, ok := jsplugin.ParseCredential(line)
		if !ok || value.Plugin != secret.Plugin {
			return nil, errInvalid
		}
	}
	return lines, nil
}

func saveLoginInventory(row *model.Channel, secret credential, lines []string) error {
	path, aead, err := credentialSlot(row, -1, secret.LoginSecret)
	if err != nil {
		return err
	}
	plain, err := common.Marshal(lines)
	if err != nil || len(plain) > 15<<20 {
		return errInvalid
	}
	return persistPrivateFile(path, aead.Seal(nil, nil, plain, nil))
}

func loginRoute(id int, variant string) (*model.Channel, credential, error) {
	var secret credential
	s, err := Current()
	if domain.Current() != domain.Relay || err != nil {
		return nil, secret, errInvalid
	}
	for _, route := range s.Channels {
		if route.ID != id || route.ExecutionDigest() != variant || route.Type != constant.ChannelTypeTaskPlugin {
			continue
		}
		row := route.relayChannel()
		if common.DecodeStrictJSON(strings.NewReader(os.Getenv(fmt.Sprintf("RELAY_UPSTREAM_CHANNEL_%d", id))), &secret) != nil {
			return nil, secret, errInvalid
		}
		lines, err := loginInventory(row, secret)
		if err != nil {
			return nil, secret, err
		}
		row.Keys = lines
		row.Key = strings.Join(lines, "\n")
		row.ChannelInfo.IsMultiKey = len(lines) > 1 || row.ChannelInfo.MultiKeyMode != ""
		row.ChannelInfo.MultiKeySize = len(lines)
		return row, secret, nil
	}
	return nil, secret, errInvalid
}

func RelayLoginChannel(id int, variant string) (*model.Channel, error) {
	row, _, err := loginRoute(id, variant)
	return row, err
}

// StoreLogin only accepts a provider-issued credential after the platform
// has consumed the original, session-bound authorization flow.
func StoreLogin(id int, variant string, index *int, add bool, value jsplugin.Credential) (int, error) {
	rotateCredential.Lock()
	defer rotateCredential.Unlock()
	row, secret, err := loginRoute(id, variant)
	if err != nil || value.Plugin != secret.Plugin {
		return 0, errInvalid
	}
	pos := 0
	if index != nil {
		if *index < 0 || *index >= len(row.Keys) || add {
			return 0, errInvalid
		}
		pos = *index
	} else if add || row.ChannelInfo.IsMultiKey {
		pos = len(row.Keys)
	}
	if value.AccountID != "" {
		s, err := Current()
		if err != nil {
			return 0, err
		}
		for _, candidate := range s.Channels {
			if candidate.Type != row.Type {
				continue
			}
			draft := candidate.relayChannel()
			if draft.GetSetting().TaskPluginKey != value.Plugin {
				continue
			}
			other, err := ResolveChannel(candidate)
			if errors.Is(err, ErrLoginRequired) {
				other, err = RelayLoginChannel(candidate.ID, candidate.ExecutionDigest())
			}
			if err != nil {
				return 0, err
			}
			for slot, line := range other.Keys {
				before, ok := jsplugin.ParseCredential(line)
				if !ok {
					continue
				}
				if candidate.ID == id && slot == pos {
					if index != nil && before.AccountID != "" && before.AccountID != value.AccountID {
						return 0, errInvalid
					}
				} else if before.AccountID == value.AccountID {
					return 0, errInvalid
				}
			}
		}
	}
	line, err := value.Line()
	if err != nil {
		return 0, err
	}
	lines := slices.Clone(row.Keys)
	if pos == len(lines) {
		lines = append(lines, line)
	} else {
		lines[pos] = line
	}
	return pos, saveLoginInventory(row, secret, lines)
}
