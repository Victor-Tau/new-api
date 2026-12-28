package common

import (
	"context"
	"math"
	"net/http"
	"net/http/httptrace"
	"slices"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const RelayTimingKey = "relay_timing"

// Durations are milliseconds with microsecond resolution. A nil measurement
// means the stage never ran, unlike a measured duration of zero.
type ResponseLifecycle struct {
	UpstreamCreatedMS    *float64 `json:"upstream_created_ms,omitempty"`
	UpstreamInProgressMS *float64 `json:"upstream_in_progress_ms,omitempty"`
}

type RelayOutputTiming struct {
	ResponseLifecycle
	FirstEventIsCreated bool     `json:"first_event_is_created,omitempty"`
	Transport           string   `json:"transport,omitempty"`
	FirstReasoningMS    *float64 `json:"first_reasoning_ms,omitempty"`
	FirstOutputWaitMS   *float64 `json:"first_output_wait_ms,omitempty"`
	ElapsedMS           float64  `json:"elapsed_ms"`
	FirstEventMS        *float64 `json:"first_event_ms,omitempty"`
	FirstTextMS         *float64 `json:"first_text_ms,omitempty"`
	FirstToolCallMS     *float64 `json:"first_tool_call_ms,omitempty"`
	StreamMaxGapMS      *float64 `json:"stream_max_gap_ms,omitempty"`
	OutputEvents        int      `json:"output_events,omitempty"`
}

type RelayStages struct {
	UpstreamResponseMS    *float64         `json:"upstream_response_ms,omitempty"`
	UpstreamAPIOverheadMS *float64         `json:"upstream_api_overhead_ms,omitempty"`
	UpstreamEngineMS      *float64         `json:"upstream_engine_ms,omitempty"`
	RequestEncoding       string           `json:"request_encoding"`
	ContentLength         *int64           `json:"content_length,omitempty"`
	RequestBytes          *int64           `json:"request_body_bytes,omitempty"`
	BodyReadMS            *float64         `json:"request_body_read_ms,omitempty"`
	QueueMS               *float64         `json:"queue_ms,omitempty"`
	ChannelSelectMS       *float64         `json:"channel_select_ms,omitempty"`
	TokenCountMS          *float64         `json:"token_count_ms,omitempty"`
	SettlementMS          *float64         `json:"settlement_ms,omitempty"`
	Rejection             string           `json:"rejection,omitempty"`
	AttemptCount          int              `json:"attempt_count"`
	Attempts              []UpstreamTiming `json:"attempts,omitempty"`
}

// UpstreamUpload describes the final body after relay rewrites. An absent
// length means the size was unknown. It does not imply delivery to the peer.
type UpstreamUpload struct {
	EncodeMS       *float64 `json:"encode_ms,omitempty"`
	OriginalBytes  *int64   `json:"original_bytes,omitempty"`
	EncodedBytes   *int64   `json:"encoded_bytes,omitempty"`
	Encoding       string   `json:"encoding"`
	Protocol       string   `json:"protocol,omitempty"`
	ReusedBytes    *int64   `json:"reused_bytes,omitempty"`
	FallbackReason string   `json:"fallback_reason,omitempty"`
	Resource       string   `json:"resource,omitempty"`
}

type UpstreamTiming struct {
	ResponseLifecycle
	ResponseID        string          `json:"response_id,omitempty"`
	Upload            *UpstreamUpload `json:"upload,omitempty"`
	GatewayRequestID  string          `json:"gateway_request_id,omitempty"`
	UpstreamRequestID string          `json:"upstream_request_id,omitempty"`
	ChannelID         int             `json:"channel_id"`
	StartMS           float64         `json:"start_ms"`
	DurationMS        float64         `json:"duration_ms"`
	ConnectMS         *float64        `json:"upstream_connect_ms,omitempty"`
	Reused            *bool           `json:"upstream_conn_reused,omitempty"`
	WriteMS           *float64        `json:"upstream_write_ms,omitempty"`
	TTFBMS            *float64        `json:"upstream_ttfb_ms,omitempty"`
	Status            int             `json:"status,omitempty"`
	Protocol          string          `json:"protocol,omitempty"`
	WSAttemptDetails
}

// Request stages are written by the request handler. Stream callbacks run on
// the scanner and writer goroutines and are joined before logging.
type RelayTiming struct {
	RelayStages
	start          time.Time
	mu             sync.Mutex
	output         RelayOutputTiming
	lastOutput     time.Time
	responseID     string
	responseEnded  bool
	attemptStarted time.Time
}

type webSocketTurnStartKey struct{}

// WithWebSocketTurnStart carries the local time at which ReadMessage returned.
// The HTTP-shaped turn handler runs after envelope parsing and scheduling.
func WithWebSocketTurnStart(ctx context.Context, received time.Time) context.Context {
	return context.WithValue(ctx, webSocketTurnStartKey{}, received)
}

func StartRelayTiming(c *gin.Context) {
	start, _ := c.Request.Context().Value(webSocketTurnStartKey{}).(time.Time)
	if start.IsZero() {
		start = time.Now()
	}
	t := &RelayTiming{start: start}
	switch encoding := c.GetHeader("Content-Encoding"); encoding {
	case "", "identity":
		t.RequestEncoding = "identity"
	case "br", "gzip", "zstd":
		t.RequestEncoding = encoding
	default:
		t.RequestEncoding = "other"
	}
	if c.Request.ContentLength >= 0 {
		t.ContentLength = GetPointer(c.Request.ContentLength)
	}
	c.Set(RelayTimingKey, t)
}

// StartWebSocket marks a single response.create, including turns on a reused connection.
func (t *RelayTiming) StartWebSocket() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.output.Transport = "ws"
}

