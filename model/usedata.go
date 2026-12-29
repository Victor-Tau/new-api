package model

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// QuotaData 柱状图数据
type QuotaData struct {
	Id                  int    `json:"id"`
	UserID              int    `json:"user_id" gorm:"index"`
	Username            string `json:"username" gorm:"index:idx_qdt_model_user_name,priority:2;size:64;default:''"`
	ModelName           string `json:"model_name" gorm:"index:idx_qdt_model_user_name,priority:1;size:64;default:''"`
	CreatedAt           int64  `json:"created_at" gorm:"bigint;index:idx_qdt_created_at,priority:2"`
	UseGroup            string `json:"use_group" gorm:"index;size:64;default:''"`
	TokenID             int    `json:"token_id" gorm:"index;default:0"`
	ChannelID           int    `json:"channel_id" gorm:"index;default:0"`
	TokenUsed           int    `json:"token_used" gorm:"default:0"`
	Count               int    `json:"count" gorm:"default:0"`
	Quota               int    `json:"quota" gorm:"default:0"`
	CacheReadTokens     int64  `json:"cache_read_tokens" gorm:"default:0"`
	CacheCreationTokens int64  `json:"cache_creation_tokens" gorm:"default:0"`
}

type QuotaDataLogParams struct {
	UserID              int
	Username            string
	ModelName           string
	Quota               int
	CreatedAt           int64
	TokenUsed           int
	CacheReadTokens     int64
	CacheCreationTokens int64
	UseGroup            string
	TokenID             int
	ChannelID           int
}

// StartQuotaDataUpdater serializes the periodic and final saves. The shutdown
// budget also covers a periodic write already in flight when shutdown starts.
func StartQuotaDataUpdater() func(context.Context) error {
	ctx, cancel := context.WithCancel(context.Background())
	stop, done := make(chan struct{}), make(chan struct{})
	var finalErr error
	go func() {
		defer close(done)
		for {
			if common.DataExportEnabled {
				_ = saveQuotaDataCache(ctx)
			}
			select {
			case <-stop:
				if common.DataExportEnabled {
					finalErr = saveQuotaDataCache(ctx)
				}
				return
			case <-time.After(time.Duration(max(1, common.DataExportInterval)) * time.Minute):
			}
		}
	}()
	return func(deadline context.Context) error {
		defer cancel()
		close(stop)
		if err := common.WaitForShutdown(deadline, done); err != nil {
			return err
		}
		return finalErr
	}
}

var CacheQuotaData = make(map[string]*QuotaData)
var CacheQuotaDataLock = sync.Mutex{}
var quotaDataFlushLock sync.Mutex

func logQuotaDataCache(quotaData *QuotaData) {
	key := fmt.Sprintf("%d\x00%s\x00%s\x00%d\x00%s\x00%d\x00%d",
		quotaData.UserID,
		quotaData.Username,
		quotaData.ModelName,
		quotaData.CreatedAt,
		quotaData.UseGroup,
		quotaData.TokenID,
		quotaData.ChannelID,
	)
	CacheQuotaDataLock.Lock()
	defer CacheQuotaDataLock.Unlock()
	cachedQuotaData, ok := CacheQuotaData[key]
	if ok {
		cachedQuotaData.Count += quotaData.Count
		cachedQuotaData.Quota += quotaData.Quota
		cachedQuotaData.TokenUsed += quotaData.TokenUsed
		cachedQuotaData.CacheReadTokens += quotaData.CacheReadTokens
		cachedQuotaData.CacheCreationTokens += quotaData.CacheCreationTokens
		return
	}
	CacheQuotaData[key] = quotaData
}

func LogQuotaData(params QuotaDataLogParams) {
	// 只精确到小时
	createdAt := params.CreatedAt - (params.CreatedAt % 3600)
	quotaData := &QuotaData{
		UserID:              params.UserID,
		Username:            params.Username,
		ModelName:           params.ModelName,
		CreatedAt:           createdAt,
		UseGroup:            params.UseGroup,
		TokenID:             params.TokenID,
		ChannelID:           params.ChannelID,
		Count:               1,
		Quota:               params.Quota,
		TokenUsed:           params.TokenUsed,
		CacheReadTokens:     max(0, params.CacheReadTokens),
		CacheCreationTokens: max(0, params.CacheCreationTokens),
	}

	logQuotaDataCache(quotaData)
}

func SaveQuotaDataCache() {
	_ = saveQuotaDataCache(context.Background())
}

func saveQuotaDataCache(ctx context.Context) error {
	// A shutdown flush must follow any periodic flush, including its retries.
	// Request writers only take the cache lock, never the flush lock.
	quotaDataFlushLock.Lock()
	defer quotaDataFlushLock.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}

	CacheQuotaDataLock.Lock()
	pending := CacheQuotaData
	CacheQuotaData = make(map[string]*QuotaData)
	CacheQuotaDataLock.Unlock()
	if len(pending) == 0 {
		return nil
	}

	saved, retained := 0, 0
	var firstErr error
	for _, delta := range pending {
		retry, err := persistQuotaData(ctx, delta)
		if err == nil {
			saved++
			continue
		}
		if firstErr == nil {
			firstErr = err
		}
		if retry {
			logQuotaDataCache(delta)
			retained++
		} else {
			common.SysError(common.LogText("dashboard commit uncertain: user_id=%d, token_id=%d, channel_id=%d, model=%q, group=%q, hour=%d, requests=%d, delta_quota=%d, error=%v",
				delta.UserID, delta.TokenID, delta.ChannelID, delta.ModelName, delta.UseGroup, delta.CreatedAt, delta.Count, delta.Quota, err))
		}
	}
	dashboardSaved.Add(int64(saved))
	dashboardRetried.Add(int64(retained))
	dashboardUncertain.Add(int64(len(pending) - saved - retained))
	if firstErr != nil {
		common.SysError(common.LogText("dashboard save failed: retrying %d records, commit uncertain for %d records: %v", retained, len(pending)-saved-retained, firstErr))
	}
	common.SysLog(common.LogText("saved dashboard data, %d records", saved))
	return firstErr
}

