package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"

	"gorm.io/gorm"
)

func applyExplicitLogTextFilter(tx *gorm.DB, column string, value string) (*gorm.DB, error) {
	if value == "" {
		return tx, nil
	}
	if strings.Contains(value, "%") {
		condition, pattern, err := buildLogLikeCondition(column, value)
		if err != nil {
			return nil, err
		}
		return tx.Where(condition, pattern), nil
	}
	return tx.Where(column+" = ?", value), nil
}

func buildLogLikeCondition(column string, value string) (string, string, error) {
	pattern, err := sanitizeLikePattern(value)
	if err != nil {
		return "", "", err
	}
	return column + " LIKE ? ESCAPE '!'", pattern, nil
}

type Log struct {
	// Source is assigned only by the authenticated platform aggregator.
	Source string `json:"source,omitempty" gorm:"-"`
	// NULL event IDs keep legacy and personal rows outside the unique
	// organization delivery constraint on both new and upgraded databases.
	OrganizationEventID *string `json:"organization_event_id,omitempty" gorm:"size:64;uniqueIndex:idx_log_organization_event"`
	SiteID              int     `json:"site_id,omitempty" gorm:"index:idx_log_site_user_time,priority:1"`
	OrganizationID      int     `json:"organization_id,omitempty" gorm:"index:idx_logs_org_time,priority:1;index:idx_logs_org_member_time,priority:1"`
	MemberID            int     `json:"member_id,omitempty" gorm:"index:idx_logs_org_member_time,priority:2"`
	ModelGroupID        int     `json:"model_group_id,omitempty"`
	ContractID          int     `json:"contract_id,omitempty"`
	ContractVersion     int64   `json:"contract_version,omitempty"`
	ChargeID            string  `json:"charge_id,omitempty" gorm:"size:128"`
	Id                  int     `json:"id" gorm:"index:idx_created_at_id,priority:2;index:idx_user_id_id,priority:2"`
	UserId              int     `json:"user_id" gorm:"index;index:idx_user_id_id,priority:1;index:idx_log_site_user_time,priority:2"`
	CreatedAt           int64   `json:"created_at" gorm:"bigint;index:idx_created_at_id,priority:1;index:idx_created_at_type;index:idx_logs_org_time,priority:2;index:idx_logs_org_member_time,priority:3;index:idx_log_site_user_time,priority:3"`
	Type                int     `json:"type" gorm:"index:idx_created_at_type"`
	Content             string  `json:"content"`
	Username            string  `json:"username" gorm:"index;index:index_username_model_name,priority:2;default:''"`
	TokenName           string  `json:"token_name" gorm:"index;default:''"`
	ModelName           string  `json:"model_name" gorm:"index;index:index_username_model_name,priority:1;default:''"`
	Quota               int     `json:"quota" gorm:"default:0"`
	PromptTokens        int     `json:"prompt_tokens" gorm:"default:0"`
	CompletionTokens    int     `json:"completion_tokens" gorm:"default:0"`
	UseTime             int     `json:"use_time" gorm:"default:0"`
	IsStream            bool    `json:"is_stream"`
	ChannelId           int     `json:"channel" gorm:"index"`
	ChannelName         string  `json:"channel_name" gorm:"->"`
	TokenId             int     `json:"token_id" gorm:"default:0;index"`
	Group               string  `json:"group" gorm:"index"`
	Ip                  string  `json:"ip" gorm:"index;default:''"`
	RequestId           string  `json:"request_id,omitempty" gorm:"type:varchar(64);index:idx_logs_request_id;default:''"`
	InboundSessionID    string  `json:"inbound_session_id,omitempty" gorm:"type:varchar(256)"`
	UpstreamRequestId   string  `json:"upstream_request_id,omitempty" gorm:"type:varchar(128);index:idx_logs_upstream_request_id;default:''"`
	Other               string  `json:"other"`
}

// don't use iota, avoid change log type value
const (
	LogTypeUnknown = 0
	LogTypeTopup   = 1
	LogTypeConsume = 2
	LogTypeManage  = 3
	LogTypeSystem  = 4
	LogTypeError   = 5
	LogTypeRefund  = 6
	LogTypeLogin   = 7
	LogTypeRequest = 8
)

func ensureLogRequestId(log *Log) {
	if log != nil && log.RequestId == "" {
		log.RequestId = common.NewRequestId()
	}
}

var consumeLogWrites synchronousWrites[*Log]
var errRetryConsumeLog = errors.New("retry consume log individually")

