package sharedrelay

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/service"
)

// A pending entry is synced before the first possible upstream write. After
// a crash it is evidence of a possible charge, never permission to resend.
type entry struct {
	Task        *taskBinding       `json:"task,omitempty"`
	Fingerprint string             `json:"fingerprint"`
	Deadline    int64              `json:"deadline"`
	Result      Receipt            `json:"result"`
	Pending     bool               `json:"pending,omitempty"`
	Acked       bool               `json:"acked,omitempty"`
	MJ          *service.MJReceipt `json:"mj,omitempty"`
}

type journal string

func openJournal(dir string) (journal, error) {
	if dir == "" {
		return "", errors.New("RELAY_STATE_DIR required")
	}
	for _, peer := range []string{domain.Retail, domain.Enterprise} {
		if err := os.MkdirAll(filepath.Join(dir, "receipts", peer), 0700); err != nil {
			return "", err
		}
	}
	return journal(filepath.Join(dir, "receipts")), nil
}

func (j journal) path(peer, attemptID string) string {
	// Only caller identities verified by the mesh reach this boundary.
	return filepath.Join(string(j), peer, Digest([]byte(attemptID))+".json")
}

func (j journal) load(peer, attemptID string) (*entry, error) {
	raw, err := os.ReadFile(j.path(peer, attemptID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var e entry
	if common.Unmarshal(raw, &e) != nil || e.Result.Domain != peer || e.Result.AttemptID != attemptID || !e.Result.Valid(e.Result.Reference) {
		return nil, errInvalid
	}
	return &e, nil
}

func (j journal) save(e *entry, first bool) error {
	path := j.path(e.Result.Domain, e.Result.AttemptID)
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	raw, err := common.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir.Name(), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if first {
		// A second executor, even in another process, cannot claim the ID.
		err = os.Link(f.Name(), path)
	} else {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		return err
	}
	return dir.Sync()
}

// Retain acknowledged entries beyond the lifetime of their plan and grant.
// Unacknowledged entries survive restarts until their owning site recovers.
func (j journal) prune(now time.Time) error {
	return filepath.WalkDir(string(j), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".json" {
			return err
		}
		info, err := d.Info()
		if err != nil || now.Sub(info.ModTime()) < 24*time.Hour {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var e entry
		if common.Unmarshal(raw, &e) == nil && e.Acked {
			return os.Remove(path)
		}
		return nil
	})
}
