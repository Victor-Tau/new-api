package model

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const UserNameMaxLength = 20

var userSortColumns = map[string]string{
	"id":            "id",
	"username":      "username",
	"quota":         "quota",
	"group":         "group",
	"created_at":    "created_at",
	"last_login_at": "last_login_at",
}

type UserSortOptions struct {
	SortBy    string
	SortOrder string
}

func NewUserSortOptions(sortBy string, sortOrder string) UserSortOptions {
	normalizedSortBy := strings.ToLower(strings.TrimSpace(sortBy))
	normalizedSortOrder := strings.ToLower(strings.TrimSpace(sortOrder))
	if _, ok := userSortColumns[normalizedSortBy]; !ok {
		normalizedSortBy = "id"
		normalizedSortOrder = "desc"
	} else if normalizedSortOrder != "asc" {
		normalizedSortOrder = "desc"
	}

	return UserSortOptions{
		SortBy:    normalizedSortBy,
		SortOrder: normalizedSortOrder,
	}
}

func (options UserSortOptions) Apply(query *gorm.DB) *gorm.DB {
	columnName, ok := userSortColumns[options.SortBy]
	if !ok {
		columnName = "id"
	}
	q := query.Order(clause.OrderByColumn{
		Column: clause.Column{Name: columnName},
		Desc:   options.SortOrder != "asc",
	})
	if columnName != "id" {
		q = q.Order(clause.OrderByColumn{
			Column: clause.Column{Name: "id"},
			Desc:   true,
		})
	}
	return q
}

func resolveUserSortOptions(sortOptions []UserSortOptions) UserSortOptions {
	if len(sortOptions) == 0 {
		return NewUserSortOptions("", "")
	}
	return sortOptions[0]
}

// User if you add sensitive fields, don't forget to clean them in setupLogin function.
// Otherwise, the sensitive information will be saved on local storage in plain text!
type User struct {
	PermissionGroups      *[]string                  `json:"permission_groups,omitempty" gorm:"-"`
	AccountType           string                     `json:"-" gorm:"size:24;not null;default:personal;<-:create"`
	OrganizationID        int                        `json:"-" gorm:"not null;default:0;<-:create;uniqueIndex:idx_users_org_username,priority:1"`
	Id                    int                        `json:"id"`
	Username              string                     `json:"username" gorm:"index;uniqueIndex:idx_users_org_username,priority:2" validate:"max=20"`
	Password              string                     `json:"password" gorm:"not null;" validate:"min=8,max=128"`
	HasPassword           bool                       `json:"-" gorm:"-:all"`
	OriginalPassword      string                     `json:"original_password" gorm:"-:all"` // this field is only for Password change verification, don't save it to database!
	DisplayName           string                     `json:"display_name" gorm:"index" validate:"max=20"`
	Role                  int                        `json:"role" gorm:"type:int;default:1"`   // Persisted only for platform and legacy stores.
	Status                int                        `json:"status" gorm:"type:int;default:1"` // enabled, disabled
	Email                 string                     `json:"email" gorm:"index" validate:"max=50"`
	GitHubId              string                     `json:"github_id" gorm:"column:github_id;index"`
	DiscordId             string                     `json:"discord_id" gorm:"column:discord_id;index"`
	OidcId                string                     `json:"oidc_id" gorm:"column:oidc_id;index"`
	WeChatId              string                     `json:"wechat_id" gorm:"column:wechat_id;index"`
	TelegramId            string                     `json:"telegram_id" gorm:"column:telegram_id;index"`
	VerificationCode      string                     `json:"verification_code" gorm:"-:all"`                         // this field is only for Email verification, don't save it to database!
	AccessToken           *string                    `json:"-" gorm:"type:char(32);column:access_token;uniqueIndex"` // Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
	AccessTokenCreatedAt  *int64                     `json:"-" gorm:"type:bigint;column:access_token_created_at"`    // Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
	Quota                 int                        `json:"quota" gorm:"type:int;default:0"`
	UsedQuota             int                        `json:"used_quota" gorm:"type:int;default:0;column:used_quota"` // used quota
	RequestCount          int                        `json:"request_count" gorm:"type:int;default:0;"`               // request number
	Group                 string                     `json:"group" gorm:"type:varchar(64);default:'VIP0'"`
	VIPLevel              *int                       `json:"vip_level" gorm:"column:vip_level;index"`
	AffCode               string                     `json:"aff_code" gorm:"type:varchar(32);column:aff_code;uniqueIndex"`
	AffCount              int                        `json:"aff_count" gorm:"type:int;default:0;column:aff_count"`
	AffQuota              int                        `json:"aff_quota" gorm:"type:int;default:0;column:aff_quota"`           // Legacy pending rewards, cleared on upgrade.
	AffHistoryQuota       int                        `json:"aff_history_quota" gorm:"type:int;default:0;column:aff_history"` // 邀请历史额度
	InviterId             int                        `json:"inviter_id" gorm:"type:int;column:inviter_id;index"`
	InvitationDisabled    bool                       `json:"-"`
	ReferralRebateEnabled bool                       `json:"-"`
	ReferralRebateRate    *int                       `json:"-"` // Basis points. Nil uses the site default.
	DeletedAt             gorm.DeletedAt             `gorm:"index"`
	LinuxDOId             string                     `json:"linux_do_id" gorm:"column:linux_do_id;index"`
	Setting               string                     `json:"setting" gorm:"type:text;column:setting"`
	Remark                string                     `json:"remark,omitempty" gorm:"type:varchar(255)" validate:"max=255"`
	StripeCustomer        string                     `json:"stripe_customer" gorm:"type:varchar(64);column:stripe_customer;index"`
	CreatedAt             int64                      `json:"created_at" gorm:"autoCreateTime;column:created_at"`
	LastLoginAt           int64                      `json:"last_login_at" gorm:"default:0;column:last_login_at"`
	AuthVersion           int64                      `json:"-" gorm:"type:bigint;not null;default:1;column:auth_version"`
	AdminPermissions      map[string]map[string]bool `json:"admin_permissions,omitempty" gorm:"-:all"`

	inviterReward *InvitationReward
}

// Note: .agents/notes/implemented/architecture/2026-12-30-domain-migration.md
// Shared authentication code uses a principal class. Retail derives it
// from the service boundary and never reads or writes a user-selected role.
func (user *User) BeforeSave(tx *gorm.DB) error {
	if domain.Current() == domain.Retail {
		if user.Role != 0 && user.Role != common.RoleCommonUser {
			return ErrSiteMismatch
		}
		tx.Statement.Omits = append(tx.Statement.Omits, "Role")
	}
	return nil
}

func (user *User) AfterFind(_ *gorm.DB) error {
	if domain.Current() == domain.Retail {
		user.Role = common.RoleCommonUser
	}
	return nil
}

// Omit makes GORM enumerate every other model column, including the
// platform-only role. Exclude it explicitly on both retail schema versions.
func privateUserColumns() []string {
	if domain.Current() == domain.Retail {
		return []string{"password", "access_token", "role"}
	}
	return []string{"password", "access_token"}
}

