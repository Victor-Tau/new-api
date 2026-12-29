package service

import (
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func organizationRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	site := model.RequestSite(c.Request.Context())
	return site != nil && site.Kind == model.SiteOrganization
}

// OrganizationCandidates binds discovery and routing to the authenticated
// principal. The model layer reloads the key and its grants on every attempt.
func OrganizationCandidates(c *gin.Context, modelName string) ([]model.OrganizationCandidate, error) {
	if !organizationRequest(c) || c.GetInt("id") <= 0 || c.GetBool("use_access_token") {
		return nil, model.ErrSiteMismatch
	}
	ctx := c.Request.Context()
	site := model.RequestSite(ctx)
	userID, tokenID := c.GetInt("id"), c.GetInt("token_id")
	var group string
	if tokenID == 0 {
		identity := AuthIdentity{
			UserID: userID, SessionID: c.GetString("session_id"),
			UserAuthVersion: c.GetInt64("auth_version"), SessionVersion: c.GetInt64("session_version"),
		}
		session, _, err := ValidateLoginSession(identity)
		if err != nil || session.SiteBinding.Check(ctx, userID) != nil {
			return nil, model.ErrSiteMismatch
		}
		group = c.GetString("organization_playground_group")
	}
	return model.OrganizationCandidates(model.DB.WithContext(ctx), site, userID, tokenID, modelName, group)
}

func organizationChannelEligible(candidate model.OrganizationCandidate, ch *model.Channel) bool {
	route := candidate.Route
	return ch != nil && ch.Status == common.ChannelStatusEnabled &&
		route.ChannelID == ch.Id && route.ChannelType == ch.Type &&
		route.Priority == ch.GetPriority() && route.Weight == ch.GetWeight() &&
		slices.Contains(ch.GetModels(), route.Model)
}

// A selected channel can originate from an earlier endpoint selection, a pin
// or a retry. Check the exact group again before exposing any upstream key.
func RevalidateOrganizationChannel(c *gin.Context, ch *model.Channel, modelName string) error {
	if !organizationRequest(c) {
		return nil
	}
	value, _ := c.Get("organization_candidate")
	chosen, ok := value.(model.OrganizationCandidate)
	if !ok || modelName == "" || chosen.Route.Model != modelName || !organizationChannelEligible(chosen, ch) ||
		chosen.Group.Code != common.GetContextKeyString(c, constant.ContextKeyUsingGroup) {
		return model.ErrSiteMismatch
	}
	constraints := selectionConstraints(c)
	if pin, found, _ := constraints.ResolvedPin(); found && pin.ChannelId != ch.Id {
		return model.ErrSiteMismatch
	}
	if ok, _ := model.ChannelSatisfiesFilters(ch, modelName, constraints.Filters); !ok {
		return model.ErrSiteMismatch
	}
	current, err := OrganizationCandidates(c, modelName)
	if err != nil {
		return err
	}
	for _, candidate := range current {
		if candidate.Contract.ID == chosen.Contract.ID && candidate.Group.ID == chosen.Group.ID &&
			candidate.Group.Version == chosen.Group.Version && candidate.Route == chosen.Route {
			return nil
		}
	}
	return model.ErrSiteMismatch
}

type organizationChoice struct {
	candidate model.OrganizationCandidate
	channel   *model.Channel
}

// Filter before weighing priorities. A pin can narrow an allowlist, never
// override it. Load only the configuration needed by the protocol filters.
func organizationChoices(c *gin.Context, modelName string, retry int) ([]organizationChoice, error) {
	if modelName == "" || c.GetInt("token_id") == 0 && c.GetString("organization_playground_group") == "" {
		return nil, model.ErrSiteMismatch
	}
	candidates, err := OrganizationCandidates(c, modelName)
	if err != nil {
		return nil, err
	}
	constraints := selectionConstraints(c)
	pin, pinned, _ := constraints.ResolvedPin()
	value, _ := c.Get("organization_candidate")
	previous, selected := value.(model.OrganizationCandidate)
	candidates = slices.DeleteFunc(candidates, func(candidate model.OrganizationCandidate) bool {
		if pinned && candidate.Route.ChannelID != pin.ChannelId {
			return true
		}
		return retry > 0 && selected && !candidate.CrossGroupRetry && candidate.Group.ID != previous.Group.ID
	})
	ids := make([]int, 0, len(candidates))
	for _, candidate := range candidates {
		ids = append(ids, candidate.Route.ChannelID)
	}
	slices.Sort(ids)
	channels := make(map[int]*model.Channel)
	for batch := range slices.Chunk(slices.Compact(ids), 500) {
		var rows []*model.Channel
		err := model.DB.WithContext(c.Request.Context()).Select("id", "type", "models", "priority", "weight", "status", "setting", "settings").
			Where("id IN ? AND status = ?", batch, common.ChannelStatusEnabled).Find(&rows).Error
		if err != nil {
			return nil, err
		}
		for _, ch := range rows {
			channels[ch.Id] = ch
		}
	}
	var choices []organizationChoice
	websocketRequired := false
	for _, candidate := range candidates {
		ch := channels[candidate.Route.ChannelID]
		if !organizationChannelEligible(candidate, ch) {
			continue
		}
		if ok, kind := model.ChannelSatisfiesFilters(ch, modelName, constraints.Filters); !ok {
			websocketRequired = websocketRequired || kind == dto.FilterResponsesHTTP
			continue
		}
		choices = append(choices, organizationChoice{candidate, ch})
	}
	if len(choices) == 0 {
		if websocketRequired {
			return nil, model.ErrResponsesWebSocketRequired
		}
		return nil, model.ErrSiteMismatch
	}
	return choices, nil
}

