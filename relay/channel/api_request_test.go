package channel

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appconstant "github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewTaskAPIRequestInheritsClientCancellation(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	requestContext, cancel := context.WithCancel(context.Background())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(requestContext)

	upstream, err := newTaskAPIRequest(c, "https://provider.example/tasks", nil)
	require.NoError(t, err)
	cancel()

	require.ErrorIs(t, upstream.Context().Err(), context.Canceled)
}

func TestProcessHeaderOverride_ChannelTestSkipsPassthroughRules(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: true,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"*": "",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Empty(t, headers)
}

func TestProcessHeaderOverride_ChannelTestSkipsClientHeaderPlaceholder(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: true,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"X-Upstream-Trace": "{client_header:X-Trace-Id}",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	_, ok := headers["x-upstream-trace"]
	require.False(t, ok)
}

func TestProcessHeaderOverride_NonTestKeepsClientHeaderPlaceholder(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: false,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"X-Upstream-Trace": "{client_header:X-Trace-Id}",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "trace-123", headers["x-upstream-trace"])
}

func TestProcessHeaderOverride_RuntimeOverrideIsFinalHeaderMap(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		IsChannelTest:             false,
		UseRuntimeHeadersOverride: true,
		RuntimeHeadersOverride: map[string]any{
			"x-static":  "runtime-value",
			"x-runtime": "runtime-only",
		},
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"X-Static": "legacy-value",
				"X-Legacy": "legacy-only",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "runtime-value", headers["x-static"])
	require.Equal(t, "runtime-only", headers["x-runtime"])
	_, exists := headers["x-legacy"]
	require.False(t, exists)
}

func TestProcessHeaderOverride_PassthroughSkipsAcceptEncoding(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")
	ctx.Request.Header.Set("Accept-Encoding", "gzip")

	info := &relaycommon.RelayInfo{
		IsChannelTest: false,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"*": "",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "trace-123", headers["x-trace-id"])

	_, hasAcceptEncoding := headers["accept-encoding"]
	require.False(t, hasAcceptEncoding)
}

func TestProcessHeaderOverride_PassHeadersTemplateSetsRuntimeHeaders(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	ctx.Request.Header.Set("Originator", "Codex CLI")
	ctx.Request.Header.Set("Session_id", "sess-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: false,
		RequestHeaders: map[string]string{
			"Originator": "Codex CLI",
			"Session_id": "sess-123",
		},
		ChannelMeta: &relaycommon.ChannelMeta{
			ParamOverride: map[string]any{
				"operations": []any{
					map[string]any{
						"mode":  "pass_headers",
						"value": []any{"Originator", "Session_id", "X-Codex-Beta-Features"},
					},
				},
			},
			HeadersOverride: map[string]any{
				"X-Static": "legacy-value",
			},
		},
	}

	_, err := relaycommon.ApplyParamOverrideWithRelayInfo([]byte(`{"model":"gpt-4.1"}`), info)
	require.NoError(t, err)
	require.True(t, info.UseRuntimeHeadersOverride)
	require.Equal(t, "Codex CLI", info.RuntimeHeadersOverride["originator"])
	require.Equal(t, "sess-123", info.RuntimeHeadersOverride["session_id"])
	_, exists := info.RuntimeHeadersOverride["x-codex-beta-features"]
	require.False(t, exists)
	require.Equal(t, "legacy-value", info.RuntimeHeadersOverride["x-static"])

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "Codex CLI", headers["originator"])
	require.Equal(t, "sess-123", headers["session_id"])
	_, exists = headers["x-codex-beta-features"]
	require.False(t, exists)

	upstreamReq := httptest.NewRequest(http.MethodPost, "https://example.com/v1/responses", nil)
	applyHeaderOverrideToRequest(upstreamReq, headers)
	require.Equal(t, "Codex CLI", upstreamReq.Header.Get("Originator"))
	require.Equal(t, "sess-123", upstreamReq.Header.Get("Session_id"))
	require.Empty(t, upstreamReq.Header.Get("X-Codex-Beta-Features"))
}

func TestToWebSocketURL(t *testing.T) {
	for input, want := range map[string]string{
		"https://api.openai.com/v1/responses":             "wss://api.openai.com/v1/responses",
		"http://127.0.0.1:3000/v1/responses":              "ws://127.0.0.1:3000/v1/responses",
		"wss://chatgpt.com/backend-api/codex/responses":   "wss://chatgpt.com/backend-api/codex/responses",
		"ws://127.0.0.1:3000/backend-api/codex/responses": "ws://127.0.0.1:3000/backend-api/codex/responses",
	} {
		assert.Equal(t, want, toWebSocketURL(input), input)
	}
}

