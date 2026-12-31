package update

import (
	"archive/tar"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const stackTarget = "v1.3.0"

type stackFixture struct {
	t         *testing.T
	host      *stackHost
	fail      string
	commands  []string
	candidate bool
	user      string
}

func newStackFixture(t *testing.T, failure string) *stackFixture {
	t.Helper()
	key := setupUpdater(t)
	common.Version = "v1.1.1"
	base := t.TempDir()
	root := filepath.Join(base, "install")
	require.NoError(t, os.Mkdir(root, 0700))
	t.Chdir(root)
	for _, role := range stackRoles {
		require.NoError(t, os.MkdirAll(filepath.Join("private", role), 0700))
		require.NoError(t, os.MkdirAll(filepath.Join("state", role), 0700))
	}
	require.NoError(t, os.Mkdir(stackDir, 0700))
	require.NoError(t, os.WriteFile(".env", []byte("NEW_API_IMAGE=old\n"), 0600))
	require.NoError(t, os.WriteFile("compose.yaml", []byte("x-image: &image\n  image: ${NEW_API_IMAGE:?required}\n"), 0600))
	sites := []string{filepath.Join(base, "retail"), filepath.Join(base, "enterprise")}
	for _, site := range sites {
		require.NoError(t, os.Mkdir(site, 0755))
		require.NoError(t, os.WriteFile(filepath.Join(site, "index.html"), []byte("previous"), 0644))
	}
	f := &stackFixture{t: t, host: &stackHost{}, user: fmt.Sprint(os.Geteuid()), fail: failure}
	f.host.docker = stackDocker{run: f.run}
	require.NoError(t, f.host.load(sites))
	archive := customerFixture(t, customerEntry{"customer-dist/index.html", "candidate", tar.TypeReg})
	m := manifest{Version: stackTarget, Minimum: "v1.0.0", Format: 1, Platform: "linux/amd64", Rollback: true, SHA256: strings.Repeat("b", 64),
		ImageDigest: "sha256:" + strings.Repeat("a", 64), CustomerSHA256: fmt.Sprintf("%x", sha256.Sum256(archive))}
	body, err := common.Marshal(m)
	require.NoError(t, err)
	const path = "/Victor-Tau/new-api/releases/download/" + stackTarget + "/"
	client.Transport = releaseTransport{
		"/repos/Victor-Tau/new-api/releases": []byte(`[{"tag_name":"v1.3.0","assets":[{"name":"release.json"},{"name":"release.sig"},{"name":"new-api-v1.3.0"},{"name":"new-api-customer-v1.3.0.tar.gz"}]}]`),
		path + "release.json":                body, path + "release.sig": ed25519.Sign(key, body), path + customerAsset(stackTarget): archive,
	}
	return f
}

func (f *stackFixture) run(_ context.Context, in io.Reader, out io.Writer, args ...string) error {
	f.commands = append(f.commands, strings.Join(args, " "))
	last := args[len(args)-1]
	if out == nil {
		out = io.Discard
	}
	if in != nil {
		_, _ = io.Copy(io.Discard, in)
	}
	switch {
	case args[0] == "pull":
		return nil
	case args[0] == "run" && last == "/new-api":
		if f.fail != "binary" {
			fmt.Fprint(out, strings.Repeat("b", 64)+"  /new-api")
		}
	case args[0] == "run":
		fmt.Fprint(out, stackTarget)
	case args[0] == "image":
		fmt.Fprint(out, "old")
	case args[0] == "container":
		fmt.Fprint(out, "old old old old")
	case args[5] == "ps":
		fmt.Fprint(out, "A B C D")
	case args[5] == "config":
		image := strings.TrimPrefix(strings.TrimSpace(readTestFile(f.t, ".env")), "NEW_API_IMAGE=")
		dir, err := os.Getwd()
		require.NoError(f.t, err)
		services := map[string]any{}
		for _, name := range stackDBs {
			services[name+"-db"] = map[string]any{"environment": map[string]string{"POSTGRES_DB": name + "_db"}}
		}
		for _, role := range stackRoles {
			services[role] = map[string]any{"image": image, "entrypoint": []string{"/new-api"}, "user": f.user,
				"environment": map[string]string{"NEW_API_SERVICE": role, "SQL_DSN": "postgresql://new_api_runtime:test@" + role + "-db:5432/" + role + "_db?sslmode=disable", "ORG_SQL_DSN": "postgresql://new_api_runtime:test@profiles-db:5432/profiles_db?sslmode=disable"},
				"volumes":     []map[string]any{{"source": filepath.Join(dir, "private", role), "target": "/run/new-api", "type": "bind", "read_only": true}, {"source": filepath.Join(dir, "state", role), "target": "/data", "type": "bind"}}}
		}
		raw, err := common.Marshal(map[string]any{"services": services})
		require.NoError(f.t, err)
		_, _ = out.Write(raw)
	case args[5] == "up":
		f.candidate = strings.Contains(readTestFile(f.t, ".env"), "@sha256:")
		if f.candidate {
			require.NoError(f.t, os.WriteFile("state/relay/candidate", []byte("candidate"), 0600))
		}
	case last == "--version":
		if f.candidate {
			fmt.Fprint(out, stackTarget)
		} else {
			fmt.Fprint(out, common.Version)
		}
	case last == "--stack-ready":
		if f.fail == "probe" {
			fmt.Fprint(out, "wrong role")
			return nil
		}
		fmt.Fprint(out, f.host.job.State.ID+" "+args[len(args)-3]+" "+stackTarget)
	case slices.Contains(args, "pg_dump"):
		if f.fail == "backup" {
			return errors.New("dump failed")
		}
		fmt.Fprint(out, "dump")
	case strings.HasPrefix(last, "SELECT count(*)"):
		fmt.Fprint(out, "0")
	case strings.HasPrefix(last, "SELECT coalesce"):
		fmt.Fprint(out, `["west"]`)
	case last == "snapshot":
		fmt.Fprint(out, `{"snapshot":true}`)
	case last == "apply" && (f.fail == "gateway" || f.fail == "restore"):
		return errors.New("gateway failed")
	case last == "restore" && f.fail == "restore":
		return errors.New("gateway recovery failed")
	case last == "apply" || last == "restore" || args[5] == "start" || args[5] == "stop" || args[5] == "exec":
	default:
		f.t.Errorf("unexpected docker command %q", args)
	}
	return nil
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(raw)
}

func (f *stackFixture) request(action string) error {
	h := f.host
	a := Action{Channel: "stable", Target: stackTarget, Action: action}
	require.NoError(f.t, h.beginLocked(a))
	require.Error(f.t, h.beginLocked(a))
	defer func() { h.running = false }()
	return h.execute(h.job)
}

func TestStackSwitchAndRecovery(t *testing.T) {
	for _, tc := range []struct{ failure, result string }{
		{"", "succeeded"}, {"backup", "recovered"}, {"gateway", "recovered"}, {"probe", "recovered"}, {"restore", "recovery_failed"}, {"tamper", "failed"}, {"binary", "failed"},
	} {
		t.Run(tc.result+"-"+tc.failure, func(t *testing.T) {
			f := newStackFixture(t, tc.failure)
			h := f.host
			require.NoError(t, f.request("download"))
			require.Equal(t, "ready", h.job.State.Phase)
			id := h.job.State.ID
			if tc.failure == "tamper" {
				require.NoError(t, os.WriteFile(filepath.Join(h.job.dir(), "release.sig"), []byte("tampered"), 0600))
			}
			err := f.request("restart")
			if tc.failure != "" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.result, h.job.State.Phase)
			require.Equal(t, id, h.job.State.ID)
			assert.True(t, h.job.State.RollbackBlocked)
			assert.True(t, h.job.validJournal())
			assert.Contains(t, readTestFile(t, filepath.Join(h.job.dir(), "result.json")), tc.result)
			calls := strings.Join(f.commands, "\n")
			switch tc.failure {
			case "tamper", "binary":
				assert.NotContains(t, calls, " stop ")
			case "backup":
				assert.NotContains(t, calls, "--stack-gateways")
			case "gateway":
				assert.Contains(t, calls, "--stack-gateways restore")
			case "probe":
				assert.Equal(t, 4, strings.Count(calls, "ALTER DATABASE restore_"))
				assert.NoFileExists(t, "state/relay/candidate")
			case "restore":
				require.FileExists(t, holdName("platform"))
				require.False(t, h.job.State.GatewaysAvailable())
				f.fail = ""
				restarted := &stackHost{docker: h.docker}
				require.NoError(t, restarted.load(h.job.Sites))
				require.Equal(t, "recovered", restarted.job.State.Phase)
			}
			want := "previous"
			if tc.failure == "" {
				want = "candidate"
				assert.Equal(t, stackTarget, h.job.State.Active)
				assert.Contains(t, calls, "--stack-gateways apply")
				assert.Equal(t, 4, strings.Count(calls, "--stack-ready"))
			}
			for _, site := range h.job.Sites {
				assert.Equal(t, want, readTestFile(t, filepath.Join(site, "index.html")))
			}
			for _, role := range stackRoles {
				assert.NoFileExists(t, holdName(role))
			}
		})
	}
}

