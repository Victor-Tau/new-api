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
	for _, operation := range []string{"status", "deploy", "update"} {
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
