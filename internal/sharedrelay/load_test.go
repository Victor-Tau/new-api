//go:build linux && relay_load

package sharedrelay

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime/metrics"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/internal/meshtest"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Reused unchanged against v1.1.1. Keep protocol-specific request generation
// in a separate fixture so both binaries exercise their production clients.
func TestGatewayLoad(t *testing.T) {
	if dir := os.Getenv("TEST_RELAY_CHILD"); dir != "" {
		runLoadRelay(t, dir)
		return
	}
	size, workers, total := 8192, 32, 512
	if os.Getenv("TEST_RELAY_LOAD") == "large" {
		size, workers, total = 9<<20, 4, 20
	}
	dir := t.TempDir()
	save := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, b, 0600))
		return p
	}
	domain.Set(domain.Retail)
	cert, key := meshtest.Identity(t, domain.Retail)
	serverCert, serverKey := meshtest.Identity(t, domain.Relay)
	t.Setenv("INTERNAL_CA_FILE", save("ca", append(cert, serverCert...)))
	t.Setenv("INTERNAL_CERT_FILE", save("site", cert))
	t.Setenv("INTERNAL_KEY_FILE", save("key", key))
	save("relay.crt", serverCert)
	save("relay.key", serverKey)
	var calls atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-key" {
			w.WriteHeader(403)
			return
		}
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			w.WriteHeader(400)
			return
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","created":1730000000,"model":"X","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}}`)
	}))
	defer upstream.Close()
	root := save("upstream.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestGatewayLoad$")
	cmd.Env = []string{"TEST_RELAY_CHILD=" + dir, "TEST_BASE_URL=" + upstream.URL, "SSL_CERT_FILE=" + root, "GOMAXPROCS=4", "GOMEMLIMIT=768MiB",
		"RELAY_UPSTREAM_CHANNEL_8=" + fmt.Sprintf(`{"base_url":%q,"key":"fixture-key"}`, upstream.URL)}
	cmd.Stderr = os.Stderr
	var child bytes.Buffer
	cmd.Stdout = &child
	require.NoError(t, cmd.Start())
	defer func() {
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			t.Log(child.String())
		}
	}()
	read := func(name string) []byte {
		var b []byte
		require.Eventually(t, func() bool { b, _ = os.ReadFile(filepath.Join(dir, name)); return len(b) > 0 }, 15*time.Second, 10*time.Millisecond)
		return b
	}
	t.Setenv("INTERNAL_RELAY_URL", string(read("address")))
	rss := func() int64 {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/statm", cmd.Process.Pid))
		if err != nil {
			return 0
		}
		words := strings.Fields(string(b))
		if len(words) < 2 {
			return 0
		}
		n, _ := strconv.ParseInt(words[1], 10, 64)
		return n * int64(os.Getpagesize()) / 1024
	}
	sample := func(name string) (v loadSample) {
		require.NoError(t, cmd.Process.Signal(syscall.SIGUSR1))
		require.NoError(t, common.Unmarshal(read(name), &v))
		return
	}
	call := func(body []byte) (time.Duration, time.Duration, bool) {
		start := time.Now()
		e, digest := loadExecution(t, body)
		c := Candidate{Domain: domain.Retail, SiteID: 1, RequestID: uuid.NewString(), AttemptID: uuid.NewString(), ChannelID: 8, Model: "X", PolicyVersion: 3, Protocol: string(types.RelayFormatOpenAI), Digest: digest}
		p, err := RequestPlan(ctx, c)
		if err != nil {
			return 0, time.Since(start), false
		}
		e.Reference = Reference{Domain: c.Domain, SiteID: c.SiteID, RequestID: c.RequestID, AttemptID: c.AttemptID, PlanID: p.PlanID, SettlementID: uuid.NewString()}
		e.Deadline = time.Now().Add(time.Minute).Unix()
		var first time.Duration
		receipt, err := Execute(ctx, e, func(data []byte) {
			if first == 0 && len(data) > 0 {
				first = time.Since(start)
			}
		})
		ok := err == nil && first > 0 && receipt.Status == Completed && receipt.Usage.Total == 10 && Ack(ctx, receipt) == nil
		return first, time.Since(start), ok
	}
	payload := func(n int) []byte {
		const a = `{"model":"X","messages":[{"role":"user","content":"`
		const b = `"}]}`
		return []byte(a + strings.Repeat("x", n-len(a)-len(b)) + b)
	}
	_, _, ok := call(payload(8192))
	require.True(t, ok)
	body := payload(size)
	base := rss()
	pre := sample("pre")
	peak := base
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				peak = max(peak, rss())
			}
		}
	}()
	var wg sync.WaitGroup
	var fails atomic.Int32
	first, latency := make([]time.Duration, total), make([]time.Duration, total)
	start := time.Now()
	for worker := range workers {
		wg.Go(func() {
			for i := worker; i < total; i += workers {
				f, l, ok := call(body)
				first[i], latency[i] = f, l
				if !ok {
					fails.Add(1)
				}
			}
		})
	}
	wg.Wait()
	elapsed := time.Since(start)
	close(stop)
	<-done
	curve := []int64{rss()}
	post := sample("post")
	if size > 1<<20 {
		for _, ms := range []int{100, 250, 500, 1000, 2000, 4000, 8000} {
			time.Sleep(time.Until(start.Add(elapsed + time.Duration(ms)*time.Millisecond)))
			curve = append(curve, rss())
		}
	}
	slices.Sort(first)
	slices.Sort(latency)
	t.Logf("GATEWAY engine=%s bytes=%d wire=%.0f n=%d workers=%d rps=%.2f first_p50_us=%d p99_us=%d errors=%d cpu_ms=%.2f go_lock_ms=%.2f rust_lock_ms=%.2f rss_base_kib=%d rss_peak_kib=%d rss_curve_kib=%v", post.Engine, size, float64(post.Bytes-pre.Bytes)/float64(total), total, workers, float64(total)/elapsed.Seconds(), first[total/2].Microseconds(), latency[(99*total+99)/100-1].Microseconds(), fails.Load(), post.CPU-pre.CPU, post.Wait-pre.Wait, post.Native-pre.Native, base, max(peak, curve[0]), curve)
	require.Zero(t, fails.Load())
	require.EqualValues(t, total+1, calls.Load())
}

