package update

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"golang.org/x/mod/semver"
)

// Only the Docker entrypoint starts a managed worker. No Docker API or host
// filesystem access is needed. Both processes use the same persistent volume.
var (
	root      = "/updates"
	Managed   bool
	operation sync.Mutex
	Restart   = make(chan struct{}, 1)
)

type Event struct {
	Phase string `json:"phase"`
	At    int64  `json:"at"`
}

type State struct {
	Events   []Event `json:"events,omitempty"`
	Progress int64   `json:"progress,omitempty"`
	Active   string  `json:"active"`
	Previous string  `json:"previous,omitempty"`
	Pending  string  `json:"pending,omitempty"`
	Phase    string  `json:"phase"`
	ID       string  `json:"id,omitempty"`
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
	// An older worker may have staged a prerelease before the switch to
	// official releases. It must not block the next supported download.
	if s.Phase == "ready" && semver.Prerelease(s.Pending) != "" {
		s.Phase, s.Pending, s.Events = "idle", "", nil
	}
	if s.Phase == "downloading" {
		s.Progress = downloadPercent.Load()
	}
	return s, nil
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
		if s.Phase == "ready" || semver.Major(a.Target) != semver.Major(s.Active) || semver.Compare(a.Target, s.Active) <= 0 {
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
		if s.Previous == "" || a.Target != s.Previous {
			return State{}, errors.New("invalid rollback")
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
	return s.save()
}
