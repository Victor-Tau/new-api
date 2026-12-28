package helper

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type headerCommitWriter struct {
	*httptest.ResponseRecorder
	headerStarted chan struct{}
	once          sync.Once
}

func (w *headerCommitWriter) WriteHeader(code int) {
	// Let the scanner start while the first keepalive snapshots the headers.
	w.once.Do(func() { close(w.headerStarted) })
	w.ResponseRecorder.WriteHeader(code)
}

func TestStreamScannerHandler_RequestKeepAliveHandoff(t *testing.T) {
	settings := operation_setting.GetGeneralSetting()
	previousEnabled, previousInterval := settings.PingIntervalEnabled, settings.PingIntervalSeconds
	settings.PingIntervalEnabled, settings.PingIntervalSeconds = true, 60
	t.Cleanup(func() {
		settings.PingIntervalEnabled, settings.PingIntervalSeconds = previousEnabled, previousInterval
	})

	for _, test := range []struct {
		name        string
		interval    time.Duration
		waitForPing bool
	}{
		{name: "before first keepalive", interval: time.Hour},
		{name: "during header commit", interval: time.Millisecond, waitForPing: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			writer := &headerCommitWriter{
				ResponseRecorder: httptest.NewRecorder(),
				headerStarted:    make(chan struct{}),
			}
			c, _ := gin.CreateTestContext(writer)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			stop := StartStreamKeepAlive(c, test.interval)
			defer stop()
			if test.waitForPing {
				select {
				case <-writer.headerStarted:
				case <-time.After(time.Second):
					t.Fatal("keepalive did not start")
				}
			}

			resp := &http.Response{
				Header: http.Header{
					"X-Reasoning-Included": {"true"},
					"X-Codex-Turn-State":   {"turn-state"},
				},
				Body: io.NopCloser(strings.NewReader("data: chunk\n\ndata: [DONE]\n\n")),
			}
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
			var received []string
			StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {
				received = append(received, data)
				assert.NoError(t, StringData(c, data))
			})
			stop()

			require.NotNil(t, info.StreamStatus)
			assert.True(t, info.StreamStatus.IsNormalEnd())
			assert.Equal(t, []string{"chunk"}, received)
			assert.True(t, strings.HasSuffix(writer.Body.String(), "data: chunk\n\n"))
			if test.waitForPing {
				assert.True(t, strings.HasPrefix(writer.Body.String(), ": PING\n\n"))
			} else {
				assert.Equal(t, "data: chunk\n\n", writer.Body.String())
				assert.Equal(t, "true", writer.Result().Header.Get("X-Reasoning-Included"))
				assert.Equal(t, "turn-state", writer.Result().Header.Get("X-Codex-Turn-State"))
			}
		})
	}
}

func init() {
	gin.SetMode(gin.TestMode)
	if constant.StreamingTimeout == 0 {
		constant.StreamingTimeout = 30
	}
}

func setupStreamTest(t *testing.T, body io.Reader) (*gin.Context, *http.Response, *relaycommon.RelayInfo) {
	t.Helper()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	resp := &http.Response{
		Body: io.NopCloser(body),
	}

	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{},
	}

	return c, resp, info
}

func buildSSEBody(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "data: {\"id\":%d,\"choices\":[{\"delta\":{\"content\":\"token_%d\"}}]}\n", i, i)
	}
	b.WriteString("data: [DONE]\n")
	return b.String()
}

// ---------- Basic correctness ----------

func TestStreamScannerHandler_NilInputs(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)

	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}

	StreamScannerHandler(c, nil, info, func(data string, sr *StreamResult) {})
	StreamScannerHandler(c, &http.Response{Body: io.NopCloser(strings.NewReader(""))}, info, nil)
}

func TestNewStreamScanner_AllowsLargeStreamLine(t *testing.T) {
	oldBufferMB := constant.StreamScannerMaxBufferMB
	constant.StreamScannerMaxBufferMB = 1
	t.Cleanup(func() {
		constant.StreamScannerMaxBufferMB = oldBufferMB
	})

	payload := strings.Repeat("x", 128<<10)
	scanner := NewStreamScanner(strings.NewReader("data: " + payload + "\n"))
	scanner.Split(bufio.ScanLines)

	require.True(t, scanner.Scan())
	assert.Equal(t, "data: "+payload, scanner.Text())
	require.NoError(t, scanner.Err())
	scanner = NewStreamScanner(strings.NewReader(strings.Repeat("x", 1<<20)+"\n"), 2<<20)
	assert.False(t, scanner.Scan())
	require.ErrorIs(t, scanner.Err(), bufio.ErrTooLong)
}

func TestStreamScannerHandler_EmptyBody(t *testing.T) {
	t.Parallel()

	c, resp, info := setupStreamTest(t, strings.NewReader(""))

	var called atomic.Bool
	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
		called.Store(true)
	})

	assert.False(t, called.Load(), "handler should not be called for empty body")
}

func TestStreamScannerHandler_1000Chunks(t *testing.T) {
	t.Parallel()

	const numChunks = 1000
	body := buildSSEBody(numChunks)
	c, resp, info := setupStreamTest(t, strings.NewReader(body))

	var count atomic.Int64
	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
		count.Add(1)
	})

	assert.Equal(t, int64(numChunks), count.Load())
	assert.Equal(t, numChunks, info.ReceivedResponseCount)
}