func accountRoleColumn() string {
	if domain.Current() == domain.Retail {
		return strconv.Itoa(common.RoleCommonUser) + " AS role"
	}
	return "role"
}

func (user *User) BeforeCreate(_ *gorm.DB) error {
	if domain.Current() == domain.Retail {
		user.Role = common.RoleCommonUser
	}
	if user.Group == "" {
		user.Group = common.BaseVIPGroup
	}
	user.VIPLevel = common.VIPLevelForGroup(user.Group)
	return nil
}

func (user *User) ToBaseUser() *UserBase {
	cache := &UserBase{
		Id:          user.Id,
		Group:       user.Group,
		Quota:       user.Quota,
		Status:      user.Status,
		Role:        user.Role,
		Username:    user.Username,
		Setting:     user.Setting,
		Email:       user.Email,
		AuthVersion: user.AuthVersion,
		CacheSchema: userCacheSchemaVersion,
	}
	return cache
}

// Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
func (user *User) GetAccessToken() string {
	if user.AccessToken == nil {
		return ""
	}
	return *user.AccessToken
}

// Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
func (user *User) SetAccessToken(token string) {
	user.AccessToken = &token
}

// RevokeUserAccessToken returns the generation actually revoked under the row lock.
//
// Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
func RevokeUserAccessToken(id int) (string, error) {
	var tokenRef string
	err := DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := lockForUpdate(tx).Select("id", "access_token").First(&user, id).Error; err != nil {
			return err
		}
		tokenRef = AccessTokenFingerprint(user.GetAccessToken())
		if tokenRef == "" {
			return nil
		}
		return tx.Model(&User{}).Where("id = ?", id).Updates(map[string]any{"access_token": nil, "access_token_created_at": nil}).Error
	})
	return tokenRef, err
}

func (user *User) GetSetting() dto.UserSetting {
	setting := dto.UserSetting{}
	if user.Setting != "" {
		err := common.Unmarshal([]byte(user.Setting), &setting)
		if err != nil {
			common.SysLog(common.LogText("failed to unmarshal setting: %s", err.Error()))
		}
	}
	return setting
}

func (user *User) SetSetting(setting dto.UserSetting) {
	settingBytes, err := common.Marshal(setting)
	if err != nil {
		common.SysLog(common.LogText("failed to marshal setting: %s", err.Error()))
		return
	}
	user.Setting = string(settingBytes)
}

func UpdateUserSetting(userId int, setting dto.UserSetting) error {
	if userId == 0 {
		return common.NewMessage("ID is empty!")
	}
	settingBytes, err := common.Marshal(setting)
	if err != nil {
		return err
	}
	settingValue := string(settingBytes)
	if err = DB.Model(&User{}).Where("id = ?", userId).Update("setting", settingValue).Error; err != nil {
		return err
	}
	return PublishUserAuthCache(userId)
}

// userBindColumns 允许通过 UpdateUserBindColumn 更新的第三方账号绑定列白名单。
// 列名只可能来自代码内部的 provider 实现，白名单是防御纵深，不依赖调用方自律。
var userBindColumns = map[string]bool{
	"github_id":   true,
	"discord_id":  true,
	"oidc_id":     true,
	"linux_do_id": true,
	"wechat_id":   true,
}

// UpdateUserBindColumn 第三方账号绑定字段的专用更新。
// 绑定操作必须只写绑定列：若改为“读取完整用户 → 改一个字段 → 整体更新”，
// 读快照期间并发发生的封禁、降权或分组变更会被旧快照覆盖恢复。
// 角色、状态、分组只允许通过各自带锁/CAS 的专用方法修改。
func UpdateUserBindColumn(userId int, column string, value string) error {
	if userId <= 0 {
		return common.NewMessage("ID is empty!")
	}
	if !userBindColumns[column] {
		return fmt.Errorf("invalid user bind column: %s", column)
	}
	return DB.Model(&User{}).Where("id = ?", userId).Update(column, value).Error
}

// 根据用户角色生成默认的边栏配置
func generateDefaultSidebarConfigForRole(userRole int) string {
	defaultConfig := map[string]any{}

	// 聊天区域 - 所有用户都可以访问
	defaultConfig["chat"] = map[string]any{
		"enabled":    true,
		"playground": true,
		"chat":       true,
	}

	// 控制台区域 - 所有用户都可以访问
	defaultConfig["console"] = map[string]any{
		"enabled":    true,
		"detail":     true,
		"token":      true,
		"log":        true,
		"midjourney": true,
		"task":       true,
	}

	// 个人中心区域 - 所有用户都可以访问
	defaultConfig["personal"] = map[string]any{
		"enabled":  true,
		"topup":    true,
		"invoices": true,
		"personal": true,
	}

	// 管理员区域 - 根据角色决定
	if userRole == common.RoleAdminUser {
		// 管理员可以访问管理员区域，但不能访问系统设置
		defaultConfig["admin"] = map[string]any{
			"enabled":            true,
			"channel":            true,
			"models":             true,
			"redemption":         true,
			"invoice_management": true,
			"user":               true,
			"setting":            false, // 管理员不能访问系统设置
		}
	} else if userRole == common.RoleRootUser {
		// 超级管理员可以访问所有功能
		defaultConfig["admin"] = map[string]any{
			"enabled":            true,
			"channel":            true,
			"models":             true,
			"redemption":         true,
			"invoice_management": true,
			"user":               true,
			"setting":            true,
		}
	}
	// 普通用户不包含admin区域

	// 转换为JSON字符串
	configBytes, err := common.Marshal(defaultConfig)
	if err != nil {
		common.SysLog(common.LogText("failed to generate the default sidebar config: %s", err.Error()))
		return ""
	}

	return string(configBytes)
}

// CheckUserExistOrDeleted check if user exist or deleted, if not exist, return false, nil, if deleted or exist, return true, nil
func CheckUserExistOrDeleted(username string, email string) (bool, error) {
	var user User
	query := personalUsers(DB.Unscoped())
	email = NormalizeEmail(email)
	if email == "" {
		query = query.Where("username = ?", username)
	} else {
		query = query.Where("(username = ? OR LOWER(email) = ?)", username, email)
	}
	err := query.Select("id").Take(&user).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// not exist, return false, nil
			return false, nil
		}
		// other error, return false, err
		return false, err
	}
	// exist, return true, nil
	return true, nil
}

func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func emailQuery(tx *gorm.DB, email string) *gorm.DB {
	if tx == nil {
		tx = DB
	}
	return personalUsers(tx.Unscoped()).Model(&User{}).Where("LOWER(email) = ?", NormalizeEmail(email))
}

func CountUsersByEmail(email string) (int64, error) {
	email = NormalizeEmail(email)
	if email == "" {
		return 0, nil
	}
	var count int64
	err := emailQuery(DB, email).Count(&count).Error
	return count, err
}

