package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
)

// Scope is derived from the authenticated account and the live assignment.
// The zero value must not represent platform-wide or administrator access.
type OrganizationReportScope struct {
	org      Organization
	member   OrganizationMember
	manager  bool
	platform bool
}

func OrganizationReportAccess(db *gorm.DB, actor Actor, orgID int) (*OrganizationReportScope, error) {
	if orgID <= 0 || actor.SiteID <= 0 || actor.UserID <= 0 {
		return nil, ErrSiteMismatch
	}
	var site Site
	if err := db.Where("id = ?", actor.SiteID).Take(&site).Error; err != nil {
		return nil, err
	}
	scope := &OrganizationReportScope{}
	switch site.Kind {
	case SitePlatform:
		if err := requirePlatformActor(db, actor); err != nil {
			return nil, err
		}
		scope.platform = true
	case SiteOrganization:
		if site.OrganizationID == nil || *site.OrganizationID != orgID {
			return nil, gorm.ErrRecordNotFound
		}
		binding, err := ResolveSiteUser(db, &site, actor.UserID)
		if err != nil {
			return nil, err
		}
		if err := db.Where("organization_id = ? AND id = ? AND user_id = ? AND status = ?",
			orgID, binding.MemberID, actor.UserID, MemberActive).Take(&scope.member).Error; err != nil {
			return nil, err
		}
	default:
		return nil, ErrSiteMismatch
	}
	if err := db.Where("id = ? AND status IN ?", orgID, []string{"active", "suspended"}).Take(&scope.org).Error; err != nil {
		return nil, err
	}
	scope.manager = scope.platform || scope.org.AdminMemberID != nil && *scope.org.AdminMemberID == scope.member.ID
	if !scope.platform && (scope.org.Status != site.Status || scope.org.Status != "active" && !scope.manager) {
		return nil, ErrSiteMismatch
	}
	return scope, nil
}

// An export verifies this scope again immediately before each batch is sent.
func (s *OrganizationReportScope) SameViewer(other *OrganizationReportScope) bool {
	return s != nil && other != nil && s.org.ID > 0 && s.org.ID == other.org.ID && s.member.ID == other.member.ID &&
		s.manager == other.manager && s.platform == other.platform
}

type OrganizationOverview struct {
	Name       string              `json:"name"`
	Status     string              `json:"status"`
	Admin      bool                `json:"admin"`
	MemberID   int                 `json:"member_id"`
	Period     string              `json:"period"`
	LimitType  string              `json:"limit_type"`
	LimitQuota int64               `json:"limit_quota"`
	Used       int64               `json:"used"`
	Reserved   int64               `json:"reserved"`
	Remaining  *int64              `json:"remaining"`
	Wallet     *OrganizationWallet `json:"wallet,omitempty"`
	Available  *int64              `json:"available,omitempty"`
}

func (s *OrganizationReportScope) Overview(db *gorm.DB) (*OrganizationOverview, error) {
	if s.member.ID <= 0 || s.org.ID <= 0 {
		return nil, ErrSiteMismatch
	}
	period, err := UsagePeriodKey(s.org, s.member, db.NowFunc())
	if err != nil {
		return nil, err
	}
	var totals MemberUsagePeriod
	err = db.Where("organization_id = ? AND member_id = ? AND period = ?", s.org.ID, s.member.ID, period).Take(&totals).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if !validUsageAmount(totals.Used) || !validUsageAmount(totals.Reserved) || ValidateMemberLimit(s.member.LimitType, s.member.LimitQuota) != nil {
		return nil, ErrOrganizationOperation
	}
	result := &OrganizationOverview{Name: s.org.Name, Status: s.org.Status, Admin: s.manager, MemberID: s.member.ID, Period: period,
		LimitType: s.member.LimitType, LimitQuota: s.member.LimitQuota, Used: totals.Used, Reserved: totals.Reserved}
	if s.member.LimitType != "unlimited" {
		remaining := max(0, s.member.LimitQuota-totals.Used-totals.Reserved)
		result.Remaining = &remaining
	}
	if s.manager {
		var wallet OrganizationWallet
		if err := db.Where("organization_id = ?", s.org.ID).Take(&wallet).Error; err != nil {
			return nil, err
		}
		if !validWalletAmount(wallet.Balance) || !validUsageAmount(wallet.Reserved) {
			return nil, ErrOrganizationOperation
		}
		available := wallet.Balance - wallet.Reserved
		result.Wallet, result.Available = &wallet, &available
	}
	return result, nil
}