func GetRelayTiming(c *gin.Context) *RelayTiming {
	if c == nil {
		return nil
	}
	t, _ := GetContextKeyType[*RelayTiming](c, RelayTimingKey)
	return t
}

func milliseconds(d time.Duration) float64 {
	return float64(d.Microseconds()) / 1000
}

func (t *RelayTiming) GatewayTotalMS(end time.Time) float64 {
	return milliseconds(end.Sub(t.start))
}

func (t *RelayTiming) RecordSelection(start time.Time) {
	if t == nil {
		return
	}
	if t.ChannelSelectMS == nil {
		t.ChannelSelectMS = new(float64)
	}
	*t.ChannelSelectMS += milliseconds(time.Since(start))
}

func (t *RelayTiming) RecordTokenCount(start time.Time) {
	if t != nil {
		t.TokenCountMS = GetPointer(milliseconds(time.Since(start)))
	}
}

func (t *RelayTiming) RecordSettlement(start time.Time) {
	if t != nil {
		t.SettlementMS = GetPointer(milliseconds(time.Since(start)))
	}
}

func (t *RelayTiming) RecordQueue(start time.Time) {
	if t != nil {
		t.QueueMS = GetPointer(milliseconds(time.Since(start)))
	}
}

func (t *RelayTiming) Reject(reason string) {
	if t != nil {
		t.Rejection = reason
	}
}

// IsRelayEvent excludes keepalives, connection metadata and performance reports.
// SSE data from providers that omit a type can still be a business event.
func IsRelayEvent(kind string) bool {
	switch kind {
	case "ping", "response.metadata", "codex.response.metadata", "codex.rate_limits",
		"response.rate_limits.updated", "responsesapi.websocket_timing":
		return false
	}
	return true
}

// RecordEvent marks the first upstream business event received over SSE or WS.
func (t *RelayTiming) RecordEvent() {
	t.RecordEventAt(time.Now())
}

// RecordEventAt uses the reader's timestamp once the decoded event has been
// matched to the current turn. Ignore late messages predating this turn.
// The result identifies this particular event, even if two receipts round
// to the same microsecond.
func (t *RelayTiming) RecordEventAt(received time.Time) bool {
	if t == nil || received.Before(t.start) {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.output.FirstEventMS != nil || received.Before(t.attemptStarted) {
		return false
	}
	t.output.FirstEventMS = GetPointer(milliseconds(received.Sub(t.start)))
	return true
}

// RecordReasoning observes visible reasoning only. It does not reset text/tool
// gaps or imply that the provider began inference at this instant.
func (t *RelayTiming) RecordReasoning() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.output.FirstReasoningMS == nil {
		t.output.FirstReasoningMS = GetPointer(milliseconds(time.Since(t.start)))
	}
}