func IsEmailAvailable(email string, excludeUserID int) (bool, error) {
	email = NormalizeEmail(email)
	if email == "" {
		return true, nil
	}
	query := emailQuery(DB, email)
	if excludeUserID > 0 {
		query = query.Where("id <> ?", excludeUserID)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count == 0, nil
}

func EnsureEmailAvailable(email string, excludeUserID int) error {
	available, err := IsEmailAvailable(email, excludeUserID)
	if err != nil {
		return err
	}
	if !available {
		return ErrEmailAlreadyTaken
	}
	return nil
}

// withNormalizedEmailLock serializes concurrent writers that target the same
// normalized email inside tx, so a "check then write" sequence cannot be raced
// by two transactions. It must be called inside an active transaction; the lock
// is scoped to that transaction and released on commit/rollback.
//
// An empty email is allowed to repeat and needs no serialization.
func withNormalizedEmailLock(tx *gorm.DB, email string, fn func(tx *gorm.DB) error) error {
	if err := lockNormalizedEmail(tx, email); err != nil {
		return err
	}
	return fn(tx)
}

func lockNormalizedEmail(tx *gorm.DB, email string) error {
	email = NormalizeEmail(email)
	if email == "" {
		return nil
	}
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", email).Error
}

func GetMaxUserId() int {
	var user User
	DB.Unscoped().Last(&user)
	return user.Id
}

func personalUsers(tx *gorm.DB) *gorm.DB {
	switch domain.Current() {
	case domain.Platform:
		tx = tx.Where("role IN ?", []int{common.RoleAdminUser, common.RoleRootUser})
	case domain.Enterprise, domain.Relay:
		tx = tx.Where("1 = 0")
	}
	return tx.Where("account_type = ? AND organization_id = 0", AccountPersonal)
}

func GetAllUsers(pageInfo *common.PageInfo, sortOptions ...UserSortOptions) (users []*User, total int64, err error) {
	// Start transaction
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	// Get total count within transaction
	err = personalUsers(tx.Unscoped()).Model(&User{}).Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Get paginated users within same transaction
	order := resolveUserSortOptions(sortOptions)
	err = order.Apply(personalUsers(tx.Unscoped())).Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Omit(privateUserColumns()...).Find(&users).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Commit transaction
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return users, total, nil
}

func SearchUsers(keyword string, group string, status *int, startIdx int, num int, sortOptions ...UserSortOptions) (users []*User, total int64, err error) {
	err = DB.Transaction(func(tx *gorm.DB) error {
		users, total, err = searchUsers(tx, keyword, group, status, startIdx, num, resolveUserSortOptions(sortOptions))
		return err
	})
	return users, total, err
}

func SearchRetailUsers(tx *gorm.DB, keyword, group string, status *int, startIdx, num int, order UserSortOptions) ([]*User, int64, error) {
	if domain.Current() != domain.Retail || startIdx < 0 || num < 1 || num > 100 {
		return nil, 0, ErrSiteMismatch
	}
	return searchUsers(tx, keyword, group, status, startIdx, num, order)
}

func searchUsers(tx *gorm.DB, keyword, group string, status *int, startIdx, num int, order UserSortOptions) ([]*User, int64, error) {
	var users []*User
	var total int64
	// 构建基础查询
	query := personalUsers(tx.Unscoped()).Model(&User{})

	// 构建搜索条件
	likeCondition := "username LIKE ? OR email LIKE ? OR display_name LIKE ?"
	likeArgs := []any{"%" + keyword + "%", "%" + keyword + "%", "%" + keyword + "%"}

	// 尝试将关键字转换为整数ID
	keywordInt, err := strconv.Atoi(keyword)
	if err == nil {
		// 如果是数字，同时搜索ID和其他字段
		likeCondition = "id = ? OR " + likeCondition
		likeArgs = append([]any{keywordInt}, likeArgs...)
	}

	query = query.Where("("+likeCondition+")", likeArgs...)
	if group != "" {
		query = query.Where(commonGroupCol+" = ?", group)
	}
	if status != nil {
		if *status == -1 {
			query = query.Where("deleted_at IS NOT NULL")
		} else {
			query = query.Where("deleted_at IS NULL").Where("status = ?", *status)
		}
	}

	// 获取总数
	err = query.Count(&total).Error
	if err != nil {
		return nil, 0, err
	}

	// 获取分页数据
	err = order.Apply(query.Omit(privateUserColumns()...)).Limit(num).Offset(startIdx).Find(&users).Error
	if err != nil {
		return nil, 0, err
	}

	return users, total, nil
}

// GetPersonalUserByID restricts direct management requests to the same
// account scope as the personal user list, even for a platform root operator.
func GetPersonalUserByID(id int) (*User, error) {
	return GetPersonalUserByIDWithDB(DB, id)
}

func GetPersonalUserByIDWithDB(tx *gorm.DB, id int) (*User, error) {
	if id <= 0 {
		return nil, gorm.ErrRecordNotFound
	}
	var user User
	err := personalUsers(tx).Omit(privateUserColumns()...).First(&user, id).Error
	return &user, err
}

func GetUserById(id int, selectAll bool) (*User, error) {
	if id == 0 {
		return nil, common.NewMessage("ID is empty!")
	}
	if u, err := organizationUserByID(id, selectAll); err != nil || u != nil {
		return u, err
	}
	user := User{Id: id}
	var err error = nil
	if selectAll {
		err = DB.First(&user, "id = ?", id).Error
	} else {
		err = DB.Omit(privateUserColumns()...).First(&user, "id = ?", id).Error
	}
	return &user, err
}

// GetSelfUserById reads dashboard profile data and password existence in one
// query. The password hash and management access token are never selected.
func GetSelfUserById(id int) (*User, error) {
	if id == 0 {
		return nil, common.NewMessage("ID is empty!")
	}
	if u, err := organizationUserByID(id, false); err != nil || u != nil {
		return u, err
	}
	var profile struct {
		User
		HasPassword bool `gorm:"column:has_password"`
	}
	err := DB.Model(&User{}).Select([]string{
		"id", "username", "display_name", accountRoleColumn(), "status", "email",
		"github_id", "discord_id", "oidc_id", "wechat_id", "telegram_id",
		"group", "vip_level", "quota", "used_quota", "request_count", "aff_code", "aff_count",
		"aff_quota", "aff_history", "inviter_id", "invitation_disabled", "linux_do_id", "setting",
		"stripe_customer", "auth_version", "created_at",
		"CASE WHEN password <> '' THEN 1 ELSE 0 END AS has_password",
	}).First(&profile, "id = ?", id).Error
	profile.User.HasPassword = profile.HasPassword
	return &profile.User, err
}

func GetUserIdByAffCode(affCode string) (int, error) {
	if affCode == "" {
		return 0, errors.New("affiliate code is empty")
	}
	var user User
	err := DB.Select("id", "invitation_disabled").First(&user, "aff_code = ?", affCode).Error
	if err == nil && user.InvitationDisabled {
		return 0, gorm.ErrRecordNotFound
	}
	return user.Id, err
}

// DeleteUserById soft-deletes a user and returns how many scoped access tokens
// were deleted with it.
func DeleteUserById(id int) (int64, error) {
	if id == 0 {
		return 0, common.NewMessage("ID is empty!")
	}
	user := User{Id: id}
	return user.Delete()
}

// HardDeleteUserById permanently deletes a user and returns how many scoped
// access tokens were deleted with it.
func HardDeleteUserById(id int) (int64, error) {
	if id == 0 {
		return 0, common.NewMessage("ID is empty!")
	}
	user := User{Id: id}
	return user.HardDelete()
}

// MigratePendingInvitationRewards credits legacy rewards and clears the source
// balance atomically so restarting or retrying the upgrade cannot credit twice.
func MigratePendingInvitationRewards() error {
	var pending []User
	if err := DB.Transaction(func(tx *gorm.DB) error {
		rewards := tx.Unscoped().Model(&User{}).Where("aff_quota > 0").Session(&gorm.Session{})
		eligible := rewards.Where("quota <= ? - aff_quota", common.MaxWalletQuota).Session(&gorm.Session{})
		if common.RedisEnabled {
			if err := lockForUpdate(eligible).Select("id", "aff_quota").Find(&pending).Error; err != nil {
				return err
			}
		}
		result := eligible.
			Clauses(clause.Set{
				{Column: clause.Column{Name: "quota"}, Value: gorm.Expr("quota + aff_quota")},
				{Column: clause.Column{Name: "aff_quota"}, Value: 0},
			}).
			UpdateColumns(map[string]any{})
		if result.Error != nil {
			return result.Error
		}
		// Queue balances that need more wallet capacity, preserving the totals
		// recorded when the invitation rewards were originally granted.
		var deferred []User
		if err := lockForUpdate(rewards).Select("id", "aff_quota").Find(&deferred).Error; err != nil {
			return err
		}
		now := common.GetTimestamp()
		for _, user := range deferred {
			if err := tx.Create(&InvitationReward{
				InviterId: user.Id, Quota: user.AffQuota, AvailableAt: now,
			}).Error; err != nil {
				return err
			}
			if err := rewards.Where("id = ?", user.Id).UpdateColumn("aff_quota", 0).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("migrate pending invitation rewards: %w", err)
	}
	for _, user := range pending {
		syncCreditUserQuotaCache(user.Id, user.AffQuota, "legacy invitation reward")
	}
	return nil
}

func (user *User) prepareForInsert(tx *gorm.DB) error {
	user.Email = NormalizeEmail(user.Email)
	if err := ensureEmailAvailableWithTx(tx, user.Email, 0); err != nil {
		return err
	}
	if user.Password == "" {
		return nil
	}
	var err error
	user.Password, err = common.HashAccountPassword(user.Password)
	return err
}

// BindEmailToUser atomically checks email availability and assigns it to the
// user, serializing concurrent binds of the same email so two accounts cannot
// end up sharing one address. The email is normalized before check and store.
func BindEmailToUser(user *User, email string) error {
	email = NormalizeEmail(email)
	if err := DB.Transaction(func(tx *gorm.DB) error {
		return withNormalizedEmailLock(tx, email, func(tx *gorm.DB) error {
			if err := ensureEmailAvailableWithTx(tx, email, user.Id); err != nil {
				return err
			}
			return tx.Model(&User{}).Where("id = ?", user.Id).Update("email", email).Error
		})
	}); err != nil {
		return err
	}
	if err := DB.First(user, user.Id).Error; err != nil {
		return err
	}
	return updateUserCache(*user)
}

func ensureEmailAvailableWithTx(tx *gorm.DB, email string, excludeUserID int) error {
	email = NormalizeEmail(email)
	if email == "" {
		return nil
	}
	query := emailQuery(tx, email)
	if excludeUserID > 0 {
		query = query.Where("id <> ?", excludeUserID)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrEmailAlreadyTaken
	}
	return nil
}

func (user *User) Insert(inviterId int) error {
	if err := DB.Transaction(func(tx *gorm.DB) error {
		return user.InsertWithTx(tx, inviterId)
	}); err != nil {
		return err
	}

	user.FinishInsert()
	return nil
}

func (user *User) FinishInsert() {
	inviterId := user.InviterId
	if reward := user.inviterReward; reward != nil {
		user.inviterReward = nil
		reward.afterCredit()
	}
	// 用户创建成功后，根据角色初始化边栏配置
	// 需要重新获取用户以确保有正确的ID和Role
	var createdUser User
	if err := DB.First(&createdUser, user.Id).Error; err == nil {
		// 生成基于角色的默认边栏配置
		defaultSidebarConfig := generateDefaultSidebarConfigForRole(createdUser.Role)
		if defaultSidebarConfig != "" {
			if err := ModifyUserSetting(createdUser.Id, func(setting *dto.UserSetting) {
				setting.SidebarModules = defaultSidebarConfig
			}); err != nil {
				common.SysError(common.LogText("initialize sidebar for user %d: %v", createdUser.Id, err))
			}
			common.SysLog(common.LogText("initialized the sidebar config for new user %s (role: %d)", createdUser.Username, createdUser.Role))
		}
	}

	if common.QuotaForNewUser > 0 {
		RecordLog(user.Id, LogTypeSystem, common.NewMessage("New user sign-up bonus {{quota}}", map[string]any{"quota": logger.FormatQuota(common.QuotaForNewUser)}))
	}
	if inviterId != 0 && operation_setting.IsPaymentComplianceConfirmed() && common.QuotaForInvitee > 0 {
		_ = IncreaseUserQuota(user.Id, common.QuotaForInvitee, true)
		RecordLog(user.Id, LogTypeSystem, common.NewMessage("Invitation code bonus {{quota}}", map[string]any{"quota": logger.FormatQuota(common.QuotaForInvitee)}))
	}
}

// InsertWithTx inserts a new user within an existing transaction.
// This is used for OAuth registration where user creation and binding need to be atomic.
// The inviter's wallet credit commits with the new account. FinishInsert publishes the cache update and logs.
func (user *User) InsertWithTx(tx *gorm.DB, inviterId int) error {
	user.inviterReward = nil
	return withNormalizedEmailLock(tx, user.Email, func(tx *gorm.DB) error {
		if err := user.prepareForInsert(tx); err != nil {
			return err
		}
		user.InviterId = 0
		if inviterId > 0 {
			var inviter User
			err := lockForUpdate(tx).Select("id", "invitation_disabled").First(&inviter, inviterId).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err == nil && !inviter.InvitationDisabled {
				user.InviterId = inviter.Id
			}
		}
		user.Quota = common.QuotaForNewUser
		user.AffCode = common.GetRandomString(4)

		if domain.Current() == domain.Retail {
			settings := user.GetSetting()
			settings.PermissionGroups = &[]string{}
			settings.PermissionPreferences = &dto.PermissionPreferences{}
			settings.LegacyPermissions = nil
			user.SetSetting(settings)
		} else if user.Setting == "" {
			user.SetSetting(dto.UserSetting{})
		}
		if err := tx.Create(user).Error; err != nil {
			return err
		}
		if err := user.storeDefaultPebbleAvatar(tx); err != nil {
			common.SysError(common.LogText("initialize default Pebble avatar for user %d: %v", user.Id, err))
			return common.NewMessage("Database error, please contact the administrator")
		}
		if user.InviterId == 0 {
			return nil
		}

		common.OptionMapRWMutex.RLock()
		reward := common.QuotaForInviter
		delay, _ := parseReferralDelay(common.OptionMap[InvitationRewardDelayOption])
		complianceConfirmed := operation_setting.IsPaymentComplianceConfirmed()
		common.OptionMapRWMutex.RUnlock()
		if !complianceConfirmed || reward <= 0 {
			return nil
		}
		if err := common.ValidateWalletQuota(reward); err != nil {
			return err
		}
		entry := InvitationReward{
			InviteeId: &user.Id, InviterId: user.InviterId, Quota: reward,
			AvailableAt: user.CreatedAt + delay,
		}
		if delay == 0 {
			credited, err := entry.creditWallet(tx)
			if err != nil {
				return err
			}
			if credited {
				entry.CreditedAt = common.GetTimestamp()
				entry.LogPending = true
			}
		}
		if err := tx.Create(&entry).Error; err != nil {
			return err
		}
		if entry.CreditedAt != 0 {
			user.inviterReward = &entry
		}
		return nil
	})
}

func (user *User) Update(updatePassword bool) error {
	var previousAuthVersion int64
	if err := DB.Model(&User{}).Where("id = ?", user.Id).Select("auth_version").Find(&previousAuthVersion).Error; err != nil {
		return err
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		return user.UpdateWithTx(tx, updatePassword)
	}); err != nil {
		return err
	}
	if err := updateUserCache(*user); err != nil {
		return err
	}
	if user.AuthVersion > previousAuthVersion {
		_, err := RevokeAllUserSessions(user.Id, "user_security_changed")
		return err
	}
	return nil
}

func (user *User) UpdateWithTx(tx *gorm.DB, updatePassword bool) error {
	var err error
	if updatePassword {
		user.Password, err = common.HashAccountPassword(user.Password)
		if err != nil {
			return err
		}
	}
	newUser := *user
	current := User{}
	if err = lockForUpdate(tx).First(&current, user.Id).Error; err != nil {
		return err
	}
	// Updates(struct) ignores zero values. Match that behavior when deciding
	// whether this request actually changes authentication-sensitive state;
	// partial self-profile updates intentionally leave role/status/group empty.
	authChanged := (updatePassword && current.Password != newUser.Password) ||
		(newUser.Role != 0 && current.Role != newUser.Role) ||
		(newUser.Status != 0 && current.Status != newUser.Status) ||
		(newUser.Group != "" && current.Group != newUser.Group)
	if authChanged {
		newUser.AuthVersion, err = IncrementUserAuthVersionWithTx(tx, user.Id)
		if err != nil {
			return err
		}
	}
	if newUser.Group != "" && newUser.Group != current.Group {
		updates, err := manualUserGroupColumns(current, newUser.Group)
		if err != nil {
			return err
		}
		if err := tx.Model(&current).Updates(updates).Error; err != nil {
			return err
		}
	}
	if err = tx.Model(&current).Omit(
		"access_token",
		"group",
		"vip_level",
		"setting",
		"quota",
		"used_quota",
		"request_count",
		"aff_count",
		"aff_quota",
		"aff_history",
		"auth_version",
	).Updates(newUser).Error; err != nil {
		return err
	}
	return tx.First(user, user.Id).Error
}

func (user *User) Edit(updatePassword bool) error {
	var previousAuthVersion int64
	if err := DB.Model(&User{}).Where("id = ?", user.Id).Select("auth_version").Find(&previousAuthVersion).Error; err != nil {
		return err
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		return user.EditWithTx(tx, updatePassword)
	}); err != nil {
		return err
	}
	if err := updateUserCache(*user); err != nil {
		return err
	}
	if user.AuthVersion > previousAuthVersion {
		_, err := RevokeAllUserSessions(user.Id, "user_security_changed")
		return err
	}
	return nil
}

func (user *User) EditWithTx(tx *gorm.DB, updatePassword bool) error {
	var err error
	if updatePassword {
		user.Password, err = common.HashAccountPassword(user.Password)
		if err != nil {
			return err
		}
	}

	newUser := *user
	current := User{}
	if err = lockForUpdate(tx).First(&current, user.Id).Error; err != nil {
		return err
	}
	// Subscription and top-up group changes have their own writers. A
	// previously opened profile must not undo a later VIP or plan change.
	if domain.Current() == domain.Retail {
		newUser.Group = current.Group
	}
	updates, err := manualUserGroupColumns(current, newUser.Group)
	if err != nil {
		return err
	}
	if newUser.PermissionGroups != nil {
		before := current.GetSetting()
		after := before
		after.PermissionGroups = newUser.PermissionGroups
		// Legacy clients submit a complete replacement, including explicit clears.
		after.PermissionPreferences = &dto.PermissionPreferences{Closed: true}
		after.LegacyPermissions = nil
		changed, err := mergeUserSetting(current.Setting, after, before)
		if err != nil {
			return err
		}
		updates["setting"] = changed
	}
	updates["username"] = newUser.Username
	updates["display_name"] = newUser.DisplayName
	updates["remark"] = newUser.Remark
	if updatePassword {
		updates["password"] = newUser.Password
	}
	authChanged := (updatePassword && current.Password != newUser.Password) || current.Group != newUser.Group
	if authChanged {
		newUser.AuthVersion, err = IncrementUserAuthVersionWithTx(tx, user.Id)
		if err != nil {
			return err
		}
	}
	if err = tx.Model(&current).Updates(updates).Error; err != nil {
		return err
	}
	return tx.First(user, user.Id).Error
}

func (user *User) ClearBinding(bindingType string) error {
	if user.Id == 0 {
		return errors.New("user id is empty")
	}

	bindingColumnMap := map[string]string{
		"email":    "email",
		"github":   "github_id",
		"discord":  "discord_id",
		"oidc":     "oidc_id",
		"wechat":   "wechat_id",
		"telegram": "telegram_id",
		"linuxdo":  "linux_do_id",
	}

	column, ok := bindingColumnMap[bindingType]
	if !ok {
		return errors.New("invalid binding type")
	}

	var emailChange emailGroupChange
	if err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&User{}).Where("id = ?", user.Id).Update(column, "").Error; err != nil {
			return err
		}
		if bindingType == "email" {
			var err error
			emailChange, err = changeEmailGroup(tx, user.Id, "", false)
			return err
		}
		if bindingType == ExternalIdentityProviderTelegram {
			return ReleaseExternalIdentityWithTx(tx, ExternalIdentityProviderTelegram, user.Id)
		}
		return nil
	}); err != nil {
		return err
	}

	publishEmailGroupChange(user.Id, emailChange)

	if err := DB.Where("id = ?", user.Id).First(user).Error; err != nil {
		return err
	}

	return updateUserCache(*user)
}

