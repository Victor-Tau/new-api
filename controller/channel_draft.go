package controller

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

// SaveRouteDraft uses the same provider, filter, plugin and permission checks
// as ordinary channel edits. Upstream keys remain in the execution inventory.
func SaveRouteDraft(c *gin.Context) {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 4<<20))
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	create := c.Request.Method == http.MethodPost
	var add AddChannelRequest
	var patch PatchChannel
	var fields map[string]any
	if create {
		if common.DecodeStrictJSON(bytes.NewReader(raw), &add) != nil || add.Channel == nil || add.Mode != "single" && add.Mode != "multi_to_single" {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
	} else if common.DecodeStrictJSON(bytes.NewReader(raw), &patch) != nil || patch.Id <= 0 || common.Unmarshal(raw, &fields) != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	bind := authz.Can(c.GetInt("id"), c.GetInt("role"), authz.TaskPluginBind)
	sensitive := authz.Can(c.GetInt("id"), c.GetInt("role"), authz.ChannelSensitiveWrite)
	row, err := model.SaveRouteDraft(patch.Id, func(stored model.Channel) (model.Channel, error) {
		var next model.Channel
		if create {
			next = *add.Channel
			next.ChannelInfo = model.ChannelInfo{}
			if !sensitive {
				return next, common.NewMessage("Unauthorized, insufficient privileges")
			}
			if add.Mode == "multi_to_single" {
				next.ChannelInfo.IsMultiKey = true
				next.ChannelInfo.MultiKeyMode = add.MultiKeyMode
			}
		} else {
			if _, ok := fields["status"]; ok || patch.KeyMode != nil || patch.Key != "" {
				return next, model.ErrOrganizationInput
			}
			if !sensitive && (channelHasSensitiveChanges(&patch, &stored, fields) || patch.MultiKeyMode != nil) {
				return next, common.NewMessage("Unauthorized, insufficient privileges")
			}
			// Decode onto an independent copy. Preserve omitted fields during a
			// partial edit, even when a user cannot read sensitive settings.
			copyJSON, err := common.Marshal(stored)
			if err != nil || common.Unmarshal(copyJSON, &next) != nil || common.Unmarshal(raw, &next) != nil {
				return next, model.ErrOrganizationInput
			}
			next.ChannelInfo = stored.ChannelInfo
			if patch.MultiKeyMode != nil {
				next.ChannelInfo.MultiKeyMode = constant.MultiKeyMode(*patch.MultiKeyMode)
			}
		}
		if next.ChannelInfo.IsMultiKey && next.ChannelInfo.MultiKeyMode == "" {
			next.ChannelInfo.MultiKeyMode = constant.MultiKeyModeRandom
		}
		switch next.ChannelInfo.MultiKeyMode {
		case "", constant.MultiKeyModeRandom, constant.MultiKeyModePolling:
		default:
			return next, model.ErrOrganizationInput
		}
		if next.Key != "" {
			return next, model.ErrOrganizationInput
		}
		if err := validateChannel(&next, false); err != nil {
			return next, err
		}
		if !bind && (next.Type == constant.ChannelTypeTaskPlugin || !slices.Equal(next.GetSetting().TaskPluginBindings(), stored.GetSetting().TaskPluginBindings())) {
			return next, common.NewMessage("Unauthorized, insufficient privileges")
		}
		return next, publication.PrepareChannel(&next)
	})
	if err != nil {
		if errors.Is(err, model.ErrOrganizationInput) {
			common.ApiErrorT(c, "Invalid parameters")
		} else {
			common.ApiError(c, err)
		}
		return
	}
	action := "channel.update"
	if create {
		action = "channel.create"
	}
	recordManageAudit(c, action, map[string]any{"id": row.Id, "type": row.Type, "name": row.Name})
	model.InitChannelCache()
	if create {
		common.ApiSuccess(c, gin.H{"id": row.Id, "ids": []int{row.Id}, "results": []gin.H{{"input_index": 0, "channel_id": row.Id}}})
		return
	}
	common.ApiSuccess(c, channelForReader(row, sensitive))
}
