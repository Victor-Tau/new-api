package middleware

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const RouteTagKey = "route_tag"
const RelayStreamOutcomeKey = "relay_stream_outcome"

func RouteTag(tag string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(RouteTagKey, tag)
		c.Next()
	}
}

// SetUpPublicLogger records the route template only. Query parameters,
// raw path segments, cookies and request bodies may contain credentials.
func SetUpPublicLogger(server *gin.Engine) {
	server.Use(func(c *gin.Context) {
		route := c.FullPath()
		if route == "" {
			route = "-"
		}
		c.Set("public_route_template", route)
	})
	SetUpLogger(server)
}

func SetUpLogger(server *gin.Engine) {
	server.Use(redactTaskArtifactAccessQuery())
	server.Use(gin.LoggerWithConfig(gin.LoggerConfig{
		Output: common.LogWriter,
		Formatter: func(param gin.LogFormatterParams) string {
			var requestID string
			if param.Keys != nil {
				requestID, _ = param.Keys[common.RequestIdKey].(string)
			}
			tag, _ := param.Keys[RouteTagKey].(string)
			if tag == "" {
				tag = "web"
			}
			path := param.Path
			// OAuth callbacks carry one-time codes and state in the query string.
			// Redact the log value only; the handler still needs the original query.
			if route, public := param.Keys["public_route_template"].(string); public {
				path = route
			} else if strings.HasPrefix(path, "/api/oauth/") || strings.HasPrefix(path, "/oauth/") {
				path, _, _ = strings.Cut(path, "?")
			} else if param.Request.URL.RawQuery != "" {
				query := param.Request.URL.Query().Encode()
				path = param.Request.URL.EscapedPath() + relaycommon.SanitizeURLForLog("?"+query)
			} else {
				// param.Path keeps the query the request arrived with, including a
				// credential a handler took out of it, as the Gemini API routes do
				// with ?key=.
				path = param.Request.URL.Path
			}
			line := fmt.Sprintf("[GIN] %s | %s | %s | %3d | %13v | %15s | %7s %s\n",
				param.TimeStamp.Format("2006/01/02 - 15:04:05"),
				tag,
				requestID,
				param.StatusCode,
				param.Latency,
				param.ClientIP,
				param.Method,
				path,
			)
			timing, _ := param.Keys[common.RelayTimingKey].(*common.RelayTiming)
			if timing == nil {
				return line
			}
			// Keep the existing access line parseable. This completion record
			// also covers admission failures that deliberately skip DB logs.
			outcome, ok := param.Keys[RelayStreamOutcomeKey].(relaycommon.StreamOutcome)
			if !ok {
				status, _ := param.Keys[string(constant.ContextKeyResponseStreamStatus)].(*relaycommon.StreamStatus)
				outcome = status.OutcomeSnapshot()
			}
			summary := struct {
				RequestID      string                      `json:"request_id"`
				HTTPStatus     int                         `json:"http_status"`
				GatewayTotalMS float64                     `json:"gateway_total_ms"`
				ResponseBytes  int                         `json:"response_bytes"`
				Attempts       int                         `json:"attempt_count"`
				UpstreamStatus int                         `json:"upstream_status,omitempty"`
				Rejection      string                      `json:"rejection,omitempty"`
				EndReason      relaycommon.StreamEndReason `json:"end_reason,omitempty"`
				Response       relaycommon.ResponseOutcome `json:"response_status,omitempty"`
			}{
				RequestID: requestID, HTTPStatus: param.StatusCode,
				GatewayTotalMS: timing.GatewayTotalMS(param.TimeStamp),
				ResponseBytes:  max(0, param.BodySize), Attempts: timing.AttemptCount,
				Rejection: timing.Rejection, EndReason: outcome.EndReason, Response: outcome.Response,
			}
			if len(timing.Attempts) != 0 {
				summary.UpstreamStatus = timing.Attempts[len(timing.Attempts)-1].Status
			}
			if data, err := common.Marshal(summary); err == nil {
				line += "[RELAY] " + string(data) + "\n"
			}
			return line
		},
	}))
}

// PublicRejections records paths rejected before site dispatch (including
// shutdown). A dedicated handler only handles these responses, so streaming
// and upgraded connections keep the original ResponseWriter.
func PublicRejections() (*gin.Engine, error) {
	engine := gin.New()
	proxies, _, err := common.ResolveTrustedProxies(os.Getenv("TRUSTED_PROXIES"))
	if err != nil {
		return nil, err
	}
	if err = common.ConfigureTrustedProxies(engine, proxies); err != nil {
		return nil, err
	}
	engine.NoRoute(RequestId(), func(c *gin.Context) {
		status, _ := c.Request.Context().Value(rejectedStatus{}).(int)
		fmt.Fprintf(common.LogWriter, "[GIN] %s | entry | %s | %3d | - | %15s | %7s -\n",
			time.Now().Format("2006/01/02 - 15:04:05"), c.GetString(common.RequestIdKey), status, c.ClientIP(), c.Request.Method)
		c.AbortWithStatus(status)
	})
	return engine, nil
}

type rejectedStatus struct{}

func RejectPublicRequest(engine *gin.Engine, w http.ResponseWriter, r *http.Request, status int) {
	if engine == nil {
		w.WriteHeader(status)
		return
	}
	engine.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), rejectedStatus{}, status)))
}
