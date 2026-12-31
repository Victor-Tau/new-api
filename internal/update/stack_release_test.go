package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type customerEntry struct {
	name, data string
	kind       byte
}

func customerFixture(t *testing.T, entries ...customerEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := tar.Header{Name: e.name, Typeflag: e.kind, Mode: 0777, Size: int64(len(e.data))}
		if e.kind == tar.TypeLink || e.kind == tar.TypeSymlink {
			h.Linkname = "../outside"
		}
		require.NoError(t, tw.WriteHeader(&h))
		_, err := tw.Write([]byte(e.data))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf.Bytes()
}

func TestStackRelease(t *testing.T) {
	key := setupUpdater(t)
	Managed, common.Version = false, "v2.0.0"
	const active, target = "v1.2.0", "v1.3.0"
	const releases = "/repos/Victor-Tau/new-api/releases"
	const base = "/Victor-Tau/new-api/releases/download/" + target + "/"
	const catalogJSON = `[
		{"tag_name":"v2.1.0","assets":[{"name":"release.json"},{"name":"release.sig"},{"name":"new-api-v2.1.0"}]},
		{"tag_name":"v1.3.0","assets":[{"name":"release.json"},{"name":"release.sig"},{"name":"new-api-v1.3.0"},{"name":"new-api-customer-v1.3.0.tar.gz"}]}
	]`
	archive := customerFixture(t,
		customerEntry{"customer-dist/", "", tar.TypeDir},
		customerEntry{"customer-dist/index.html", "customer", tar.TypeReg},
		customerEntry{"customer-dist/static/app.js", "app", tar.TypeReg},
		customerEntry{"customer-site.conf.example", "proxy", tar.TypeReg},
	)
	binary := []byte("worker")
	m := manifest{Version: target, Minimum: active, Format: 1, Platform: "linux/amd64", Rollback: true,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(binary)), ImageDigest: "sha256:" + strings.Repeat("a", 64),
		CustomerSHA256: fmt.Sprintf("%x", sha256.Sum256(archive))}
	assets := releaseTransport{releases: []byte(catalogJSON), base + customerAsset(target): archive}
	client.Transport = assets
	publish := func(policy manifest) {
		t.Helper()
		body, err := common.Marshal(policy)
		require.NoError(t, err)
		assets[base+"release.json"], assets[base+"release.sig"] = body, ed25519.Sign(key, body)
	}
	publish(m)
	dir := t.TempDir()
	image, err := stageStack(t.Context(), active, target, dir)
	require.NoError(t, err)
	assert.Equal(t, "ghcr.io/victor-tau/new-api@"+m.ImageDigest, image)
	_, err = stageStack(t.Context(), active, target, dir)
	require.Error(t, err, "never overwrite an existing staging directory")
	common.Version = active
	release, err := CheckStack(t.Context())
	require.NoError(t, err)
	require.NotNil(t, release)
	assert.False(t, release.DockerOnly)
	assert.Equal(t, active, release.Minimum)
	// The switch and restart must not need the network or a running worker.
	client.Transport = releaseTransport{}
	verified, err := verifyStack(active, target, dir)
	require.NoError(t, err)
	assert.Equal(t, image, verified)
	for _, from := range []string{"v1.1.0", target, "v1.4.0", "v2.0.0", "invalid"} {
		_, err := verifyStack(from, target, dir)
		assert.Error(t, err, from)
	}
	dest := t.TempDir()
	require.NoError(t, extractCustomer(dir, dest))
	for name, want := range map[string]string{"index.html": "customer", "static/app.js": "app"} {
		path := filepath.Join(dest, name)
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, want, string(got))
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0644), info.Mode().Perm())
	}
	assert.NoFileExists(t, filepath.Join(dest, "customer-site.conf.example"))
	assert.Error(t, extractCustomer(dir, dest))
	for _, file := range []string{"release.json", "release.sig", customerArchive} {
		path := filepath.Join(dir, file)
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.NoError(t, os.WriteFile(path, append(data, ' '), 0600))
		_, err = verifyStack(active, target, dir)
		assert.Error(t, err, file)
		require.NoError(t, os.WriteFile(path, data, 0600))
	}
	client.Transport = assets
	reject := func() {
		t.Helper()
		_, err := stageStack(t.Context(), active, target, t.TempDir())
		require.Error(t, err)
	}
	for _, mutate := range []func(*manifest){
		func(p *manifest) { p.Version = active },
		func(p *manifest) { p.Minimum = target },
		func(p *manifest) { p.Rollback = false },
		func(p *manifest) { p.ImageDigest = "sha256:" + strings.Repeat("A", 64) },
		func(p *manifest) { p.SHA256 = strings.Repeat("z", 64) },
		func(p *manifest) { p.CustomerSHA256 = strings.Repeat("a", 64) },
	} {
		bad := m
		mutate(&bad)
		publish(bad)
		reject()
	}
	publish(m)
	assets[base+"release.sig"][0] ^= 1
	reject()
	publish(m)
	for _, replacement := range []string{`"draft":true,`, `"prerelease":true,`} {
		assets[releases] = []byte(strings.Replace(catalogJSON, `"tag_name":"v1.3.0"`, replacement+`"tag_name":"v1.3.0"`, 1))
		reject()
	}
	assets[releases] = []byte(strings.Replace(catalogJSON, customerAsset(target), "other", 1))
	reject()
	assets[releases] = []byte(strings.Replace(catalogJSON, "v2.1.0", "v1.4.0", -1))
	reject()
	assets[releases] = []byte(catalogJSON)
	// Old format-1 manifests remain usable by the binary supervisor alone.
	m.CustomerSHA256 = ""
	publish(m)
	reject()
	release, err = CheckStack(t.Context())
	require.NoError(t, err)
	require.NotNil(t, release)
	assert.True(t, release.DockerOnly)
	Managed = true
	assets[base+"new-api-"+target] = binary
	legacy, err := Check(t.Context(), false)
	require.NoError(t, err)
	require.NotNil(t, legacy)
	assert.False(t, legacy.DockerOnly)
	require.NoError(t, download(t.Context(), target))
}

