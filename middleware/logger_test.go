package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetUpLoggerMasksQueryCredentials(t *testing.T) {
	previousMode, previousWriter := gin.Mode(), gin.DefaultWriter
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() {
		gin.SetMode(previousMode)
		gin.DefaultWriter = previousWriter
	})

	for _, tc := range []struct{ target, loggedPath string }{
		{"/v1/models?%6bey=first&key=second&API-Key=third&session_token=fourth&alt=sse",
			"/v1/models?API-Key=%2A%2A%2Amasked%2A%2A%2A&alt=sse&key=%2A%2A%2Amasked%2A%2A%2A&session_token=%2A%2A%2Amasked%2A%2A%2A"},
		{"/v1/models%23test%25?key=#secret&alt=#sse",
			"/v1/models%23test%25?alt=%23sse&key=%2A%2A%2Amasked%2A%2A%2A"},
		{"//v1%2Fmodels?key=secret", "//v1%2Fmodels?key=%2A%2A%2Amasked%2A%2A%2A"},
		{"/v1/models?key=bad%ZZ&%ZZ=bad&token=bad;other=true&alt=sse", "/v1/models?alt=sse"},
		{"/v1/models?key=bad%ZZ", "/v1/models?"},
		{"/v1/models?alt=sse&api-version=2024-02-01", "/v1/models?alt=sse&api-version=2024-02-01"},
		{"/api/verification?turnstile=private-code", "/api/verification?turnstile=%2A%2A%2Amasked%2A%2A%2A"},
		{"/v1/models", "/v1/models"},
		{"/%61pi/oauth/test?code=secret&state=secret", "/api/oauth/test"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			var output bytes.Buffer
			gin.DefaultWriter = &output
			router := gin.New()
			SetUpLogger(router)
			request := httptest.NewRequest(http.MethodGet, tc.target, nil)
			originalURL := *request.URL
			router.NoRoute(func(c *gin.Context) {
				assert.Equal(t, originalURL, *c.Request.URL)
				assert.Equal(t, tc.target, c.Request.RequestURI)
				c.Status(http.StatusUnauthorized)
			})
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)

			require.Equal(t, http.StatusUnauthorized, response.Code)
			_, loggedPath, found := strings.Cut(strings.TrimSuffix(output.String(), "\n"), "GET ")
			require.True(t, found)
			assert.Equal(t, tc.loggedPath, loggedPath)
			assert.Equal(t, originalURL, *request.URL)
			assert.Equal(t, tc.target, request.RequestURI)
		})
	}
}

func TestAccessAndPanicLogsFollowLogRotation(t *testing.T) {
	previousMode, previousWriter, previousErrorWriter := gin.Mode(), gin.DefaultWriter, gin.DefaultErrorWriter
	previousLogDir := *common.LogDir
	gin.SetMode(gin.TestMode)
	*common.LogDir = t.TempDir()
	t.Cleanup(func() {
		gin.SetMode(previousMode)
		gin.DefaultWriter, gin.DefaultErrorWriter = previousWriter, previousErrorWriter
		*common.LogDir = previousLogDir
	})

	logger.SetupLogger()
	router := gin.New()
	router.Use(PanicRecover())
	SetUpLogger(router)
	router.GET("/ok/:step", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	router.GET("/panic", func(c *gin.Context) { panic("rotation-panic-marker") })

	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ok/before-rotation", nil))
	content, err := os.ReadFile(logger.GetCurrentLogPath())
	require.NoError(t, err)
	assert.Contains(t, string(content), "/ok/before-rotation")

	// Rotation closes the file the middleware saw at startup. The new file may
	// reuse the old name when both calls land in the same second; the checks
	// below hold either way because only the new descriptor stays open.
	logger.SetupLogger()
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ok/after-rotation", nil))
	panicResponse := httptest.NewRecorder()
	router.ServeHTTP(panicResponse, httptest.NewRequest(http.MethodGet, "/panic", nil))
	require.Equal(t, http.StatusInternalServerError, panicResponse.Code)

	content, err = os.ReadFile(logger.GetCurrentLogPath())
	require.NoError(t, err)
	assert.Contains(t, string(content), "/ok/after-rotation")
	assert.Contains(t, string(content), "[Recovery]")
	assert.Contains(t, string(content), "rotation-panic-marker\n")
	assert.Contains(t, string(content), "middleware/logger_test.go")
}

func TestSetUpLoggerOmitsQueryCredentialsTakenOutByHandlers(t *testing.T) {
	previousMode, previousWriter := gin.Mode(), gin.DefaultWriter
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() {
		gin.SetMode(previousMode)
		gin.DefaultWriter = previousWriter
	})

	for _, tc := range []struct{ target, loggedPath string }{
		{"/v1beta/models/veo:predictLongRunning?key=sk-secret", "/v1beta/models/veo:predictLongRunning"},
		{"/v1beta/models/veo:predictLongRunning?key=sk-secret&alt=sse", "/v1beta/models/veo:predictLongRunning?alt=sse"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			var output bytes.Buffer
			gin.DefaultWriter = &output
			router := gin.New()
			SetUpLogger(router)
			router.POST("/v1beta/models/:action", func(c *gin.Context) {
				q := c.Request.URL.Query()
				q.Del("key")
				c.Request.URL.RawQuery = q.Encode()
				c.Next()
			}, func(c *gin.Context) {
				c.Status(http.StatusNoContent)
			})
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, tc.target, nil))

			require.Equal(t, http.StatusNoContent, response.Code)
			assert.NotContains(t, output.String(), "sk-secret")
			_, loggedPath, found := strings.Cut(strings.TrimSuffix(output.String(), "\n"), "POST ")
			require.True(t, found)
			assert.Equal(t, tc.loggedPath, loggedPath)
		})
	}
}