func (user *User) Delete() (int64, error) {
	return user.delete(nil)
}

func DeleteUserForSession(identity AuthSessionIdentity) (int64, error) {
	user := User{Id: identity.UserID}
	return user.delete(&identity)
}

func (user *User) delete(identity *AuthSessionIdentity) (int64, error) {
	if user.Id == 0 {
		return 0, common.NewMessage("ID is empty!")
	}
	var nextAuthVersion int64
	var revokedAccessTokens int64
	if err := DB.Transaction(func(tx *gorm.DB) error {
		if identity != nil {
			if err := ValidateAuthSessionWithTx(tx, *identity); err != nil {
				return err
			}
			var role int
			if err := tx.Model(&User{}).Where("id = ?", user.Id).Select(accountRoleColumn()).Scan(&role).Error; err != nil {
				return err
			}
			if role == common.RoleRootUser {
				return ErrCannotDeleteRootUser
			}
		}
		var err error
		nextAuthVersion, err = IncrementUserAuthVersionWithTx(tx, user.Id)
		if err != nil {
			return err
		}
		revokedAccessTokens, err = DeleteUserAccessTokensWithTx(tx, user.Id)
		if err != nil {
			return err
		}
		if err := cancelPendingInvitationReward(tx, user.Id); err != nil {
			return err
		}
		return tx.Delete(user).Error
	}); err != nil {
		return 0, err
	}
	if err := publishCommittedUserAuthVersion(user.Id, nextAuthVersion); err != nil {
		return revokedAccessTokens, err
	}
	if _, err := RevokeAllUserSessions(user.Id, "user_deleted"); err != nil {
		return revokedAccessTokens, err
	}
	return revokedAccessTokens, invalidateUserCache(user.Id)
}