func TestStackAdmissionAndCrashBoundary(t *testing.T) {
	f := newStackFixture(t, "")
	h := f.host
	socket := filepath.Join(t.TempDir(), "sock")
	ln, err := net.Listen("unix", socket)
	require.NoError(t, err)
	srv := &http.Server{Handler: h, ReadHeaderTimeout: time.Second}
	go srv.Serve(ln)
	defer srv.Close()
	_, err = stackRequest(t.Context(), socket, common.Version, nil)
	require.NoError(t, err)
	_, err = stackRequest(t.Context(), socket, "v1.2.0", nil)
	require.Error(t, err)
	for _, a := range []Action{{"rollback", "v1.0.0", "stable"}, {"restart", stackTarget, "stable"}, {"download", "v2.0.0", "stable"}, {"download", stackTarget, "preview"}} {
		_, err = stackRequest(t.Context(), socket, common.Version, &a)
		assert.Error(t, err)
	}
	require.NoError(t, f.request("download"))
	j := h.job
	j.Stopped = true
	require.NoError(t, h.persist(&j, "backing_up"))
	require.NoError(t, h.load(j.Sites))
	require.Equal(t, "recovered", h.job.State.Phase)
	// Crash after the irreversible decision but before the last listener opens.
	j.Final = "succeeded"
	j.Changed, j.Gateways, j.Started = true, true, true
	require.NoError(t, durableFile(holdName("retail"), []byte(j.State.ID)))
	require.NoError(t, h.persist(&j, "checking"))
	f.commands = nil
	f.candidate = true
	require.NoError(t, h.load(j.Sites))
	assert.Equal(t, "succeeded", h.job.State.Phase)
	assert.NoFileExists(t, holdName("retail"))
	assert.NotContains(t, strings.Join(f.commands, "\n"), "pg_restore")
}

