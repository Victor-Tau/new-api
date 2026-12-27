package common

import (
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const RelayTimingKey = "relay_timing"

// Durations are milliseconds with microsecond resolution. A nil measurement
// means the stage never ran, unlike a measured duration of zero.
type RelayOutputTiming struct {
	ElapsedMS       float64  `json:"elapsed_ms"`
	FirstEventMS    *float64 `json:"first_event_ms,omitempty"`
	FirstTextMS     *float64 `json:"first_text_ms,omitempty"`
	FirstToolCallMS *float64 `json:"first_tool_call_ms,omitempty"`
	StreamMaxGapMS  *float64 `json:"stream_max_gap_ms,omitempty"`
	OutputEvents    int      `json:"output_events,omitempty"`
}

type RelayStages struct {
	RequestEncoding string           `json:"request_encoding"`
	ContentLength   *int64           `json:"content_length,omitempty"`
	RequestBytes    *int64           `json:"request_body_bytes,omitempty"`
	BodyReadMS      *float64         `json:"request_body_read_ms,omitempty"`
	QueueMS         *float64         `json:"queue_ms,omitempty"`
	ChannelSelectMS *float64         `json:"channel_select_ms,omitempty"`
	TokenCountMS    *float64         `json:"token_count_ms,omitempty"`
	SettlementMS    *float64         `json:"settlement_ms,omitempty"`
	Rejection       string           `json:"rejection,omitempty"`
	AttemptCount    int              `json:"attempt_count"`
	Attempts        []UpstreamTiming `json:"attempts,omitempty"`
}

// UpstreamUpload describes the final body after relay rewrites. An absent
// length means the size was unknown. It does not imply delivery to the peer.
type UpstreamUpload struct {
	OriginalBytes *int64 `json:"original_bytes,omitempty"`
	EncodedBytes  *int64 `json:"encoded_bytes,omitempty"`
	Encoding      string `json:"encoding"`
}

type UpstreamTiming struct {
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
}

// Request stages are written by the request handler. Stream callbacks run on
// the scanner and writer goroutines and are joined before logging.
type RelayTiming struct {
	RelayStages
	start      time.Time
	mu         sync.Mutex
	output     RelayOutputTiming
	lastOutput time.Time
}

func StartRelayTiming(c *gin.Context) {
	t := &RelayTiming{start: time.Now()}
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

// RecordEvent marks the first upstream SSE data frame. Only successful
// downstream writes of actual text or tool deltas count as output.
func (t *RelayTiming) RecordEvent() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.output.FirstEventMS == nil {
		t.output.FirstEventMS = GetPointer(milliseconds(time.Since(t.start)))
	}
}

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
	if !t.lastOutput.IsZero() {
		gap := milliseconds(now.Sub(t.lastOutput))
		if t.output.StreamMaxGapMS == nil || gap > *t.output.StreamMaxGapMS {
			t.output.StreamMaxGapMS = GetPointer(gap)
		}
	}
	t.lastOutput = now
	t.output.OutputEvents++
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
func (t *RelayTiming) DoUpstream(client *http.Client, req *http.Request, channelID int, cpr bool) (*http.Response, error) {
	if t == nil {
		return client.Do(req)
	}
	start := time.Now()
	attempt := UpstreamTiming{ChannelID: channelID, StartMS: milliseconds(start.Sub(t.start))}
	if cpr {
		upload := &UpstreamUpload{Encoding: "identity"}
		if req.ContentLength > 0 || req.Body == nil || req.Body == http.NoBody {
			upload.EncodedBytes = GetPointer(req.ContentLength)
		}
		if req.Header.Get("Content-Encoding") == "" || strings.EqualFold(req.Header.Get("Content-Encoding"), "identity") {
			upload.OriginalBytes = upload.EncodedBytes
		} else {
			upload.Encoding = "preencoded"
		}
		attempt.Upload = upload
	}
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
		if cpr {
			if ids := resp.Header.Values("X-Gateway-Request-Id"); len(ids) == 1 {
				attempt.GatewayRequestID = DiagnosticToken(ids[0])
			}
			if ids := resp.Header.Values("X-Request-Id"); len(ids) == 1 {
				attempt.UpstreamRequestID = DiagnosticToken(ids[0])
			}
		}
	}
	t.AttemptCount++
	// Bound the size of the final log even for unusually long retry chains.
	const limit = 8
	if len(t.Attempts) == limit {
		t.Attempts = slices.Delete(t.Attempts, 0, 1)
	}
	t.Attempts = append(t.Attempts, attempt)
	return resp, err
}
