package relay

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/google/uuid"

	"github.com/gin-gonic/gin"
)

func RelayMidjourneyImage(c *gin.Context) {
	site := model.RequestSite(c.Request.Context())
	if domain.Current() != domain.Retail || site == nil || site.Kind != model.SiteRetail || site.Status != "active" {
		c.Status(http.StatusNotFound)
		return
	}
	task := model.GetByOnlyMJId(c.Param("id"))
	if !service.VerifyMJImage(task, c.Query("access"), c.Query("expires")) || task.SiteID != site.ID {
		c.Status(http.StatusNotFound)
		return
	}
	if _, err := model.ResolveSiteUser(model.DB, site, task.UserId); err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	if err := service.StreamMJImage(c.Request.Context(), c.Writer, task); err != nil && !c.Writer.Written() {
		c.Status(http.StatusBadGateway)
	}
}

func RelayMidjourneyNotify(c *gin.Context) *dto.MidjourneyResponse {
	// Only authenticated relay polls can advance a site-owned task.
	return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_not_found")
}

func coverMidjourneyTaskDto(c *gin.Context, originTask *model.Midjourney) (midjourneyTask dto.MidjourneyDto) {
	midjourneyTask.MjId = originTask.MjId
	midjourneyTask.Progress = originTask.Progress
	midjourneyTask.PromptEn = originTask.PromptEn
	midjourneyTask.State = originTask.State
	midjourneyTask.SubmitTime = originTask.SubmitTime
	midjourneyTask.StartTime = originTask.StartTime
	midjourneyTask.FinishTime = originTask.FinishTime
	if setting.MjForwardUrlEnabled {
		midjourneyTask.ImageUrl = service.MJImageURL(originTask)
	} else {
		midjourneyTask.ImageUrl = originTask.ImageUrl
	}
	if originTask.VideoUrl != "" {
		midjourneyTask.VideoUrl = originTask.VideoUrl
	}
	midjourneyTask.Status = originTask.Status
	midjourneyTask.FailReason = common.PublicErrorText(originTask.FailReason)
	midjourneyTask.Action = originTask.Action
	midjourneyTask.Description = common.PublicErrorText(originTask.Description)
	midjourneyTask.Prompt = originTask.Prompt
	if originTask.Buttons != "" {
		var buttons []dto.ActionButton
		err := common.Unmarshal([]byte(originTask.Buttons), &buttons)
		if err == nil {
			midjourneyTask.Buttons = buttons
		}
	}
	if originTask.VideoUrls != "" {
		var videoUrls []dto.ImgUrls
		err := common.Unmarshal([]byte(originTask.VideoUrls), &videoUrls)
		if err == nil {
			midjourneyTask.VideoUrls = videoUrls
		}
	}
	if originTask.Properties != "" {
		var properties dto.Properties
		err := common.Unmarshal([]byte(originTask.Properties), &properties)
		if err == nil {
			midjourneyTask.Properties = &properties
		}
	}
	return
}

func RelaySwapFace(c *gin.Context, info *relaycommon.RelayInfo) *dto.MidjourneyResponse {
	return RelayMidjourneySubmit(c, info)
}

func RelayMidjourneyTaskImageSeed(c *gin.Context) *dto.MidjourneyResponse {
	task := ownedMJTask(c, c.Param("id"))
	if task == nil || task.Posting != model.MJAccepted || task.UpstreamID == "" {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_no_found")
	}
	op, err := service.NewMJOperation(task, "seed")
	if err != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "get_channel_info_failed")
	}
	result, err := service.CallMJ(c.Request.Context(), op)
	if err != nil || result.Response == nil {
		return service.MidjourneyErrorWrapper(constant.MjErrorUnknown, "do_request_failed")
	}
	result.Response.Description = common.PublicErrorText(result.Response.Description)
	c.JSON(http.StatusOK, result.Response)
	return nil
}

func RelayMidjourneyTask(c *gin.Context, relayMode int) *dto.MidjourneyResponse {
	if domain.Current() != domain.Retail {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_no_found")
	}
	if relayMode == relayconstant.RelayModeMidjourneyTaskFetch {
		task := ownedMJTask(c, c.Param("id"))
		if task == nil {
			return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_no_found")
		}
		c.JSON(http.StatusOK, coverMidjourneyTaskDto(c, task))
		return nil
	}
	var filter struct {
		IDs []string `json:"ids"`
	}
	if common.UnmarshalBodyReusable(c, &filter) != nil || len(filter.IDs) > 100 {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "do_request_failed")
	}
	result := make([]dto.MidjourneyDto, 0, len(filter.IDs))
	for _, id := range filter.IDs {
		if task := ownedMJTask(c, id); task != nil {
			result = append(result, coverMidjourneyTaskDto(c, task))
		}
	}
	c.JSON(http.StatusOK, result)
	return nil
}

