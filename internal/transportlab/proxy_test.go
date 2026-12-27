// Package transportlab contains loopback fixtures only. No server or
// experimental protocol from this package is linked into the gateway.
package transportlab

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const proxyHost = "gateway.example.invalid"

func temporaryIdentity(t testing.TB) (*tls.Config, *tls.Config) {
	t.Helper()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	root := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, root, root, &rootKey.PublicKey, rootKey)
	require.NoError(t, err)
	ca, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), DNSNames: []string{proxyHost}, NotBefore: root.NotBefore, NotAfter: root.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	cert, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, rootKey)
	require.NoError(t, err)
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{cert}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}, &tls.Config{ServerName: proxyHost, RootCAs: pool, MinVersion: tls.VersionTLS12}
}

// Run only the supplied template, with all paths, logs and ports private to
// this test. The subprocess stays in the foreground and has no worker pool.
func startProxy(t *testing.T, origin string) (string, *tls.Config) {
	t.Helper()
	binary := os.Getenv("TEST_NGINX_BIN")
	if binary == "" {
		t.Skip("set TEST_NGINX_BIN to an nginx executable for the isolated proxy test")
	}
	require.True(t, filepath.IsAbs(binary))
	dir := t.TempDir()
	server, client := temporaryIdentity(t)
	key, err := x509.MarshalPKCS8PrivateKey(server.Certificates[0].PrivateKey)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "key.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificates[0].Certificate[0]}), 0600))
	conf, err := os.ReadFile("../../deploy/cpr-https.conf.example")
	require.NoError(t, err)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	sample := strings.NewReplacer("127.0.0.1:8443", addr, "127.0.0.1:9080", origin, "128m;", "1m;", "proxy_read_timeout 360s;", "proxy_read_timeout 2s;").Replace(string(conf))
	config := `daemon off;
master_process off;
pid nginx.pid;
error_log stderr error;
events {}
http {
access_log off;
client_body_temp_path body;
proxy_temp_path proxy;
fastcgi_temp_path fastcgi;
uwsgi_temp_path uwsgi;
scgi_temp_path scgi;
` + sample + "\n}\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "nginx.conf"), []byte(config), 0600))
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, binary, "-p", dir+"/", "-e", "stderr", "-c", "nginx.conf")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	require.NoError(t, ln.Close())
	require.NoError(t, cmd.Start())
	exit := make(chan error, 1)
	go func() { exit <- cmd.Wait(); close(exit) }()
	t.Cleanup(func() {
		cancel()
		<-exit
		if t.Failed() {
			t.Log(stderr.String())
		}
	})
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case err := <-exit:
			t.Fatalf("nginx exited: %v", err)
		case <-deadline.C:
			t.Fatal("isolated nginx did not start")
		case <-time.After(10 * time.Millisecond):
			conn, err := net.DialTimeout("tcp4", addr, 100*time.Millisecond)
			if err == nil {
				conn.Close()
				return addr, client
			}
		}
	}
}