func createLog(log *Log) error {
	ensureLogRequestId(log)
	if log.Type != LogTypeConsume {
		return LOG_DB.Create(log).Error
	}

	// Keep one user's logs in the same lane.
	lane := log.UserId % common.ConsumeLogLanes
	err := consumeLogWrites.submitWithin(lane, log, time.Duration(common.ConsumeLogWaitUS)*time.Microsecond, insertConsumeLogs)
	if err == errRetryConsumeLog {
		// A rolled-back INSERT may already have populated generated IDs.
		logFallbackItems.Add(1)
		log.Id = 0
		err = LOG_DB.Create(log).Error
	}
	if err != nil {
		logFailedItems.Add(1)
	}
	return err
}

func insertConsumeLogs(_ int, logs []*Log) error {
	if len(logs) == 1 {
		// Just one INSERT, with no associations or dependent writes.
		return LOG_DB.Session(&gorm.Session{SkipDefaultTransaction: true}).Create(logs[0]).Error
	}
	// Isolate malformed records by retrying individually only on a failed
	// statement. A COMMIT error can mean the batch was already persisted.
	committing := false
	err := LOG_DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&logs).Error; err != nil {
			return errRetryConsumeLog
		}
		committing = true
		return nil
	})
	if err != nil && committing {
		logUncertainItems.Add(int64(len(logs)))
		for _, log := range logs {
			common.SysError(common.LogText("consume log commit uncertain: request_id=%q, user_id=%d, token_id=%d, channel_id=%d, quota=%d",
				log.RequestId, log.UserId, log.TokenId, log.ChannelId, log.Quota))
		}
	}
	return err
}

func assignDisplayLogIds(logs []*Log, startIdx int) {
	for i := range logs {
		logs[i].Id = startIdx + i + 1
	}
}

func formatUserLogs(logs []*Log, startIdx int) {
	for i := range logs {
		logs[i].ChannelName = ""
		logs[i].formatForViewer(logOtherVisibilityUser)
	}
	assignDisplayLogIds(logs, startIdx)
}

// FormatAdminLogs removes root-only diagnostics while retaining operational
// admin_info. Root callers must not pass their results through this formatter.
func FormatAdminLogs(logs []*Log) {
	for i := range logs {
		logs[i].formatForViewer(logOtherVisibilityAdmin)
	}
}

// FormatRootLogs normalizes legacy metadata into the current scoped shape
// without removing root-only diagnostics.
func FormatRootLogs(logs []*Log) {
	for i := range logs {
		logs[i].formatForViewer(logOtherVisibilityRoot)
	}
}

func (log *Log) formatForViewer(visibility logOtherVisibility) {
	if log.Type == LogTypeError || log.Type == LogTypeRefund {
		log.Content = common.PublicErrorText(log.Content)
	}
	log.Other = common.PublicErrorFieldsJSON(formatLogOtherJSON(log.Other, visibility, log.IsStream))
}

func GetLogByTokenId(tokenId int) (logs []*Log, err error) {
	// A shared API token does not grant access to another client's session ID.
	err = LOG_DB.Model(&Log{}).Omit("inbound_session_id").Where("token_id = ?", tokenId).Order("id desc").Limit(common.MaxRecentItems).Find(&logs).Error
	formatUserLogs(logs, 0)
	return logs, err
}

func RecordLog(userId int, logType int, content *common.Message) {
	if logType == LogTypeConsume && !common.LogConsumeEnabled {
		return
	}
	username, _ := GetUsernameById(userId, false)
	other := NewLogOther()
	log := &Log{
		UserId:    userId,
		Username:  username,
		CreatedAt: common.GetTimestamp(),
		Type:      logType,
		Content:   other.setContent([]*common.Message{content}),
		Other:     other.JSONString(),
	}
	err := createLog(log)
	if err != nil {
		common.SysLog(common.LogText("failed to record log: %s", err.Error()))
	}
}

