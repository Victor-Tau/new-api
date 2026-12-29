package controller

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	hostdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/modelmapping"
	"github.com/QuantumNous/new-api/relay/channel/advancedcustom"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

func ListCodexModels(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	enterprise := organizationCatalogRequest(c)
	var groups modelListGroups
	var channels []*model.Channel
	var allowedModels map[int]map[string]struct{}
	var err error
	if enterprise {
		candidates, ok := organizationCatalog(c, "")
		if !ok {
			return
		}
		channels, allowedModels, err = organizationCodexChannels(c, candidates)
	} else {
		groups, err = getModelListGroups(c)
		if err == nil {
			channels, allowedModels, err = codexModelCatalogChannels(c, groups.ownerGroups)
		}
	}
	models := make([]common.RawMessage, 0)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": types.OpenAIError{Message: i18n.T(c, i18n.MsgDatabaseError), Type: string(types.ErrorTypeNewAPIError)}})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()

	clientVersion := c.Query("client_version")
	seen := make(map[string]bool)
	hadCatalogError := false
	for _, channel := range channels {
		if channel.Type != constant.ChannelTypeAdvancedCustom || channel.Status != common.ChannelStatusEnabled ||
			!service.ChannelAllowsClientRequest(c, channel) ||
			!enterprise && !slices.ContainsFunc(channel.GetGroups(), func(group string) bool { return slices.Contains(groups.ownerGroups, group) }) {
			continue
		}
		config := channel.GetOtherSettings().AdvancedCustom
		if _, ok := config.CodexModelsRoute(); !ok {
			continue
		}

		aliases := make(map[string][]string)
		mapping, mappingErr := modelmapping.Parse(channel.GetModelMapping())
		invalidMapping := false
		filters := []hostdto.ChannelFilter{{Kind: hostdto.FilterResponsesHTTP}}
		for _, name := range channel.GetModels() {
			if seen[name] {
				continue
			}
			if _, ok := allowedModels[channel.Id][name]; !ok || !config.SupportsPathForModel("/v1/responses", name) {
				continue
			}
			if ok, _ := model.ChannelSatisfiesFilters(channel, name, filters); !ok {
				continue
			}
			if mappingErr != nil {
				invalidMapping = true
				break
			}
			upstream, err := modelmapping.Resolve(mapping, name)
			if err != nil {
				invalidMapping = true
				continue
			}
			aliases[upstream] = append(aliases[upstream], name)
		}
		if invalidMapping {
			logger.LogWarn(c, common.LogText("Invalid model mapping in Codex catalog channel %d", channel.Id))
			hadCatalogError = true
		}
		if len(aliases) == 0 {
			continue
		}

		catalog, err := fetchAdvancedCustomCodexCatalog(ctx, channel, clientVersion, aliases)
		if err != nil {
			// Upstream URLs, custom auth values and response bodies may contain credentials.
			logger.LogWarn(c, common.LogText("Codex model catalog request failed for channel %d", channel.Id))
			hadCatalogError = true
			if ctx.Err() != nil {
				break
			}
			continue
		}
		for _, entry := range catalog {
			if !seen[entry.slug] {
				seen[entry.slug] = true
				models = append(models, entry.body)
			}
		}
	}
	if hadCatalogError && len(models) == 0 {
		c.JSON(http.StatusBadGateway, gin.H{"error": types.OpenAIError{
			Message: i18n.T(c, i18n.MsgRelayCodexCatalogUnavailable),
			Type:    string(types.ErrorTypeUpstreamError),
			Code:    types.ErrorCodeBadResponse,
		}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"models": models})
}

func organizationCodexChannels(c *gin.Context, candidates []model.OrganizationCandidate) ([]*model.Channel, map[int]map[string]struct{}, error) {
	pin, pinned, _ := service.GetChannelConstraints(c).ResolvedPin()
	allowed := make(map[int]map[string]struct{})
	for _, candidate := range candidates {
		route := candidate.Route
		if route.ChannelType != constant.ChannelTypeAdvancedCustom || pinned && route.ChannelID != pin.ChannelId {
			continue
		}
		if allowed[route.ChannelID] == nil {
			allowed[route.ChannelID] = make(map[string]struct{})
		}
		allowed[route.ChannelID][route.Model] = struct{}{}
	}
	return loadCodexChannels(allowed)
}

func codexModelCatalogChannels(c *gin.Context, groups []string) ([]*model.Channel, map[int]map[string]struct{}, error) {
	if len(groups) == 0 {
		return nil, nil, nil
	}
	limitEnabled := common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled)
	tokenModelLimit, _ := common.GetContextKeyType[map[string]bool](c, constant.ContextKeyTokenModelLimit)
	if limitEnabled && len(tokenModelLimit) == 0 {
		return nil, nil, nil
	}
	pin, pinned, _ := service.GetChannelConstraints(c).ResolvedPin()
	acceptUnsetRatio := modelListAcceptsUnsetRatio(c)
	abilities, err := model.GetAllEnableAbilityWithChannels()
	if err != nil {
		return nil, nil, err
	}
	channelModels := make(map[int]map[string]struct{})
	for _, ability := range abilities {
		if ability.ChannelType != constant.ChannelTypeAdvancedCustom || !slices.Contains(groups, ability.Group) {
			continue
		}
		if pinned && ability.ChannelId != pin.ChannelId {
			continue
		}
		if limitEnabled && !middleware.TokenModelLimitAllows(tokenModelLimit, ability.Model) {
			continue
		}
		if !acceptUnsetRatio && !helper.HasModelBillingConfig(ability.Model) {
			continue
		}
		if channelModels[ability.ChannelId] == nil {
			channelModels[ability.ChannelId] = make(map[string]struct{})
		}
		channelModels[ability.ChannelId][ability.Model] = struct{}{}
	}
	return loadCodexChannels(channelModels)
}

