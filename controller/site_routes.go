package controller

import (
	"maps"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// activeSiteRoutes collects the public paths that must stay unavailable for
// allocation. RouteGroups includes plugin-prefixed aliases and omits skipped
// registrations. Use the same generation for provider channel bindings.
func activeSiteRoutes() ([]string, error) {
	generation := jsplugin.DefaultRegistry.Generation()
	paths := make(map[string]struct{})
	for _, group := range generation.RouteGroups() {
		paths[group.GinPath] = struct{}{}
	}

	// CPR only accepts fixed /v1 and /v1beta paths, both reserved by the registry.
	types := []int{constant.ChannelTypeAdvancedCustom, constant.ChannelTypeVLLM, constant.ChannelTypeSGLang, constant.ChannelTypeTaskPlugin}
	var channels []model.Channel
	if err := model.DB.Select("type", "setting", "settings").
		Where("status = ? AND type IN ?", common.ChannelStatusEnabled, types).
		Find(&channels).Error; err != nil {
		return nil, err
	}
	for _, ch := range channels {
		routes, err := siteChannelRoutes(ch, generation)
		if err != nil {
			return nil, err
		}
		for _, route := range routes {
			paths[strings.TrimSpace(route.IncomingPath)] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(paths)), nil
}

func siteChannelRoutes(ch model.Channel, generation *jsplugin.RoutingGeneration) ([]dto.AdvancedCustomRoute, error) {
	if preset := common.GetAdvancedCustomPreset(ch.Type); preset != nil {
		return preset.Routes, nil
	}
	// Channel getters can repair malformed JSON in storage. This lookup must
	// remain read-only and fail closed if the route list cannot be decoded.
	var other dto.ChannelOtherSettings
	if ch.OtherSettings != "" {
		if err := common.UnmarshalJsonStr(ch.OtherSettings, &other); err != nil {
			return nil, err
		}
	}
	if ch.Type == constant.ChannelTypeTaskPlugin {
		if ch.Setting == nil || *ch.Setting == "" {
			return nil, nil
		}
		var binding dto.ChannelSettings
		if err := common.UnmarshalJsonStr(*ch.Setting, &binding); err != nil {
			return nil, err
		}
		if plugin, ok := generation.Get(binding.TaskPluginKey); ok {
			return plugin.Meta.ChannelRelayRoutes(other.PluginRoutes), nil
		}
	} else if other.AdvancedCustom != nil {
		return other.AdvancedCustom.Routes, nil
	}
	return nil, nil
}