func TestStreamScannerHandler_OrderPreserved(t *testing.T) {
	t.Parallel()

	const numChunks = 500
	body := buildSSEBody(numChunks)
	c, resp, info := setupStreamTest(t, strings.NewReader(body))

	var mu sync.Mutex
	received := make([]string, 0, numChunks)

	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
		mu.Lock()
		received = append(received, data)
		mu.Unlock()
	})

	require.Equal(t, numChunks, len(received))
	for i := range numChunks {
		expected := fmt.Sprintf("{\"id\":%d,\"choices\":[{\"delta\":{\"content\":\"token_%d\"}}]}", i, i)
		assert.Equal(t, expected, received[i], "chunk %d out of order", i)
	}
}

func TestStreamScannerHandler_DoneStopsScanner(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name string
		line string
		want []string
	}{
		{name: "bare", line: "[DONE]", want: []string{"before"}},
		{name: "bare with whitespace", line: " \t[DONE] \t\r", want: []string{"before"}},
		{name: "data prefixed", line: "data: [DONE]", want: []string{"before"}},
		{name: "data without space", line: "data:[DONE]", want: []string{"before"}},
		{name: "data with whitespace", line: "data: \t[DONE] \t\r", want: []string{"before"}},
		{name: "bare prefix is not done", line: "[DONE]extra", want: []string{"before", "after"}},
		{name: "data prefix is not done", line: "data: [DONE]extra", want: []string{"before", "[DONE]extra", "after"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := "data: before\n" + test.line + "\ndata: after\ndata: [DONE]\n"
			c, resp, info := setupStreamTest(t, strings.NewReader(body))
			info.DisablePing = true

			var received []string
			StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {
				received = append(received, data)
			})

			assert.Equal(t, test.want, received)
			require.NotNil(t, info.StreamStatus)
			assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason)
			assert.NoError(t, info.StreamStatus.EndError)
			assert.Equal(t, len(test.want), info.ReceivedResponseCount)
		})
	}
}

func TestStreamScannerHandler_StopStopsStream(t *testing.T) {
	t.Parallel()

	const numChunks = 200
	body := buildSSEBody(numChunks)
	c, resp, info := setupStreamTest(t, strings.NewReader(body))

	const stopAt int64 = 50
	var count atomic.Int64
	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
		n := count.Add(1)
		if n >= stopAt {
			sr.Stop(fmt.Errorf("fatal at %d", n))
		}
	})

	assert.Equal(t, stopAt, count.Load())
	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamEndReasonHandlerStop, info.StreamStatus.EndReason)
}

func TestStreamScannerHandler_SkipsNonDataLines(t *testing.T) {
	t.Parallel()

	var b strings.Builder
	b.WriteString(": comment line\n")
	b.WriteString("event: message\n")
	b.WriteString("id: 12345\n")
	b.WriteString("retry: 5000\n")
	for i := range 100 {
		fmt.Fprintf(&b, "data: payload_%d\n", i)
		b.WriteString(": interleaved comment\n")
	}
	b.WriteString("data: [DONE]\n")

	c, resp, info := setupStreamTest(t, strings.NewReader(b.String()))

	var count atomic.Int64
	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
		count.Add(1)
	})

	assert.Equal(t, int64(100), count.Load())
}

func TestStreamScannerHandler_DataWithExtraSpaces(t *testing.T) {
	t.Parallel()

	body := "data:   {\"trimmed\":true}  \ndata: [DONE]\n"
	c, resp, info := setupStreamTest(t, strings.NewReader(body))

	var got string
	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
		got = data
	})

	assert.Equal(t, "{\"trimmed\":true}", got)
}

// TestStreamScannerHandler_ClientCancelAbortsUpstreamAndReturns pins the
// disconnect contract: when the client goes away, the handler must return
// promptly (all goroutines joined, so the gin.Context can never leak into a
// pooled reuse), the upstream body must be closed to stop token generation,
// and no data received after the disconnect may be processed or written.
func TestStreamScannerHandler_ClientCancelAbortsUpstreamAndReturns(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pr, pw := io.Pipe()
	t.Cleanup(func() {
		_ = pr.Close()
		_ = pw.Close()
	})

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)

	resp := &http.Response{Body: pr}
	info := &relaycommon.RelayInfo{
		DisablePing: true,
		ChannelMeta: &relaycommon.ChannelMeta{},
	}

	var count atomic.Int64
	firstHandled := make(chan struct{})
	done := make(chan struct{})
	go func() {
		StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
			count.Add(1)
			_ = StringData(c, data)
			if data == "first" {
				close(firstHandled)
			}
		})
		close(done)
	}()

	_, err := fmt.Fprint(pw, "data: first\n")
	require.NoError(t, err)

	select {
	case <-firstHandled:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first chunk")
	}

	cancel()

	// The handler must return without any further upstream input: cleanup
	// closes resp.Body, which unblocks the scanner goroutine.
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not return after client disconnect")
	}

	// Upstream read side must be closed so the provider stops generating
	// (and billing) for a request nobody is listening to.
	_, err = fmt.Fprint(pw, "data: second\n")
	require.ErrorIs(t, err, io.ErrClosedPipe, "upstream body should be closed after client disconnect")

	assert.Equal(t, int64(1), count.Load(), "no chunk after disconnect should be processed")
	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamEndReasonClientGone, info.StreamStatus.EndReason)

	body := recorder.Body.String()
	assert.Contains(t, body, "first")
	assert.NotContains(t, body, "second")
}

// ---------- Ping tests ----------

