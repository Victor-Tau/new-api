package sharedrelay

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// A site owns the downstream socket, authorization and billing for each turn.
// The private socket owns one approved upstream connection. It can never be
// used as a general-purpose dialer or to forward client authentication.
type socketSession struct {
	grant      relaychannel.SocketGrant
	server     *server
	peer       string
	running    bool
	row        *model.Channel
	upstream   *websocket.Conn
	client     *websocket.Conn
	keyIndex   int
	key        string
	generation string
	transfer   *cprtransfer.WSConnection
	create     *cprtransfer.WSCreate
	opening    []byte
	target     string
	headers    map[string]any
}

func (host *server) registerWebSockets(ctx context.Context, mux *http.ServeMux) {
	mux.HandleFunc("GET "+mesh.RelaySocketPath, func(w http.ResponseWriter, r *http.Request) {
		peer := mesh.Peer(r.Context())
		var grant relaychannel.SocketGrant
		if peer != domain.Retail && peer != domain.Enterprise || common.DecodeStrictJSON(r.Body, &grant) != nil || !validSocketGrant(grant) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		s := &socketSession{grant: grant, server: host, peer: peer}
		row, err := s.authorize(grant.Model)
		if err != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		s.row = row
		upgrader := websocket.Upgrader{HandshakeTimeout: 10 * time.Second}
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		s.client = ws
		defer ws.Close()
		cancel := context.AfterFunc(ctx, func() { _ = ws.Close() })
		defer cancel()
		s.serve(r.Context())
	})
}

func validSocketGrant(g relaychannel.SocketGrant) bool {
	subject, e := hex.DecodeString(g.Subject)
	if e != nil || len(subject) != 32 || g.ChannelID <= 0 || g.Version <= 0 || g.SiteID <= 0 || g.RequestID == "" || len(g.RequestID) > 64 || g.Model == "" || len(g.Model) > 255 {
		return false
	}
	if g.Realtime {
		return g.OpeningDigest == ""
	}
	b, err := hex.DecodeString(g.OpeningDigest)
	return err == nil && len(b) == 32 && !g.Subprotocol
}

func (s *socketSession) authorize(name string) (*model.Channel, error) {
	return s.check(name, false)
}

// Admission is per dial or active turn. The caller must finish every
// admitted turn, including conversion errors and abrupt disconnects.
func (s *socketSession) check(name string, start bool) (*model.Channel, error) {
	snapshot, err := s.server.current()
	if err != nil || snapshot == nil || snapshot.Target != domain.Relay {
		return nil, errInvalid
	}
	candidate := Candidate{Domain: s.peer, SiteID: s.grant.SiteID, ChannelID: s.grant.ChannelID, Model: name, PolicyVersion: s.grant.Version}
	row, err := executionChannel(snapshot, candidate)
	if err != nil || !row.AllowsRequest(dto.RequestTypeWebSocket, s.grant.Header.Get("User-Agent")) {
		return nil, errInvalid
	}
	if s.grant.Realtime {
		kind, _ := common.ChannelType2APIType(row.Type)
		if kind != constant.APITypeOpenAI && kind != constant.APITypeNewAPI && kind != constant.APITypeSub2API {
			return nil, errInvalid
		}
	} else {
		filters := []appdto.ChannelFilter{{Kind: appdto.FilterResponsesWebSocket}, {Kind: appdto.FilterRequestPath, RequestPath: "/v1/responses"}}
		if ok, _ := model.ChannelSatisfiesFilters(row, name, filters); !ok {
			return nil, errInvalid
		}
	}
	if s.key != "" {
		keys := row.GetKeys()
		status := row.ChannelInfo.MultiKeyStatusList[s.keyIndex]
		if s.keyIndex < 0 || s.keyIndex >= len(keys) || keys[s.keyIndex] != s.key || status != 0 && status != common.ChannelStatusEnabled {
			return nil, errInvalid
		}
	}
	if s.generation != "" {
		p, err := row.CPRProfile()
		if err != nil || p.Generation != s.generation {
			return nil, errInvalid
		}
	}
	op := "recheck"
	if start {
		if s.running {
			return nil, errInvalid
		}
		op = "socket"
	}
	permit := Plan{Candidate: candidate, ExpiresAt: snapshot.ExpiresAt}
	if _, code := s.server.admission.apply(op, permit, s.server.now().Unix(), snapshot.Version); code != 200 {
		return nil, errInvalid
	}
	if start {
		s.running = true
	}
	return row, nil
}

