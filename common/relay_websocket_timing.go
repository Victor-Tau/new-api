package common

import (
	"net/http"
	"strings"
	"time"
)

// WSAttemptDetails belongs to one response.create. Only connection negotiation
// survives across turns. The stored message size excludes WebSocket framing.
type WSAttemptDetails struct {
	WSTurn                    int      `json:"ws_turn,omitempty"`
	WSFirstFrameMS            *float64 `json:"ws_first_frame_ms,omitempty"`
	WSCompression             string   `json:"ws_compression,omitempty"`
	PreviousResponseIDPresent *bool    `json:"previous_response_id_present,omitempty"`
	ResponseID                string   `json:"response_id,omitempty"`
}

// The serial request worker owns this handle. Reader goroutines only pass
// timestamps. Never update a previous attempt after starting a new one.
type WSAttempt struct {
	*UpstreamTiming
	started time.Time
}

func (t *RelayTiming) BeginWSAttempt(channelID, turn int, reused bool, compression string) *WSAttempt {
	if t == nil {
		return nil
	}
	now := time.Now()
	t.appendAttempt(UpstreamTiming{
		ChannelID: channelID, Protocol: "WS", StartMS: milliseconds(now.Sub(t.start)), Reused: GetPointer(reused),
		WSAttemptDetails: WSAttemptDetails{WSTurn: turn, WSCompression: compression},
	})
	return &WSAttempt{UpstreamTiming: &t.Attempts[len(t.Attempts)-1], started: now}
}

func (a *WSAttempt) Handshake(start time.Time, resp *http.Response, connected bool) {
	if a == nil {
		return
	}
	a.ConnectMS = GetPointer(milliseconds(time.Since(start)))
	if resp == nil {
		return
	}
	a.Status = resp.StatusCode
	if !connected {
		return
	}
	a.WSCompression = "none"
	// Inspect the server's accepted extension only after the dialer has
	// validated the handshake. Never copy a client's offer to the log.
	for _, header := range resp.Header.Values("Sec-WebSocket-Extensions") {
		for ext := range strings.SplitSeq(header, ",") {
			name, _, _ := strings.Cut(ext, ";")
			if strings.EqualFold(strings.TrimSpace(name), "permessage-deflate") {
				a.WSCompression = "permessage-deflate"
			}
		}
	}
}

func (a *WSAttempt) Written(start time.Time, size int64, continuation bool) {
	if a == nil {
		return
	}
	a.WriteMS = GetPointer(milliseconds(time.Since(start)))
	a.PreviousResponseIDPresent = GetPointer(continuation)
	a.Upload = &UpstreamUpload{OriginalBytes: &size, Encoding: "identity"}
	if a.WSCompression == "none" {
		a.Upload.EncodedBytes = &size
	} else {
		// Negotiation alone gives no wire length or proof a message was compressed.
		a.Upload.Encoding = "unknown"
	}
}

func (a *WSAttempt) FirstFrame(received time.Time) {
	if a == nil || a.WSFirstFrameMS != nil || received.Before(a.started) {
		return
	}
	a.DurationMS = milliseconds(received.Sub(a.started))
	a.WSFirstFrameMS = GetPointer(a.DurationMS)
}

func (a *WSAttempt) Failed() {
	if a != nil && a.WSFirstFrameMS == nil {
		a.DurationMS = milliseconds(time.Since(a.started))
	}
}
