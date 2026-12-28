package helper

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/MoeForge/moego/ojson"
	"github.com/bytedance/gopkg/util/gopool"

	"github.com/gin-gonic/gin"
)

const (
	InitialScannerBufferSize    = 8 << 10   // Grow only when a stream carries a larger line.
	DefaultMaxScannerBufferSize = 128 << 20 // 128 MiB per line
	DefaultPingInterval         = 10 * time.Second
	// streamWriteTimeout bounds a write blocked on a client that stopped
	// reading so the unconditional wg.Wait() in cleanup can always finish.
	// Without it, a connected client with a full TCP buffer (no server
	// WriteTimeout) could hang the handler forever. StreamWriteBudget adds the
	// time a client reading at streamMinClientRate needs for the data.
	streamWriteTimeout  = 30 * time.Second
	streamMinClientRate = 8 << 10 // bytes per second
	// maxNonEventText bounds what is kept of upstream text sent outside SSE
	// events in a stream that carries none.
	maxNonEventText = 2 << 10
)

func getScannerBufferSize() int {
	if constant.StreamScannerMaxBufferMB > 0 {
		return constant.StreamScannerMaxBufferMB << 20
	}
	return DefaultMaxScannerBufferSize
}

// NewStreamScanner shares relay scanner configuration. Callers buffering bounded
// task state may additionally cap a line without increasing the configured limit.
func NewStreamScanner(reader io.Reader, maxBytes ...int) *bufio.Scanner {
	limit := getScannerBufferSize()
	if len(maxBytes) > 0 && maxBytes[0] > 0 {
		limit = min(limit, maxBytes[0])
	}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, min(InitialScannerBufferSize, limit)), limit)
	return scanner
}

// The reader stays small even after an isolated large tool call. Only
// fragmented lines borrow scratch space, and no pooled slice escapes into
// a data handler that retains the string.
var sseScratch = sync.Pool{New: func() any { return new(bytes.Buffer) }}

func readSSELine(reader *bufio.Reader, limit int) (string, error) {
	part, err := reader.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		return string(bytes.TrimSuffix(bytes.TrimSuffix(part, []byte{'\n'}), []byte{'\r'})), err
	}
	scratch := sseScratch.Get().(*bytes.Buffer)
	defer func() {
		if scratch.Cap() <= 128<<10 {
			scratch.Reset()
			sseScratch.Put(scratch)
		}
	}()
	for err == bufio.ErrBufferFull {
		if len(part) >= limit-scratch.Len() {
			return "", bufio.ErrTooLong
		}
		scratch.Write(part)
		part, err = reader.ReadSlice('\n')
	}
	if len(part) > limit-scratch.Len() {
		return "", bufio.ErrTooLong
	}
	scratch.Write(part)
	line := scratch.Bytes()
	return string(bytes.TrimSuffix(bytes.TrimSuffix(line, []byte{'\n'}), []byte{'\r'})), err
}

func copyCodexSSEHeaders(c *gin.Context, resp *http.Response) {
	if c == nil || c.Writer == nil || resp == nil {
		return
	}
	// codex
	for _, name := range []string{"X-Reasoning-Included", "X-Codex-Turn-State"} {
		values := resp.Header.Values(name)
		if !service.ShouldCopyUpstreamHeader(c, name, values) {
			continue
		}
		for _, value := range values {
			if value != "" {
				c.Writer.Header().Add(name, value)
			}
		}
	}
}

// StreamWriteBudget gives the writes of one stream a deadline of
// streamWriteTimeout past the time a client reading at streamMinClientRate
// needs for everything written so far. A fixed deadline per write cut slow
// clients off in the middle of a multi-megabyte image event, and the timeout
// looked like a client disconnect. The budget carries over between writes
// because the kernel can still hold megabytes of earlier writes and wakes a
// blocked writer only after a large part of them drains. A client that stops
// reading is still cut off once the budget runs out. Callers serialize writes.
type StreamWriteBudget struct {
	drainBy time.Time
}

// Deadline returns the write deadline for n more bytes written at now.
func (b *StreamWriteBudget) Deadline(now time.Time, n int) time.Time {
	if b.drainBy.Before(now) {
		b.drainBy = now
	}
	b.drainBy = b.drainBy.Add(time.Duration(n) * time.Second / streamMinClientRate)
	return b.drainBy.Add(streamWriteTimeout)
}

// Count completed slow writer calls, including scheduler delays. Do not
// take a shared lock or increment a shared counter on every successful frame.
const slowStreamWrite = 50 * time.Millisecond

var slowWrites, slowFlushes, slowWriteMicros atomic.Int64