func (user *User) HardDelete() (int64, error) {
	if user.Id == 0 {
		return 0, common.NewMessage("ID is empty!")
	}
	var tokens []Token
	var deletedAuthVersion int64
	var revokedAccessTokens int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		deletedAuthVersion, err = IncrementUserAuthVersionWithTx(tx, user.Id)
		if err != nil {
			return err
		}
		revokedAccessTokens, err = DeleteUserAccessTokensWithTx(tx, user.Id)
		if err != nil {
			return err
		}
		if common.RedisEnabled {
			if err := tx.Unscoped().Select("id", commonKeyCol).Where("user_id = ?", user.Id).Find(&tokens).Error; err != nil {
				return err
			}
		}
		if err := deleteUserAuthenticationData(tx, user.Id); err != nil {
			return err
		}
		if err := cancelPendingInvitationReward(tx, user.Id); err != nil {
			return err
		}
		return tx.Unscoped().Delete(user).Error
	})
	if err != nil {
		return 0, err
	}
	if err := publishCommittedUserAuthVersion(user.Id, deletedAuthVersion); err != nil {
		common.SysError(common.LogText("failed to publish auth tombstone after hard deleting user %d: %v", user.Id, err))
	}
	if err := invalidateTokensCache(tokens); err != nil {
		common.SysError(common.LogText("failed to invalidate token cache after hard deleting user %d: %v", user.Id, err))
	}
	if err := invalidateUserCache(user.Id); err != nil {
		common.SysError(common.LogText("failed to invalidate user cache after hard deleting user %d: %v", user.Id, err))
	}
	return revokedAccessTokens, nil
}

