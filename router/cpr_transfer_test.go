package router

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	"github.com/QuantumNous/new-api/internal/cprtransfer/testprofile"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type cprArrival struct {
	hash   [32]byte
	direct bool
}

const cprJSON = `{"id":"resp_a","object":"response","model":"gpt-4o-mini","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hi"}]}],"usage":{"input_tokens":1000,"output_tokens":2000,"total_tokens":3000}}`

func TestCPRTransferRelay(t *testing.T) {
	if os.Getenv("CPR_TEST_GATEWAY") == "" {
		t.Skip("hosted relay integration")
	}
	beforeRetries := common.RetryTimes
	common.RetryTimes = 2
	t.Cleanup(func() { common.RetryTimes = beforeRetries })
	var exchanges atomic.Int32
	h := newRelayHarness(t, middleware.RequestId(), func(c *gin.Context) {
		c.Request.Header.Set("Session-Id", "synthetic-session")
		c.Request.Header.Set("X-Cprt-Result", "miss_not_sent")
		c.Next()
		if timing := common.GetRelayTiming(c); timing != nil {
			_, stages := timing.Snapshot()
			for _, attempt := range stages.Attempts {
				if attempt.Upload != nil && strings.HasPrefix(attempt.Upload.Encoding, "cpr-") {
					assert.Equal(t, "HTTP/2.0", attempt.Protocol)
					exchanges.Add(1)
				}
			}
		}
	})
	require.NoError(t, model.DB.AutoMigrate(&model.AuditLog{}))
	arrivals := make(chan cprArrival, 8)
	var reject atomic.Int32
	var responseOverride atomic.Pointer[string]
	var hold atomic.Bool
	release := make(chan struct{})
	drain := sync.OnceFunc(func() { close(release) })
	defer drain()
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer fixture", r.Header.Get("Authorization"))
		assert.Equal(t, "origin.test", r.Host)
		for k := range r.Header {
			assert.False(t, strings.HasPrefix(strings.ToLower(k), "x-cprt-"))
		}
		raw, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		if r.TLS != nil {
			assert.Equal(t, "zstd", r.Header.Get("Content-Encoding"))
			dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
			if !assert.NoError(t, err) {
				return
			}
			defer dec.Close()
			raw, err = dec.DecodeAll(raw, nil)
			if !assert.NoError(t, err) {
				return
			}
		} else {
			assert.Empty(t, r.Header.Get("Content-Encoding"))
		}
		pause := hold.Load()
		arrivals <- cprArrival{sha256.Sum256(raw), r.TLS != nil}
		if pause {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("X-CPRT-Result", "miss_not_sent")
		w.Header().Set("X-CPRT-Tx", "untrusted")
		w.Header().Set("Content-Type", "application/json")
		if status := int(reject.Load()); status != 0 {
			if status < 0 {
				panic(http.ErrAbortHandler)
			}
			if status == 307 {
				w.Header().Set("Location", "/unused-redirect")
			}
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(status)
			io.WriteString(w, `{"error":{"message":"synthetic failure","type":"upstream_error","code":"busy"}}`)
			return
		}
		stream := gjson.GetBytes(raw, "stream").Bool()
		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		if custom := responseOverride.Load(); custom != nil {
			if strings.HasPrefix(*custom, ": heartbeat") {
				// Real heartbeat interval, followed by a business failure after HTTP 200.
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
				select {
				case <-time.After(15 * time.Second):
				case <-r.Context().Done():
					return
				}
				io.WriteString(w, ": heartbeat\n\n")
				w.(http.Flusher).Flush()
				io.WriteString(w, strings.TrimPrefix(*custom, ": heartbeat\n\n"))
				return
			}
			io.WriteString(w, *custom)
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			if stream {
				io.WriteString(w, chatStream)
			} else {
				io.WriteString(w, chatReply)
			}
		} else {
			assert.Equal(t, "/v1/responses", r.URL.Path)
			if stream {
				fmt.Fprintf(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\ndata: {\"type\":\"response.completed\",\"response\":%s}\n\n", cprJSON)
			} else {
				io.WriteString(w, cprJSON)
			}
		}
	})
	plain := httptest.NewServer(origin)
	t.Cleanup(plain.Close)
	direct := httptest.NewUnstartedServer(origin)
	pki := os.Getenv("CPR_TEST_PKI")
	cert, err := tls.LoadX509KeyPair(pki+"/server.pem", pki+"/server.key")
	require.NoError(t, err)
	direct.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	direct.EnableHTTP2 = true
	direct.StartTLS()
	t.Cleanup(direct.Close)
	cmd := testprofile.Start(t, plain.URL, direct.Listener.Addr().String())
	ch := h.newChannel(constant.ChannelTypeCPR, "fixture")
	ch.BaseURL = common.GetPointer("https://origin.test")
	opts := dto.CPRChannelConfig{Mode: "private", Profile: "test", CacheRequests: true, SamplePermyriad: 10000}
	// Exercise the management API's actual bind/validation/insert and edit
	// handlers with a synthetic administrator in the disposable test DB.
	save := func() {
		ch.SetOtherSettings(dto.ChannelOtherSettings{CPR: &opts})
		method, fn := http.MethodPost, controller.AddChannel
		var body any = controller.AddChannelRequest{Mode: "single", Channel: ch}
		if ch.Id != 0 {
			method, fn = http.MethodPut, controller.UpdateChannel
			body = gin.H{"id": ch.Id, "settings": ch.OtherSettings}
		}
		data, err := common.Marshal(body)
		require.NoError(t, err)
		out := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(out)
		c.Set("id", h.userID)
		c.Set("role", common.RoleRootUser)
		c.Request = httptest.NewRequest(method, "/api/channel", bytes.NewReader(data))
		c.Request.Header.Set("Content-Type", "application/json")
		fn(c)
		require.True(t, gjson.GetBytes(out.Body.Bytes(), "success").Bool(), out.Body.String())
		if ch.Id == 0 {
			ch.Id = int(gjson.GetBytes(out.Body.Bytes(), "data.id").Int())
			require.Positive(t, ch.Id)
		}
	}
	save()
	send := func(path, body string, private bool) (relayOutcome, [32]byte) {
		result := h.post(t, path, body)
		if reject.Load() == 0 {
			require.Equal(t, 200, result.status, result.body)
			require.Positive(t, result.quota)
			require.Equal(t, result.quota, result.log.Quota)
			require.Contains(t, result.body, "hi")
		} else {
			require.EqualValues(t, reject.Load(), result.status, result.body)
			require.Zero(t, result.quota)
		}
		for k := range result.header {
			assert.False(t, strings.HasPrefix(strings.ToLower(k), "x-cprt-"))
		}
		require.Len(t, arrivals, 1)
		item := <-arrivals
		require.Equal(t, !private, item.direct)
		return result, item.hash
	}
	history := strings.Repeat("synthetic text ", 80000)
	const responses = "/v1/responses"
	body := func(n int) string {
		return fmt.Sprintf(`{"model":"%s","input":"%s turn %d","stream":true,"store":false,"temperature":0}`, relayTestModel, history, n)
	}
	var hashes [3][32]byte
	var charge int
	for i := range 3 {
		if i == 2 {
			require.NoError(t, cmd.Process.Signal(syscall.SIGUSR1))
		}
		result, hash := send(responses, body(i), true)
		hashes[i] = hash
		if i == 0 {
			charge = result.quota
			require.Contains(t, result.log.Other, "cpr-full-zstd")
		} else {
			require.Equal(t, charge, result.quota)
			require.Contains(t, result.log.Other, "cpr-delta")
		}
		if i == 2 {
			require.Contains(t, result.log.Other, "-refill")
		}
	}
	require.EqualValues(t, 4, exchanges.Load())
	stats := cprtransfer.Stats(ch.Id)
	require.Equal(t, 1, stats["refills"])
	require.Equal(t, 1, stats["hits"])
	var logs int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&logs).Error)
	require.EqualValues(t, 3, logs)
	t.Log("CPR sequence FULL, DELTA, MISS + FULL verified: 4 exchanges, 3 origin requests, 3 settlements")
	opts.Mode = "direct"
	save()
	for i, expected := range hashes {
		result, hash := send(responses, body(i), false)
		require.Equal(t, expected, hash)
		require.Equal(t, charge, result.quota)
	}
	opts.Mode = "observe"
	save()
	for i := range 2 {
		_, hash := send(responses, body(i), false)
		require.Equal(t, hashes[i], hash)
	}
	require.Equal(t, 1, cprtransfer.Stats(ch.Id)["observed_hits"])
	opts.Mode = "private"
	// Independently gate disjoint spans and an image moved by a non-block
	// amount. Verify with the actual receiver against direct decoded bytes.
	for _, moved := range []bool{false, true} {
		var payloads [2]string
		for i := range payloads {
			var text string
			if moved {
				text = strings.Repeat("!", i*3) + "data:image/png;base64," + strings.Repeat("QUJD", 320000)
			} else {
				text = strings.Repeat("X", 590000) + fmt.Sprint(i) + strings.Repeat("Y", 590000)
			}
			payloads[i] = fmt.Sprintf(`{"model":"%s","input":"%s","stream":true}`, relayTestModel, text)
		}
		opts.Mode = "direct"
		save()
		var reference [2][32]byte
		for i := range payloads {
			_, reference[i] = send(responses, payloads[i], false)
		}
		for _, enabled := range []bool{false, true} {
			opts.Mode = "private"
			opts.MultiCopy = enabled && !moved
			opts.MovedImages = enabled && moved
			save()
			for i := range payloads {
				out, hash := send(responses, payloads[i], true)
				require.Equal(t, reference[i], hash)
				require.Equal(t, i == 1 && enabled, strings.Contains(out.log.Other, "cpr-delta"))
			}
		}
	}

	opts.CacheRequests = false
	for _, tc := range []struct {
		path   string
		stream bool
		flag   *bool
	}{
		{responses, false, &opts.SyncResponses}, {"/v1/chat/completions", false, &opts.ChatJSON}, {"/v1/chat/completions", true, &opts.ChatSSE},
	} {
		payload := strings.Replace(body(0), `"stream":true`, fmt.Sprintf(`"stream":%t`, tc.stream), 1)
		if tc.path != responses {
			payload = fmt.Sprintf(`{"model":"%s","messages":[{"role":"user","content":"%s"}],"stream":%t}`, relayTestModel, history, tc.stream)
		}
		save()
		baseline, h1 := send(tc.path, payload, false)
		*tc.flag = true
		save()
		private, h2 := send(tc.path, payload, true)
		assert.Equal(t, h1, h2)
		assert.Equal(t, baseline.quota, private.quota)
		assert.Equal(t, normalizedReply(baseline.body), normalizedReply(private.body))
	}
	// The same downstream scanner and accounting policy must see every
	// application event. Exercise errors after output as well as empty streams.
	for _, scenario := range []struct{ name, events string }{
		{"tool", `data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"item","call_id":"fn","name":"lookup","arguments":""}}

data: {"type":"response.function_call_arguments.delta","item_id":"item","output_index":0,"delta":"{}"}

data: {"type":"response.completed","response":{"status":"completed","id":"r","output":[{"type":"function_call","id":"item","call_id":"fn","name":"lookup","arguments":"{}"}],"usage":{"input_tokens":1000,"output_tokens":20,"total_tokens":1020}}}

`},
		{"heartbeat_failure", `: heartbeat

data: {"type":"response.failed","response":{"status":"failed","id":"r","usage":null,"error":{"code":"server_error","message":"synthetic error"}}}

`},
		{"truncated", `data: {"type":"response.output_text.delta","delta":"partial"}

`},
		{"image", `data: {"type":"response.output_item.done","output_index":0,"item":{"type":"image_generation_call","id":"img","status":"completed","result":"QUJD"}}

data: {"type":"response.completed","response":{"id":"r","status":"completed","output":[{"type":"image_generation_call","id":"img","status":"completed","result":"QUJD"}],"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120}}}

`},
		{"missing_usage", `data: {"type":"response.output_text.delta","delta":"hi"}

data: {"type":"response.completed","response":{"status":"completed","id":"r","output":[]}}

`},
		{"empty", ""},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			responseOverride.Store(&scenario.events)
			defer responseOverride.Store(nil)
			var baseline relayOutcome
			for _, mode := range []string{"direct", "private"} {
				opts.Mode = mode
				save()
				outcome := h.post(t, responses, body(0))
				require.Len(t, arrivals, 1)
				require.Equal(t, mode == "direct", (<-arrivals).direct)
				if mode == "direct" {
					baseline = outcome
					continue
				}
				assert.Equal(t, baseline.status, outcome.status)
				assert.Equal(t, baseline.quota, outcome.quota)
				assert.Equal(t, baseline.log.PromptTokens, outcome.log.PromptTokens)
				assert.Equal(t, baseline.log.CompletionTokens, outcome.log.CompletionTokens)
				assert.Equal(t, gjson.Get(baseline.log.Other, "stream_status.response_status").Str, gjson.Get(outcome.log.Other, "stream_status.response_status").Str)
				if scenario.events != "" {
					assert.Equal(t, normalizedReply(baseline.body), normalizedReply(outcome.body))
				}
			}
		})
	}

	// Verify bounded sampling on a fixed session. A new configuration affects
	// the next request only, even while the old private stream is blocked.
	// The same authorized session keeps its bucket as the rate increases.
	enrolled := false
	for _, rate := range []int{0, 100, 500, 2000, 5000, 10000} {
		opts.SamplePermyriad = rate
		save()
		first := h.post(t, responses, body(0))
		require.Equal(t, 200, first.status)
		require.Len(t, arrivals, 1)
		selected := !(<-arrivals).direct
		if enrolled || rate == 10000 {
			require.True(t, selected)
		}
		if rate == 0 {
			require.False(t, selected)
		}
		enrolled = selected
		repeated, _ := send(responses, body(0), selected)
		require.Equal(t, first.quota, repeated.quota)
	}
	// Sub-threshold requests stay on the pinned direct target.
	send(responses, strings.Replace(body(0), history, history[:64<<10], 1), false)
	hold.Store(true)
	issue := func() *http.Request {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		t.Cleanup(cancel)
		req, err := http.NewRequestWithContext(ctx, "POST", h.gateway.URL+responses, strings.NewReader(body(1)))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+relayTestToken)
		req.Header.Set("Content-Type", "application/json")
		return req
	}
	startTurn := func(req *http.Request) bool {
		resp, err := h.gateway.Client().Do(req)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		answer, err := io.ReadAll(resp.Body)
		return err == nil && resp.StatusCode == 200 && bytes.Contains(answer, []byte("response.completed"))
	}
	oldTurn := make(chan bool, 1)
	pending := issue()
	go func() { oldTurn <- startTurn(pending) }()
	select {
	case old := <-arrivals:
		require.False(t, old.direct)
	case <-pending.Context().Done():
		t.Fatal("private stream did not start")
	}
	hold.Store(false)
	opts.Mode = "direct"
	save()
	require.True(t, startTurn(issue()))
	require.Len(t, arrivals, 1)
	require.True(t, (<-arrivals).direct)
	drain()
	require.True(t, <-oldTurn)
	h.waitIdle(t)
	opts.Mode = "private"
	opts.OnUnavailable = "direct_mesh"
	save()
	// A known failed capability probe is a pre-dispatch condition. A new
	// receiver generation must not be given the stopped instance's references.
	p, err := ch.CPRProfile()
	require.NoError(t, err)
	require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
	require.NoError(t, cmd.Wait())
	require.ErrorIs(t, p.Health(t.Context()), cprtransfer.ErrOffline)
	send(responses, body(0), false)
	opts.OnUnavailable = "reject"
	save()
	denied := h.post(t, responses, body(0))
	require.NotEqual(t, 200, denied.status)
	require.NotContains(t, denied.body, "transfer.test")
	require.NotContains(t, denied.body, "127.0.0.1")
	require.Zero(t, denied.quota)
	require.Empty(t, arrivals)
	testprofile.Start(t, plain.URL, direct.Listener.Addr().String())
	recovered, _ := send(responses, body(0), true)
	require.Contains(t, recovered.log.Other, "cpr-full")

	for _, status := range []int32{409, 429, 503} {
		reject.Store(status)
		result, _ := send(responses, body(0), true)
		if status != 409 {
			assert.Equal(t, "3", result.header.Get("Retry-After"))
		}
	}

	// Neither a redirect nor an origin disconnect can authorize a replay.
	for _, code := range []int32{307, -1} {
		reject.Store(code)
		failed := h.post(t, responses, body(0))
		require.NotEqual(t, 200, failed.status)
		require.Len(t, arrivals, 1)
		assert.False(t, (<-arrivals).direct)
		assert.Zero(t, failed.quota)
		assert.NotContains(t, failed.body, "transfer.test")
		assert.NotContains(t, failed.body, "X-Cprt")
	}
}
