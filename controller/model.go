package controller

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel/ai360"
	"github.com/QuantumNous/new-api/relay/channel/lingyiwanwu"
	"github.com/QuantumNous/new-api/relay/channel/minimax"
	"github.com/QuantumNous/new-api/relay/channel/moonshot"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

// https://platform.openai.com/docs/api-reference/models/list

var openAIModels []dto.OpenAIModels
var openAIModelsMap map[string]dto.OpenAIModels
var channelId2Models map[int][]string

func init() {
	// https://platform.openai.com/docs/models/model-endpoint-compatibility
	for i := range constant.APITypeDummy {
		if i == constant.APITypeAIProxyLibrary {
			continue
		}
		adaptor := relay.GetAdaptor(i)
		channelName := adaptor.GetChannelName()
		modelNames := adaptor.GetModelList()
		for _, modelName := range modelNames {
			openAIModels = append(openAIModels, dto.OpenAIModels{
				Id:      modelName,
				Object:  "model",
				Created: 1626777600,
				OwnedBy: channelName,
			})
		}
	}
	for _, modelName := range ai360.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: ai360.ChannelName,
		})
	}
	for _, modelName := range moonshot.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: moonshot.ChannelName,
		})
	}
	for _, modelName := range lingyiwanwu.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: lingyiwanwu.ChannelName,
		})
	}
	for _, modelName := range minimax.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: minimax.ChannelName,
		})
	}
	for modelName, _ := range constant.MidjourneyModel2Action {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: "midjourney",
		})
	}
	openAIModelsMap = make(map[string]dto.OpenAIModels)
	for _, aiModel := range openAIModels {
		openAIModelsMap[aiModel.Id] = aiModel
	}
	channelId2Models = make(map[int][]string)
	for i := 1; i < constant.ChannelTypeDummy; i++ {
		// Discover CPR models on the approved origin only.
		if i == constant.ChannelTypeCPR {
			continue
		}
		apiType, success := common.ChannelType2APIType(i)
		if !success || apiType == constant.APITypeAIProxyLibrary {
			if models := channelTypePluginModels(i); len(models) > 0 {
				channelId2Models[i] = models
			}
			continue
		}
		meta := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: i,
		}}
		adaptor := relay.GetAdaptor(apiType)
		adaptor.Init(meta)
		channelId2Models[i] = adaptor.GetModelList()
		if len(channelId2Models[i]) == 0 {
			if models := channelTypePluginModels(i); len(models) > 0 {
				channelId2Models[i] = models
			}
		}
	}
	openAIModels = lo.UniqBy(openAIModels, func(m dto.OpenAIModels) string {
		return m.Id
	})
}

// channelTypePluginModels lists the models of every plugin declaring a
// built-in channel type, each once, in plugin key order.
func channelTypePluginModels(channelType int) []string {
	var models []string
	for _, plugin := range jsplugin.DefaultRegistry.PluginsByChannelType(channelType) {
		for _, name := range plugin.Meta.Models {
			if !slices.Contains(models, name) {
				models = append(models, name)
			}
		}
	}
	return models
}

func channelOwnerName(channelType int) string {
	if channelType == constant.ChannelTypeCPR {
		return "cpr"
	}
	apiType, success := common.ChannelType2APIType(channelType)
	if !success {
		return strings.ToLower(constant.GetChannelTypeName(channelType))
	}
	adaptor := relay.GetAdaptor(apiType)
	if adaptor == nil {
		return strings.ToLower(constant.GetChannelTypeName(channelType))
	}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType: channelType,
	}})
	if name := strings.TrimSpace(adaptor.GetChannelName()); name != "" {
		return name
	}
	return strings.ToLower(constant.GetChannelTypeName(channelType))
}

func getPreferredModelOwners(modelNames []string, groups []string) map[string]string {
	channelTypes, err := model.GetPreferredModelOwnerChannelTypes(modelNames, groups)
	if err != nil {
		common.SysLog(common.LogText("GetPreferredModelOwnerChannelTypes error: %v", err))
		return map[string]string{}
	}

	ownerByChannelType := make(map[int]string)
	owners := make(map[string]string, len(channelTypes))
	for modelName, channelType := range channelTypes {
		owner, ok := ownerByChannelType[channelType]
		if !ok {
			owner = channelOwnerName(channelType)
			ownerByChannelType[channelType] = owner
		}
		if owner != "" {
			owners[modelName] = owner
		}
	}
	return owners
}

func buildOpenAIModel(modelName string, ownerByModel map[string]string, groups ...string) dto.OpenAIModels {
	var oaiModel dto.OpenAIModels
	if staticModel, ok := openAIModelsMap[modelName]; ok {
		oaiModel = staticModel
	} else {
		oaiModel = dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: "custom",
		}
	}
	if owner, ok := ownerByModel[modelName]; ok && owner != "" {
		oaiModel.OwnedBy = owner
	}
	oaiModel.SupportedEndpointTypes = model.GetModelSupportEndpointTypes(modelName, groups...)
	return oaiModel
}