func pickOrganizationChoice(c *gin.Context, modelName string, retry int, choices []organizationChoice) (organizationChoice, error) {
	if _, pinned, _ := selectionConstraints(c).ResolvedPin(); pinned {
		return choices[0], nil
	}
	if retry == 0 {
		using := common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
		if preferred, found := GetPreferredChannelByAffinity(c, modelName, using); found {
			for _, choice := range choices {
				if choice.channel.Id == preferred {
					MarkChannelAffinityUsed(c, choice.candidate.Group.Code, preferred)
					return choice, nil
				}
			}
			if RequestPolicy(c).SessionMode == "strict" {
				return organizationChoice{}, model.ErrSiteMismatch
			}
			if !ShouldKeepChannelAffinityOnChannelDisabled() {
				ClearCurrentChannelAffinityCache(c)
			}
		}
	}
	// Candidates are in Auto order, then descending priority. Retry never
	// resets the outer budget and an affinity hit consumes no priority tier.
	tier := max(0, retry-c.GetInt(ginKeyChannelAffinityRetryOffset))
	if retry > 0 && choices[0].candidate.Auto {
		// Revocation can shorten the candidate list after a failed attempt.
		// Start at the first remaining Auto choice, never the last tried
		// channel. Channels in the same group retain their priority and weight.
		used := c.GetStringSlice("use_channel")
		choices = slices.DeleteFunc(choices, func(choice organizationChoice) bool {
			return slices.Contains(used, strconv.Itoa(choice.channel.Id))
		})
		if len(choices) == 0 {
			return organizationChoice{}, model.ErrSiteMismatch
		}
		tier = 0
	}
	start := 0
	for i := 1; i < len(choices); i++ {
		a, b := choices[start].candidate, choices[i].candidate
		if a.Group.ID == b.Group.ID && a.Route.Priority == b.Route.Priority {
			continue
		}
		if tier == 0 || a.Group.ID != b.Group.ID && !a.CrossGroupRetry {
			choices = choices[:i]
			break
		}
		tier--
		start = i
	}
	band := choices[start:]
	weighted := make([]*model.Channel, 0, len(band))
	for _, choice := range band {
		weighted = append(weighted, choice.channel)
	}
	picked, err := model.PickWeightedChannel(weighted)
	if err != nil {
		return organizationChoice{}, err
	}
	for _, choice := range band {
		if picked == choice.channel {
			return choice, nil
		}
	}
	return organizationChoice{}, model.ErrSiteMismatch
}

func selectOrganizationChannel(c *gin.Context, modelName string, retry *RetryParam) (*model.Channel, string, error) {
	choices, err := organizationChoices(c, modelName, retry.GetRetry())
	if err != nil {
		if err == model.ErrResponsesWebSocketRequired {
			return nil, "", err
		}
		return nil, "", model.ErrSiteMismatch
	}
	choice, err := pickOrganizationChoice(c, modelName, retry.GetRetry(), choices)
	if err != nil {
		return nil, "", model.ErrSiteMismatch
	}
	var channel model.Channel
	if err := model.DB.WithContext(c.Request.Context()).Where("id = ? AND status = ?", choice.channel.Id, common.ChannelStatusEnabled).Take(&channel).Error; err != nil {
		return nil, "", model.ErrSiteMismatch
	}
	if ok, _ := model.ChannelSatisfiesFilters(&channel, modelName, selectionConstraints(c).Filters); !ok || !organizationChannelEligible(choice.candidate, &channel) {
		return nil, "", model.ErrSiteMismatch
	}
	c.Set("organization_candidate", choice.candidate)
	group := choice.candidate.Group.Code
	common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
	if choice.candidate.Auto {
		common.SetContextKey(c, constant.ContextKeyAutoGroup, group)
	} else {
		common.SetContextKey(c, constant.ContextKeyAutoGroup, "")
	}
	return &channel, group, nil
}