type OrganizationReportFilter struct {
	Start, End             int64
	MemberID, ModelGroupID int
	TokenID                *int
	Model, Period, Status  string
}

type OrganizationReportUsage struct {
	Task                map[string]any `json:"task,omitempty"`
	ImageOutputTokens   int            `json:"image_output_tokens,omitempty"`
	CacheWrite1h        int            `json:"cache_creation_tokens_1h,omitempty"`
	CacheWrite12h       int            `json:"cache_creation_tokens_12h,omitempty"`
	PromptTokens        int            `json:"prompt_tokens"`
	CompletionTokens    int            `json:"completion_tokens"`
	CacheTokens         int            `json:"cache_tokens,omitempty"`
	CacheCreationTokens int            `json:"cache_creation_tokens,omitempty"`
	AudioInputTokens    int            `json:"audio_input_tokens,omitempty"`
	AudioOutputTokens   int            `json:"audio_output_tokens,omitempty"`
	ImageTokens         int            `json:"image_tokens,omitempty"`
	ImageCount          int            `json:"image_count,omitempty"`
	Segments            int            `json:"segments,omitempty"`
}

type OrganizationReportItem struct {
	TaskID          string                   `json:"task_id,omitempty"`
	ID              int                      `json:"id"`
	ChargeID        string                   `json:"charge_id"`
	RequestID       string                   `json:"request_id"`
	MemberID        int                      `json:"member_id"`
	TokenID         int                      `json:"token_id"`
	Period          string                   `json:"period"`
	ModelGroupID    int                      `json:"model_group_id"`
	Model           string                   `json:"model"`
	Status          string                   `json:"status"`
	CreatedAt       int64                    `json:"created_at"`
	UpdatedAt       int64                    `json:"updated_at,omitempty"`
	ContractVersion int64                    `json:"contract_version,omitempty"`
	PriceRevision   string                   `json:"price_revision,omitempty"`
	Ratio           *float64                 `json:"ratio,omitempty" gorm:"-"`
	RatioSource     string                   `json:"ratio_source,omitempty"`
	BillingMode     string                   `json:"billing_mode,omitempty"`
	Usage           *OrganizationReportUsage `json:"usage,omitempty" gorm:"-"`
	PriceSnapshot   string                   `json:"-"`
	UsageSnapshot   string                   `json:"-"`
	Charged         int64                    `json:"charged"`
	Refunded        int64                    `json:"refunded"`
	Reserved        int64                    `json:"reserved"`
	Net             int64                    `json:"net"`
	OperationID     string                   `json:"operation_id,omitempty"`
	Reference       string                   `json:"reference,omitempty"`
	Kind            string                   `json:"kind,omitempty"`
	Amount          int64                    `json:"amount"`
	BalanceDelta    int64                    `json:"balance_delta"`
	ReservedDelta   int64                    `json:"reserved_delta"`
	Balance         *int64                   `json:"balance,omitempty"`
	WalletReserved  *int64                   `json:"wallet_reserved,omitempty"`
}

type OrganizationReportTotals struct {
	Total    int64 `json:"total"`
	Charged  int64 `json:"charged"`
	Refunded int64 `json:"refunded"`
	Reserved int64 `json:"reserved"`
	Review   int64 `json:"review"`
}

type OrganizationReportPage struct {
	OrganizationReportTotals
	Items    []OrganizationReportItem `json:"items"`
	Page     int                      `json:"page"`
	PageSize int                      `json:"page_size"`
}