// RecordLogWithAdminInfo stores operator metadata under other.admin_info and
// an optional, user-visible operation descriptor under other.op for localization.
func RecordLogWithAdminInfo(userId int, logType int, content string, adminInfo *AuditAdminInfo, operation *AuditOperation, request ...*gin.Context) {
	if logType == LogTypeConsume && !common.LogConsumeEnabled {
		return
	}
	username, _ := GetUsernameById(userId, false)
	log := &Log{
		UserId:    userId,
		Username:  username,
		CreatedAt: common.GetTimestamp(),
		Type:      logType,
		Content:   content,
	}
	if logType == LogTypeManage {
		var c *gin.Context
		if len(request) > 0 {
			c = request[0]
		}
		actorRole := 0
		if c != nil {
			actorRole = c.GetInt("role")
		}
		RecordAuditLog(c, AuditLog{UserId: userId, Username: username, ActorRole: actorRole, Category: AuditCategoryOperation, Content: content, Other: AuditOther{AdminInfo: adminInfo, Op: operation}, Success: true})
		return
	}
	if len(request) > 0 && request[0] != nil {
		log.RequestId = request[0].GetString(common.RequestIdKey)
	}
	if adminInfo != nil || operation != nil {
		data, err := common.Marshal(AuditOther{AdminInfo: adminInfo, Op: operation})
		if err != nil {
			common.SysError(common.LogText("failed to encode log admin info: %s", err.Error()))
			return
		}
		log.Other = string(data)
	}
	if err := createLog(log); err != nil {
		common.SysLog(common.LogText("failed to record log: %s", err.Error()))
	}
}

// RecordLoginLog writes new login events to the independent audit table.
// username 由调用方传入（登录流程已持有用户对象），避免额外的数据库查询。
// content 为英文兜底文本（用于导出）；action+params 供前端本地化渲染。
// other 包含 login_method、user_agent 等结构化信息。
func RecordLoginLog(userId, actorRole int, username string, content string, ip string, action string, params map[string]any, other AuditOther, request ...*gin.Context) {
	other.Op = &AuditOperation{Action: action, Params: params}
	var c *gin.Context
	if len(request) > 0 {
		c = request[0]
	}
	RecordAuditLog(c, AuditLog{UserId: userId, Username: username, ActorRole: actorRole, Category: AuditCategoryLogin, Action: action, Content: content, Ip: ip, Other: other, Success: true})
}

// RecordOperationAuditLog writes new operation/security events to the audit table.
// logUserId 为日志归属者，管理审计日志应归属实际操作者；目标资源/用户放入
// action params。username 内部按 logUserId 查询。content 为英文兜底文本（供导出使用）。
// action+params 写入 Other.op，供前端本地化渲染（普通用户可见，不含敏感信息）。
// adminInfo 存放操作者身份（写入 Other.admin_info，普通用户查询时剥离）；
// auditInfo 存放路由/方法/结果等中间件兜底信息（写入 Other.audit_info，普通用户查询时剥离）。
func RecordOperationAuditLog(logUserId, actorRole int, content string, ip string, action string, params map[string]any, adminInfo *AuditAdminInfo, auditInfo *AuditRequestInfo, request ...*gin.Context) {
	username := ""
	if adminInfo != nil && len(request) > 0 && request[0] != nil && request[0].Request != nil && mesh.Peer(request[0].Request.Context()) == domain.Platform {
		// Platform administrator IDs and local customer IDs can coincide.
		// Keep remote audit entries out of all self-service account queries.
		username = adminInfo.AdminUsername
		logUserId = -adminInfo.AdminID
	} else {
		username, _ = GetUsernameById(logUserId, false)
	}

	other := AuditOther{
		Op:        &AuditOperation{Action: action, Params: params},
		AdminInfo: adminInfo,
		AuditInfo: auditInfo,
	}
	var c *gin.Context
	if len(request) > 0 {
		c = request[0]
	}
	category := AuditCategoryOperation
	if adminInfo == nil {
		category = AuditCategorySecurity
	}
	status, success := 200, true
	if auditInfo != nil {
		status = auditInfo.Status
		success = auditInfo.Success
	}
	RecordAuditLog(c, AuditLog{UserId: logUserId, Username: username, ActorRole: actorRole, Category: category, Action: action, Content: content, Ip: ip, Status: status, Success: success, Other: other})
}

func RecordTopupLog(userId int, content *common.Message, callerIp string, paymentMethod string, callbackPaymentMethod string) {
	username, _ := GetUsernameById(userId, false)
	other := NewLogOther()
	other.MergeAdmin(map[string]any{
		"server_ip":               common.GetIp(),
		"caller_ip":               callerIp,
		"payment_method":          paymentMethod,
		"callback_payment_method": callbackPaymentMethod,
		"version":                 common.Version,
	})
	log := &Log{
		UserId:    userId,
		Username:  username,
		CreatedAt: common.GetTimestamp(),
		Type:      LogTypeTopup,
		Content:   other.setContent([]*common.Message{content}),
		Ip:        callerIp,
		Other:     other.JSONString(),
	}
	err := createLog(log)
	if err != nil {
		common.SysLog(common.LogText("failed to record topup log: %s", err.Error()))
	}
}

