// Package serviceconfig stores administrator overrides on the owning service.
// Note: .agents/notes/implemented/architecture/2026-12-30-domain-services.md
package serviceconfig

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
)

var errInvalid = errors.New("invalid service configuration")

// The relay has an explicit persistent directory. Other roles have isolated
// working directories, including on installations created before v1.5.
func directory() string {
	root := "."
	if domain.Current() == domain.Relay {
		root = os.Getenv("RELAY_STATE_DIR")
	}
	return filepath.Join(root, ".admin-"+domain.Current())
}

var keyMu sync.Mutex

func localKey(create bool) (cipher.AEAD, error) {
	keyMu.Lock()
	defer keyMu.Unlock()
	path := filepath.Join(directory(), "key")
	key, err := os.ReadFile(path)
	if create && os.IsNotExist(err) {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return nil, e
		}
		_, err = f.Write(key)
		err = errors.Join(err, f.Sync(), f.Close())
	}
	if err != nil || len(key) != 32 {
		return nil, errInvalid
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func Load(name string, dst any) (bool, error) {
	if domain.Current() == "" || filepath.Base(name) != name {
		return false, errInvalid
	}
	f, err := os.Open(filepath.Join(directory(), name))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 16<<20))
	if err != nil {
		return false, err
	}
	aead, err := localKey(false)
	if err != nil {
		return false, err
	}
	raw, err := aead.Open(nil, nil, data, []byte(domain.Current()+"/"+name))
	if err != nil || common.DecodeStrictJSON(bytes.NewReader(raw), dst) != nil {
		return false, errInvalid
	}
	return true, nil
}

func Store(name string, value any) error {
	if domain.Current() == "" || filepath.Base(name) != name || name == "key" {
		return errInvalid
	}
	raw, err := common.Marshal(value)
	if err != nil || len(raw) > 8<<20 {
		return errInvalid
	}
	dir := directory()
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	aead, err := localKey(true)
	if err != nil {
		return err
	}
	data := aead.Seal(nil, nil, raw, []byte(domain.Current()+"/"+name))
	f, err := os.CreateTemp(dir, ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
