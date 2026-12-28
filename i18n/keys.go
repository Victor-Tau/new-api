package i18n

// Message keys of i18n/locales/*.yaml, for text the backend translates itself:
// errors returned to AI clients, emails and notifications. Web console messages
// are not listed here; the web console translates them (see common.Message).

// Errors returned to AI clients
const (
	MsgDatabaseError          = "common.database_error"
	MsgAuthUserBanned         = "auth.user_banned"
	MsgTokenGetInfoFailed     = "token.get_info_failed"
	MsgTokenInvalid           = "token.invalid"
	MsgTokenNotProvided       = "token.not_provided"
	MsgTokenStatusUnavailable = "token.status_unavailable"

	MsgAuthClientIPUnresolved     = "auth.client_ip_unresolved"
	MsgAuthTokenIPNotAllowed      = "auth.token_ip_not_allowed"
	MsgAuthTokenGroupForbidden    = "auth.token_group_forbidden"
	MsgAuthTokenGroupDeprecated   = "auth.token_group_deprecated"
	MsgAuthChannelSelectForbidden = "auth.channel_select_forbidden"

	MsgRateLimitReached      = "rate_limit.reached"
	MsgRateLimitTotalReached = "rate_limit.total_reached"
	MsgRelayBusy             = "relay.busy"
	MsgRiskInvalidSession    = "relay.invalid_inbound_session"
	MsgRiskSessionBlocked    = "relay.session_blocked"
	MsgRelayUserConcurrency  = "relay.user_concurrency"

	MsgDistributorInvalidRequest               = "distributor.invalid_request"
	MsgDistributorInvalidChannelId             = "distributor.invalid_channel_id"
	MsgDistributorChannelDisabled              = "distributor.channel_disabled"
	MsgDistributorTokenNoModelAccess           = "distributor.token_no_model_access"
	MsgDistributorTokenModelForbidden          = "distributor.token_model_forbidden"
	MsgDistributorModelNameRequired            = "distributor.model_name_required"
	MsgDistributorInvalidPlayground            = "distributor.invalid_playground_request"
	MsgDistributorGroupAccessDenied            = "distributor.group_access_denied"
	MsgDistributorGetChannelFailed             = "distributor.get_channel_failed"
	MsgDistributorModelNotFound                = "distributor.model_not_found"
	MsgDistributorNoAvailableChannel           = "distributor.no_available_channel"
	MsgDistributorNoAvailableChannelTaskPlugin = "distributor.no_available_channel_task_plugin"
	MsgDistributorInvalidParseModel            = "distributor.invalid_request_parse_model"

	MsgQuotaUserInsufficient             = "quota.user_insufficient"
	MsgQuotaPreConsumeInsufficient       = "quota.pre_consume_insufficient"
	MsgQuotaSubscriptionInsufficient     = "quota.subscription_insufficient"
	MsgRelayModelPriceNotConfigured      = "relay.model_price_not_configured"
	MsgRelayModelPriceNotConfiguredAdmin = "relay.model_price_not_configured_admin"
	MsgRelayTaskUsagePriceUnsupported    = "relay.task_usage_price_unsupported"
	MsgRelaySharedTaskPriceNeedsOverride = "relay.shared_task_price_needs_override"
	MsgRelayTaskPriceNotConfigured       = "relay.task_price_not_configured"
	MsgRelayTaskChannelDisabled          = "relay.task_channel_disabled"
	MsgRelayGroupSaturated               = "relay.group_saturated"
	MsgRelayGroupUpstreamSaturated       = "relay.group_upstream_saturated"
	MsgRelayCPRUnavailable               = "relay.cpr_transport_unavailable"
	MsgRelayCPRWSCreateTooLarge          = "relay.cpr_ws_create_too_large"
	MsgRelayCodexCatalogUnavailable      = "relay.codex_catalog_unavailable"
	MsgRelayRetryGetChannelFailed        = "relay.retry_get_channel_failed"
	MsgRelayRetryNoAvailableChannel      = "relay.retry_no_available_channel"
	MsgRelayAccessTokenUnsupported       = "relay.access_token_unsupported"
	MsgRelayRequestRejected              = "relay.request_rejected"
	MsgRelayRequestPluginFailed          = "relay.request_plugin_failed"
	MsgRelayResponseRejected             = "relay.response_rejected"
	MsgRelayUpstreamNoOutput             = "relay.upstream_no_output"
)