// Backfilled personal history may have no site. For current HTTP requests
// the trusted ingress site is authoritative. Organization charges are written
// only by the ledger replay worker, never a second time through personal stats.
func scopeRequestLog(c *gin.Context, row *Log) bool {
	if c.Request == nil {
		return true
	}
	site := RequestSite(c.Request.Context())
	if site == nil {
		return true
	}
	row.SiteID = site.ID
	if site.Kind != SiteOrganization {
		return true
	}
	if row.Type == LogTypeConsume || DB == nil || LOG_DB == nil || site.OrganizationID == nil || row.UserId <= 0 || c.GetInt("id") != row.UserId {
		return false
	}
	var membership OrganizationMember
	if err := DB.Select("id").Where("user_id=? AND organization_id=?", row.UserId, *site.OrganizationID).Take(&membership).Error; err != nil {
		return false
	}
	row.OrganizationID, row.MemberID = *site.OrganizationID, membership.ID
	if raw, ok := c.Get("organization_candidate"); ok {
		if selected, ok := raw.(OrganizationCandidate); ok && selected.Contract.OrganizationID == row.OrganizationID &&
			selected.Route.ChannelID == row.ChannelId && selected.Route.Model == row.ModelName {
			row.ContractID, row.ContractVersion, row.ModelGroupID = selected.Contract.ID, selected.Contract.Version, selected.Group.ID
		}
	}
	return true
}

func RecordErrorLog(c *gin.Context, userId int, channelId int, modelName string, tokenName string, content string, tokenId int, useTimeSeconds int,
	isStream bool, group string, other *LogOther) {
	logger.LogInfo(c, common.LogText("record error log: userId=%d, channelId=%d, modelName=%s, tokenName=%s, content=%s", userId, channelId, modelName, tokenName, common.LocalLogPreview(content)))
	username := c.GetString("username")
	requestId := c.GetString(common.RequestIdKey)
	upstreamRequestId := c.GetString(common.UpstreamRequestIdKey)
	otherStr := other.JSONString()
	log := &Log{
		UserId:            userId,
		Username:          username,
		CreatedAt:         common.GetTimestamp(),
		Type:              LogTypeError,
		Content:           content,
		PromptTokens:      0,
		CompletionTokens:  0,
		TokenName:         tokenName,
		ModelName:         modelName,
		Quota:             0,
		ChannelId:         channelId,
		TokenId:           tokenId,
		UseTime:           useTimeSeconds,
		IsStream:          isStream,
		Group:             group,
		Ip:                c.ClientIP(),
		RequestId:         requestId,
		InboundSessionID:  common.InboundSessionID(c),
		UpstreamRequestId: upstreamRequestId,
		Other:             otherStr,
	}
	if !scopeRequestLog(c, log) {
		return
	}
	err := createLog(log)
	if err == nil {
		c.Set("request_logged", true)
	}
	if err != nil {
		logger.LogError(c, common.LogText("failed to record log: %s", err.Error()))
	}
}

// RecordUnmeteredRequest covers authenticated calls that have no settlement
// record (for example a selection failure, task lookup or waived call).
// Never capture query strings, bodies or unauthenticated token guesses.
func RecordUnmeteredRequest(c *gin.Context) {
	if c.GetBool("request_logged") || c.GetInt("id") <= 0 || LOG_DB == nil {
		return
	}
	if _, logged := c.Get(string(constant.ContextKeyConsumeLog)); logged && common.LogConsumeEnabled {
		return
	}
	row := &Log{Type: LogTypeRequest, Ip: c.ClientIP(), CreatedAt: common.GetTimestamp(), RequestId: c.GetString(common.RequestIdKey), UserId: c.GetInt("id"),
		Username: c.GetString("username"), TokenId: c.GetInt("token_id"), TokenName: c.GetString("token_name"),
		ModelName: c.GetString(string(constant.ContextKeyOriginalModel)), ChannelId: c.GetInt("channel_id"),
		Group: c.GetString(string(constant.ContextKeyUsingGroup)), IsStream: c.GetBool(string(constant.ContextKeyIsStream))}
	if !scopeRequestLog(c, row) || row.SiteID <= 0 {
		return
	}
	status := c.Writer.Status()
	if status >= 400 {
		row.Type = LogTypeError
	}
	other := NewLogOther()
	other.SetPublic("status_code", status)
	other.SetPublic("request_path", c.FullPath())
	row.Other = other.JSONString()
	if err := createLog(row); err != nil {
		logger.LogError(c, common.LogText("failed to record log: %s", err.Error()))
	}
}

