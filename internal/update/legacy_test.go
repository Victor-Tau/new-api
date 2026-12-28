//go:build legacy_update

package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

// CPR CI copies this test into v0.5.0. Keep the published fields intact
// when signing so the old worker and supervisor see the new policy.
func TestLegacyPublishedPolicy(t *testing.T) {
	raw, err := os.ReadFile(os.Getenv("LEGACY_RELEASE_POLICY"))
	require.NoError(t, err)
	var policy map[string]any
	require.NoError(t, common.Unmarshal(raw, &policy))
	const tag = "v0.5.2"
	require.Equal(t, tag, policy["version"])
	require.Equal(t, "v0.4.0", policy["minimum_version"])
	require.Equal(t, true, policy["rollback_safe"])
	require.Equal(t, false, policy["manual_rollback_safe"])

	binary := []byte("fixture worker")
	policy["format"], policy["platform"] = 1, "linux/amd64"
	policy["sha256"] = fmt.Sprintf("%x", sha256.Sum256(binary))
	body, err := common.Marshal(policy)
	require.NoError(t, err)
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	PublicKey, Managed = base64.StdEncoding.EncodeToString(der), true
	const base = "/Victor-Tau/new-api/releases/download/" + tag + "/"
	client.Transport = releaseTransport{
		"/repos/Victor-Tau/new-api/releases": []byte(`[{"tag_name":"v0.5.2","assets":[{"name":"release.json"},{"name":"release.sig"},{"name":"new-api-v0.5.2"}]}]`),
		base + "release.json":                body,
		base + "release.sig":                 ed25519.Sign(key, body),
		base + "new-api-" + tag:              binary,
	}
	for _, version := range []string{"v0.4.0", "v0.5.0", "v0.5.1"} {
		t.Run(version, func(t *testing.T) {
			common.Version, root = version, t.TempDir()
			require.True(t, Enabled())
			_, err := Check(t.Context(), true)
			require.NoError(t, err)
			release, err := Check(t.Context(), false)
			require.NoError(t, err)
			require.NotNil(t, release)
			require.Equal(t, tag, release.Tag)
			require.False(t, release.DockerOnly)
			require.NoError(t, download(t.Context(), tag))
			_, err = verifiedBinary(filepath.Join(root, tag), tag)
			require.NoError(t, err)
		})
	}
}
