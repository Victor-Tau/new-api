package management

import (
	"context"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const ExportBatchSize = 100

type ExportUser struct {
	ID          int    `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Status      int    `json:"status"`
	Group       string `json:"group"`
}

type UserQuery struct {
	Before     int
	Page       int
	Size       int
	Sort       model.UserSortOptions
	Keyword    string
	Permission string
	Price      string
	Status     *int
}

type StateChange struct {
	Action          string `json:"action"`
	ExpectedVersion int64  `json:"expected_version"`
}

type OrganizationUpdate struct {
	Action          string
	Name            string
	Path            string
	Admin           model.MemberInput
	InitialPassword string
	ReservedRoutes  []string
	MemberID        int
	Groups          []int
	LimitType       string
	Limit           *int64
}

type Adjustment struct {
	Reference string
	ChargeID  string
	Amount    int64
}

type ReportQuery struct {
	Page, Size, Before int
	Export             bool
	Filter             model.OrganizationReportFilter
}

func validPage(page, size int) bool {
	return page > 0 && size > 0 && size <= 100 && page <= math.MaxInt32/size
}

func execute(ctx context.Context, tx *gorm.DB, actor model.Actor, action string, cmd command, auditID int) (any, error) {
	id := cmd.Target
	switch action {
	case ExportUsers:
		var input UserQuery
		if cmd.decode(&input) != nil || input.Before < 0 || id != 0 {
			return nil, model.ErrOrganizationInput
		}
		return exportUsers(tx, input)
	case ListUsers:
		var input UserQuery
		if cmd.decode(&input) != nil || !validPage(input.Page, input.Size) || id != 0 {
			return nil, model.ErrOrganizationInput
		}
		return users(tx, input)
	case TwoFAStats:
		if id != 0 {
			return nil, model.ErrOrganizationInput
		}
		return model.GetTwoFAStatsWithDB(tx)
	case GetUser, GetAccount:
		user, err := model.GetPersonalUserByIDWithDB(tx, id)
		if err != nil {
			return nil, err
		}
		detail := customer(user)
		detail["permission_groups"] = user.GetSetting().PermissionGroups
		growth, err := model.GetUserGrowthAmountsWithDB(tx, []int{id})
		if err != nil {
			return nil, err
		}
		detail["growth_amount"] = growth[id]
		if action == GetAccount {
			detail["remark"] = user.Remark
			for key, value := range map[string]string{"email": user.Email, "github_id": user.GitHubId, "discord_id": user.DiscordId, "oidc_id": user.OidcId, "wechat_id": user.WeChatId, "telegram_id": user.TelegramId, "linux_do_id": user.LinuxDOId} {
				if value != "" {
					detail[key] = "••••"
				}
			}
		}
		return detail, nil
	case SetUserState:
		var change StateChange
		if cmd.decode(&change) != nil {
			return nil, model.ErrOrganizationInput
		}
		status, version, err := model.SetRetailUserState(actor, id, change.ExpectedVersion, change.Action)
		if err != nil {
			return nil, err
		}
		return gin.H{"id": id, "status": status, "version": version, "audit_id": auditID, "operation_id": cmd.OperationID}, nil
	case ListOrganizations, ListMembers:
		var page common.PageInfo
		if cmd.decode(&page) != nil || !validPage(page.Page, page.PageSize) {
			return nil, model.ErrOrganizationInput
		}
		if action == ListOrganizations {
			if id != 0 {
				return nil, model.ErrOrganizationInput
			}
			return OrganizationPage(tx, &page)
		}
		return model.ListPlatformMembers(ctx, actor, id, page.GetStartIdx(), page.PageSize)
	case WriteOrganization:
		var update OrganizationUpdate
		if cmd.decode(&update) != nil {
			return nil, model.ErrOrganizationInput
		}
		return update.apply(actor, id)
	case Contracts:
		current, err := model.CurrentContract(actor, id)
		if err != nil {
			return nil, err
		}
		latest, err := model.LatestContract(actor, id)
		if err != nil {
			return nil, err
		}
		return gin.H{"current": current, "latest": latest}, nil
	case PreviewContract, PublishContract:
		var draft model.ContractDraft
		if cmd.decode(&draft) != nil {
			return nil, model.ErrOrganizationInput
		}
		if action == PreviewContract {
			return model.PreviewContract(actor, id, draft)
		}
		return model.PublishContract(actor, id, draft)
	case model.OrgCredit, model.OrgReverse, model.OrgRefund:
		var input Adjustment
		if cmd.decode(&input) != nil {
			return nil, model.ErrOrganizationInput
		}
		entry, err := model.ApplyOrganizationOperation(model.OrganizationOperation{
			OrganizationID: id, Kind: action, Actor: actor, Amount: input.Amount, OperationID: cmd.OperationID,
			Reference: input.Reference, ChargeID: input.ChargeID,
		})
		if err != nil {
			return nil, err
		}
		return gin.H{"id": entry.ID, "operation_id": entry.OperationID, "reference": entry.Reference,
			"charge_id": entry.ChargeID, "kind": entry.Kind, "amount": entry.Amount, "created_at": entry.CreatedAt}, nil
	case Usage, Ledger, Reconcile:
		var input ReportQuery
		if cmd.decode(&input) != nil || !validPage(input.Page, input.Size) {
			return nil, model.ErrOrganizationInput
		}
		scope, err := model.OrganizationReportAccess(tx, actor, id)
		if err != nil {
			return nil, err
		}
		if action == Reconcile {
			return scope.Reconcile(tx, input.Filter.Start, input.Filter.End)
		}
		return scope.Report(tx, action == Ledger, input.Filter, input.Page, input.Size, input.Before, input.Export)
	}
	return nil, model.ErrSiteMismatch
}

// Projection is explicit. No OAuth identifiers, settings, password hashes,
// administrator notes, PATs, payment provider IDs or raw emails cross the mesh.
func customer(u *model.User) gin.H {
	return gin.H{"id": u.Id, "username": u.Username, "display_name": u.DisplayName, "status": u.Status,
		"aff_count": u.AffCount, "aff_history_quota": u.AffHistoryQuota, "inviter_id": u.InviterId, "vip_level": u.VIPLevel,
		"group": u.Group, "quota": u.Quota, "used_quota": u.UsedQuota, "request_count": u.RequestCount,
		"version": u.AuthVersion, "created_at": u.CreatedAt, "last_login_at": u.LastLoginAt, "DeletedAt": u.DeletedAt}
}

func users(tx *gorm.DB, q UserQuery) (*common.PageInfo, error) {
	page := &common.PageInfo{Page: q.Page, PageSize: q.Size}
	snapshot, _ := publication.Current()
	policy := model.CurrentRetailPricing()
	query := model.FilterRetailPrice(tx, policy, q.Price)
	query = service.FilterRetailPermission(query, snapshot, q.Permission)
	users, total, err := model.SearchRetailUsers(query, q.Keyword, "", q.Status, page.GetStartIdx(), q.Size, q.Sort)
	if err != nil {
		return nil, err
	}
	ids := make([]int, 0, len(users))
	for _, u := range users {
		ids = append(ids, u.Id)
	}
	growth, err := model.GetUserGrowthAmountsWithDB(tx, ids)
	if err != nil {
		return nil, err
	}
	var available map[string][]string
	if snapshot != nil {
		available, err = model.RetailModelIndex(tx)
		if err != nil {
			return nil, err
		}
	}
	items := make([]gin.H, 0, len(users))
	for _, u := range users {
		row := customer(u)
		row["growth_amount"] = growth[u.Id]
		settings := u.GetSetting()
		access := service.RetailAccessForUser(snapshot, u.Id, u.Group, settings)
		row["effective_groups"] = access.Groups
		_, row["review_permissions"] = model.RetailPreferences(settings)
		row["price_group"] = policy.Customer(u.Id).Price
		row["active_discounts"], row["discount_sources"] = policy.ActiveDiscounts(*u)
		row["model_count"] = len(access.Models(available))
		items = append(items, row)
	}
	page.SetItems(items)
	page.SetTotal(int(total))
	return page, nil
}

func (u OrganizationUpdate) apply(actor model.Actor, id int) (any, error) {
	var result *model.ProvisionResult
	var err error
	admin := model.AdministratorInput{MemberInput: u.Admin, InitialPassword: u.InitialPassword}
	switch {
	case id == 0 && u.Action == "create":
		result, err = model.ProvisionOrganization(actor, u.Name, u.Path, admin, u.ReservedRoutes)
	case id > 0 && u.Action == "admin_grants" && u.Limit != nil:
		result, err = model.SetOrganizationAdminGrants(actor, id, u.MemberID, u.LimitType, *u.Limit, u.Groups)
	case id > 0 && (u.Action == "suspend" || u.Action == "resume" || u.Action == "replace_admin"):
		result, err = model.ChangeOrganization(actor, id, u.Action, admin)
	default:
		return nil, model.ErrOrganizationInput
	}
	if err != nil {
		return nil, err
	}
	return OrganizationView(result.Organization, result.Site), nil
}

func exportUsers(tx *gorm.DB, q UserQuery) ([]ExportUser, error) {
	if q.Before > 0 {
		tx = tx.Where("id < ?", q.Before)
	}
	snapshot, _ := publication.Current()
	tx = service.FilterRetailPermission(tx, snapshot, q.Permission)
	tx = model.FilterRetailPrice(tx, model.CurrentRetailPricing(), q.Price)
	users, _, err := model.SearchRetailUsers(tx, q.Keyword, "", q.Status, 0, ExportBatchSize, model.NewUserSortOptions("id", "desc"))
	if err != nil {
		return nil, err
	}
	result := make([]ExportUser, 0, len(users))
	for _, u := range users {
		status := u.Status
		if u.DeletedAt.Valid {
			status = -1
		}
		result = append(result, ExportUser{ID: u.Id, Username: u.Username, DisplayName: u.DisplayName, Status: status, Group: u.Group})
	}
	return result, nil
}
