package router

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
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
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"golang.org/x/net/http2"
)

type cprArrival struct {
	hash   [32]byte
	direct bool
	header http.Header
}

const cprJSON = `{"id":"resp_a","object":"response","model":"gpt-4o-mini","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hi"}]}],"usage":{"input_tokens":1000,"output_tokens":2000,"total_tokens":3000}}`

func TestCPRTransferRelay(t *testing.T) {
	if os.Getenv("CPR_TEST_GATEWAY") == "" {
		t.Skip("hosted relay integration")
	}
	quota := operation_setting.GetQuotaSetting()
	beforeRetries, countTokens, trust := common.RetryTimes, constant.CountToken, quota.TrustQuotaUSD
	common.RetryTimes = 2
	t.Cleanup(func() {
		common.RetryTimes, constant.CountToken, quota.TrustQuotaUSD = beforeRetries, countTokens, trust
	})
	var exchanges atomic.Int32
	clientHeaders := map[string]string{
		"session-id": "synthetic-session", "x-session-id": "synthetic-session",
		"thread-id": "synthetic-thread", "conversation-id": "synthetic-conversation",
		"x-conversation-id": "synthetic-x-conversation", "user-agent": "Synthetic-CPR/1.0",
	}
	h := newRelayHarness(t, func(c *gin.Context) {
		for name, value := range clientHeaders {
			c.Request.Header.Set(name, value)
		}
		c.Next()
	}, middleware.RequestId(), func(c *gin.Context) {
		c.Request.Header.Set("X-Cprt-Result", "miss_not_sent")
		c.Next()
		if timing := common.GetRelayTiming(c); timing != nil {
			_, stages := timing.Snapshot()
			for _, attempt := range stages.Attempts {
				if attempt.Upload != nil && strings.HasPrefix(attempt.Upload.Encoding, "cpr-") {
					if attempt.Status != 0 { // A cancelled upload or failed dial has no response.
						assert.Equal(t, "HTTP/2.0", attempt.Protocol)
					}
					exchanges.Add(1)
				}
			}
		}
	})
	require.NoError(t, model.DB.AutoMigrate(&model.AuditLog{}))
	type balances struct {
		wallet, remaining, used, requests int
		consumptions                      int64
	}
	// Also sample the actual reservation from the origin handler, before its
	// rejection can reach the relay. Equal final balances alone miss skipped holds.
	readBalances := func() balances {
		var user model.User
		var token model.Token
		var count int64
		assert.NoError(t, model.DB.First(&user, h.userID).Error)
		assert.NoError(t, model.DB.First(&token, h.tokenID).Error)
		assert.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&count).Error)
		return balances{user.Quota, token.RemainQuota, token.UsedQuota, user.RequestCount, count}
	}
	reserved := make(chan balances, 8)
	arrivals := make(chan cprArrival, 8)
	aborted := make(chan struct{}, 8)
	var reject atomic.Int32
	var responseOverride atomic.Pointer[string]
	var hold, blockReply atomic.Bool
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
		if r.TLS != nil && r.URL.Path != "/v1/alpha/search" && r.URL.Path != "/tenant/search" {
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
		arrivals <- cprArrival{hash: sha256.Sum256(raw), direct: r.TLS != nil, header: r.Header.Clone()}
		if pause {
			select {
			case <-release:
			case <-r.Context().Done():
				aborted <- struct{}{}
				return
			}
		}
		w.Header().Set("X-CPRT-Result", "miss_not_sent")
		w.Header().Set("X-CPRT-Tx", "untrusted")
		w.Header().Set("Content-Type", "application/json")
		if status := int(reject.Load()); status != 0 {
			reserved <- readBalances()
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
		if blockReply.Load() {
			io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"blocked-output\"}\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				aborted <- struct{}{}
			case <-time.After(5 * time.Second):
				t.Error("reply stop did not cancel the origin")
			}
			return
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
		if r.URL.Path == "/tenant/search" {
			io.WriteString(w, `{"results":[{"title":"custom-hi"}],"more":false}`)
		} else if r.URL.Path == "/v1/alpha/search" {
			io.WriteString(w, `{"results":[{"title":"hi"}],"more":false}`)
		} else if r.URL.Path == "/v1/chat/completions" {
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
	var routes *dto.AdvancedCustomConfig
	save := func() {
		ch.SetOtherSettings(dto.ChannelOtherSettings{CPR: &opts, AdvancedCustom: routes})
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
		t.Helper()
		result := h.post(t, path, body)
		require.Equal(t, 200, result.status, result.body)
		require.Positive(t, result.quota)
		require.Equal(t, result.quota, result.log.Quota)
		assert.Equal(t, "synthetic-session", result.log.InboundSessionID)
		assert.True(t, strings.HasPrefix(result.log.RequestId, "newapi_"))
		assert.Equal(t, result.log.RequestId, result.header.Get(common.RequestIdKey))
		require.Contains(t, result.body, "hi")
		for k := range result.header {
			assert.False(t, strings.HasPrefix(strings.ToLower(k), "x-cprt-"))
		}
		require.Len(t, arrivals, 1)
		item := <-arrivals
		require.Equal(t, !private, item.direct)
		for name, value := range clientHeaders {
			if slices.Contains(opts.ForwardHeaders, name) {
				assert.Equal(t, []string{value}, item.header.Values(name), name)
			} else {
				// The HTTP client may supply its own User-Agent.
				assert.NotContains(t, strings.Join(item.header.Values(name), ","), value, name)
			}
		}
		assert.Empty(t, item.header.Values("Session_id"))
		assert.Empty(t, item.header.Values("X-Client-Trace"))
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
			attempts := gjson.Get(result.log.Other, "admin_info.timing.attempts").Array()
			require.Len(t, attempts, 2)
			assert.EqualValues(t, 409, attempts[0].Get("status").Int())
			assert.Equal(t, "cache_miss", attempts[0].Get("upload.fallback_reason").String())
			assert.True(t, strings.HasPrefix(attempts[0].Get("upload.encoding").String(), "cpr-delta"))
			assert.Positive(t, attempts[0].Get("upload.encoded_bytes").Int())
			assert.EqualValues(t, 200, attempts[1].Get("status").Int())
			assert.True(t, strings.HasSuffix(attempts[1].Get("upload.encoding").String(), "-refill"))
			assert.Positive(t, attempts[1].Get("upload.encoded_bytes").Int())
			assert.Equal(t, attempts[0].Get("upload.original_bytes").Int(), attempts[1].Get("upload.original_bytes").Int())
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
	// Select disjoint subsets through the channel management API. The same
	// headers must reach the origin on a full upload and its following delta.
	for _, selected := range [][]string{
		{"session-id", "thread-id", "user-agent"},
		{"x-session-id", "x-conversation-id"},
	} {
		opts.ForwardHeaders = selected
		for _, mode := range []string{"direct", "private"} {
			opts.Mode = mode
			save()
			for i := range 2 {
				out, hash := send(responses, body(i), mode == "private")
				require.Equal(t, hashes[i], hash)
				if mode == "private" {
					require.Equal(t, i == 1, strings.Contains(out.log.Other, "cpr-delta"))
				}
			}
		}
	}
	opts.ForwardHeaders = nil
	opts.Mode = "private"
	// A standalone search is identity-only even above the compression
	// threshold and even on a channel with authorized snapshots.
	search := `{"model":"` + relayTestModel + `","query":"test","future":"` + strings.Repeat("search", 8192) + `"}`
	var searchCharge int
	for _, mode := range []string{"direct", "private", "private"} {
		opts.Mode = mode
		save()
		out, hash := send("/v1/alpha/search", search, mode == "private")
		assert.Equal(t, sha256.Sum256([]byte(search)), hash)
		if mode == "direct" {
			searchCharge = out.quota
			assert.Contains(t, out.log.Other, `"encoding":"identity"`)
		} else {
			assert.Equal(t, searchCharge, out.quota)
			assert.Contains(t, out.log.Other, `"encoding":"cpr-full"`)
		}
	}
	routes = &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{
		{IncomingPath: "/v1/alpha/search", UpstreamPath: "https://origin.test/tenant/search", Converter: "none"},
	}}
	save()
	custom, searchHash := send("/v1/alpha/search", search, false)
	assert.Equal(t, sha256.Sum256([]byte(search)), searchHash)
	assert.Contains(t, custom.body, "custom-hi")
	assert.Contains(t, custom.log.Other, `"fallback_reason":"unsupported_request"`)
	routes = nil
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
	// Private transport is independent of compression eligibility.
	for _, tc := range []struct {
		size     int
		encoding string
	}{{128, "cpr-full"}, {64 << 10, "cpr-full-zstd"}} {
		out, _ := send(responses, strings.Replace(body(0), history, history[:tc.size], 1), true)
		require.Contains(t, out.log.Other, `"protocol":"cpr-http"`)
		require.Contains(t, out.log.Other, `"encoding":"`+tc.encoding+`"`)
	}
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
	constant.CountToken, quota.TrustQuotaUSD = true, 0
	opts.CacheRequests = true
	waitForAbort := func() {
		t.Helper()
		select {
		case <-aborted:
		case <-time.After(5 * time.Second):
			t.Fatal("the origin did not observe cancellation")
		}
		h.waitIdle(t)
		require.Empty(t, arrivals, "one request must reach the origin at most once")
	}
	// Abort an actual client request while the origin is still waiting to send
	// headers. Check both the wallet and token before and after the refund.
	hold.Store(true)
	for _, mode := range []string{"direct", "private"} {
		opts.Mode = mode
		save()
		before := readBalances()
		req := issue()
		ctx, cancel := context.WithCancel(req.Context())
		t.Cleanup(cancel)
		done := make(chan bool, 1)
		go func() { done <- startTurn(req.WithContext(ctx)) }()
		select {
		case item := <-arrivals:
			require.Equal(t, mode == "direct", item.direct)
		case <-ctx.Done():
			t.Fatal("request did not reach the origin")
		}
		during := readBalances()
		require.Less(t, during.wallet, before.wallet)
		require.Equal(t, before.wallet-during.wallet, before.remaining-during.remaining)
		cancel()
		require.False(t, <-done)
		waitForAbort()
		require.Equal(t, before, readBalances(), mode)
	}
	t.Log("CPR direct and private cancellation closed the origin and refunded nonzero reservations")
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

	// When a reply plugin stops the first output, the receiver may already
	// have issued a snapshot. The next successful turn must still start FULL.
	registerRelayPlugin(t, `export const meta = {apiVersion:1, key:"cpr-test-reply", name:"CPR reply", version:"1.0.0", author:{name:"Test"}};
export function reply(ctx, res) {
  if (res.outputs.some(output => output.text.includes("blocked-output"))) {
    return {action:"stop", code:"reply.blocked", message:"Stopped by fixture"};
  }
  return {action:"continue"};
}`)
	setReplies := func(instances string) {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: instances}))
	}
	t.Cleanup(func() { setReplies("[]") })
	setReplies(`[{"id":"cpr-reply","name":"Check","plugin":"cpr-test-reply","enabled":true,"global":true}]`)
	blockReply.Store(true)
	var stoppedDirect relayOutcome
	opts.OnUnavailable = "reject"
	for _, mode := range []string{"direct", "private"} {
		opts.Mode = mode
		save()
		stopped := h.post(t, responses, body(0))
		require.Len(t, arrivals, 1)
		require.Equal(t, mode == "direct", (<-arrivals).direct)
		waitForAbort()
		require.Contains(t, stopped.body, "reply.blocked")
		require.NotContains(t, stopped.body, "blocked-output")
		if mode == "direct" {
			stoppedDirect = stopped
		} else {
			require.Equal(t, stoppedDirect.status, stopped.status)
			require.Equal(t, stoppedDirect.quota, stopped.quota)
			require.Equal(t, stoppedDirect.log.CompletionTokens, stopped.log.CompletionTokens)
		}
	}
	blockReply.Store(false)
	setReplies("[]")
	full, _ := send(responses, body(1), true)
	require.Contains(t, full.log.Other, "cpr-full")
	delta, _ := send(responses, body(2), true)
	require.Contains(t, delta.log.Other, "cpr-delta")

	// Keep the cached session, profile, credentials and listener address intact.
	// A failed data exchange can trip the breaker. No health endpoint or config
	// edit may refresh capabilities for this sequence.
	p, err := ch.CPRProfile()
	require.NoError(t, err)
	require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
	require.NoError(t, cmd.Wait())
	denied := func() {
		t.Helper()
		out := h.post(t, responses, body(3))
		require.GreaterOrEqual(t, out.status, 500)
		require.NotContains(t, out.body, "transfer.test")
		require.NotContains(t, out.body, "127.0.0.1")
		require.Zero(t, out.quota)
		require.Zero(t, out.log.Id)
		require.Empty(t, arrivals)
	}
	denied()
	atStop := exchanges.Load()
	prior := cprtransfer.Stats(ch.Id)
	denied()
	require.Equal(t, atStop, exchanges.Load(), "open circuit must prevent another upload")
	after := cprtransfer.Stats(ch.Id)
	for _, key := range []string{"requests", "failures", "preflight_rejected"} {
		require.Equal(t, prior[key].(int)+1, after[key], key)
	}
	cmd = testprofile.Restart(t, cmd)
	deadline := time.Now().Add(10 * time.Second)
	for {
		out := h.post(t, responses, body(4))
		if out.status == http.StatusOK {
			require.Contains(t, out.log.Other, "cpr-full")
			require.NotContains(t, out.log.Other, "cpr-delta")
			require.NotContains(t, out.log.Other, "refill")
			require.Len(t, arrivals, 1)
			require.False(t, (<-arrivals).direct)
			require.Equal(t, atStop+1, exchanges.Load())
			break
		}
		require.GreaterOrEqual(t, out.status, 500)
		require.Zero(t, out.quota)
		require.Empty(t, arrivals)
		require.True(t, time.Now().Before(deadline), "circuit did not recover: %s", out.body)
		<-time.After(250 * time.Millisecond)
	}
	current, err := ch.CPRProfile()
	require.NoError(t, err)
	require.Same(t, p, current)
	recovered, _ := send(responses, body(5), true)
	require.Contains(t, recovered.log.Other, "cpr-delta")
	require.Equal(t, atStop+2, exchanges.Load())
	t.Log("CPR same-address recovery resumed FULL then DELTA without a manual health probe")

	// Neither application errors, a redirect nor an origin disconnect can
	// authorize a replay. Compare real nonzero reservations across both paths.
	for _, code := range []int32{409, 429, 503, 307, -1} {
		var debit int
		for _, mode := range []string{"direct", "private"} {
			opts.Mode = mode
			save()
			reject.Store(code)
			before := readBalances()
			out := h.post(t, responses, body(0))
			require.Len(t, arrivals, 1)
			require.Equal(t, mode == "direct", (<-arrivals).direct)
			require.Len(t, reserved, 1)
			during := <-reserved
			require.Less(t, during.wallet, before.wallet)
			require.Equal(t, before.wallet-during.wallet, before.remaining-during.remaining)
			if mode == "direct" {
				debit = before.wallet - during.wallet
			} else {
				require.Equal(t, debit, before.wallet-during.wallet)
			}
			if code == 409 || code == 429 || code == 503 {
				require.EqualValues(t, code, out.status, out.body)
			} else {
				require.NotEqual(t, 200, out.status)
			}
			if code == 429 || code == 503 {
				require.Equal(t, "3", out.header.Get("Retry-After"))
			}
			require.Zero(t, out.quota)
			require.Zero(t, out.log.Id)
			require.Equal(t, before, readBalances())
			require.NotContains(t, out.body, "transfer.test")
			require.NotContains(t, out.body, "X-Cprt")
		}
	}
	reject.Store(0)
	t.Log("CPR direct and private refunded equal nonzero reservations on 409, 429, 503, redirect and origin disconnect")

	// Local observations stay visible to the administrator during an outage.
	require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
	require.NoError(t, cmd.Wait())
	opts.Mode = "observe"
	save()
	prior = cprtransfer.Stats(ch.Id)
	for i := range 2 {
		_, hash := send(responses, body(i), false)
		require.Equal(t, hashes[i], hash)
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(ch.Id)}}
	c.Request = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/channel/%d/cpr/health", ch.Id), nil)
	controller.GetCPRHealth(c)
	result := gjson.ParseBytes(recorder.Body.Bytes())
	require.True(t, result.Get("success").Bool(), recorder.Body.String())
	require.Equal(t, "offline", result.Get("data.transport_status").Str)
	require.EqualValues(t, prior["observed"].(int)+2, result.Get("data.observed").Int())
	require.EqualValues(t, prior["observed_hits"].(int)+1, result.Get("data.observed_hits").Int())
	require.Positive(t, result.Get("data.reusable_bytes").Int())
	opts.Mode, opts.OnUnavailable = "private", "direct_mesh"
	save()
	send(responses, body(0), false)
}

