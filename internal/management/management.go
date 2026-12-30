// Package management implements individually authorized platform operations. It
// never forwards the browser's credentials, headers, URLs or arbitrary queries.
package management

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ListUsers         = "Retail.ListUsers"
	ExportUsers       = "Retail.ExportUsers"
	GetUser           = "Retail.GetUser"
	GetAccount        = "Retail.GetAccount"
	TwoFAStats        = "Retail.TwoFAStats"
	SetUserState      = "Retail.SetUserState"
	ListOrganizations = "Org.List"
	ListMembers       = "Org.ListMembers"
	WriteOrganization = "Org.Update"
	Contracts         = "Org.Contracts"
	PreviewContract   = "Org.PreviewContract"
	PublishContract   = "Org.PublishContract"
	Usage             = "Org.Usage"
	Ledger            = "Org.Ledger"
	Reconcile         = "Org.Reconcile"
)

type policy struct {
	domain string
	grant  authz.Permission
	write  bool
}

var policies = map[string]policy{
	ListUsers:         {domain.Retail, authz.RetailRead, false},
	ExportUsers:       {domain.Retail, authz.RetailRead, false},
	GetUser:           {domain.Retail, authz.RetailRead, false},
	GetAccount:        {domain.Retail, authz.RetailAccounts, false},
	TwoFAStats:        {domain.Retail, authz.RetailRead, false},
	SetUserState:      {domain.Retail, authz.RetailState, true},
	ListOrganizations: {domain.Enterprise, authz.OrganizationRead, false},
	ListMembers:       {domain.Enterprise, authz.OrganizationRead, false},
	WriteOrganization: {domain.Enterprise, authz.OrganizationWrite, true},
	Contracts:         {domain.Enterprise, authz.OrganizationContractRead, false},
	PreviewContract:   {domain.Enterprise, authz.OrganizationContractRead, false},
	PublishContract:   {domain.Enterprise, authz.OrganizationContractPublish, true},
	model.OrgCredit:   {domain.Enterprise, authz.OrganizationCredit, true},
	model.OrgReverse:  {domain.Enterprise, authz.OrganizationReverse, true},
	model.OrgRefund:   {domain.Enterprise, authz.OrganizationRefund, true},
	Usage:             {domain.Enterprise, authz.OrganizationBillingRead, false},
	Ledger:            {domain.Enterprise, authz.OrganizationBillingRead, false},
	Reconcile:         {domain.Enterprise, authz.OrganizationReconcile, false},
}

// Only this minimal record is persisted on the platform. Even the request
// fingerprint, query parameters and detailed reason stay on the owning site.
type ManagementAudit struct {
	ID          int
	RequestID   string `gorm:"size:128;index"`
	Destination string
	AdminID     int
	Action      string
	Status      int
	CreatedAt   int64
}

// ManagementReceipt and its business change commit together. Only writes
// store a reply. A read always rechecks access and fetches the current page.
type ManagementReceipt struct {
	ID          int
	OperationID string `gorm:"size:128;uniqueIndex"`
	RequestID   string `gorm:"size:128;index"`
	AdminID     int
	Action      string
	Target      int
	Reason      string `gorm:"size:512"`
	Fingerprint string `gorm:"size:64"`
	Reply       []byte
	CreatedAt   int64
}

func init() {
	model.RegisterDomainTables(domain.Platform, &ManagementAudit{})
	model.RegisterDomainTables(domain.Retail, &ManagementReceipt{})
	model.RegisterDomainTables(domain.Enterprise, &ManagementReceipt{})
}

type command struct {
	Role        int
	Permission  authz.Permission
	AdminID     int
	SiteID      int
	RequestID   string
	OperationID string
	Reason      string
	Target      int
	Payload     common.RawMessage
}

func validText(v string, n int) bool {
	return v != "" && strings.TrimSpace(v) == v && utf8.ValidString(v) && utf8.RuneCountInString(v) <= n && strings.IndexFunc(v, unicode.IsControl) < 0
}

// Call runs after endpoint-specific validation and consumption of a one-use
// proof for writes. The signed mesh body binds scope, operator and target.
func Call(c *gin.Context, action string, target int, reason, operationID string, payload any) {
	status, result := request(c, action, target, reason, operationID, payload)
	if status != http.StatusOK {
		c.AbortWithStatus(status)
		return
	}
	common.ApiSuccess(c, common.RawMessage(result))
}