type loadSample struct {
	Engine            string
	Bytes             int64
	CPU, Wait, Native float64
}

func runLoadRelay(t *testing.T, dir string) {
	domain.Set(domain.Relay)
	gin.SetMode(gin.ReleaseMode)
	service.InitHttpClient()
	require.NoError(t, i18n.Init())
	ratio_setting.InitRatioSettings()
	mux := http.NewServeMux()
	routes := publication.Snapshot{Target: domain.Relay, Version: 3, ExpiresAt: time.Now().Add(time.Hour).Unix(), Channels: []publication.Channel{
		{ID: 8, Models: "X", BaseURL: os.Getenv("TEST_BASE_URL"), Type: constant.ChannelTypeOpenAI, CredentialRef: "CHANNEL_8", Execution: &publication.Execution{}},
	}}
	j, err := openJournal(dir)
	require.NoError(t, err)
	s := &server{current: func() (*publication.Snapshot, error) { return &routes, nil }, now: time.Now, journal: j}
	setupLoadServer(s, mux)
	roots, err := os.ReadFile(filepath.Join(dir, "ca"))
	require.NoError(t, err)
	pool := x509.NewCertPool()
	require.True(t, pool.AppendCertsFromPEM(roots))
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "relay.crt"), filepath.Join(dir, "relay.key"))
	require.NoError(t, err)
	var wire atomic.Int64
	h := mesh.Handler(domain.Relay, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == executePath {
			wire.Add(r.ContentLength)
		}
		mux.ServeHTTP(w, r)
	}))
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool}
	srv.StartTLS()
	defer srv.Close()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGUSR1)
	defer signal.Stop(sig)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "address"), []byte(srv.URL), 0600))
	for _, name := range []string{"pre", "post"} {
		<-sig
		var u syscall.Rusage
		require.NoError(t, syscall.Getrusage(syscall.RUSAGE_SELF, &u))
		samples := []metrics.Sample{{Name: "/sync/mutex/wait/total:seconds"}}
		metrics.Read(samples)
		engine, native := loadEngine(s)
		data, err := common.Marshal(loadSample{Engine: engine, Bytes: wire.Load(), CPU: float64(u.Utime.Nano()+u.Stime.Nano()) / 1e6, Wait: samples[0].Value.Float64() * 1000, Native: native})
		require.NoError(t, err)
		tmp := filepath.Join(dir, "sample.tmp")
		require.NoError(t, os.WriteFile(tmp, data, 0600))
		require.NoError(t, os.Rename(tmp, filepath.Join(dir, name)))
	}
	<-sig
}
