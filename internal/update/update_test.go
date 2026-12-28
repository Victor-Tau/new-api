package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLatestOfficialReleaseWithinCurrentMajor(t *testing.T) {
	releases := []Release{
		{Tag: "v0.3.1"}, {Tag: "v0.3.3-beta.1", Prerelease: true}, {Tag: "v0.3.2-rc.2", Prerelease: true},
		{Tag: "v1.0.0"}, {Tag: "v0.3.2-rc.10", Prerelease: true}, {Tag: "v0.3.5", Draft: true}, {Tag: "v0.3.4-alpha.1", Prerelease: true},
		{Tag: "v0.3.7-rc.3"}, {Tag: "v0.99.0+nightly"}, {Tag: "../v0.3.8"},
	}
	for _, current := range []string{"v0.2.0", "v0.3.1-rc.1", "v0.3.1-beta.1", "v0.3.1-alpha.1"} {
		got := latest(releases, current)
		require.NotNil(t, got)
		assert.Equal(t, "v0.3.1", got.Tag)
	}
	assert.Nil(t, latest(releases, "v2.0.0"))
	assert.Nil(t, latest([]Release{{Tag: "v0.4.0", Prerelease: true}, {Tag: "v0.3.0-rc.1"}}, "v0.2.0"))
}

type releaseTransport map[string][]byte