func ExportPage(c *gin.Context, id int, ledger bool, filter model.OrganizationReportFilter, before int) (*model.OrganizationReportPage, error) {
	action := Usage
	if ledger {
		action = Ledger
	}
	status, res := request(c, action, id, "", "", ReportQuery{Page: 1, Size: 100, Filter: filter, Before: before, Export: true})
	if status == http.StatusForbidden {
		return nil, model.ErrSiteMismatch
	}
	var page model.OrganizationReportPage
	if status != http.StatusOK || common.Unmarshal(res, &page) != nil || page.PageSize != 100 ||
		len(page.Items) > 100 || len(page.Items) > 0 && (page.Items[len(page.Items)-1].ID <= 0 || before > 0 && page.Items[len(page.Items)-1].ID >= before) {
		return nil, model.ErrDatabase
	}
	return &page, nil
}

func request(c *gin.Context, action string, target int, reason, operationID string, payload any) (int, []byte) {
	return sendRequest(c, action, target, reason, operationID, payload, true)
}
func sendRequest(c *gin.Context, action string, target int, reason, operationID string, payload any, headers bool) (int, []byte) {
	p, ok := policies[action]
	identity, session := middleware.GetSessionAuthIdentity(c)
	site := model.RequestSite(c.Request.Context())
	_, pat := model.ParseAccessTokenSessionID(identity.SessionID)
	if !ok || domain.Current() != domain.Platform || !session || pat || site == nil || site.Kind != model.SitePlatform ||
		c.GetInt("role") < common.RoleAdminUser || !authz.Can(identity.UserID, c.GetInt("role"), p.grant) {
		return http.StatusForbidden, nil
	}
	requestID := c.GetString(common.RequestIdKey)
	if !p.write {
		reason = common.GetStringIfEmpty(c.GetHeader("X-Query-Reason"), action)
		operationID = common.NewRequestId()
	} else if operationID == "" {
		operationID = common.GetStringIfEmpty(c.GetHeader("Idempotency-Key"), requestID)
	}
	reason = strings.TrimSpace(reason)
	if !validText(reason, 512) || !validText(operationID, 128) || !validText(requestID, 128) {
		return http.StatusBadRequest, nil
	}
	input, err := common.Marshal(payload)
	if err != nil {
		return http.StatusBadRequest, nil
	}
	cmd := command{Permission: p.grant, Role: c.GetInt("role"), AdminID: identity.UserID, SiteID: site.ID, RequestID: requestID,
		OperationID: operationID, Reason: reason, Target: target, Payload: input}
	body, err := common.Marshal(cmd)
	if err != nil {
		return http.StatusBadRequest, nil
	}
	audit := ManagementAudit{RequestID: requestID, AdminID: identity.UserID, Destination: p.domain, Action: action}
	if err := model.DB.Create(&audit).Error; err != nil {
		return http.StatusServiceUnavailable, nil
	}
	if headers {
		common.SetContextKey(c, constant.ContextKeyAuditLogged, true)
		if !c.Writer.Written() {
			c.Header("Cache-Control", "private, no-store")
		}
		if p.write {
			c.Header("Idempotency-Key", operationID)
		}
	}
	var status int
	var result []byte
	if endpoint, exists := endpoints[action]; exists {
		status, result = endpoint.dispatch(c, p.domain, action, body)
	} else {
		status, result = dispatch(c.Request.Context(), p.domain, action, body)
	}
	if p.write && model.LOG_DB != nil {
		success := status == http.StatusOK
		if _, ok := endpoints[action]; ok {
			var response struct {
				Success bool `json:"success"`
			}
			success = success && common.Unmarshal(result, &response) == nil && response.Success
		}
		model.RecordAuditLog(c, model.AuditLog{UserId: identity.UserID, Username: c.GetString("username"), ActorRole: cmd.Role, Category: model.AuditCategoryOperation, Action: action, Status: status, Success: success})
	}
	if err := model.DB.Model(&audit).UpdateColumn("status", status).Error; err != nil {
		return http.StatusServiceUnavailable, nil
	}
	return status, result
}
func dispatch(ctx context.Context, target, action string, body []byte) (int, []byte) {
	resp, err := mesh.Do(ctx, target, "/management/"+action, body)
	if err != nil {
		return http.StatusServiceUnavailable, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		return resp.StatusCode, nil
	}
	if resp.StatusCode != http.StatusOK {
		return http.StatusServiceUnavailable, nil
	}
	const limit = 8 << 20
	reply, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(reply) > limit || !common.Valid(reply) {
		return http.StatusBadGateway, nil
	}
	return http.StatusOK, reply
}

