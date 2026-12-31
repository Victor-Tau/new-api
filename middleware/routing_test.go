package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appI18n "github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRequestBodyFailuresReportTheirCause(t *testing.T) {
	require.NoError(t, appI18n.Init())
	previous := constant.MaxRequestBodyMB
	constant.MaxRequestBodyMB = 1
	t.Cleanup(func() { constant.MaxRequestBodyMB = previous })

	reached := func(c *gin.Context) { c.Status(http.StatusNoContent) }
	router := gin.New()
	router.POST("/v1/responses", Distribute(), reached)
	router.POST("/v1/chat/completions", Distribute(), reached)
	router.POST("/mj/submit/imagine", Distribute(), reached)
	oversized := `{"model":"gpt-x","prompt":"` + strings.Repeat("a", 1<<20) + `"}`
	tests := []struct {
		name    string
		path    string
		body    io.Reader
		status  int
		message string
	}{
		{
			name:    "oversized body on the Responses path",
			path:    "/v1/responses",
			body:    strings.NewReader(oversized),
			status:  http.StatusRequestEntityTooLarge,
			message: "Invalid request: request body exceeds 1 MB: request body too large",
		},
		{
			name:    "body cut off on the Responses path",
			path:    "/v1/responses",
			body:    io.MultiReader(strings.NewReader(`{"model":"gpt-x","input":"`), iotest.ErrReader(io.ErrUnexpectedEOF)),
			status:  http.StatusBadRequest,
			message: "Invalid request: unexpected EOF",
		},
		{
			name:    "oversized Midjourney body",
			path:    "/mj/submit/imagine",
			body:    strings.NewReader(oversized),
			status:  http.StatusRequestEntityTooLarge,
			message: "Invalid request: request body exceeds 1 MB: request body too large",
		},
		{
			name:    "invalid JSON on an ordinary path",
			path:    "/v1/chat/completions",
			body:    strings.NewReader(`{"model":"gpt-x",`),
			status:  http.StatusBadRequest,
			message: "Invalid request: invalid JSON request body",
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, testCase.path, testCase.body)
			request.Header.Set("Content-Type", "application/json")
			recorder := httptest.NewRecorder()

			router.ServeHTTP(recorder, request)

			assert.Equal(t, testCase.status, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"message":"`+testCase.message)
		})
	}
}

func setupChannelRoutingTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	database := testdb.Open(t)
	require.NoError(t, database.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.Task{}))
	previousDB := model.DB
	previousCache, previousRedis := common.MemoryCacheEnabled, common.RedisEnabled
	model.DB, common.RedisEnabled = database, false
	t.Cleanup(func() {
		for _, table := range []any{&model.Ability{}, &model.Channel{}, &model.Task{}} {
			require.NoError(t, database.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(table).Error)
		}
		common.MemoryCacheEnabled = true
		model.InitChannelCache()
		model.DB = previousDB
		common.MemoryCacheEnabled, common.RedisEnabled = previousCache, previousRedis
		if previousDB != nil {
			model.InitChannelCache()
		}
	})
	return database
}
