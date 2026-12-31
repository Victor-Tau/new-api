package controller

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/management"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

// Register the finite operation set once for both services. Only calls
// explicitly attached after the public route's authorization can enter it.
var ownerActions = map[string]string{}

func init() {
	const page = "p page_size ps size"
	const dates = "start_timestamp end_timestamp username"
	const logs = page + " " + dates + " type model_name token_name group request_id upstream_request_id channel organization_id user_id site_id log_limit log_offset log_snapshot log_before_time log_before_id"
	const root = true
	const admin = false
	bind := func(name, method, route, filters string, grant authz.Permission, requireRoot bool, fn gin.HandlerFunc) {
		e := management.Endpoint{Method: method, Route: route, Filters: filters, Handler: fn, Root: requireRoot,
			Multipart: name == "IssueInvoice" || name == "AttachInvoicePDF"}
		if strings.HasPrefix(route, "/api/user/") {
			e.Check = checkAccountCommand(name)
		}
		if name == "SetOption" {
			e.Check = checkRetailOption
		}
		key := method + " " + route
		ownerActions[key] = name
		management.Declare("Retail."+name, domain.Retail, grant, e)
		if name == "Logs" || name == "LogStats" || name == "ExportAllLogs" {
			management.Declare("Org."+name, domain.Enterprise, authz.OrganizationLogs, e)
		} else if grant == authz.RetailLogs || grant == authz.AuditRead || strings.HasPrefix(route, "/api/risk-audit/") || strings.HasPrefix(route, "/api/system-task/") {
			// Existing organization grants are tenant-specific. The aggregate
			// service log and risk-rule console remains root-only.
			e.Root = true
			management.Declare("Org."+name, domain.Enterprise, authz.OrganizationBillingRead, e)
		}
	}
	accounts := authz.RetailAccounts
	read, write := authz.RetailBillingRead, authz.RetailBillingWrite
	bind("AccessOptions", "GET", "/api/user/access/options", "", authz.RetailRead, admin, RetailAccessOptions)
	bind("AccessImpact", "GET", "/api/user/access/impact", "code", authz.RetailRead, root, RetailAccessImpact)
	bind("AccessDetail", "GET", "/api/user/:id/access", "prompt completion tier", authz.RetailRead, admin, RetailAccessDetail)
	bind("AccessKeys", "GET", "/api/user/:id/keys", "", accounts, admin, RetailKeys)
	bind("ChangeAccess", "PUT", "/api/user/access", "", accounts, admin, ChangeRetailAccess)
	bind("ChangePricing", "PUT", "/api/user/access/pricing", "", write, admin, ChangeRetailAccess)
	bind("CreateUser", "POST", "/api/user/", "", accounts, admin, CreateUser)
	bind("UpdateUser", "PUT", "/api/user/", "", accounts, admin, UpdateUser)
	bind("DeleteUser", "DELETE", "/api/user/:id", "", accounts, admin, DeleteUser)
	bind("ClearBinding", "DELETE", "/api/user/:id/bindings/:binding_type", "", accounts, admin, AdminClearUserBinding)
	bind("ListBindings", "GET", "/api/user/:id/oauth/bindings", "", accounts, admin, GetUserOAuthBindingsByAdmin)
	bind("UnbindOAuth", "DELETE", "/api/user/:id/oauth/bindings/:provider_id", "", accounts, admin, UnbindCustomOAuthByAdmin)
	bind("ResetPasskey", "DELETE", "/api/user/:id/reset_passkey", "", accounts, admin, AdminResetPasskey)
	bind("Disable2FA", "DELETE", "/api/user/:id/2fa", "", accounts, admin, AdminDisable2FA)
	bind("GetReferral", "GET", "/api/user/:id/referral", "", read, admin, GetAdminReferralPermissions)
	bind("UpdateReferral", "PUT", "/api/user/:id/referral", "", write, admin, UpdateAdminReferralPermissions)
	bind("AdjustGrowth", "PUT", "/api/user/:id/growth", "", write, admin, AdjustAdminUserGrowth)
	bind("AdjustQuota", "POST", "/api/user/manage", "", write, admin, ManageUser)
	bind("RemoveUser", "POST", "/api/user/manage", "", accounts, admin, ManageUser)
	bind("TopUps", "GET", "/api/user/topup", page+" keyword", read, admin, GetAllTopUps)
	bind("CompleteTopUp", "POST", "/api/user/topup/complete", "", write, admin, AdminCompleteTopUp)
	bind("Invoices", "GET", "/api/invoice-management", page+" status", read, admin, AdminListInvoices)
	bind("InvoiceCounts", "GET", "/api/invoice-management/counts", "", read, admin, AdminInvoiceCounts)
	bind("IssueInvoice", "POST", "/api/invoice-management/:id/issue", "", write, admin, IssueInvoice)
	bind("RejectInvoice", "POST", "/api/invoice-management/:id/reject", "", write, admin, RejectInvoice)
	bind("AttachInvoicePDF", "POST", "/api/invoice-management/:id/pdf", "", write, admin, AttachInvoicePDF)
	const plans = "/api/subscription/admin"
	bind("BillingStatus", "GET", plans+"/compliance", "", read, admin, AdminBillingStatus)
	bind("Plans", "GET", plans+"/plans", "", read, admin, AdminListSubscriptionPlans)
	bind("CreatePlan", "POST", plans+"/plans", "", write, admin, AdminCreateSubscriptionPlan)
	bind("UpdatePlan", "PUT", plans+"/plans/:id", "", write, admin, AdminUpdateSubscriptionPlan)
	bind("SetPlanStatus", "PATCH", plans+"/plans/:id", "", write, admin, AdminUpdateSubscriptionPlanStatus)
	bind("BindPlan", "POST", plans+"/bind", "", write, admin, AdminBindSubscription)
	bind("ResetPlan", "POST", plans+"/plans/:id/subscriptions/reset", "", write, admin, AdminResetPlanSubscriptions)
	bind("UserSubscriptions", "GET", plans+"/users/:id/subscriptions", "", read, admin, AdminListUserSubscriptions)
	bind("CreateSubscription", "POST", plans+"/users/:id/subscriptions", "", write, admin, AdminCreateUserSubscription)
	bind("ResetSubscriptions", "POST", plans+"/users/:id/subscriptions/reset", "", write, admin, AdminResetUserSubscriptionsByPlan)
	bind("InvalidateSubscription", "POST", plans+"/user_subscriptions/:id/invalidate", "", write, admin, AdminInvalidateUserSubscription)
	bind("DeleteSubscription", "DELETE", plans+"/user_subscriptions/:id", "", write, admin, AdminDeleteUserSubscription)
	bind("Redemptions", "GET", "/api/redemption/", page, read, admin, GetAllRedemptions)
	bind("SearchRedemptions", "GET", "/api/redemption/search", page+" keyword status", read, admin, SearchRedemptions)
	bind("GetRedemption", "GET", "/api/redemption/:id", "", read, admin, GetRedemption)
	bind("AddRedemption", "POST", "/api/redemption/", "", write, admin, AddRedemption)
	bind("DeleteRedemptions", "POST", "/api/redemption/batch", "", write, admin, DeleteRedemptionBatch)
	bind("UpdateRedemption", "PUT", "/api/redemption/", "status_only", write, admin, UpdateRedemption)
	bind("DeleteInvalidRedemption", "DELETE", "/api/redemption/invalid", "", write, admin, DeleteInvalidRedemption)
	bind("DeleteRedemption", "DELETE", "/api/redemption/:id", "", write, admin, DeleteRedemption)
	reports := authz.RetailLogs
	architecture := management.Endpoint{Method: http.MethodGet, Route: "/api/data/architecture", Handler: readRelayCalls}
	management.Declare("Retail.Architecture", domain.Retail, reports, architecture)
	management.Declare("Org.Architecture", domain.Enterprise, authz.OrganizationLogs, architecture)
	bind("Audit", "GET", "/api/audit", page+" "+dates+" category token_ref exclude_token_ref request_id success", authz.AuditRead, admin, GetAuditLogs)
	bind("Logs", "GET", "/api/log/", logs, reports, admin, readLogWindow)
	bind("LogStats", "GET", "/api/log/stat", logs, reports, admin, GetLogsStat)
	bind("Affinity", "GET", "/api/log/channel_affinity_usage_cache", "rule_name using_group key_fp key_hint", reports, admin, GetChannelAffinityUsageCacheStats)
	bind("ExportAllLogs", "GET", "/api/log/export", logs, reports, admin, readLogWindow)
	bind("Requests", "GET", "/api/data/", dates, reports, admin, GetAllQuotaDates)
	bind("UsageByUser", "GET", "/api/data/users", dates, reports, admin, GetQuotaDatesByUser)
	bind("Flow", "GET", "/api/data/flow", dates, reports, admin, GetAllFlowQuotaDates)
	bind("Metrics", "GET", "/api/data/perf-metrics/summary", "hours recent_model", reports, admin, GetDashboardPerfMetricsSummary)
	bind("DrawingTasks", "GET", "/api/mj/", page+" "+dates+" channel_id mj_id", reports, admin, GetAllMidjourney)
	bind("Tasks", "GET", "/api/task", page+" "+dates+" channel_id platform task_id status action", reports, admin, GetAllTask)
	const jobs = "/api/system-task/"
	bind("CleanLogs", "POST", jobs+"log-cleanup", "target_timestamp", write, root, CreateLogCleanupSystemTask)
	bind("Jobs", "GET", jobs+"list", "type scope status offset limit", read, root, ListSystemTasks)
	bind("DeleteHistory", "DELETE", jobs+"history", "type scope status", write, root, DeleteSystemTaskHistory)
	bind("ActiveJob", "GET", jobs+"current", "type", read, root, GetCurrentSystemTask)
	bind("Job", "GET", jobs+":task_id", "", read, root, GetSystemTask)
	bind("GetRiskAudit", "GET", "/api/risk-audit/", "", accounts, root, GetRiskAudit)
	bind("RiskBlocks", "GET", "/api/risk-audit/blocks", page, accounts, root, GetRiskBlocks)
	bind("NewRiskRule", "POST", "/api/risk-audit/rules", "", accounts, root, SaveRiskRule)
	bind("ReorderRiskRules", "PUT", "/api/risk-audit/order", "", accounts, root, ReorderRiskRules)
	bind("UpdateRiskRule", "PUT", "/api/risk-audit/rules/:id", "", accounts, root, SaveRiskRule)
	bind("DeleteRiskRule", "DELETE", "/api/risk-audit/rules/:id", "", accounts, root, DeleteRiskRule)
	bind("ReleaseRiskBlock", "DELETE", "/api/risk-audit/blocks/:id", "", accounts, root, ReleaseRiskBlock)
	bind("DiscoverOAuth", "POST", "/api/custom-oauth-provider/discovery", "", accounts, root, FetchCustomOAuthDiscovery)
	bind("OAuthProviders", "GET", "/api/custom-oauth-provider/", "", accounts, root, GetCustomOAuthProviders)
	bind("GetOAuthProvider", "GET", "/api/custom-oauth-provider/:id", "", accounts, root, GetCustomOAuthProvider)
	bind("CreateOAuthProvider", "POST", "/api/custom-oauth-provider/", "", accounts, root, CreateCustomOAuthProvider)
	bind("UpdateOAuthProvider", "PUT", "/api/custom-oauth-provider/:id", "", accounts, root, UpdateCustomOAuthProvider)
	bind("DeleteOAuthProvider", "DELETE", "/api/custom-oauth-provider/:id", "", accounts, root, DeleteCustomOAuthProvider)
	bind("Groups", "GET", "/api/group/", "scope", authz.RetailRead, admin, GetGroups)
	bind("ReadOptions", "GET", "/api/option/", "", accounts, root, GetOptions)
	bind("SetOption", "PUT", "/api/option/", "", accounts, root, UpdateOption)
	bind("ReadRequestPolicy", "GET", "/api/option/request_policy", "", accounts, root, GetRequestPolicy)
	bind("SetRequestPolicy", "PATCH", "/api/option/request_policy", "", accounts, root, UpdateRequestPolicy)
	bind("UpdateVIP", "PATCH", "/api/option/vip", "", write, root, UpdateVIPOptions)
	bind("UpdateReferralSettings", "PUT", "/api/option/referral", "", write, root, UpdateReferralSettings)
	bind("Compliance", "POST", "/api/option/payment_compliance", "", write, root, ConfirmPaymentCompliance)
	bind("PasskeyDomains", "PUT", "/api/option/passkey/domains", "", accounts, root, UpdatePasskeyDomains)
	bind("GetAffinity", "GET", "/api/option/channel_affinity_cache", "", accounts, root, GetChannelAffinityCacheStats)
	bind("ClearAffinity", "DELETE", "/api/option/channel_affinity_cache", "all rule_name", accounts, root, ClearChannelAffinityCache)
	const pancake = "/api/option/waffo-pancake/"
	bind("Catalog", "GET", pancake+"catalog", "merchant_id private_key", read, root, ListWaffoPancakeCatalog)
	bind("Pair", "POST", pancake+"pair", "", write, root, CreateWaffoPancakePair)
	bind("SavePancake", "POST", pancake+"save", "", write, root, SaveWaffoPancake)
	bind("PancakeProduct", "POST", pancake+"subscription-product", "", write, root, CreateWaffoPancakeSubscriptionProduct)
	bind("PancakeOptions", "GET", pancake+"subscription-product-options", "", read, root, ListWaffoPancakeSubscriptionProductOptions)
}