type StreamWriteStats struct {
	ThresholdMS int64 `json:"threshold_ms"`
	SlowWrites  int64 `json:"slow_writes"`
	SlowFlushes int64 `json:"slow_flushes"`
	SlowMicros  int64 `json:"slow_us"`
}

func GetStreamWriteStats() StreamWriteStats {
	return StreamWriteStats{
		ThresholdMS: slowStreamWrite.Milliseconds(),
		SlowWrites:  slowWrites.Load(),
		SlowFlushes: slowFlushes.Load(),
		SlowMicros:  slowWriteMicros.Load(),
	}
}

func recordSlowStreamCall(start time.Time, calls *atomic.Int64) {
	if elapsed := time.Since(start); elapsed >= slowStreamWrite {
		calls.Add(1)
		slowWriteMicros.Add(elapsed.Microseconds())
	}
}

// streamResponseWriter sets the connection write deadline from its budget
// before every write. Writers that don't support deadlines (e.g. httptest
// recorders) are silently ignored.
type streamResponseWriter struct {
	gin.ResponseWriter
	budget StreamWriteBudget
}

func (w *streamResponseWriter) Write(p []byte) (int, error) {
	start := time.Now()
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(w.budget.Deadline(start, len(p)))
	n, err := w.ResponseWriter.Write(p)
	recordSlowStreamCall(start, &slowWrites)
	return n, err
}

func (w *streamResponseWriter) WriteString(s string) (int, error) {
	start := time.Now()
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(w.budget.Deadline(start, len(s)))
	n, err := w.ResponseWriter.WriteString(s)
	recordSlowStreamCall(start, &slowWrites)
	return n, err
}

func (w *streamResponseWriter) Flush() {
	start := time.Now()
	w.ResponseWriter.Flush()
	recordSlowStreamCall(start, &slowFlushes)
}

