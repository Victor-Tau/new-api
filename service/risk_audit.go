package service

import (
	"bytes"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const riskStopRetry = "risk.stop_retry"
const riskRecorded = "risk.recorded_match"
const riskReply = "risk.user_message"

type riskMatch struct {
	channel, rule int
}

type riskMessage struct {
	code, text string
	status     int
}

// ObserveRiskError is only called with upstream data. Never search user text,
// model output, local error messages or rewritten HTTP status codes for a rule.
func ObserveRiskError(c *gin.Context, status int, data []byte) bool {
	if !model.RiskRulesEnabled() || c == nil {
		return false
	}
	code, status, isError := upstreamRiskCode(status, data)
	if !isError || c.GetInt("id") <= 0 || c.GetBool("cpr_manual_test") {
		return false
	}
	if c.GetBool(riskStopRetry) {
		return true
	}
	channel := c.GetInt("channel_id")
	rule, ok := model.MatchRiskRule(channel, status, code)
	if !ok {
		// A stream may contain another error, even one without a code.
		ResetRiskReply(c)
		return false
	}
	c.Set(riskReply, riskMessage{code: code, text: rule.UserMessage, status: rule.StatusCode})
	// A stream may repeat one error in several envelopes. An earlier
	// audit-only match must never hide a subsequent block on this channel.
	match := riskMatch{channel, rule.ID}
	if previous, _ := c.Get(riskRecorded); previous == match {
		return false
	}
	block := rule.Action == model.RiskBlock
	if block {
		c.Set(riskStopRetry, true)
	}
	event := model.RiskEvent{
		UserID: c.GetInt("id"), ChannelID: channel, RequestID: c.GetString(common.RequestIdKey),
		InboundSessionID: common.InboundSessionID(c), StatusCode: status, ErrorCode: code,
	}
	if err := model.RecordRiskEvent(rule, event); err != nil {
		common.SysError(common.LogText("Failed to persist upstream risk event for request %s, rule %d", event.RequestID, rule.ID))
	} else {
		c.Set(riskRecorded, match)
	}
	return block
}

// An audit-only match can be retried, even on the same channel. Its
// presentation must not carry over to an unrelated failure on the next try.
func ResetRiskReply(c *gin.Context) {
	if _, ok := c.Get(riskReply); ok {
		c.Set(riskReply, nil)
	}
}

func clientRiskMessage(c *gin.Context) riskMessage {
	if c == nil {
		return riskMessage{}
	}
	value, _ := c.Get(riskReply)
	reply, _ := value.(riskMessage)
	return reply
}

// Change only the client-facing copy. Keep the original upstream error for
// retries, fee classification, accounting, channel health and error logs.
func RiskClientError(c *gin.Context, failure *types.NewAPIError) *types.NewAPIError {
	reply := clientRiskMessage(c)
	if failure == nil || reply.text == "" {
		return failure
	}
	out := *failure
	out.SetMessage(reply.text)
	out.Metadata = nil
	switch detail := out.RelayError.(type) {
	case types.OpenAIError:
		detail.Message, detail.Metadata = reply.text, nil
		out.RelayError = detail
	case types.ClaudeError:
		detail.Message = reply.text
		out.RelayError = detail
	}
	return &out
}

// Rewrite only error envelopes, never model output, usage, or control frames.
func RiskClientPayload(c *gin.Context, data []byte) []byte {
	if !model.RiskRulesEnabled() {
		return data
	}
	reply := clientRiskMessage(c)
	if reply.text == "" {
		return data
	}
	return replaceRiskMessage(data, reply)
}

func RiskClientEvent(c *gin.Context, data string) string {
	if !model.RiskRulesEnabled() {
		return data
	}
	reply := clientRiskMessage(c)
	if reply.text == "" {
		return data
	}
	return string(replaceRiskMessage(common.StringToByteSlice(data), reply))
}

func replaceRiskMessage(data []byte, reply riskMessage) []byte {
	if code, status, _ := upstreamRiskCode(0, data); code != reply.code || reply.status != 0 && status != reply.status {
		return data
	}
	path := "message"
	if ojson.GetBytesNoCopy(data, "response.error").IsObject() {
		path = "response.error.message"
	} else if ojson.GetBytesNoCopy(data, "error").IsObject() {
		path = "error.message"
	}
	updated, err := ojson.SetBytes(data, path, reply.text)
	if err != nil {
		return data
	}
	return updated
}

func upstreamRiskCode(status int, data []byte) (code string, effectiveStatus int, isError bool) {
	// Avoid parsing ordinary token deltas. Escaped JSON keys must still work.
	failedHTTP := status >= 400 && status <= 599
	if !failedHTTP && !bytes.Contains(data, []byte(`"error"`)) && !bytes.Contains(data, []byte(`"response.failed"`)) && !bytes.Contains(data, []byte(`"response.error"`)) && !bytes.Contains(data, []byte(`\u`)) {
		return "", status, false
	}
	if !ojson.ValidBytes(data) {
		return "", status, false
	}
	get := func(path string) ojson.Result { return ojson.GetBytesNoCopy(data, path) }
	kind := get("type").String()
	isErrorEvent := kind == "error" || kind == "response.failed" || kind == "response.error"
	if !failedHTTP {
		if !isErrorEvent && !get("error").IsObject() && !get("response.error").IsObject() {
			return "", status, false
		}
		for _, key := range []string{"status", "status_code", "error.status", "error.status_code", "response.error.status_code"} {
			if n := get(key).Int(); n >= 400 && n <= 599 {
				status = int(n)
				break
			}
		}
	}
	for _, path := range []string{"error.code", "response.error.code", "code", "error.type", "response.error.type", "error"} {
		v := get(path)
		if v.Type == ojson.String || v.Type == ojson.Number {
			if code := strings.TrimSpace(v.String()); code != "" {
				return code, status, true
			}
		}
	}
	return "", status, true
}
