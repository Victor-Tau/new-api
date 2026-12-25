package middleware

import (
	"context"
	"errors"
	"math"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"golang.org/x/sync/semaphore"
)

const ChatOverloadCode types.ErrorCode = "overloaded_error"

type ChatAdmissionStats struct {
	ActiveStreams   int64 `json:"active_streams"`
	StreamRejected  int64 `json:"stream_rejected"`
	Active          int64 `json:"active"`
	Waiting         int64 `json:"waiting"`
	WaitMicros      int64 `json:"wait_us"`
	Rejected        int64 `json:"rejected"`
	TimedOut        int64 `json:"timed_out"`
	Canceled        int64 `json:"canceled"`
	UserRejected    int64 `json:"user_rejected"`
	ChannelRejected int64 `json:"channel_rejected"`
}

var chatRequests struct {
	activeStreams, streamRejected atomic.Int64
	active, waiting, waitMicros   atomic.Int64
	rejected, timedOut, canceled  atomic.Int64
	userRejected, channelRejected atomic.Int64
}

func GetChatAdmissionStats() ChatAdmissionStats {
	return ChatAdmissionStats{
		ActiveStreams:   chatRequests.activeStreams.Load(),
		StreamRejected:  chatRequests.streamRejected.Load(),
		Active:          chatRequests.active.Load(),
		Waiting:         chatRequests.waiting.Load(),
		WaitMicros:      chatRequests.waitMicros.Load(),
		Rejected:        chatRequests.rejected.Load(),
		TimedOut:        chatRequests.timedOut.Load(),
		Canceled:        chatRequests.canceled.Load(),
		UserRejected:    chatRequests.userRejected.Load(),
		ChannelRejected: chatRequests.channelRejected.Load(),
	}
}

func isChatRequest(c *gin.Context) bool {
	switch c.FullPath() {
	case "/v1/chat/completions", "/v1/completions", "/v1/messages":
		return c.Request.Method == http.MethodPost
	}
	return false
}

// Reject before billing without adding a database error log to an overloaded
// write path. Retry denials after an earlier attempt use normal relay cleanup.
func rejectChatRequest(c *gin.Context, userLimit bool) {
	status, code, key := http.StatusServiceUnavailable, string(ChatOverloadCode), i18n.MsgRelayBusy
	if userLimit {
		status, code, key = http.StatusTooManyRequests, "rate_limit_error", i18n.MsgRelayUserConcurrency
	}
	c.Header("Retry-After", "1")
	message := common.MessageWithRequestId(i18n.T(c, key), c.GetString(common.RequestIdKey))
	detail := gin.H{"message": message, "type": code}
	if c.FullPath() == "/v1/messages" {
		c.AbortWithStatusJSON(status, gin.H{"type": "error", "error": detail})
		return
	}
	detail["code"] = code
	c.AbortWithStatusJSON(status, gin.H{"error": detail})
}

// ChatAdmission bounds the number of handlers before auth, request body
// storage and pre-consumption. A slow settlement keeps its slot until it ends.
func ChatAdmission() gin.HandlerFunc {
	slots := semaphore.NewWeighted(int64(common.RelayMaxInFlight))
	queue := semaphore.NewWeighted(int64(common.RelayMaxWaiting))
	timeout := time.Duration(min(int64(common.RelayQueueTimeoutMS), math.MaxInt64/int64(time.Millisecond))) * time.Millisecond
	return func(c *gin.Context) {
		if !isChatRequest(c) {
			c.Next()
			return
		}
		ctx := c.Request.Context()
		if ctx.Err() != nil {
			chatRequests.canceled.Add(1)
			c.Abort()
			return
		}
		if !slots.TryAcquire(1) {
			if timeout <= 0 || !queue.TryAcquire(1) {
				chatRequests.rejected.Add(1)
				common.GetRelayTiming(c).Reject("queue_full")
				rejectChatRequest(c, false)
				return
			}
			start := time.Now()
			chatRequests.waiting.Add(1)
			wait, cancel := context.WithTimeout(ctx, timeout)
			err := slots.Acquire(wait, 1)
			cancel()
			queue.Release(1)
			chatRequests.waiting.Add(-1)
			chatRequests.waitMicros.Add(time.Since(start).Microseconds())
			common.GetRelayTiming(c).RecordQueue(start)
			if err != nil {
				if ctx.Err() != nil {
					chatRequests.canceled.Add(1)
					c.Abort()
					return
				}
				chatRequests.timedOut.Add(1)
				common.GetRelayTiming(c).Reject("queue_timeout")
				rejectChatRequest(c, false)
				return
			}
		}
		defer slots.Release(1)
		if ctx.Err() != nil {
			chatRequests.canceled.Add(1)
			c.Abort()
			return
		}
		chatRequests.active.Add(1)
		defer chatRequests.active.Add(-1)
		c.Next()
	}
}

