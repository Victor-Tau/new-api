//go:build linux

package cprgateway

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Use the real embedded installer with the isolated systemd fixture. Neither
// OpenSSH nor a CPR executable or real network endpoint is used here.
func simulatedStack(t *testing.T, nodes map[string]installFixture) stackRunner {
	t.Helper()
	hosts := Hosts{}
	for alias := range nodes {
		hosts[alias] = Host{name: alias, port: "22", user: "fixture"}
	}
	image := []byte("candidate")
	return stackRunner{
		version: "v2.0.0", digest: stackHash(image), image: image, retry: time.Millisecond,
		inventory: func() Hosts { return hosts },
		run: func(h Host, _ context.Context, command string, stdin io.Reader) (string, error) {
			var input []byte
			if stdin != nil {
				var err error
				input, err = io.ReadAll(stdin)
				require.NoError(t, err)
			}
			return nodes[h.name].run(command, string(input)), nil
		},
		verify: func(_ context.Context, alias, epoch string) error {
			f := nodes[alias]
			if f.read(f.home+"/run/user/1234/new-api-cpr/epoch") != epoch {
				return ErrStatus
			}
			return nil
		},
	}
}

func (s stackRunner) request(t *testing.T, op, input string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	err := s.execute(t.Context(), op, strings.NewReader(input), &buf)
	if op != "snapshot" || err != nil {
		assert.Empty(t, buf.String())
	}
	return buf.String(), err
}

func TestCPRGatewayStackMultiHostRecovery(t *testing.T) {
	a, b, idle := newInstallFixture(t), newInstallFixture(t), newInstallFixture(t)
	a.apply("deploy", "v1.0.0", "first", "success")
	b.apply("deploy", "v1.2.0", "second", "success")
	original := strings.Replace(a.read(a.unit), "MemoryMax=512M", "MemoryMax=384M", 1)
	require.NoError(t, os.WriteFile(a.unit, []byte(original), 0600))
	s := simulatedStack(t, map[string]installFixture{"west": a, "north": b, "idle": idle})
	snapshot, err := s.request(t, "snapshot", `["west","north","idle"]`)
	require.NoError(t, err)
	var before stackSnapshot
	require.NoError(t, common.UnmarshalJsonStr(snapshot, &before))
	require.Len(t, before.Gateways, 3)
	assert.True(t, before.Gateways[0].Missing)
	assert.Equal(t, "v1.2.0", before.Gateways[1].Version)
	assert.Equal(t, stackHash([]byte(original)), before.Gateways[2].Unit)
	assert.NotContains(t, snapshot, a.home)
	assert.NotContains(t, snapshot, original)

	// The second active host rejects the candidate. Its local recovery
	// runs immediately, but the first host needs the coordinator's restore.
	require.NoError(t, os.WriteFile(a.home+"/reject-next", nil, 0600))
	_, err = s.request(t, "apply", snapshot)
	require.ErrorContains(t, err, "west")
	b.checkActive("v2.0.0", "candidate")
	a.checkActive("v1.0.0", "first")
	_, err = s.request(t, "restore", snapshot)
	require.NoError(t, err)
	a.checkActive("v1.0.0", "first")
	b.checkActive("v1.2.0", "second")
	assert.Equal(t, original, a.read(a.unit))
	assert.NoFileExists(t, idle.home+"/changes")
	changes := b.read(b.home + "/changes")
	_, err = s.request(t, "restore", snapshot)
	require.NoError(t, err)
	_, err = s.request(t, "apply", snapshot)
	require.Error(t, err, "a restored ticket must not activate a delayed job")
	assert.Equal(t, changes, b.read(b.home+"/changes"))
}

func TestCPRGatewayStackTimeoutBusyAndLostReply(t *testing.T) {
	f := newInstallFixture(t)
	f.apply("deploy", "v1.1.1", "original", "success")
	s := simulatedStack(t, map[string]installFixture{"west": f})
	snapshot, err := s.request(t, "snapshot", `["west"]`)
	require.NoError(t, err)
	call := s.run
	lost, busy, restoreLost := true, true, true
	s.run = func(h Host, ctx context.Context, op string, in io.Reader) (string, error) {
		if op == "stack-restore" && busy {
			busy = false
			return "RESULT busy", nil
		}
		reply, err := call(h, ctx, op, in)
		if op == "stack-apply" && lost {
			lost = false
			return "", ErrTimeout
		}
		if op == "stack-restore" && restoreLost {
			restoreLost = false
			return "", ErrTimeout
		}
		return reply, err
	}
	_, err = s.request(t, "apply", snapshot)
	require.ErrorIs(t, err, ErrTimeout)
	f.checkActive("v2.0.0", "candidate")
	changes := f.read(f.home + "/changes")
	_, err = s.request(t, "apply", snapshot)
	require.NoError(t, err)
	assert.Equal(t, changes, f.read(f.home+"/changes"))
	_, err = s.request(t, "restore", snapshot)
	require.NoError(t, err)
	assert.False(t, busy)
	assert.False(t, restoreLost)
	assert.Equal(t, "3\n", f.read(f.home+"/generation"), "restore did not restart twice")
	f.checkActive("v1.1.1", "original")
}

