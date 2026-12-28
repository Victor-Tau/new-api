package common

import (
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

// The client supplies this correlation ID. It is unrelated to sign-in sessions,
// channel affinity keys, conversation IDs and the private CPR transport.
type inboundSession struct {
	id      string
	invalid bool
}

const inboundSessionKey = "newapi.inbound_session"

// CaptureInboundSessionID freezes the client ID before routing or overrides.
func CaptureInboundSessionID(c *gin.Context) {
	c.Set(inboundSessionKey, parseInboundSession(c.Request.Header))
}

// InboundSessionID returns the original, unambiguous session ID when supplied.
func InboundSessionID(c *gin.Context) string {
	return readInboundSession(c).id
}

// InvalidInboundSessionID distinguishes ambiguous or malformed input from omission.
func InvalidInboundSessionID(c *gin.Context) bool {
	return readInboundSession(c).invalid
}

func readInboundSession(c *gin.Context) inboundSession {
	if c == nil || c.Request == nil {
		return inboundSession{}
	}
	value, _ := c.Get(inboundSessionKey)
	if captured, ok := value.(inboundSession); ok {
		return captured
	}
	return parseInboundSession(c.Request.Header)
}

func parseInboundSession(headers http.Header) inboundSession {
	var id string
	for name, values := range headers {
		if !strings.EqualFold(name, "Session-Id") && !strings.EqualFold(name, "Session_id") && !strings.EqualFold(name, "X-Session-Id") {
			continue
		}
		if len(values) == 0 {
			return inboundSession{invalid: true}
		}
		for _, value := range values {
			// Some proxies join repeated fields with commas. Never take just
			// the first ID or silently truncate a value shared by two clients.
			if value == "" || len(value) > 256 || (id != "" && id != value) || !utf8.ValidString(value) {
				return inboundSession{invalid: true}
			}
			for _, r := range value {
				if r == ',' || unicode.IsSpace(r) || !unicode.IsPrint(r) {
					return inboundSession{invalid: true}
				}
			}
			id = value
		}
	}
	return inboundSession{id: id}
}