// AdmitChatStream uses the validated streaming flag after ingress, before
// heartbeats and billing. Never queue again while holding a global slot.
func AdmitChatStream(c *gin.Context) (release func(), err *types.NewAPIError) {
	limit := int64(common.RelayMaxStreams)
	if limit <= 0 || !isChatRequest(c) {
		return nil, nil
	}
	for {
		active := chatRequests.activeStreams.Load()
		if active >= limit {
			chatRequests.streamRejected.Add(1)
			common.GetRelayTiming(c).Reject("stream_limit")
			c.Header("Retry-After", "1")
			return nil, types.NewOpenAIError(errors.New(i18n.T(c, i18n.MsgRelayBusy)), ChatOverloadCode, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
		}
		if chatRequests.activeStreams.CompareAndSwap(active, active+1) {
			return func() { chatRequests.activeStreams.Add(-1) }, nil
		}
	}
}

type chatLimits struct {
	mu                  sync.Mutex
	users, channels     map[int]int
	maxUser, maxChannel int
}

type chatChannelSlot struct {
	limits *chatLimits
	id     int
}

const chatChannelSlotKey = "chat_channel_slot"

func releaseChatSlot(counts map[int]int, id int) {
	if counts[id] <= 1 {
		delete(counts, id)
		return
	}
	counts[id]--
}

// ChatTargetAdmission checks both limits without a second wait after routing.
func ChatTargetAdmission() gin.HandlerFunc {
	l := &chatLimits{
		users:      make(map[int]int),
		channels:   make(map[int]int),
		maxUser:    common.RelayMaxInFlightPerUser,
		maxChannel: common.RelayMaxInFlightPerChannel,
	}
	return func(c *gin.Context) {
		if !isChatRequest(c) {
			c.Next()
			return
		}
		if c.Request.Context().Err() != nil {
			c.Abort()
			return
		}
		user, channel := c.GetInt("id"), c.GetInt("channel_id")
		l.mu.Lock()
		if l.maxUser > 0 && l.users[user] >= l.maxUser {
			l.mu.Unlock()
			chatRequests.userRejected.Add(1)
			common.GetRelayTiming(c).Reject("user_limit")
			rejectChatRequest(c, true)
			return
		}
		if l.maxChannel > 0 && l.channels[channel] >= l.maxChannel {
			l.mu.Unlock()
			chatRequests.channelRejected.Add(1)
			common.GetRelayTiming(c).Reject("channel_limit")
			rejectChatRequest(c, false)
			return
		}
		if l.maxUser > 0 {
			l.users[user]++
		}
		if l.maxChannel > 0 {
			l.channels[channel]++
		}
		l.mu.Unlock()
		slot := &chatChannelSlot{limits: l, id: channel}
		if l.maxChannel > 0 {
			c.Set(chatChannelSlotKey, slot)
		}
		defer func() {
			l.mu.Lock()
			if l.maxUser > 0 {
				releaseChatSlot(l.users, user)
			}
			if l.maxChannel > 0 {
				releaseChatSlot(l.channels, slot.id)
			}
			l.mu.Unlock()
		}()
		c.Next()
	}
}

// MoveChatChannelSlot switches an admitted retry without waiting while
// holding a reservation. A rejected move leaves the old slot for cleanup.
func MoveChatChannelSlot(c *gin.Context, channel int) *types.NewAPIError {
	value, ok := c.Get(chatChannelSlotKey)
	if !ok {
		return nil
	}
	slot := value.(*chatChannelSlot)
	if slot.id == channel {
		return nil
	}
	l := slot.limits
	l.mu.Lock()
	if l.channels[channel] >= l.maxChannel {
		l.mu.Unlock()
		chatRequests.channelRejected.Add(1)
		common.GetRelayTiming(c).Reject("channel_limit")
		c.Header("Retry-After", "1")
		return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayBusy)), ChatOverloadCode, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	releaseChatSlot(l.channels, slot.id)
	l.channels[channel]++
	slot.id = channel
	l.mu.Unlock()
	return nil
}
