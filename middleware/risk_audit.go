package middleware

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

// Check after authenticating the user, before selecting a channel, charging
// or forwarding. Responses WS re-enters TokenAuth on every response.create.
func checkRiskSession(c *gin.Context) bool {
	if !model.RiskBlocksActive(c.GetInt("id")) {
		return true
	}
	if common.InvalidInboundSessionID(c) {
		abortRelayWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgRiskInvalidSession), "invalid_inbound_session")
		return false
	}
	blocked, message, err := model.RiskSessionBlock(c.Request.Context(), c.GetInt("id"), common.InboundSessionID(c))
	if err != nil {
		abortRelayWithOpenAiMessage(c, http.StatusServiceUnavailable, i18n.T(c, i18n.MsgDatabaseError), "risk_check_failed")
		return false
	}
	if blocked {
		if message == "" {
			message = i18n.T(c, i18n.MsgRiskSessionBlocked)
		}
		abortRelayWithOpenAiMessage(c, http.StatusForbidden, message, "session_blocked")
		return false
	}
	return true
}