// The original browser endpoints still handle administrator authentication,
// enrollment and policy drafts locally. Never choose an arbitrary owner.
func OwnerOperation(c *gin.Context) {
	if domain.Current() != domain.Platform {
		return
	}
	route := c.FullPath()
	action := ownerActions[c.Request.Method+" "+route]
	if action == "" {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	switch route {
	case "/api/log/", "/api/log/stat", "/api/log/export":
		servePlatformLogs(c, action)
		return
	case "/api/user/manage":
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10))
		var in ManageRequest
		if err != nil || common.Unmarshal(body, &in) != nil {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		switch in.Action {
		case "enable", "disable":
			return
		case "add_quota":
			action = "AdjustQuota"
		case "delete":
			action = "RemoveUser"
		default:
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
	case "/api/audit", "/api/system-task/list", "/api/system-task/history", "/api/system-task/current", "/api/system-task/:task_id", "/api/system-task/log-cleanup":
		if values := c.QueryArray("source"); len(values) > 1 {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		if c.Query("source") == "" || c.Query("source") == domain.Platform {
			return
		}
	case "/api/option/passkey/domains":
		if c.Query("source") != domain.Retail {
			return
		}
	case "/api/group/":
		if !authz.Can(c.GetInt("id"), c.GetInt("role"), authz.RetailRead) {
			return
		}
	}
	switch c.Query("source") {
	case "", domain.Retail:
		management.Respond(c, "Retail."+action)
	case domain.Enterprise:
		management.Respond(c, "Org."+action)
	default:
		c.AbortWithStatus(http.StatusBadRequest)
	}
}

func checkAccountCommand(name string) func(gin.Params, []byte) (int, *service.VerificationOperation, error) {
	return func(params gin.Params, body []byte) (int, *service.VerificationOperation, error) {
		id, _ := strconv.Atoi(params.ByName("id"))
		var op string
		var details any
		switch name {
		case "ChangeAccess", "ChangePricing":
			var change model.RetailChange
			if common.DecodeStrictJSON(bytes.NewReader(body), &change) != nil || !change.Valid() || change.Pricing() != (name == "ChangePricing") {
				return 0, nil, model.ErrOrganizationInput
			}
			id = change.IDs[0]
			details = change
			op = service.VerificationScopeRetailAccess
		case "CreateUser", "UpdateUser":
			var user model.User
			if common.Unmarshal(body, &user) != nil || user.AdminPermissions != nil || user.Role != 0 && user.Role != common.RoleCommonUser {
				return 0, nil, model.ErrSiteMismatch
			}
			if name == "CreateUser" {
				return 0, nil, nil
			}
			id = user.Id
			if id <= 0 {
				return 0, nil, model.ErrOrganizationInput
			}
			if user.Password != "" || user.PermissionGroups != nil {
				op = service.VerificationScopeAdminUserUpdate
			}
		case "AdjustQuota", "RemoveUser":
			var req ManageRequest
			if common.Unmarshal(body, &req) != nil || req.Id <= 0 {
				return 0, nil, model.ErrOrganizationInput
			}
			id = req.Id
			if name == "AdjustQuota" && req.Action == "add_quota" {
				return id, nil, nil
			}
			if name != "RemoveUser" || req.Action != "delete" {
				return 0, nil, model.ErrSiteMismatch
			}
			op = service.VerificationScopeAdminUserDelete
		case "DeleteUser":
			op = service.VerificationScopeAdminUserDelete
		case "UpdateReferral":
			op = service.VerificationScopeAdminUserReferral
		case "ResetPasskey":
			op = service.VerificationScopeAdminUserPasskeyReset
		case "Disable2FA":
			op = service.VerificationScopeAdminUserTwoFADisable
		case "UnbindOAuth", "ClearBinding":
			op = service.VerificationScopeAdminUserBindingClear
			provider, _ := strconv.Atoi(params.ByName("provider_id"))
			details = service.AdminUserBindingContext{UserID: id, ProviderID: provider, BindingType: strings.ToLower(strings.TrimSpace(params.ByName("binding_type")))}
		}
		if op == "" {
			return id, nil, nil
		}
		if details == nil {
			details = service.AdminUserContext{UserID: id}
		}
		raw, err := common.Marshal(details)
		return id, &service.VerificationOperation{Scope: op, Context: raw}, err
	}
}

func AdminInvoiceCounts(c *gin.Context) {
	// An operator ID may coincide with an unrelated customer. The platform
	// has no invoices of its own, so only the review queue is meaningful.
	var pending int64
	err := model.DB.Model(&model.Invoice{}).Where("status = ?", model.InvoicePending).Count(&pending).Error
	invoiceResponse(c, model.InvoiceCounts{Pending: pending}, err)
}
