package controller

import (
	"encoding/csv"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/management"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func PlatformOrganizationAdjustment(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, _, ok := organizationActor(c, model.SitePlatform)
		if !ok {
			return
		}
		orgID, ok := organizationID(c)
		if !ok {
			return
		}
		var input struct {
			OperationID string `json:"operation_id"`
			Reference   string `json:"reference"`
			ChargeID    string `json:"charge_id"`
			Amount      int64  `json:"amount"`
			Reason      string `json:"reason"`
		}
		body, ok := organizationCommand(c, &input)
		if !ok {
			return
		}
		if orgID <= 0 || kind != model.OrgCredit && kind != model.OrgReverse && kind != model.OrgRefund ||
			input.Amount <= 0 || input.Amount > common.MaxWalletQuota || strings.TrimSpace(input.OperationID) == "" ||
			strings.TrimSpace(input.Reason) == "" || (input.Reference != "") != (kind != model.OrgCredit) ||
			(input.ChargeID != "") != (kind == model.OrgRefund) {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		actor.Reason = input.Reason
		if !authorizeOrganizationCommand(c, actor, orgID, 0, kind, body) {
			return
		}
		if domain.Current() == domain.Platform {
			management.Call(c, kind, orgID, actor.Reason, input.OperationID, management.Adjustment{Reference: input.Reference, ChargeID: input.ChargeID, Amount: input.Amount})
			return
		}
		entry, err := model.ApplyOrganizationOperation(model.OrganizationOperation{
			OrganizationID: orgID, Kind: kind, Actor: actor, Amount: input.Amount,
			OperationID: input.OperationID, Reference: input.Reference, ChargeID: input.ChargeID,
		})
		switch {
		case errors.Is(err, model.ErrOrganizationOperation):
			c.AbortWithStatus(http.StatusBadRequest)
		case errors.Is(err, model.ErrOrganizationConflict):
			c.AbortWithStatus(http.StatusConflict)
		case err != nil:
			organizationFailure(c, err)
		default:
			// Crediting a wallet does not confer permission to read its balance.
			common.ApiSuccess(c, gin.H{"id": entry.ID, "operation_id": entry.OperationID, "reference": entry.Reference,
				"charge_id": entry.ChargeID, "kind": entry.Kind, "amount": entry.Amount, "created_at": entry.CreatedAt})
		}
	}
}

func organizationReportFilter(c *gin.Context, kind string, export bool) (model.OrganizationReportFilter, *common.PageInfo, error) {
	var f model.OrganizationReportFilter
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		return f, nil, model.ErrOrganizationInput
	}
	page := common.PageInfo{Page: 1, PageSize: common.ItemsPerPage}
	for k, values := range q {
		if len(values) != 1 || values[0] == "" || kind == "overview" || kind == "reconciliation" && k != "start" && k != "end" {
			return f, nil, model.ErrOrganizationInput
		}
		value := values[0]
		switch k {
		case "model":
			f.Model = value
		case "period":
			f.Period = value
		case "status":
			f.Status = value
		case "start", "end":
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 0 || k == "end" && n == 0 {
				return f, nil, model.ErrOrganizationInput
			}
			if k == "start" {
				f.Start = n
			} else {
				f.End = n
			}
		default:
			n, err := strconv.Atoi(value)
			if err != nil || n < 0 || n == 0 && k != "token_id" {
				return f, nil, model.ErrOrganizationInput
			}
			switch k {
			case "member_id":
				f.MemberID = n
			case "token_id":
				f.TokenID = &n
			case "model_group_id":
				f.ModelGroupID = n
			case "p", "page_size":
				if export {
					return f, nil, model.ErrOrganizationInput
				}
				if k == "p" {
					page.Page = n
				} else {
					page.PageSize = min(100, n)
				}
			default:
				return f, nil, model.ErrOrganizationInput
			}
		}
	}
	return f, &page, nil
}