func TestStreamScannerHandler_PingSentDuringSlowUpstream(t *testing.T) {
	setting := operation_setting.GetGeneralSetting()
	oldEnabled := setting.PingIntervalEnabled
	oldSeconds := setting.PingIntervalSeconds
	setting.PingIntervalEnabled = true
	setting.PingIntervalSeconds = 1
	t.Cleanup(func() {
		setting.PingIntervalEnabled = oldEnabled
		setting.PingIntervalSeconds = oldSeconds
	})

	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		for i := range 4 {
			fmt.Fprintf(pw, "data: chunk_%d\n", i)
			time.Sleep(400 * time.Millisecond)
		}
		fmt.Fprint(pw, "data: [DONE]\n")
	}()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	resp := &http.Response{Body: pr}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}

	var count atomic.Int64
	done := make(chan struct{})
	go func() {
		StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
			count.Add(1)
		})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for stream to finish")
	}

	assert.Equal(t, int64(4), count.Load())

	body := recorder.Body.String()
	pingCount := strings.Count(body, ": PING")
	assert.GreaterOrEqual(t, pingCount, 1,
		"expected at least 1 ping during slow stream with 1s interval; got %d", pingCount)
}

func TestStreamScannerHandler_PingDisabledByRelayInfo(t *testing.T) {
	setting := operation_setting.GetGeneralSetting()
	oldEnabled := setting.PingIntervalEnabled
	oldSeconds := setting.PingIntervalSeconds
	setting.PingIntervalEnabled = true
	setting.PingIntervalSeconds = 1
	t.Cleanup(func() {
		setting.PingIntervalEnabled = oldEnabled
		setting.PingIntervalSeconds = oldSeconds
	})

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	resp := &http.Response{Body: io.NopCloser(strings.NewReader(buildSSEBody(5)))}
	info := &relaycommon.RelayInfo{
		DisablePing: true,
		ChannelMeta: &relaycommon.ChannelMeta{},
	}

	var count atomic.Int64
	done := make(chan struct{})
	go func() {
		StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
			count.Add(1)
		})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
	}

	assert.Equal(t, int64(5), count.Load())

	body := recorder.Body.String()
	pingCount := strings.Count(body, ": PING")
	assert.Equal(t, 0, pingCount, "pings should be disabled when DisablePing=true")
}

// ---------- StreamStatus integration ----------

func TestStreamScannerHandler_StreamStatus_DoneReason(t *testing.T) {
	t.Parallel()

	body := buildSSEBody(10)
	c, resp, info := setupStreamTest(t, strings.NewReader(body))

	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {})

	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason)
	assert.Nil(t, info.StreamStatus.EndError)
	assert.True(t, info.StreamStatus.IsNormalEnd())
	assert.False(t, info.StreamStatus.HasErrors())
}

func TestStreamScannerHandler_StreamStatus_EOFWithoutDone(t *testing.T) {
	t.Parallel()

	var b strings.Builder
	for i := range 5 {
		fmt.Fprintf(&b, "data: {\"id\":%d}\n", i)
	}
	c, resp, info := setupStreamTest(t, strings.NewReader(b.String()))

	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {})

	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamEndReasonEOF, info.StreamStatus.EndReason)
	assert.True(t, info.StreamStatus.IsNormalEnd())
}

func TestStreamScannerHandler_StreamStatus_HandlerStop(t *testing.T) {
	t.Parallel()

	body := buildSSEBody(100)
	c, resp, info := setupStreamTest(t, strings.NewReader(body))

	var count atomic.Int64
	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
		n := count.Add(1)
		if n >= 10 {
			sr.Stop(fmt.Errorf("stop at 10"))
		}
	})

	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamEndReasonHandlerStop, info.StreamStatus.EndReason)
	assert.True(t, info.StreamStatus.HasErrors())
}

func TestStreamScannerHandler_StreamStatus_HandlerDone(t *testing.T) {
	t.Parallel()

	body := buildSSEBody(20)
	c, resp, info := setupStreamTest(t, strings.NewReader(body))

	var count atomic.Int64
	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
		n := count.Add(1)
		if n >= 5 {
			sr.Done()
		}
	})

	assert.Equal(t, int64(5), count.Load())
	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason)
	assert.False(t, info.StreamStatus.HasErrors())
}

func TestStreamScannerHandler_StreamStatus_Timeout(t *testing.T) {
	// Not parallel: modifies global constant.StreamingTimeout
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 1
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	pr, pw := io.Pipe()
	go func() {
		fmt.Fprint(pw, "data: {\"id\":1}\n")
		time.Sleep(2 * time.Second)
		pw.Close()
	}()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	resp := &http.Response{Body: pr}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}

	done := make(chan struct{})
	go func() {
		StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for stream timeout")
	}

	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamEndReasonTimeout, info.StreamStatus.EndReason)
	assert.False(t, info.StreamStatus.IsNormalEnd())
}

func TestStreamScannerHandler_StreamStatus_SoftErrors(t *testing.T) {
	t.Parallel()

	body := buildSSEBody(10)
	c, resp, info := setupStreamTest(t, strings.NewReader(body))

	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
		sr.Error(fmt.Errorf("soft error for chunk"))
	})

	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason)
	assert.True(t, info.StreamStatus.HasErrors())
	assert.Equal(t, 10, info.StreamStatus.TotalErrorCount())
}

func TestStreamScannerHandler_StreamStatus_MultipleErrorsPerChunk(t *testing.T) {
	t.Parallel()

	body := buildSSEBody(5)
	c, resp, info := setupStreamTest(t, strings.NewReader(body))

	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
		sr.Error(fmt.Errorf("error A"))
		sr.Error(fmt.Errorf("error B"))
	})

	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason)
	assert.Equal(t, 10, info.StreamStatus.TotalErrorCount())
}

func TestStreamScannerHandler_StreamStatus_ErrorThenStop(t *testing.T) {
	t.Parallel()

	// Use a large body without [DONE] to avoid race between scanner's [DONE]
	// and handler's Stop on the sync.Once EndReason.
	var b strings.Builder
	for i := range 100 {
		fmt.Fprintf(&b, "data: {\"id\":%d}\n", i)
	}
	c, resp, info := setupStreamTest(t, strings.NewReader(b.String()))

	var count atomic.Int64
	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
		count.Add(1)
		sr.Error(fmt.Errorf("soft error"))
		sr.Stop(fmt.Errorf("fatal"))
	})

	assert.Equal(t, int64(1), count.Load())
	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamEndReasonHandlerStop, info.StreamStatus.EndReason)
	assert.Equal(t, 2, info.StreamStatus.TotalErrorCount())
}