func persistQuotaData(ctx context.Context, quotaData *QuotaData) (retry bool, err error) {
	if err := ctx.Err(); err != nil {
		return true, err
	}
	db := DB.WithContext(ctx)
	// Historical rows can share the same dimensions. Increment exactly
	// one row so that SUM over the bucket only counts the new usage once.
	var existing QuotaData
	err = db.Select("id").
		Where("user_id = ? and username = ? and model_name = ? and created_at = ? and use_group = ? and token_id = ? and channel_id = ?",
			quotaData.UserID, quotaData.Username, quotaData.ModelName, quotaData.CreatedAt, quotaData.UseGroup, quotaData.TokenID, quotaData.ChannelID).
		Order("id").Limit(1).Find(&existing).Error
	if err != nil {
		return true, err
	}

	// A failed COMMIT may already have applied the increment. Only replay
	// failures that occurred before attempting to commit.
	retry = true
	err = db.Transaction(func(tx *gorm.DB) error {
		var result *gorm.DB
		if existing.Id == 0 {
			row := *quotaData
			result = tx.Create(&row)
		} else {
			result = tx.Model(&existing).Updates(map[string]any{
				"count":                 gorm.Expr("count + ?", quotaData.Count),
				"quota":                 gorm.Expr("quota + ?", quotaData.Quota),
				"token_used":            gorm.Expr("token_used + ?", quotaData.TokenUsed),
				"cache_read_tokens":     gorm.Expr("cache_read_tokens + ?", quotaData.CacheReadTokens),
				"cache_creation_tokens": gorm.Expr("cache_creation_tokens + ?", quotaData.CacheCreationTokens),
			})
		}
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		retry = false
		return nil
	})
	return retry, err
}

func GetQuotaDataByUsername(username string, startTime int64, endTime int64) (quotaData []*QuotaData, err error) {
	var quotaDatas []*QuotaData
	// 从quota_data表中查询数据
	err = DB.Table("quota_data").
		Select("user_id, username, model_name, created_at, sum(count) as count, sum(quota) as quota, sum(token_used) as token_used, sum(cache_read_tokens) as cache_read_tokens, sum(cache_creation_tokens) as cache_creation_tokens").
		Where("username = ? and created_at >= ? and created_at <= ?", username, startTime, endTime).
		Group("user_id, username, model_name, created_at").
		Find(&quotaDatas).Error
	return quotaDatas, err
}

func GetQuotaDataByUserId(userId int, startTime int64, endTime int64) (quotaData []*QuotaData, err error) {
	var quotaDatas []*QuotaData
	// 从quota_data表中查询数据
	err = DB.Table("quota_data").
		Select("user_id, username, model_name, created_at, sum(count) as count, sum(quota) as quota, sum(token_used) as token_used, sum(cache_read_tokens) as cache_read_tokens, sum(cache_creation_tokens) as cache_creation_tokens").
		Where("user_id = ? and created_at >= ? and created_at <= ?", userId, startTime, endTime).
		Group("user_id, username, model_name, created_at").
		Find(&quotaDatas).Error
	return quotaDatas, err
}

func GetQuotaDataGroupByUser(startTime int64, endTime int64) (quotaData []*QuotaData, err error) {
	var quotaDatas []*QuotaData
	err = DB.Table("quota_data").
		Select("username, created_at, sum(count) as count, sum(quota) as quota, sum(token_used) as token_used, sum(cache_read_tokens) as cache_read_tokens, sum(cache_creation_tokens) as cache_creation_tokens").
		Where("created_at >= ? and created_at <= ?", startTime, endTime).
		Group("username, created_at").
		Find(&quotaDatas).Error
	return quotaDatas, err
}

func GetAllQuotaDates(startTime int64, endTime int64, username string) (quotaData []*QuotaData, err error) {
	if username != "" {
		return GetQuotaDataByUsername(username, startTime, endTime)
	}
	var quotaDatas []*QuotaData
	// 从quota_data表中查询数据
	// only select model_name, sum(count) as count, sum(quota) as quota, model_name, created_at from quota_data group by model_name, created_at;
	//err = DB.Table("quota_data").Where("created_at >= ? and created_at <= ?", startTime, endTime).Find(&quotaDatas).Error
	err = DB.Table("quota_data").Select("model_name, sum(count) as count, sum(quota) as quota, sum(token_used) as token_used, sum(cache_read_tokens) as cache_read_tokens, sum(cache_creation_tokens) as cache_creation_tokens, created_at").Where("created_at >= ? and created_at <= ?", startTime, endTime).Group("model_name, created_at").Find(&quotaDatas).Error
	return quotaDatas, err
}
