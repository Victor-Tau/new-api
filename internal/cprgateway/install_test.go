//go:build linux

package cprgateway

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Only the shell script and ordinary file utilities run. Simulate systemd,
// user identity, process images, runtime state and configuration inside HOME.
// Never run a gateway binary, ssh, or a system service on the test runner.
type installFixture struct {
	t                        *testing.T
	home, base, unit, script string
}

func newInstallFixture(t *testing.T) installFixture {
	t.Helper()
	home := t.TempDir()
	require.NotContains(t, home, ":")
	base := home + "/.local/lib/new-api-cpr"
	unit := home + "/.config/systemd/user/new-api-cpr.service"
	bin := home + "/bin"
	for _, path := range []string{bin, home + "/etc/cpr-transfer", base, filepath.Dir(unit)} {
		require.NoError(t, os.MkdirAll(path, 0700))
	}
	// No inherited PATH, credentials, user manager socket or shell startup files.
	// Fail closed if the installer adds new absolute paths or changes its PATH.
	const pathLine = "export PATH=/usr/bin:/bin LC_ALL=C"
	require.Equal(t, 2, strings.Count(remoteScript, pathLine))
	script := strings.NewReplacer(
		pathLine, "readonly PATH HOME\nexport LC_ALL=C",
		"/etc/cpr-transfer/", "$HOME/etc/cpr-transfer/",
		"/run/user/", "$HOME/run/user/",
		"/proc/", "$HOME/proc/",
		` /bin/bash "$stage/apply"`, ` bash "$stage/apply"`,
	).Replace(remoteScript)
	require.NotRegexp(t, `(?m)(^|[\s"'=;<>(&|])/`, strings.ReplaceAll(script, "/dev/null", ""))
	for _, tool := range strings.Fields("cat chmod cp cut date flock grep head mkdir mktemp mv rm rmdir sha256sum tail") {
		require.NoError(t, os.Symlink("/usr/bin/"+tool, bin+"/"+tool))
	}
	for tool, body := range map[string]string{
		"id":        "echo 1234",
		"uname":     "echo 'Linux x86_64'",
		"loginctl":  "echo yes",
		"sleep":     ":",
		"sync":      `[[ ! -e "$HOME/sync-fails" ]]`,
		"systemctl": testSystemctl,
		"systemd-run": `
while [[ $# -gt 0 && $1 != bash ]]; do shift; done
[[ $# == 5 && $2 == "$3/apply" && $3 == "$HOME/.local/lib/new-api-cpr/.stage."* ]] || exit 97
exec /bin/bash --noprofile --norc "$2" "$3" "$4" "$5"
`,
	} {
		require.NoError(t, os.WriteFile(bin+"/"+tool, []byte("#!/bin/bash\nset -eu\n"+body+"\n"), 0700))
	}
	for _, name := range []string{"transfer.json", "client.pem", "client.key", "ca.pem"} {
		path := home + "/etc/cpr-transfer/" + name
		original := []byte("synthetic " + name)
		require.NoError(t, os.WriteFile(path, original, 0600))
		t.Cleanup(func() {
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, original, data)
		})
	}
	return installFixture{t, home, base, unit, script}
}

