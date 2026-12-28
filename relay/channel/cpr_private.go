package channel

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"golang.org/x/net/http/httpguts"
)

// HTTP and the upstream WebSocket handshake share this step. Read only the
// selected business fields, before the adaptor adds its channel credential.
func forwardCPRClientHeaders(c *gin.Context, info *relaycommon.RelayInfo, dst http.Header) {
	cfg := info.ChannelOtherSettings.CPR
	if cfg == nil || len(cfg.ForwardHeaders) == 0 || info.IsChannelTest || c == nil || c.Request == nil || c.GetBool("cpr_manual_test") {
		return
	}
	src := c.Request.Header
	connection := src.Values("Connection")
	for _, name := range cfg.ForwardHeaders {
		if !dto.IsCPRForwardHeader(name) || httpguts.HeaderValuesContainsToken(connection, name) {
			continue
		}
		values := src.Values(name)
		if name == "session-id" {
			// Only session_id is a Codex alias. X-Session-Id and
			// X-Conversation-Id identify separate CPR scheduling hints.
			if httpguts.HeaderValuesContainsToken(connection, "session_id") {
				continue
			}
			if alias := src.Values("session_id"); len(alias) > 0 {
				if len(values) > 0 && !slices.Equal(values, alias) {
					continue
				}
				values = alias
			}
		}
		if len(values) == 1 && validCPRClientHeader(name, values[0]) {
			dst.Set(name, values[0])
		}
	}
}

// CPR reads the IDs as visible ASCII. Skip malformed values rather than
// truncating a possibly shared prefix into a different affinity key.
func validCPRClientHeader(name, value string) bool {
	ua := name == "user-agent"
	if len(value) == 0 || len(value) > 1024 || !ua && len(value) > 256 || strings.TrimSpace(value) == "" {
		return false
	}
	for i := range len(value) {
		b := value[i]
		if b < ' ' || b > '~' || !ua && (b == ' ' || b == ',') {
			return false
		}
	}
	return true
}

func protectedProfile(info *relaycommon.RelayInfo, h http.Header) (*cprtransfer.Profile, error) {
	cprtransfer.Strip(h)
	for k := range h {
		if strings.HasPrefix(strings.ToLower(k), "x-forwarded-") {
			delete(h, k)
		}
	}
	for _, k := range []string{"Cookie", "Forwarded", "Proxy-Authorization", "Host", "X-Real-Ip"} {
		h.Del(k)
	}
	if info.ApiKey == "" || len(h.Values("Authorization")) != 1 || h.Get("Authorization") != "Bearer "+info.ApiKey ||
		info.ChannelSetting.Proxy != "" || info.ChannelOtherSettings.CPR == nil || len(h.Values("Connection")) != 0 {
		return nil, cprtransfer.ErrProfile
	}
	return cprtransfer.Resolve(info.ChannelOtherSettings.CPR.Profile, info.ChannelBaseUrl)
}

func cprOptions(c *gin.Context, info *relaycommon.RelayInfo) cprtransfer.Options {
	return cprtransfer.Options{
		Channel: info.ChannelId, Config: info.ChannelOtherSettings.CPR,
		Identity: []string{strconv.Itoa(info.UserId), strconv.Itoa(info.TokenId), info.TokenKey, info.TokenGroup, info.UsingGroup, info.UserGroup, strconv.Itoa(info.ChannelId), strconv.Itoa(info.ChannelMultiKeyIndex), info.ApiKey, info.ChannelBaseUrl, info.UpstreamModelName},
		Stream:   info.IsStream, Manual: info.IsChannelTest || c.GetBool("cpr_manual_test"), Session: cprtransfer.Session(c.Request.Header),
	}
}

// Use a fixed public error for private endpoints. A handshake error can
// contain an internal URL, certificate names or the pinned network address.
func cprFailure(c *gin.Context, status int) *types.NewAPIError {
	if err := c.Request.Context().Err(); err != nil {
		return types.NewErrorWithStatusCode(err, "request_cancelled", http.StatusRequestTimeout, types.ErrOptionWithSkipRetry())
	}
	return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayCPRUnavailable)), types.ErrorCodeDoRequestFailed, status, types.ErrOptionWithSkipRetry())
}

// A verified rejection occurs before delivery. Never use this message for
// an interrupted handshake or an ordinary upstream 503.
func cprCapacityFailure(c *gin.Context) *types.NewAPIError {
	if c.Request.Context().Err() != nil {
		return cprFailure(c, http.StatusRequestTimeout)
	}
	return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayBusy)), types.ErrorCodeDoRequestFailed, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
}
