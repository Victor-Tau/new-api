package controller

import (
	"github.com/QuantumNous/new-api/internal/domain"
	"net/http"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetRankings(c *gin.Context) {
	period := c.DefaultQuery("period", "week")
	var result *service.RankingsResponse
	var err error
	if domain.Current() == domain.Retail {
		c.Header("Cache-Control", "private, no-store")
		result, err = service.VisibleRankings(period, visibleModelNames(c, usablePerfMetricGroups(c)))
	} else {
		result, err = service.GetRankingsSnapshot(period)
	}
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    result,
	})
}