func TestStreamScannerHandler_StreamStatus_InitializedIfNil(t *testing.T) {
	t.Parallel()

	body := buildSSEBody(1)
	c, resp, info := setupStreamTest(t, strings.NewReader(body))

	assert.Nil(t, info.StreamStatus)

	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {})

	assert.NotNil(t, info.StreamStatus)
}

func TestStreamScannerHandler_StreamStatus_ReplacesPreInitialized(t *testing.T) {
	t.Parallel()

	body := buildSSEBody(5)
	c, resp, info := setupStreamTest(t, strings.NewReader(body))

	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.RecordError("pre-existing error")

	StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {})

	assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason)
	assert.Equal(t, 0, info.StreamStatus.TotalErrorCount())
}

// A stream without a single data event is recorded with what the upstream
// sent instead; the event count is cumulative across retry attempts.
func TestStreamScannerHandler_EndedWithoutEvent(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name     string
		body     string
		received int
		want     bool
		wantText string
	}{
		{name: "JSON error body", body: "{\"error\":{\"message\":\"overloaded\"}}\n", want: true, wantText: `{"error":{"message":"overloaded"}}`},
		{name: "SSE fields and DONE only", body: ": keepalive\nevent: ping\nid: 1\nretry: 10\n\ndata: [DONE]\n", want: true},
		{name: "empty body on a retry", received: 3, want: true},
		{name: "one data event", body: "data: {\"x\":1}\nnot an event\n", want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			c, resp, info := setupStreamTest(t, strings.NewReader(test.body))
			info.ReceivedResponseCount = test.received

			StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {})

			assert.Equal(t, test.want, info.StreamStatus.EndedWithoutEvent())
			assert.Equal(t, test.wantText, info.StreamStatus.NonEventText())
		})
	}
}

// A client that leaves first does not make an empty stream, because the
// upstream may still have been working on the request.
func TestStreamScannerHandler_ClientGoneIsNotEndedWithoutEvent(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	t.Cleanup(func() {
		_ = pr.Close()
		_ = pw.Close()
	})
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)
	info := &relaycommon.RelayInfo{DisablePing: true, ChannelMeta: &relaycommon.ChannelMeta{}}
	cancel()

	StreamScannerHandler(c, &http.Response{Body: pr}, info, func(data string, sr *StreamResult) {})

	assert.Equal(t, relaycommon.StreamEndReasonClientGone, info.StreamStatus.EndReason)
	assert.False(t, info.StreamStatus.EndedWithoutEvent())
}

func TestNewStreamScannerCallerLimit(t *testing.T) {
	// The smaller buffer must actually constrain a line; a larger initial
	// buffer would otherwise bypass this caller's 1 KiB limit in bufio.Scanner.
	scanner := NewStreamScanner(strings.NewReader(strings.Repeat("x", 2048)+"\n"), 1024)
	assert.False(t, scanner.Scan())
	require.Error(t, scanner.Err())
	scanner = NewStreamScanner(strings.NewReader("data: ok\n"), 1024)
	require.True(t, scanner.Scan())
	assert.Equal(t, "data: ok", scanner.Text())
	require.NoError(t, scanner.Err())
}

// ---------- Write deadlines ----------

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
}

func (r *deadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	r.deadlines = append(r.deadlines, deadline)
	return nil
}

func TestStreamWriteBudget(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	var budget StreamWriteBudget
	steps := []struct {
		name  string
		at    time.Duration
		bytes int
		want  time.Duration
	}{
		{"small event", 0, 8 << 10, 31 * time.Second},
		{"image event gets the time a slow client needs", 0, 3600 << 10, 481 * time.Second},
		{"next write keeps the image budget", 60 * time.Second, 8 << 10, 482 * time.Second},
		{"budget starts over once it ran out", 600 * time.Second, 8 << 10, 631 * time.Second},
	}
	for _, step := range steps {
		assert.Equal(t, start.Add(step.want), budget.Deadline(start.Add(step.at), step.bytes), step.name)
	}
}

func TestSetEventStreamHeadersBoundsStreamWritesByBudget(t *testing.T) {
	recorder := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	SetEventStreamHeaders(c)

	before := time.Now()
	require.NoError(t, StringData(c, strings.Repeat("A", 3600<<10)))

	require.NotEmpty(t, recorder.deadlines)
	assert.False(t, recorder.deadlines[0].Before(before.Add(streamWriteTimeout+450*time.Second)))
	assert.Contains(t, recorder.Body.String(), "data: AAAA")
}

type blockedStreamWriter struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (w *blockedStreamWriter) Flush()                             { _, _ = w.conn.Write([]byte("buffered")) }
func (w *blockedStreamWriter) Write(p []byte) (int, error)        { return w.conn.Write(p) }
func (w *blockedStreamWriter) WriteString(s string) (int, error)  { return w.conn.Write([]byte(s)) }
func (w *blockedStreamWriter) SetWriteDeadline(d time.Time) error { return w.conn.SetWriteDeadline(d) }

