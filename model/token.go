package model

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
)

type Token struct {
	SiteID             int            `json:"-" gorm:"not null;default:0"`
	OrganizationID     int            `json:"-" gorm:"not null;default:0"`
	MemberID           int            `json:"-" gorm:"not null;default:0"`
	Id                 int            `json:"id"`
	UserId             int            `json:"user_id" gorm:"index"`
	Key                string         `json:"key" gorm:"type:varchar(128);uniqueIndex"`
	Status             int            `json:"status" gorm:"default:1"`
	Name               string         `json:"name" gorm:"index" `
	CreatedTime        int64          `json:"created_time" gorm:"bigint"`
	AccessedTime       int64          `json:"accessed_time" gorm:"bigint"`
	ExpiredTime        int64          `json:"expired_time" gorm:"bigint;default:-1"` // -1 means never expired
	RemainQuota        int            `json:"remain_quota" gorm:"default:0"`
	ReservedQuota      int64          `json:"-" gorm:"type:bigint;not null;default:0"`
	UnlimitedQuota     bool           `json:"unlimited_quota"`
	ModelLimitsEnabled bool           `json:"model_limits_enabled"`
	ModelLimits        string         `json:"model_limits" gorm:"type:text"`
	AllowIps           *string        `json:"allow_ips" gorm:"default:''"`
	UsedQuota          int            `json:"used_quota" gorm:"default:0"` // used quota
	Group              string         `json:"group" gorm:"default:''"`
	CrossGroupRetry    bool           `json:"cross_group_retry"` // 跨分组重试，仅auto分组有效
	AutoGroups         string         `json:"-" gorm:"type:text"`
	DeletedAt          gorm.DeletedAt `gorm:"index"`
	// 允许用此令牌查询所属用户的额度；新建令牌默认开启，已有令牌升级后保持关闭
	AllowUserQuotaQuery bool   `json:"allow_user_quota_query"`
	CacheExpiresAt      int64  `json:"-" gorm:"-"`
	CacheMAC            string `json:"-" gorm:"-"`
}

func (token *Token) GetAutoGroups() ([]string, error) {
	if token.AutoGroups == "" {
		return nil, nil
	}
	var groups []string
	if err := common.UnmarshalJsonStr(token.AutoGroups, &groups); err != nil {
		return nil, err
	}
	return groups, nil
}

func (token *Token) SetAutoGroups(groups []string) error {
	if len(groups) == 0 {
		token.AutoGroups = ""
		return nil
	}
	data, err := common.Marshal(groups)
	if err != nil {
		return err
	}
	token.AutoGroups = string(data)
	return nil
}

func (token *Token) Clean() {
	token.Key = ""
}

func MaskTokenKey(key string) string {
	if key == "" {
		return ""
	}
	if len(key) <= 4 {
		return strings.Repeat("*", len(key))
	}
	if len(key) <= 8 {
		return key[:2] + "****" + key[len(key)-2:]
	}
	return key[:4] + "**********" + key[len(key)-4:]
}

func (token *Token) GetFullKey() string {
	return token.Key
}

func (token *Token) GetMaskedKey() string {
	return MaskTokenKey(token.Key)
}

func (token *Token) GetIpLimits() []string {
	// delete empty spaces
	//split with \n
	ipLimits := make([]string, 0)
	if token.AllowIps == nil {
		return ipLimits
	}
	cleanIps := strings.ReplaceAll(*token.AllowIps, " ", "")
	if cleanIps == "" {
		return ipLimits
	}
	ips := strings.SplitSeq(cleanIps, "\n")
	for ip := range ips {
		ip = strings.TrimSpace(ip)
		ip = strings.ReplaceAll(ip, ",", "")
		if ip != "" {
			ipLimits = append(ipLimits, ip)
		}
	}
	return ipLimits
}

func GetAllUserTokens(userId int, startIdx int, num int) ([]*Token, error) {
	var tokens []*Token
	var err error
	err = DB.Where("user_id = ?", userId).Order("id desc").Limit(num).Offset(startIdx).Find(&tokens).Error
	return tokens, err
}

