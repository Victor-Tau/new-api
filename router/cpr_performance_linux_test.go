package router

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/cprtransfer/testprofile"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Pace encrypted upload bytes on dedicated loopback sockets, never a host
// interface. Use the same cap and forwarding loop on both physical paths.
func pacedCPRLink(t *testing.T, dest string) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			client, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer client.Close()
				server, err := net.Dial("tcp", dest)
				if err != nil {
					return
				}
				defer server.Close()
				go func() { io.Copy(client, server); client.Close() }()
				b := make([]byte, 32<<10)
				var ready time.Time
				for {
					n, err := client.Read(b)
					if n > 0 {
						if now := time.Now(); now.Sub(ready) > 5*time.Millisecond {
							ready = now
						}
						ready = ready.Add(time.Duration(n) * time.Second / 12500000) // 100 Mbit/s
						time.Sleep(time.Until(ready))
						if _, werr := server.Write(b[:n]); werr != nil {
							return
						}
					}
					if err != nil {
						return
					}
				}
			}()
		}
	}()
	return l.Addr().String()
}

func cprResources(t *testing.T, pid int) (ticks, peakKB int64) {
	t.Helper()
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	require.NoError(t, err)
	fields := strings.Fields(string(data))
	for _, v := range fields[13:15] {
		n, err := strconv.ParseInt(v, 10, 64)
		require.NoError(t, err)
		ticks += n
	}
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	require.NoError(t, err)
	for line := range strings.SplitSeq(string(status), "\n") {
		if strings.HasPrefix(line, "VmHWM:") {
			peakKB, err = strconv.ParseInt(strings.Fields(line)[1], 10, 64)
			require.NoError(t, err)
		}
	}
	return
}

func cprRetrans(t *testing.T) int64 {
	t.Helper()
	data, err := os.ReadFile("/proc/net/snmp")
	require.NoError(t, err)
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "Tcp:") && strings.Contains(line, "RetransSegs") {
			k := slices.Index(strings.Fields(line), "RetransSegs")
			value, err := strconv.ParseInt(strings.Fields(lines[i+1])[k], 10, 64)
			require.NoError(t, err)
			return value
		}
	}
	t.Fatal("missing TCP counters")
	return 0
}