func (s *socketSession) prepare(ctx context.Context, name string, body []byte) (*gin.Context, relaychannel.Adaptor, *relaycommon.RelayInfo, []byte, error) {
	// Pin conversion to the granted release for this turn only. An idle
	// socket must never hold up a publication.
	release := publication.HoldTurn()
	defer release()
	if _, err := s.authorize(name); err != nil {
		return nil, nil, nil, nil, errInvalid
	}
	c := gin.CreateTestContextOnly(&responseWriter{header: make(http.Header), send: func(frame) {}}, gin.New())
	path, method := "/v1/responses", http.MethodPost
	if s.grant.Realtime {
		path, method = "/v1/realtime", http.MethodGet
	}
	c.Request, _ = http.NewRequestWithContext(ctx, method, path, nil)
	c.Request.Header = protocolHeaders(s.grant.Header)
	if s.grant.Subprotocol {
		c.Request.Header.Set("Sec-WebSocket-Protocol", "realtime")
	}
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, s.grant.RequestID)
	common.StartRelayTiming(c)
	common.GetRelayTiming(c).StartWebSocket()
	common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
	common.SetContextKey(c, constant.ContextKeyUsingGroup, s.grant.Group)
	common.SetContextKey(c, constant.ContextKeyTokenKey, s.grant.Subject)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, name)
	service.CaptureClientRequest(c, dto.RequestTypeWebSocket)
	row := *s.row
	if s.key != "" {
		// Subsequent turns must reuse exactly the credential that opened
		// the socket. Do not advance the channel's polling cursor again.
		row.Key = s.key
		row.Keys = nil
		row.ChannelInfo = model.ChannelInfo{}
	}
	if err := middleware.SetupExecutionChannel(c, &row, name); err != nil {
		return nil, nil, nil, nil, errInvalid
	}
	if s.key == "" {
		s.key = common.GetContextKeyString(c, constant.ContextKeyChannelKey)
		s.keyIndex = common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex)
	} else {
		common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, s.row.ChannelInfo.IsMultiKey)
		common.SetContextKey(c, constant.ContextKeyChannelMultiKeyIndex, s.keyIndex)
	}
	if s.grant.Realtime {
		info := relaycommon.GenRelayInfoWs(c, nil)
		info.InitChannelMeta(c)
		if err := helper.ModelMappedHelper(c, info, nil); err != nil {
			return nil, nil, nil, nil, errInvalid
		}
		info.RequestURLPath = "/v1/realtime?model=" + url.QueryEscape(info.UpstreamModelName)
		adaptor := relay.GetAdaptor(info.ApiType)
		if adaptor == nil {
			return nil, nil, nil, nil, errInvalid
		}
		adaptor.Init(info)
		return c, adaptor, info, nil, nil
	}
	requestplugin.ResumeAttempt(c, name, s.grant.IngressGroup)
	a, info, event, err := relay.PrepareSocketCreate(c, body, name)
	return c, a, info, event, err
}

