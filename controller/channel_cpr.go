package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

// Probe only an exact approved origin/profile pair. No credentials, dial
// targets or arbitrary request URLs are accepted from the form.
func GetCPRCapabilities(c *gin.Context) {
	profile, origin := c.Query("profile"), c.Query("origin")
	if profile == "" || len(profile) > 64 || origin == "" || len(origin) > 2048 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, cprtransfer.ChannelOptions(c.Request.Context(), profile, origin))
}

func GetCPRHealth(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	ch, err := model.GetChannelById(id, false)
	if err != nil || ch.Type != constant.ChannelTypeCPR {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if domain.Current() == domain.Platform {
		res, err := requestChannelOperation(c.Request.Context(), ch, channelOperation{Action: "health"})
		if err != nil {
			common.ApiError(c, err)
			return
		}
		c.Header("Cache-Control", "no-store")
		common.ApiSuccess(c, res.CPR)
		return
	}
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, cprHealth(c.Request.Context(), ch))
}

func cprHealth(ctx context.Context, ch *model.Channel) map[string]any {
	// Local observations are still useful when the receiver is offline or
	// the saved profile no longer resolves. Keep probe errors out of the API.
	status := "invalid_profile"
	if p, err := ch.CPRProfile(); err == nil {
		switch err := p.Health(ctx); {
		case err == nil:
			status = "ready"
		case errors.Is(err, cprtransfer.ErrOffline):
			status = "offline"
		default:
			status = "unavailable"
		}
	}
	stats := cprtransfer.Stats(ch.Id)
	stats["transport_status"] = status
	return stats
}

func buildCPRModelPreviewChannel(req fetchModelsRequest) (*model.Channel, error) {
	if req.Type != constant.ChannelTypeCPR || req.ChannelID < 0 || (req.ChannelID != 0 && strings.TrimSpace(req.Key) != "") ||
		req.TaskPluginKey != "" || (req.Proxy != nil && *req.Proxy != "") ||
		(req.HeaderOverride != nil && *req.HeaderOverride != "") {
		return nil, common.NewMessage("Invalid CPR channel settings")
	}
	var routes *dto.AdvancedCustomConfig
	if req.AdvancedCustom != nil {
		if common.UnmarshalJsonStr(*req.AdvancedCustom, &routes) != nil || routes == nil || len(routes.Routes) == 0 {
			return nil, model.ErrCPRChannelSettings
		}
	}
	key, _, _ := strings.Cut(strings.TrimSpace(req.Key), "\n")
	if key != "" {
		ch := &model.Channel{Type: constant.ChannelTypeCPR, Key: key, BaseURL: req.BaseURL}
		ch.SetOtherSettings(dto.ChannelOtherSettings{CPR: &dto.CPRChannelConfig{Profile: req.CPRProfile}, AdvancedCustom: routes})
		if err := ch.ValidateSettings(); err != nil {
			return nil, err
		}
		return ch, nil
	}
	if req.ChannelID <= 0 {
		return nil, common.NewMessage("Invalid parameters")
	}
	ch, err := model.GetChannelById(req.ChannelID, true)
	if err != nil || ch.Type != constant.ChannelTypeCPR {
		return nil, common.NewMessage("Invalid parameters")
	}
	settings := ch.GetOtherSettings()
	opts := settings.CPR
	if opts == nil || (req.BaseURL != nil && *req.BaseURL != ch.GetBaseURL()) ||
		(req.CPRProfile != "" && req.CPRProfile != opts.Profile) {
		return nil, common.NewMessage("Changing the CPR target requires a new key")
	}
	if routes != nil {
		proposed, err := common.CPRRoutes(ch.GetBaseURL(), opts, routes)
		if err != nil {
			return nil, model.ErrCPRChannelSettings
		}
		next, found := proposed.ModelListRoute()
		saved, ok := settings.AdvancedCustom.ModelListRoute()
		if !found || !ok || saved.UpstreamPath != next.UpstreamPath {
			return nil, common.NewMessage("Changing the CPR target requires a new key")
		}
	}
	if err := ch.ValidateSettings(); err != nil {
		return nil, err
	}
	return ch, nil
}

// Discovery uses the validated model list route and the pinned client.
func fetchCPRModels(ch *model.Channel) ([]string, error) {
	profile, err := ch.CPRProfile()
	if err != nil {
		return nil, err
	}
	route, ok := ch.GetOtherSettings().AdvancedCustom.ModelListRoute()
	if !ok || !strings.HasPrefix(route.UpstreamPath, profile.Origin+"/") {
		return nil, common.NewMessage("Configure a CPR model list route first")
	}
	key, _, apiErr := ch.GetNextEnabledKey()
	if apiErr != nil || strings.TrimSpace(key) == "" {
		return nil, model.ErrCPRChannelSettings
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, route.UpstreamPath, nil)
	if err != nil {
		return nil, model.ErrCPRProfile
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := profile.Direct.Do(req)
	if err != nil {
		return nil, errors.New("CPR transport unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("CPR transport unavailable")
	}
	const maxDiscoveryBytes = 4 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxDiscoveryBytes+1))
	if err != nil || len(b) > maxDiscoveryBytes {
		return nil, errors.New("CPR transport unavailable")
	}
	return parseOpenAIModelIDs(b)
}
