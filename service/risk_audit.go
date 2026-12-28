package service

import (
	"bytes"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const riskStopRetry = "risk.stop_retry"
const riskRecorded = "risk.recorded_match"

type riskMatch struct {
	channel, rule int
}

// ObserveRiskError is only called with upstream data. Never search user text,
// model output, local error messages or rewritten HTTP status codes for a rule.
func ObserveRiskError(c *gin.Context, status int, data []byte) bool {
	if !model.RiskRulesEnabled() || c == nil {
		return false
	}
	code, status := upstreamRiskCode(status, data)
	if code == "" || c.GetInt("id") <= 0 || c.GetBool("cpr_manual_test") {
		return false
	}
	if c.GetBool(riskStopRetry) {
		return true
	}
	channel := c.GetInt("channel_id")
	rule, ok := model.MatchRiskRule(channel, status, code)
	if !ok {
		return false
	}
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

func upstreamRiskCode(status int, data []byte) (string, int) {
	// Avoid parsing ordinary token deltas. Escaped JSON keys must still work.
	failedHTTP := status >= 400 && status <= 599
	if !failedHTTP && !bytes.Contains(data, []byte(`"error"`)) && !bytes.Contains(data, []byte(`"response.failed"`)) && !bytes.Contains(data, []byte(`"response.error"`)) && !bytes.Contains(data, []byte(`\u`)) {
		return "", status
	}
	if !ojson.ValidBytes(data) {
		return "", status
	}
	get := func(path string) ojson.Result { return ojson.GetBytesNoCopy(data, path) }
	kind := get("type").String()
	isErrorEvent := kind == "error" || kind == "response.failed" || kind == "response.error"
	if !failedHTTP {
		if !isErrorEvent && !get("error").IsObject() && !get("response.error").IsObject() {
			return "", status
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
				return code, status
			}
		}
	}
	return "", status
}
