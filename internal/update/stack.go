package update

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// Only the platform's read-only identity directory contains the host socket.
// Neither a URL nor any host path can be selected by the browser.
const (
	stackSocket = "/run/new-api/stack.sock"
	stackHold   = "/run/new-api/stack-hold"
	readySocket = "@new-api-stack-ready"
)

func Coordinated() bool {
	_, err := os.Lstat(stackSocket)
	return !os.IsNotExist(err)
}

func StackRequest(ctx context.Context, action *Action) (State, error) {
	return stackRequest(ctx, stackSocket, common.Version, action)
}

func stackRequest(ctx context.Context, path, current string, action *Action) (State, error) {
	var state State
	method := http.MethodGet
	var body []byte
	if action != nil {
		method = http.MethodPost
		var err error
		if body, err = common.Marshal(action); err != nil {
			return state, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost/update", bytes.NewReader(body))
	if err != nil {
		return state, err
	}
	req.Header.Set("X-Stack-Version", current)
	c := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
	}}
	res, err := c.Do(req)
	if err != nil {
		return state, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || common.DecodeJsonBody(io.LimitReader(res.Body, 32768), &state) != nil || state.Active != current {
		return State{}, errors.New("stack updater unavailable")
	}
	return state, nil
}

// Note: .agents/notes/implemented/architecture/2026-12-31-stack-update.md
// Pause after initialization and binding, before serving traffic or running
// scheduled tasks. Only the coordinator can release the read-only hold file.
func WaitForStack(ctx context.Context, role string) error {
	return waitForStack(ctx, stackHold, readySocket, role)
}

func waitForStack(ctx context.Context, hold, socket, role string) error {
	id, err := os.ReadFile(hold)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || len(id) != 20 {
		return errors.New("invalid stack maintenance marker")
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				done <- err
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
			fmt.Fprintf(conn, "%s %s %s", id, role, common.Version)
			conn.Close()
		}
	}()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-done:
			return err
		case <-ticker.C:
			if _, err := os.Stat(hold); os.IsNotExist(err) {
				return nil
			} else if err != nil {
				return err
			}
		}
	}
}

// The probe runs via compose exec in the same container network namespace.
// A stale filesystem marker cannot make a crashed process appear ready.
func StackReady() error {
	conn, err := net.DialTimeout("unix", readySocket, time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	_, err = io.Copy(os.Stdout, io.LimitReader(conn, 128))
	return err
}

func StackHeld() bool {
	_, err := os.Stat(stackHold)
	return !os.IsNotExist(err)
}

func (s State) GatewaysAvailable() bool {
	switch s.Phase {
	case "idle", "downloading", "ready", "failed", "succeeded", "recovered":
		return true
	}
	return false
}
