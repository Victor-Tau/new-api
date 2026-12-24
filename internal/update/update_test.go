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

func TestSignedUpdateAndRestart(t *testing.T) {
	prevVersion, prevRoot, prevKey, prevManaged, prevTransport := common.Version, root, PublicKey, Managed, client.Transport
	t.Cleanup(func() {
		common.Version, root, PublicKey, Managed, client.Transport = prevVersion, prevRoot, prevKey, prevManaged, prevTransport
		catalog.entries = nil
		catalog.expires = time.Time{}
	})
	common.Version, root, Managed = "v0.2.0", t.TempDir(), true
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	PublicKey = base64.StdEncoding.EncodeToString(der)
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
		{Version: target, Format: 1, Platform: m.Platform, Minimum: m.Minimum, SHA256: m.SHA256},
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
	_, err = Start(Action{Action: "download", Target: "v0.2.0", Channel: "stable"})
	require.Error(t, err, "downgrade")
	status, err = Start(Action{Action: "rollback", Target: "v0.2.0", Channel: "stable"})
	require.NoError(t, err)
	<-Restart
	assert.Equal(t, "v0.2.0", status.Pending)
	require.Len(t, status.Events, 1)
	assert.Equal(t, "restarting", status.Events[0].Phase)
	dir := filepath.Join(root, target)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "new-api"), []byte("modified"), 0700))
	_, err = verifiedBinary(dir, target)
	require.Error(t, err, "tampering between download and startup")
}
