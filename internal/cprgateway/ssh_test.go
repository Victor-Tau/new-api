package cprgateway

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCPRGatewayInventoryAndSSH(t *testing.T) {
	const entry = "Host west\n HostName gateway.example.org\n User transfer\n IdentityFile /etc/new-api/cpr-ssh/identity\n"
	hosts := parseHosts([]byte(entry + "Host east\n HostName 2001:db8::1\n Port 2222\n User cpr\n IdentityFile /etc/new-api/cpr-ssh/east_key\n"))
	require.Equal(t, []string{"east", "west"}, hosts.Names())
	for _, tc := range []struct{ from, to string }{
		{"west", "*"}, {"west", "-p"}, {"west", "invalid alias"}, {"west", "user@host"},
		{"gateway.example.org", "-bad"}, {"gateway.example.org", "host;echo"},
		{"transfer", "root"}, {"transfer", "user\n LocalCommand file"},
		{"transfer", "user\n Port 0"}, {"transfer", "user\n Port 65536"},
		{"transfer", "user\n Match all"}, {"transfer", "user\n ProxyCommand arbitrary"},
		{"transfer", "user\n User other"}, {"identity", "../identity"},
		{"IdentityFile /etc/new-api/cpr-ssh/identity", ""},
	} {
		assert.Empty(t, parseHosts([]byte(strings.Replace(entry, tc.from, tc.to, 1))), tc.to)
	}
	assert.Empty(t, parseHosts([]byte(entry+entry)))
	for _, operation := range []string{"status", "deploy", "update", "configure", "clear"} {
		cmd := hosts["west"].command(t.Context(), operation)
		require.NotNil(t, cmd)
		assert.Equal(t, "/usr/bin/ssh", cmd.Path)
		args := cmd.Args
		for _, flag := range []string{"-oStrictHostKeyChecking=yes", "-oBatchMode=yes", "-oIdentityAgent=none", "-oIdentitiesOnly=yes", "-oUserKnownHostsFile=/etc/new-api/cpr-ssh/known_hosts", "-oPreferredAuthentications=publickey", "-oPasswordAuthentication=no"} {
			assert.Contains(t, args, flag)
		}
		assert.Equal(t, []string{"-i", "/etc/new-api/cpr-ssh/identity", "-p", "22", "-l", "transfer", "--", "gateway.example.org"}, args[len(args)-9:len(args)-1])
		east := hosts["east"].command(t.Context(), operation)
		assert.Equal(t, args[len(args)-1], east.Args[len(east.Args)-1])
		assert.NotContains(t, args[len(args)-1], "gateway.example.org")
	}
	assert.Nil(t, hosts["west"].command(t.Context(), "restart"))
}

const transportFixture = `{"allow_cache":true,"max_raw_mib":32,"max_cache_mib":128,"ttl_seconds":60,"multi_copy":true,"moved_images":false,"chat":false,"private_ws":true}`

func TestCPRGatewayTransportActions(t *testing.T) {
	digest := strings.Repeat("f", 64)
	configure := `{"action":"configure","alias":"west","replacement":"","sha256":"` + digest + `","transport":` + transportFixture + `}`
	a, ok := ParseAction([]byte(configure))
	require.True(t, ok)
	require.NotNil(t, a.Transport)
	assert.Equal(t, "configure", a.Action)
	assert.Equal(t, "west", a.Alias)
	assert.Equal(t, digest, a.SHA256)
	settings, err := common.Marshal(a.Transport)
	require.NoError(t, err)
	assert.JSONEq(t, transportFixture, string(settings))
	_, ok = ParseAction([]byte(strings.NewReplacer("32", "1", "128", "1", "60", "1", "true", "false").Replace(configure)))
	assert.True(t, ok, "minimum limits and explicit false flags are valid")
	for _, tc := range []struct{ from, to string }{
		{digest, ""}, {"configure", "deploy"}, {"configure", "clear"},
		{`"replacement":""`, `"replacement":"east"`},
		{transportFixture, "null"}, {`"chat":false,`, ""},
		{`"chat":false`, `"chat":null`}, {`"chat":false`, `"chat":"false"`},
		{`"chat":false`, `"chat":false,"origin":"http://localhost"`},
		{`"chat":false`, `"other":false`},
		{"32", "0"}, {"32", "65"}, {"32", "1.5"}, {"32", "null"}, {`"max_raw_mib":32,`, ""},
		{"128", "0"}, {"128", "129"}, {"60", "0"}, {"60", "61"}, {"60", "1.5"},
	} {
		_, ok := ParseAction([]byte(strings.Replace(configure, tc.from, tc.to, 1)))
		assert.False(t, ok, "%q replaced by %q", tc.from, tc.to)
	}
	const clear = `{"action":"clear","alias":"west","replacement":"","sha256":""}`
	a, ok = ParseAction([]byte(clear))
	require.True(t, ok)
	assert.Equal(t, Action{Action: "clear", Alias: "west"}, a)
	_, ok = ParseAction([]byte(strings.Replace(clear, "}", `,"transport":null}`, 1)))
	assert.False(t, ok)
}