func deleteUserAuthenticationData(tx *gorm.DB, userId int) error {
	if err := releaseAllExternalIdentitiesWithTx(tx, userId); err != nil {
		return err
	}
	for _, authenticationData := range []any{
		&TwoFABackupCode{},
		&TwoFA{},
		&UserSession{},
		&AuthFlow{},
		&PasskeyCredential{},
		&Token{},
	} {
		if err := tx.Unscoped().Where("user_id = ?", userId).Delete(authenticationData).Error; err != nil {
			return err
		}
	}
	return deleteUserOAuthBindingsByUserId(tx, userId)
}

// ValidateAndFill is for personal credentials without a tenant context.
func (user *User) ValidateAndFill() error {
	_, err := user.ValidateSitePassword(nil)
	return err
}

// ValidateSitePassword returns a nonempty, single-use password change token
// instead of a login for a newly provisioned organization administrator.
func (user *User) ValidateSitePassword(site *Site) (string, error) {
	password := user.Password
	username := strings.TrimSpace(user.Username)
	if username == "" || password == "" {
		return "", ErrUserEmptyCredentials
	}
	matched, err := loginAccount(site, username)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, ErrEmailNotFound) || errors.Is(err, ErrEmailAmbiguous) {
			return "", ErrInvalidCredentials
		}
		return "", fmt.Errorf("%w: %v", ErrDatabase, err)
	}
	if matched.Password == "" || !common.ValidatePasswordAndHash(password, matched.Password) {
		return "", ErrInvalidCredentials
	}
	if matched.Status == common.UserStatusDisabled && matched.AccountType == AccountOrganization {
		return startAdministratorPasswordChange(site, matched)
	}
	if matched.Status != common.UserStatusEnabled {
		return "", ErrInvalidCredentials
	}
	*user = *matched
	return "", nil
}

func loginAccount(site *Site, username string) (*User, error) {
	if domain.Current() != "" && (site == nil || !ownsIdentity(site.Kind)) {
		return nil, gorm.ErrRecordNotFound
	}
	query := personalUsers(DB)
	if site != nil && site.Kind == SiteOrganization {
		if site.OrganizationID == nil || *site.OrganizationID <= 0 || site.ID <= 0 || organizationDisabled {
			return nil, gorm.ErrRecordNotFound
		}
		if organizationDB != nil {
			return organizationLogin(*site.OrganizationID, username)
		}
		query = DB.Where("account_type = ? AND organization_id = ?", AccountOrganization, *site.OrganizationID)
	} else if site != nil && (site.OrganizationID != nil || site.Kind != SitePlatform && site.Kind != SiteRetail) {
		return nil, gorm.ErrRecordNotFound
	}
	// Keep username precedence, including when the username is an address.
	var matched User
	err := query.Session(&gorm.Session{}).Where("username = ?", username).First(&matched).Error
	if errors.Is(err, gorm.ErrRecordNotFound) && strings.Contains(username, "@") {
		return uniqueUserByEmail(query, username)
	}
	return &matched, err
}

func (user *User) FillUserById() error {
	if user.Id == 0 {
		return common.NewMessage("ID is empty!")
	}
	loaded, err := GetUserById(user.Id, false)
	if err != nil {
		return err
	}
	*user = *loaded
	return nil
}

func (user *User) FillUserByEmail() error {
	if user.Email == "" {
		return common.NewMessage("Email is empty!")
	}
	matched, err := GetUniqueUserByEmail(user.Email)
	if err != nil {
		return err
	}
	*user = *matched
	return nil
}

func (user *User) FillUserByGitHubId() error {
	if user.GitHubId == "" {
		return common.NewMessage("GitHub ID is empty!")
	}
	DB.Where(User{GitHubId: user.GitHubId}).First(user)
	return nil
}

func (user *User) FillUserByDiscordId() error {
	if user.DiscordId == "" {
		return common.NewMessage("Discord ID is empty!")
	}
	DB.Where(User{DiscordId: user.DiscordId}).First(user)
	return nil
}