// On an isolated mTLS link, forward the capability probe and the actual
// upload unchanged. Lose only the reply after Rust has received origin headers.
// Both signals can cause transparent retries on replayable HTTP/2 requests.
func TestCPRPrivateUnknownDelivery(t *testing.T) {
	pki := os.Getenv("CPR_TEST_PKI")
	if pki == "" {
		t.Skip("hosted private HTTP/2 test")
	}
	server, err := tls.LoadX509KeyPair(pki+"/server.pem", pki+"/server.key")
	require.NoError(t, err)
	client, err := tls.LoadX509KeyPair(pki+"/client.pem", pki+"/client.key")
	require.NoError(t, err)
	ca, err := os.ReadFile(pki + "/ca.pem")
	require.NoError(t, err)
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(ca))
	for _, signal := range []string{"RST_STREAM", "GOAWAY"} {
		t.Run(signal, func(t *testing.T) {
			h := newRelayHarness(t, middleware.RequestId(), func(c *gin.Context) { c.Request.Header.Set("Session-Id", "lost-reply"); c.Next() })
			var calls atomic.Int32
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				_, err := io.Copy(io.Discard, r.Body)
				assert.NoError(t, err)
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":%s}\n\n", cprJSON)
			}))
			t.Cleanup(origin.Close)
			testprofile.Start(t, origin.URL, "127.0.0.1:443")
			ch := h.newChannel(constant.ChannelTypeCPR, "fixture")
			ch.BaseURL = common.GetPointer("https://origin.test")
			ch.SetOtherSettings(dto.ChannelOtherSettings{CPR: &dto.CPRChannelConfig{Profile: "test", Mode: "private", OnUnavailable: "direct_mesh", SamplePermyriad: 10000}})
			h.install(t, ch)
			link, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{
				Certificates: []tls.Certificate{server}, ClientCAs: roots, ClientAuth: tls.RequireAndVerifyClientCert,
				MinVersion: tls.VersionTLS13, NextProtos: []string{"h2"},
			})
			require.NoError(t, err)
			defer link.Close()
			file := os.Getenv("CPR_TRANSFER_PROFILES_FILE")
			content, err := os.ReadFile(file)
			require.NoError(t, err)
			var manifest map[string]map[string]map[string]any
			require.NoError(t, common.Unmarshal(content, &manifest))
			profile := manifest["profiles"]["test"]
			dest := profile["transfer_dial"].(string)
			profile["transfer_dial"] = link.Addr().String()
			content, err = common.Marshal(manifest)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(file, content, 0600))
			injected := make(chan error, 1)
			go func() {
				incoming, err := link.Accept()
				if err != nil {
					injected <- err
					return
				}
				defer incoming.Close()
				defer link.Close()
				deadline := time.Now().Add(10 * time.Second)
				incoming.SetDeadline(deadline)
				outgoing, err := tls.DialWithDialer(&net.Dialer{Deadline: deadline}, "tcp", dest, &tls.Config{
					RootCAs: roots, ServerName: "transfer.test", Certificates: []tls.Certificate{client}, MinVersion: tls.VersionTLS13, NextProtos: []string{"h2"},
				})
				if err != nil {
					injected <- err
					return
				}
				defer outgoing.Close()
				outgoing.SetDeadline(deadline)
				go func() { io.Copy(outgoing, incoming); outgoing.CloseWrite() }()
				var raw bytes.Buffer
				framer := http2.NewFramer(incoming, io.TeeReader(outgoing, &raw))
				for {
					frame, err := framer.ReadFrame()
					if err != nil {
						injected <- err
						return
					}
					header := frame.Header()
					// Stream 1 is the successful probe on this fresh profile.
					if header.Type == http2.FrameHeaders && header.StreamID > 1 {
						if signal == "GOAWAY" {
							injected <- framer.WriteGoAway(1, http2.ErrCodeNo, nil)
						} else {
							injected <- framer.WriteRSTStream(header.StreamID, http2.ErrCodeRefusedStream)
						}
						return
					}
					if _, err = raw.WriteTo(incoming); err != nil {
						injected <- err
						return
					}
				}
			}()
			out := h.post(t, "/v1/responses", fmt.Sprintf(`{"model":"%s","input":"%s","stream":true}`, relayTestModel, strings.Repeat("text ", 230000)))
			select {
			case err := <-injected:
				require.NoError(t, err)
			case <-time.After(10 * time.Second):
				t.Fatal("no private exchange")
			}
			require.Equal(t, http.StatusBadGateway, out.status)
			require.EqualValues(t, 1, calls.Load())
			require.Zero(t, out.quota)
			require.Zero(t, out.log.Id)
			require.Empty(t, h.upstream.captured())
		})
	}
}
