package controller

import (
	"bytes"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/management"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Product, payment and customer identity settings belong to the personal
// service. Pricing and registration remain versioned platform publications.
// Mail, challenge and passkey settings are per installation and require an
// explicit source to change the customer service instead of the platform.
func personalSetting(key string, explicit bool) bool {
	if model.IsModelPricingOption(key) {
		return false
	}
	switch key {
	case "EmailVerificationEnabled", "EmailDomainRestrictionEnabled", "EmailDomainWhitelist", "EmailAliasRestrictionEnabled",
		"QuotaForNewUser", "QuotaForInviter", "QuotaForInvitee", "GroupRatio", "GroupGroupRatio", "UserUsableGroups", "AutoGroups", "DefaultUseAutoGroup", "MaxTokenAutoGroups", "TopupGroupRatio", "VipTierSetting", "EmailGroupRules", model.RetailPricingOption, model.TopUpDiscountOption,
		"PayAddress", "PayMethods", "Price", "MinTopUp", "InvoiceMinimumCNY", "TopUpLink", "CustomCallbackAddress",
		"QuotaRemindEnabled", "QuotaRemindThreshold", "DataExportEnabled", "DataExportInterval", "DataExportDefaultTime", "LogConsumeEnabled", "PreConsumedQuota",
		"FileUploadPermission", "FileDownloadPermission", "ImageUploadPermission", "ImageDownloadPermission",
		"About", "Notice", "HomePageContent", "Chats", "ExposeRatioEnabled", "TaskPublicAddress", "DrawingEnabled", "TaskEnabled":
		return true
	case "general_setting.quota_display_type", "general_setting.custom_currency_symbol", "general_setting.custom_currency_exchange_rate", "PasswordLoginEnabled", "EmailProvider", "ResendKeyConfigured", "ResendFrom", "ResendApiKey", "QuotaPerUnit", "USDExchangeRate", "DisplayInCurrencyEnabled", "DisplayTokenStatEnabled":
		return explicit
	}
	for _, prefix := range []string{"GitHub", "LinuxDO", "WeChat", "Telegram", "oidc.", "telegram.", "discord.", "Epay", "Stripe", "Creem", "Waffo", "payment_setting.", "Referral", "InvitationReward", "group_ratio_setting.", "ModelRequestRateLimit", "checkin_setting.", "log_setting.", "quota_setting.", "Mj"} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return explicit && (strings.HasPrefix(key, "SMTP") || strings.HasPrefix(key, "Turnstile") || strings.HasPrefix(key, "passkey."))
}

func checkRetailOption(_ gin.Params, body []byte) (int, *service.VerificationOperation, error) {
	var opt OptionUpdateRequest
	if common.Unmarshal(body, &opt) != nil || !personalSetting(opt.Key, true) {
		return 0, nil, model.ErrSiteMismatch
	}
	return 0, nil, nil
}

func platformOption(c *gin.Context) bool {
	if domain.Current() != domain.Platform {
		return false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20))
	var opt OptionUpdateRequest
	if err != nil || common.Unmarshal(raw, &opt) != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return true
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
	explicit := c.Query("source") == domain.Retail
	if !personalSetting(opt.Key, explicit) {
		return false
	}
	management.Respond(c, "Retail.SetOption")
	return true
}

func ownerOptions(c *gin.Context, rows []*model.Option) ([]*model.Option, bool) {
	explicit := c.Query("source") == domain.Retail
	local := rows[:0]
	switch domain.Current() {
	case domain.Retail:
		for _, row := range rows {
			if personalSetting(row.Key, true) {
				local = append(local, row)
			}
		}
		return local, true
	case domain.Platform:
		if c.Query("source") == domain.Platform {
			return rows, true
		}
	default:
		return rows, true
	}
	status, data := management.Run(c, "Retail.ReadOptions")
	var remote struct {
		Success bool            `json:"success"`
		Data    []*model.Option `json:"data"`
	}
	if status != http.StatusOK || common.Unmarshal(data, &remote) != nil || !remote.Success {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return nil, false
	}
	for _, row := range rows {
		if !personalSetting(row.Key, explicit) {
			local = append(local, row)
		}
	}
	for _, row := range remote.Data {
		if row != nil && personalSetting(row.Key, explicit) {
			local = append(local, row)
		}
	}
	return local, true
}