func (s *socketSession) serve(ctx context.Context) {
	ws := s.client
	limit := constant.MaxRequestBodyMB
	if limit <= 0 {
		limit = 128
	}
	ws.SetReadLimit(int64(limit) << 20)
	_ = ws.SetReadDeadline(time.Now().Add(30 * time.Second))
	var initial []byte
	if !s.grant.Realtime {
		kind, data, err := ws.ReadMessage()
		if err != nil || kind != websocket.TextMessage || Digest(data) != s.grant.OpeningDigest {
			return
		}
		initial = data
	}
	if _, err := s.check(s.grant.Model, true); err != nil {
		return
	}
	defer s.finish(false)
	c, adaptor, info, opening, err := s.prepare(ctx, s.grant.Model, initial)
	if err != nil {
		return
	}
	s.opening = opening
	s.headers = relaycommon.GetEffectiveHeaderOverride(info)
	if !s.grant.Realtime {
		s.target, err = adaptor.GetRequestURL(info)
		if err != nil {
			return
		}
	}
	attempt := common.GetRelayTiming(c).BeginWSAttempt(info.ChannelId, 1, false, "")
	if s.row.Type == constant.ChannelTypeCPR {
		var metadata struct {
			Previous string `json:"previous_response_id"`
		}
		if common.Unmarshal(opening, &metadata) != nil {
			return
		}
		if attempt != nil {
			attempt.PreviousResponseIDPresent = new(metadata.Previous != "")
		}
		c.Set("relay_recheck_ws", func() (*model.Channel, error) { return s.authorize(s.grant.Model) })
	}
	if _, err = s.authorize(s.grant.Model); err != nil {
		return
	}
	target, err := relaychannel.DialWebSocket(adaptor, c, info, attempt)
	if err != nil {
		_ = sendSocketReady(ws, relaychannel.SocketReady{Busy: c.GetBool("cpr_local_busy")})
		return
	}
	defer target.Close()
	s.upstream = target
	s.generation = c.GetString("cpr_ws_generation")
	if c.GetString("cpr_ws_epoch") != "" {
		value, _ := c.Get("cpr_ws_connection")
		s.transfer, _ = value.(*cprtransfer.WSConnection)
		if s.transfer == nil {
			return
		}
	}
	s.finish(false) // The site may wait before committing, or remain idle.
	if sendSocketReady(ws, relaychannel.SocketReady{Ready: true}) != nil {
		return
	}
	if !s.grant.Realtime {
		kind, msg, err := ws.ReadMessage()
		if err != nil || kind != websocket.BinaryMessage || !bytes.Equal(msg, []byte("commit")) {
			return
		}
		if _, err := s.check(s.grant.Model, true); err != nil {
			return
		}
		if err := s.sendCreate(ctx, s.opening); err != nil {
			return
		}
		s.opening = nil
	}
	_ = ws.SetReadDeadline(time.Time{})
	target.SetReadLimit(128 << 20)
	s.forward(ctx)
}

func sendSocketReady(ws *websocket.Conn, ready relaychannel.SocketReady) error {
	data, err := common.Marshal(ready)
	if err != nil {
		return err
	}
	return writeSocket(ws, websocket.TextMessage, data)
}

func writeSocket(ws *websocket.Conn, kind int, data []byte) error {
	if err := ws.SetWriteDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return err
	}
	return ws.WriteMessage(kind, data)
}

func (s *socketSession) finish(ok bool) {
	if s.create != nil {
		s.create.Finish(ok, 0)
		s.create = nil
	}
	if s.running {
		s.server.release(s.peer, s.grant.SiteID)
		s.running = false
	}
}

func (s *socketSession) sendCreate(ctx context.Context, data []byte) error {
	if s.transfer == nil {
		return writeSocket(s.upstream, websocket.TextMessage, data)
	}
	if s.create != nil {
		return errInvalid
	}
	create, compressed, err := s.transfer.PrepareWS(ctx, data)
	if err != nil {
		return err
	}
	s.create = create
	if err = writeSocket(s.upstream, websocket.BinaryMessage, compressed); err != nil {
		s.finish(false)
	}
	return err
}

type socketFrame struct {
	kind int
	data []byte
}