// Emails and the name of the token created at registration, in the
// recipient's language
const (
	MsgUserDefaultTokenName = "user.default_token_name"

	MsgEmailAutomatedFooter = "email.automated_footer"

	MsgEmailVerificationSubject  = "email.verification.subject"
	MsgEmailVerificationPreview  = "email.verification.preview"
	MsgEmailVerificationGreeting = "email.verification.greeting"
	MsgEmailVerificationIntro    = "email.verification.intro"
	MsgEmailVerificationCode     = "email.verification.code"
	MsgEmailVerificationValidity = "email.verification.validity"
	MsgEmailVerificationIgnore   = "email.verification.ignore"

	MsgEmailPasswordResetSubject       = "email.password_reset.subject"
	MsgEmailPasswordResetPreview       = "email.password_reset.preview"
	MsgEmailPasswordResetHeading       = "email.password_reset.heading"
	MsgEmailPasswordResetGreeting      = "email.password_reset.greeting"
	MsgEmailPasswordResetRequestPrefix = "email.password_reset.request_prefix"
	MsgEmailPasswordResetRequestSuffix = "email.password_reset.request_suffix"
	MsgEmailPasswordResetLink          = "email.password_reset.link"
	MsgEmailPasswordResetValidity      = "email.password_reset.validity"
	MsgEmailPasswordResetLinkFallback  = "email.password_reset.link_fallback"
	MsgEmailPasswordResetIgnoreHeading = "email.password_reset.ignore_heading"
	MsgEmailPasswordResetIgnore        = "email.password_reset.ignore"
	MsgEmailPasswordResetNotice        = "email.password_reset.security_notice"

	MsgEmailBindingSubject    = "email.binding.subject"
	MsgEmailBindingOldSubject = "email.binding.old_subject"
	MsgEmailBindingNewHeading = "email.binding.new_heading"
	MsgEmailBindingOldHeading = "email.binding.old_heading"
	MsgEmailBindingNewIntro   = "email.binding.new_intro"
	MsgEmailBindingOldIntro   = "email.binding.old_intro"
	MsgEmailBindingCode       = "email.binding.code"
	MsgEmailBindingValidity   = "email.binding.validity"
	MsgEmailBindingNewAdvice  = "email.binding.new_advice"
	MsgEmailBindingOldAdvice  = "email.binding.old_advice"

	MsgEmailSecurityNoticeSubject = "email.security_notice.subject"
	MsgEmailSecurityNoticeHeading = "email.security_notice.heading"
	MsgEmailSecurityNoticeChanged = "email.security_notice.changed"
	MsgEmailSecurityNoticeAdvice  = "email.security_notice.advice"

	MsgSecurityEventPasswordUpdated      = "email.security_event.password_updated"
	MsgSecurityEventEmailChangeRequested = "email.security_event.email_change_requested"
	MsgSecurityEventEmailChanged         = "email.security_event.email_changed"
	MsgSecurityEventEmailConfirmed       = "email.security_event.email_confirmed"
	MsgSecurityEventLoginLinked          = "email.security_event.login_linked"
	MsgSecurityEventLoginUnlinked        = "email.security_event.login_unlinked"
	MsgSecurityEventWeChatLinked         = "email.security_event.wechat_linked"
)

// Low-quota notices, in the recipient's saved language
const (
	MsgNotifyQuotaLowTitle             = "notify.quota_low_title"
	MsgNotifySubscriptionQuotaLowTitle = "notify.subscription_quota_low_title"
	MsgNotifyQuotaLowBark              = "notify.quota_low_bark"
	MsgNotifyQuotaLowGotify            = "notify.quota_low_gotify"
	MsgNotifyQuotaLowEmail             = "notify.quota_low_email"
	MsgNotifyQuotaLowEmailBody         = "notify.quota_low_email_body"
	MsgNotifyQuotaLowEmailAction       = "notify.quota_low_email_action"
)

// Channel notices sent to administrators who receive them and to model update
// watchers
const (
	MsgChannelNotifyDisabledSubject  = "channel.notify_disabled_subject"
	MsgChannelNotifyDisabledContent  = "channel.notify_disabled_content"
	MsgChannelNotifyEnabledSubject   = "channel.notify_enabled_subject"
	MsgChannelNotifyEnabledContent   = "channel.notify_enabled_content"
	MsgChannelNotifyScheduledSubject = "channel.notify_scheduled_subject"
	MsgChannelTestCompletedSubject   = "channel.test_completed_subject"
	MsgChannelTestCompletedContent   = "channel.test_completed_content"
	MsgChannelResponseTimeExceeded   = "channel.response_time_exceeded"

	MsgChannelUpstreamUpdateNotifySubject   = "channel.upstream_update_notify_subject"
	MsgChannelUpstreamUpdateSummary         = "channel.upstream_update_summary"
	MsgChannelUpstreamUpdateChangedChannels = "channel.upstream_update_changed_channels"
	MsgChannelUpstreamUpdateMoreChannels    = "channel.upstream_update_more_channels"
	MsgChannelUpstreamUpdateAddedModels     = "channel.upstream_update_added_models"
	MsgChannelUpstreamUpdateRemovedModels   = "channel.upstream_update_removed_models"
	MsgChannelUpstreamUpdateFailedChannels  = "channel.upstream_update_failed_channels"
	MsgChannelUpstreamUpdateMoreOmitted     = "channel.upstream_update_more_omitted"
)
