package controller

import (
	"maps"
	"net/http"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

func filterPricingByUsableGroups(pricing []model.Pricing, usableGroup map[string]string) []model.Pricing {
	if len(pricing) == 0 {
		return pricing
	}
	if len(usableGroup) == 0 {
		return []model.Pricing{}
	}

	filtered := make([]model.Pricing, 0, len(pricing))
	for _, item := range pricing {
		// The pricing cache is shared by all viewers.
		groups := make([]string, 0, len(item.EnableGroup))
		for _, group := range item.EnableGroup {
			if _, ok := usableGroup[group]; ok || group == "all" && domain.Current() != domain.Retail {
				groups = append(groups, group)
			}
		}
		if len(groups) > 0 {
			filtered = append(filtered, item.WithGroups(groups))
		}
	}
	return filtered
}

func organizationPricing(c *gin.Context) {
	candidates, ok := organizationCatalog(c, "")
	if !ok {
		return
	}
	groups := make(map[string]string)
	autoGroups := []string{}
	models := make(map[string][]string)
	prices := make(map[string][]gin.H)
	for _, candidate := range candidates {
		group, name := candidate.Group, candidate.Route.Model
		if _, exists := groups[group.Code]; !exists {
			groups[group.Code] = group.Name
			autoGroups = append(autoGroups, group.Code)
		}
		// Expose the applicable rates without provider IDs, variants or private channel configuration.
		price := candidate.Price
		prices[name] = append(prices[name], gin.H{
			"group": group.Code, "mode": candidate.Contract.Mode, "version": candidate.Contract.Version,
			"ratio": price.Ratio, "ratio_source": price.RatioSource, "billing_mode": price.BillingMode,
			"model_price": price.ModelPrice, "model_ratio": price.ModelRatio, "completion_ratio": price.CompletionRatio,
			"cache_ratio": price.CacheRatio, "create_cache_ratio": price.CreateCacheRatio, "image_ratio": price.ImageRatio,
			"audio_ratio": price.AudioRatio, "audio_completion_ratio": price.AudioCompletionRatio,
			"expression": price.ExprString, "tools": price.Tools, "quota_per_unit": price.QuotaPerUnit,
			"image_rules": price.ImageRules, "audio_input_price": price.AudioInputPrice,
		})
		if !slices.Contains(models[name], group.Code) {
			models[name] = append(models[name], group.Code)
		}
	}
	items := make([]gin.H, 0, len(models))
	names := slices.Sorted(maps.Keys(models))
	vendors := map[int]string{}
	vendorIDs := map[string]int{}
	if domain.Current() == domain.Enterprise {
		catalog, err := model.ReadPermissionCatalog(model.DB.WithContext(c.Request.Context()))
		if err != nil {
			common.ApiError(c, err)
			return
		}
		for _, vendor := range catalog.Vendors {
			vendors[vendor.Id] = vendor.Name
		}
		vendorIDs = catalog.VendorIDs(names)
	}
	for _, name := range names {
		id := vendorIDs[name]
		items = append(items, gin.H{"model_name": name, "enable_groups": models[name], "prices": prices[name], "vendor_id": id, "vendor_name": vendors[id]})
	}
	c.JSON(http.StatusOK, gin.H{
		"success":      true,
		"data":         items,
		"usable_group": groups,
		"auto_groups":  autoGroups,
	})
}

func GetPricing(c *gin.Context) {
	if organizationCatalogRequest(c) {
		organizationPricing(c)
		return
	}
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	access := service.RequestRetailAccess(c, userGroup)
	usableGroup := access.Groups
	pricing := filterPricingByUsableGroups(model.GetPricing(), usableGroup)
	policy := requestModelListPolicy(c)
	pricing = slices.DeleteFunc(pricing, func(item model.Pricing) bool {
		return !policy.allows(item.ModelName)
	})
	c.Header("Cache-Control", "private, no-store")
	if err := model.ApplyRetailPricing(c.GetInt("id"), pricing); err != nil {
		common.ApiError(c, err)
		return
	}
	groupRatio := map[string]float64{}
	for group := range usableGroup {
		if group != "auto" {
			groupRatio[group] = 1
		}
	}
	visible := map[int]bool{}
	endpoints := map[string]common.EndpointInfo{}
	allEndpoints := model.GetSupportedEndpointMap()
	for _, item := range pricing {
		visible[item.VendorID] = true
		for _, kind := range item.SupportedEndpointTypes {
			if e, ok := allEndpoints[string(kind)]; ok {
				endpoints[string(kind)] = e
			}
		}
	}
	vendors := []model.PricingVendor{}
	for _, v := range model.GetVendors() {
		if visible[v.ID] {
			vendors = append(vendors, v)
		}
	}
	c.JSON(200, gin.H{
		"success":            true,
		"data":               pricing,
		"vendors":            vendors,
		"group_ratio":        groupRatio,
		"usable_group":       usableGroup,
		"supported_endpoint": endpoints,
		"auto_groups":        access.Order,
		"model_order":        service.BuildModelSquareOrder(pricing),
		"pricing_version":    "a42d372ccf0b5dd13ecf71203521f9d2",
	})
}

type modelSquareUsage struct {
	ModelName  string `json:"model_name"`
	Icon       string `json:"icon,omitempty"`
	VendorName string `json:"vendor_name,omitempty"`
	VendorIcon string `json:"vendor_icon,omitempty"`
	Requests   int64  `json:"requests"`
	Tokens     int64  `json:"tokens"`
}

// GetModelSquareUsage lists every model of the model square, whichever group
// can see it, with its usage for the order preview.
func GetModelSquareUsage(c *gin.Context) {
	days := c.DefaultQuery("days", "7")
	if err := operation_setting.ValidateModelSquareOption("model_square_setting.sort_days", days); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	dayCount, _ := strconv.Atoi(days)
	totals, err := service.GetModelUsageTotals(dayCount)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	usage := make(map[string]model.ModelUsageTotal, len(totals))
	for _, total := range totals {
		usage[total.ModelName] = total
	}
	pricing := model.GetPricing()
	vendors := make(map[int]model.PricingVendor)
	for _, vendor := range model.GetVendors() {
		vendors[vendor.ID] = vendor
	}
	rows := make([]modelSquareUsage, 0, len(pricing))
	for _, item := range pricing {
		vendor := vendors[item.VendorID]
		total := usage[item.ModelName]
		rows = append(rows, modelSquareUsage{
			ModelName:  item.ModelName,
			Icon:       item.Icon,
			VendorName: vendor.Name,
			VendorIcon: vendor.Icon,
			Requests:   total.Requests,
			Tokens:     total.Tokens,
		})
	}
	common.ApiSuccess(c, rows)
}

func ResetModelRatio(c *gin.Context) {
	defaultStr := ratio_setting.DefaultModelRatio2JSONString()
	err := model.UpdateOption("ModelRatio", defaultStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	err = ratio_setting.UpdateModelRatioByJSONString(defaultStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccessT(c, "Model ratios reset", nil)
}