func ownedMJTask(c *gin.Context, id string) *model.Midjourney {
	task := service.OwnedMJTask(c.Request.Context(), c.GetInt("id"), c.GetInt("token_id"), id)
	if task != nil && common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		limits, _ := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
		names, _ := limits.(map[string]bool)
		if !middleware.TokenModelLimitAllows(names, task.ModelName) {
			return nil
		}
	}
	return task
}

func RelayMidjourneySubmit(c *gin.Context, info *relaycommon.RelayInfo) *dto.MidjourneyResponse {
	fail := func(msg string) *dto.MidjourneyResponse {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, msg)
	}
	site := model.RequestSite(c.Request.Context())
	if domain.Current() != domain.Retail || site == nil || site.Kind != model.SiteRetail || info == nil || info.BillingSource == service.BillingSourceSubscription {
		return fail("invalid_request")
	}
	info.InitChannelMeta(c)
	// Normalize the request JSON before resolving task
	// ownership. Reject alternate spellings of fields used for routing.
	var values map[string]any
	if common.UnmarshalBodyReusable(c, &values) != nil || values == nil {
		return fail("bind_request_body_failed")
	}
	for name := range values {
		for _, field := range []string{"action", "taskId", "customId", "content", "index", "notifyHook", "accountFilter", "prompt"} {
			if name != field && strings.EqualFold(name, field) {
				return fail("invalid_request")
			}
		}
	}
	if !setting.MjAccountFilterEnabled {
		delete(values, "accountFilter")
	}
	if !setting.MjNotifyEnabled {
		delete(values, "notifyHook")
	}
	if prompt, ok := values["prompt"].(string); ok && setting.MjModeClearEnabled {
		values["prompt"] = strings.NewReplacer("--fast", "", "--relax", "", "--turbo", "").Replace(prompt)
	}
	raw, err := common.Marshal(values)
	var input dto.MidjourneyRequest
	if err != nil || common.Unmarshal(raw, &input) != nil {
		return fail("bind_request_body_failed")
	}
	path := c.Request.URL.Path
	if index := strings.Index(path, "/mj/"); index >= 0 {
		path = path[index:]
	}
	if !service.ValidMJPath(path, raw, info.OriginModelName) {
		return fail("invalid_request")
	}
	action := constant.MidjourneyModel2Action[info.OriginModelName]
	switch info.RelayMode {
	case relayconstant.RelayModeMidjourneyImagine:
		if input.Prompt == "" {
			return fail("prompt_is_required")
		}
	case relayconstant.RelayModeSwapFace:
		var data dto.SwapFaceRequest
		if common.Unmarshal(raw, &data) != nil || data.SourceBase64 == "" || data.TargetBase64 == "" {
			return fail("sour_base64_and_target_base64_is_required")
		}
		input.Prompt = "InsightFace"
	case relayconstant.RelayModeMidjourneySimpleChange:
		params := service.ConvertSimpleChangeParams(input.Content)
		if params == nil || input.TaskId != "" && input.TaskId != params.TaskId {
			return fail("invalid_request")
		}
		input.TaskId = params.TaskId
	case relayconstant.RelayModeMidjourneyChange:
		if input.TaskId == "" || (action != constant.MjActionReRoll && (input.Index < 1 || input.Index > 4)) {
			return fail("invalid_request")
		}
		if action != constant.MjActionVariation && action != constant.MjActionUpscale && action != constant.MjActionReRoll {
			return fail("invalid_request")
		}
	case relayconstant.RelayModeMidjourneyModal, relayconstant.RelayModeMidjourneyAction:
		if input.TaskId == "" {
			return fail("task_id_is_required")
		}
	}
	price, err := helper.ModelPriceHelperPerCall(c, info)
	if err != nil {
		return fail(common.PublicError(err).Error())
	}
	channel, err := model.GetChannelById(info.ChannelId, false)
	if err != nil || channel.Status != common.ChannelStatusEnabled || !service.ChannelAllowsClientRequest(c, channel) ||
		!model.IsChannelEnabledForGroupModel(info.UsingGroup, info.OriginModelName, info.ChannelId) {
		return fail(string(dto.FilterClientRequest))
	}
	snapshot, err := publication.Current()
	if err != nil {
		return fail("get_channel_info_failed")
	}
	frozen, err := common.Marshal(price)
	if err != nil {
		return fail("invalid_request")
	}
	task := &model.Midjourney{
		MjId: uuid.NewString(), RequestID: info.RequestId, SiteID: site.ID, UserId: info.UserId, TokenId: info.TokenId, ModelName: info.OriginModelName,
		ChannelId: channel.Id, ChannelVariant: channel.PublishedVariant, PolicyVersion: snapshot.Version, Group: info.UsingGroup, PriceSnapshot: string(frozen),
		Action: action, Quota: price.Quota, Prompt: input.Prompt, SubmitTime: time.Now().UnixMilli(),
	}
	op, err := service.NewMJOperation(task, path)
	if err != nil {
		return fail("get_channel_info_failed")
	}
	if input.TaskId != "" {
		origin := ownedMJTask(c, input.TaskId)
		if origin == nil || origin.Posting != model.MJAccepted || origin.UpstreamID == "" || origin.ChannelId != channel.Id ||
			origin.ChannelVariant != task.ChannelVariant {
			return fail("task_not_found")
		}
		if setting.MjActionCheckSuccessEnabled && origin.Status != "SUCCESS" && action != constant.MjActionModal {
			return fail("task_status_not_success")
		}
		if info.RelayMode == relayconstant.RelayModeMidjourneyAction {
			var buttons []dto.ActionButton
			if common.UnmarshalJsonStr(origin.Buttons, &buttons) != nil {
				return fail("unknown_action")
			}
			found := false
			for _, button := range buttons {
				if button.CustomId == input.CustomId {
					found = true
					break
				}
			}
			if !found {
				return fail("unknown_action")
			}
		}
		task.Prompt = origin.Prompt
		op.KeySlot = &origin.KeySlot
		op.UpstreamID = origin.UpstreamID
		op.ProviderBinding = origin.ProviderBinding
		if info.RelayMode == relayconstant.RelayModeMidjourneySimpleChange {
			_, suffix, _ := strings.Cut(input.Content, " ")
			values["content"] = origin.UpstreamID + " " + suffix
			delete(values, "taskId")
		} else {
			values["taskId"] = origin.UpstreamID
		}
		raw, err = common.Marshal(values)
		if err != nil {
			return fail("invalid_request")
		}
	}
	if action == constant.MjActionInPaint || action == constant.MjActionCustomZoom {
		task.Quota = 0
	}
	op.Body = raw
	op.Deadline = time.Now().Add(time.Minute).Unix()
	if len(raw) > 31<<20 {
		return fail("invalid_request")
	}
	plan, err := service.CallMJ(c.Request.Context(), op)
	if err != nil || len(plan.PlanID) != 36 {
		return fail("get_channel_info_failed")
	}
	op.PlanID, task.PlanID = plan.PlanID, plan.PlanID
	if err := model.ReserveMidjourney(site, task); err != nil {
		return fail("quota_not_enough")
	}
	service.RequestPolicy(c).BeginAttempt(channel, info.UsingGroup)
	// The result may arrive after the public client disconnects. The
	// original task is durable and no second channel is attempted.
	ctx := context.WithoutCancel(c.Request.Context())
	reply, err := service.CallMJ(ctx, op)
	if err != nil {
		c.JSON(http.StatusAccepted, dto.MidjourneyResponse{Code: 22, Result: task.MjId, Description: "SUBMITTING"})
		return nil
	}
	response := reply.Response
	if response == nil {
		response = fail("do_request_failed")
	}
	task.Description = response.Description
	won, err := service.ApplyMJReceipt(task, reply.Receipt)
	if err != nil {
		return fail("insert_midjourney_task_failed")
	}
	accepted := service.RecordMidjourneyPolicyResponse(c, &dto.MidjourneyResponseWithStatusCode{StatusCode: 200, Response: *response}, nil)
	if accepted && reply.Receipt.Accepted {
		service.MarkRequestPolicySuccess(c, nil)
		if won {
			other := service.GenerateMjOtherInfo(info, price)
			other.SetPublic("task_id", task.MjId)
			service.AppendRelayLogAdminInfo(c, info, other)
			model.RecordConsumeLog(c, info.UserId, model.RecordConsumeLogParams{SharedAttemptID: task.MjId, ChannelId: task.ChannelId,
				ModelName: task.ModelName, TokenName: c.GetString("token_name"), Quota: task.Quota, TokenId: task.TokenId, Group: task.Group, Other: other})
		}
		response.Result = task.MjId
		if action != constant.MjActionInPaint && action != constant.MjActionCustomZoom {
			response.Code = 1
		}
	}
	if !reply.Receipt.Accepted || !common.LogConsumeEnabled || c.GetBool("request_logged") {
		service.AckMJ(ctx, task)
	}
	if len(reply.Upload) > 0 {
		c.JSON(http.StatusOK, dto.MidjourneyUploadResponse{Code: response.Code, Description: response.Description, Result: reply.Upload})
	} else {
		c.JSON(http.StatusOK, response)
	}
	return nil
}