func TestCorruptStackJournalNeverStartsRecovery(t *testing.T) {
	f := newStackFixture(t, "")
	h := f.host
	require.NoError(t, f.request("download"))
	j := h.job
	j.Stopped = true
	j.Started = true
	j.Final = "succeeded"
	require.NoError(t, h.persist(&j, "checking"))
	f.commands = nil
	require.Error(t, h.load(j.Sites))
	assert.Empty(t, f.commands)
}

func TestCandidateWaitsBeforeServing(t *testing.T) {
	hold := filepath.Join(t.TempDir(), "hold")
	socket := filepath.Join(t.TempDir(), "ready")
	id := strings.Repeat("a", 20)
	require.NoError(t, os.WriteFile(hold, []byte(id), 0600))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- waitForStack(ctx, hold, socket, "relay") }()
	require.Eventually(t, func() bool {
		conn, err := net.Dial("unix", socket)
		if err != nil {
			return false
		}
		defer conn.Close()
		b, err := io.ReadAll(conn)
		return err == nil && string(b) == id+" relay "+common.Version
	}, 2*time.Second, 10*time.Millisecond)
	select {
	case <-done:
		t.Fatal("candidate started before release")
	default:
	}
	require.NoError(t, os.Remove(hold))
	require.NoError(t, <-done)
}

func TestStackIdentityOwnership(t *testing.T) {
	f := newStackFixture(t, "")
	f.user = "65534:65534"
	_, err := f.host.docker.configuration()
	require.Error(t, err, "a mismatched service account must be rejected before maintenance")
	if os.Geteuid() != 0 {
		t.Skip("testing distinct file owners requires root")
	}
	for _, role := range stackRoles {
		require.NoError(t, os.Chown(filepath.Join("private", role), 65534, 65534))
	}
	_, err = f.host.docker.configuration()
	require.NoError(t, err)
	require.NoError(t, f.request("download"))
	j := f.host.job
	require.NoError(t, f.host.docker.preflight(&j))
	require.NoError(t, f.host.docker.switchVersion(&j))
	check := func(path string, uid uint32) {
		info, err := os.Lstat(path)
		require.NoError(t, err)
		assert.Equal(t, uid, info.Sys().(*syscall.Stat_t).Uid)
		assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
	}
	for _, role := range stackRoles {
		check(holdName(role), 65534)
	}
	const socket = "private/platform/stack.sock"
	ln, err := net.Listen("unix", socket)
	require.NoError(t, err)
	defer ln.Close()
	require.NoError(t, os.Chmod(socket, 0600))
	require.NoError(t, shareWithRole("platform", socket))
	check(socket, 65534)
	check(".env", 0)
	check(filepath.Join(j.dir(), ".env"), 0)
	check(filepath.Join(stackDir, "state.json"), 0)
	require.NoError(t, os.Chmod("private/relay", 0755))
	_, err = f.host.docker.configuration()
	require.Error(t, err)
}
