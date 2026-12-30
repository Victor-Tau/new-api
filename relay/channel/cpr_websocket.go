package channel

import (
	"errors"
	"net/http"
	"reflect"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// Recheck the selected channel and key without rotating a multi-key channel.
// A changed route, policy or trust generation requires a new request.
func allowDirectWS(c *gin.Context, info *relaycommon.RelayInfo, p *cprtransfer.Profile, a *common.WSAttempt) bool {
	if c.Request.Context().Err() != nil || info.ChannelOtherSettings.CPR.OnUnavailable != "direct_mesh" ||
		info.IsChannelTest || c.GetBool("cpr_manual_test") || a == nil || a.WriteMS != nil || a.WSFirstFrameMS != nil ||
		a.Reused == nil || *a.Reused || a.PreviousResponseIDPresent == nil || *a.PreviousResponseIDPresent {
		return false
	}
	var ch *model.Channel
	var err error
	if domain.Current() == domain.Relay {
		value, _ := c.Get("relay_recheck_ws")
		check, ok := value.(func() (*model.Channel, error))
		if !ok {
			return false
		}
		ch, err = check()
	} else {
		ch, err = model.GetChannelById(info.ChannelId, true)
	}
	if err != nil || ch == nil || ch.Status != common.ChannelStatusEnabled || ch.Type != info.ChannelType ||
		ch.GetBaseURL() != info.ChannelBaseUrl || !ch.GetSetting().ResponsesWebSocketEnabled ||
		!ch.AllowsRequest(dto.RequestTypeWebSocket, service.ClientRequestFilter(c).UserAgent) {
		return false
	}
	current, err := ch.CPRProfile()
	if err != nil || current.Generation != p.Generation {
		return false
	}
	other := ch.GetOtherSettings()
	if !reflect.DeepEqual(other.CPR, info.ChannelOtherSettings.CPR) || !reflect.DeepEqual(other.AdvancedCustom, info.ChannelOtherSettings.AdvancedCustom) {
		return false
	}
	if !ch.ChannelInfo.IsMultiKey {
		return ch.Key == info.ApiKey
	}
	keys, i := ch.GetKeys(), info.ChannelMultiKeyIndex
	status := ch.ChannelInfo.MultiKeyStatusList[i]
	return i >= 0 && i < len(keys) && keys[i] == info.ApiKey && (status == 0 || status == common.ChannelStatusEnabled)
}

// Only this handshake path can switch transport. No connected socket is
// exposed to the writer until it returns.
// Note: .agents/notes/implemented/bug-fix/2026-12-28-cpr-capacity-fallback.md
func dialCPRWebSocket(c *gin.Context, info *relaycommon.RelayInfo, attempt *common.WSAttempt, path string, header http.Header) (*websocket.Conn, error) {
	ctx := c.Request.Context()
	p, err := protectedProfile(info, header)
	if err != nil {
		return nil, cprFailure(c, http.StatusServiceUnavailable)
	}
	cfg := info.ChannelOtherSettings.CPR
	session := cprtransfer.Session(c.Request.Header)
	if session == "" {
		session = info.RequestId
	}
	selected := cfg.Mode == "private" && cfg.PrivateWS && (cfg.SamplePermyriad == 10000 || cprtransfer.Sample(session, cfg.SamplePermyriad))
	standard := path == "/v1/responses"
	dialer, raw, epoch, err := p.WebSocket(ctx, selected && standard, cfg.OnUnavailable == "direct_mesh")
	if err != nil {
		return nil, cprFailure(c, http.StatusServiceUnavailable)
	}
	options := cprOptions(c, info)
	conn := p.WSConnection(epoch, selected, options)
	if !standard {
		raw = toWebSocketURL(p.Origin) + path
		if selected {
			conn.DirectReason = "unsupported_request"
		}
	}
	dial := func() (*websocket.Conn, *http.Response, error) {
		if attempt != nil {
			protocol := "direct-ws"
			if epoch != "" {
				protocol = "cpr-ws"
			}
			attempt.Upload = &common.UpstreamUpload{Protocol: protocol, FallbackReason: conn.DirectReason}
		}
		started := time.Now()
		ws, resp, err := dialer.DialContext(ctx, raw, header)
		attempt.Handshake(started, resp, err == nil)
		return ws, resp, err
	}
	ws, resp, err := dial()
	if errors.Is(err, websocket.ErrBadHandshake) && ws == nil && cprtransfer.WSBusyResponse(epoch, resp) {
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		attempt.Failed()
		if attempt != nil {
			attempt.Upload.FallbackReason = cprtransfer.WSSessionBusy
		}
		if !allowDirectWS(c, info, p, attempt) || ctx.Err() != nil {
			info.PerformanceBusinessRejection = true
			return nil, cprCapacityFailure(c)
		}
		dialer, raw, epoch, err = p.WebSocket(ctx, false, false)
		if err != nil {
			cprtransfer.RecordWSFallback(false)
			return nil, cprFailure(c, http.StatusServiceUnavailable)
		}
		conn = p.WSConnection("", false, options)
		conn.DirectReason = cprtransfer.WSSessionBusy
		// Retain the private 503 in the log. The caller's handle now points
		// at the independent direct attempt for write and first-frame timing.
		if next := common.GetRelayTiming(c).BeginWSAttempt(info.ChannelId, attempt.WSTurn, false, ""); next != nil {
			*attempt = *next
		}
		ws, resp, err = dial()
		cprtransfer.RecordWSFallback(err == nil)
	}
	if err != nil {
		status := http.StatusBadGateway
		if resp != nil {
			if resp.StatusCode >= 400 {
				status = resp.StatusCode
			}
			observeHandshakeFailure(c, resp)
		}
		return nil, cprFailure(c, status)
	}
	if ctx.Err() != nil {
		_ = ws.Close()
		return nil, cprFailure(c, http.StatusRequestTimeout)
	}
	c.Set("cpr_ws_generation", p.Generation)
	c.Set("cpr_ws_epoch", epoch)
	c.Set("cpr_ws_connection", conn)
	return ws, nil
}