func TestExtractCustomerRejectsUnsafeOrIncompleteAssets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, customerArchive)
	index := customerEntry{"customer-dist/index.html", "ok", tar.TypeReg}
	conf := customerEntry{"customer-site.conf.example", "example", tar.TypeReg}
	for name, entries := range map[string][]customerEntry{
		"missing":     {conf},
		"empty":       {{index.name, "", tar.TypeReg}},
		"duplicate":   {index, index},
		"two configs": {index, conf, conf},
		"wrong root":  {index, {"extra.txt", "", tar.TypeReg}},
		"parent":      {index, {"customer-dist/../outside", "", tar.TypeReg}},
		"absolute":    {index, {"/customer-dist/file", "", tar.TypeReg}},
		"separator":   {index, {`customer-dist/..\outside`, "", tar.TypeReg}},
		"symlink":     {index, {"customer-dist/link", "", tar.TypeSymlink}},
		"hardlink":    {index, {"customer-dist/link", "", tar.TypeLink}},
		"device":      {index, {"customer-dist/device", "", tar.TypeChar}},
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(path, customerFixture(t, entries...), 0600))
			require.Error(t, extractCustomer(dir, t.TempDir()))
		})
	}
	valid := customerFixture(t, index)
	for _, bad := range [][]byte{valid[:len(valid)-1], append(valid, valid...)} {
		require.NoError(t, os.WriteFile(path, bad, 0600))
		require.Error(t, extractCustomer(dir, t.TempDir()))
	}
	// A size declaration alone must fail before allocating the payload.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: index.name, Typeflag: tar.TypeReg, Size: maxExpanded + 1}))
	require.NoError(t, gz.Close())
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0600))
	require.ErrorIs(t, extractCustomer(dir, t.TempDir()), errCustomer)
	require.NoError(t, os.Truncate(path, maxCustomer+1))
	require.Error(t, extractCustomer(dir, t.TempDir()))
	require.NoError(t, os.Remove(path))
	other := filepath.Join(dir, "other")
	require.NoError(t, os.WriteFile(other, valid, 0600))
	require.NoError(t, os.Symlink(other, path))
	require.Error(t, extractCustomer(dir, t.TempDir()))
}
