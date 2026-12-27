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
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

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
	p, err := ch.CPRProfile()
	if err != nil || p.Health(c.Request.Context()) != nil {
		common.ApiErrorT(c, "CPR transport unavailable")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"success": true, "data": cprtransfer.Stats(id)})
}

func buildCPRModelPreviewChannel(req fetchModelsRequest) (*model.Channel, error) {
	if req.Type != constant.ChannelTypeCPR || req.ChannelID < 0 || (req.ChannelID != 0 && strings.TrimSpace(req.Key) != "") ||
		req.AdvancedCustom != nil || req.TaskPluginKey != "" || (req.Proxy != nil && *req.Proxy != "") ||
		(req.HeaderOverride != nil && *req.HeaderOverride != "") {
		return nil, common.NewMessage("Invalid CPR channel settings")
	}
	key, _, _ := strings.Cut(strings.TrimSpace(req.Key), "\n")
	if key != "" {
		ch := &model.Channel{Type: constant.ChannelTypeCPR, Key: key, BaseURL: req.BaseURL}
		ch.SetOtherSettings(dto.ChannelOtherSettings{CPR: &dto.CPRChannelConfig{Profile: req.CPRProfile}})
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
	opts := ch.GetOtherSettings().CPR
	if opts == nil || (req.BaseURL != nil && *req.BaseURL != ch.GetBaseURL()) ||
		(req.CPRProfile != "" && req.CPRProfile != opts.Profile) {
		return nil, common.NewMessage("Changing the CPR target requires a new key")
	}
	if err := ch.ValidateSettings(); err != nil {
		return nil, err
	}
	return ch, nil
}

// Discovery has no arbitrary route, override, proxy or redirect support.
func fetchCPRModels(ch *model.Channel) ([]string, error) {
	profile, err := ch.CPRProfile()
	if err != nil {
		return nil, err
	}
	key, _, apiErr := ch.GetNextEnabledKey()
	if apiErr != nil || strings.TrimSpace(key) == "" {
		return nil, model.ErrCPRChannelSettings
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, profile.Origin+dto.AdvancedCustomModelListPath, nil)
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