func TestStreamWriteDeadlineUnblocksStalledClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, client := net.Pipe()
		defer server.Close()
		defer client.Close()
		c, _ := gin.CreateTestContext(&blockedStreamWriter{httptest.NewRecorder(), server})
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		SetEventStreamHeaders(c)
		before := GetStreamWriteStats()
		// No client read. synctest advances to the connection deadline
		// once the server is blocked, without any real-time sleeps.
		_, err := c.Writer.WriteString("data: first\n\n")
		require.ErrorIs(t, err, os.ErrDeadlineExceeded)
		_, err = c.Writer.Write([]byte("data: second\n\n"))
		require.ErrorIs(t, err, os.ErrDeadlineExceeded)
		// The last deadline expired. Give the simulated buffered flush
		// its own write budget and let the virtual clock advance again.
		require.NoError(t, server.SetWriteDeadline(time.Now().Add(streamWriteTimeout)))
		c.Writer.Flush()
		after := GetStreamWriteStats()
		assert.EqualValues(t, 2, after.SlowWrites-before.SlowWrites)
		assert.EqualValues(t, 1, after.SlowFlushes-before.SlowFlushes)
		assert.GreaterOrEqual(t, after.SlowMicros-before.SlowMicros, 3*streamWriteTimeout.Microseconds())
	})
}

func TestStreamScannerHandler_WithFirstResponsePredicate(t *testing.T) {
	t.Parallel()

	newPendingInfo := func(t *testing.T, c *gin.Context) *relaycommon.RelayInfo {
		t.Helper()
		stream := true
		info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, &dto.GeneralOpenAIRequest{Model: "gpt-4o", Stream: &stream}, nil)
		require.NoError(t, err)
		return info
	}

	t.Run("delays first response until predicate matches and stops evaluating after latch", func(t *testing.T) {
		t.Parallel()
		pr, pw := io.Pipe()
		go func() {
			defer pw.Close()
			_, _ = fmt.Fprint(pw, "data: empty-1\n\n")
			time.Sleep(80 * time.Millisecond)
			_, _ = fmt.Fprint(pw, "data: token-1\n\n")
			_, _ = fmt.Fprint(pw, "data: token-2\n\n")
			_, _ = fmt.Fprint(pw, "data: [DONE]\n\n")
		}()

		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := newPendingInfo(t, c)
		resp := &http.Response{Body: pr}

		var predCalls atomic.Int64
		var received []string
		StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {
			received = append(received, data)
		}, WithFirstResponsePredicate(func(data string) bool {
			predCalls.Add(1)
			return strings.HasPrefix(data, "token-")
		}))

		assert.Equal(t, []string{"empty-1", "token-1", "token-2"}, received)
		assert.Equal(t, int64(2), predCalls.Load(), "predicate should not be called after latching")
		assert.True(t, info.HasSendResponse())
		assert.GreaterOrEqual(t, info.FirstResponseTime.Sub(info.StartTime), 70*time.Millisecond)
	})

	t.Run("leaves first response unset when no chunk matches", func(t *testing.T) {
		t.Parallel()
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := newPendingInfo(t, c)
		resp := &http.Response{Body: io.NopCloser(strings.NewReader("data: empty-1\n\ndata: empty-2\n\ndata: [DONE]\n\n"))}

		StreamScannerHandler(c, resp, info, func(string, *StreamResult) {}, WithFirstResponsePredicate(func(string) bool {
			return false
		}))

		assert.False(t, info.HasSendResponse())
		assert.True(t, info.IsFirstResponsePending())
		assert.Equal(t, 2, info.ReceivedResponseCount)
	})
}

func BenchmarkNewStreamScanner(b *testing.B) {
	for _, size := range []int{192, 12 << 10, 96 << 10} {
		line := "data: " + strings.Repeat("x", size) + "\n"
		b.Run(fmt.Sprintf("%dB", size), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(line)))
			for b.Loop() {
				scanner := NewStreamScanner(strings.NewReader(line))
				if !scanner.Scan() || len(scanner.Bytes()) != len(line)-1 || scanner.Scan() || scanner.Err() != nil {
					b.Fatal("incomplete frame", scanner.Err())
				}
			}
		})
	}
}

func TestSSELineBoundaries(t *testing.T) {
	const limit = 16 << 10
	payload := strings.Repeat("x", limit-2)
	reader := bufio.NewReaderSize(strings.NewReader(payload+"\r\nnext\n"+payload), InitialScannerBufferSize)
	first, err := readSSELine(reader, limit)
	require.NoError(t, err)
	next, err := readSSELine(reader, limit)
	require.NoError(t, err)
	assert.Equal(t, "next", next)
	last, err := readSSELine(reader, limit)
	require.ErrorIs(t, err, io.EOF)
	assert.Equal(t, payload, last)
	assert.Equal(t, payload, first)
	reader = bufio.NewReaderSize(strings.NewReader(payload+"xx\n"), InitialScannerBufferSize)
	line, err := readSSELine(reader, limit)
	require.ErrorIs(t, err, bufio.ErrTooLong)
	assert.Empty(t, line)
}

func BenchmarkSSELine(b *testing.B) {
	for _, size := range []int{192, 12 << 10, 96 << 10} {
		line := "data: " + strings.Repeat("x", size) + "\n"
		for _, mode := range []string{"scanner", "reader"} {
			b.Run(fmt.Sprintf("%dB/%s", size, mode), func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(line)))
				for b.Loop() {
					var text string
					if mode == "scanner" {
						scanner := NewStreamScanner(strings.NewReader(line))
						if !scanner.Scan() {
							b.Fatal(scanner.Err())
						}
						text = scanner.Text()
					} else {
						reader := bufio.NewReaderSize(strings.NewReader(line), InitialScannerBufferSize)
						var err error
						text, err = readSSELine(reader, DefaultMaxScannerBufferSize)
						if err != nil {
							b.Fatal(err)
						}
					}
					if text != line[:len(line)-1] {
						b.Fatal("bad frame")
					}
				}
			})
		}
	}
}

