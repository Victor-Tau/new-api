package channel

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const SocketOpeningFrame = "relay_opening_frame"

// SocketGrant is authenticated together with the caller's private service
// identity. The subject is an opaque site-scoped partition for CPR caching.
// No customer bearer, upstream key, URL or browser subprotocol is forwarded.
type SocketGrant struct {
	IngressGroup  string      `json:"ingress_group,omitempty"`
	SiteID        int         `json:"site_id"`
	ChannelID     int         `json:"channel_id"`
	Version       int64       `json:"version"`
	RequestID     string      `json:"request_id"`
	Subject       string      `json:"subject"`
	Model         string      `json:"model"`
	Group         string      `json:"group"`
	Realtime      bool        `json:"realtime"`
	Subprotocol   bool        `json:"subprotocol,omitempty"`
	Header        http.Header `json:"header"`
	OpeningDigest string      `json:"opening_digest,omitempty"`
}

type SocketReady struct {
	Ready bool `json:"ready"`
	Busy  bool `json:"busy,omitempty"`
}

func SiteWebSocket() bool {
	return domain.Current() == domain.Retail || domain.Current() == domain.Enterprise
}

func socketHeaders(src http.Header) http.Header {
	dest := http.Header{}
	for key, values := range src {
		name := strings.ToLower(key)
		if !dto.IsCPRForwardHeader(name) && name != "openai-beta" && name != "x-codex-turn-metadata" && name != "session_id" {
			continue
		}
		for _, v := range values {
			dest.Add(key, v)
		}
	}
	return dest
}

func dialExecutionSocket(c *gin.Context, info *relaycommon.RelayInfo, attempt *common.WSAttempt) (*websocket.Conn, error) {
	failure := errors.New("upstream WebSocket unavailable")
	site := model.RequestSite(c.Request.Context())
	current, err := publication.Current()
	if site == nil || site.ID <= 0 || err != nil || info.ChannelMeta == nil || info.ChannelId <= 0 || info.OriginModelName == "" {
		return nil, failure
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%d/%d", domain.Current(), site.ID, info.UserId, info.TokenId)))
	early, group := requestplugin.AttemptGroups(c, info.UsingGroup)
	grant := SocketGrant{IngressGroup: early, SiteID: site.ID, ChannelID: info.ChannelId, Version: current.Version, RequestID: info.RequestId,
		Subject: hex.EncodeToString(sum[:]), Model: info.OriginModelName, Group: group, Header: socketHeaders(c.Request.Header)}
	var initial []byte
	switch info.RelayFormat {
	case types.RelayFormatOpenAIRealtime:
		grant.Realtime = true
		grant.Subprotocol = c.GetHeader("Sec-WebSocket-Protocol") != ""
	case types.RelayFormatOpenAIResponses:
		opening, _ := c.Get(SocketOpeningFrame)
		initial, _ = opening.([]byte)
		if len(initial) == 0 {
			return nil, failure
		}
		digest := sha256.Sum256(initial)
		grant.OpeningDigest = hex.EncodeToString(digest[:])
	default:
		return nil, failure
	}
	raw, err := common.Marshal(grant)
	if err != nil {
		return nil, failure
	}
	start := time.Now()
	ws, err := mesh.DialRelaySocket(c.Request.Context(), raw)
	if err != nil {
		attempt.Handshake(start, nil, false)
		return nil, failure
	}
	deadline := time.Now().Add(time.Minute)
	_ = ws.SetReadDeadline(deadline)
	_ = ws.SetWriteDeadline(deadline)
	ws.SetReadLimit(4096)
	// The relay can validate and prepare a large create without exposing
	// its contents in handshake headers. Nothing is sent upstream until
	// the site commits this create with the first message after readiness.
	if len(initial) > 0 {
		err = ws.WriteMessage(websocket.TextMessage, initial)
	}
	var ready SocketReady
	if err == nil {
		var data []byte
		_, data, err = ws.ReadMessage()
		if err == nil {
			err = common.Unmarshal(data, &ready)
		}
	}
	if err != nil || !ready.Ready {
		_ = ws.Close()
		attempt.Handshake(start, nil, false)
		if ready.Busy {
			c.Set("cpr_local_busy", true)
		}
		return nil, failure
	}
	_ = ws.SetReadDeadline(time.Time{})
	_ = ws.SetWriteDeadline(time.Time{})
	ws.SetReadLimit(128 << 20)
	attempt.Handshake(start, &http.Response{StatusCode: http.StatusSwitchingProtocols}, true)
	return ws, nil
}
