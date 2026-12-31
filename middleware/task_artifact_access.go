package middleware

import (
	"strings"

	"github.com/gin-gonic/gin"
)

// Old signed links may still be requested. Strip their access tokens
// before the request logger sees even a 404.
func redactTaskArtifactAccessQuery() gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		isArtifactContent := strings.HasPrefix(path, "/v1/tasks/") &&
			strings.Contains(path, "/artifacts/") &&
			strings.HasSuffix(path, "/content")
		isLegacyVideoContent := strings.HasPrefix(path, "/v1/videos/") &&
			strings.HasSuffix(path, "/content")
		if !isArtifactContent && !isLegacyVideoContent {
			c.Next()
			return
		}

		query := c.Request.URL.Query()
		query.Del("access")
		c.Request.URL.RawQuery = query.Encode()
		c.Request.RequestURI = c.Request.URL.RequestURI()
		c.Next()
	}
}
