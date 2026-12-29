package openai

import (
	"fmt"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/tidwall/gjson"
)

func OpenaiRealtimeHandler(c *gin.Context, info *relaycommon.RelayInfo) (*types.NewAPIError, *dto.RealtimeUsage) {
	if info == nil || info.ClientWs == nil || info.TargetWs == nil {
		return types.NewError(fmt.Errorf("invalid websocket connection"), types.ErrorCodeBadResponse), nil
	}

	info.IsStream = true
	clientConn := info.ClientWs
	targetConn := info.TargetWs

	clientClosed := make(chan struct{})
	targetClosed := make(chan struct{})
	sendChan := make(chan []byte, 100)
	receiveChan := make(chan []byte, 100)
	errChan := make(chan error, 2)

	var usage realtimeUsageTracker

	// The request plugins answer the client and cancel upstream responses
	// from either reader, so each socket takes one writer at a time.
	var clientWriteMu, targetWriteMu sync.Mutex
	writeClient := func(message []byte) error {
		clientWriteMu.Lock()
		defer clientWriteMu.Unlock()
		return helper.WssString(c, clientConn, string(message))
	}
	writeTarget := func(message []byte) error {
		targetWriteMu.Lock()
		defer targetWriteMu.Unlock()
		return helper.WssString(c, targetConn, string(message))
	}
	plugins := requestplugin.NewRealtime(c, info, func(message []byte) {
		if err := writeClient(message); err != nil {
			select {
			case errChan <- fmt.Errorf("error writing to client: %v", err):
			default:
			}
		}
	}, func(message []byte) {
		if err := writeTarget(message); err != nil {
			select {
			case errChan <- fmt.Errorf("error writing to target: %v", err):
			default:
			}
		}
	})
	if plugins != nil {
		// The consume log reads what the plugins did once the session ends.
		defer plugins.Close(info)
	}

	gopool.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				errChan <- fmt.Errorf("panic in client reader: %v", r)
			}
		}()
		for {
			select {
			case <-c.Done():
				return
			default:
				_, message, err := clientConn.ReadMessage()
				if err != nil {
					if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
						errChan <- fmt.Errorf("error reading from client: %v", err)
					}
					close(clientClosed)
					return
				}

				realtimeEvent := &dto.RealtimeEvent{}
				err = common.Unmarshal(message, realtimeEvent)
				if err != nil {
					errChan <- fmt.Errorf("error unmarshalling message: %v", err)
					return
				}
				if plugins != nil {
					patched, dropped := plugins.ClientEvent(realtimeEvent.Type, message)
					if dropped {
						continue
					}
					if patched != nil {
						message, realtimeEvent = patched, &dto.RealtimeEvent{}
						if err = common.Unmarshal(message, realtimeEvent); err != nil {
							errChan <- fmt.Errorf("error unmarshalling message: %v", err)
							return
						}
					}
				}

				if realtimeEvent.Type == dto.RealtimeEventTypeSessionUpdate {
					if realtimeEvent.Session != nil {
						if realtimeEvent.Session.Tools != nil {
							info.RealtimeTools = realtimeEvent.Session.Tools
						}
					}
				}

				textToken, audioToken, err := service.CountTokenRealtime(info, *realtimeEvent, info.UpstreamModelName)
				if err != nil {
					errChan <- fmt.Errorf("error counting text token: %v", err)
					return
				}
				logger.LogInfo(c, common.LogText("type: %s, textToken: %d, audioToken: %d", realtimeEvent.Type, textToken, audioToken))
				if info.OrganizationPrice != nil {
					if err = usage.admit(c, info, message, textToken, audioToken, realtimeEvent.Type); err != nil {
						errChan <- err
						return
					}
				}
				usage.record(textToken, audioToken, true)

				err = writeTarget(message)
				if err != nil {
					errChan <- fmt.Errorf("error writing to target: %v", err)
					return
				}

				select {
				case sendChan <- message:
				default:
				}
			}
		}
	})

	gopool.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				errChan <- fmt.Errorf("panic in target reader: %v", r)
			}
		}()
		for {
			select {
			case <-c.Done():
				return
			default:
				_, message, err := targetConn.ReadMessage()
				if err != nil {
					if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
						errChan <- fmt.Errorf("error reading from target: %v", err)
					}
					close(targetClosed)
					return
				}
				info.SetFirstResponseTime()
				realtimeEvent := &dto.RealtimeEvent{}
				err = common.Unmarshal(message, realtimeEvent)
				if err != nil {
					errChan <- fmt.Errorf("error unmarshalling message: %v", err)
					return
				}

				blocked := service.ObserveRiskError(c, 0, message)
				// quota is what a response.done was charged.
				quota := 0
				if realtimeEvent.Type == dto.RealtimeEventTypeResponseDone {
					var realtimeUsage *dto.RealtimeUsage
					if realtimeEvent.Response != nil {
						realtimeUsage = realtimeEvent.Response.Usage
					}
					if realtimeUsage == nil {
						textToken, audioToken, err := service.CountTokenRealtime(info, *realtimeEvent, info.UpstreamModelName)
						if err != nil {
							errChan <- fmt.Errorf("error counting text token: %v", err)
							return
						}
						info.IsFirstRequest = false
						usage.record(textToken, audioToken, true)
					}
					quota, err = usage.chargeResponse(c, info, realtimeUsage, realtimeEvent.EventId)
					if err != nil {
						errChan <- fmt.Errorf("error consume usage: %w", err)
						return
					}
				} else if realtimeEvent.Type == dto.RealtimeEventTypeSessionUpdated || realtimeEvent.Type == dto.RealtimeEventTypeSessionCreated {
					realtimeSession := realtimeEvent.Session
					if realtimeSession != nil {
						// update audio format
						info.InputAudioFormat = common.GetStringIfEmpty(realtimeSession.InputAudioFormat, info.InputAudioFormat)
						info.OutputAudioFormat = common.GetStringIfEmpty(realtimeSession.OutputAudioFormat, info.OutputAudioFormat)
					}
				} else {
					textToken, audioToken, err := service.CountTokenRealtime(info, *realtimeEvent, info.UpstreamModelName)
					if err != nil {
						errChan <- fmt.Errorf("error counting text token: %v", err)
						return
					}
					logger.LogInfo(c, common.LogText("type: %s, textToken: %d, audioToken: %d", realtimeEvent.Type, textToken, audioToken))
					usage.record(textToken, audioToken, false)
				}

				message = service.RiskClientPayload(c, message)
				if plugins != nil {
					var responseUsage *dto.RealtimeUsage
					if realtimeEvent.Response != nil {
						responseUsage = realtimeEvent.Response.Usage
					}
					plugins.ServerEvent(realtimeEvent.Type, message, responseUsage, quota)
				} else if err = writeClient(message); err != nil {
					errChan <- fmt.Errorf("error writing to client: %v", err)
					return
				}

				if blocked {
					close(targetClosed)
					return
				}
				select {
				case receiveChan <- message:
				default:
				}
			}
		}
	})

	interrupted := false
	select {
	case <-clientClosed:
	case <-targetClosed:
	case err := <-errChan:
		interrupted = true
		//return service.OpenAIErrorWrapper(err, "realtime_error", http.StatusInternalServerError), nil
		logger.LogError(c, common.LogText("realtime error: %s", err.Error()))
	case <-c.Done():
		interrupted = true
	}
	return nil, usage.finish(c, info, interrupted)
}