type RecordConsumeLogParams struct {
	SharedAttemptID  string            `json:"-"`
	ChannelId        int               `json:"channel_id"`
	PromptTokens     int               `json:"prompt_tokens"`
	CompletionTokens int               `json:"completion_tokens"`
	ModelName        string            `json:"model_name"`
	TokenName        string            `json:"token_name"`
	Quota            int               `json:"quota"`
	Content          []*common.Message `json:"content"`
	TokenId          int               `json:"token_id"`
	UseTimeSeconds   int               `json:"use_time_seconds"`
	IsStream         bool              `json:"is_stream"`
	Group            string            `json:"group"`
	Other            *LogOther         `json:"other"`
}

func RecordConsumeLog(c *gin.Context, userId int, params RecordConsumeLogParams) {
	// Request plugin report hooks read what the request settled, whether or
	// not consume logs are kept.
	common.SetContextKey(c, constant.ContextKeyConsumeLog, &params)
	if !common.LogConsumeEnabled {
		return
	}
	if common.DebugEnabled {
		logger.LogDebug(c, "record consume log: userId=%d, params=%s", userId, common.GetJsonString(params))
	}
	username := c.GetString("username")
	requestId := c.GetString(common.RequestIdKey)
	upstreamRequestId := c.GetString(common.UpstreamRequestIdKey)
	createdAt := common.GetTimestamp()
	other := params.Other
	content := other.setContent(params.Content)
	otherStr := other.JSONString()
	log := &Log{
		UserId:            userId,
		Username:          username,
		CreatedAt:         createdAt,
		Type:              LogTypeConsume,
		Content:           content,
		PromptTokens:      params.PromptTokens,
		CompletionTokens:  params.CompletionTokens,
		TokenName:         params.TokenName,
		ModelName:         params.ModelName,
		Quota:             params.Quota,
		ChannelId:         params.ChannelId,
		TokenId:           params.TokenId,
		UseTime:           params.UseTimeSeconds,
		IsStream:          params.IsStream,
		Group:             params.Group,
		Ip:                c.ClientIP(),
		RequestId:         requestId,
		InboundSessionID:  common.InboundSessionID(c),
		UpstreamRequestId: upstreamRequestId,
		Other:             otherStr,
	}
	if !scopeRequestLog(c, log) {
		return
	}
	var err error
	if params.SharedAttemptID != "" {
		err = RecordSharedRetailLog(params.SharedAttemptID, log)
	} else {
		err = createLog(log)
	}
	if err != nil {
		logger.LogError(c, common.LogText("failed to record log: %s", err.Error()))
	}
	if err == nil {
		c.Set("request_logged", true)
	}
	if common.DataExportEnabled {
		var cacheReadTokens, cacheCreationTokens int
		if other != nil {
			cacheReadTokens, _ = other.public["cache_tokens"].(int)
			// The settlement path already normalizes the cache creation total.
			// Do not add the 5m/1h breakdown again or infer tokens from prices.
			cacheCreationTokens, _ = other.public["cache_write_tokens"].(int)
		}
		LogQuotaData(QuotaDataLogParams{
			UserID:              userId,
			Username:            username,
			ModelName:           params.ModelName,
			Quota:               params.Quota,
			CreatedAt:           createdAt,
			TokenUsed:           params.PromptTokens + params.CompletionTokens,
			CacheReadTokens:     int64(cacheReadTokens),
			CacheCreationTokens: int64(cacheCreationTokens),
			UseGroup:            params.Group,
			TokenID:             params.TokenId,
			ChannelID:           params.ChannelId,
		})
	}
}

type RecordTaskBillingLogParams struct {
	UserId    int
	LogType   int
	Content   []*common.Message
	ChannelId int
	ModelName string
	Quota     int
	TokenId   int
	Group     string
	Other     *LogOther
}