type responsesTestAdaptor struct {
	Adaptor
	target string
}

func (a responsesTestAdaptor) GetRequestURL(*relaycommon.RelayInfo) (string, error) {
	return a.target, nil
}
func (a responsesTestAdaptor) SetupRequestHeader(c *gin.Context, header *http.Header, info *relaycommon.RelayInfo) error {
	SetupApiRequestHeader(info, c, header)
	return nil
}

func TestResponsesCancelDuringUpload(t *testing.T) {
	for _, stage := range []string{"before dial", "during upload"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			const size = 8 << 20
			received := make(chan int64, 1)
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n, _ := io.CopyN(io.Discard, r.Body, 1)
				cancel()
				<-release
				rest, _ := io.Copy(io.Discard, r.Body)
				received <- n + rest
			}))
			defer server.Close()
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			if stage == "before dial" {
				cancel()
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, IsStream: true, RelayMode: constant.RelayModeResponses}
			done := make(chan error, 1)
			go func() {
				resp, err := DoApiRequest(responsesTestAdaptor{target: server.URL}, c, info, strings.NewReader(strings.Repeat("a", size)))
				if resp != nil {
					resp.Body.Close()
				}
				done <- err
			}()
			select {
			case err := <-done:
				var apiErr *types.NewAPIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, types.ErrorCode("request_cancelled"), apiErr.GetErrorCode())
				assert.True(t, types.IsSkipRetryError(apiErr))
			case <-time.After(5 * time.Second):
				t.Fatal("upstream request did not return on cancellation")
			}
			// Joining the server also checks that closing the upload unblocks its reader.
			unblock()
			server.Close()
			if stage == "before dial" {
				assert.Empty(t, received)
			} else {
				require.Len(t, received, 1)
				assert.Less(t, <-received, int64(size))
			}
		})
	}
}

func TestCPRSelectedClientHeaders(t *testing.T) {
	names := []string{"session-id", "thread-id", "x-session-id", "x-conversation-id", "user-agent"}
	cfg := &dto.CPRChannelConfig{Profile: "test", Mode: "direct", OnUnavailable: "reject", ForwardHeaders: names}
	require.NoError(t, cfg.Validate())
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType:          appconstant.ChannelTypeCPR,
		ChannelOtherSettings: dto.ChannelOtherSettings{CPR: cfg},
	}}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	receive := func() http.Header {
		dst := http.Header{}
		SetupApiRequestHeader(info, ctx, &dst)
		dst.Del("Content-Type")
		dst.Del("Accept")
		return dst
	}
	src := ctx.Request.Header
	src.Set("Session_id", "native")
	src.Set("Session-Id", "native")
	src.Set("X-Session-Id", "preference")
	src.Set("User-Agent", "ExampleClient/1.2 (Linux, x86_64)")
	before := src.Clone()
	assert.Equal(t, http.Header{"Session-Id": {"native"}, "X-Session-Id": {"preference"}, "User-Agent": {"ExampleClient/1.2 (Linux, x86_64)"}}, receive())
	assert.Equal(t, before, src)
	src.Del("Session-Id")
	src.Del("Session_id")
	cfg.ForwardHeaders = []string{"session-id"}
	assert.Empty(t, receive(), "X-Session-Id must not synthesize a native Codex session")

	// Even stale or unvalidated configuration cannot select other fields.
	for _, name := range []string{"*", "Authorization", "authorization", "cookie", "x-api-key", "x-cprt-tx", "host", "x-forwarded-for", "x-real-ip", "x-codex-turn-state", "conversation-id"} {
		src.Set(name, "unselected")
		cfg.ForwardHeaders = []string{name}
		assert.Error(t, cfg.Validate())
		assert.Empty(t, receive(), name)
	}
	cfg.ForwardHeaders = names
	info.IsChannelTest = true
	assert.Empty(t, receive())
	info.IsChannelTest = false
	ctx.Set("cpr_manual_test", true)
	assert.Empty(t, receive())
	ctx.Set("cpr_manual_test", false)
	info.ChannelType = appconstant.ChannelTypeAdvancedCustom
	assert.Empty(t, receive())
	info.ChannelType = appconstant.ChannelTypeCPR
	for _, tt := range []struct {
		name string
		in   http.Header
	}{
		{"conflicting aliases", http.Header{"Session-Id": {"a"}, "Session_id": {"b"}}},
		{"duplicates", http.Header{"X-Session-Id": {"a", "b"}}},
		{"joined ID", http.Header{"Session-Id": {"a,b"}}},
		{"whitespace", http.Header{"Thread-Id": {"a b"}}},
		{"long ID", http.Header{"X-Conversation-Id": {strings.Repeat("a", 257)}}},
		{"long UA", http.Header{"User-Agent": {strings.Repeat("A", 1025)}}},
		{"multiline", http.Header{"User-Agent": {"client\r\nOther: value"}}},
		{"duplicate UA", http.Header{"User-Agent": {"app", "other"}}},
		{"hop by hop", http.Header{"Connection": {"keep-alive, session-ID", "USER-AGENT"}, "Session-Id": {"a"}, "User-Agent": {"agent"}}},
		{"hop by hop alias", http.Header{"Connection": {"Session_id"}, "Session_id": {"a"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx.Request.Header = tt.in
			assert.Empty(t, receive())
		})
	}
}