// The client can disconnect while response.done is charging on the upstream
// reader. Finish must observe the outcome before it decides whether to retry.
type realtimeUsageTracker struct {
	mu      sync.Mutex
	closed  bool
	local   dto.RealtimeUsage
	total   dto.RealtimeUsage
	pending *dto.RealtimeUsage
}

func (u *realtimeUsageTracker) record(text, audio int, input bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return
	}
	u.local.TotalTokens += text + audio
	if input {
		u.local.InputTokens += text + audio
		u.local.InputTokenDetails.TextTokens += text
		u.local.InputTokenDetails.AudioTokens += audio
	} else {
		u.local.OutputTokens += text + audio
		u.local.OutputTokenDetails.TextTokens += text
		u.local.OutputTokenDetails.AudioTokens += audio
	}
}

func (u *realtimeUsageTracker) chargeResponse(c *gin.Context, info *relaycommon.RelayInfo, reported *dto.RealtimeUsage, eventID string) (int, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return 0, nil
	}
	if info.OrganizationPrice != nil {
		info.OrganizationRealtimeEventID = eventID
		if reported == nil || eventID == "" {
			info.RealtimeCommitUnknown = true
			_ = service.ReviewOrganizationBilling(info)
			return 0, fmt.Errorf("missing realtime usage receipt")
		}
	}
	if reported == nil {
		local := u.local
		reported = &local
	}
	u.local = dto.RealtimeUsage{}
	quota, err := preConsumeUsage(c, info, reported, &u.total)
	if err != nil && !info.RealtimeCommitUnknown {
		u.pending = reported
	}
	return quota, err
}

