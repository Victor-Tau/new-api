package model

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
)

type Midjourney struct {
	PlanID           string `json:"-"`
	ProviderBinding  string `json:"-"`
	RefundAmount     int    `json:"-"`
	PendingRefundLog bool   `json:"-"`
	SiteID           int    `json:"-" gorm:"uniqueIndex:idx_mj_public_id,where:site_id > 0"`
	UpstreamID       string `json:"-"`
	RequestID        string `json:"-"`
	ChannelVariant   string `json:"-"`
	PolicyVersion    int64  `json:"-"`
	KeySlot          int    `json:"-"`
	ModelName        string `json:"-"`
	Group            string `json:"-"`
	PriceSnapshot    string `json:"-"`
	Posting          string `json:"-" gorm:"index"`
	PendingAck       bool   `json:"-"`
	Id               int    `json:"id"`
	Code             int    `json:"code"`
	UserId           int    `json:"user_id" gorm:"index"`
	Action           string `json:"action" gorm:"type:varchar(40);index"`
	MjId             string `json:"mj_id" gorm:"index;uniqueIndex:idx_mj_public_id,where:site_id > 0"`
	Prompt           string `json:"prompt"`
	PromptEn         string `json:"prompt_en"`
	Description      string `json:"description"`
	State            string `json:"state"`
	SubmitTime       int64  `json:"submit_time" gorm:"index"`
	StartTime        int64  `json:"start_time" gorm:"index"`
	FinishTime       int64  `json:"finish_time" gorm:"index"`
	ImageUrl         string `json:"image_url"`
	VideoUrl         string `json:"video_url"`
	VideoUrls        string `json:"video_urls"`
	Status           string `json:"status" gorm:"type:varchar(20);index"`
	Progress         string `json:"progress" gorm:"type:varchar(30);index"`
	FailReason       string `json:"fail_reason"`
	ChannelId        int    `json:"channel_id"`
	Quota            int    `json:"quota"`
	Buttons          string `json:"buttons"`
	Properties       string `json:"properties"`

	TokenId          int `json:"-" gorm:"default:0"`
	BillingChannelId int `json:"-" gorm:"default:0"`
}

// TaskQueryParams 用于包含所有搜索条件的结构体，可以根据需求添加更多字段
type TaskQueryParams struct {
	ChannelID      string
	MjID           string
	StartTimestamp string
	EndTimestamp   string
}