type modelListGroups struct {
	userGroup   string
	tokenGroup  string
	ownerGroups []string
}

func getModelListGroups(c *gin.Context) (modelListGroups, error) {
	tokenGroup := common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	if userGroup == "" && (tokenGroup == "" || tokenGroup == "auto") {
		var err error
		userGroup, err = model.GetUserGroup(c.GetInt("id"), false)
		if err != nil {
			return modelListGroups{}, err
		}
	}

	if tokenGroup == "auto" {
		return modelListGroups{
			userGroup:   userGroup,
			tokenGroup:  tokenGroup,
			ownerGroups: service.GetRequestAutoGroups(c, userGroup),
		}, nil
	}

	group := ratio_setting.BillingGroup(userGroup)
	if domain.Current() == domain.Retail {
		group = service.RequestRetailAccess(c, userGroup).Default
	}
	if tokenGroup != "" {
		group = tokenGroup
	}
	return modelListGroups{
		userGroup:   userGroup,
		tokenGroup:  tokenGroup,
		ownerGroups: []string{group},
	}, nil
}

// modelListPolicy applies the same token and pricing visibility rules to
// the host model lists and to plugin-native model discovery.
type modelListPolicy struct {
	projected bool
	limited   bool
	models    map[string]bool
}

func requestModelListPolicy(c *gin.Context) modelListPolicy {
	// New retail snapshots project only priced routes, including provider
	// quotes that cannot be resolved from a public model name alone.
	snapshot, err := publication.Current()
	limits, _ := common.GetContextKeyType[map[string]bool](c, constant.ContextKeyTokenModelLimit)
	return modelListPolicy{
		projected: domain.Current() == domain.Retail && err == nil && snapshot.Catalog != nil,
		limited:   common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled),
		models:    limits,
	}
}

func (p modelListPolicy) allows(name string) bool {
	if p.limited && !p.models[name] && !p.models[ratio_setting.RoutingMatchModelName(name)] {
		return false
	}
	return p.projected || helper.HasModelBillingConfig(name)
}

func organizationCatalogRequest(c *gin.Context) bool {
	if c.Request == nil {
		return false
	}
	site := model.RequestSite(c.Request.Context())
	return site != nil && site.Kind == model.SiteOrganization
}

func organizationCatalog(c *gin.Context, name string) ([]model.OrganizationCandidate, bool) {
	c.Header("Cache-Control", "private, no-store")
	candidates, err := service.OrganizationCandidates(c, name)
	if err != nil || len(candidates) == 0 {
		if name != "" {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": types.OpenAIError{
				Message: i18n.T(c, i18n.MsgDistributorModelNotFound, map[string]any{"Model": name}),
				Type:    "invalid_request_error",
				Param:   "model",
				Code:    "model_not_found",
			}})
		} else {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": types.OpenAIError{
				Message: i18n.T(c, i18n.MsgDistributorGroupAccessDenied),
				Type:    "permission_denied",
			}})
		}
		return nil, false
	}
	return candidates, true
}

func organizationModelNames(candidates []model.OrganizationCandidate, group string) []string {
	names := make(map[string]struct{})
	for _, candidate := range candidates {
		if group == "" || group == "auto" || group == candidate.Group.Code {
			names[candidate.Route.Model] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(names))
}

// The personal owner and endpoint caches include channels outside the contract.
func organizationModel(name string) dto.OpenAIModels {
	return dto.OpenAIModels{Id: name, Object: "model", Created: 1626777600, OwnedBy: "organization"}
}

func visibleModelNames(c *gin.Context, groups []string) []string {
	policy := requestModelListPolicy(c)
	return slices.DeleteFunc(service.GetGroupsEnabledModels(groups), func(name string) bool { return !policy.allows(name) })
}

func ListModels(c *gin.Context, modelType int) {
	if organizationCatalogRequest(c) {
		candidates, ok := organizationCatalog(c, "")
		if !ok {
			return
		}
		names := organizationModelNames(candidates, "")
		items := make([]dto.OpenAIModels, 0, len(names))
		for _, name := range names {
			items = append(items, organizationModel(name))
		}
		writeModelList(c, modelType, items)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	groups, err := getModelListGroups(c)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "get user group failed",
		})
		return
	}
	ownerGroups := groups.ownerGroups
	userModelNames := visibleModelNames(c, ownerGroups)

	ownerByModel := map[string]string{}
	if len(ownerGroups) > 0 {
		ownerByModel = getPreferredModelOwners(userModelNames, ownerGroups)
	}
	userOpenAiModels := make([]dto.OpenAIModels, 0, len(userModelNames))
	for _, modelName := range userModelNames {
		userOpenAiModels = append(userOpenAiModels, buildOpenAIModel(modelName, ownerByModel, ownerGroups...))
	}

	writeModelList(c, modelType, userOpenAiModels)
}