func OrganizationReports(kind string, export bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		siteKind := model.SiteOrganization
		if c.Param("id") != "" {
			siteKind = model.SitePlatform
		}
		actor, site, ok := organizationActor(c, siteKind)
		if !ok {
			return
		}
		orgID, ok := organizationID(c)
		if !ok {
			return
		}
		if siteKind == model.SiteOrganization && site.OrganizationID != nil {
			orgID = *site.OrganizationID
		}
		f, page, err := organizationReportFilter(c, kind, export)
		if err != nil {
			organizationFailure(c, err)
			return
		}
		db := model.DB.WithContext(c.Request.Context())
		if domain.Current() == domain.Platform {
			if export {
				exportOrganizationReport(c, db, nil, actor, site, orgID, kind, f)
				return
			}
			action := map[string]string{"usage": management.Usage, "ledger": management.Ledger, "reconciliation": management.Reconcile}[kind]
			management.Call(c, action, orgID, "", "", management.ReportQuery{Filter: f, Page: page.Page, Size: page.PageSize})
			return
		}
		scope, err := model.OrganizationReportAccess(db, actor, orgID)
		if err != nil {
			organizationFailure(c, err)
			return
		}
		var result any
		switch kind {
		case "overview":
			result, err = scope.Overview(db)
		case "reconciliation":
			result, err = scope.Reconcile(db, f.Start, f.End)
		case "usage", "ledger":
			if export {
				exportOrganizationReport(c, db, scope, actor, site, orgID, kind, f)
				return
			}
			result, err = scope.Report(db, kind == "ledger", f, page.Page, page.PageSize, 0, false)
		default:
			err = model.ErrOrganizationInput
		}
		if err != nil {
			organizationFailure(c, err)
			return
		}
		common.ApiSuccess(c, result)
	}
}

// Recheck the primary just before sending a batch. No reusable file link,
// server-side file or bearer credential is created by an export.
func exportViewer(c *gin.Context, db *gorm.DB, actor model.Actor, site *model.Site, permission authz.Permission) bool {
	identity, ok := middleware.GetSessionAuthIdentity(c)
	if !ok || identity.UserID != actor.UserID {
		return false
	}
	var session model.UserSession
	if err := db.Select("site_id", "organization_id", "member_id").
		Where("sid = ? AND user_id = ? AND status = ? AND revoked_at = 0 AND expires_at > ?", identity.SessionID, actor.UserID, model.UserSessionStatusActive, db.NowFunc().Unix()).
		Where("version = ? AND user_auth_version = ?", identity.SessionVersion, identity.UserAuthVersion).Take(&session).Error; err != nil {
		return false
	}
	current, err := model.ResolveSiteUser(db, site, actor.UserID)
	if err != nil || current != session.SiteBinding {
		return false
	}
	// Enterprise identities live in organization_principals. A users-only
	// version check would deny even the active administrator after cutover.
	state, err := model.GetUserVerificationState(actor.UserID)
	if err != nil || state.Status != common.UserStatusEnabled || state.AuthVersion != identity.UserAuthVersion {
		return false
	}
	return site.Kind != model.SitePlatform || authz.Can(actor.UserID, state.Role, permission)
}

func currentReportViewer(c *gin.Context, db *gorm.DB, scope *model.OrganizationReportScope, actor model.Actor, site *model.Site, orgID int) bool {
	if !exportViewer(c, db, actor, site, authz.OrganizationBillingRead) {
		return false
	}
	if domain.Current() == domain.Platform {
		return site.Kind == model.SitePlatform
	}
	next, err := model.OrganizationReportAccess(db, actor, orgID)
	return err == nil && scope.SameViewer(next)
}

var csvReportLineBreaks = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ")