func TestCPRRetryAdvice(t *testing.T) {
	const date = "Mon, 10 May 2027 13:10:09 GMT"
	for _, tc := range []struct {
		seconds, millis         []string
		wantSeconds, wantMillis string
	}{
		{[]string{"0"}, []string{"0050"}, "0", "50"},
		{[]string{date}, nil, date, ""},
		{[]string{"-1"}, []string{"1.5"}, "", ""},
		{[]string{"1", "2"}, []string{date}, "", ""},
		{[]string{"untrusted text"}, []string{"1", "2"}, "", ""},
	} {
		out := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(out)
		copyCPRRetryAdvice(c, http.Header{"Retry-After": tc.seconds, "Retry-After-Ms": tc.millis})
		assert.Equal(t, tc.wantSeconds, out.Header().Get("Retry-After"))
		assert.Equal(t, tc.wantMillis, out.Header().Get("Retry-After-Ms"))
	}
}

func TestCPRCancelDuringTLSHandshake(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	once := sync.OnceFunc(func() { close(started); <-release })
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
		once()
		return nil, nil
	}}
	server.StartTLS()
	defer server.Close()
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()
	service.InitHttpClient()
	client := service.GetHttpClient()
	prev := client.Transport
	client.Transport = server.Client().Transport
	defer func() { client.CloseIdleConnections(); client.Transport = prev }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	post := func(ctx context.Context) error {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)
		c.Request.Header.Set("Content-Type", "application/json")
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, IsStream: true, RelayMode: constant.RelayModeResponses}
		resp, err := DoApiRequest(responsesTestAdaptor{target: server.URL + "/v1/responses"}, c, info, strings.NewReader(`{"input":"fixture"}`))
		if resp != nil {
			resp.Body.Close()
		}
		return err
	}
	done := make(chan error, 1)
	go func() { done <- post(ctx) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("handshake not started")
	}
	cancel()
	select {
	case err := <-done:
		var apiErr *types.NewAPIError
		require.ErrorAs(t, err, &apiErr)
		require.Equal(t, types.ErrorCode("request_cancelled"), apiErr.GetErrorCode())
		assert.True(t, types.IsSkipRetryError(apiErr))
	case <-time.After(2 * time.Second):
		t.Fatal("request blocked until the TLS handshake ended")
	}
	assert.Zero(t, calls.Load())
	finish()
	next, stop := context.WithTimeout(t.Context(), 4*time.Second)
	defer stop()
	require.NoError(t, post(next))
	client.CloseIdleConnections()
	server.Close()
	assert.EqualValues(t, 1, calls.Load(), "only the new request can reach the origin")
}

type signingFixture struct {
	responsesTestAdaptor
	route  dto.AdvancedCustomRoute
	signed *atomic.Int32
}

func (a signingFixture) CPRRoute() dto.AdvancedCustomRoute { return a.route }
func (a signingFixture) SignUpstreamRequest(_ *gin.Context, _ *relaycommon.RelayInfo, _ string, _ *url.URL, h http.Header) error {
	a.signed.Add(1)
	if h.Get("Content-Encoding") != "zstd" {
		return errors.New("unexpected content encoding")
	}
	h.Set("X-Fixture-Signature", "signed")
	return nil
}

