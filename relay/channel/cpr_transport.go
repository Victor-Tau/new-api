package channel

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// A capability belongs to the route selected by the adaptor, never to a
// hostname inferred from a client header or another route on the channel.
func checkCPRTarget(a Adaptor, info *relaycommon.RelayInfo, target *url.URL, host, scheme string) (bool, error) {
	provider, ok := a.(interface {
		CPRRoute() dto.AdvancedCustomRoute
	})
	if !ok || info.ChannelMeta == nil || info.ChannelType != constant.ChannelTypeAdvancedCustom {
		return false, nil
	}
	route := provider.CPRRoute()
	if !route.CPRTransport {
		return false, nil
	}
	// The adaptor validates the saved route. Check again after resolving
	// the URL and applying header overrides, before signing or dialing.
	saved, err := url.Parse(strings.TrimSpace(route.UpstreamPath))
	if err != nil || saved.Scheme != "https" || target.Scheme != scheme || target.User != nil ||
		target.Host != saved.Host || (host != "" && host != saved.Host) || target.EscapedPath() != strings.TrimSpace(route.IncomingPath) ||
		info.ChannelSetting.TLSInsecureSkipVerify || common.TLSInsecureSkipVerify {
		return false, types.NewError(errors.New("invalid CPR transport target"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	return true, nil
}

// Only the two retry fields defined by the peer are eligible. Keep zero,
// reject ambiguous duplicates and never project arbitrary upstream text.
func copyCPRRetryAdvice(c *gin.Context, header http.Header) {
	for _, name := range []string{"Retry-After", "Retry-After-Ms"} {
		values := header.Values(name)
		if len(values) != 1 {
			continue
		}
		value := strings.Trim(values[0], " \t")
		if n, err := strconv.ParseUint(value, 10, 64); err == nil {
			c.Header(name, strconv.FormatUint(n, 10))
		} else if name == "Retry-After" {
			if date, err := http.ParseTime(value); err == nil {
				c.Header(name, date.UTC().Format(http.TimeFormat))
			}
		}
	}
}
