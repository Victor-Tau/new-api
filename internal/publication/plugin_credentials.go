package publication

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
)

// A rotated credential belongs to the exact original deployment slot.
// Replacing the inventory line, plugin or origin invalidates that slot's
// encrypted state. Neither the platform nor a site can retrieve this state.
func credentialSlot(row *model.Channel, index int, seed string) (string, cipher.AEAD, error) {
	dir := os.Getenv("RELAY_STATE_DIR")
	if dir == "" || domain.Current() != domain.Relay {
		return "", nil, errInvalid
	}
	binding := fmt.Sprintf("new-api/plugin-credential/v1/%d/%d/%s/%s", row.Id, index, row.GetSetting().TaskPluginKey, row.GetBaseURL())
	key, err := hkdf.Key(sha256.New, []byte(seed), nil, binding, 32)
	if err != nil {
		return "", nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	return filepath.Join(dir, "plugin-"+checksum(key)+".bin"), aead, err
}

func loadRelayCredential(row *model.Channel, index int, seed string) (string, bool, error) {
	original, ok := jsplugin.ParseCredential(seed)
	if !ok {
		return seed, false, nil
	}
	if row.Type != constant.ChannelTypeTaskPlugin || original.Plugin != row.GetSetting().TaskPluginKey {
		return "", false, errInvalid
	}
	path, aead, err := credentialSlot(row, index, seed)
	if err != nil {
		return "", false, errInvalid
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return seed, original.NeedsLogin, nil
	}
	if err != nil || len(data) > 1<<20 {
		return "", false, errInvalid
	}
	plain, err := aead.Open(nil, nil, data, nil)
	if err != nil {
		return "", false, errInvalid
	}
	next, ok := jsplugin.ParseCredential(string(plain))
	if !ok || next.Plugin != original.Plugin || original.AccountID != "" && next.AccountID != original.AccountID {
		return "", false, errInvalid
	}
	return string(plain), next.NeedsLogin, nil
}

// RelayPluginChannel returns a fresh executable copy, never a DB row.
func RelayPluginChannel(id int) (*model.Channel, error) {
	if domain.Current() != domain.Relay {
		return nil, errInvalid
	}
	current, err := Current()
	if err != nil {
		return nil, err
	}
	for _, c := range current.Channels {
		if c.ID == id && c.Type == constant.ChannelTypeTaskPlugin {
			return ResolveChannel(c)
		}
	}
	return nil, errInvalid
}

var rotateCredential sync.Mutex

// StoreRelayCredential performs a compare-and-swap after the plugin callback.
// Keep network I/O outside the process lock. A rotation cannot rewrite an
// unrelated slot or silently migrate a credential onto another origin.
func StoreRelayCredential(previous *model.Channel, index int, used, next string) error {
	rotateCredential.Lock()
	defer rotateCredential.Unlock()
	row, err := RelayPluginChannel(previous.Id)
	if err != nil || row.GetBaseURL() != previous.GetBaseURL() || row.GetSetting().TaskPluginKey != previous.GetSetting().TaskPluginKey ||
		index < 0 || index >= len(row.Keys) || row.Keys[index] != used {
		return model.ErrChannelKeyChanged
	}
	before, ok := jsplugin.ParseCredential(used)
	replacement, valid := jsplugin.ParseCredential(next)
	if !ok || !valid || replacement.Plugin != before.Plugin || before.AccountID != "" && replacement.AccountID != before.AccountID {
		return errInvalid
	}
	var secret credential
	if common.DecodeStrictJSON(strings.NewReader(os.Getenv(fmt.Sprintf("RELAY_UPSTREAM_CHANNEL_%d", row.Id))), &secret) != nil {
		return errInvalid
	}
	if secret.LoginSecret != "" {
		row.Keys[index] = next
		return saveLoginInventory(row, secret, row.Keys)
	}
	seed := secret.Key
	if index < len(secret.Keys) {
		seed = secret.Keys[index]
	}
	if seed == "" {
		return errInvalid
	}
	path, aead, err := credentialSlot(row, index, seed)
	if err != nil {
		return err
	}
	data := aead.Seal(nil, nil, []byte(next), nil)
	return persistPrivateFile(path, data)
}

// Codex credentials are single JSON objects. Preserve the account binding
// while storing a rotated access and refresh token on the execution node.
func codexAccount(line string) string {
	var c struct {
		Account string `json:"account_id"`
		Token   string `json:"access_token"`
	}
	if common.UnmarshalJsonStr(line, &c) != nil || strings.TrimSpace(c.Token) == "" {
		return ""
	}
	return strings.TrimSpace(c.Account)
}

func loadCodexCredential(row *model.Channel, seed string) (string, error) {
	account := codexAccount(seed)
	if account == "" {
		return "", errInvalid
	}
	path, aead, err := credentialSlot(row, 0, seed)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return seed, nil
	}
	if err != nil || len(data) > 1<<20 {
		return "", errInvalid
	}
	plain, err := aead.Open(nil, nil, data, nil)
	if err != nil || codexAccount(string(plain)) != account {
		return "", errInvalid
	}
	return string(plain), nil
}

func RelayCodexChannel(id int) (*model.Channel, error) {
	if domain.Current() != domain.Relay {
		return nil, errInvalid
	}
	s, err := Current()
	if err != nil {
		return nil, err
	}
	for _, c := range s.Channels {
		if c.ID == id && c.Type == constant.ChannelTypeCodex {
			return ResolveChannel(c)
		}
	}
	return nil, errInvalid
}

func StoreCodexCredential(previous *model.Channel, next string) error {
	rotateCredential.Lock()
	defer rotateCredential.Unlock()
	row, err := RelayCodexChannel(previous.Id)
	if err != nil || row.Key != previous.Key || row.GetBaseURL() != previous.GetBaseURL() || codexAccount(next) != codexAccount(row.Key) {
		return model.ErrChannelKeyChanged
	}
	var secret credential
	if common.DecodeStrictJSON(strings.NewReader(os.Getenv(fmt.Sprintf("RELAY_UPSTREAM_CHANNEL_%d", row.Id))), &secret) != nil {
		return errInvalid
	}
	if len(secret.Keys) == 1 {
		secret.Key = secret.Keys[0]
	}
	path, aead, err := credentialSlot(row, 0, secret.Key)
	if err != nil {
		return err
	}
	return persistPrivateFile(path, aead.Seal(nil, nil, []byte(next), nil))
}