func TestCPRSigningAndTarget(t *testing.T) {
	var calls, signed atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "signed", r.Header.Get("X-Fixture-Signature"))
		assert.Equal(t, "zstd", r.Header.Get("Content-Encoding"))
		n, err := io.Copy(io.Discard, r.Body)
		assert.NoError(t, err)
		assert.Positive(t, n)
		assert.Equal(t, n, r.ContentLength)
		w.WriteHeader(204)
	}))
	defer server.Close()
	service.InitHttpClient()
	client := service.GetHttpClient()
	prev := client.Transport
	client.Transport = server.Client().Transport
	defer func() { client.CloseIdleConnections(); client.Transport = prev }()
	target := server.URL + "/v1/responses"
	fixture := signingFixture{responsesTestAdaptor: responsesTestAdaptor{target: target}, signed: &signed, route: dto.AdvancedCustomRoute{IncomingPath: " /v1/responses ", UpstreamPath: target, CPRTransport: true}}
	for _, wrongHost := range []bool{true, false} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
		c.Request.Header.Set("Content-Type", "application/json")
		meta := &relaycommon.ChannelMeta{ChannelType: appconstant.ChannelTypeAdvancedCustom, ChannelOtherSettings: dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{CPRZstd: true}}}
		info := &relaycommon.RelayInfo{ChannelMeta: meta, RelayMode: constant.RelayModeResponses}
		if wrongHost {
			info.HeadersOverride = map[string]any{"Host": "other.invalid"}
		}
		resp, err := DoApiRequest(fixture, c, info, strings.NewReader(`{"input":"`+strings.Repeat("a", 64000)+`"}`))
		if wrongHost {
			require.Error(t, err)
			assert.Nil(t, resp)
			assert.Zero(t, calls.Load())
			conn, err := DoWssRequest(fixture, c, info, nil)
			require.ErrorContains(t, err, "invalid CPR transport target")
			assert.Nil(t, conn)
			assert.Zero(t, signed.Load())
			continue
		}
		require.NoError(t, err)
		require.NotNil(t, resp)
		require.NoError(t, resp.Body.Close())
		assert.Equal(t, 204, resp.StatusCode)
	}
	assert.EqualValues(t, 1, signed.Load())
	assert.EqualValues(t, 1, calls.Load())
}

func TestCPRFixedGeminiStreamTarget(t *testing.T) {
	const origin = "https://origin.test"
	const generate = "/v1beta/models/flash:generateContent"
	const stream = "/v1beta/models/flash:streamGenerateContent"
	const gemini = "/v1beta/models/{model}:generateContent"
	const converted = relayconvert.ConverterOpenAIResponsesToGemini
	opts := &dto.CPRChannelConfig{Profile: "test"}
	for _, tc := range []struct {
		name, path, converter string
		format                types.RelayFormat
		isStream              bool
		target                string
		allowed               bool
	}{
		{"native stream", gemini, "none", types.RelayFormatGemini, true, origin + stream + "?alt=sse", true},
		{"converted Responses", "/v1/responses", converted, types.RelayFormatOpenAIResponses, true, origin + stream + "?alt=sse", true},
		{"converted Chat", "/v1/chat/completions", relayconvert.ConverterOpenAIChatToGeminiContent, types.RelayFormatOpenAI, true, origin + stream + "?alt=sse", true},
		{"sync", gemini, "none", types.RelayFormatGemini, false, origin + generate, true},
		{"sync cannot switch", gemini, "none", types.RelayFormatGemini, false, origin + stream + "?alt=sse", false},
		{"different origin", gemini, "none", types.RelayFormatGemini, true, "https://other.test" + stream + "?alt=sse", false},
		{"different model", gemini, "none", types.RelayFormatGemini, true, origin + "/v1beta/models/other:streamGenerateContent?alt=sse", false},
		{"missing SSE query", gemini, "none", types.RelayFormatGemini, true, origin + stream, false},
		{"extra query", gemini, "none", types.RelayFormatGemini, true, origin + stream + "?alt=sse&x=1", false},
		{"non Gemini", "/v1/responses", "none", types.RelayFormatOpenAIResponses, true, origin + stream + "?alt=sse", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType: appconstant.ChannelTypeCPR, ChannelBaseUrl: origin, ChannelOtherSettings: dto.ChannelOtherSettings{CPR: opts},
			}, RelayFormat: tc.format, IsStream: tc.isStream}
			fixture := signingFixture{route: dto.AdvancedCustomRoute{IncomingPath: tc.path, UpstreamPath: origin + generate, Converter: tc.converter}}
			target, err := url.Parse(tc.target)
			require.NoError(t, err)
			route, err := checkCPRTarget(fixture, info, target, target.Host, "https")
			if !tc.allowed {
				require.ErrorContains(t, err, "invalid CPR transport target")
				return
			}
			require.NoError(t, err)
			assert.True(t, route.CPRTransport)
			assert.False(t, route.SupportsCPRZstd())
			info.ChannelType = appconstant.ChannelTypeAdvancedCustom
			legacy, err := checkCPRTarget(fixture, info, target, target.Host, "https")
			require.NoError(t, err)
			assert.False(t, legacy.CPRTransport)
		})
	}
}
