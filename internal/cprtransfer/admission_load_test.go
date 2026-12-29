//go:build linux

package cprtransfer

import (
	"bytes"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/require"
)

type admissionTransport func(*http.Request) (*http.Response, error)

func (f admissionTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// Keep this harness source-compatible with v0.5.2. The hosted workflow copies
// just this file to that tree and runs each revision in a fresh process.
func TestCPRHTTPAdmissionLoad(t *testing.T) {
	if os.Getenv("CPR_ADMISSION_LOAD") == "" {
		t.Skip("run on the hosted comparison job")
	}
	const waves = 24
	const small, large = 1024, 289937
	type result struct {
		private bool
		reason  string
		ttfb    time.Duration
		err     error
	}
	results := make(chan result, 3)
	var ttfb []time.Duration
	var private int
	reasons := map[string]int{}
	var peak uint64
	opts := Options{Channel: 923, Stream: true, Config: &dto.CPRChannelConfig{Mode: "private", SamplePermyriad: 10000, OnUnavailable: "direct_mesh"}}
	p := &Profile{config: config{Transfer: "https://transfer.test"}, caps: capabilities{
		Epoch: strings.Repeat("e", 32), Routes: []string{"responses"}, MaxRaw: defaultRaw, MaxFrame: defaultRaw + headerSize, MaxZstd: maxEncoded,
	}, checkAfter: time.Now().Add(time.Minute)}
	for wave := range waves {
		ready, release := make(chan struct{}, 2), make(chan struct{})
		// The first two uploads have left the client. Only response headers
		// are delayed. Both paths use the same response latency otherwise.
		client := &http.Client{Transport: admissionTransport(func(r *http.Request) (*http.Response, error) {
			b, err := io.ReadAll(r.Body)
			r.Body.Close()
			if err != nil {
				return nil, err
			}
			h := make(http.Header)
			if r.URL.Host == "transfer.test" {
				h.Set("X-Cprt-Result", "origin")
				h.Set("X-Cprt-Epoch", hex.EncodeToString(b[8:24]))
				h.Set("X-Cprt-Tx", hex.EncodeToString(b[24:40]))
				h.Set("X-Cprt-Exchange", "0")
			}
			if r.Header.Get("X-Fixture") == "hold" {
				ready <- struct{}{}
				<-release
			} else {
				time.Sleep(2 * time.Millisecond)
			}
			return &http.Response{StatusCode: 200, ProtoMajor: 2, Header: h, Body: http.NoBody}, nil
		})}
		p.private = client
		run := func(size int, hold bool) {
			raw := append([]byte(`{"input":"`), bytes.Repeat([]byte("x"), size-12)...)
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://origin.test/v1/responses", bytes.NewReader(append(raw, '"', '}')))
			if err != nil {
				results <- result{err: err}
				return
			}
			req.Header.Set("Content-Type", "application/json")
			if hold {
				req.Header.Set("X-Fixture", "hold")
			}
			start := time.Now()
			a, err := p.Prepare(req, opts)
			if err != nil {
				results <- result{err: err}
				return
			}
			r := result{private: a.Private(), reason: a.FallbackReason}
			var resp *http.Response
			if r.private {
				resp, r.err = a.Send(req, nil)
			} else {
				resp, r.err = client.Do(req)
			}
			r.ttfb = time.Since(start)
			if resp != nil {
				resp.Body.Close()
			}
			a.Close()
			a.Finish(r.err == nil, 0)
			results <- r
		}
		go run(small, true)
		go run(small, true)
		for range 2 {
			select {
			case <-ready:
			case <-time.After(5 * time.Second):
				close(release)
				t.Fatal("delayed uploads did not arrive")
			}
		}
		time.AfterFunc(33*time.Millisecond, func() { close(release) })
		go run([]int{small, large}[wave%2], false)
		for range 3 {
			r := <-results
			require.NoError(t, r.err)
			if r.private {
				private++
			} else {
				reasons[r.reason]++
			}
			ttfb = append(ttfb, r.ttfb)
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			peak = max(peak, m.HeapAlloc)
		}
	}
	slices.Sort(ttfb)
	var usage syscall.Rusage
	require.NoError(t, syscall.Getrusage(syscall.RUSAGE_SELF, &usage))
	total := float64(len(ttfb))
	t.Logf("waves=%d concurrent=3 private=%d/%d (%.2f%%) direct=%v fallback=%.2f%% request_to_headers_p50=%.3fms p95=%.3fms sampled_heap_peak=%dB max_rss=%dKiB", waves, private, len(ttfb), 100*float64(private)/total, reasons, 100*(total-float64(private))/total, float64(ttfb[(len(ttfb)-1)/2])/1e6, float64(ttfb[(len(ttfb)*95+99)/100-1])/1e6, peak, usage.Maxrss)
}
