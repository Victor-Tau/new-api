// Package testprofile supplies synthetic credentials for channel storage tests.
package testprofile

import (
	"crypto/x509"
	"encoding/pem"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	"github.com/stretchr/testify/require"
)

func Write(t *testing.T) {
	t.Helper()
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	pair := server.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(dir+"/cert", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}), 0600))
	require.NoError(t, os.WriteFile(dir+"/key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600))
	b, err := common.Marshal(map[string]any{"profiles": map[string]any{"test": map[string]any{
		"origin": "https://origin.test", "origin_dial": "127.0.0.1:443", "transfer": "https://transfer.test:8443", "transfer_dial": "127.0.0.1:8443", "ca_file": dir + "/cert", "cert_file": dir + "/cert", "key_file": dir + "/key", "allow_cache": true,
	}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(dir+"/profiles.json", b, 0600))
	t.Setenv("CPR_TRANSFER_PROFILES_FILE", dir+"/profiles.json")
}

// Start binds only ephemeral loopback test endpoints on the hosted runner.
func Start(t *testing.T, origin, directAddr string) *exec.Cmd {
	t.Helper()
	pki := os.Getenv("CPR_TEST_PKI")
	bin := os.Getenv("CPR_TEST_GATEWAY")
	if pki == "" || bin == "" {
		t.Skip("requires hosted gateway integration")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	addr := listener.Addr().String()
	require.NoError(t, listener.Close())
	dir := t.TempDir()
	write := func(file string, v any) {
		b, err := common.Marshal(v)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(dir+file, b, 0600))
	}
	write("/receiver", map[string]any{
		"listen": addr, "origin": origin, "origin_host": "origin.test", "transfer_host": "transfer.test:8443",
		"server_cert": pki + "/server.pem", "server_key": pki + "/server.key", "client_ca": pki + "/ca.pem", "allowed_peer_cert": pki + "/client.pem",
		"snapshot_bytes": 128 << 20, "chat": true, "multi_copy": true, "private_ws": true, "moved_images": true,
	})
	write("/profiles", map[string]any{"profiles": map[string]any{"test": map[string]any{
		"origin": "https://origin.test", "origin_dial": directAddr, "transfer": "https://transfer.test:8443", "transfer_dial": addr,
		"ca_file": pki + "/ca.pem", "cert_file": pki + "/client.pem", "key_file": pki + "/client.key", "allow_cache": true,
	}}})
	t.Setenv("CPR_TRANSFER_PROFILES_FILE", dir+"/profiles")
	cmd := launch(t, bin, "--config", dir+"/receiver")
	p, err := cprtransfer.Resolve("test", "https://origin.test")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return p.Health(t.Context()) == nil }, 5*time.Second, 20*time.Millisecond)
	return cmd
}

// Restart preserves the listener address, profile and TLS files. Only business
// requests can refresh New API's cached capabilities after this restart.
func Restart(t *testing.T, previous *exec.Cmd) *exec.Cmd {
	t.Helper()
	require.NotNil(t, previous.ProcessState)
	require.True(t, previous.ProcessState.Success())
	return launch(t, previous.Path, previous.Args[1:]...)
}

func launch(t *testing.T, bin string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), bin, args...)
	cmd.Stderr = os.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 4 * time.Second
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cmd.Process.Signal(syscall.SIGTERM)
			cmd.Wait()
		}
	})
	return cmd
}