func (s *OrganizationReportScope) filtered(db *gorm.DB, ledger bool, f OrganizationReportFilter) (*gorm.DB, error) {
	if s.org.ID <= 0 || !s.manager && s.member.ID <= 0 {
		return nil, ErrSiteMismatch
	}
	if f.Start < 0 || f.End < 0 || f.End > 0 && f.End <= f.Start || f.MemberID < 0 || f.ModelGroupID < 0 || f.TokenID != nil && *f.TokenID < 0 {
		return nil, ErrOrganizationInput
	}
	if f.Period != "" && f.Period != "unlimited" && f.Period != "cumulative" {
		if _, err := time.Parse("2006-01", f.Period); err != nil {
			return nil, ErrOrganizationInput
		}
	}
	if !s.manager {
		if f.MemberID != 0 && f.MemberID != s.member.ID {
			return nil, gorm.ErrRecordNotFound
		}
		f.MemberID = s.member.ID
	}
	if f.MemberID != 0 {
		var m OrganizationMember
		if err := db.Select("id").Where("organization_id = ? AND id = ?", s.org.ID, f.MemberID).Take(&m).Error; err != nil {
			return nil, err
		}
	}
	query := db.Table("organization_charges AS c")
	prefix := "c."
	if ledger {
		query = db.Table("organization_ledger AS l").Joins("LEFT JOIN organization_charges AS c ON c.organization_id = l.organization_id AND c.charge_id = l.charge_id")
		prefix = "l."
	}
	query = query.Where(prefix+"organization_id = ?", s.org.ID)
	if f.MemberID > 0 {
		query = query.Where(prefix+"member_id = ?", f.MemberID)
	}
	if f.TokenID != nil {
		query = query.Where(prefix+"token_id = ?", *f.TokenID)
	}
	if f.ModelGroupID > 0 {
		query = query.Where("c.model_group_id = ?", f.ModelGroupID)
	}
	if f.Model != "" {
		query = query.Where("c.model = ?", f.Model)
	}
	if f.Period != "" {
		query = query.Where(prefix+"period = ?", f.Period)
	}
	if f.Status != "" {
		query = query.Where(prefix+"status = ?", f.Status)
	}
	if f.Start > 0 {
		query = query.Where(prefix+"created_at >= ?", f.Start)
	}
	if f.End > 0 {
		query = query.Where(prefix+"created_at < ?", f.End)
	}
	return query, nil
}

// The public projection deliberately omits provider identity, credentials,
// raw request data, executable pricing expressions and diagnostic metadata.
func (s *OrganizationReportScope) Report(db *gorm.DB, ledger bool, f OrganizationReportFilter, page, size, before int, export bool) (*OrganizationReportPage, error) {
	if page < 1 || page > common.MaxQuota || size < 1 || size > 100 || before < 0 {
		return nil, ErrOrganizationInput
	}
	q, err := s.filtered(db, ledger, f)
	if err != nil {
		return nil, err
	}
	result := &OrganizationReportPage{Page: page, PageSize: size, Items: []OrganizationReportItem{}}
	if !export {
		sums := "COUNT(*) AS total"
		if !ledger {
			sums += ", COALESCE(SUM(c.charged),0) AS charged, COALESCE(SUM(c.refunded),0) AS refunded, COALESCE(SUM(c.reserved),0) AS reserved, COALESCE(SUM(CASE WHEN c.status = 'review' THEN c.reserved ELSE 0 END),0) AS review"
		}
		if err := q.Session(&gorm.Session{}).Select(sums).Scan(&result.OrganizationReportTotals).Error; err != nil {
			return nil, err
		}
	}
	id := "c.id"
	fields := "c.id, c.task_id, c.charge_id, r.request_id, c.member_id, c.token_id, c.period, c.model_group_id, c.model, c.status, c.created_at, c.updated_at, c.contract_version, c.price_snapshot, c.usage AS usage_snapshot, c.charged, c.refunded, c.reserved"
	if ledger {
		id = "l.id"
		fields = "l.id, c.task_id, l.charge_id, l.request_id, l.member_id, l.token_id, l.period, c.model_group_id, c.model, l.status, l.created_at, l.operation_id, l.reference, l.kind, l.amount, l.balance_delta, l.reserved_delta"
		if s.manager {
			fields += ", l.balance, l.reserved AS wallet_reserved"
		}
	} else {
		q = q.Joins("LEFT JOIN organization_ledger AS r ON r.organization_id = c.organization_id AND r.charge_id = c.charge_id AND r.kind = ?", OrgReserve)
	}
	if before > 0 {
		q = q.Where(id+" < ?", before)
	}
	if err := q.Select(fields).Order(id + " DESC").Offset((page - 1) * size).Limit(size).Scan(&result.Items).Error; err != nil {
		return nil, err
	}
	for i := range result.Items {
		item := &result.Items[i]
		if !ledger {
			item.Net = item.Charged - item.Refunded
			var price organizationReportPrice
			if common.UnmarshalJsonStr(item.PriceSnapshot, &price) == nil && price.validReportSnapshot(item.PriceSnapshot) && price.Model == item.Model {
				item.PriceRevision, item.Ratio, item.RatioSource, item.BillingMode = price.Revision, &price.Ratio, price.RatioSource, price.BillingMode
			}
			var usage struct {
				OrganizationReportUsage
				TaskFacts []any `json:"task_facts"`
			}
			if item.UsageSnapshot != "" && common.UnmarshalJsonStr(item.UsageSnapshot, &usage) == nil {
				// Never pass through a task map supplied by a provider. Only facts
				// validated against the admitted schema are safe for reports.
				usage.Task = nil
				if item.PriceRevision != "" && price.TaskUsageBilling {
					usage.Task = price.historicalTaskFacts(usage.TaskFacts)
				}
				item.Usage = &usage.OrganizationReportUsage
			}
			item.UsageSnapshot, item.PriceSnapshot = "", ""
		}
	}
	return result, nil
}