func TestStreamScannerStopsBeforeReadingPastTerminalCallback(t *testing.T) {
	for _, panicHandler := range []bool{false, true} {
		c, resp, info := setupStreamTest(t, strings.NewReader("data: final\n\ndata: unexpected\n\ndata: [DONE]\n\n"))
		info.DisablePing = true
		var received []string
		StreamScannerHandler(c, resp, info, func(line string, sr *StreamResult) {
			received = append(received, line)
			if panicHandler {
				panic("handler failed")
			}
			sr.Done()
		}, WithInlineStreamHandler(true))
		assert.Equal(t, []string{"final"}, received)
		assert.Equal(t, 1, info.ReceivedResponseCount)
		if panicHandler {
			assert.Equal(t, relaycommon.StreamEndReasonPanic, info.StreamStatus.EndReason)
		} else {
			assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason)
		}
	}
}

func TestStringDataWireFormat(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Writer.Header().Set("Cache-Control", "no-store")
	require.NoError(t, StringData(c, "场景\r\nline"))
	require.NoError(t, StringData(c, ""))
	require.NoError(t, StringData(c, "[DONE]"))
	assert.Equal(t, "data: 场景\\r\nline\n\ndata: \n\ndata: [DONE]\n\n", recorder.Body.String())
	assert.Equal(t, "text/event-stream", recorder.Header().Get("Content-Type"))
	assert.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
	assert.True(t, recorder.Flushed)
}

func TestRelayOutputTiming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, _ := setupStreamTest(t, nil)
		common.StartRelayTiming(c)
		timing := common.GetRelayTiming(c)
		// Advance the virtual clock only. Metadata, reasoning and heartbeats
		// must not shorten the gap between two flushed output events.
		time.Sleep(5 * time.Millisecond)
		timing.RecordEvent()
		send := func(event dto.ResponsesStreamResponse) {
			data, err := common.Marshal(event)
			require.NoError(t, err)
			require.NoError(t, ResponseChunkData(c, event, string(data)))
		}
		send(dto.ResponsesStreamResponse{Type: "response.created"})
		send(dto.ResponsesStreamResponse{Type: "response.output_text.delta"})
		send(dto.ResponsesStreamResponse{Type: "response.reasoning_text.delta"})
		initial, _ := timing.Snapshot()
		assert.Nil(t, initial.FirstReasoningMS)
		assert.Nil(t, initial.FirstOutputWaitMS)
		time.Sleep(time.Millisecond)
		send(dto.ResponsesStreamResponse{Type: "response.reasoning_summary_text.delta", Delta: "thinking"})
		time.Sleep(9 * time.Millisecond)
		send(dto.ResponsesStreamResponse{Type: "response.output_item.added", Item: &dto.ResponsesOutput{Type: "function_call", Name: "lookup"}})
		first, _ := timing.Snapshot()
		require.NotNil(t, first.FirstToolCallMS)
		assert.Equal(t, 15.0, *first.FirstToolCallMS)
		assert.Nil(t, first.FirstTextMS)
		assert.Nil(t, first.StreamMaxGapMS)
		time.Sleep(7 * time.Millisecond)
		require.NoError(t, PingData(c))
		send(dto.ResponsesStreamResponse{Type: "response.reasoning_text.delta", Delta: "more"})
		time.Sleep(12 * time.Millisecond)
		send(dto.ResponsesStreamResponse{Type: "response.output_text.delta", Delta: "hello"})
		time.Sleep(2 * time.Millisecond)
		send(dto.ResponsesStreamResponse{Type: "response.output_text.delta", Delta: " again"})
		other := model.NewLogOther()
		service.AppendRelayLogAdminInfo(c, nil, other)
		data, err := common.Marshal(other.Snapshot()["timing"])
		require.NoError(t, err)
		assert.JSONEq(t, `{"elapsed_ms":36,"first_event_ms":5,"first_reasoning_ms":6,"first_output_wait_ms":10,"first_tool_call_ms":15,"first_text_ms":34,"stream_max_gap_ms":19,"output_events":3}`, string(data))
	})
}

func TestRelayWebSocketEventTimingPreservesReadTimeAndAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, _ := setupStreamTest(t, nil)
		common.StartRelayTiming(c)
		timing := common.GetRelayTiming(c)
		timing.StartWebSocket()
		timing.BeginWSAttempt(7, 1, false, "")
		created := common.ResponseReceipt{Received: time.Now(), First: timing.RecordEventAt(time.Now())}
		time.Sleep(11 * time.Millisecond)
		processing := common.ResponseReceipt{Received: time.Now()}
		time.Sleep(time.Second) // The handler runs after the reader.
		timing.ObserveResponseAt("response.created", "first", nil, created)
		timing.ObserveResponseAt("response.created", "first", nil, processing)
		timing.ObserveResponseAt("response.in_progress", "first", nil, processing)
		timing.ObserveResponseAt("response.in_progress", "first", nil, common.ResponseReceipt{Received: time.Now()})
		before, _ := timing.Snapshot()
		assert.Equal(t, common.GetPointer(0.0), before.UpstreamCreatedMS)
		assert.True(t, before.FirstEventIsCreated)
		assert.Equal(t, common.GetPointer(11.0), before.UpstreamInProgressMS)

		timing.BeginWSAttempt(8, 1, false, "")
		timing.ObserveResponseAt("response.in_progress", "first", nil, processing)
		timing.ObserveResponseAt("response.in_progress", "second", nil, common.ResponseReceipt{Received: time.Now()})
		output, admin := timing.Snapshot()
		assert.Nil(t, output.UpstreamCreatedMS)
		assert.False(t, output.FirstEventIsCreated)
		assert.Equal(t, common.GetPointer(1011.0), output.UpstreamInProgressMS)
		require.Len(t, admin.Attempts, 2)
		assert.Equal(t, before.UpstreamCreatedMS, admin.Attempts[0].UpstreamCreatedMS)
		assert.Equal(t, before.UpstreamInProgressMS, admin.Attempts[0].UpstreamInProgressMS)
		assert.Nil(t, admin.Attempts[1].UpstreamCreatedMS)
		assert.Equal(t, output.UpstreamInProgressMS, admin.Attempts[1].UpstreamInProgressMS)
	})
}