const testSystemctl = `
[[ $1 == --user ]] || exit 95
shift
base="$HOME/.local/lib/new-api-cpr"
unit="$HOME/.config/systemd/user/new-api-cpr.service"
status="$HOME/run/user/1234/new-api-cpr/status"
image="$HOME/proc/42/exe"
case "$1" in
    show-environment) exit 0 ;;
    is-active)
        [[ $2 == --quiet ]]
        if [[ $3 == new-api-cpr-install.service ]]; then [[ -e "$HOME/busy" ]]; exit; fi
        [[ $3 == new-api-cpr.service && -f "$image" ]]; exit ;;
    show)
        [[ $2 == new-api-cpr.service && $3 == -p && $5 == --value ]]
        case "$4" in
            LoadState) if [[ -e "$unit" || -e "$HOME/foreign" ]]; then echo loaded; else echo not-found; exit 4; fi ;;
            FragmentPath) if [[ -e "$HOME/foreign" ]]; then echo "$HOME/foreign"; else echo "$unit"; fi ;;
            MainPID) if [[ -f "$image" ]]; then echo 42; else echo 0; fi ;;
            ActiveState) if [[ -f "$image" ]]; then echo active; else echo inactive; fi ;;
            *) exit 94 ;;
        esac
        exit 0 ;;
esac
echo "$*" >> "$HOME/changes"
if [[ $1 == daemon-reload ]]; then exit 0; fi
[[ $2 == new-api-cpr.service ]]
case "$1" in
    enable) : > "$HOME/enabled" ;;
    disable) rm -f "$HOME/enabled" ;;
    kill)
        if [[ $3 == --signal=SIGUSR1 ]]; then
            [[ $4 == --kill-who=main && -f "$image" ]] || exit 92
            [[ ! -e "$HOME/no-clear-ack" ]] || exit 0
            if [[ -e "$HOME/change-epoch" ]]; then echo 999 > "${status%/*}/epoch"; fi
            echo 1 > "${status%/*}/cleared"
        else
            [[ $3 == --signal=SIGKILL ]] || exit 91
            rm -f "$status" "$image"
        fi ;;
    stop) rm -f "$status" "$image" ;;
    start|restart)
        [[ ! -e "$HOME/start-fails" ]] || exit 1
        if [[ -e "$HOME/reject-next" ]]; then rm "$HOME/reject-next"; exit 1; fi
        mkdir -p "$HOME/proc/42" "$HOME/run/user/1234/new-api-cpr"
        cp "$base/cpr-transfer" "$image"
        # A process can be active yet still serve the wrong executable.
        if grep -q unready "$image"; then echo stale > "$image"; fi
        generation=0
        if [[ -f "$HOME/generation" ]]; then generation=$(<"$HOME/generation"); fi
        echo "$((++generation))" > "$HOME/generation"
        printf '%032x' "$generation" > "${status%/*}/epoch"
        echo '42 {"exchanges":4,"origin_posts":3,"misses":1,"failures":0,"transactions":0,"snapshots":1,"snapshot_bytes":5,"active_uploads":0,"active_ws":0}' > "$status" ;;
    *) exit 93 ;;
esac
`

func (f installFixture) run(action, input string) string {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/bash", "--noprofile", "--norc", "-c", f.script, "--", action)
	cmd.Dir = f.home
	cmd.Env = []string{"HOME=" + f.home, "PATH=" + f.home + "/bin", "LC_ALL=C"}
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	require.NoError(f.t, err, "%s: %s", action, out)
	return strings.TrimSpace(string(out))
}

func (f installFixture) apply(action, version, image, want string) {
	f.t.Helper()
	in := fmt.Sprintf("%x\n%s\n%s", sha256.Sum256([]byte(image)), version, image)
	require.Equal(f.t, "RESULT "+want, f.run(action, in))
}

func (f installFixture) checkActive(version, image string) {
	f.t.Helper()
	state, err := parseStatus(f.run("status", ""))
	require.NoError(f.t, err)
	assert.Equal(f.t, "active", state.State)
	assert.Equal(f.t, version, state.Version)
	assert.Equal(f.t, fmt.Sprintf("%x", sha256.Sum256([]byte(image))), state.SHA256)
	require.NotNil(f.t, state.Metrics)
	assert.EqualValues(f.t, 4, state.Metrics.Exchanges)
	data, err := os.ReadFile(f.home + "/proc/42/exe")
	require.NoError(f.t, err)
	assert.Equal(f.t, image, string(data))
	assert.FileExists(f.t, f.home+"/enabled")
}

func TestCPRGatewayInstallAndRollback(t *testing.T) {
	f := newInstallFixture(t)
	f.apply("deploy", "v1.0.0", "first", "success")
	f.checkActive("v1.0.0", "first")
	require.NoError(t, os.WriteFile(f.home+"/busy", nil, 0600))
	f.apply("update", "v2.0.0", "second", "busy")
	f.checkActive("v1.0.0", "first")
	require.NoError(t, os.Remove(f.home+"/busy"))
	f.apply("update", "v2.0.0", "second", "success")
	f.checkActive("v2.0.0", "second")
	unit, err := os.ReadFile(f.unit)
	require.NoError(t, err)
	f.apply("update", "v3.0.0", "unready", "rolled_back")
	f.checkActive("v2.0.0", "second")
	restored, err := os.ReadFile(f.unit)
	require.NoError(t, err)
	assert.Equal(t, unit, restored)
	assert.Contains(t, f.run("status", ""), "rolled_back")
	stages, err := filepath.Glob(f.base + "/.stage.*")
	require.NoError(t, err)
	assert.Empty(t, stages)
	require.NoError(t, os.WriteFile(f.home+"/start-fails", nil, 0600))
	f.apply("update", "v4.0.0", "fourth", "rollback_failed")
	assert.Contains(t, f.run("status", ""), "rollback_failed")
}

