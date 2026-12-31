package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

func GetRatioConfig(c *gin.Context) {
	if !ratio_setting.IsExposeRatioEnabled() {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("The ratio config API is not enabled"))
		return
	}

	data := billing_setting.GetPricingSyncData(map[string]any(ratio_setting.GetExposedData()))
	if domain.Current() == domain.Retail {
		// This endpoint is unauthenticated. Never return a private model's price
		// or remove entries from the shared cache used by other viewers.
		allowed := map[string]bool{}
		for _, name := range visibleModelNames(c, usablePerfMetricGroups(c)) {
			allowed[name] = true
		}
		for key, entries := range data {
			switch values := entries.(type) {
			case map[string]float64:
				data[key] = publicPrices(values, allowed)
			case map[string]string:
				data[key] = publicPrices(values, allowed)
			default:
				delete(data, key)
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    data,
	})
}

func publicPrices[T any](values map[string]T, allowed map[string]bool) map[string]T {
	out := map[string]T{}
	for name, v := range values {
		if allowed[name] {
			out[name] = v
		}
	}
	return out
}