// Unwrap lets http.ResponseController reach the connection.
func (w *streamResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// StreamScannerOption customizes StreamScannerHandler behavior.
type StreamScannerOption func(*streamScannerConfig)

// WithInlineStreamHandler delivers frames without read-ahead when pings
// are disabled. Use only for protocols whose callbacks never wait on a
// subsequent read or on a parallel scanner observing terminal events.
func WithInlineStreamHandler(enabled bool) StreamScannerOption {
	return func(cfg *streamScannerConfig) { cfg.inline = enabled }
}

type streamScannerConfig struct {
	inline          bool
	isFirstResponse func(data string) bool
}

// WithFirstResponsePredicate delays info.SetFirstResponseTime until a
// non-[DONE] SSE data frame satisfies pred. A nil predicate preserves the
// default behavior of recording the first non-[DONE] data frame.
func WithFirstResponsePredicate(pred func(data string) bool) StreamScannerOption {
	return func(cfg *streamScannerConfig) {
		cfg.isFirstResponse = pred
	}
}

func StreamScannerHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo, dataHandler func(data string, sr *StreamResult), opts ...StreamScannerOption) {

	if resp == nil || dataHandler == nil {
		return
	}

	var cfg streamScannerConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	// Finish the request keepalive before changing headers. The scanner owns
	// subsequent ping and data writes through its shared write mutex.
	if writer := keepAliveWriter(c); writer != nil {
		writer.stop()
	}

	// 无条件新建 StreamStatus
	info.StreamStatus = relaycommon.NewStreamStatus()
	// Text the upstream sends outside SSE events before its first event, such
	// as a JSON error body returned with status 200, explains a stream that
	// never produces one. Only the scanner goroutine writes it, and it is read
	// after that goroutine has exited.
	receivedBefore := info.ReceivedResponseCount
	firstEvent := common.GetRelayTiming(c)
	var nonEventText strings.Builder

	ctx, cancel := context.WithCancel(context.Background())

	streamingTimeout := time.Duration(constant.StreamingTimeout) * time.Second

	var (
		stopChan    = make(chan bool)
		lineLimit   = getScannerBufferSize()
		reader      = bufio.NewReaderSize(resp.Body, min(InitialScannerBufferSize, lineLimit))
		ticker      = time.NewTicker(streamingTimeout)
		pingTicker  *time.Ticker
		writeMutex  sync.Mutex     // Mutex to protect concurrent writes
		wg          sync.WaitGroup // 用于等待所有 goroutine 退出
		cleanupOnce sync.Once
		stopOnce    sync.Once
	)

	stop := func() {
		stopOnce.Do(func() {
			close(stopChan)
		})
	}

	generalSettings := operation_setting.GetGeneralSetting()
	pingEnabled := generalSettings.PingIntervalEnabled && !info.DisablePing
	pingInterval := time.Duration(generalSettings.PingIntervalSeconds) * time.Second
	if pingInterval <= 0 {
		pingInterval = DefaultPingInterval
	}

	if pingEnabled {
		pingTicker = time.NewTicker(pingInterval)
	}

	logger.LogDebug(c, "relay timeout seconds: %d", common.RelayTimeout)
	logger.LogDebug(c, "relay max idle conns: %d", common.RelayMaxIdleConns)
	logger.LogDebug(c, "relay max idle conns per host: %d", common.RelayMaxIdleConnsPerHost)
	logger.LogDebug(c, "streaming timeout seconds: %d", int64(streamingTimeout.Seconds()))
	logger.LogDebug(c, "ping interval seconds: %d", int64(pingInterval.Seconds()))

	cleanup := func() {
		cleanupOnce.Do(func() {
			cancel()
			stop()
			if resp.Body != nil {
				_ = resp.Body.Close()
			}

			ticker.Stop()
			if pingTicker != nil {
				pingTicker.Stop()
			}

			wg.Wait()
		})
	}
	// Ensure gin.Context is not returned to Gin's pool while any stream goroutine can still use it.
	defer cleanup()

	copyCodexSSEHeaders(c, resp)
	SetEventStreamHeaders(c)

	ctx = context.WithValue(ctx, "stop_chan", stopChan)

	// Handle ping data sending with improved error handling
	if pingEnabled && pingTicker != nil {
		wg.Add(1)
		gopool.Go(func() {
			defer func() {
				if r := recover(); r != nil {
					logger.LogError(c, common.LogText("ping goroutine panic: %v", r))
					info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPanic, fmt.Errorf("ping panic: %v", r))
					stop()
				}
				logger.LogDebug(c, "ping goroutine exited")
				wg.Done()
			}()

			// 添加超时保护，防止 goroutine 无限运行
			maxPingDuration := 30 * time.Minute // 最大 ping 持续时间
			pingTimeout := time.NewTimer(maxPingDuration)
			defer pingTimeout.Stop()

			for {
				select {
				case <-pingTicker.C:
					var err error
					func() {
						writeMutex.Lock()
						defer writeMutex.Unlock()
						err = PingData(c)
					}()
					if err != nil {
						logger.LogError(c, common.LogText("ping data error: %s", err.Error()))
						info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPingFail, err)
						return
					}
					logger.LogDebug(c, "ping data sent")
				case <-ctx.Done():
					return
				case <-stopChan:
					return
				case <-c.Request.Context().Done():
					// 监听客户端断开连接
					return
				case <-pingTimeout.C:
					logger.LogError(c, common.LogText("ping goroutine max duration reached"))
					return
				}
			}
		})
	}

	// Chat can apply backpressure at the reader. Other protocols (notably
	// Responses) need the scanner to observe EOF during a terminal flush.
	sr := newStreamResult(info.StreamStatus)
	// Keep the audit reply paired with the frame being delivered. The
	// scanner can read several later errors before this handler runs.
	type frame struct {
		data    string
		receipt common.ResponseReceipt
	}
	handleData := func(event frame) {
		service.ObserveRiskError(c, resp.StatusCode, common.StringToByteSlice(event.data))
		sr.reset()
		sr.Receipt = event.receipt
		dataHandler(event.data, sr)
	}
	var dataChan chan frame
	if !cfg.inline || pingEnabled {
		dataChan = make(chan frame, 10)
		wg.Add(1)
		gopool.Go(func() {
			defer func() {
				if r := recover(); r != nil {
					logger.LogError(c, common.LogText("data handler goroutine panic: %v", r))
					info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPanic, fmt.Errorf("handler panic: %v", r))
				}
				stop()
				wg.Done()
			}()
			for data := range dataChan {
				func() {
					writeMutex.Lock()
					defer writeMutex.Unlock()
					handleData(data)
				}()
				if sr.IsStopped() {
					return
				}
			}
		})
	}

	// Scanner goroutine with improved error handling
	wg.Add(1)
	common.RelayCtxGo(ctx, func() {
		defer func() {
			if dataChan != nil {
				close(dataChan)
			}
			if r := recover(); r != nil {
				logger.LogError(c, common.LogText("scanner goroutine panic: %v", r))
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPanic, fmt.Errorf("scanner panic: %v", r))
			}
			stop()
			logger.LogDebug(c, "scanner goroutine exited")
			wg.Done()
		}()

		var readErr error
		for readErr == nil {
			var data string
			data, readErr = readSSELine(reader, lineLimit)
			received := time.Now()
			if readErr != nil && data == "" {
				break
			}
			// 检查是否需要停止
			select {
			case <-stopChan:
				return
			case <-ctx.Done():
				return
			default:
			}

			ticker.Reset(streamingTimeout)

			if info.DebugBodyEnabled() {
				logger.LogDebug(c, "stream scanner data: %s", data)
			}

			data, hasDataPrefix := strings.CutPrefix(data, "data:")
			data = strings.TrimSpace(data)
			if !hasDataPrefix && data != "[DONE]" {
				field, _, _ := strings.Cut(data, ":")
				sseField := field == "" || field == "event" || field == "id" || field == "retry"
				if info.ReceivedResponseCount == receivedBefore && !sseField && nonEventText.Len() < maxNonEventText {
					if nonEventText.Len() > 0 {
						nonEventText.WriteByte('\n')
					}
					nonEventText.WriteString(data[:min(len(data), maxNonEventText-nonEventText.Len())])
				}
				continue
			}
			if data == "" {
				continue
			}
			if data != "[DONE]" {
				event := frame{data: data, receipt: common.ResponseReceipt{Received: received}}
				if firstEvent != nil && data != "ping" && common.IsRelayEvent(ojson.Get(data, "type").String()) {
					event.receipt.First = firstEvent.RecordEventAt(received)
					firstEvent = nil
				}
				if info.IsFirstResponsePending() && (cfg.isFirstResponse == nil || cfg.isFirstResponse(data)) {
					info.SetFirstResponseTime()
				}
				info.ReceivedResponseCount++

				if dataChan == nil {
					handleData(event)
					if sr.IsStopped() {
						return
					}
					continue
				}
				select {
				case dataChan <- event:
				case <-ctx.Done():
					return
				case <-stopChan:
					return
				}
			} else {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
				logger.LogDebug(c, "received [DONE], stopping scanner")
				return
			}
		}

		// Closing the upstream body is part of stopping the scanner. Its EOF or
		// read error must not replace the actual stop reason or add a false error.
		if ctx.Err() != nil {
			return
		}
		if err := readErr; err != nil {
			// An upstream request bound to the client context can observe
			// cancellation before the main loop runs its cleanup.
			if cause := c.Request.Context().Err(); cause != nil && errors.Is(err, cause) {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, cause)
				return
			}
			if err != io.EOF {
				logger.LogError(c, common.LogText("scanner error: %s", err.Error()))
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonScannerErr, err)
			}
		}
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	})

	// 主循环等待完成或超时
	select {
	case <-ticker.C:
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonTimeout, nil)
	case <-stopChan:
		// EndReason already set by the goroutine that triggered stopChan
	case <-c.Request.Context().Done():
		// 客户端断开：立即 cleanup 关闭上游 resp.Body，解除 scanner 阻塞并让上游停止生成，
		// 避免为已放弃的请求继续消费上游 token。
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, c.Request.Context().Err())
	}

	cleanup()
	if common.GetContextKeyBool(c, constant.ContextKeyCPRAttempt) {
		// Chat may send usage after finish_reason, so require [DONE].
		// Responses needs a protocol outcome even when [DONE] was received.
		status := info.StreamStatus
		responses := common.NormalizeRelayPath(c.Request.URL.Path) == "/v1/responses"
		end := status.EndReason
		missing := end == relaycommon.StreamEndReasonEOF
		if responses {
			outcome := status.ResponseOutcome()
			missing = (end == relaycommon.StreamEndReasonEOF || end == relaycommon.StreamEndReasonDone) &&
				(outcome == "" || outcome == string(relaycommon.ResponseOutcomeCompleted) && !sr.done)
		}
		if !status.ResponseFailed() && (end == relaycommon.StreamEndReasonScannerErr || missing) {
			status.MarkFailed("incomplete_stream", "upstream_error", http.StatusBadGateway)
		}
	}
	if info.ReceivedResponseCount == receivedBefore {
		info.StreamStatus.MarkNoEvent(strings.ToValidUTF8(nonEventText.String(), ""), c.Writer.Size())
	}
	// All stream goroutines have joined. Done from a successfully delivered
	// protocol completion can now correct a cancellation that won while its
	// callback was still running. Bare EOF and failed writes never qualify.
	if sr.done && info.StreamStatus.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted) &&
		info.StreamStatus.EndReason == relaycommon.StreamEndReasonClientGone &&
		errors.Is(info.StreamStatus.EndError, context.Canceled) && !info.StreamStatus.HasErrors() {
		info.StreamStatus.EndReason = relaycommon.StreamEndReasonDone
		info.StreamStatus.EndError = nil
	}
	if info.StreamStatus.IsNormalEnd() && !info.StreamStatus.HasErrors() {
		logger.LogInfo(c, common.LogText("stream ended: %s", info.StreamStatus.Summary()))
	} else {
		logger.LogError(c, common.LogText("stream ended: %s, received=%d", info.StreamStatus.Summary(), info.ReceivedResponseCount))
	}
}