func TestRelayWebSocketEventTimingBoundsAttemptsAndUsesTurnIngress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, _ := setupStreamTest(t, nil)
		c.Request = c.Request.WithContext(common.WithWebSocketTurnStart(c.Request.Context(), time.Now()))
		time.Sleep(4 * time.Millisecond)
		common.StartRelayTiming(c)
		timing := common.GetRelayTiming(c)
		timing.StartWebSocket()
		for channel := 1; channel <= 10; channel++ {
			timing.BeginWSAttempt(channel, 2, false, "")
			timing.ObserveResponseAt("response.created", fmt.Sprintf("resp_%d", channel), nil, common.ResponseReceipt{Received: time.Now()})
			time.Sleep(time.Millisecond)
		}
		output, admin := timing.Snapshot()
		require.Equal(t, 10, admin.AttemptCount)
		require.Len(t, admin.Attempts, 8)
		assert.Equal(t, common.GetPointer(13.0), output.UpstreamCreatedMS)
		assert.Equal(t, 14.0, output.ElapsedMS)
		for i, attempt := range admin.Attempts {
			assert.Equal(t, i+3, attempt.ChannelID)
			assert.Equal(t, fmt.Sprintf("resp_%d", i+3), attempt.ResponseID)
			assert.Equal(t, common.GetPointer(float64(i+6)), attempt.UpstreamCreatedMS)
		}
	})
}

func TestRelayWebSocketEventTiming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, _ := setupStreamTest(t, nil)
		common.StartRelayTiming(c)
		timing := common.GetRelayTiming(c)
		timing.StartWebSocket()
		timing.RecordEventAt(time.Now().Add(-time.Millisecond))
		time.Sleep(1500 * time.Microsecond)
		received := time.Now()
		time.Sleep(2 * time.Millisecond)
		timing.RecordEventAt(received)
		timing.RecordEvent()
		RecordResponsesOutput(c, &dto.ResponsesStreamResponse{Type: "response.output_text.delta", Delta: "hello"})
		output, _ := timing.Snapshot()
		assert.Equal(t, "ws", output.Transport)
		assert.Equal(t, common.GetPointer(1.5), output.FirstEventMS)
		assert.Equal(t, common.GetPointer(2.0), output.FirstOutputWaitMS)
	})
}

func TestRelayStreamTimingIgnoresPingAndFailedFlush(t *testing.T) {
	c, resp, info := setupStreamTest(t, strings.NewReader(`: ping

data: {"type":"ping"}

data: {"type":"response.metadata"}

data: {"type":"responsesapi.websocket_timing"}

data: [DONE]

`))
	common.StartRelayTiming(c)
	StreamScannerHandler(c, resp, info, func(string, *StreamResult) {})
	timing := common.GetRelayTiming(c)
	first, _ := timing.Snapshot()
	assert.Nil(t, first.FirstEventMS)
	c.Writer = &failedFlushWriter{c.Writer}
	require.ErrorIs(t, ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "response.output_text.delta", Delta: "x"}, `{"delta":"x"}`), io.ErrClosedPipe)
	require.ErrorIs(t, ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "response.reasoning_text.delta", Delta: "reasoning"}, `{"delta":"reasoning"}`), io.ErrClosedPipe)
	output, _ := timing.Snapshot()
	assert.Nil(t, output.FirstTextMS)
	assert.Nil(t, output.FirstReasoningMS)
	assert.Nil(t, output.FirstOutputWaitMS)
	assert.Zero(t, output.OutputEvents)
}

type failedFlushWriter struct{ gin.ResponseWriter }

func (*failedFlushWriter) FlushError() error { return io.ErrClosedPipe }

func TestChatAndClaudeOutputTiming(t *testing.T) {
	c, _, _ := setupStreamTest(t, nil)
	common.StartRelayTiming(c)
	chunk := dto.ChatCompletionsStreamResponse{Choices: []dto.ChatCompletionsStreamResponseChoice{{}}}
	delta := &chunk.Choices[0].Delta
	delta.Role = "assistant"
	delta.ToolCalls = []dto.ToolCallResponse{{Index: common.GetPointer(0)}}
	require.NoError(t, ObjectData(c, chunk))
	delta.SetReasoningContent("reasoning")
	require.NoError(t, ObjectData(c, &chunk))
	delta.ReasoningContent = nil
	delta.ToolCalls[0].Function.Name = "lookup"
	require.NoError(t, ObjectData(c, &chunk))
	first, _ := common.GetRelayTiming(c).Snapshot()
	assert.Nil(t, first.FirstTextMS)
	assert.Nil(t, first.FirstOutputWaitMS) // No upstream event was observed.
	assert.NotNil(t, first.FirstReasoningMS)
	assert.NotNil(t, first.FirstToolCallMS)
	assert.Equal(t, 1, first.OutputEvents)
	common.StartRelayTiming(c)
	timing := common.GetRelayTiming(c)
	timing.RecordEvent()
	sendClaude := func(delta dto.ClaudeMediaMessage) {
		require.NoError(t, ClaudeData(c, dto.ClaudeResponse{Type: "content_block_delta", Delta: &delta}))
	}
	sendClaude(dto.ClaudeMediaMessage{Type: "thinking_delta", Thinking: common.GetPointer("")})
	sendClaude(dto.ClaudeMediaMessage{Type: "signature_delta", Signature: "signature"})
	hidden, _ := timing.Snapshot()
	assert.Nil(t, hidden.FirstReasoningMS)
	sendClaude(dto.ClaudeMediaMessage{Type: "thinking_delta", Thinking: common.GetPointer("reasoning")})
	sendClaude(dto.ClaudeMediaMessage{Type: "text_delta", Text: common.GetPointer("hello")})
	output, _ := timing.Snapshot()
	assert.NotNil(t, output.FirstReasoningMS)
	assert.NotNil(t, output.FirstTextMS)
	assert.NotNil(t, output.FirstOutputWaitMS)
	assert.Equal(t, 1, output.OutputEvents)
}

