package controller

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"

	"github.com/gin-gonic/gin"
)

// midjourneyPollSummary is the result recorded on a midjourney_poll system task
// row, summarizing one polling pass.
type midjourneyPollSummary struct {
	UnfinishedTasks int `json:"unfinished_tasks"`
	ChannelsScanned int `json:"channels_scanned"`
	NullTasksFailed int `json:"null_tasks_failed"`
}

// A failed poll never implies a failed task. Only the original relay
// receipt or a matched terminal provider result can move the wallet.
func runMidjourneyTaskUpdateOnce(ctx context.Context, report func(processed, total int)) midjourneyPollSummary {
	if domain.Current() != domain.Retail {
		return midjourneyPollSummary{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tasks := model.GetAllUnFinishTasks()
	channels := make(map[int]bool)
	for i, task := range tasks {
		if ctx.Err() != nil {
			break
		}
		channels[task.ChannelId] = true
		if report != nil {
			report(i, len(tasks))
		}
		if err := pollRetailMJ(ctx, task); err != nil && ctx.Err() == nil {
			logger.LogWarn(ctx, common.LogText("Get Task Do req error: %v", err))
		}
	}
	if report != nil && ctx.Err() == nil {
		report(len(tasks), len(tasks))
	}
	return midjourneyPollSummary{UnfinishedTasks: len(tasks), ChannelsScanned: len(channels)}
}

func pollRetailMJ(ctx context.Context, task *model.Midjourney) error {
	if task.Posting == model.MJReserved {
		if time.Since(time.UnixMilli(task.SubmitTime)) < 70*time.Second {
			return nil
		}
		op, err := service.NewMJOperation(task, "receipt")
		if err != nil {
			return err
		}
		reply, err := service.CallMJ(ctx, op)
		if err != nil {
			return err
		}
		won, err := service.ApplyMJReceipt(task, reply.Receipt)
		if err != nil || !won {
			return err
		}
	}
	if task.PendingAck {
		if task.Posting == model.MJAccepted && common.LogConsumeEnabled {
			if err := model.WriteMJLog(task, model.LogTypeConsume); err != nil {
				return err
			}
		}
		service.AckMJ(ctx, task)
		if task.PendingAck {
			return nil
		}
	}
	if task.PendingRefundLog {
		return model.WriteMJLog(task, model.LogTypeRefund)
	}
	if task.Posting != model.MJAccepted || task.Progress == "100%" {
		return nil
	}
	op, err := service.NewMJOperation(task, "poll")
	if err != nil {
		return err
	}
	reply, err := service.CallMJ(ctx, op)
	if err != nil {
		return err
	}
	item := reply.Task
	if item == nil || item.MjId != task.UpstreamID {
		return model.ErrSiteMismatch
	}
	switch item.Status {
	case "SUCCESS", "FAILURE":
		item.Progress = "100%"
	case "NOT_START", "SUBMITTED", "IN_PROGRESS", "QUEUED", "WAITING", "MODAL":
		if item.Progress == "100%" {
			return nil
		}
	default:
		return nil
	}
	if !checkMjTaskNeedUpdate(task, *item) {
		return nil
	}
	task.Code = 1
	task.Status, task.Progress, task.PromptEn, task.State = item.Status, item.Progress, item.PromptEn, item.State
	task.StartTime, task.FinishTime = item.StartTime, item.FinishTime
	task.ImageUrl, task.VideoUrl, task.FailReason = item.ImageUrl, item.VideoUrl, common.PublicErrorText(item.FailReason)
	if item.VideoUrls != nil {
		task.VideoUrls = common.GetJsonString(item.VideoUrls)
	}
	if item.Properties != nil {
		task.Properties = common.GetJsonString(item.Properties)
	}
	if item.Buttons != nil {
		task.Buttons = common.GetJsonString(item.Buttons)
	}
	won, err := model.PostMidjourney(task, model.MJAccepted, item.Status != "FAILURE")
	if err != nil || !won {
		return err
	}
	if task.PendingRefundLog {
		return model.WriteMJLog(task, model.LogTypeRefund)
	}
	return nil
}

func checkMjTaskNeedUpdate(oldTask *model.Midjourney, newTask dto.MidjourneyDto) bool {
	if oldTask.Code != 1 {
		return true
	}
	if oldTask.Progress != newTask.Progress {
		return true
	}
	if oldTask.PromptEn != newTask.PromptEn {
		return true
	}
	if oldTask.State != newTask.State {
		return true
	}
	if oldTask.SubmitTime != newTask.SubmitTime {
		return true
	}
	if oldTask.StartTime != newTask.StartTime {
		return true
	}
	if oldTask.FinishTime != newTask.FinishTime {
		return true
	}
	if oldTask.ImageUrl != newTask.ImageUrl {
		return true
	}
	if oldTask.Status != newTask.Status {
		return true
	}
	if oldTask.FailReason != newTask.FailReason {
		return true
	}
	if oldTask.FinishTime != newTask.FinishTime {
		return true
	}
	if oldTask.Progress != "100%" && newTask.FailReason != "" {
		return true
	}
	// 检查 VideoUrl 是否需要更新
	if oldTask.VideoUrl != newTask.VideoUrl {
		return true
	}
	// 检查 VideoUrls 是否需要更新
	if newTask.VideoUrls != nil && len(newTask.VideoUrls) > 0 {
		newVideoUrlsStr, _ := common.Marshal(newTask.VideoUrls)
		if oldTask.VideoUrls != string(newVideoUrlsStr) {
			return true
		}
	} else if oldTask.VideoUrls != "" {
		// 如果新数据没有 VideoUrls 但旧数据有，需要更新（清空）
		return true
	}

	return false
}

func GetAllMidjourney(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)

	// 解析其他查询参数
	queryParams := model.TaskQueryParams{
		ChannelID:      c.Query("channel_id"),
		MjID:           c.Query("mj_id"),
		StartTimestamp: c.Query("start_timestamp"),
		EndTimestamp:   c.Query("end_timestamp"),
	}

	items := model.GetAllTasks(pageInfo.GetStartIdx(), pageInfo.GetPageSize(), queryParams)
	total := model.CountAllTasks(queryParams)

	for _, midjourney := range items {
		midjourney.FailReason = common.PublicErrorText(midjourney.FailReason)
		midjourney.Description = common.PublicErrorText(midjourney.Description)
		if setting.MjForwardUrlEnabled {
			midjourney.ImageUrl = service.MJImageURL(midjourney)
		}
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(items)
	common.ApiSuccess(c, pageInfo)
}

func GetUserMidjourney(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)

	userId := c.GetInt("id")

	queryParams := model.TaskQueryParams{
		MjID:           c.Query("mj_id"),
		StartTimestamp: c.Query("start_timestamp"),
		EndTimestamp:   c.Query("end_timestamp"),
	}

	items := model.GetAllUserTask(userId, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), queryParams)
	total := model.CountAllUserTask(userId, queryParams)

	for _, midjourney := range items {
		midjourney.FailReason = common.PublicErrorText(midjourney.FailReason)
		midjourney.Description = common.PublicErrorText(midjourney.Description)
		if setting.MjForwardUrlEnabled {
			midjourney.ImageUrl = service.MJImageURL(midjourney)
		}
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(items)
	common.ApiSuccess(c, pageInfo)
}
