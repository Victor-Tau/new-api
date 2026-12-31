package router

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/controller"
	"github.com/gin-gonic/gin"
)

// The Gemini wildcard also matches long-running video jobs. Reject these
// before authorization, channel selection and the generateContent fallback.
func rejectUnsupportedModelAction(c *gin.Context) {
	path := c.Request.URL.Path
	if c.Request.Method == http.MethodPost && (strings.HasPrefix(path, "/v1/models/") || strings.HasPrefix(path, "/v1beta/models/")) &&
		(strings.HasSuffix(path, ":countTokens") || strings.HasSuffix(path, ":predictLongRunning") || strings.HasSuffix(path, ":fetchPredictOperation")) {
		controller.RelayNotFound(c)
		c.Abort()
	}
}