func readSocket(ctx context.Context, ws *websocket.Conn, frames chan<- socketFrame) {
	defer close(frames)
	for {
		kind, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		select {
		case frames <- socketFrame{kind, data}:
		case <-ctx.Done():
			return
		}
	}
}

// One writer per connection. Private CPR acknowledgement frames are consumed
// on this side only. Neither control messages nor unverified binary payloads
// can bypass Responses conversion on the site-to-relay link.
func (s *socketSession) forward(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	up, down := make(chan socketFrame), make(chan socketFrame)
	if s.transfer != nil {
		s.upstream.SetPongHandler(func(raw string) error {
			if !strings.HasPrefix(raw, "CPA1") && !strings.HasPrefix(raw, "CPM1") {
				return nil
			}
			select {
			case up <- socketFrame{websocket.PongMessage, []byte(raw)}:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}
	go readSocket(ctx, s.upstream, up)
	go readSocket(ctx, s.client, down)
	check := time.NewTicker(5 * time.Second)
	defer check.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-check.C:
			if _, err := s.authorize(s.grant.Model); err != nil {
				return
			}
		case msg, ok := <-down:
			if !ok || s.fromSite(ctx, msg) != nil {
				return
			}
		case msg, ok := <-up:
			if !ok || s.fromUpstream(ctx, msg) != nil {
				return
			}
		}
	}
}

func (s *socketSession) fromSite(ctx context.Context, msg socketFrame) error {
	if s.grant.Realtime {
		// Audio and control messages can arrive throughout a turn.
		// A standalone frame holds capacity only for its own write.
		start := !s.running
		if _, err := s.check(s.grant.Model, start); err != nil {
			return errInvalid
		}
		var event struct{ Type string }
		if start && (msg.kind != websocket.TextMessage || common.Unmarshal(msg.data, &event) != nil || event.Type != "response.create") {
			defer s.finish(false)
		}
		return writeSocket(s.upstream, msg.kind, msg.data)
	}
	var ev struct {
		Type  string `json:"type"`
		Model string `json:"model"`
	}
	if msg.kind != websocket.TextMessage || common.Unmarshal(msg.data, &ev) != nil {
		return errInvalid
	}
	switch ev.Type {
	case "response.cancel", "response.interrupt":
		if _, err := s.authorize(s.grant.Model); err != nil {
			return errInvalid
		}
		return writeSocket(s.upstream, msg.kind, msg.data)
	case "response.create":
		if _, err := s.check(ev.Model, true); err != nil {
			return errInvalid
		}
		_, a, info, body, err := s.prepare(ctx, ev.Model, msg.data)
		if err != nil {
			return errInvalid
		}
		target, err := a.GetRequestURL(info)
		if err != nil || target != s.target || !reflect.DeepEqual(relaycommon.GetEffectiveHeaderOverride(info), s.headers) {
			return errInvalid
		}
		return s.sendCreate(ctx, body)
	}
	return errInvalid
}

func (s *socketSession) fromUpstream(ctx context.Context, msg socketFrame) error {
	if msg.kind == websocket.PongMessage {
		if s.create == nil {
			return cprtransfer.ErrProtocol
		}
		frame, err := s.create.Receipt(ctx, msg.data)
		if err != nil || frame == nil {
			return err
		}
		return writeSocket(s.upstream, websocket.BinaryMessage, frame)
	}
	if s.running {
		var ev struct {
			Type string `json:"type"`
		}
		if err := common.Unmarshal(msg.data, &ev); err != nil {
			if s.create != nil {
				return errors.New("invalid CPR socket event")
			}
			return writeSocket(s.client, msg.kind, msg.data)
		}
		switch ev.Type {
		case "response.completed", "response.done":
			s.finish(true)
		case "response.failed", "response.cancelled", "response.incomplete", "error":
			s.finish(false)
		}
	}
	return writeSocket(s.client, msg.kind, msg.data)
}