func (assets releaseTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, found := assets[req.URL.Path]
	if !found {
		return nil, fmt.Errorf("unexpected request %s", req.URL.Path)
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
}

func setupUpdater(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	prevVersion, prevRoot, prevKey, prevManaged, prevTransport := common.Version, root, PublicKey, Managed, client.Transport
	originalImage := imageBinary
	t.Cleanup(func() {
		imageBinary = originalImage
		common.Version, root, PublicKey, Managed, client.Transport = prevVersion, prevRoot, prevKey, prevManaged, prevTransport
		catalog.entries = nil
		catalog.expires = time.Time{}
		catalog.err = nil
	})
	common.Version, root, Managed = "v0.2.0", t.TempDir(), true
	imageBinary = filepath.Join(root, "image-worker")
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	PublicKey = base64.StdEncoding.EncodeToString(der)
	return key
}

func TestSignedUpdateAndRestart(t *testing.T) {
	key := setupUpdater(t)
	const target = "v0.2.1"
	const base = "/Victor-Tau/new-api/releases/download/" + target + "/"
	binary := []byte("test worker")
	m := manifest{Version: target, Format: 1, Platform: "linux/amd64", Minimum: common.Version, Rollback: true, SHA256: fmt.Sprintf("%x", sha256.Sum256(binary))}
	body, err := common.Marshal(m)
	require.NoError(t, err)
	signature := ed25519.Sign(key, body)
	assets := releaseTransport{
		"/repos/Victor-Tau/new-api/releases": []byte(`[{"tag_name":"v0.2.2"},{"tag_name":"v0.2.1","assets":[{"name":"release.json"},{"name":"release.sig"},{"name":"new-api-v0.2.1"}]}]`),
		base + "release.json":                body, base + "release.sig": signature, base + "new-api-" + target: binary,
	}
	client.Transport = assets
	r, err := Check(context.Background(), true)
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, target, r.Tag)
	for _, bad := range []manifest{
		{Version: target, Format: 1, Platform: m.Platform, Minimum: "v0.2.1", SHA256: m.SHA256, Rollback: true},
		{Version: "v0.2.2", Format: 1, Platform: m.Platform, Minimum: m.Minimum, SHA256: m.SHA256, Rollback: true},
	} {
		data, err := common.Marshal(bad)
		require.NoError(t, err)
		assets[base+"release.json"], assets[base+"release.sig"] = data, ed25519.Sign(key, data)
		require.Error(t, download(context.Background(), target))
		_, err = Check(context.Background(), true)
		require.NoError(t, err)
		candidate, err := Check(context.Background(), false)
		if bad.Version == target {
			require.NoError(t, err)
			require.NotNil(t, candidate)
			assert.True(t, candidate.DockerOnly)
		} else {
			require.Error(t, err)
		}
	}
	assets[base+"release.json"] = body
	require.Error(t, download(context.Background(), target), "mismatched signature")
	assets[base+"release.sig"] = signature
	assets[base+"new-api-"+target] = []byte("corrupt")
	require.Error(t, download(context.Background(), target))
	require.NoDirExists(t, filepath.Join(root, target))
	assets[base+"new-api-"+target] = binary
	legacy := State{Active: common.Version, Phase: "ready", Pending: "v0.2.1-beta.1"}
	require.NoError(t, legacy.save())
	restored, err := Status()
	require.NoError(t, err)
	assert.Equal(t, "idle", restored.Phase)
	assert.Empty(t, restored.Pending)
	_, err = Start(Action{Action: "restart", Target: legacy.Pending, Channel: "stable"})
	require.Error(t, err)
	s := State{Active: common.Version, Phase: "downloading"}
	require.NoError(t, s.save())
	a := Action{Action: "download", Target: target, Channel: "stable"}
	_, err = Start(a)
	require.Error(t, err, "busy")
	stage(s, Action{Action: "download", Target: "v0.2.3", Channel: "stable"})
	status, err := Status()
	require.NoError(t, err)
	assert.Equal(t, "failed", status.Phase)
	stage(s, a)
	status, err = Status()
	require.NoError(t, err)
	assert.Equal(t, "ready", status.Phase)
	assert.Equal(t, target, status.Pending)
	require.Len(t, status.Events, 2)
	assert.Equal(t, "downloading", status.Events[0].Phase)
	assert.Equal(t, "ready", status.Events[1].Phase)
	assert.Positive(t, status.Events[1].At)
	assert.Equal(t, common.Version, status.Active)
	_, err = Start(Action{Action: "restart", Target: "v0.2.2", Channel: "stable"})
	require.Error(t, err)
	a.Action = "restart"
	status, err = Start(a)
	require.NoError(t, err)
	<-Restart
	assert.Equal(t, "restarting", status.Phase)
	status.Phase = "starting"
	require.NoError(t, status.save())
	require.Error(t, Ready(), "old worker cannot confirm a new version")
	common.Version = target
	require.NoError(t, Ready())
	status, err = Status()
	require.NoError(t, err)
	assert.Equal(t, "succeeded", status.Phase)
	assert.Equal(t, target, status.Active)
	assert.Equal(t, "v0.2.0", status.Previous)
	assert.False(t, status.RollbackBlocked)
	_, err = Start(Action{Action: "download", Target: "v0.2.0", Channel: "stable"})
	require.Error(t, err, "downgrade")
	_, err = Start(Action{Action: "rollback", Target: "v0.2.0", Channel: "stable"})
	require.ErrorIs(t, err, ErrRollbackTargetUnavailable, "the image worker is missing")
	require.Empty(t, Restart)
	require.NoError(t, os.WriteFile(imageBinary, []byte("#!/bin/sh\n[ \"$1\" = --version ] && echo v0.2.0\n"), 0700))
	status, err = Start(Action{Action: "rollback", Target: "v0.2.0", Channel: "stable"})
	require.NoError(t, err)
	<-Restart
	assert.Equal(t, "v0.2.0", status.Pending)
	require.Len(t, status.Events, 1)
	assert.Equal(t, "restarting", status.Events[0].Phase)
	status.Phase = "starting"
	require.NoError(t, status.save())
	common.Version = status.Pending
	require.NoError(t, Ready())
	status, err = Status()
	require.NoError(t, err)
	assert.Empty(t, status.Previous, "rolling back cannot offer an upgrade as a rollback")
	dir := filepath.Join(root, target)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "new-api"), []byte("modified"), 0700))
	_, err = verifiedBinary(dir, target)
	require.Error(t, err, "tampering between download and startup")
}

