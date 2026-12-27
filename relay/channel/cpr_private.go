package channel

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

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
