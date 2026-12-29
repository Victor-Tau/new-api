package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// SetTaskRouter registers the generic task-plugin API surface.
//
// Gin requires every route sharing a path position to use the same wildcard
// name, so the first segment is uniformly ":key"; it carries the plugin key
// on submit routes and the task id on read routes.
func SetTaskRouter(router *gin.Engine) {
	taskSubmitRouter := router.Group("/v1/tasks")
	taskSubmitRouter.Use(middleware.RouteTag("relay"), middleware.TokenAuth())
	{
		taskSubmitRouter.POST("/:key", authorizeTaskModel, middleware.PrepareTaskPluginSubmit(), middleware.Distribute(), controller.RelayTask)
	}

	taskReadRouter := router.Group("/v1/tasks")
	taskReadRouter.Use(middleware.RouteTag("relay"), middleware.TokenAuth())
	{
		taskReadRouter.GET("/:key", controller.GetTask)
		taskReadRouter.GET("/:key/artifacts", controller.GetTaskArtifacts)
	}

	taskContentRouter := router.Group("/v1/tasks")
	taskContentRouter.Use(
		middleware.RouteTag("relay"),
		middleware.TokenOrTaskArtifactAccessAuth("key", "artifact_key"),
	)
	{
		taskContentRouter.GET("/:key/artifacts/:artifact_key/content", controller.TaskArtifactContent)
		taskContentRouter.HEAD("/:key/artifacts/:artifact_key/content", controller.TaskArtifactContent)
	}
}

// Authenticate before looking up a plugin or folding a model alias. Both
// the requested model and the executing provider must be in the price book.
func authorizeTaskModel(c *gin.Context) {
	site := model.RequestSite(c.Request.Context())
	if site == nil || site.Kind != model.SiteOrganization {
		c.Next()
		return
	}
	var req struct {
		Model string `json:"model"`
	}
	if err := common.UnmarshalBodyReusableNoCopy(c, &req); err != nil || req.Model == "" {
		status := http.StatusBadRequest
		if common.IsRequestBodyTooLargeError(err) {
			status = http.StatusRequestEntityTooLarge
		}
		c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"message": i18n.T(c, i18n.MsgRelayRequestRejected)}})
		return
	}
	if choices, err := service.OrganizationCandidates(c, req.Model); err == nil {
		for _, choice := range choices {
			if choice.Price.SupportsTask(c.Param("key")) {
				c.Next()
				return
			}
		}
	}
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": gin.H{"message": i18n.T(c, i18n.MsgDistributorTokenNoModelAccess)}})
}