func TestCPRGatewayFailedInstall(t *testing.T) {
	f := newInstallFixture(t)
	require.Equal(t, "RESULT failed", f.run("deploy", strings.Repeat("0", 64)+"\nv1.0.0\ncorrupted"))
	assert.NoFileExists(t, f.home+"/changes")
	f.apply("deploy", "v1.0.0", "unready", "failed")
	for _, name := range []string{f.unit, f.base + "/cpr-transfer", f.base + "/version", f.home + "/enabled", f.home + "/proc/42/exe"} {
		assert.NoFileExists(t, name)
	}
}

func TestCPRGatewayPreservesUnmanagedService(t *testing.T) {
	f := newInstallFixture(t)
	require.NoError(t, os.WriteFile(f.home+"/foreign", nil, 0600))
	f.apply("deploy", "v1.0.0", "first", "preflight_failed")
	for _, name := range []string{f.unit, f.base + "/cpr-transfer", f.base + "/version"} {
		require.NoError(t, os.WriteFile(name, []byte("unmanaged"), 0600))
	}
	f.apply("deploy", "v1.0.0", "first", "preflight_failed")
	f.apply("update", "v2.0.0", "second", "preflight_failed")
	for _, name := range []string{f.unit, f.base + "/cpr-transfer", f.base + "/version"} {
		data, err := os.ReadFile(name)
		require.NoError(t, err)
		assert.Equal(t, "unmanaged", string(data))
	}
	assert.NoFileExists(t, f.home+"/changes")
}

func TestCPRGatewayRejectsAnotherServiceAtUpdate(t *testing.T) {
	f := newInstallFixture(t)
	f.apply("deploy", "v1.0.0", "first", "success")
	before, err := os.ReadFile(f.home + "/changes")
	require.NoError(t, err)
	// A different user service now resolves by the same name. The manager
	// must refuse the update even though its own files are still present.
	require.NoError(t, os.WriteFile(f.home+"/foreign", nil, 0600))
	f.apply("update", "v2.0.0", "second", "preflight_failed")
	after, err := os.ReadFile(f.home + "/changes")
	require.NoError(t, err)
	assert.Equal(t, before, after)
	data, err := os.ReadFile(f.base + "/cpr-transfer")
	require.NoError(t, err)
	assert.Equal(t, "first", string(data))
}

func TestCPRGatewayPrefersCurrentProcessByteTotals(t *testing.T) {
	f := newInstallFixture(t)
	f.apply("deploy", "v1.0.0", "first", "success")
	path := f.home + "/run/user/1234/new-api-cpr/status"
	current := strings.TrimSuffix(strings.TrimSpace(f.read(path)), "}") + `,"delta_transfers":1,"full_transfers":2,"cache_hits":1,"saved_bytes":40,"raw_bytes":100,"wire_bytes":60}`
	require.NoError(t, os.WriteFile(path+"-v2", []byte(current), 0600))
	state, err := parseStatus(f.run("status", ""))
	require.NoError(t, err)
	require.NotNil(t, state.Metrics)
	require.NotNil(t, state.Metrics.RawBytes)
	assert.EqualValues(t, 100, *state.Metrics.RawBytes)

	// An older process only writes status. Never use another PID's byte totals.
	stale := strings.Replace(current, "42 ", "41 ", 1)
	require.NoError(t, os.WriteFile(path+"-v2", []byte(stale), 0600))
	state, err = parseStatus(f.run("status", ""))
	require.NoError(t, err)
	require.NotNil(t, state.Metrics)
	assert.EqualValues(t, 4, state.Metrics.Exchanges)
	assert.Nil(t, state.Metrics.RawBytes)
	assert.Nil(t, state.Metrics.WireBytes)
}

