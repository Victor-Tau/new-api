package relay

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/logger"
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
	return submitRetailMJ(c, info)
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

func RelayMidjourneySubmit(c *gin.Context, relayInfo *relaycommon.RelayInfo) *dto.MidjourneyResponse {
	if domain.Current() == "" {
		return standaloneMJSubmit(c, relayInfo)
	}
	return submitRetailMJ(c, relayInfo)
}

// Only the in-process plugin harness has no service identity. Every public
// application entry point selects a domain before it registers handlers.
func standaloneMJSubmit(c *gin.Context, relayInfo *relaycommon.RelayInfo) *dto.MidjourneyResponse {
	consumeQuota := true
	var midjRequest dto.MidjourneyRequest
	err := common.UnmarshalBodyReusable(c, &midjRequest)
	if err != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "bind_request_body_failed")
	}

	relayInfo.InitChannelMeta(c)

	if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyAction { // midjourney plus，需要从customId中获取任务信息
		mjErr := service.CoverPlusActionToNormalAction(&midjRequest)
		if mjErr != nil {
			return mjErr
		}
		relayInfo.RelayMode = relayconstant.RelayModeMidjourneyChange
	}
	if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyVideo {
		midjRequest.Action = constant.MjActionVideo
	}

	if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyImagine { //绘画任务，此类任务可重复
		if midjRequest.Prompt == "" {
			return service.MidjourneyErrorWrapper(constant.MjRequestError, "prompt_is_required")
		}
		midjRequest.Action = constant.MjActionImagine
	} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyDescribe { //按图生文任务，此类任务可重复
		midjRequest.Action = constant.MjActionDescribe
	} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyEdits { //编辑任务，此类任务可重复
		midjRequest.Action = constant.MjActionEdits
	} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyShorten { //缩短任务，此类任务可重复，plus only
		midjRequest.Action = constant.MjActionShorten
	} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyBlend { //绘画任务，此类任务可重复
		midjRequest.Action = constant.MjActionBlend
	} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyUpload { //绘画任务，此类任务可重复
		midjRequest.Action = constant.MjActionUpload
	} else if midjRequest.TaskId != "" { //放大、变换任务，此类任务，如果重复且已有结果，远端api会直接返回最终结果
		mjId := ""
		if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyChange {
			if midjRequest.TaskId == "" {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_id_is_required")
			} else if midjRequest.Action == "" {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "action_is_required")
			} else if midjRequest.Index == 0 {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "index_is_required")
			}
			//action = midjRequest.Action
			mjId = midjRequest.TaskId
		} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneySimpleChange {
			if midjRequest.Content == "" {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "content_is_required")
			}
			params := service.ConvertSimpleChangeParams(midjRequest.Content)
			if params == nil {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "content_parse_failed")
			}
			mjId = params.TaskId
			midjRequest.Action = params.Action
		} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyModal {
			//if midjRequest.MaskBase64 == "" {
			//	return service.MidjourneyErrorWrapper(constant.MjRequestError, "mask_base64_is_required")
			//}
			mjId = midjRequest.TaskId
			midjRequest.Action = constant.MjActionModal
		} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyVideo {
			midjRequest.Action = constant.MjActionVideo
			if midjRequest.TaskId == "" {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_id_is_required")
			} else if midjRequest.Action == "" {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "action_is_required")
			}
			mjId = midjRequest.TaskId
		}

		originTask := model.GetByMJId(relayInfo.UserId, mjId)
		if originTask == nil {
			return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_not_found")
		} else { //原任务的Status=SUCCESS，则可以做放大UPSCALE、变换VARIATION等动作，此时必须使用原来的请求地址才能正确处理
			if setting.MjActionCheckSuccessEnabled {
				if originTask.Status != "SUCCESS" && relayInfo.RelayMode != relayconstant.RelayModeMidjourneyModal {
					return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_status_not_success")
				}
			}
			channel, err := model.GetChannelById(originTask.ChannelId, true)
			if err != nil {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "get_channel_info_failed")
			}
			if channel.Status != common.ChannelStatusEnabled {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, i18n.T(c, i18n.MsgRelayTaskChannelDisabled))
			}
			if !service.ChannelAllowsClientRequest(c, channel) {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, string(dto.FilterClientRequest))
			}
			c.Set("base_url", channel.GetBaseURL())
			c.Set("channel_id", originTask.ChannelId)
			c.Request.Header.Set("Authorization", fmt.Sprintf("Bearer %s", channel.Key))
			logger.LogDebug(c, "Midjourney action uses origin channel: id=%s, base_url=%s", strconv.Itoa(originTask.ChannelId), channel.GetBaseURL())
		}
		midjRequest.Prompt = originTask.Prompt

		//if channelType == common.ChannelTypeMidjourneyPlus {
		//	// plus
		//} else {
		//	// 普通版渠道
		//
		//}
	}

	if midjRequest.Action == constant.MjActionInPaint || midjRequest.Action == constant.MjActionCustomZoom {
		consumeQuota = false
	}

	//baseURL := common.ChannelBaseURLs[channelType]
	requestURL := getMjRequestPath(c.Request.URL.String())

	baseURL := c.GetString("base_url")

	//midjRequest.NotifyHook = "http://127.0.0.1:3000/mj/notify"

	fullRequestURL := fmt.Sprintf("%s%s", baseURL, requestURL)

	modelName := service.CovertMjpActionToModelName(midjRequest.Action)

	priceData, err := helper.ModelPriceHelperPerCall(c, relayInfo)
	if err != nil {
		return &dto.MidjourneyResponse{
			Code:        4,
			Description: err.Error(),
		}
	}

	userQuota, err := model.GetUserQuota(relayInfo.UserId, false)
	if err != nil {
		return &dto.MidjourneyResponse{
			Code:        4,
			Description: err.Error(),
		}
	}

	if consumeQuota && userQuota-priceData.Quota < 0 {
		return &dto.MidjourneyResponse{
			Code:        4,
			Description: "quota_not_enough",
		}
	}

	service.RequestPolicy(c).BeginAttempt(&model.Channel{Id: c.GetInt("channel_id")}, relayInfo.UsingGroup)
	midjResponseWithStatus, responseBody, err := service.DoMidjourneyHttpRequest(c, time.Second*60, fullRequestURL)
	accepted := service.RecordMidjourneyPolicyResponse(c, midjResponseWithStatus, err)
	if err != nil {
		return &midjResponseWithStatus.Response
	}
	midjResponse := &midjResponseWithStatus.Response

	// 文档：https://github.com/novicezk/midjourney-proxy/blob/main/docs/api.md
	//1-提交成功
	// 21-任务已存在（处理中或者有结果了） {"code":21,"description":"任务已存在","result":"0741798445574458","properties":{"status":"SUCCESS","imageUrl":"https://xxxx"}}
	// 22-排队中 {"code":22,"description":"排队中，前面还有1个任务","result":"0741798445574458","properties":{"numberOfQueues":1,"discordInstanceId":"1118138338562560102"}}
	// 23-队列已满，请稍后再试 {"code":23,"description":"队列已满，请稍后尝试","result":"14001929738841620","properties":{"discordInstanceId":"1118138338562560102"}}
	// 24-prompt包含敏感词 {"code":24,"description":"可能包含敏感词","properties":{"promptEn":"nude body","bannedWord":"nude"}}
	// other: 提交错误，description为错误描述
	midjourneyTask := &model.Midjourney{
		UserId:      relayInfo.UserId,
		Code:        midjResponse.Code,
		Action:      midjRequest.Action,
		MjId:        midjResponse.Result,
		Prompt:      midjRequest.Prompt,
		PromptEn:    "",
		Description: midjResponse.Description,
		State:       "",
		SubmitTime:  time.Now().UnixNano() / int64(time.Millisecond),
		StartTime:   0,
		FinishTime:  0,
		ImageUrl:    "",
		Status:      "",
		Progress:    "0%",
		FailReason:  "",
		ChannelId:   c.GetInt("channel_id"),
	}
	if midjResponse.Code == 3 {
		//无实例账号自动禁用渠道（No available account instance）
		channel, err := model.GetChannelById(midjourneyTask.ChannelId, true)
		if err != nil {
			common.SysLog(common.LogText("get_channel_null: %s", err.Error()))
		}
		if channel != nil && channel.GetAutoBan() && common.AutomaticDisableChannelEnabled {
			if model.UpdateChannelStatus(midjourneyTask.ChannelId, "", common.ChannelStatusManuallyDisabled, "No available account instance") {
				service.CloseActiveWebSocketsForChannel(midjourneyTask.ChannelId, service.ChannelDisabledCloseReason)
				service.RequestPolicy(c).AddEvent(service.PolicyEvent{ChannelID: midjourneyTask.ChannelId, Decision: service.PolicyDecision{Action: "stop", Reason: "task_failed", Source: "upstream"}, Health: "channel_disable_requested"})
			}
		}
	}
	if midjResponse.Code != 1 && midjResponse.Code != 21 && midjResponse.Code != 22 {
		//非1-提交成功,21-任务已存在和22-排队中，则记录错误原因
		midjourneyTask.FailReason = midjResponse.Description
		consumeQuota = false
	}

	if midjResponse.Code == 21 { //21-任务已存在（处理中或者有结果了）
		// 将 properties 转换为一个 map
		properties, ok := midjResponse.Properties.(map[string]any)
		if ok {
			imageUrl, ok1 := properties["imageUrl"].(string)
			status, ok2 := properties["status"].(string)
			if ok1 && ok2 {
				midjourneyTask.ImageUrl = imageUrl
				midjourneyTask.Status = status
				if status == "SUCCESS" {
					midjourneyTask.Progress = "100%"
					midjourneyTask.StartTime = time.Now().UnixNano() / int64(time.Millisecond)
					midjourneyTask.FinishTime = time.Now().UnixNano() / int64(time.Millisecond)
					midjResponse.Code = 1
				}
			}
		}
		//修改返回值
		if midjRequest.Action != constant.MjActionInPaint && midjRequest.Action != constant.MjActionCustomZoom {
			newBody := strings.Replace(string(responseBody), `"code":21`, `"code":1`, -1)
			responseBody = []byte(newBody)
		}
	}
	if midjResponse.Code == 1 && midjRequest.Action == "UPLOAD" {
		midjourneyTask.Progress = "100%"
		midjourneyTask.Status = "SUCCESS"
	}
	billingPrepared, billingErr := service.PrepareMidjourneyTaskBilling(
		relayInfo,
		midjourneyTask,
		priceData.Quota,
		consumeQuota && midjResponseWithStatus.StatusCode == http.StatusOK,
	)
	if billingErr != nil {
		common.SysLog(common.LogText("error consuming Midjourney quota: %s", billingErr.Error()))
	}
	err = midjourneyTask.Insert()
	if err != nil {
		return &dto.MidjourneyResponse{
			Code:        4,
			Description: "insert_midjourney_task_failed",
		}
	}
	billingApplied, billingErr := service.SettleMidjourneyTaskBilling(relayInfo, midjourneyTask, billingPrepared)
	if billingErr != nil {
		common.SysLog(common.LogText("error settling Midjourney quota: %s", billingErr.Error()))
	}
	if accepted {
		service.MarkRequestPolicySuccess(c, nil)
	}
	if billingApplied {
		billingChannelId := midjourneyTask.GetBillingChannelId()
		tokenName := c.GetString("token_name")
		logContent := []*common.Message{common.NewMessage("Model fixed price {{model_price}}, group ratio {{group_ratio}}, action {{action}}, ID {{id}}", map[string]any{
			"model_price": fmt.Sprintf("%.2f", priceData.ModelPrice),
			"group_ratio": fmt.Sprintf("%.2f", priceData.GroupRatioInfo.GroupRatio),
			"action":      midjRequest.Action,
			"id":          midjResponse.Result,
		})}
		other := service.GenerateMjOtherInfo(relayInfo, priceData)
		service.AppendRelayLogAdminInfo(c, relayInfo, other)
		model.RecordConsumeLog(c, relayInfo.UserId, model.RecordConsumeLogParams{
			ChannelId: billingChannelId,
			ModelName: modelName,
			TokenName: tokenName,
			Quota:     midjourneyTask.Quota,
			Content:   logContent,
			TokenId:   midjourneyTask.TokenId,
			Group:     relayInfo.UsingGroup,
			Other:     other,
		})
		model.UpdateUserUsedQuotaAndRequestCount(relayInfo.UserId, midjourneyTask.Quota)
		model.UpdateChannelUsedQuota(billingChannelId, midjourneyTask.Quota)
	}

	if midjResponse.Code == 22 { //22-排队中，说明任务已存在
		//修改返回值
		newBody := strings.Replace(string(responseBody), `"code":22`, `"code":1`, -1)
		responseBody = []byte(newBody)
	}
	c.Writer.WriteHeader(midjResponseWithStatus.StatusCode)

	_, err = io.WriteString(c.Writer, common.PublicErrorFieldsJSON(string(responseBody)))
	if err != nil {
		return &dto.MidjourneyResponse{
			Code:        4,
			Description: "copy_response_body_failed",
		}
	}
	return nil
}

func getMjRequestPath(path string) string {
	requestURL := path
	if strings.Contains(requestURL, "/mj-") {
		urls := strings.Split(requestURL, "/mj/")
		if len(urls) < 2 {
			return requestURL
		}
		requestURL = "/mj/" + urls[1]
	}
	return requestURL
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

func submitRetailMJ(c *gin.Context, info *relaycommon.RelayInfo) *dto.MidjourneyResponse {
	fail := func(msg string) *dto.MidjourneyResponse {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, msg)
	}
	site := model.RequestSite(c.Request.Context())
	if domain.Current() != domain.Retail || site == nil || site.Kind != model.SiteRetail || info == nil || info.BillingSource == service.BillingSourceSubscription {
		return fail("invalid_request")
	}
	info.InitChannelMeta(c)
	// Normalize the final plugin-processed JSON before resolving task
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