// Quoting CSV fields alone does not stop spreadsheet formula evaluation.
// Normalize line separators and protect fullwidth operators and leading BOM.
func organizationCSVText(value string) string {
	trimmed := strings.TrimLeftFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	})
	value = csvReportLineBreaks.Replace(value)
	first, _ := utf8.DecodeRuneInString(trimmed)
	if trimmed != "" && strings.ContainsRune("=+-@＝＋－＠", first) {
		return "'" + value
	}
	return value
}

func organizationCSVRecord(row model.OrganizationReportItem, ledger bool) []string {
	number := func(n int64) string { return strconv.FormatInt(n, 10) }
	maybe := func(n *int64) string {
		if n == nil {
			return ""
		}
		return number(*n)
	}
	fields := []string{number(row.CreatedAt), organizationCSVText(row.RequestID), organizationCSVText(row.ChargeID), organizationCSVText(row.TaskID),
		strconv.Itoa(row.MemberID), strconv.Itoa(row.TokenID), organizationCSVText(row.Period),
		strconv.Itoa(row.ModelGroupID), organizationCSVText(row.Model), organizationCSVText(row.Status)}
	if ledger {
		return append(fields, organizationCSVText(row.OperationID), organizationCSVText(row.Kind), organizationCSVText(row.Reference),
			number(row.Amount), number(row.BalanceDelta), number(row.ReservedDelta), maybe(row.Balance), maybe(row.WalletReserved))
	}
	ratio, usage := "", ""
	if row.Ratio != nil {
		ratio = strconv.FormatFloat(*row.Ratio, 'g', -1, 64)
	}
	if row.Usage != nil {
		encoded, _ := common.Marshal(row.Usage)
		usage = string(encoded)
	}
	return append(fields, number(row.ContractVersion), organizationCSVText(row.PriceRevision), organizationCSVText(row.BillingMode),
		organizationCSVText(row.RatioSource), ratio, usage, number(row.Reserved), number(row.Charged), number(row.Refunded), number(row.Net))
}

func exportOrganizationReport(c *gin.Context, db *gorm.DB, scope *model.OrganizationReportScope, actor model.Actor, site *model.Site, orgID int, kind string, f model.OrganizationReportFilter) {
	ledger := kind == "ledger"
	header := []string{"created_at", "request_id", "charge_id", "task_id", "member_id", "token_id", "period", "model_group_id", "model", "status"}
	if ledger {
		header = append(header, "operation_id", "kind", "reference", "amount", "balance_delta", "reserved_delta", "balance", "wallet_reserved")
	} else {
		header = append(header, "contract_version", "price_revision", "billing_mode", "ratio_source", "ratio", "usage", "reserved", "charged", "refunded", "net")
	}
	c.Header("Cache-Control", "private, no-store")
	writer := csv.NewWriter(c.Writer)
	before := 0
	for {
		var page *model.OrganizationReportPage
		var err error
		if domain.Current() == domain.Platform {
			if !currentReportViewer(c, db, scope, actor, site, orgID) {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
			page, err = management.ExportPage(c, orgID, ledger, f, before)
		} else {
			page, err = scope.Report(db, ledger, f, 1, 100, before, true)
		}
		if err == nil && !currentReportViewer(c, db, scope, actor, site, orgID) {
			err = model.ErrSiteMismatch
		}
		if err != nil {
			if !c.Writer.Written() {
				organizationFailure(c, err)
			} else {
				c.Abort()
			}
			return
		}
		if before == 0 {
			c.Header("Content-Type", "text/csv; charset=utf-8")
			c.Header("Content-Disposition", "attachment; filename=organization-"+kind+".csv")
			c.Header("X-Content-Type-Options", "nosniff")
			if writer.Write(header) != nil {
				return
			}
		}
		for _, row := range page.Items {
			if writer.Write(organizationCSVRecord(row, ledger)) != nil {
				return
			}
			before = row.ID
		}
		writer.Flush()
		if writer.Error() != nil || len(page.Items) < page.PageSize {
			return
		}
	}
}