// sanitizeLikePattern 校验并清洗用户输入的 LIKE 搜索模式。
// 规则：
//  1. 转义 ! 和 _（使用 ! 作为 ESCAPE 字符）
//  2. 连续的 % 合并为单个 %
//  3. 最多允许 2 个 %
//  4. 含 % 时（模糊搜索），去掉 % 后关键词长度必须 >= 2
//  5. 不含 % 时按精确匹配
func sanitizeLikePattern(input string) (string, error) {
	// 1. 先转义 ESCAPE 字符 ! 自身，再转义 _
	input = strings.ReplaceAll(input, "!", "!!")
	input = strings.ReplaceAll(input, `_`, `!_`)

	if err := validateLikePattern(input); err != nil {
		return "", err
	}

	// 5. 无 % 时，精确全匹配
	return input, nil
}

func validateLikePattern(input string) error {
	// 1. 连续的 % 直接拒绝
	if strings.Contains(input, "%%") {
		return common.NewMessage("The search pattern cannot contain consecutive % wildcards")
	}

	// 2. 统计 % 数量，不得超过 2
	count := strings.Count(input, "%")
	if count > 2 {
		return common.NewMessage("The search pattern can contain at most 2 % wildcards")
	}

	// 3. 含 % 时，去掉 % 后关键词长度必须 >= 2
	if count > 0 {
		stripped := strings.ReplaceAll(input, "%", "")
		if len(stripped) < 2 {
			return common.NewMessage("Fuzzy search keywords must be at least 2 characters long")
		}
	}

	return nil
}

const searchHardLimit = 100