func TestCPRGatewayStackRestoresEveryHostDespiteConflict(t *testing.T) {
	a, b := newInstallFixture(t), newInstallFixture(t)
	a.apply("deploy", "v1.0.0", "old", "success")
	b.apply("deploy", "v1.1.1", "other", "success")
	s := simulatedStack(t, map[string]installFixture{"a": a, "b": b})
	snapshot, err := s.request(t, "snapshot", `["b","a"]`)
	require.NoError(t, err)
	_, err = s.request(t, "apply", snapshot)
	require.NoError(t, err)
	b.apply("update", "v3.0.0", "unrelated", "success")
	before := b.read(b.home + "/changes")
	hosts := s.inventory()
	original := hosts["b"]
	hosts["b"] = hosts["a"]
	_, err = s.request(t, "restore", snapshot)
	require.ErrorContains(t, err, "gateway b")
	a.checkActive("v1.0.0", "old")
	hosts["b"] = original
	_, err = s.request(t, "restore", snapshot)
	require.ErrorContains(t, err, "gateway b")
	assert.Equal(t, before, b.read(b.home+"/changes"))
	b.checkActive("v3.0.0", "unrelated")
	a.checkActive("v1.0.0", "old")
}

func TestCPRGatewayStackRecoveryAfterInterruptedRenameAndFailedStart(t *testing.T) {
	f := newInstallFixture(t)
	f.apply("deploy", "v1.2.0", "old", "success")
	s := simulatedStack(t, map[string]installFixture{"site": f})
	snapshot, err := s.request(t, "snapshot", `["site"]`)
	require.NoError(t, err)
	current := f.read(f.base + "/.stack-current")
	phase := f.base + "/.stack-" + current + "/state"
	require.NoError(t, os.WriteFile(phase, []byte(strings.Replace(f.read(phase), "saved", "applying", 1)), 0600))
	require.NoError(t, os.WriteFile(f.base+"/cpr-transfer", s.image, 0700))
	require.NoError(t, os.WriteFile(f.home+"/start-fails", nil, 0600))
	_, err = s.request(t, "restore", snapshot)
	require.Error(t, err)
	require.NoError(t, os.Remove(f.home+"/start-fails"))
	_, err = s.request(t, "restore", snapshot)
	require.NoError(t, err)
	f.checkActive("v1.2.0", "old")
}

func TestCPRGatewayStackRefusesIncompleteOrChangedInstallations(t *testing.T) {
	f := newInstallFixture(t)
	s := simulatedStack(t, map[string]installFixture{"site": f})
	for _, bad := range []string{`null`, `["site"] false`, `["site","site"]`, `["--other"]`, `["unknown"]`, strings.Repeat(" ", stackLimit) + "[]"} {
		_, err := s.request(t, "snapshot", bad)
		require.Error(t, err)
	}
	for _, path := range []string{f.unit, f.base + "/version", f.base + "/cpr-transfer", f.base + "/.stack-current", f.home + "/busy", f.home + "/foreign"} {
		require.NoError(t, os.WriteFile(path, []byte("partial"), 0600))
		_, err := s.request(t, "snapshot", `["site"]`)
		require.Error(t, err, path)
		require.NoError(t, os.Remove(path))
	}
	f.apply("deploy", "v1.2.0", "old", "success")
	snapshot, err := s.request(t, "snapshot", `["site"]`)
	require.NoError(t, err)
	before := f.read(f.home + "/changes")
	_, err = s.request(t, "apply", strings.Replace(snapshot, "v1.2.0", "v1.1.1", 1))
	require.Error(t, err)
	s.inventory()["site"] = Host{name: "other"}
	_, err = s.request(t, "apply", snapshot)
	require.Error(t, err)
	s = simulatedStack(t, map[string]installFixture{"site": f})
	require.NoError(t, os.WriteFile(f.unit, []byte(f.read(f.unit)+"\n# changed"), 0600))
	_, err = s.request(t, "apply", snapshot)
	require.Error(t, err)
	_, err = s.request(t, "restore", snapshot)
	require.Error(t, err)
	assert.Equal(t, before, f.read(f.home+"/changes"))
}