func RecordTaskBillingLog(params RecordTaskBillingLogParams) {
	if params.LogType == LogTypeConsume && !common.LogConsumeEnabled {
		return
	}
	username, _ := GetUsernameById(params.UserId, false)
	tokenName := ""
	if params.TokenId > 0 {
		if token, err := GetTokenById(params.TokenId); err == nil {
			tokenName = token.Name
		}
	}
	createdAt := common.GetTimestamp()
	other := params.Other
	log := &Log{
		UserId:    params.UserId,
		Username:  username,
		CreatedAt: createdAt,
		Type:      params.LogType,
		Content:   other.setContent(params.Content),
		TokenName: tokenName,
		ModelName: params.ModelName,
		Quota:     params.Quota,
		ChannelId: params.ChannelId,
		TokenId:   params.TokenId,
		Group:     params.Group,
		Other:     other.JSONString(),
	}
	err := createLog(log)
	if err != nil {
		common.SysLog(common.LogText("failed to record task billing log: %s", err.Error()))
	}
	if params.LogType == LogTypeConsume && common.DataExportEnabled {
		LogQuotaData(QuotaDataLogParams{
			UserID:    params.UserId,
			Username:  username,
			ModelName: params.ModelName,
			Quota:     params.Quota,
			CreatedAt: createdAt,
			UseGroup:  params.Group,
			TokenID:   params.TokenId,
			ChannelID: params.ChannelId,
		})
	}
}

// LogFilter holds usage-log search criteria. Personal queries scope the logs
// by user ID before applying these filters.
type LogFilter struct {
	SiteID, OrganizationID, UserID int
	Type                           int
	StartTimestamp                 int64
	EndTimestamp                   int64
	ModelName                      string
	Username                       string
	TokenName                      string
	Channel                        int
	Group                          string
	RequestId                      string
	UpstreamRequestId              string
}

func (f LogFilter) apply(tx *gorm.DB) (*gorm.DB, error) {
	var err error
	if f.OrganizationID != 0 {
		tx = tx.Where("logs.organization_id = ?", f.OrganizationID)
	}
	if f.SiteID != 0 {
		tx = tx.Where("logs.site_id = ?", f.SiteID)
	}
	if f.UserID != 0 {
		tx = tx.Where("logs.user_id = ?", f.UserID)
	}
	if f.Type != LogTypeUnknown {
		tx = tx.Where("logs.type = ?", f.Type)
	}
	if tx, err = applyExplicitLogTextFilter(tx, "logs.model_name", f.ModelName); err != nil {
		return nil, err
	}
	if tx, err = applyExplicitLogTextFilter(tx, "logs.username", f.Username); err != nil {
		return nil, err
	}
	if f.TokenName != "" {
		tx = tx.Where("logs.token_name = ?", f.TokenName)
	}
	if f.RequestId != "" {
		tx = tx.Where("logs.request_id = ?", f.RequestId)
	}
	if f.UpstreamRequestId != "" {
		tx = tx.Where("logs.upstream_request_id = ?", f.UpstreamRequestId)
	}
	if f.StartTimestamp != 0 {
		tx = tx.Where("logs.created_at >= ?", f.StartTimestamp)
	}
	if f.EndTimestamp != 0 {
		tx = tx.Where("logs.created_at <= ?", f.EndTimestamp)
	}
	if f.Channel != 0 {
		tx = tx.Where("logs.channel_id = ?", f.Channel)
	}
	if f.Group != "" {
		tx = tx.Where("logs."+commonGroupCol+" = ?", f.Group)
	}
	return tx, nil
}

func GetAllLogs(filter LogFilter, startIdx int, num int) (logs []*Log, total int64, err error) {
	tx, err := filter.apply(LOG_DB)
	if err != nil {
		return nil, 0, err
	}
	err = tx.Model(&Log{}).Count(&total).Error
	if err != nil {
		return nil, 0, err
	}
	err = tx.Order("logs.created_at desc, logs.id desc").Limit(num).Offset(startIdx).Find(&logs).Error
	if err != nil {
		return nil, 0, err
	}

	return logs, total, FillLogChannelNames(logs)
}

// Only the platform holds the human-readable channel names.
func FillLogChannelNames(logs []*Log) error {
	channelIds := types.NewSet[int]()
	for _, log := range logs {
		if log.ChannelId != 0 {
			channelIds.Add(log.ChannelId)
		}
	}

	if channelIds.Len() > 0 {
		var channels []struct {
			Id   int    `gorm:"column:id"`
			Name string `gorm:"column:name"`
		}
		if common.MemoryCacheEnabled {
			// Cache get channel
			for _, channelId := range channelIds.Items() {
				if cacheChannel, err := CacheGetChannel(channelId); err == nil {
					channels = append(channels, struct {
						Id   int    `gorm:"column:id"`
						Name string `gorm:"column:name"`
					}{
						Id:   channelId,
						Name: cacheChannel.Name,
					})
				}
			}
		} else {
			// Bulk query channels from DB
			if err := DB.Table("channels").Select("id, name").Where("id IN ?", channelIds.Items()).Find(&channels).Error; err != nil {
				return err
			}
		}
		channelMap := make(map[int]string, len(channels))
		for _, channel := range channels {
			channelMap[channel.Id] = channel.Name
		}
		for i := range logs {
			logs[i].ChannelName = channelMap[logs[i].ChannelId]
		}
	}

	return nil
}

