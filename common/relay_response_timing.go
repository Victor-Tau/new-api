package common

import (
	"math"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
)

// beginAttempt detaches the prior response while preserving the request clock
// and the immutable measurements retained by earlier attempts and log snapshots.
func (t *RelayTiming) beginAttempt() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.output = RelayOutputTiming{Transport: t.output.Transport}
	t.lastOutput = time.Time{}
	t.responseID = ""
	t.responseEnded = false
	t.UpstreamResponseMS = nil
	t.UpstreamAPIOverheadMS = nil
	t.UpstreamEngineMS = nil
	t.attemptStarted = time.Now()
	return t.attemptStarted
}

// ResponseReceipt follows the actual upstream frame through the SSE queue.
// The handler validates the event before publishing the reader's timestamp.
type ResponseReceipt struct {
	Received time.Time
	First    bool
}

// ObserveResponseAt uses only decoded native Responses events. The response
// object and any envelope ID must agree. Skip parsing and locking for deltas.
func (t *RelayTiming) ObserveResponseAt(kind, responseID string, raw []byte, receipt ResponseReceipt) {
	if t == nil || receipt.Received.Before(t.start) {
		return
	}
	switch kind {
	case "response.created", "response.queued", "response.in_progress",
		"responsesapi.websocket_timing", "response.completed", "response.done",
		"response.incomplete", "response.failed", "response.cancelled", "response.canceled", "response.error", "error":
	default:
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if receipt.Received.Before(t.attemptStarted) || t.responseEnded {
		return
	}
	if kind == "responsesapi.websocket_timing" {
		if t.responseID != "" {
			t.observeResponseMetrics(raw)
		}
		return
	}
	if envelope := ojson.GetBytesNoCopy(raw, "response_id"); envelope.Exists() {
		if envelope.Type != ojson.String || responseID != "" && responseID != envelope.Str {
			return
		}
		responseID = envelope.Str
	}
	if responseID != "" && t.responseID != "" && responseID != t.responseID {
		return
	}
	if t.responseID == "" && responseID != "" {
		id := DiagnosticToken(responseID)
		if id == "" {
			return
		}
		// A late event can arrive after retry selection, while the new
		// response is still unbound. Never adopt a prior attempt's ID.
		for i := 0; i+1 < len(t.Attempts); i++ {
			if t.Attempts[i].ResponseID == id {
				return
			}
		}
		t.responseID = strings.Clone(id)
		if n := len(t.Attempts); n > 0 {
			t.Attempts[n-1].ResponseID = t.responseID
		}
	}
	switch kind {
	case "response.queued":
		return
	case "response.created", "response.in_progress":
		if responseID == "" {
			return
		}
		offset := milliseconds(receipt.Received.Sub(t.start))
		if kind == "response.created" && t.output.UpstreamCreatedMS == nil {
			t.output.UpstreamCreatedMS = &offset
			t.output.FirstEventIsCreated = receipt.First
		}
		if kind == "response.in_progress" && t.output.UpstreamInProgressMS == nil {
			t.output.UpstreamInProgressMS = &offset
		}
		if n := len(t.Attempts); n > 0 {
			t.Attempts[n-1].ResponseLifecycle = t.output.ResponseLifecycle
		}
		return
	}
	t.responseEnded = true
	if kind != "response.completed" {
		return
	}
	// Use only timestamps from this terminal event, even if created_at was
	// also present on a previous response.created.
	start := ojson.GetBytesNoCopy(raw, "response.created_at")
	end := ojson.GetBytesNoCopy(raw, "response.completed_at")
	if start.Type != ojson.Number || end.Type != ojson.Number || start.Num < 0 || end.Num <= start.Num {
		return
	}
	if duration := math.Round((end.Num-start.Num)*1e6) / 1e3; duration > 0 && duration < math.MaxInt64 {
		t.UpstreamResponseMS = GetPointer(duration)
	}
}

// A timing frame may omit IDs while a response is active, but any IDs it
// supplies must all match that response. A logical turn can span several
// model responses and time spent waiting for client tools.
func (t *RelayTiming) observeResponseMetrics(raw []byte) {
	metrics := ojson.GetBytesNoCopy(raw, "timing_metrics")
	for _, id := range []ojson.Result{
		ojson.GetBytesNoCopy(raw, "response_id"), ojson.GetBytesNoCopy(raw, "response.id"), metrics.Get("response_id"),
	} {
		if id.Exists() && (id.Type != ojson.String || id.Str != t.responseID) {
			return
		}
	}
	var engine, overhead *float64
	if path := metrics.Get("critical_path"); path.Exists() {
		if path.Get("scope").Str != "response" || path.Get("coverage").Str != "complete" ||
			path.Get("boundary_type").Str != "actionable_output_item_done" {
			return
		}
		engine = responseMilliseconds(path.Get("engine_wall_ms"))
		before := responseMilliseconds(path.Get("responses_pre_inference_ms"))
		other := responseMilliseconds(path.Get("responses_other_ms"))
		if before != nil && other != nil && *before+*other < math.MaxInt64 {
			overhead = GetPointer(*before + *other)
		}
	} else {
		if scope := metrics.Get("timing_scope"); scope.Exists() && scope.Str != "response" {
			return
		}
		engine = responseMilliseconds(metrics.Get("engine_service_total_ms"))
		overhead = responseMilliseconds(metrics.Get("responses_duration_excl_engine_and_client_tool_time_ms"))
	}
	if engine != nil {
		t.UpstreamEngineMS = engine
	}
	if overhead != nil {
		t.UpstreamAPIOverheadMS = overhead
	}
}

func responseMilliseconds(field ojson.Result) *float64 {
	if field.Type == ojson.Number && field.Num >= 0 && field.Num < math.MaxInt64 {
		return GetPointer(field.Num)
	}
	return nil
}