func TestCPRGatewayStackBusyRecoveryRespectsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := stackRunner{retry: 2 * time.Second}
	s.run = func(Host, context.Context, string, io.Reader) (string, error) {
		cancel()
		return "RESULT busy", nil
	}
	require.ErrorIs(t, s.change(ctx, Host{}, "restore", stackGateway{}), ErrTimeout)
}

func TestCPRGatewayStackEmptyAndIdentityMismatch(t *testing.T) {
	var snapshot bytes.Buffer
	require.NoError(t, StackGateways(t.Context(), "snapshot", strings.NewReader("[]"), &snapshot))
	for _, op := range []string{"apply", "restore"} {
		require.NoError(t, StackGateways(t.Context(), op, bytes.NewReader(snapshot.Bytes()), io.Discard))
	}
	f := newInstallFixture(t)
	f.apply("deploy", "v1.2.0", "old", "success")
	s := simulatedStack(t, map[string]installFixture{"site": f})
	s.verify = func(context.Context, string, string) error { return ErrStatus }
	_, err := s.request(t, "snapshot", `["site"]`)
	require.ErrorIs(t, err, ErrStatus)
	f.checkActive("v1.2.0", "old")
}

func TestCPRGatewayStackBackupIntegrityAndFreshness(t *testing.T) {
	f := newInstallFixture(t)
	f.apply("deploy", "v1.1.1", "original", "success")
	s := simulatedStack(t, map[string]installFixture{"site": f})
	changes := f.read(f.home + "/changes")
	require.NoError(t, os.WriteFile(f.home+"/sync-fails", nil, 0600))
	_, err := s.request(t, "snapshot", `["site"]`)
	require.Error(t, err)
	assert.NoFileExists(t, f.base+"/.stack-current")
	orphans, err := filepath.Glob(f.base + "/.stack-*")
	require.NoError(t, err)
	assert.Empty(t, orphans)
	require.NoError(t, os.Remove(f.home+"/sync-fails"))

	old, err := s.request(t, "snapshot", `["site"]`)
	require.NoError(t, err)
	snapshot, err := s.request(t, "snapshot", `["site"]`)
	require.NoError(t, err)
	_, err = s.request(t, "apply", old)
	require.Error(t, err)
	_, err = s.request(t, "restore", old)
	require.Error(t, err)

	require.NoError(t, os.WriteFile(f.base+"/transport.json", []byte(transportFixture), 0600))
	_, err = s.request(t, "apply", snapshot)
	require.Error(t, err)
	assert.Equal(t, transportFixture, f.read(f.base+"/transport.json"))
	require.NoError(t, os.Remove(f.base+"/transport.json"))

	backup := f.base + "/.stack-" + f.read(f.base+"/.stack-current")
	require.NoError(t, os.WriteFile(backup+"/image", []byte("wrong"), 0700))
	_, err = s.request(t, "apply", snapshot)
	require.Error(t, err)
	assert.Equal(t, changes, f.read(f.home+"/changes"))
}

func TestCPRGatewayStackSkipsOnlyConfirmedMissing(t *testing.T) {
	f := newInstallFixture(t)
	s := simulatedStack(t, map[string]installFixture{"site": f})
	snapshot, err := s.request(t, "snapshot", `["site"]`)
	require.NoError(t, err)
	f.apply("deploy", "v1.1.1", "installed separately", "success")
	before := f.read(f.home + "/changes")
	_, err = s.request(t, "apply", snapshot)
	require.ErrorIs(t, err, ErrStatus)
	_, err = s.request(t, "restore", snapshot)
	require.NoError(t, err)
	assert.Equal(t, before, f.read(f.home+"/changes"))
	f.checkActive("v1.1.1", "installed separately")
}

func TestCPRGatewayStackNoOpAndUntrustedControlData(t *testing.T) {
	f := newInstallFixture(t)
	f.apply("deploy", "v2.0.0", "candidate", "success")
	s := simulatedStack(t, map[string]installFixture{"site": f})
	snapshot, err := s.request(t, "snapshot", `["site"]`)
	require.NoError(t, err)
	before := f.read(f.home + "/changes")
	for _, op := range []string{"apply", "apply", "restore", "restore"} {
		_, err = s.request(t, op, snapshot)
		require.NoError(t, err)
	}
	assert.Equal(t, before, f.read(f.home+"/changes"))
	for _, op := range []string{"stack-snapshot", "stack-apply", "stack-restore"} {
		_, ok := ParseAction([]byte(`{"action":"` + op + `","alias":"site","replacement":"","sha256":""}`))
		assert.False(t, ok)
		in := s.digest + "\n" + s.version + "\n../../other\n"
		assert.Equal(t, "RESULT preflight_failed", f.run(op, in))
	}
	assert.Equal(t, before, f.read(f.home+"/changes"))
}
