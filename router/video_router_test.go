package router

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRemovedRoutesDoNotReachRelay(t *testing.T) {
	t.Setenv("TASK_PLUGIN_ENABLED", "true")
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Site{}))
	retail := model.SiteRetail
	require.NoError(t, model.DB.Create(&model.Site{Kind: retail, PathKey: []byte(retail), SystemKey: &retail, Status: "active"}).Error)
	require.NoError(t, model.DB.Create(&model.Site{Kind: model.SiteOrganization, PathKey: []byte("acme"), OrganizationID: new(1), Status: "active"}).Error)
	engine := gin.New()
	engine.Use(func(c *gin.Context) { c.Header("X-Test-Site", string(model.RequestSite(c.Request.Context()).PathKey)) }, siteRoute)
	SetRelayRouter(engine)
	handler := DispatchSite(engine)
	for _, tc := range []struct{ method, path string }{
		{"POST", "/v1beta/models/veo:predictLongRunning"},
		{"POST", "/v1/models/veo:predictLongRunning"},
		{"POST", "/v1beta/models/veo:fetchPredictOperation"},
		{"GET", "/v1beta/models/veo/operations/id"}, {"POST", "/jimeng/"},
		{"GET", "/v1/video/generations/id"}, {"POST", "/kling/v1/videos/image2video"},
		{"GET", "/kling/v1/videos/image2video/id"}, {"GET", "/kling/v1/videos/text2video/id"},
		{"POST", "/v1/videos"}, {"GET", "/v1/videos/id"}, {"GET", "/v1/videos/id/content"}, {"HEAD", "/v1/videos/id/content"},
		{"POST", "/v1/video/generations"}, {"POST", "/v1/videos/id/remix"},
		{"GET", "/v1/responses/id"}, {"POST", "/v1/tasks/vendor"}, {"GET", "/v1/tasks/id/artifacts"},
		{"POST", "/api/v3/contents/generations/tasks"}, {"POST", "/kling/v1/videos/text2video"},
	} {
		for _, site := range []string{retail, "acme"} {
			w := httptest.NewRecorder()
			path := "/" + site + tc.path
			handler.ServeHTTP(w, httptest.NewRequest(tc.method, path, nil))
			require.Equal(t, site, w.Header().Get("X-Test-Site"), "%s %s", tc.method, path)
			require.Equal(t, http.StatusNotFound, w.Code, "%s %s", tc.method, path)
		}
	}
}

func TestNativeImageRoutesUseOrdinaryPricing(t *testing.T) {
	h := newRelayHarness(t)
	ch := h.newChannel(constant.ChannelTypeOpenAI, "fixture-key")
	ch.Models = "fixture-image"
	h.install(t, ch)
	prices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices)) })
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"fixture-image":0.04}`))
	h.upstream.respond = func(w http.ResponseWriter, _ int, req capturedRequest) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"created":123,"data":[{"b64_json":"AQID"}]}`)
	}
	for _, endpoint := range []string{"/v1/images/generations", "/v1/images/edits"} {
		h.upstream.reset()
		result := h.post(t, endpoint, `{"model":"fixture-image","prompt":"fixture","n":1,"image":"https://images.example.org/sample.png"}`)
		require.Equal(t, http.StatusOK, result.status, result.body)
		require.Contains(t, result.body, "AQID")
		require.Positive(t, result.quota)
		require.Equal(t, result.quota, result.log.Quota)
		requests := h.upstream.captured()
		require.Len(t, requests, 1)
		require.Equal(t, endpoint, requests[0].URL)
	}
}