type OrganizationReconciliation struct {
	Start           int64 `json:"start"`
	End             int64 `json:"end"`
	Opening         int64 `json:"opening"`
	OpeningReserved int64 `json:"opening_reserved"`
	Credits         int64 `json:"credits"`
	Reversals       int64 `json:"reversals"`
	Refunds         int64 `json:"refunds"`
	Consumption     int64 `json:"consumption"`
	ReservedDelta   int64 `json:"reserved_delta"`
	Closing         int64 `json:"closing"`
	ClosingReserved int64 `json:"closing_reserved"`
	Balanced        bool  `json:"balanced"`
}

// All entries up to the captured ID are immutable. Capture it in the same
// statement as the wallet so concurrent credits cannot skew the comparison.
func (s *OrganizationReportScope) Reconcile(db *gorm.DB, start, end int64) (*OrganizationReconciliation, error) {
	if !s.manager || s.org.ID <= 0 {
		return nil, ErrSiteMismatch
	}
	if start < 0 || end < 0 || end > 0 && start >= end {
		return nil, ErrOrganizationInput
	}
	var head struct {
		Balance, Reserved int64
		LastID            int
	}
	err := db.Table("organization_wallets AS w").
		Select("w.balance, w.reserved, (SELECT COALESCE(MAX(l.id),0) FROM organization_ledger l WHERE l.organization_id = w.organization_id) AS last_id").
		Where("w.organization_id = ?", s.org.ID).Take(&head).Error
	if err != nil {
		return nil, err
	}
	entries := func() *gorm.DB {
		return db.Model(&OrganizationLedger{}).Where("organization_id = ? AND id <= ?", s.org.ID, head.LastID)
	}
	at := func(bound int64) (OrganizationLedger, error) {
		q := entries()
		if bound > 0 {
			q = q.Where("created_at < ?", bound)
		}
		var row OrganizationLedger
		err := q.Select("balance", "reserved").Order("id DESC").Limit(1).Find(&row).Error
		return row, err
	}
	opening := OrganizationLedger{}
	if start > 0 {
		opening, err = at(start)
		if err != nil {
			return nil, err
		}
	}
	closing, err := at(end)
	if err != nil {
		return nil, err
	}
	q := entries().Where("created_at >= ?", start)
	if end > 0 {
		q = q.Where("created_at < ?", end)
	}
	var r OrganizationReconciliation
	err = q.Select("COALESCE(SUM(CASE WHEN kind='credit' THEN balance_delta ELSE 0 END),0) AS credits, " +
		"COALESCE(SUM(CASE WHEN kind='reverse' THEN -balance_delta ELSE 0 END),0) AS reversals, " +
		"COALESCE(SUM(CASE WHEN kind='refund' THEN balance_delta ELSE 0 END),0) AS refunds, " +
		"COALESCE(SUM(CASE WHEN kind IN ('settle','segment') THEN -balance_delta ELSE 0 END),0) AS consumption, " +
		"COALESCE(SUM(reserved_delta),0) AS reserved_delta").Scan(&r).Error
	if err != nil {
		return nil, err
	}
	r.Start, r.End = start, end
	r.Opening, r.Closing = opening.Balance, closing.Balance
	r.OpeningReserved, r.ClosingReserved = opening.Reserved, closing.Reserved
	if !validWalletAmount(r.Opening) || !validWalletAmount(r.Closing) || !validUsageAmount(r.OpeningReserved) ||
		!validUsageAmount(r.ClosingReserved) || !validWalletAmount(r.ReservedDelta) || !validUsageAmount(r.Credits) ||
		!validUsageAmount(r.Reversals) || !validUsageAmount(r.Refunds) || !validUsageAmount(r.Consumption) {
		return nil, ErrOrganizationOperation
	}
	r.Balanced = r.Opening+r.Credits-r.Reversals+r.Refunds-r.Consumption == r.Closing &&
		r.OpeningReserved+r.ReservedDelta == r.ClosingReserved &&
		(end > 0 || head.Balance == r.Closing && head.Reserved == r.ClosingReserved)
	return &r, nil
}