func (user *User) FillUserByOidcId() error {
	if user.OidcId == "" {
		return common.NewMessage("OIDC ID is empty!")
	}
	DB.Where(User{OidcId: user.OidcId}).First(user)
	return nil
}

func (user *User) FillUserByWeChatId() error {
	if user.WeChatId == "" {
		return common.NewMessage("WeChat ID is empty!")
	}
	DB.Where(User{WeChatId: user.WeChatId}).First(user)
	return nil
}

func (user *User) FillUserByTelegramId() error {
	if user.TelegramId == "" {
		return common.NewMessage("Telegram ID is empty!")
	}
	err := DB.Where(User{TelegramId: user.TelegramId}).First(user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return common.NewMessage("This Telegram account is not linked. Sign in using another method and link it first.")
	}
	return nil
}

func IsEmailAlreadyTaken(email string) bool {
	count, err := CountUsersByEmail(email)
	return err == nil && count > 0
}

func GetUniqueUserByEmail(email string) (*User, error) {
	return uniqueUserByEmail(personalUsers(DB), email)
}

func uniqueUserByEmail(query *gorm.DB, email string) (*User, error) {
	email = NormalizeEmail(email)
	if email == "" {
		return nil, ErrEmailNotFound
	}
	var candidates []User
	if err := query.Where("LOWER(email) = ?", email).Find(&candidates).Error; err != nil {
		return nil, err
	}
	// Compare normalized emails in Go so accent-insensitive database collations
	// cannot match look-alike addresses.
	var matched *User
	for i := range candidates {
		if NormalizeEmail(candidates[i].Email) != email {
			continue
		}
		if matched != nil {
			return nil, ErrEmailAmbiguous
		}
		matched = &candidates[i]
	}
	if matched == nil {
		return nil, ErrEmailNotFound
	}
	return matched, nil
}

func IsWeChatIdAlreadyTaken(wechatId string) bool {
	return DB.Unscoped().Where("wechat_id = ?", wechatId).Find(&User{}).RowsAffected == 1
}

func IsGitHubIdAlreadyTaken(githubId string) bool {
	return DB.Unscoped().Where("github_id = ?", githubId).Find(&User{}).RowsAffected == 1
}

func IsDiscordIdAlreadyTaken(discordId string) bool {
	return DB.Unscoped().Where("discord_id = ?", discordId).Find(&User{}).RowsAffected == 1
}

func IsOidcIdAlreadyTaken(oidcId string) bool {
	return DB.Where("oidc_id = ?", oidcId).Find(&User{}).RowsAffected == 1
}

func IsTelegramIdAlreadyTaken(telegramId string) bool {
	return DB.Unscoped().Where("telegram_id = ?", telegramId).Find(&User{}).RowsAffected == 1
}

func ResetUserPasswordByEmail(email string, password string) error {
	if email == "" || password == "" {
		return common.NewMessage("Email or password is empty!")
	}
	user, err := GetUniqueUserByEmail(email)
	if err != nil {
		return err
	}
	hashedPassword, err := common.HashAccountPassword(password)
	if err != nil {
		return err
	}
	if err = DB.Transaction(func(tx *gorm.DB) error {
		if _, err := IncrementUserAuthVersionWithTx(tx, user.Id); err != nil {
			return err
		}
		return tx.Model(&User{}).Where("id = ?", user.Id).Update("password", hashedPassword).Error
	}); err != nil {
		return err
	}
	if err := PublishUserAuthCache(user.Id); err != nil {
		return err
	}
	_, err = RevokeAllUserSessions(user.Id, "password_reset")
	return err
}

func IsAdmin(userId int) bool {
	if domain.Current() == domain.Retail || userId == 0 {
		return false
	}
	var user User
	err := DB.Where("id = ?", userId).Select("role").Find(&user).Error
	if err != nil {
		common.SysLog(common.LogText("no such user %s", err.Error()))
		return false
	}
	return user.Role >= common.RoleAdminUser
}

// ValidateAccessToken resolves a legacy plaintext access token. After the
// transition deadline it rejects every value without querying the database.
//
// Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
func ValidateAccessToken(token string) (*User, error) {
	if token == "" {
		return nil, nil
	}
	if LegacyAccessTokensRetired(common.GetTimestamp()) {
		return nil, ErrLegacyAccessTokenRetired
	}
	token = strings.Replace(token, "Bearer ", "", 1)
	user := &User{}
	err := DB.Where("access_token = ?", token).First(user).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: %v", ErrDatabase, err)
	}
	return user, nil
}

// GetUserQuota gets quota from Redis first, falls back to DB if needed
func GetUserQuota(id int, fromDB bool) (quota int, err error) {
	if !fromDB && common.RedisEnabled {
		return getUserQuotaCache(id)
	}
	err = DB.Model(&User{}).Where("id = ?", id).Select("quota").Find(&quota).Error
	if err != nil {
		return 0, err
	}

	return quota, nil
}

func GetUserUsedQuota(id int) (quota int, err error) {
	err = DB.Model(&User{}).Where("id = ?", id).Select("used_quota").Find(&quota).Error
	return quota, err
}

func GetUserEmail(id int) (email string, err error) {
	if u, lookupErr := organizationUserByID(id, false); lookupErr != nil {
		return "", lookupErr
	} else if u != nil {
		return u.Email, nil
	}
	err = DB.Model(&User{}).Where("id = ?", id).Select("email").Find(&email).Error
	return email, err
}

// GetUserGroup gets group from Redis first, falls back to DB if needed
func GetUserGroup(id int, fromDB bool) (group string, err error) {
	defer func() {
		// Update Redis cache asynchronously on successful DB read
		if shouldUpdateRedis(fromDB, err) {
			gopool.Go(func() {
				if err := RefreshUserGroupCache(id); err != nil {
					common.SysLog(common.LogText("failed to update user group cache: %s", err.Error()))
				}
			})
		}
	}()
	if !fromDB && common.RedisEnabled {
		group, err := getUserGroupCache(id)
		if err == nil {
			return group, nil
		}
		// Don't return error - fall through to DB
	}
	fromDB = true
	if u, lookupErr := organizationUserByID(id, false); lookupErr != nil {
		return "", lookupErr
	} else if u != nil {
		return u.Group, nil
	}
	err = DB.Model(&User{}).Where("id = ?", id).Select(commonGroupCol).Find(&group).Error
	if err != nil {
		return "", err
	}

	return group, nil
}

// GetUserSetting gets setting from Redis first, falls back to DB if needed
func GetUserSetting(id int, fromDB bool) (settingMap dto.UserSetting, err error) {
	var setting string
	defer func() {
		// Update Redis cache asynchronously on successful DB read
		if shouldUpdateRedis(fromDB, err) {
			gopool.Go(func() {
				if err := PublishUserAuthCache(id); err != nil {
					common.SysLog(common.LogText("failed to update user setting cache: %s", err.Error()))
				}
			})
		}
	}()
	if !fromDB && common.RedisEnabled {
		setting, err := getUserSettingCache(id)
		if err == nil {
			return setting, nil
		}
		// Don't return error - fall through to DB
	}
	fromDB = true
	// can be nil setting
	var safeSetting sql.NullString
	if u, lookupErr := organizationUserByID(id, false); lookupErr != nil {
		return settingMap, lookupErr
	} else if u != nil {
		return u.GetSetting(), nil
	}
	err = DB.Model(&User{}).Where("id = ?", id).Select("setting").Find(&safeSetting).Error
	if err != nil {
		return settingMap, err
	}
	if safeSetting.Valid {
		setting = safeSetting.String
	} else {
		setting = ""
	}
	userBase := &UserBase{
		Setting: setting,
	}
	return userBase.GetSetting(), nil
}