func TestCPRTLSProxy(t *testing.T) {
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	peers := make(chan string, 8)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "HTTP/1.1", r.Proto)
		peers <- r.RemoteAddr
		if websocket.IsWebSocketUpgrade(r) {
			upgrader := websocket.Upgrader{}
			conn, err := upgrader.Upgrade(w, r, nil)
			if !assert.NoError(t, err) {
				return
			}
			defer conn.Close()
			assert.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("ready")))
			return
		}
		assert.Empty(t, r.Header.Get("Connection"))
		_, _ = io.Copy(io.Discard, r.Body)
		if r.URL.Path == "/v1/responses" {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, ": keepalive\n\ndata: first\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			io.WriteString(w, "data: [DONE]\n\n")
		} else {
			io.WriteString(w, "ok")
		}
	}))
	defer origin.Close()
	defer finish()
	addr, conf := startProxy(t, origin.Listener.Addr().String())
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: conf.Clone(), ForceAttemptHTTP2: true}, Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	base := "https://" + addr
	for range 2 {
		resp, err := client.Post(base+"/v1/chat/completions", "application/json", strings.NewReader("{}"))
		require.NoError(t, err)
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		require.NoError(t, err)
		assert.Equal(t, "ok", string(data))
		require.Equal(t, 2, resp.ProtoMajor)
		require.Equal(t, "h2", resp.TLS.NegotiatedProtocol)
	}
	require.Len(t, peers, 2)
	assert.Equal(t, <-peers, <-peers, "origin HTTP/1 connection reused")
	resp, err := client.Post(base+"/v1/responses", "application/json", strings.NewReader("{}"))
	require.NoError(t, err)
	defer resp.Body.Close()
	rd := bufio.NewReader(resp.Body)
	for _, expected := range []string{": keepalive\n", "\n", "data: first\n", "\n"} {
		line, err := rd.ReadString('\n')
		require.NoError(t, err)
		assert.Equal(t, expected, line)
	}
	finish()
	rest, err := io.ReadAll(rd)
	require.NoError(t, err)
	assert.Equal(t, "data: [DONE]\n\n", string(rest))
	dialer := websocket.Dialer{TLSClientConfig: conf.Clone(), HandshakeTimeout: 5 * time.Second}
	conn, _, err := dialer.Dial("wss://"+addr+"/v1/responses", nil)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
	_, msg, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, "ready", string(msg))
	for _, kind := range []string{"wrong name", "untrusted", "legacy TLS"} {
		invalid := conf.Clone()
		switch kind {
		case "wrong name":
			invalid.ServerName = "wrong.invalid"
		case "untrusted":
			invalid.RootCAs = x509.NewCertPool()
		case "legacy TLS":
			invalid.MinVersion = tls.VersionTLS11
			invalid.MaxVersion = tls.VersionTLS11
		}
		c, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", addr, invalid)
		if c != nil {
			c.Close()
		}
		require.Error(t, err, kind)
		if kind != "legacy TLS" {
			var certErr *tls.CertificateVerificationError
			require.ErrorAs(t, err, &certErr)
		}
	}
	denied := &http.Client{Transport: &http.Transport{TLSClientConfig: conf.Clone(), DialContext: (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 2)}}).DialContext}, Timeout: 3 * time.Second}
	defer denied.CloseIdleConnections()
	for _, tc := range []struct {
		client       *http.Client
		base         string
		size, status int
	}{
		{denied, base, 2, 403}, {client, base, 1<<20 + 1, 413}, {client, "http://" + addr, 2, 400},
	} {
		res, err := tc.client.Post(tc.base+"/v1/responses", "application/json", strings.NewReader(strings.Repeat(" ", tc.size)))
		require.NoError(t, err)
		res.Body.Close()
		assert.Equal(t, tc.status, res.StatusCode, fmt.Sprint(tc.size))
	}
	assert.Len(t, peers, 2, "only the SSE and WS requests reached the origin after the warm-up")
}

func TestCPRProxyCancellationAndTimeout(t *testing.T) {
	var calls atomic.Int32
	released := make(chan int32, 2)
	stop := make(chan struct{})
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.Copy(io.Discard, r.Body)
		if !assert.NoError(t, err) {
			return
		}
		n := calls.Add(1)
		switch n {
		case 1: // No headers. The shortened test read timeout must end this attempt.
		case 2:
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, ": keep-alive\n\n")
			w.(http.Flusher).Flush()
		default:
			w.WriteHeader(http.StatusNoContent)
			return
		}
		select {
		case <-r.Context().Done():
			released <- n
		case <-stop:
		}
	}))
	defer origin.Close()
	defer close(stop)
	addr, tlsConfig := startProxy(t, origin.Listener.Addr().String())
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig, ForceAttemptHTTP2: true}, Timeout: 8 * time.Second}
	defer client.CloseIdleConnections()
	for i, status := range []int{http.StatusGatewayTimeout, http.StatusOK, http.StatusNoContent} {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+addr+"/v1/responses", strings.NewReader("{}"))
		require.NoError(t, err)
		resp, err := client.Do(req)
		require.NoError(t, err)
		require.Equal(t, 2, resp.ProtoMajor)
		require.Equal(t, status, resp.StatusCode)
		if i == 1 {
			line, err := bufio.NewReader(resp.Body).ReadString('\n')
			require.NoError(t, err)
			assert.Equal(t, ": keep-alive\n", line)
			cancel()
		}
		resp.Body.Close()
		if i < 2 {
			select {
			case n := <-released:
				assert.EqualValues(t, i+1, n)
			case <-time.After(4 * time.Second):
				t.Fatal("proxy retained an abandoned request")
			}
		}
	}
	assert.EqualValues(t, 3, calls.Load())
}