// A historical provider ID could also appear on ordinary New API requests.
// Keep it out of executable prices and public report fields.
type organizationReportPrice struct {
	ContractPrice
	LegacyProvider string `json:"plugin_key"`
}

func (p organizationReportPrice) validReportSnapshot(raw string) bool {
	retired := p.TaskUsageBilling || constant.IsRetiredChannelType(p.ChannelType)
	if !retired && p.LegacyProvider == "" {
		return p.Validate() == nil
	}
	if p.Schema != 1 || len(p.Revision) != 64 || !validPriceNumber(p.Ratio) {
		return false
	}
	body := strings.Replace(raw, `"revision":"`+p.Revision+`"`, `"revision":""`, 1)
	digest := sha256.Sum256([]byte(body))
	if body == raw || hex.EncodeToString(digest[:]) != p.Revision {
		return false
	}
	if retired {
		// Never evaluate retired rules, even for display.
		return true
	}
	if p.ChannelType != constant.ChannelTypeNewAPI || strings.TrimSpace(p.LegacyProvider) == "" {
		return false
	}
	// After verifying the original bytes, validate the ordinary price on
	// a private copy. Keep the original revision for the statement.
	p.Revision = p.digest()
	return p.Validate() == nil
}

func (p ContractPrice) historicalTaskFacts(values []any) map[string]any {
	if len(values) != len(p.UsageFields) {
		return nil
	}
	facts := make(map[string]any, len(values))
	for i, field := range p.UsageFields {
		value := values[i]
		if field.Name == "" {
			return nil
		}
		if _, exists := facts[field.Name]; exists {
			return nil
		}
		switch {
		case len(field.Enum) > 0:
			text, ok := value.(string)
			if !ok || !slices.Contains(field.Enum, text) {
				return nil
			}
		case field.Type == "boolean":
			if _, ok := value.(bool); !ok {
				return nil
			}
		default:
			n, ok := value.(float64)
			if !ok || !validPriceNumber(n) || n > float64(common.MaxQuota) {
				return nil
			}
			switch field.Unit {
			case "second":
				if n > 3600 {
					return nil
				}
			case "credit", "token":
			case "count":
				if n > dto.MaxImageN || math.Trunc(n) != n {
					return nil
				}
			default:
				return nil
			}
		}
		facts[field.Name] = value
	}
	return facts
}