func loadCodexChannels(channelModels map[int]map[string]struct{}) ([]*model.Channel, map[int]map[string]struct{}, error) {
	if len(channelModels) == 0 {
		return nil, nil, nil
	}
	channelIDs := make([]int, 0, len(channelModels))
	for id := range channelModels {
		channelIDs = append(channelIDs, id)
	}
	channels, err := model.GetChannelsByIds(channelIDs)
	slices.SortFunc(channels, func(a, b *model.Channel) int {
		if priority := cmp.Compare(b.GetPriority(), a.GetPriority()); priority != 0 {
			return priority
		}
		return cmp.Compare(a.Id, b.Id)
	})
	return channels, channelModels, err
}

type codexCatalogEntry struct {
	slug string
	body common.RawMessage
}

func fetchAdvancedCustomCodexCatalog(ctx context.Context, channel *model.Channel, clientVersion string, aliases map[string][]string) ([]codexCatalogEntry, error) {
	key, _, keyErr := channel.GetNextEnabledKey()
	if keyErr != nil {
		return nil, keyErr
	}
	key = strings.TrimSpace(key)
	info := &relaycommon.RelayInfo{
		RequestURLPath: dto.AdvancedCustomCodexModelsPath,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:          channel.Type,
			ChannelBaseUrl:       channel.GetBaseURL(),
			ApiKey:               key,
			ChannelOtherSettings: channel.GetOtherSettings(),
		},
	}
	requestURL, headers, err := (&advancedcustom.Adaptor{}).BuildCodexModelsRequest(info)
	if err != nil {
		return nil, err
	}
	if err := applyFetchModelsHeaderOverrides(channel, key, headers); err != nil {
		return nil, err
	}
	if clientVersion != "" {
		target, err := url.Parse(requestURL)
		if err != nil {
			return nil, err
		}
		query := target.Query()
		if !query.Has("client_version") {
			query.Set("client_version", clientVersion)
			target.RawQuery = query.Encode()
			requestURL = target.String()
		}
	}
	response, err := sendFetchModelsRequest(ctx, http.MethodGet, requestURL, channel, headers)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errors.New("upstream Codex catalog request failed")
	}

	const maxCatalogSize = 8 << 20
	body, err := io.ReadAll(io.LimitReader(response.Body, maxCatalogSize+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxCatalogSize {
		return nil, errors.New("upstream Codex catalog is too large")
	}

	var payload struct {
		Models []common.RawMessage `json:"models"`
	}
	if err := common.Unmarshal(body, &payload); err != nil || payload.Models == nil {
		return nil, errors.New("upstream Codex catalog must contain a models array")
	}
	catalog := make([]codexCatalogEntry, 0)
	hadInvalidModel := false
	for _, entry := range payload.Models {
		var fields map[string]common.RawMessage
		var slug string
		if common.Unmarshal(entry, &fields) != nil || common.Unmarshal(fields["slug"], &slug) != nil || len(aliases[slug]) == 0 {
			continue
		}
		if !hasRequiredCodexModelMetadata(entry) {
			hadInvalidModel = true
			continue
		}
		for _, name := range aliases[slug] {
			if name == slug {
				catalog = append(catalog, codexCatalogEntry{slug: name, body: entry})
				continue
			}
			aliasSlug, err := common.Marshal(name)
			if err != nil {
				return nil, err
			}
			displayName := name
			if suffix, ok := strings.CutPrefix(name, "gpt-"); ok {
				displayName = "GPT-" + cases.Title(language.English, cases.NoLower).String(suffix)
			}
			aliasDisplayName, err := common.Marshal(displayName)
			if err != nil {
				return nil, err
			}
			fields["slug"] = aliasSlug
			fields["display_name"] = aliasDisplayName
			aliasBody, err := common.Marshal(fields)
			if err != nil {
				return nil, err
			}
			catalog = append(catalog, codexCatalogEntry{slug: name, body: aliasBody})
		}
	}
	if hadInvalidModel && len(catalog) == 0 {
		return nil, errors.New("upstream Codex catalog models lack required metadata")
	}
	return catalog, nil
}

// Check required Codex wire fields while leaving optional and future metadata intact.
func hasRequiredCodexModelMetadata(entry common.RawMessage) bool {
	type reasoningLevel struct {
		Effort      *string `json:"effort"`
		Description *string `json:"description"`
	}
	var metadata struct {
		DisplayName              *string           `json:"display_name"`
		ShellType                string            `json:"shell_type"`
		Visibility               string            `json:"visibility"`
		SupportedInAPI           *bool             `json:"supported_in_api"`
		Priority                 *int32            `json:"priority"`
		SupportVerbosity         *bool             `json:"support_verbosity"`
		SupportedReasoningLevels []*reasoningLevel `json:"supported_reasoning_levels"`
		TruncationPolicy         *struct {
			Mode  string `json:"mode"`
			Limit *int64 `json:"limit"`
		} `json:"truncation_policy"`
		ExperimentalSupportedTools []*string `json:"experimental_supported_tools"`
		BaseInstructions           *string   `json:"base_instructions"`
		ModelMessages              *struct {
			InstructionsTemplate *string `json:"instructions_template"`
		} `json:"model_messages"`
	}
	if common.Unmarshal(entry, &metadata) != nil ||
		metadata.DisplayName == nil || metadata.SupportedInAPI == nil || metadata.Priority == nil ||
		metadata.SupportVerbosity == nil || metadata.SupportedReasoningLevels == nil ||
		metadata.TruncationPolicy == nil || metadata.TruncationPolicy.Limit == nil || metadata.ExperimentalSupportedTools == nil {
		return false
	}
	switch metadata.ShellType {
	case "unified_exec", "disabled", "default", "local", "shell_command":
	default:
		return false
	}
	switch metadata.Visibility {
	case "list", "hide", "none":
	default:
		return false
	}
	if metadata.TruncationPolicy.Mode != "bytes" && metadata.TruncationPolicy.Mode != "tokens" {
		return false
	}
	return !slices.ContainsFunc(metadata.ExperimentalSupportedTools, func(tool *string) bool { return tool == nil }) &&
		!slices.ContainsFunc(metadata.SupportedReasoningLevels, func(level *reasoningLevel) bool {
			return level == nil || level.Effort == nil || level.Description == nil
		}) &&
		(metadata.BaseInstructions != nil || metadata.ModelMessages != nil && metadata.ModelMessages.InstructionsTemplate != nil)
}