func (u *realtimeUsageTracker) finish(c *gin.Context, info *relaycommon.RelayInfo, interrupted bool) *dto.RealtimeUsage {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return &u.total
	}
	u.closed = true
	if info.OrganizationPrice != nil && (interrupted || u.pending != nil || u.local.TotalTokens != 0) {
		info.RealtimeCommitUnknown = true
		_ = service.ReviewOrganizationBilling(info)
	}
	if info.RealtimeCommitUnknown {
		return &u.total
	}
	if u.pending != nil {
		// The response is already included in total. Retry only its charge.
		_, _ = service.PreWssConsumeQuota(c, info, u.pending)
	}
	if u.local.TotalTokens != 0 && !info.RealtimeCommitUnknown {
		_, _ = preConsumeUsage(c, info, &u.local, &u.total)
	}
	return &u.total
}

func preConsumeUsage(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.RealtimeUsage, totalUsage *dto.RealtimeUsage) (int, error) {
	if usage == nil || totalUsage == nil {
		return 0, fmt.Errorf("invalid usage pointer")
	}

	totalUsage.TotalTokens += usage.TotalTokens
	totalUsage.InputTokens += usage.InputTokens
	totalUsage.OutputTokens += usage.OutputTokens
	totalUsage.InputTokenDetails.CachedTokens += usage.InputTokenDetails.CachedTokens
	totalUsage.InputTokenDetails.TextTokens += usage.InputTokenDetails.TextTokens
	totalUsage.InputTokenDetails.AudioTokens += usage.InputTokenDetails.AudioTokens
	totalUsage.OutputTokenDetails.TextTokens += usage.OutputTokenDetails.TextTokens
	totalUsage.OutputTokenDetails.AudioTokens += usage.OutputTokenDetails.AudioTokens
	// clear usage
	return service.PreWssConsumeQuota(ctx, info, usage)
}

// Recheck the locked route before forwarding every billable client event.
// Serialize the reservation with the response.done reader and finalizer.
func (u *realtimeUsageTracker) admit(c *gin.Context, info *relaycommon.RelayInfo, message []byte, text, audio int, kind string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed || text < 0 || audio < 0 || text > common.MaxQuota || audio > common.MaxQuota ||
		gjson.GetBytes(message, "model").Exists() || gjson.GetBytes(message, "session.model").Exists() || gjson.GetBytes(message, "response.model").Exists() {
		return fmt.Errorf("invalid realtime event")
	}
	if err := service.OrganizationRealtimeLimit(c, info, text+audio, kind == dto.RealtimeEventTypeResponseCreate); err != nil {
		return err
	}
	return service.AdmitOrganizationRealtimeEvent(c, info, text, audio)
}