// Only successful downstream writes of actual text or tool deltas count as output.
func (t *RelayTiming) RecordOutput(text, tool bool) {
	if t == nil || (!text && !tool) {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	if text && t.output.FirstTextMS == nil {
		t.output.FirstTextMS = GetPointer(milliseconds(now.Sub(t.start)))
	}
	if tool && t.output.FirstToolCallMS == nil {
		t.output.FirstToolCallMS = GetPointer(milliseconds(now.Sub(t.start)))
	}
	if t.lastOutput.IsZero() {
		if first := t.output.FirstEventMS; first != nil {
			// Use the same microsecond boundaries as the two displayed offsets.
			if wait := milliseconds(now.Sub(t.start)) - *first; wait >= 0 {
				t.output.FirstOutputWaitMS = GetPointer(math.Round(wait*1000) / 1000)
			}
		}
	} else {
		gap := milliseconds(now.Sub(t.lastOutput))
		if t.output.StreamMaxGapMS == nil || gap > *t.output.StreamMaxGapMS {
			t.output.StreamMaxGapMS = GetPointer(gap)
		}
	}
	t.lastOutput = now
	t.output.OutputEvents++
}

// FirstOutputMS is the earliest delivered text or tool delta. Connection
// receipts and response metadata do not count as model output.
func (t *RelayTiming) FirstOutputMS() float64 {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	text, tool := t.output.FirstTextMS, t.output.FirstToolCallMS
	if text != nil && (tool == nil || *text <= *tool) {
		return *text
	}
	if tool != nil {
		return *tool
	}
	return 0
}

// Snapshot freezes the diagnostic state for this log. An error log may be
// serialized after the next attempt has already begun.
func (t *RelayTiming) Snapshot() (RelayOutputTiming, RelayStages) {
	t.mu.Lock()
	defer t.mu.Unlock()
	output := t.output
	output.ElapsedMS = milliseconds(time.Since(t.start))
	stages := t.RelayStages
	stages.Attempts = slices.Clone(stages.Attempts)
	if stages.ChannelSelectMS != nil {
		stages.ChannelSelectMS = GetPointer(*stages.ChannelSelectMS)
	}
	return output, stages
}

// DiagnosticToken allows bounded upstream identifiers and error classifications
// in diagnostics, without retaining arbitrary header or message text.
func DiagnosticToken(id string) string {
	if len(id) > 128 {
		return ""
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == ':') {
			return ""
		}
	}
	return id
}

// DoUpstream records one gateway HTTP attempt through response headers. The
// transport can invoke trace hooks concurrently, even after Do returns.
// Keep the callbacks isolated from the request and the frozen log entries.
func (t *RelayTiming) DoUpstream(client *http.Client, req *http.Request, channelID int, upload *UpstreamUpload) (*http.Response, error) {
	if t == nil {
		return client.Do(req)
	}
	start := t.beginAttempt()
	attempt := UpstreamTiming{ChannelID: channelID, StartMS: milliseconds(start.Sub(t.start)), Upload: upload}
	var mu sync.Mutex
	var connected time.Time
	trace := &httptrace.ClientTrace{
		GotConn: func(conn httptrace.GotConnInfo) {
			mu.Lock()
			defer mu.Unlock()
			connected = time.Now()
			attempt.ConnectMS = GetPointer(milliseconds(connected.Sub(start)))
			attempt.Reused = GetPointer(conn.Reused)
			attempt.WriteMS = nil
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			mu.Lock()
			defer mu.Unlock()
			if info.Err == nil && !connected.IsZero() {
				attempt.WriteMS = GetPointer(milliseconds(time.Since(connected)))
			}
		},
		GotFirstResponseByte: func() {
			mu.Lock()
			defer mu.Unlock()
			if attempt.TTFBMS == nil {
				attempt.TTFBMS = GetPointer(milliseconds(time.Since(start)))
			}
		},
	}
	resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	mu.Lock()
	defer mu.Unlock()
	attempt.DurationMS = milliseconds(time.Since(start))
	if resp != nil {
		attempt.Status = resp.StatusCode
		attempt.Protocol = resp.Proto
		if upload != nil {
			if ids := resp.Header.Values("X-Gateway-Request-Id"); len(ids) == 1 {
				attempt.GatewayRequestID = DiagnosticToken(ids[0])
			}
			if ids := resp.Header.Values("X-Request-Id"); len(ids) == 1 {
				attempt.UpstreamRequestID = DiagnosticToken(ids[0])
			}
		}
	}
	t.appendAttempt(attempt)
	return resp, err
}

func (t *RelayTiming) appendAttempt(attempt UpstreamTiming) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.AttemptCount++
	// Bound the size of the final log even for unusually long retry chains.
	const limit = 8
	if len(t.Attempts) == limit {
		t.Attempts = slices.Delete(t.Attempts, 0, 1)
	}
	t.Attempts = append(t.Attempts, attempt)
}

// SetUploadResult attaches a validated control response to its own exchange.
// Replace the descriptor to keep previously captured snapshots immutable.
func (t *RelayTiming) SetUploadResult(upload *UpstreamUpload, reason, resource string) {
	if t == nil || upload == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.Attempts {
		if t.Attempts[i].Upload == upload {
			result := *upload
			result.FallbackReason, result.Resource = reason, resource
			result.ReusedBytes = GetPointer(int64(0))
			t.Attempts[i].Upload = &result
			return
		}
	}
}
