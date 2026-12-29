package update

import (
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"golang.org/x/mod/semver"
)

// Only the Docker entrypoint starts a managed worker. No Docker API or host
// filesystem access is needed. Both processes use the same persistent volume.
var (
	root        = "/updates"
	imageBinary = "/new-api"
	Managed     bool
	operation   sync.Mutex
	Restart     = make(chan struct{}, 1)

	ErrRollbackUnsupported       = errors.New("manual rollback is not supported")
	ErrRollbackTargetUnavailable = errors.New("previous worker missing or invalid")
)

type Event struct {
	Phase string `json:"phase"`
	At    int64  `json:"at"`
}

type State struct {
	Events          []Event `json:"events,omitempty"`
	Progress        int64   `json:"progress,omitempty"`
	Active          string  `json:"active"`
	Previous        string  `json:"previous,omitempty"`
	RollbackBlocked bool    `json:"rollback_blocked,omitempty"`
	Pending         string  `json:"pending,omitempty"`
	Phase           string  `json:"phase"`
	ID              string  `json:"id,omitempty"`
}

type Action struct {
	Action  string `json:"action"`
	Target  string `json:"target"`
	Channel string `json:"channel"`
}

func (a Action) Valid() bool {
	// Keep the existing proof context for clients upgrading from older releases.
	if a.Channel != "stable" || !ValidTag(a.Target) {
		return false
	}
	switch a.Action {
	case "download", "restart":
		return semver.Prerelease(a.Target) == ""
	case "rollback":
		// Recovery is restricted to the recorded previous version in Start.
		return true
	}
	return false
}

func Enabled() bool {
	return Managed && PublicKey != "" && ValidTag(common.Version) && common.Version != "v0.0.0"
}

func Status() (State, error) {
	if !Managed {
		return State{Active: common.Version, Phase: "idle"}, nil
	}
	var s State
	b, err := os.ReadFile(filepath.Join(root, "state.json"))
	if err != nil {
		return s, err
	}
	if common.Unmarshal(b, &s) != nil || !ValidTag(s.Active) || (s.Pending != "" && !ValidTag(s.Pending)) || (s.Previous != "" && !ValidTag(s.Previous)) {
		return State{}, errors.New("invalid update state")
	}
	// Legacy workers can leave a prerelease staged or swap Previous and
	// Active on rollback. Neither should become a downgrade via restart.
	if s.Phase == "ready" && !s.validUpgrade() {
		s.Phase, s.Pending, s.Events = "idle", "", nil
	}
	s.refreshRollback()
	if s.Phase == "downloading" {
		s.Progress = downloadPercent.Load()
	}
	return s, nil
}

// Note: .agents/notes/implemented/architecture/2026-12-28-update-rollback-policy.md
func (s *State) refreshRollback() {
	if semver.Compare(s.Previous, s.Active) >= 0 {
		s.Previous = ""
	}
	// An older Docker supervisor rewrites state.json without new fields.
	// Derive permission from the active signed release on every read, so
	// missing or damaged metadata blocks only rollback, never an upgrade.
	s.RollbackBlocked = false
	if s.Previous != "" {
		m, err := localManifest(filepath.Join(root, s.Active), s.Active)
		s.RollbackBlocked = err != nil || !m.canRollBackTo(s.Previous)
	}
}

func isUpgrade(active, target string) bool {
	return ValidTag(target) && semver.Prerelease(target) == "" &&
		semver.Major(target) == semver.Major(active) && semver.Compare(target, active) > 0
}

func (s State) validUpgrade() bool {
	if !isUpgrade(s.Active, s.Pending) {
		return false
	}
	m, err := localManifest(filepath.Join(root, s.Pending), s.Pending)
	return err == nil && semver.Compare(s.Active, m.Minimum) >= 0
}

func (s State) canRollback(target string) bool {
	return s.Previous != "" && target == s.Previous && !s.RollbackBlocked
}

// Only a manual rollback pays for this preflight. The previous worker may
// have disappeared from /updates or the operator may have replaced the image.
func rollbackTargetAvailable(tag string) bool {
	if path, err := verifiedBinary(filepath.Join(root, tag), tag); err == nil {
		if info, err := os.Stat(path); err == nil && info.Mode()&0111 != 0 {
			return true
		}
	}
	// The original Docker worker is part of the image, outside /updates.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, imageBinary, "--version")
	cmd.Dir, cmd.Env = "/", []string{}
	version, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(version)) == tag
}

func (s *State) save() error {
	// Persist transitions alongside the state so reopening the dialog or
	// switching workers does not lose events between status polls.
	if s.Phase != "idle" && (len(s.Events) == 0 || s.Events[len(s.Events)-1].Phase != s.Phase) {
		s.Events = append(s.Events, Event{Phase: s.Phase, At: time.Now().Unix()})
	}
	b, err := common.Marshal(s)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(root, ".state-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(root, "state.json"))
}

// Start serializes all writes until the candidate is ready or the worker exits.
func Start(a Action) (State, error) {
	if !Enabled() || !a.Valid() || !operation.TryLock() {
		return State{}, errors.New("update unavailable")
	}
	defer operation.Unlock()
	s, err := Status()
	if err != nil {
		return State{}, err
	}
	if s.Active != common.Version || s.Phase == "restarting" || s.Phase == "downloading" || s.Phase == "starting" {
		return State{}, errors.New("update busy")
	}
	s.ID = common.GetRandomString(20)
	if a.Action == "download" {
		if s.Phase == "ready" || !isUpgrade(s.Active, a.Target) {
			return State{}, errors.New("invalid target")
		}
		downloadPercent.Store(0)
		s.Events = nil
		s.Phase = "downloading"
		s.Pending = ""
		if err = s.save(); err != nil {
			return State{}, err
		}
		go stage(s, a)
		return s, nil
	}
	if a.Action == "rollback" {
		if !s.canRollback(a.Target) {
			return State{}, ErrRollbackUnsupported
		}
		if !rollbackTargetAvailable(a.Target) {
			return State{}, ErrRollbackTargetUnavailable
		}
		s.Events = nil
		s.Pending = s.Previous
	} else if s.Pending != a.Target || s.Phase != "ready" {
		return State{}, errors.New("invalid pending version")
	}
	s.Phase = "restarting"
	if err = s.save(); err != nil {
		return State{}, err
	}
	Restart <- struct{}{}
	return s, nil
}

func stage(s State, a Action) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	r, err := Check(ctx, true)
	if err == nil && (r == nil || r.Tag != a.Target) {
		err = errors.New("release changed")
	}
	if err == nil {
		err = download(ctx, a.Target)
	}
	if err != nil {
		s.Phase = "failed"
		log.Printf("update %s to %s failed: %v", s.ID, a.Target, err)
	} else {
		s.Pending = a.Target
		s.Phase = "ready"
	}
	if err := s.save(); err != nil {
		log.Printf("save update result: %v", err)
	}
}

// Ready is called after migrations, a database ping and binding the HTTP port.
// The old active version stays committed until this point.
func Ready() error {
	s, err := Status()
	if err != nil {
		return err
	}
	if s.Phase != "starting" {
		return nil
	}
	if s.Pending != common.Version {
		return errors.New("worker version does not match signed target")
	}
	s.Previous, s.Active, s.Pending, s.Phase = s.Active, s.Pending, "", "succeeded"
	s.refreshRollback()
	return s.save()
}
