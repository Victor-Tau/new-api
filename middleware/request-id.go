package middleware

import (
	"context"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

func RequestId() func(c *gin.Context) {
	return func(c *gin.Context) {
		if path := c.FullPath(); c.Request.Method == http.MethodPost &&
			(strings.HasPrefix(path, "/v1/") || strings.HasPrefix(path, "/v1beta/") || strings.HasPrefix(path, "/pg/")) {
			common.StartRelayTiming(c)
		}
		id := common.NewRequestId()
		c.Set(common.RequestIdKey, id)
		common.CaptureInboundSessionID(c)
		ctx := context.WithValue(c.Request.Context(), common.RequestIdKey, id)
		c.Request = c.Request.WithContext(ctx)
		c.Header(common.RequestIdKey, id)
		c.Next()
	}
}