func TestRelayCompletionLogIncludesEarlyRejection(t *testing.T) {
	previous := gin.DefaultWriter
	t.Cleanup(func() { gin.DefaultWriter = previous })
	var logs bytes.Buffer
	gin.DefaultWriter = &logs
	router := gin.New()
	router.Use(RequestId())
	SetUpLogger(router)
	router.POST("/v1/messages", func(c *gin.Context) {
		common.GetRelayTiming(c).Reject("queue_full")
		c.AbortWithStatus(http.StatusServiceUnavailable)
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("private body"))
	request.Header.Set("Authorization", "private credential")
	request.Header.Set("Session-Id", "private-session")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	access, raw, found := strings.Cut(logs.String(), "\n[RELAY] ")
	require.True(t, found)
	assert.Contains(t, access, "[GIN]")
	var summary map[string]any
	require.NoError(t, common.UnmarshalJsonStr(raw, &summary))
	assert.Equal(t, recorder.Header().Get(common.RequestIdKey), summary["request_id"])
	assert.True(t, strings.HasPrefix(recorder.Header().Get(common.RequestIdKey), "newapi_"))
	assert.Equal(t, "queue_full", summary["rejection"])
	assert.EqualValues(t, 503, summary["http_status"])
	assert.EqualValues(t, 0, summary["attempt_count"])
	assert.Contains(t, summary, "gateway_total_ms")
	assert.NotContains(t, summary, "upstream_status")
	assert.NotContains(t, raw, "private")
	assert.NotContains(t, access, "private-session")
}

func TestPublicAccessLogsCoverDispatchAndEarlyRejection(t *testing.T) {
	prev, consume := gin.DefaultWriter, common.LogConsumeEnabled
	t.Cleanup(func() { gin.DefaultWriter, common.LogConsumeEnabled = prev, consume })
	t.Setenv("TRUSTED_PROXIES", "127.0.0.1")
	var log bytes.Buffer
	gin.DefaultWriter, common.LogConsumeEnabled = &log, false
	engine := gin.New()
	require.NoError(t, ConfigureTrustedProxies(engine))
	SetUpPublicLogger(engine)
	engine.Use(PanicRecover(), RequestId())
	engine.GET("/files/:key", func(c *gin.Context) { c.Status(http.StatusOK) })
	engine.GET("/private", func(c *gin.Context) { c.AbortWithStatus(http.StatusUnauthorized) })
	engine.GET("/redirect", func(c *gin.Context) { c.Redirect(http.StatusFound, "/private") })
	engine.GET("/error", func(c *gin.Context) { c.Status(http.StatusInternalServerError) })
	rejected, err := PublicRejections()
	require.NoError(t, err)
	for _, tc := range []struct {
		path   string
		status int
		early  bool
	}{
		{"/files/confidential", 200, false}, {"/private", 401, false}, {"/redirect", 302, false}, {"/error", 500, false}, {"/invalid", 404, true}, {"/invalid", 400, true}, {"/invalid", 503, true},
	} {
		for _, peer := range []string{"127.0.0.1", "192.0.2.100"} {
			log.Reset()
			req := httptest.NewRequest("GET", tc.path+"?unknown=confidential", strings.NewReader("confidential"))
			req.RemoteAddr = peer + ":12345"
			req.Header.Set("X-Forwarded-For", "203.0.113.2")
			req.Header.Set("Authorization", "confidential")
			w := httptest.NewRecorder()
			if tc.early {
				RejectPublicRequest(rejected, w, req, tc.status)
			} else {
				engine.ServeHTTP(w, req)
			}
			assert.Equal(t, tc.status, w.Code)
			expected := peer
			if peer == "127.0.0.1" {
				expected = "203.0.113.2"
			}
			id := w.Header().Get(common.RequestIdKey)
			require.NotEmpty(t, id)
			assert.Equal(t, 1, strings.Count(log.String(), id))
			assert.Contains(t, log.String(), expected)
			assert.NotContains(t, log.String(), "confidential")
		}
	}
}
