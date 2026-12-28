package update

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"golang.org/x/mod/semver"
)

func Supervise(args []string) error {
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(root, "update.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	Managed = true
	s, err := Status()
	if errors.Is(err, os.ErrNotExist) || (err == nil && semver.Compare(common.Version, s.Active) > 0) {
		s = State{Active: common.Version, Phase: "idle"}
	} else if err != nil {
		return err
	}
	if s.Phase == "downloading" || s.Phase == "starting" {
		s.Phase, s.Pending = "failed", ""
	}
	if err = s.save(); err != nil {
		return err
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(stop)
	for {
		tag := s.Active
		trial := s.Phase == "restarting"
		if trial {
			// A restart may have been queued by a previous worker. Recheck
			// against the active release, not the Docker image's version.
			if !s.validUpgrade() && !s.canRollback(s.Pending) {
				s.Pending, s.Phase = "", "failed"
				if err = s.save(); err != nil {
					return err
				}
				continue
			}
			tag = s.Pending
			s.Phase = "starting"
			if err = s.save(); err != nil {
				return err
			}
		}
		path := imageBinary
		if tag != common.Version {
			path, err = verifiedBinary(filepath.Join(root, tag), tag)
		} else {
			err = nil
		}
		var stopping bool
		if err == nil {
			stopping, err = runWorker(path, args, stop, trial)
		}
		if stopping {
			return nil
		}
		current, readErr := Status()
		if readErr != nil {
			return readErr
		}
		if trial && current.Phase == "starting" {
			log.Printf("activation of %s failed, restoring %s: %v", tag, s.Active, err)
			s.Pending, s.Phase = "", "rolled_back"
			if err = s.save(); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("worker %s: %w", tag, err)
		}
		if current.Phase != "restarting" {
			return nil
		}
		s = current
	}
}

func runWorker(path string, args []string, stop <-chan os.Signal, trial bool) (bool, error) {
	cmd := exec.Command(path, append([]string{"--docker-worker"}, args...)...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return false, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var timeout <-chan time.Time
	if trial {
		timeout = time.After(3 * time.Minute)
	}
	for {
		select {
		case sig := <-stop:
			_ = cmd.Process.Signal(sig)
			return true, <-done
		case err := <-done:
			return false, err
		case <-timeout:
			timeout = nil
			if s, err := Status(); err == nil && s.Phase == "starting" {
				_ = cmd.Process.Kill()
				<-done
				return false, errors.New("startup timeout")
			}
		}
	}
}
