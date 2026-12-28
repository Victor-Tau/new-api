package cprtransfer

import (
	"net/http"
	"strings"
	"sync/atomic"
)

const WSSessionBusy = "ws_session_busy"

var wsBusy, wsFallbackConnected, wsFallbackFailed atomic.Uint64

// Only called for a response from the pinned private transport. Its receiver
// strips X-Cprt-* from business responses and never forwards their trailers.
func capacityResponse(resp *http.Response, code string) bool {
	if resp == nil || resp.StatusCode != http.StatusServiceUnavailable || resp.ContentLength != 0 ||
		len(resp.TransferEncoding) != 0 || len(resp.Trailer) != 0 {
		return false
	}
	h := resp.Header
	if !single(h, "Result", "rejected") || !single(h, "Code", code) ||
		len(h.Values("Cache-Control")) != 1 || h.Get("Cache-Control") != "no-store" {
		return false
	}
	for k := range h {
		if strings.HasPrefix(strings.ToLower(k), "x-cprt-") && k != "X-Cprt-Result" && k != "X-Cprt-Code" {
			return false
		}
	}
	return true
}

// WSBusyResponse must be checked once, before a business frame has been sent.
// An empty epoch means that this dial used the direct origin.
func WSBusyResponse(privateEpoch string, resp *http.Response) bool {
	if privateEpoch == "" || !capacityResponse(resp, WSSessionBusy) || resp.ProtoMajor != 1 || resp.ProtoMinor != 1 ||
		len(resp.Header.Values("Content-Length")) != 1 || resp.Header.Get("Content-Length") != "0" {
		return false
	}
	wsBusy.Add(1)
	return true
}

func RecordWSFallback(connected bool) {
	if connected {
		wsFallbackConnected.Add(1)
	} else {
		wsFallbackFailed.Add(1)
	}
}

func wsCapacityMetrics() map[string]uint64 {
	return map[string]uint64{
		"ws_busy":               wsBusy.Load(),
		"ws_fallback_connected": wsFallbackConnected.Load(),
		"ws_fallback_failed":    wsFallbackFailed.Load(),
	}
}