func TestCPRGatewayStaleProcessSuppressesMetrics(t *testing.T) {
	f := newInstallFixture(t)
	f.apply("deploy", "v1.0.0", "first", "success")
	require.NoError(t, os.WriteFile(f.home+"/proc/42/exe", []byte("older"), 0700))
	state, err := parseStatus(f.run("status", ""))
	require.NoError(t, err)
	assert.Equal(t, "failed", state.State)
	assert.Nil(t, state.Metrics)
	before := f.read(f.home + "/changes")
	epoch := f.read(f.home + "/run/user/1234/new-api-cpr/epoch")
	assert.Equal(t, "RESULT preflight_failed", f.run("clear", epoch+"\n"))
	assert.Equal(t, before, f.read(f.home+"/changes"))
}

func (f installFixture) read(name string) string {
	f.t.Helper()
	data, err := os.ReadFile(name)
	require.NoError(f.t, err)
	return string(data)
}

func TestCPRGatewayTransportInstallAndRollback(t *testing.T) {
	f := newInstallFixture(t)
	f.apply("deploy", "v1.0.0", "first", "success")
	path := f.base + "/transport.json"
	epoch := f.home + "/run/user/1234/new-api-cpr/epoch"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("first")))
	request := func(data string) string {
		return f.read(epoch) + "\n" + digest + "\n" + data
	}
	before := f.read(f.home + "/changes")
	valid := request(transportFixture)
	for _, bad := range []string{
		strings.Replace(valid, f.read(epoch), strings.Repeat("e", 32), 1),
		strings.Replace(valid, digest, strings.Repeat("e", 64), 1),
	} {
		assert.Equal(t, "RESULT preflight_failed", f.run("configure", bad))
	}
	require.NoError(t, os.WriteFile(f.home+"/foreign", nil, 0600))
	assert.Equal(t, "RESULT preflight_failed", f.run("configure", valid))
	require.NoError(t, os.Remove(f.home+"/foreign"))
	assert.Equal(t, before, f.read(f.home+"/changes"))
	assert.NoFileExists(t, path)

	// The first failed activation must restore the operator defaults.
	require.NoError(t, os.WriteFile(f.home+"/reject-next", nil, 0600))
	require.Equal(t, "RESULT rolled_back", f.run("configure", valid))
	assert.NoFileExists(t, path)
	f.checkActive("v1.0.0", "first")
	require.Equal(t, "RESULT success", f.run("configure", request(transportFixture)))
	assert.Equal(t, transportFixture, f.read(path))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
	assert.Contains(t, f.run("status", ""), " configure")
	f.checkActive("v1.0.0", "first")

	// A later failed activation must restore the previous managed policy.
	next := strings.Replace(transportFixture, "128", "16", 1)
	require.NoError(t, os.WriteFile(f.home+"/reject-next", nil, 0600))
	require.Equal(t, "RESULT rolled_back", f.run("configure", request(next)))
	assert.Equal(t, transportFixture, f.read(path))
	f.checkActive("v1.0.0", "first")
	stages, err := filepath.Glob(f.base + "/.stage.*")
	require.NoError(t, err)
	assert.Empty(t, stages)
}

func TestCPRGatewayClearWaitsForCurrentProcess(t *testing.T) {
	f := newInstallFixture(t)
	f.apply("deploy", "v1.0.0", "first", "success")
	runtime := f.home + "/run/user/1234/new-api-cpr"
	epoch := f.read(runtime+"/epoch") + "\n"
	initial, err := parseStatus(f.run("status", ""))
	require.NoError(t, err)
	assert.Equal(t, epoch, initial.Epoch+"\n")
	changes := f.read(f.home + "/changes")
	assert.Equal(t, "RESULT preflight_failed", f.run("clear", strings.Repeat("f", 32)+"\n"))
	assert.Equal(t, changes, f.read(f.home+"/changes"))
	require.Equal(t, "RESULT success", f.run("clear", epoch))
	assert.FileExists(t, runtime+"/cleared")
	f.checkActive("v1.0.0", "first")
	// A previous acknowledgment and a signal sent to another process are
	// insufficient to report success.
	require.NoError(t, os.WriteFile(f.home+"/no-clear-ack", nil, 0600))
	assert.Equal(t, "RESULT failed", f.run("clear", epoch))
	assert.NoFileExists(t, runtime+"/cleared")
	require.NoError(t, os.Remove(f.home+"/no-clear-ack"))
	require.NoError(t, os.WriteFile(f.home+"/change-epoch", nil, 0600))
	assert.Equal(t, "RESULT failed", f.run("clear", epoch))
	f.checkActive("v1.0.0", "first")
}
