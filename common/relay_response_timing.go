package common

import (
	"math"
	"strings"

	"github.com/MoeForge/moego/ojson"
)

// resetResponseTiming starts a new upstream attempt or a replacement response.
// The caller holds t.mu. Previously published snapshot values stay immutable.
func (t *RelayTiming) resetResponseTiming(id string) {
	t.responseID = strings.Clone(DiagnosticToken(id))
	t.responseEnded = false
	t.UpstreamResponseMS = nil
	t.UpstreamAPIOverheadMS = nil
	t.UpstreamEngineMS = nil
}

// ObserveResponse reads provider-reported durations from a decoded native
// Responses event. The ID belongs to the event's response object. No raw event
// content is retained. Ordinary text and tool deltas skip parsing and locking.
func (t *RelayTiming) ObserveResponse(kind, responseID string, raw []byte) {
	if t == nil {
		return
	}
	switch kind {
	case "response.created", "responsesapi.websocket_timing", "response.completed",
		"response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled", "error":
	default:
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if kind == "response.created" {
		t.resetResponseTiming(responseID)
		return
	}
	if t.responseEnded || (responseID != "" && t.responseID != "" && t.responseID != responseID) {
		return
	}
	if kind == "responsesapi.websocket_timing" {
		if t.responseID != "" {
			t.observeResponseMetrics(raw)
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