const logSearchCountLimit = 10000

func GetUserLogs(userId int, filter LogFilter, startIdx int, num int) (logs []*Log, total int64, err error) {
	tx, err := filter.apply(LOG_DB.Where("logs.user_id = ?", userId))
	if err != nil {
		return nil, 0, err
	}
	err = tx.Model(&Log{}).Limit(logSearchCountLimit).Count(&total).Error
	if err != nil {
		common.SysError(common.LogText("failed to count user logs: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to query logs")
	}
	err = tx.Order("logs.id desc").Limit(num).Offset(startIdx).Find(&logs).Error
	if err != nil {
		common.SysError(common.LogText("failed to search user logs: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to query logs")
	}

	formatUserLogs(logs, startIdx)
	return logs, total, err
}

// StreamAllLogs calls fn with each log matching filter, newest first, as an
// administrator with role sees it. Rows are read one at a time, so an export
// never holds the whole result in memory.
func StreamAllLogs(ctx context.Context, filter LogFilter, role int, fn func(*Log) error) error {
	tx, err := filter.apply(LOG_DB.WithContext(ctx))
	if err != nil {
		return err
	}
	visibility := logOtherVisibilityAdmin
	if role >= common.RoleRootUser {
		visibility = logOtherVisibilityRoot
	}
	channelNames := make(map[int]string)
	return streamLogs(tx, "logs.created_at desc, logs.id desc", func(log *Log) error {
		if log.ChannelId != 0 {
			name, ok := channelNames[log.ChannelId]
			if !ok {
				if channel, err := CacheGetChannel(log.ChannelId); err == nil {
					name = channel.Name
				}
				channelNames[log.ChannelId] = name
			}
			log.ChannelName = name
		}
		log.formatForViewer(visibility)
		return fn(log)
	})
}

// StreamUserLogs is StreamAllLogs for one user's own logs, shaped like the
// user log list.
func StreamUserLogs(ctx context.Context, userId int, filter LogFilter, fn func(*Log) error) error {
	tx, err := filter.apply(LOG_DB.WithContext(ctx).Where("logs.user_id = ?", userId))
	if err != nil {
		return err
	}
	count := 0
	return streamLogs(tx, "logs.id desc", func(log *Log) error {
		count++
		log.Id = count
		log.ChannelName = ""
		log.formatForViewer(logOtherVisibilityUser)
		return fn(log)
	})
}

func streamLogs(tx *gorm.DB, order string, fn func(*Log) error) error {
	rows, err := tx.Model(&Log{}).Order(order).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var log Log
		if err := LOG_DB.ScanRows(rows, &log); err != nil {
			return err
		}
		if err := fn(&log); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return reportDirectDatabaseError(tx, err)
	}
	return nil
}

type Stat struct {
	Quota int `json:"quota"`
	Rpm   int `json:"rpm"`
	Tpm   int `json:"tpm"`
}

func SumUsedQuota(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string, channel int, group string) (stat Stat, err error) {
	logs, err := applyExplicitLogTextFilter(LOG_DB, "logs.username", username)
	if err != nil {
		return stat, err
	}
	return sumUsedQuota(logs, startTimestamp, endTimestamp, modelName, tokenName, channel, group)
}

func LogWindow(ctx context.Context, filter LogFilter, high, offset, limit int, beforeTime int64, beforeID int) (rows []*Log, total int64, snapshot int, err error) {
	if offset < 0 || limit < 1 || limit > 100 || high < 0 || beforeID < 0 || beforeTime < 0 {
		return nil, 0, 0, ErrOrganizationInput
	}
	db := LOG_DB.WithContext(ctx).Model(&Log{})
	if high == 0 {
		if err = db.Session(&gorm.Session{}).Select("COALESCE(MAX(id), 0)").Scan(&high).Error; err != nil {
			return
		}
	}
	snapshot = high
	db, err = filter.apply(db.Where("logs.id <= ?", high))
	if err != nil {
		return
	}
	if beforeID > 0 {
		db = db.Where("(logs.created_at, logs.id) < (?, ?)", beforeTime, beforeID)
	} else if err = db.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return
	}
	err = db.Order("logs.created_at DESC, logs.id DESC").Offset(offset).Limit(limit).Find(&rows).Error
	return
}

