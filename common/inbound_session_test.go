package common

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestInboundSessionID(t *testing.T) {
	maxID := strings.Repeat("s", 256)
	for _, tc := range []struct {
		name    string
		headers http.Header
		id      string
		invalid bool
	}{
		{"absent", nil, "", false},
		{"unrelated values", http.Header{"Thread-Id": {"thread"}, "Conversation-Id": {"chat"}, "X-Auth-Session": {"login"}, "Cookie": {"session=cookie"}}, "", false},
		{"mixed case", http.Header{"sEsSiOn-Id": {"Abc.1-2_3"}}, "Abc.1-2_3", false},
		{"underscore", http.Header{"session_id": {"abc"}}, "abc", false},
		{"maximum", http.Header{"X-Session-ID": {maxID}}, maxID, false},
		{"consistent aliases", http.Header{"Session-Id": {"abc"}, "SESSION_ID": {"abc"}, "x-session-id": {"abc"}}, "abc", false},
		{"different aliases", http.Header{"Session-Id": {"abc"}, "session_id": {"Abc"}}, "", true},
		{"different duplicates", http.Header{"Session-Id": {"abc", "other"}}, "", true},
		{"joined duplicates", http.Header{"Session-Id": {"abc,other"}}, "", true},
		{"empty", http.Header{"Session_id": {""}}, "", true},
		{"whitespace", http.Header{"Session_id": {"note\u00a0space"}}, "", true},
		{"control", http.Header{"Session-Id": {"one\x00two"}}, "", true},
		{"invalid UTF8", http.Header{"Session-Id": {"one\xfftwo"}}, "", true},
		{"too long", http.Header{"Session-Id": {maxID + "x"}}, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses?session_id=query", strings.NewReader(`{"session_id":"body","prompt_cache_key":"cache"}`))
			c.Request.Header = tc.headers
			assert.Equal(t, tc.id, InboundSessionID(c))
			assert.Equal(t, tc.invalid, InvalidInboundSessionID(c))
			CaptureInboundSessionID(c)
			c.Request.Header = http.Header{"Session-Id": {"replacement"}}
			assert.Equal(t, tc.id, InboundSessionID(c))
			assert.Equal(t, tc.invalid, InvalidInboundSessionID(c))
		})
	}
}