func IncreaseUserQuota(id int, quota int, db bool) (err error) {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	if err := common.ValidateWalletQuota(quota); err != nil {
		return err
	}
	if !db && common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUserQuota, id, quota)
		if cacheErr := cacheIncrUserQuota(id, int64(quota)); cacheErr != nil {
			common.SysLog(common.LogText("failed to increase user quota: %s", cacheErr.Error()))
		}
		return nil
	}
	if err := increaseUserQuota(singleQuotaUpdate(&User{}), id, quota); err != nil {
		discardQuotaCache(id)
		return err
	}
	if cacheErr := cacheIncrUserQuota(id, int64(quota)); cacheErr != nil {
		common.SysLog(common.LogText("failed to increase user quota: %s", cacheErr.Error()))
	}
	return nil
}

func increaseUserQuota(tx *gorm.DB, id int, quota int) error {
	result := tx.Model(&User{}).
		Where("id = ? AND quota <= ?", id, common.MaxWalletQuota-quota).
		Update("quota", gorm.Expr("quota + ?", quota))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}
	var count int64
	if err := tx.Model(&User{}).Where("id = ?", id).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return gorm.ErrRecordNotFound
	}
	return ErrWalletQuotaLimitExceeded
}

func DecreaseUserQuota(id int, quota int, db bool) (err error) {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	if !db && common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUserQuota, id, -quota)
		if cacheErr := cacheDecrUserQuota(id, int64(quota)); cacheErr != nil {
			common.SysLog(common.LogText("failed to decrease user quota: %s", cacheErr.Error()))
		}
		return nil
	}
	if err := debitQuota(&userDebits, id, quota, decreaseUserQuota); err != nil {
		discardQuotaCache(id)
		return err
	}
	if cacheErr := cacheDecrUserQuota(id, int64(quota)); cacheErr != nil {
		common.SysLog(common.LogText("failed to decrease user quota: %s", cacheErr.Error()))
	}
	return nil
}

func decreaseUserQuota(id int, quota int) error {
	result := singleQuotaUpdate(&User{}).Where("id = ?", id).Update("quota", gorm.Expr("quota - ?", quota))
	if result.Error == nil && result.RowsAffected == 0 && quota != 0 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}

func DeltaUpdateUserQuota(id int, delta int) (err error) {
	if delta == 0 {
		return nil
	}
	if delta > 0 {
		return IncreaseUserQuota(id, delta, false)
	} else {
		return DecreaseUserQuota(id, -delta, false)
	}
}

//func GetRootUserEmail() (email string) {
//	DB.Model(&User{}).Where("role = ?", common.RoleRootUser).Select("email").Find(&email)
//	return email
//}

func UpdateUserLastLoginAt(id int) {
	if err := authAccount(DB, id).Where("id = ?", id).Update("last_login_at", common.GetTimestamp()).Error; err != nil {
		common.SysLog(common.LogText("failed to update user last_login_at: %s", err.Error()))
	}
}

func UpdateUserUsedQuotaAndRequestCount(id int, quota int) {
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUsedQuota, id, quota)
		addNewRecord(BatchUpdateTypeRequestCount, id, 1)
		return
	}
	recordUsage(&userUsageWrites, id, quota, updateUserUsedQuotaAndRequestCount)
}

// UpdateUserUsedQuota adjusts accumulated usage without changing request count.
func UpdateUserUsedQuota(id int, quota int) {
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUsedQuota, id, quota)
		return
	}
	if err := DB.Model(&User{}).Where("id = ?", id).Update("used_quota", gorm.Expr("used_quota + ?", quota)).Error; err != nil {
		common.SysLog(common.LogText("failed to update user used quota: %s", err.Error()))
	}
}

func updateUserUsedQuotaAndRequestCount(id int, quota int, count int) error {
	err := singleQuotaUpdate(&User{}).Where("id = ?", id).
		Updates(map[string]any{
			"used_quota":    gorm.Expr("used_quota + ?", quota),
			"request_count": gorm.Expr("request_count + ?", count),
		}).Error
	if err != nil {
		common.SysLog(common.LogText("failed to update user usage: user_id=%d, delta_quota=%d, requests=%d, error=%s", id, quota, count, err.Error()))
	}
	return err
}

func updateUserQuotaUsedQuotaAndRequestCount(db *gorm.DB, id, quota, usedQuota, requestCount int) error {
	if quota == 0 && usedQuota == 0 && requestCount == 0 {
		return nil
	}

	return db.Model(&User{}).Where("id = ?", id).Updates(
		map[string]any{
			"quota":         gorm.Expr("quota + ?", quota),
			"used_quota":    gorm.Expr("used_quota + ?", usedQuota),
			"request_count": gorm.Expr("request_count + ?", requestCount),
		},
	).Error
}

// GetUsernameById gets username from Redis first, falls back to DB if needed
func GetUsernameById(id int, fromDB bool) (username string, err error) {
	defer func() {
		// Update Redis cache asynchronously on successful DB read
		if shouldUpdateRedis(fromDB, err) {
			gopool.Go(func() {
				if err := PublishUserAuthCache(id); err != nil {
					common.SysLog(common.LogText("failed to update user name cache: %s", err.Error()))
				}
			})
		}
	}()
	if !fromDB && common.RedisEnabled {
		username, err := getUserNameCache(id)
		if err == nil {
			return username, nil
		}
		// Don't return error - fall through to DB
	}
	fromDB = true
	if u, lookupErr := organizationUserByID(id, false); lookupErr != nil {
		return "", lookupErr
	} else if u != nil {
		return u.Username, nil
	}
	err = DB.Model(&User{}).Where("id = ?", id).Select("username").Find(&username).Error
	if err != nil {
		return "", err
	}

	return username, nil
}

func IsLinuxDOIdAlreadyTaken(linuxDOId string) bool {
	var user User
	err := DB.Unscoped().Where("linux_do_id = ?", linuxDOId).First(&user).Error
	return !errors.Is(err, gorm.ErrRecordNotFound)
}

func (user *User) FillUserByLinuxDOId() error {
	if user.LinuxDOId == "" {
		return errors.New("linux do id is empty")
	}
	err := DB.Where("linux_do_id = ?", user.LinuxDOId).First(user).Error
	return err
}

func RootUserExists() bool {
	if domain.Current() == domain.Retail {
		return false
	}
	var user User
	err := DB.Where("role = ?", common.RoleRootUser).First(&user).Error
	if err != nil {
		return false
	}
	return true
}