func TestCPRGatewayStatusProjection(t *testing.T) {
	const sample = `{"exchanges":22,"origin_posts":18,"misses":3,"failures":1,"transactions":13,"snapshots":4,"snapshot_bytes":4800,"active_uploads":2,"active_ws":1}`
	sha := strings.Repeat("f", 64)
	text := "STATE active\nSHA " + sha + "\nVERSION v1.2.3\nMETRICS 77 77 " + sample + "\nEVENT 100 deploy\nEVENT 102 ready\n"
	status, err := parseStatus(text + "EVENT 103 arbitrary-private-content\nEVENT 105 ready private\nVERSION private raw\nKEY private\n")
	require.NoError(t, err)
	require.NotNil(t, status.Metrics)
	assert.Equal(t, Metrics{Exchanges: 22, OriginPosts: 18, Misses: 3, Failures: 1, Transactions: 13, Snapshots: 4, SnapshotBytes: 4800, ActiveUploads: 2, ActiveWS: 1}, *status.Metrics)
	assert.Equal(t, "active", status.State)
	assert.Equal(t, sha, status.SHA256)
	assert.Equal(t, "v1.2.3", status.Version)
	assert.Equal(t, []Event{{102, "ready"}, {100, "deploy"}}, status.Logs)
	data, err := common.Marshal(status)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "private")
	extended := strings.TrimSuffix(sample, "}") + `,"delta_transfers":11,"full_transfers":7,"cache_hits":9,"saved_bytes":5487654321}`
	epoch := strings.Repeat("a", 32)
	status, err = parseStatus(strings.Replace(text, sample, extended, 1) + "EVENT 103 configure\nEVENT 104 cache_cleared\nEPOCH " + epoch + "\n")
	require.NoError(t, err)
	require.NotNil(t, status.Metrics)
	assert.Equal(t, epoch, status.Epoch)
	data, err = common.Marshal(status)
	require.NoError(t, err)
	assert.NotContains(t, string(data), epoch)
	assert.True(t, status.HasTransferMetrics)
	assert.NotContains(t, string(data), "raw_bytes")
	assert.NotContains(t, string(data), "wire_bytes")
	assert.EqualValues(t, 11, status.Metrics.DeltaTransfers)
	assert.EqualValues(t, 7, status.Metrics.FullTransfers)
	assert.EqualValues(t, 9, status.Metrics.CacheHits)
	assert.EqualValues(t, 5487654321, status.Metrics.SavedBytes)
	assert.EqualValues(t, 4, status.Metrics.Snapshots)
	assert.EqualValues(t, 4800, status.Metrics.SnapshotBytes)
	assert.Equal(t, []Event{{104, "cache_cleared"}, {103, "configure"}, {102, "ready"}, {100, "deploy"}}, status.Logs)
	current := strings.TrimSuffix(extended, "}") + `,"raw_bytes":6487654321,"wire_bytes":1000000000}`
	status, err = parseStatus(strings.Replace(text, sample, current, 1))
	require.NoError(t, err)
	require.NotNil(t, status.Metrics)
	assert.True(t, status.HasTransferMetrics)
	data, err = common.Marshal(status.Metrics)
	require.NoError(t, err)
	assert.JSONEq(t, current, string(data))
	for _, tc := range []struct{ from, to string }{
		{`"raw_bytes":6487654321,`, ""}, {`,"wire_bytes":1000000000`, ""},
		{"raw_bytes", "unknown"}, {"6487654321", "null"}, {"1000000000", "-1"},
	} {
		raw := strings.Replace(current, tc.from, tc.to, 1)
		invalid, err := parseStatus(strings.Replace(text, sample, raw, 1))
		require.NoError(t, err)
		assert.Nil(t, invalid.Metrics, "reject incomplete or malformed byte totals")
	}
	for _, tc := range []struct{ from, to string }{
		{`"cache_hits":9,`, ""}, {"cache_hits", "unknown"}, {"5487654321", "null"}, {"5487654321", "-1"},
	} {
		raw := strings.Replace(extended, tc.from, tc.to, 1)
		invalid, err := parseStatus(strings.Replace(text, sample, raw, 1))
		require.NoError(t, err)
		assert.Nil(t, invalid.Metrics, "partial or malformed current metrics must not count as a legacy sample")
	}
	for _, tc := range []struct{ from, to string }{
		{"77 77", "77 76"}, {"STATE active", "STATE inactive"}, {"77 77", "0 0"}, {"22", "-1"}, {"exchanges", "other"}, {"22", "null"},
	} {
		invalid, err := parseStatus(strings.Replace(text, tc.from, tc.to, 1))
		require.NoError(t, err)
		assert.Nil(t, invalid.Metrics)
	}
	_, err = parseStatus("untrusted diagnostic")
	assert.ErrorIs(t, err, ErrStatus)
	_, err = parseStatus("STATE missing\nSTATE active\n")
	assert.ErrorIs(t, err, ErrStatus)
	var out boundedOutput
	_, err = out.Write(bytes.Repeat([]byte{'x'}, maxOutput+1))
	assert.ErrorIs(t, err, ErrStatus)
	assert.Zero(t, out.b.Len())
}

func TestCPRGatewayPackage(t *testing.T) {
	assert.Empty(t, executableDigest([]byte("not a release")))
	if binary == nil {
		assert.Empty(t, Digest())
		return
	}
	require.NotEmpty(t, binary)
	assert.Equal(t, fmt.Sprintf("%x", sha256.Sum256(binary)), Digest())
}

func TestPreparedProfilesRequireAllLocalFiles(t *testing.T) {
	base := t.TempDir()
	manifest, key := base+"/profiles.json", base+"/key"
	hosts := Hosts{"east": {key: key}, "west": {key: key}}
	require.NoError(t, os.WriteFile(manifest, []byte(fmt.Sprintf(`{"profiles":{"west":{"ca_file":%q,"cert_file":%q,"key_file":%q}}}`, key, key, key)), 0600))
	assert.Empty(t, hosts.preparedProfiles(manifest))
	require.NoError(t, os.WriteFile(key, []byte("fixture"), 0600))
	assert.Equal(t, []string{"west"}, hosts.preparedProfiles(manifest))
	require.NoError(t, os.WriteFile(manifest, []byte("{"), 0600))
	assert.Empty(t, hosts.preparedProfiles(manifest))
}
