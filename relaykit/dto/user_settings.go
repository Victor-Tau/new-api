package dto

const PebbleAvatarMaxIndex = 15

type PebbleAvatar struct {
	Trait   int  `json:"trait"`
	Eyes    int  `json:"eyes"`
	Palette int  `json:"palette"`
	Blush   bool `json:"blush"`
}

func (p PebbleAvatar) Valid() bool {
	return min(p.Trait, p.Eyes, p.Palette) >= 0 &&
		max(p.Trait, p.Eyes, p.Palette) <= PebbleAvatarMaxIndex
}

// LegacyPermissions is the upper bound of pre-migration access. It cannot
// confer access to a newly published permission group with the same code.
type LegacyPermissions struct {
	Groups  []string `json:"groups"`
	Auto    []string `json:"auto"`
	Default string   `json:"default"`
}

// A missing preferences object with empty grants is ambiguous on upgrade.
type PermissionPreferences struct {
	Closed    bool     `json:"closed,omitempty"`
	Excluded  []string `json:"excluded,omitempty"`
	Inherited []string `json:"inherited,omitempty"`
}

type UserSetting struct {
	PermissionPreferences            *PermissionPreferences `json:"permission_preferences,omitempty"`
	LegacyPermissions                *LegacyPermissions     `json:"legacy_permissions,omitempty"`
	PermissionGroups                 *[]string              `json:"permission_groups,omitempty"`
	VerifiedDiscountDomain           string                 `json:"verified_discount_domain,omitempty"`
	Pebble                           *PebbleAvatar          `json:"pebble,omitempty"`
	EmailGroup                       string                 `json:"email_group,omitempty"`
	NotifyType                       string                 `json:"notify_type,omitempty"`                          // QuotaWarningType 额度预警类型
	QuotaWarningThreshold            float64                `json:"quota_warning_threshold,omitempty"`              // QuotaWarningThreshold 额度预警阈值
	QuotaWarningEnabled              *bool                  `json:"quota_warning_enabled,omitempty"`                // 是否接收余额不足提醒，未设置时接收
	WebhookUrl                       string                 `json:"webhook_url,omitempty"`                          // WebhookUrl webhook地址
	WebhookSecret                    string                 `json:"webhook_secret,omitempty"`                       // WebhookSecret webhook密钥
	NotificationEmail                string                 `json:"notification_email,omitempty"`                   // NotificationEmail 通知邮箱地址
	BarkUrl                          string                 `json:"bark_url,omitempty"`                             // BarkUrl Bark推送URL
	GotifyUrl                        string                 `json:"gotify_url,omitempty"`                           // GotifyUrl Gotify服务器地址
	GotifyToken                      string                 `json:"gotify_token,omitempty"`                         // GotifyToken Gotify应用令牌
	GotifyPriority                   int                    `json:"gotify_priority"`                                // GotifyPriority Gotify消息优先级
	UpstreamModelUpdateNotifyEnabled bool                   `json:"upstream_model_update_notify_enabled,omitempty"` // 是否接收上游模型更新定时检测通知（仅管理员）
	ChannelNotifyEnabled             *bool                  `json:"channel_notify_enabled,omitempty"`               // 是否接收渠道通知（仅管理员），未设置时 root 接收、其他管理员不接收
	SidebarModules                   string                 `json:"sidebar_modules,omitempty"`                      // SidebarModules 左侧边栏模块配置
	BillingPreference                string                 `json:"billing_preference,omitempty"`                   // BillingPreference 扣费策略（订阅/钱包）
	Language                         string                 `json:"language,omitempty"`                             // Language 用户语言偏好 (zh, en)
}

var (
	NotifyTypeEmail   = "email"   // Email 邮件
	NotifyTypeWebhook = "webhook" // Webhook
	NotifyTypeBark    = "bark"    // Bark 推送
	NotifyTypeGotify  = "gotify"  // Gotify 推送
)