func TestRelayLogKeepsAttemptSnapshotsAndOmitsRequestData(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/first" {
			w.Header().Set("X-Gateway-Request-Id", "private id")
			w.Header().Add("X-Request-Id", "ambiguous")
			w.Header().Add("X-Request-Id", "duplicate")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("X-Gateway-Request-Id", "gateway-2")
		w.Header().Set("X-Request-Id", "provider-2")
	}))
	defer server.Close()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader("private body"))
	c.Request.Header.Set("Content-Encoding", "private header")
	common.StartRelayTiming(c)
	defer common.CleanupBodyStorage(c)
	_, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	timing := common.GetRelayTiming(c)
	do := func(path string, id int) {
		req, err := http.NewRequest(http.MethodPost, server.URL+path+"?key=private", nil)
		require.NoError(t, err)
		resp, err := timing.DoUpstream(server.Client(), req, id, &common.UpstreamUpload{Encoding: "identity"})
		require.NoError(t, err)
		_, err = io.Copy(io.Discard, resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
	}
	do("/first", 8)
	timing.ObserveResponseAt("response.created", "resp_1", nil, common.ResponseReceipt{Received: time.Now()})
	timing.ObserveResponseAt("responsesapi.websocket_timing", "", []byte(`{"timing_metrics":{"engine_service_total_ms":42.5}}`), common.ResponseReceipt{Received: time.Now()})
	failed := model.NewLogOther()
	service.AppendRelayLogAdminInfo(c, nil, failed)
	do("/second", 9)
	timing.ObserveResponseAt("response.in_progress", "resp_1", nil, common.ResponseReceipt{Received: time.Now()})
	output, admin := timing.Snapshot()
	assert.Nil(t, output.UpstreamCreatedMS)
	assert.Nil(t, output.UpstreamInProgressMS)
	require.Len(t, admin.Attempts, 2)
	assert.Equal(t, "resp_1", admin.Attempts[0].ResponseID)
	assert.Empty(t, admin.Attempts[1].ResponseID)
	assert.Nil(t, admin.UpstreamEngineMS)
	assert.Contains(t, failed.JSONString(), `"upstream_engine_ms":42.5`)
	assert.Empty(t, admin.Attempts[0].GatewayRequestID)
	assert.Empty(t, admin.Attempts[0].UpstreamRequestID)
	assert.Equal(t, "gateway-2", admin.Attempts[1].GatewayRequestID)
	assert.Equal(t, "provider-2", admin.Attempts[1].UpstreamRequestID)
	assert.NotContains(t, failed.JSONString(), "gateway-2")
	assert.Equal(t, 8, admin.Attempts[0].ChannelID)
	assert.Equal(t, http.StatusServiceUnavailable, admin.Attempts[0].Status)
	assert.Equal(t, 9, admin.Attempts[1].ChannelID)
	assert.Equal(t, http.StatusOK, admin.Attempts[1].Status)
	for i, attempt := range admin.Attempts {
		require.NotNil(t, attempt.Reused)
		assert.Equal(t, i == 1, *attempt.Reused)
		assert.NotNil(t, attempt.ConnectMS)
		assert.NotNil(t, attempt.WriteMS)
		assert.NotNil(t, attempt.TTFBMS)
	}
	log := failed.JSONString()
	assert.Contains(t, log, `"attempt_count":1`)
	assert.Contains(t, log, `"request_encoding":"other"`)
	assert.Contains(t, log, `"request_body_bytes":12`)
	assert.NotContains(t, log, "private")
	assert.NotContains(t, log, server.URL)
	assert.NotContains(t, log, `"channel_id":9`)
	assert.NotContains(t, log, "first_text_ms")
	assert.NotContains(t, log, "settlement_ms")
}

func TestCPRStreamDebugOmitsBodyButDeliversEvent(t *testing.T) {
	log, err := os.CreateTemp(t.TempDir(), "stream")
	require.NoError(t, err)
	oldDebug := common.DebugEnabled
	common.DebugEnabled = true
	common.LogWriterMu.Lock()
	previous := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = log
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previous
		common.LogWriterMu.Unlock()
		common.DebugEnabled = oldDebug
		assert.NoError(t, log.Close())
	})
	for channelType, payload := range map[int]string{
		constant.ChannelTypeCPR:            "private-stream-content",
		constant.ChannelTypeAdvancedCustom: "legacy-stream-content",
	} {
		c, resp, info := setupStreamTest(t, strings.NewReader("data: "+payload+"\n\ndata: [DONE]\n\n"))
		info.ChannelType = channelType
		var got string
		StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) { got = data })
		require.Equal(t, payload, got)
	}
	output, err := os.ReadFile(log.Name())
	require.NoError(t, err)
	assert.NotContains(t, string(output), "private-stream-content")
	assert.Contains(t, string(output), "legacy-stream-content")
}