func GetAllUserTask(userId int, startIdx int, num int, queryParams TaskQueryParams) []*Midjourney {
	var tasks []*Midjourney
	var err error

	// 初始化查询构建器
	query := DB.Where("user_id = ?", userId)

	if queryParams.MjID != "" {
		query = query.Where("mj_id = ?", queryParams.MjID)
	}
	if queryParams.StartTimestamp != "" {
		// 假设您已将前端传来的时间戳转换为数据库所需的时间格式，并处理了时间戳的验证和解析
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != "" {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}

	// 获取数据
	err = query.Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error
	if err != nil {
		return nil
	}

	return tasks
}

func GetAllTasks(startIdx int, num int, queryParams TaskQueryParams) []*Midjourney {
	var tasks []*Midjourney
	var err error

	// 初始化查询构建器
	query := DB

	// 添加过滤条件
	if queryParams.ChannelID != "" {
		query = query.Where("channel_id = ?", queryParams.ChannelID)
	}
	if queryParams.MjID != "" {
		query = query.Where("mj_id = ?", queryParams.MjID)
	}
	if queryParams.StartTimestamp != "" {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != "" {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}

	// 获取数据
	err = query.Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error
	if err != nil {
		return nil
	}

	return tasks
}

func GetAllUnFinishTasks() []*Midjourney {
	var tasks []*Midjourney
	var err error
	// get all tasks progress is not 100%
	err = DB.Where("progress != ? OR pending_ack = true OR pending_refund_log = true", "100%").Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

// HasUnfinishedMidjourneyTasks reports whether at least one Midjourney task is
// still in progress. It is a cheap existence check (LIMIT 1) used to decide
// whether the midjourney_poll system task needs to run; when no task is pending
// the scheduler skips creating a row entirely.
func HasUnfinishedMidjourneyTasks() bool {
	var id int
	err := DB.Model(&Midjourney{}).
		Where("progress != ? OR pending_ack = true OR pending_refund_log = true", "100%").
		Limit(1).
		Pluck("id", &id).Error
	return err == nil && id != 0
}

func GetByOnlyMJId(mjId string) *Midjourney {
	var mj *Midjourney
	var err error
	err = DB.Where("mj_id = ?", mjId).First(&mj).Error
	if err != nil {
		return nil
	}
	return mj
}

func GetByMJId(userId int, mjId string) *Midjourney {
	var mj *Midjourney
	var err error
	err = DB.Where("user_id = ? and mj_id = ?", userId, mjId).First(&mj).Error
	if err != nil {
		return nil
	}
	return mj
}

func GetByMJIds(userId int, mjIds []string) []*Midjourney {
	var mj []*Midjourney
	var err error
	err = DB.Where("user_id = ? and mj_id in (?)", userId, mjIds).Find(&mj).Error
	if err != nil {
		return nil
	}
	return mj
}

func GetMjByuId(id int) *Midjourney {
	var mj *Midjourney
	var err error
	err = DB.Where("id = ?", id).First(&mj).Error
	if err != nil {
		return nil
	}
	return mj
}

func UpdateProgress(id int, progress string) error {
	return DB.Model(&Midjourney{}).Where("id = ?", id).Update("progress", progress).Error
}

func (midjourney *Midjourney) Insert() error {
	var err error
	err = DB.Create(midjourney).Error
	return err
}

func (midjourney *Midjourney) Update() error {
	var err error
	err = DB.Save(midjourney).Error
	return err
}

func (midjourney *Midjourney) UpdateBillingState() error {
	return DB.Model(midjourney).
		Select("quota", "token_id", "billing_channel_id").
		Updates(midjourney).Error
}

func (midjourney *Midjourney) GetBillingChannelId() int {
	if midjourney.BillingChannelId > 0 {
		return midjourney.BillingChannelId
	}
	return midjourney.ChannelId
}

// UpdateWithStatus performs a conditional UPDATE guarded by fromStatus (CAS).
// Returns (true, nil) if this caller won the update, (false, nil) if
// another process already moved the task out of fromStatus.
// UpdateWithStatus performs a conditional UPDATE guarded by fromStatus (CAS).
// Uses Model().Select("*").Updates() to avoid GORM Save()'s INSERT fallback.
func (midjourney *Midjourney) UpdateWithStatus(fromStatus string) (bool, error) {
	result := DB.Model(midjourney).Where("status = ?", fromStatus).Select("*").Updates(midjourney)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

func MjBulkUpdate(mjIds []string, params map[string]any) error {
	return DB.Model(&Midjourney{}).
		Where("mj_id in (?)", mjIds).
		Updates(params).Error
}

func MjBulkUpdateByTaskIds(taskIDs []int, params map[string]any) error {
	return DB.Model(&Midjourney{}).
		Where("id in (?)", taskIDs).
		Updates(params).Error
}

// CountAllTasks returns total midjourney tasks for admin query
func CountAllTasks(queryParams TaskQueryParams) int64 {
	var total int64
	query := DB.Model(&Midjourney{})
	if queryParams.ChannelID != "" {
		query = query.Where("channel_id = ?", queryParams.ChannelID)
	}
	if queryParams.MjID != "" {
		query = query.Where("mj_id = ?", queryParams.MjID)
	}
	if queryParams.StartTimestamp != "" {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != "" {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	_ = query.Count(&total).Error
	return total
}

// CountAllUserTask returns total midjourney tasks for user
func CountAllUserTask(userId int, queryParams TaskQueryParams) int64 {
	var total int64
	query := DB.Model(&Midjourney{}).Where("user_id = ?", userId)
	if queryParams.MjID != "" {
		query = query.Where("mj_id = ?", queryParams.MjID)
	}
	if queryParams.StartTimestamp != "" {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != "" {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	_ = query.Count(&total).Error
	return total
}

// Midjourney is a retail wallet operation. MjId is the public task and
// settlement identifier. UpstreamID is private and never used for ownership.
const (
	MJReserved = "reserved"
	MJAccepted = "accepted"
	MJRejected = "rejected"
	MJRefunded = "refunded"
)

// ReserveMidjourney persists the exact payer and price before the only
// possible upstream submission. An interrupted request stays reserved.
func ReserveMidjourney(site *Site, task *Midjourney) error {
	if site == nil || site.Kind != SiteRetail || site.Status != "active" || task == nil ||
		task.Id != 0 || site.ID != task.SiteID || task.SiteID <= 0 || task.UserId <= 0 || task.ChannelId <= 0 ||
		task.TokenId <= 0 || task.Quota < 0 || task.Quota > common.MaxQuota || task.RequestID == "" || task.PlanID == "" ||
		task.ChannelVariant == "" || task.PolicyVersion <= 0 || task.PriceSnapshot == "" || task.ModelName == "" ||
		task.MjId == "" || task.UpstreamID != "" || common.RedisEnabled || common.BatchUpdateEnabled {
		return ErrSiteMismatch
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := lockForUpdate(tx).Select("id", "quota", accountRoleColumn(), "account_type", "organization_id", "status").First(&user, task.UserId).Error; err != nil {
			return err
		}
		if user.Status != common.UserStatusEnabled || user.Role != common.RoleCommonUser || user.AccountType != AccountPersonal || user.OrganizationID != 0 || user.Quota < task.Quota {
			return errors.New("Midjourney wallet unavailable")
		}
		var token Token
		if err := lockForUpdate(tx).Where("site_id = ? AND user_id = ? AND organization_id = 0", site.ID, task.UserId).First(&token, task.TokenId).Error; err != nil {
			return err
		}
		if token.Status != common.TokenStatusEnabled || token.ExpiredTime != -1 && token.ExpiredTime <= time.Now().Unix() ||
			!token.UnlimitedQuota && token.AvailableQuota() < int64(task.Quota) {
			return ErrTokenInvalid
		}
		if err := applyUserQuotaDelta(tx, task.UserId, -task.Quota); err != nil {
			return err
		}
		if err := applyTokenQuotaDelta(tx, task.TokenId, -task.Quota); err != nil {
			return err
		}
		task.Posting, task.Status, task.Progress = MJReserved, "SUBMITTING", "0%"
		task.BillingChannelId = task.ChannelId
		return tx.Create(task).Error
	})
}

// PostMidjourney advances the task and its wallet, key and counters together.
// A late poll cannot overwrite a terminal result or repeat a refund.
func PostMidjourney(task *Midjourney, from string, accepted bool) (bool, error) {
	var won bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		var row Midjourney
		if err := lockForUpdate(tx).Where("id = ? AND site_id = ? AND mj_id = ?", task.Id, task.SiteID, task.MjId).Take(&row).Error; err != nil {
			return err
		}
		if row.Posting != from || row.Progress == "100%" {
			return nil
		}
		if row.SiteID <= 0 || row.Quota < 0 || row.Quota > common.MaxQuota || row.UserId != task.UserId || row.TokenId != task.TokenId || row.ChannelId != task.ChannelId || row.Quota != task.Quota {
			return ErrSiteMismatch
		}
		var usage, requests int
		switch from {
		case MJReserved:
			task.PendingAck = true
			if accepted {
				if task.UpstreamID == "" && task.Progress != "100%" {
					return ErrSiteMismatch
				}
				task.Posting = MJAccepted
				usage, requests = row.Quota, 1
			} else {
				task.Posting = MJRejected
			}
		case MJAccepted:
			if task.UpstreamID == "" || row.UpstreamID != task.UpstreamID {
				return ErrSiteMismatch
			}
			if !accepted {
				task.Posting = MJRefunded
				usage = -row.Quota
				task.RefundAmount, task.PendingRefundLog = row.Quota, row.Quota > 0
			} else {
				task.Posting = MJAccepted
			}
		default:
			return ErrSiteMismatch
		}
		if !accepted {
			if err := increaseUserQuota(tx.Unscoped(), row.UserId, row.Quota); err != nil {
				return err
			}
			scope := tx.Unscoped().Where("user_id = ? AND site_id = ? AND organization_id = 0", row.UserId, row.SiteID)
			if err := applyTokenQuotaDelta(scope, row.TokenId, row.Quota); err != nil {
				return err
			}
			task.Quota, task.Status, task.Progress = 0, "FAILURE", "100%"
		}
		if err := updateUserQuotaUsedQuotaAndRequestCount(tx.Unscoped(), row.UserId, 0, usage, requests); err != nil {
			return err
		}
		if err := updateChannelUsedQuota(tx, row.ChannelId, usage); err != nil {
			return err
		}
		if err := tx.Model(&row).Select("posting", "refund_amount", "pending_refund_log", "pending_ack", "upstream_id", "key_slot", "provider_binding", "code", "status", "quota", "progress", "description", "prompt_en", "state", "start_time", "finish_time", "image_url", "video_url", "video_urls", "buttons", "properties", "fail_reason").Updates(task).Error; err != nil {
			return err
		}
		won = true
		return nil
	})
	return won && err == nil, err
}

// The log store can be separate. A crash after posting leaves the durable
// acknowledgement or refund log marker until the original event is visible.
func WriteMJLog(task *Midjourney, kind int) error {
	if task.SiteID <= 0 || task.MjId == "" || task.RequestID == "" {
		return ErrSiteMismatch
	}
	other := NewLogOther()
	other.SetPublic("task_id", task.MjId)
	var price types.PriceData
	if common.UnmarshalJsonStr(task.PriceSnapshot, &price) == nil {
		paid := task.Quota
		if kind == LogTypeRefund {
			paid = task.RefundAmount
		}
		other.RecordRetailPerCall(price, paid)
	}
	row := &Log{SiteID: task.SiteID, UserId: task.UserId, TokenId: task.TokenId, ChannelId: task.ChannelId, ModelName: task.ModelName,
		Type: kind, RequestId: task.RequestID, CreatedAt: task.SubmitTime / 1000, Group: task.Group, Quota: task.Quota}
	row.Username, _ = GetUsernameById(task.UserId, false)
	if token, err := GetTokenByIds(task.TokenId, task.UserId); err == nil {
		row.TokenName = token.Name
	}
	if kind == LogTypeConsume && task.Posting == MJAccepted {
		row.Other = other.JSONString()
		return RecordSharedRetailLog(task.MjId, row)
	}
	if kind != LogTypeRefund || task.Posting != MJRefunded || task.RefundAmount <= 0 {
		return ErrSiteMismatch
	}
	row.Quota = task.RefundAmount
	row.CreatedAt = time.Now().Unix()
	other.SetPublic("reason", "Composition failed")
	row.Other = other.JSONString()
	if err := LOG_DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(58842, hashtext(?))", task.MjId).Error; err != nil {
			return err
		}
		var prior Log
		result := tx.Where("site_id = ? AND request_id = ? AND type = ?", row.SiteID, row.RequestId, kind).Limit(1).Find(&prior)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return tx.Create(row).Error
		}
		if prior.UserId != row.UserId || prior.TokenId != row.TokenId || prior.ChannelId != row.ChannelId || prior.Quota != row.Quota {
			return ErrOrganizationConflict
		}
		return nil
	}); err != nil {
		return err
	}
	return DB.Model(&Midjourney{}).Where("id = ? AND site_id = ? AND mj_id = ? AND posting = ?", task.Id, task.SiteID, task.MjId, MJRefunded).Update("pending_refund_log", false).Error
}