func TestCPRPerformance(t *testing.T) {
	previous := constant.CountToken
	constant.CountToken = false
	t.Cleanup(func() { constant.CountToken = previous })
	if os.Getenv("CPR_TEST_PERFORMANCE") != "1" {
		t.Skip("hosted performance run only")
	}
	arrivals := make(chan [32]byte, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var source io.Reader = r.Body
		if r.TLS != nil {
			assert.Equal(t, 2, r.ProtoMajor)
			assert.Equal(t, "zstd", r.Header.Get("Content-Encoding"))
			reader, err := zstd.NewReader(source, zstd.WithDecoderConcurrency(1))
			if !assert.NoError(t, err) {
				return
			}
			defer reader.Close()
			source = reader
		}
		hash := sha256.New()
		if _, err := io.Copy(hash, source); !assert.NoError(t, err) {
			return
		}
		arrivals <- [32]byte(hash.Sum(nil))
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n")
		w.(http.Flusher).Flush()
		fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":%s}\n\n", cprJSON)
	})
	plain := httptest.NewServer(handler)
	t.Cleanup(plain.Close)
	direct := httptest.NewUnstartedServer(handler)
	pki := os.Getenv("CPR_TEST_PKI")
	cert, err := tls.LoadX509KeyPair(pki+"/server.pem", pki+"/server.key")
	require.NoError(t, err)
	direct.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	direct.EnableHTTP2 = true
	direct.StartTLS()
	t.Cleanup(direct.Close)
	cmd := testprofile.Start(t, plain.URL, pacedCPRLink(t, direct.Listener.Addr().String()))
	file := os.Getenv("CPR_TRANSFER_PROFILES_FILE")
	content, err := os.ReadFile(file)
	require.NoError(t, err)
	var manifest map[string]map[string]map[string]any
	require.NoError(t, common.Unmarshal(content, &manifest))
	profile := manifest["profiles"]["test"]
	profile["transfer_dial"] = pacedCPRLink(t, profile["transfer_dial"].(string))
	content, err = common.Marshal(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, content, 0600))
	stage := make(chan common.RelayStages, 1)
	h := newRelayHarness(t, middleware.RequestId(), func(c *gin.Context) {
		c.Next()
		_, stages := common.GetRelayTiming(c).Snapshot()
		stage <- stages
	})
	img := func(seed int64, n int) string {
		b := make([]byte, n*3/4)
		rand.New(rand.NewSource(seed)).Read(b)
		return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b)
	}
	pic := img(2026, 6<<20)
	other := img(2027, 6<<20)
	additions := []string{img(2028, 1<<20), img(2029, 1<<20), img(2031, 1<<20)}
	expected := map[string][32]byte{}
	for _, mode := range []string{"direct", "full", "delta"} {
		ch := h.newChannel(constant.ChannelTypeCPR, "fixture")
		ch.BaseURL = common.GetPointer("https://origin.test")
		opts := &dto.CPRChannelConfig{Mode: "private", Profile: "test", CacheRequests: mode == "delta", SamplePermyriad: 10000, MultiCopy: true, MovedImages: true}
		if mode == "direct" {
			opts.Mode = "direct"
		}
		ch.SetOtherSettings(dto.ChannelOtherSettings{CPR: opts})
		ch.SetSetting(dto.ChannelSettings{PassThroughBodyEnabled: true})
		require.NoError(t, ch.ValidateSettings())
		h.install(t, ch)
		for _, scenario := range []string{"repeat", "new_image", "replace", "edit", "miss", "20MiB"} {
			rounds := 4
			if scenario == "repeat" {
				rounds = 21
			}
			text := strings.Repeat("source line ", 390000)
			picture := pic
			if scenario == "20MiB" {
				picture = img(2030, 10<<20)
				text = strings.Repeat("content ", 1310700)
			}
			var first, continuation, wire, refill int64
			var elapsed time.Duration
			var times []int64
			beforeCPU, _ := cprResources(t, os.Getpid())
			rustCPU, _ := cprResources(t, cmd.Process.Pid)
			retrans := cprRetrans(t)
			for i := range rounds {
				if scenario == "miss" && i == 2 {
					require.NoError(t, cmd.Process.Signal(syscall.SIGUSR1))
				}
				if scenario == "replace" && i%2 == 1 {
					picture = other
				} else if scenario == "replace" {
					picture = pic
				}
				if scenario == "edit" && i == 2 {
					text = text[:2<<20] + "Z" + text[(2<<20)+1:]
				}
				extra := ""
				if scenario == "new_image" && i > 0 {
					for _, addition := range additions[:i] {
						extra += `,{"type":"input_image","image_url":"` + addition + `"}`
					}
				}
				payload := fmt.Sprintf(`{"model":"%s","input":[{"role":"user","content":[{"type":"input_text","text":"%s"},{"type":"input_image","image_url":"%s"}%s,{"type":"input_text","text":"turn %d"}]}],"stream":true}`, relayTestModel, text, picture, extra, i)
				req, err := http.NewRequestWithContext(t.Context(), "POST", h.gateway.URL+"/v1/responses", strings.NewReader(payload))
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer "+relayTestToken)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Session-Id", scenario)
				start := time.Now()
				resp, err := h.gateway.Client().Do(req)
				require.NoError(t, err)
				input := bufio.NewReader(resp.Body)
				var delay int64
				for {
					line, err := input.ReadString('\n')
					if strings.Contains(line, "response.output_text.delta") {
						delay = time.Since(start).Milliseconds()
						break
					}
					if err != nil {
						t.Fatalf("%s/%s/%d status=%d, missing output", mode, scenario, i, resp.StatusCode)
					}
				}
				tail, err := io.ReadAll(input)
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
				require.True(t, bytes.Contains(tail, []byte("response.completed")))
				stages := <-stage
				elapsed += time.Since(start)
				require.Len(t, arrivals, 1)
				hash := <-arrivals
				key := fmt.Sprintf("%s-%d", scenario, i)
				if mode == "direct" {
					expected[key] = hash
				} else {
					require.Equal(t, expected[key], hash)
				}
				var sent int64
				for _, attempt := range stages.Attempts {
					require.NotNil(t, attempt.Upload)
					sent += *attempt.Upload.EncodedBytes
					require.Equal(t, "HTTP/2.0", attempt.Protocol)
					if strings.Contains(attempt.Upload.Encoding, "refill") {
						refill++
					}
				}
				require.Positive(t, sent)
				wire += sent
				if i == 0 {
					first = delay
				} else {
					continuation += sent
					times = append(times, delay)
				}
			}
			t.Logf("CPR follow-up delays ms %s %s %v", mode, scenario, times)
			slices.Sort(times)
			cpu, peak := cprResources(t, os.Getpid())
			rust, receiver := cprResources(t, cmd.Process.Pid)
			t.Logf("PERF %s %s n=%d first_ms=%d follow_p95_ms=%d wire=%d follow_wire=%d refill=%d errors=0 rps=%.3f tcp_retrans=%d go_cpu_ticks=%d rust_cpu_ticks=%d go_hwm_kib=%d rust_hwm_kib=%d", mode, scenario, rounds, first, times[(len(times)*95+99)/100-1], wire, continuation, refill, float64(rounds)/elapsed.Seconds(), cprRetrans(t)-retrans, cpu-beforeCPU, rust-rustCPU, peak, receiver)
		}
	}
}