func SearchUserTokens(userId int, keyword string, token string, offset int, limit int) (tokens []*Token, total int64, err error) {
	// model 层强制截断
	if limit <= 0 || limit > searchHardLimit {
		limit = searchHardLimit
	}
	if offset < 0 {
		offset = 0
	}

	if token != "" {
		token = strings.TrimPrefix(token, "sk-")
	}

	// 超量用户（令牌数超过上限）只允许精确搜索，禁止模糊搜索
	maxTokens := operation_setting.GetMaxUserTokens()
	hasFuzzy := strings.Contains(keyword, "%") || strings.Contains(token, "%")
	if hasFuzzy {
		count, err := CountUserTokens(userId)
		if err != nil {
			common.SysLog(common.LogText("failed to count user tokens: %s", err.Error()))
			return nil, 0, common.NewMessage("Failed to get the token count")
		}
		if int(count) > maxTokens {
			return nil, 0, common.NewMessage("Token count exceeds the limit. Only exact search is allowed, do not use the % wildcard")
		}
	}

	baseQuery := DB.Model(&Token{}).Where("user_id = ?", userId)

	// 非空才加 LIKE 条件，空则跳过（不过滤该字段）
	if keyword != "" {
		keywordPattern, err := sanitizeLikePattern(keyword)
		if err != nil {
			return nil, 0, err
		}
		baseQuery = baseQuery.Where("name LIKE ? ESCAPE '!'", keywordPattern)
	}
	if token != "" {
		tokenPattern, err := sanitizeLikePattern(token)
		if err != nil {
			return nil, 0, err
		}
		baseQuery = baseQuery.Where(commonKeyCol+" LIKE ? ESCAPE '!'", tokenPattern)
	}

	// 先查匹配总数（用于分页，受 maxTokens 上限保护，避免全表 COUNT）
	err = baseQuery.Limit(maxTokens).Count(&total).Error
	if err != nil {
		common.SysError(common.LogText("failed to count search tokens: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to search tokens")
	}

	// 再分页查数据
	err = baseQuery.Order("id desc").Offset(offset).Limit(limit).Find(&tokens).Error
	if err != nil {
		common.SysError(common.LogText("failed to search tokens: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to search tokens")
	}
	return tokens, total, nil
}

// AvailableQuota excludes outstanding holds. An unlimited key has no
// spendable balance of its own, but still tracks holds and net usage.
func (token *Token) AvailableQuota() int64 {
	if token.UnlimitedQuota || token.ReservedQuota < 0 || int64(token.RemainQuota) <= token.ReservedQuota {
		return 0
	}
	return int64(token.RemainQuota) - token.ReservedQuota
}

func SiteTokenByKey(ctx context.Context, key string) (*Token, error) {
	site := RequestSite(ctx)
	if domain.Current() != "" && (site == nil || site.Kind == SitePlatform || !ownsIdentity(site.Kind)) {
		return nil, ErrSiteMismatch
	}
	token, err := GetTokenByKey(key, domain.Current() != "" || site != nil && site.Kind == SiteOrganization)
	if err != nil {
		return nil, err
	}
	if err := token.Binding().Check(ctx, token.UserId); err != nil {
		return nil, err
	}
	return token, nil
}

func ValidateUserToken(key string) (*Token, error) {
	return ValidateSiteToken(context.Background(), key)
}
func ValidateSiteToken(ctx context.Context, key string) (token *Token, err error) {
	if key == "" {
		return nil, ErrTokenNotProvided
	}
	token, err = SiteTokenByKey(ctx, key)
	if errors.Is(err, ErrSiteMismatch) {
		return nil, err
	}
	if err == nil {
		if token.OrganizationID != 0 {
			// A hold can consume the entire remaining limit temporarily. Never
			// persist a transient exhaustion or race an administrator's revocation.
			if token.Status != common.TokenStatusEnabled ||
				token.ExpiredTime != -1 && token.ExpiredTime <= common.GetTimestamp() ||
				!token.UnlimitedQuota && token.AvailableQuota() == 0 {
				return token, ErrTokenInvalid
			}
			return token, nil
		}
		if token.Status == common.TokenStatusExhausted ||
			token.Status == common.TokenStatusExpired ||
			token.Status != common.TokenStatusEnabled {
			return token, ErrTokenInvalid
		}
		if token.ExpiredTime != -1 && token.ExpiredTime < common.GetTimestamp() {
			if !common.RedisEnabled {
				token.Status = common.TokenStatusExpired
				err := token.SelectUpdate()
				if err != nil {
					common.SysLog(common.LogText("failed to update token status%s", err.Error()))
				}
			}
			return token, ErrTokenInvalid
		}
		if !token.UnlimitedQuota && token.RemainQuota <= 0 {
			if !common.RedisEnabled {
				token.Status = common.TokenStatusExhausted
				err := token.SelectUpdate()
				if err != nil {
					common.SysLog(common.LogText("failed to update token status%s", err.Error()))
				}
			}
			return token, ErrTokenInvalid
		}
		return token, nil
	}
	common.SysLog(common.LogText("ValidateUserToken: failed to get token: %s", err.Error()))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTokenInvalid
	}
	return nil, fmt.Errorf("%w: %v", ErrDatabase, err)
}

func GetTokenByIds(id int, userId int) (*Token, error) {
	if id == 0 || userId == 0 {
		return nil, common.NewMessage("Token ID or user ID is empty")
	}
	token := Token{Id: id, UserId: userId}
	var err error = nil
	err = DB.First(&token, "id = ? and user_id = ?", id, userId).Error
	return &token, err
}

func GetTokenById(id int) (*Token, error) {
	if id == 0 {
		return nil, errors.New("token id is empty")
	}
	token := Token{Id: id}
	var err error = nil
	err = DB.First(&token, "id = ?", id).Error
	return &token, err
}

func GetTokenByKey(key string, fromDB bool) (token *Token, err error) {
	if !fromDB && common.RedisEnabled {
		// Try Redis first
		token, err := cacheGetTokenByKey(key)
		if err == nil && token.OrganizationID == 0 {
			return token, nil
		}
		// Don't return error - fall through to DB
	}
	token = &Token{}
	if err = DB.Where(commonKeyCol+" = ?", key).First(token).Error; err != nil {
		return nil, err
	}
	if common.RedisEnabled && token.OrganizationID == 0 {
		// 用数据库快照初始化或修复元数据，Lua 保留正在使用的额度计数。
		// 初始化失败不影响本次读取。
		if _, cacheErr := cacheInitToken(*token); cacheErr != nil {
			common.SysLog(common.LogText("failed to init token cache: %s", cacheErr.Error()))
		}
	}
	return token, nil
}

func siteTokenQuery(ctx context.Context, userID int) (*gorm.DB, error) {
	db := DB.WithContext(ctx)
	query := db.Model(&Token{}).Where("user_id = ?", userID)
	site := RequestSite(ctx)
	if site == nil {
		return query, nil
	}
	if site.Kind == SiteRetail {
		return query.Where("site_id = ? AND organization_id = 0 AND member_id = 0", site.ID), nil
	}
	if site.Kind != SiteOrganization || site.Status != "active" {
		return nil, ErrSiteMismatch
	}
	binding, err := ResolveSiteUser(db, site, userID)
	if err != nil {
		return nil, err
	}
	return query.Where("site_id = ? AND organization_id = ? AND member_id = ?", site.ID, binding.OrganizationID, binding.MemberID), nil
}

func ListSiteTokens(ctx context.Context, userID, offset, limit int) ([]*Token, int64, error) {
	query, err := siteTokenQuery(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var tokens []*Token
	err = query.Order("id desc").Offset(offset).Limit(limit).Find(&tokens).Error
	return tokens, total, err
}

func GetSiteToken(ctx context.Context, userID, id int) (*Token, error) {
	query, err := siteTokenQuery(ctx, userID)
	if err != nil {
		return nil, err
	}
	var token Token
	err = query.Where("id = ?", id).Take(&token).Error
	return &token, err
}

var ErrKeyQuotaConflict = errors.New("key quota changed")

// SaveOrganizationToken serializes issuance and edits with member revocation.
// Money columns belong to the ledger. Only a new absolute limit can change
// remain_quota here, using net usage read under the key lock.
func SaveOrganizationToken(ctx context.Context, token *Token, limit *int, statusOnly bool) error {
	site := RequestSite(ctx)
	if site == nil || site.Kind != SiteOrganization || site.ID != token.SiteID ||
		site.OrganizationID == nil || *site.OrganizationID != token.OrganizationID || site.Status != "active" {
		return ErrSiteMismatch
	}
	if token.Id < 0 || limit != nil && (*limit < 0 || *limit > common.MaxWalletQuota || token.UnlimitedQuota) {
		return ErrOrganizationInput
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, member, user, err := lockActivationTarget(tx, token.Binding())
		if err != nil {
			return err
		}
		if member.Status != MemberActive || user.Id != token.UserId || user.Status != common.UserStatusEnabled {
			return ErrSiteMismatch
		}
		if !statusOnly {
			if err := ValidateOrganizationKey(tx, site, user.Id, token); err != nil {
				return err
			}
		}
		if token.Id == 0 {
			if statusOnly || token.RemainQuota < 0 || token.RemainQuota > common.MaxWalletQuota {
				return ErrOrganizationInput
			}
			token.Status = common.TokenStatusEnabled
			token.ReservedQuota, token.UsedQuota = 0, 0
			token.AllowUserQuotaQuery = false
			if token.UnlimitedQuota {
				token.RemainQuota = 0
			} else if limit != nil {
				token.RemainQuota = *limit
			}
			return tx.Create(token).Error
		}

		key := func() *gorm.DB { return memberKeyQuery(tx, token.Binding(), user.Id, token.Id) }
		var current Token
		if err := lockForUpdate(key()).Take(&current).Error; err != nil {
			return err
		}
		if statusOnly {
			// Revocation is terminal, including for keys disabled by an admin.
			if token.Status != common.TokenStatusDisabled {
				return ErrSiteMismatch
			}
			if err := key().UpdateColumn("status", common.TokenStatusDisabled).Error; err != nil {
				return err
			}
			current.Status = common.TokenStatusDisabled
			*token = current
			return nil
		}
		if current.Status != common.TokenStatusEnabled {
			return ErrSiteMismatch
		}
		if token.UnlimitedQuota != current.UnlimitedQuota {
			// A zero estimate still admits a request. Settlement and refunds use
			// the original mode, even when both live counters have returned to zero.
			if current.ReservedQuota != 0 || current.UsedQuota != 0 || !token.UnlimitedQuota && limit == nil {
				return ErrKeyQuotaConflict
			}
			var charge OrganizationCharge
			entry := tx.Select("id").Where("organization_id = ? AND member_id = ? AND token_id = ?",
				current.OrganizationID, current.MemberID, current.Id).Limit(1).Find(&charge)
			if entry.Error != nil {
				return entry.Error
			}
			if entry.RowsAffected != 0 {
				return ErrKeyQuotaConflict
			}
		}
		updates := map[string]any{
			"name": token.Name, "expired_time": token.ExpiredTime, "unlimited_quota": token.UnlimitedQuota,
			"model_limits_enabled": token.ModelLimitsEnabled, "model_limits": token.ModelLimits,
			"allow_ips": token.AllowIps, "group": token.Group, "cross_group_retry": token.CrossGroupRetry,
			"auto_groups": token.AutoGroups, "allow_user_quota_query": false,
		}
		if limit != nil {
			if current.UsedQuota < 0 || current.UsedQuota > common.MaxWalletQuota {
				return ErrKeyQuotaConflict
			}
			updates["remain_quota"] = gorm.Expr("? - used_quota", *limit)
		} else if token.UnlimitedQuota {
			updates["remain_quota"] = 0
		}
		if err := key().Updates(updates).Error; err != nil {
			return err
		}
		return key().Take(token).Error
	})
}

func (token *Token) Insert() error {
	if domain.Current() != "" {
		return token.saveRetail(true)
	}
	return DB.Create(token).Error
}

// Update Make sure your token's fields is completed, because this will update non-zero values
func (token *Token) Update() (err error) {
	if domain.Current() != "" {
		return token.saveRetail(false)
	}
	return token.updateWithDB(DB)
}

func (token *Token) updateWithDB(db *gorm.DB) error {
	if token.OrganizationID != 0 {
		return ErrSiteMismatch
	}
	// 写库前失效缓存并设置 fence，防止并发读者把过期快照重新写回缓存。
	if cacheErr := invalidateTokenCacheForMutation(token.Key); cacheErr != nil {
		common.SysLog(common.LogText("failed to invalidate token cache before update: %s", cacheErr.Error()))
	}
	return db.Model(token).Where("organization_id = 0").Select("name", "status", "expired_time", "remain_quota", "unlimited_quota",
		"model_limits_enabled", "model_limits", "allow_ips", "group", "cross_group_retry", "auto_groups",
		"allow_user_quota_query").Updates(token).Error
}

func (token *Token) SelectUpdate() (err error) {
	if cacheErr := invalidateTokenCacheForMutation(token.Key); cacheErr != nil {
		common.SysLog(common.LogText("failed to invalidate token cache before status update: %s", cacheErr.Error()))
	}
	// This can update zero values
	return DB.Model(token).Where("organization_id = 0").Select("accessed_time", "status").Updates(token).Error
}

func (token *Token) Delete() (err error) {
	if token.OrganizationID != 0 {
		// Soft deletion hides the key from callers. In-flight operations keep
		// the original row for settlement and refunds.
		return memberKeyQuery(DB, token.Binding(), token.UserId, token.Id).Delete(token).Error
	}
	if cacheErr := invalidateTokenCacheForMutation(token.Key); cacheErr != nil {
		common.SysLog(common.LogText("failed to invalidate token cache before delete: %s", cacheErr.Error()))
	}
	return DB.Delete(token).Error
}

func (token *Token) IsModelLimitsEnabled() bool {
	return token.ModelLimitsEnabled
}

func (token *Token) GetModelLimits() []string {
	if token.ModelLimits == "" {
		return []string{}
	}
	return strings.Split(token.ModelLimits, ",")
}

func (token *Token) GetModelLimitsMap() map[string]bool {
	limits := token.GetModelLimits()
	limitsMap := make(map[string]bool)
	for _, limit := range limits {
		limitsMap[limit] = true
	}
	return limitsMap
}

func DisableModelLimits(tokenId int) error {
	token, err := GetTokenById(tokenId)
	if err != nil {
		return err
	}
	token.ModelLimitsEnabled = false
	token.ModelLimits = ""
	return token.Update()
}

func DeleteTokenById(id int, userId int) (err error) {
	// Why we need userId here? In case user want to delete other's token.
	if id == 0 || userId == 0 {
		return common.NewMessage("Token ID or user ID is empty")
	}
	token := Token{Id: id, UserId: userId}
	err = DB.Where(token).First(&token).Error
	if err != nil {
		return err
	}
	return token.Delete()
}

func IncreaseTokenQuota(id int, key string, quota int) error {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	return adjustTokenQuota(id, key, quota)
}

func DecreaseTokenQuota(id int, key string, quota int) error {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	return adjustTokenQuota(id, key, -quota)
}

func adjustTokenQuota(id int, key string, delta int) error {
	if delta == 0 {
		return nil
	}
	var err error
	switch {
	case common.BatchUpdateEnabled:
		addNewRecord(BatchUpdateTypeTokenQuota, id, delta)
	case delta < 0:
		err = debitQuota(&tokenDebits, id, -delta, decreaseTokenQuota)
	default:
		err = applyTokenQuotaDelta(singleQuotaUpdate(&Token{}), id, delta)
	}
	if err != nil {
		discardQuotaCache(id, key)
		return err
	}
	queueTokenQuotaCacheDelta(id, key, delta)
	return nil
}

// Publish only after persistence (or acceptance by the legacy batch updater).
func queueTokenQuotaCacheDelta(id int, key string, delta int) {
	if common.RedisEnabled && key != "" {
		common.TokenDeltaWorkers.Go(func() {
			if _, err := cacheApplyTokenQuotaDelta(id, key, int64(delta)); err != nil {
				discardQuotaCache(id, key)
				common.SysLog(common.LogText("failed to sync token quota cache: %s", err.Error()))
			}
		})
	}
}

func applyTokenQuotaDelta(db *gorm.DB, id int, quota int) error {
	result := db.Model(&Token{}).Where("id = ?", id).Updates(map[string]any{
		"remain_quota":  gorm.Expr("remain_quota + ?", quota),
		"used_quota":    gorm.Expr("used_quota - ?", quota),
		"accessed_time": common.GetTimestamp(),
	})
	if result.Error == nil && result.RowsAffected == 0 && quota != 0 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}

func decreaseTokenQuota(id int, quota int) error {
	result := singleQuotaUpdate(&Token{}).Where("id = ?", id).Updates(map[string]any{
		"remain_quota":  gorm.Expr("remain_quota - ?", quota),
		"used_quota":    gorm.Expr("used_quota + ?", quota),
		"accessed_time": common.GetTimestamp(),
	})
	if result.Error == nil && result.RowsAffected == 0 && quota != 0 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}

// CountUserTokens returns total number of tokens for the given user, used for pagination
func CountUserTokens(userId int) (int64, error) {
	var total int64
	err := DB.Model(&Token{}).Where("user_id = ?", userId).Count(&total).Error
	return total, err
}

// BatchDeleteTokens 删除指定用户的一组令牌，返回成功删除数量
func BatchDeleteTokens(ids []int, userId int) (int, error) {
	if len(ids) == 0 {
		return 0, common.NewMessage("Token IDs cannot be empty")
	}

	tx := DB.Begin()

	var tokens []Token
	if err := tx.Where("user_id = ? AND id IN (?)", userId, ids).Find(&tokens).Error; err != nil {
		tx.Rollback()
		return 0, err
	}
	if err := invalidateTokensCache(tokens); err != nil {
		common.SysLog(common.LogText("failed to invalidate token cache before batch delete: %s", err.Error()))
	}

	if err := tx.Where("user_id = ? AND id IN (?)", userId, ids).Delete(&Token{}).Error; err != nil {
		tx.Rollback()
		return 0, err
	}

	if err := tx.Commit().Error; err != nil {
		return 0, err
	}

	return len(tokens), nil
}

func GetTokenKeysByIds(ids []int, userId int) ([]Token, error) {
	var tokens []Token
	err := DB.Select("id", commonKeyCol).
		Where("user_id = ? AND id IN (?)", userId, ids).
		Find(&tokens).Error
	return tokens, err
}

// InvalidateUserTokensCache 清理指定用户所有令牌在 Redis 中的缓存，
// 配合 InvalidateUserCache 使用，可在用户被禁用/删除时立即阻断其令牌的请求。
// 下一次请求将从数据库重新加载令牌及用户状态，从而立即识别出被禁用的用户。
func InvalidateUserTokensCache(userId int) error {
	if !common.RedisEnabled {
		return nil
	}
	if userId <= 0 {
		return errors.New("invalid user id")
	}
	var tokens []Token
	if err := DB.Unscoped().
		Select("id", commonKeyCol).
		Where("user_id = ?", userId).
		Find(&tokens).Error; err != nil {
		return err
	}
	return invalidateTokensCache(tokens)
}

func invalidateTokensCache(tokens []Token) error {
	if !common.RedisEnabled {
		return nil
	}
	var firstErr error
	for _, t := range tokens {
		if t.Key == "" {
			continue
		}
		if err := invalidateTokenCacheForMutation(t.Key); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
