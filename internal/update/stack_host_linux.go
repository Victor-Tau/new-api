package update

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const stackDir = ".stack-updates"

// Note: .agents/notes/implemented/architecture/2026-12-31-stack-update.md
// Write ahead of every step which needs compensation. Final is the point of
// no return: a crash after the first listener opens must never replay a dump.
type stackJob struct {
	State    State
	Sites    []string
	Image    string
	Stopped  bool
	Changed  bool
	Started  bool
	Gateways bool
	Final    string
}

func (j stackJob) dir() string {
	return filepath.Join(stackDir, j.State.ID)
}

type stackHost struct {
	mu      sync.Mutex
	job     stackJob
	running bool
	docker  stackDocker
}

func durableFile(name string, data []byte) error {
	dir := filepath.Dir(name)
	tmp, err := os.CreateTemp(dir, ".write-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	err = errors.Join(err, tmp.Close())
	if err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), name); err != nil {
		return err
	}
	return syncDir(dir)
}

func syncDir(dir string) error {
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

func (h *stackHost) persist(j *stackJob, phase string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.saveLocked(j, phase)
}

func (h *stackHost) saveLocked(j *stackJob, phase string) error {
	s := &j.State
	if s.Phase != phase {
		s.Phase = phase
		s.Events = append(slices.Clone(s.Events), Event{Phase: phase, At: time.Now().Unix()})
	}
	raw, err := common.Marshal(j)
	if err != nil {
		return err
	}
	if err = durableFile(filepath.Join(stackDir, "state.json"), raw); err != nil {
		return err
	}
	h.job = *j
	// Keep completed operations with their individual backups even after
	// the next download replaces the active journal. The journal remains
	// authoritative if the optional per-operation copy cannot be written.
	switch phase {
	case "succeeded", "recovered", "failed", "recovery_failed":
		if err := durableFile(filepath.Join(j.dir(), "result.json"), raw); err != nil {
			log.Print(common.LogText("Cannot archive stack update %s: %v", s.ID, err))
		}
	}
	return nil
}

func (h *stackHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var a Action
	if r.URL.Path != "/update" || (r.Method != http.MethodGet && r.Method != http.MethodPost) ||
		r.Method == http.MethodPost && common.DecodeJsonBody(http.MaxBytesReader(w, r.Body, 2048), &a) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.Header.Get("X-Stack-Version") != h.job.State.Active {
		w.WriteHeader(http.StatusConflict)
		return
	}
	if r.Method == http.MethodPost {
		if err := h.beginLocked(a); err != nil {
			w.WriteHeader(http.StatusConflict)
			return
		}
		j := h.job
		go func() {
			err := h.execute(j)
			h.mu.Lock()
			h.running = false
			h.mu.Unlock()
			if err != nil {
				log.Print(common.LogText("Stack update %s failed: %v", j.State.ID, err))
			}
		}()
	}
	b, err := common.Marshal(h.job.State)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

func (h *stackHost) beginLocked(a Action) error {
	j := h.job
	s := j.State
	if h.running || !a.Valid() || !isUpgrade(s.Active, a.Target) || !s.GatewaysAvailable() || s.Phase == "downloading" {
		return errors.New("invalid or busy stack update")
	}
	var phase string
	switch {
	case a.Action == "download" && s.Phase != "ready":
		j = stackJob{Sites: j.Sites, State: State{Active: s.Active, ID: common.GetRandomString(20), Pending: a.Target, RollbackBlocked: true}}
		phase = "downloading"
	case a.Action == "restart" && s.Phase == "ready" && s.Pending == a.Target:
		phase = "restarting"
	default:
		return errors.New("unexpected stack update action")
	}
	if err := h.saveLocked(&j, phase); err != nil {
		return err
	}
	h.running = true
	return nil
}

func (h *stackHost) execute(j stackJob) error {
	var err error
	if j.State.Phase == "downloading" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		err = os.Mkdir(j.dir(), 0700)
		if err == nil {
			var dir string
			if dir, err = filepath.Abs(j.dir()); err == nil {
				j.Image, err = stageStack(ctx, j.State.Active, j.State.Pending, dir)
			}
		}
		if err == nil {
			err = h.docker.pull(ctx, j.Image, j.State.Pending)
		}
		if err == nil {
			return h.persist(&j, "ready")
		}
	} else {
		err = h.activate(&j)
		if err == nil {
			return nil
		}
		if j.Stopped || j.Final != "" {
			return errors.Join(err, h.resume(&j))
		}
	}
	j.State.Pending = ""
	return errors.Join(err, h.persist(&j, "failed"))
}

func (h *stackHost) activate(j *stackJob) error {
	ref, err := verifyStack(j.State.Active, j.State.Pending, j.dir())
	if err != nil || ref != j.Image {
		return errors.New("staged release verification failed")
	}
	d := h.docker
	if err = d.preflight(j); err != nil {
		return err
	}
	j.Stopped = true
	if err = h.persist(j, "backing_up"); err != nil {
		return err
	}
	if err = d.stop(); err != nil {
		return err
	}
	if err = d.backup(j); err != nil {
		return err
	}
	j.Changed = true
	if err = h.persist(j, "switching"); err != nil {
		return err
	}
	if err = d.switchVersion(j); err != nil {
		return err
	}
	j.Gateways = true
	if err = h.persist(j, "syncing_gateways"); err != nil {
		return err
	}
	if err = d.gateways(j, "apply"); err != nil {
		return err
	}
	j.Started = true
	if err = h.persist(j, "checking"); err != nil {
		return err
	}
	if err = d.ready(j); err != nil {
		return err
	}
	j.Final = "succeeded"
	return h.finish(j)
}

// When power is lost before the commit, restart from the same backups. Never
// replace the backup with data written by a candidate or a partial recovery.
func (h *stackHost) resume(j *stackJob) error {
	if j.Final != "" {
		return h.finish(j)
	}
	if !j.Stopped {
		j.State.Pending = ""
		return h.persist(j, "failed")
	}
	if err := h.persist(j, "recovering"); err != nil {
		if !j.Changed {
			return errors.Join(err, h.docker.restartPrevious(j))
		}
		return err
	}
	if err := h.docker.recover(j); err != nil {
		return errors.Join(err, h.persist(j, "recovery_failed"))
	}
	j.Final = "recovered"
	return h.finish(j)
}

func (h *stackHost) finish(j *stackJob) error {
	if err := h.persist(j, j.State.Phase); err != nil {
		return err
	}
	if err := releaseStack(j.State.ID); err != nil {
		return err
	}
	if j.Final == "recovered" {
		if err := h.docker.restartPrevious(j); err != nil {
			return errors.Join(err, h.persist(j, "recovery_failed"))
		}
	}
	// Keep the durable decision intact if writing the last event fails.
	completed := stackJob{Sites: j.Sites, State: j.State}
	if j.Final == "succeeded" {
		completed.State.Previous, completed.State.Active = j.State.Active, j.State.Pending
	}
	completed.State.Pending = ""
	return h.persist(&completed, j.Final)
}

func (j stackJob) validJournal() bool {
	s := j.State
	if !ValidTag(s.Active) || !regexp.MustCompile("^[A-Za-z0-9]{20}$").MatchString(s.ID) {
		return false
	}
	if j.Final != "" && j.Final != "succeeded" && j.Final != "recovered" {
		return false
	}
	switch s.Phase {
	case "failed", "recovered", "succeeded":
		return s.Pending == "" && !j.Stopped && !j.Changed && !j.Started && !j.Gateways && j.Final == ""
	case "downloading", "ready", "restarting":
		return isUpgrade(s.Active, s.Pending) && !j.Stopped && !j.Changed && !j.Started && !j.Gateways && j.Final == ""
	case "backing_up", "switching", "syncing_gateways", "checking", "recovering", "recovery_failed":
		return isUpgrade(s.Active, s.Pending) && j.Stopped && (!j.Started || j.Gateways) && (!j.Gateways || j.Changed) &&
			(j.Final != "succeeded" || j.Started && s.Phase == "checking")
	}
	return false
}

func (h *stackHost) load(sites []string) error {
	name := filepath.Join(stackDir, "state.json")
	raw, err := os.ReadFile(name)
	if os.IsNotExist(err) {
		version, err := h.docker.version()
		if err != nil {
			return err
		}
		h.job = stackJob{Sites: sites, State: State{Active: version, Phase: "idle", RollbackBlocked: true}}
		return nil
	}
	if err != nil {
		return err
	}
	j := stackJob{}
	if common.Unmarshal(raw, &j) != nil || !j.validJournal() || !slices.Equal(j.Sites, sites) {
		return errors.New("invalid update journal or changed static directories")
	}
	h.job = j
	if !j.State.GatewaysAvailable() || j.State.Phase == "downloading" {
		if err := h.resume(&j); err != nil {
			return err
		}
	}
	version, err := h.docker.version()
	if err != nil || version != h.job.State.Active {
		return errors.New("stack version and journal disagree")
	}
	return nil
}

// RunStack is a host command. An optional one-time upgrade covers older
// installations which have no platform client for the socket yet.
func RunStack(args []string) error {
	bootstrap := ""
	if len(args) >= 2 && args[0] == "--bootstrap" {
		bootstrap, args = args[1], args[2:]
		if !ValidTag(bootstrap) {
			return errors.New("invalid bootstrap release")
		}
	}
	if len(args) < 2 || len(args) > 3 || PublicKey == "" {
		return errors.New("usage: signed new-api --stack-updater [--bootstrap TAG] INSTALL_DIR CUSTOMER_DIST [SECOND_DIST]")
	}
	if err := os.Chdir(args[0]); err != nil {
		return err
	}
	sites, err := stackSites(args[1:])
	if err != nil {
		return err
	}
	if err = os.Mkdir(stackDir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	info, err := os.Lstat(stackDir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return errors.New("private update directory required")
	}
	lock, err := os.OpenFile(filepath.Join(stackDir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	h := &stackHost{docker: stackDocker{run: runStackCommand}}
	if err = h.load(sites); err != nil {
		return err
	}
	if _, err = h.docker.configuration(); err != nil {
		return err
	}
	if bootstrap != "" {
		for _, action := range []string{"download", "restart"} {
			if action == "download" && h.job.State.Phase == "ready" {
				continue
			}
			if err := h.beginLocked(Action{Action: action, Target: bootstrap, Channel: "stable"}); err != nil {
				return err
			}
			if err := h.execute(h.job); err != nil {
				return err
			}
			h.running = false
		}
		fmt.Println(h.job.State.Active)
		return nil
	}
	const socket = "private/platform/stack.sock"
	if fi, err := os.Lstat(socket); err == nil && fi.Mode()&os.ModeSocket != 0 {
		if err := os.Remove(socket); err != nil {
			return err
		}
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0600); err != nil {
		return err
	}
	if err := shareWithRole("platform", socket); err != nil {
		return err
	}
	srv := &http.Server{Handler: h, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, MaxHeaderBytes: 4096}
	return srv.Serve(listener)
}