func writeModelList(c *gin.Context, modelType int, userOpenAiModels []dto.OpenAIModels) {
	switch modelType {
	case constant.ChannelTypeAnthropic:
		useranthropicModels := make([]dto.AnthropicModel, len(userOpenAiModels))
		for i, model := range userOpenAiModels {
			useranthropicModels[i] = dto.AnthropicModel{
				ID:          model.Id,
				CreatedAt:   time.Unix(int64(model.Created), 0).UTC().Format(time.RFC3339),
				DisplayName: model.Id,
				Type:        "model",
			}
		}
		firstID := ""
		lastID := ""
		if len(useranthropicModels) > 0 {
			firstID = useranthropicModels[0].ID
			lastID = useranthropicModels[len(useranthropicModels)-1].ID
		}
		c.JSON(200, gin.H{
			"data":     useranthropicModels,
			"first_id": firstID,
			"has_more": false,
			"last_id":  lastID,
		})
	case constant.ChannelTypeGemini:
		userGeminiModels := make([]dto.GeminiModel, len(userOpenAiModels))
		for i, model := range userOpenAiModels {
			userGeminiModels[i] = dto.GeminiModel{
				Name:        model.Id,
				DisplayName: model.Id,
			}
		}
		c.JSON(200, gin.H{
			"models":        userGeminiModels,
			"nextPageToken": nil,
		})
	default:
		c.JSON(200, gin.H{
			"success": true,
			"data":    userOpenAiModels,
			"object":  "list",
		})
	}
}

func ChannelListModels(c *gin.Context) {
	c.JSON(200, gin.H{
		"success": true,
		"data":    openAIModels,
	})
}

func DashboardListModels(c *gin.Context) {
	if domain.Current() == domain.Retail {
		c.Header("Cache-Control", "private, no-store")
		access := service.RequestRetailAccess(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup))
		rows, err := model.GetAllEnableAbilityWithChannels()
		if err != nil {
			common.ApiError(c, err)
			return
		}
		policy := requestModelListPolicy(c)
		out := map[int][]string{}
		for _, row := range rows {
			if access.Allows(row.Group) && row.Group != "auto" && policy.allows(row.Model) && !slices.Contains(out[row.ChannelType], row.Model) {
				out[row.ChannelType] = append(out[row.ChannelType], row.Model)
			}
		}
		for _, names := range out {
			slices.Sort(names)
		}
		common.ApiSuccess(c, out)
		return
	}
	modelsByChannel := make(map[int][]string, len(channelId2Models))
	for channelType, models := range channelId2Models {
		modelsByChannel[channelType] = append([]string(nil), models...)
	}
	for channelType := 1; channelType < constant.ChannelTypeDummy; channelType++ {
		if channelType == constant.ChannelTypeCPR {
			continue
		}
		if models := channelTypePluginModels(channelType); len(models) > 0 {
			modelsByChannel[channelType] = models
		}
	}
	c.JSON(200, gin.H{
		"success": true,
		"data":    modelsByChannel,
	})
}

func EnabledListModels(c *gin.Context) {
	c.JSON(200, gin.H{
		"success": true,
		"data":    model.GetEnabledModels(),
	})
}

func RetrieveModel(c *gin.Context, modelType int) {
	modelId := c.Param("model")
	var aiModel dto.OpenAIModels
	var ok bool
	if organizationCatalogRequest(c) {
		if modelId == "" {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		candidates, allowed := organizationCatalog(c, modelId)
		if !allowed {
			return
		}
		aiModel, ok = organizationModel(candidates[0].Route.Model), true
	} else {
		groups, err := getModelListGroups(c)
		if err == nil && modelId != "" && slices.Contains(visibleModelNames(c, groups.ownerGroups), modelId) {
			aiModel = buildOpenAIModel(modelId, getPreferredModelOwners([]string{modelId}, groups.ownerGroups), groups.ownerGroups...)
			ok = true
		}
	}
	if ok {
		switch modelType {
		case constant.ChannelTypeAnthropic:
			c.JSON(200, dto.AnthropicModel{
				ID:          aiModel.Id,
				CreatedAt:   time.Unix(int64(aiModel.Created), 0).UTC().Format(time.RFC3339),
				DisplayName: aiModel.Id,
				Type:        "model",
			})
		default:
			c.JSON(200, aiModel)
		}
	} else {
		openAIError := types.OpenAIError{
			Message: fmt.Sprintf("The model '%s' does not exist", modelId),
			Type:    "invalid_request_error",
			Param:   "model",
			Code:    "model_not_found",
		}
		c.JSON(http.StatusNotFound, gin.H{
			"error": openAIError,
		})
	}
}