func Register(mux *http.ServeMux) {
	for action, p := range policies {
		if p.domain != domain.Current() {
			continue
		}
		mux.HandleFunc("POST /management/"+action, func(w http.ResponseWriter, r *http.Request) {
			if mesh.Peer(r.Context()) != domain.Platform || domain.Current() != p.domain {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			var cmd command
			limit := int64(256 << 10)
			endpoint, registered := endpoints[action]
			if registered {
				limit = 2*endpoint.bodyLimit() + 128<<10
			}
			if common.DecodeStrictJSON(http.MaxBytesReader(w, r.Body, limit), &cmd) != nil || cmd.Target < 0 ||
				!validText(cmd.OperationID, 128) || !validText(cmd.RequestID, 128) || !validText(cmd.Reason, 512) || len(cmd.Payload) == 0 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if cmd.Permission != p.grant || cmd.AdminID <= 0 || cmd.SiteID <= 0 {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if registered {
				endpoint.serve(w, r, action, p, cmd)
				return
			}
			out, err := apply(r.Context(), action, p, cmd)
			if err != nil {
				w.WriteHeader(errorStatus(err))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(out)
		})
	}
}

func errorStatus(err error) int {
	switch {
	case errors.Is(err, model.ErrSiteMismatch):
		return http.StatusForbidden
	case errors.Is(err, gorm.ErrRecordNotFound):
		return http.StatusNotFound
	case errors.Is(err, model.ErrOrganizationConflict), errors.Is(err, model.ErrContractConflict),
		errors.Is(err, model.ErrSitePathConflict), errors.Is(err, model.ErrIdentityTaken):
		return http.StatusConflict
	case errors.Is(err, model.ErrContractPrice):
		return http.StatusUnprocessableEntity
	case errors.Is(err, model.ErrOrganizationInput), errors.Is(err, model.ErrOrganizationOperation),
		errors.Is(err, model.ErrInitialPassword), errors.Is(err, model.ErrInvalidSitePath):
		return http.StatusBadRequest
	default:
		return http.StatusServiceUnavailable
	}
}

func apply(ctx context.Context, action string, p policy, cmd command) ([]byte, error) {
	// The payload may contain a one-time initial password. A keyed digest makes
	// a receipt unsuitable for testing guesses against the submitted password.
	material, err := common.Marshal([]any{action, cmd.SiteID, cmd.AdminID, cmd.Target, cmd.Reason, cmd.Payload})
	if err != nil {
		return nil, err
	}
	row := ManagementReceipt{RequestID: cmd.RequestID, OperationID: cmd.OperationID, AdminID: cmd.AdminID, Target: cmd.Target,
		Action: action, Reason: model.ManagementReason(cmd.Reason), Fingerprint: common.GenerateHMAC(string(material))}
	var out []byte
	var actor model.Actor
	err = model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		actor, err = model.DelegatedActor(ctx, tx, model.Actor{UserID: cmd.AdminID, SiteID: cmd.SiteID, RequestID: cmd.RequestID, Reason: cmd.Reason})
		if err != nil {
			return err
		}
		result := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "operation_id"}}, DoNothing: true}).Create(&row)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			var previous ManagementReceipt
			if err := tx.Where("operation_id = ?", cmd.OperationID).Take(&previous).Error; err != nil {
				return err
			}
			if previous.Fingerprint != row.Fingerprint {
				common.SysError(common.LogText("Conflicting management operation for request %s", cmd.RequestID))
				return model.ErrOrganizationConflict
			}
			if p.write {
				out = previous.Reply
				return nil
			}
		}
		value, err := execute(ctx, tx, actor, action, cmd, row.ID)
		if err != nil {
			return err
		}
		out, err = common.Marshal(value)
		if err != nil {
			return err
		}
		if p.write {
			return tx.Model(&row).UpdateColumn("reply", out).Error
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, actor.PublishCommittedAuth()
}

func (cmd command) decode(v any) error {
	if common.DecodeStrictJSON(bytes.NewReader(cmd.Payload), v) != nil {
		return model.ErrOrganizationInput
	}
	return nil
}

// Each export page is a fresh signed read. The platform never stores an
// export file, offset token, or customer search index.
func UserExportPage(c *gin.Context, query UserQuery) ([]ExportUser, int) {
	status, res := request(c, ExportUsers, 0, "", "", query)
	if status != http.StatusOK {
		return nil, status
	}
	var users []ExportUser
	if common.Unmarshal(res, &users) != nil || users == nil || len(users) > ExportBatchSize {
		return nil, http.StatusBadGateway
	}
	before := query.Before
	for _, row := range users {
		if row.ID <= 0 || before > 0 && row.ID >= before {
			return nil, http.StatusBadGateway
		}
		before = row.ID
	}
	return users, status
}