func FilteredUsageStats(filter LogFilter) (Stat, error) {
	start, end := filter.StartTimestamp, filter.EndTimestamp
	filter.Type, filter.StartTimestamp, filter.EndTimestamp = LogTypeConsume, 0, 0
	db, err := filter.apply(LOG_DB)
	if err != nil {
		return Stat{}, err
	}
	return sumUsedQuota(db, start, end, "", "", 0, "")
}

func SumUserUsedQuota(userId int, startTimestamp, endTimestamp int64, modelName, tokenName string, channel int, group string) (Stat, error) {
	if userId <= 0 {
		return Stat{}, common.NewMessage("Invalid user ID")
	}
	return sumUsedQuota(LOG_DB.Where("logs.user_id = ?", userId), startTimestamp, endTimestamp, modelName, tokenName, channel, group)
}

func sumUsedQuota(logs *gorm.DB, startTimestamp, endTimestamp int64, modelName, tokenName string, channel int, group string) (stat Stat, err error) {
	filter := LogFilter{Type: LogTypeConsume, ModelName: modelName, TokenName: tokenName, Channel: channel, Group: group}
	logs, err = filter.apply(logs.Table("logs"))
	if err != nil {
		return stat, err
	}
	// Quota uses the requested time range. Rates use the same logs over the last minute.
	logs = logs.Session(&gorm.Session{})
	quotaQuery := logs.Select("COALESCE(sum(quota), 0) quota")
	if startTimestamp != 0 {
		quotaQuery = quotaQuery.Where("created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		quotaQuery = quotaQuery.Where("created_at <= ?", endTimestamp)
	}
	rpmTpmQuery := logs.Select("count(*) rpm, COALESCE(sum(prompt_tokens), 0) + COALESCE(sum(completion_tokens), 0) tpm").
		Where("created_at >= ?", time.Now().Add(-time.Minute).Unix())
	if err := quotaQuery.Scan(&stat).Error; err != nil {
		common.SysError(common.LogText("failed to query log stat: %s", err.Error()))
		return stat, common.NewMessage("Failed to query statistics")
	}
	var rateStat struct {
		Rpm int
		Tpm int
	}
	if err := rpmTpmQuery.Scan(&rateStat).Error; err != nil {
		common.SysError(common.LogText("failed to query rpm/tpm stat: %s", err.Error()))
		return stat, common.NewMessage("Failed to query statistics")
	}
	stat.Rpm = rateStat.Rpm
	stat.Tpm = rateStat.Tpm

	return stat, nil
}

func SumUsedToken(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string) (token int) {
	tx := LOG_DB.Table("logs").Select("COALESCE(sum(prompt_tokens), 0) + COALESCE(sum(completion_tokens), 0)")
	if username != "" {
		tx = tx.Where("username = ?", username)
	}
	if tokenName != "" {
		tx = tx.Where("token_name = ?", tokenName)
	}
	if startTimestamp != 0 {
		tx = tx.Where("created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		tx = tx.Where("created_at <= ?", endTimestamp)
	}
	if modelName != "" {
		tx = tx.Where("model_name = ?", modelName)
	}
	tx.Where("type = ?", LogTypeConsume).Scan(&token)
	return token
}

func CountOldLog(ctx context.Context, targetTimestamp int64) (int64, error) {
	var total int64
	if err := LOG_DB.WithContext(ctx).Model(&Log{}).Where("created_at < ?", targetTimestamp).Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

func DeleteOldLogBatch(ctx context.Context, targetTimestamp int64, limit int) (int64, error) {
	if limit <= 0 {
		limit = 100
	}
	if nil != ctx.Err() {
		return 0, ctx.Err()
	}

	// PostgreSQL applies LIMIT to the selection, not to DELETE itself.
	db := LOG_DB.WithContext(ctx)
	ids := db.Model(&Log{}).Select("id").Where("created_at < ?", targetTimestamp).
		Order("created_at, id").Limit(limit)
	result := db.Where("id IN (?)", ids).Delete(&Log{})
	if nil != result.Error {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}