func TestUpgradeDoesNotRequireManualRollback(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			key := setupUpdater(t)
			common.Version = "v0.5.0"
			const floor = "v0.4.0"
			binary := []byte("signed worker")
			assets := releaseTransport{}
			client.Transport = assets
			publish := func(tag string, manual bool) {
				t.Helper()
				m := manifest{Version: tag, Format: 1, Platform: "linux/amd64", Minimum: floor, SHA256: fmt.Sprintf("%x", sha256.Sum256(binary))}
				if !legacy || manual {
					m.Rollback, m.ManualRollback = true, &manual
				}
				body, err := common.Marshal(m)
				require.NoError(t, err)
				base := "/Victor-Tau/new-api/releases/download/" + tag + "/"
				assets[base+"release.json"] = body
				assets[base+"release.sig"] = ed25519.Sign(key, body)
				assets[base+"new-api-"+tag] = binary
				assets["/repos/Victor-Tau/new-api/releases"] = []byte(fmt.Sprintf(`[{"tag_name":%q,"assets":[{"name":"release.json"},{"name":"release.sig"},{"name":"new-api-%s"}]}]`, tag, tag))
				_, err = Check(t.Context(), true)
				require.NoError(t, err)
				r, err := Check(t.Context(), false)
				require.NoError(t, err)
				require.NotNil(t, r)
				assert.False(t, r.DockerOnly)
				assert.Equal(t, floor, r.Minimum)
				require.NotNil(t, r.RollbackSafe)
				assert.Equal(t, manual, *r.RollbackSafe)
			}
			activate := func(target string) State {
				t.Helper()
				s, err := Start(Action{Action: "restart", Target: target, Channel: "stable"})
				require.NoError(t, err)
				<-Restart
				_, err = verifiedBinary(filepath.Join(root, target), target)
				require.NoError(t, err)
				s.Phase = "starting"
				require.NoError(t, s.save())
				common.Version = target
				require.NoError(t, Ready())
				s, err = Status()
				require.NoError(t, err)
				require.Equal(t, "succeeded", s.Phase)
				require.Equal(t, target, s.Active)
				return s
			}

			publish("v0.5.2", false)
			s := State{Active: common.Version, Phase: "downloading"}
			stage(s, Action{Action: "download", Target: "v0.5.2", Channel: "stable"})
			s = activate("v0.5.2")
			assert.True(t, s.RollbackBlocked)
			assert.Equal(t, "v0.5.0", s.Previous)

			// A legacy supervisor drops fields it doesn't recognize.
			s.RollbackBlocked = false
			s.Phase, s.Pending = "ready", s.Previous
			require.NoError(t, s.save())
			_, err := Start(Action{Action: "restart", Target: s.Previous, Channel: "stable"})
			require.Error(t, err, "a stale download cannot be used to downgrade")
			s, err = Status()
			require.NoError(t, err)
			assert.True(t, s.RollbackBlocked)
			assert.Equal(t, "idle", s.Phase)

			// A rollback-compatible candidate cannot authorize rollback of
			// the active worker or be lost on a rejected request.
			publish("v0.5.3", true)
			s.Phase = "downloading"
			stage(s, Action{Action: "download", Target: "v0.5.3", Channel: "stable"})
			before, err := Status()
			require.NoError(t, err)
			require.Equal(t, "ready", before.Phase)
			_, err = Start(Action{Action: "rollback", Target: s.Previous, Channel: "stable"})
			require.ErrorIs(t, err, ErrRollbackUnsupported)
			assert.Empty(t, Restart)
			after, err := Status()
			require.NoError(t, err)
			assert.Equal(t, before, after)
			s = activate("v0.5.3")
			assert.Equal(t, "v0.5.2", s.Previous)
			assert.False(t, s.RollbackBlocked)
			assert.True(t, rollbackTargetAvailable(s.Previous))
			require.NoError(t, os.WriteFile(filepath.Join(root, s.Previous, "new-api"), []byte("modified"), 0700))
			_, err = Start(Action{Action: "rollback", Target: s.Previous, Channel: "stable"})
			require.ErrorIs(t, err, ErrRollbackTargetUnavailable)
			require.Empty(t, Restart)
			require.NoError(t, os.WriteFile(filepath.Join(root, s.Previous, "new-api"), binary, 0700))

			require.NoError(t, os.WriteFile(filepath.Join(root, s.Active, "release.sig"), []byte("modified"), 0600))
			_, err = Start(Action{Action: "rollback", Target: s.Previous, Channel: "stable"})
			require.ErrorIs(t, err, ErrRollbackUnsupported)
			assert.Empty(t, Restart)
		})
	}
}
