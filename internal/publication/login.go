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
)

// Keep the v1.1.1 Codex file name and associated data. Existing accounts
// used slot zero and an empty extension key. No other slot can be opened.
func codexCredentialSlot(row *model.Channel, seed string) (string, cipher.AEAD, error) {
	dir := os.Getenv("RELAY_STATE_DIR")
	if row.Type != constant.ChannelTypeCodex || dir == "" || domain.Current() != domain.Relay {
		return "", nil, errInvalid
	}
	binding := fmt.Sprintf("new-api/plugin-credential/v1/%d/0//%s", row.Id, row.GetBaseURL())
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

var rotateCredential sync.Mutex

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
	path, aead, err := codexCredentialSlot(row, seed)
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
	path, aead, err := codexCredentialSlot(row, secret.Key)
	if err != nil {
		return err
	}
	return persistPrivateFile(path, aead.Seal(nil, nil, []byte(next), nil))
}
