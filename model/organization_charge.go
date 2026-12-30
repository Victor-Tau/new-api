package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	OrgReserve  = "reserve"
	OrgIncrease = "increase"
	OrgSegment  = "segment"
	OrgSettle   = "settle"
	OrgRelease  = "release"
	OrgReview   = "review"
	OrgRefund   = "refund"
	OrgCredit   = "credit"
	OrgReverse  = "reverse"

	ChargeReserved = "reserved"
	ChargeReview   = "review"
	ChargeSettled  = "settled"
	ChargeReleased = "released"
	ChargeRefunded = "refunded"
)

var (
	ErrOrganizationFunds     = errors.New("insufficient organization, member or key quota")
	ErrOrganizationOperation = errors.New("invalid organization operation")
	ErrOrganizationConflict  = errors.New("organization operation conflict")
)

type MemberUsagePeriod struct {
	ID             int    `json:"id"`
	OrganizationID int    `json:"organization_id" gorm:"not null;uniqueIndex:idx_member_usage_period"`
	MemberID       int    `json:"member_id" gorm:"not null;uniqueIndex:idx_member_usage_period"`
	Period         string `json:"period" gorm:"size:16;not null;uniqueIndex:idx_member_usage_period"`
	Used           int64  `json:"used" gorm:"not null;default:0"`
	Reserved       int64  `json:"reserved" gorm:"not null;default:0"`
	Version        int64  `json:"version" gorm:"not null;default:1"`
}

type OrganizationCharge struct {
	TaskID             string        `json:"-" gorm:"size:128;index;not null;default:''"`
	TaskSnapshot       string        `json:"-" gorm:"size:64;not null;default:''"`
	ID                 int           `json:"id"`
	OrganizationID     int           `json:"organization_id" gorm:"not null;uniqueIndex:idx_org_charge;index:idx_org_charge_time;index:idx_org_member_charge_time"`
	ChargeID           string        `json:"charge_id" gorm:"size:128;not null;uniqueIndex:idx_org_charge"`
	SiteID             int           `json:"site_id" gorm:"not null"`
	MemberID           int           `json:"member_id" gorm:"not null;index:idx_org_member_charge_time"`
	UserID             int           `json:"user_id" gorm:"not null"`
	TokenID            int           `json:"token_id" gorm:"not null"`
	KeyUnlimited       bool          `json:"-" gorm:"not null"`
	Period             string        `json:"period" gorm:"size:16;not null"`
	ContractID         int           `json:"contract_id" gorm:"not null"`
	ContractVersion    int64         `json:"contract_version" gorm:"not null"`
	ModelGroupID       int           `json:"model_group_id" gorm:"not null"`
	Model              string        `json:"model" gorm:"size:255;not null"`
	ChannelID          int           `json:"-" gorm:"not null"`
	Price              ContractPrice `json:"-" gorm:"-"`
	PriceSnapshot      string        `json:"-" gorm:"type:text;not null"`
	CandidatesSnapshot string        `json:"-" gorm:"type:text;not null"`
	Usage              string        `json:"-" gorm:"type:text"`
	Reserved           int64         `json:"reserved" gorm:"not null"`
	Charged            int64         `json:"charged" gorm:"not null"`
	Refunded           int64         `json:"refunded" gorm:"not null"`
	Status             string        `json:"status" gorm:"size:16;not null;index:idx_charge_review"`
	Version            int64         `json:"version" gorm:"not null;default:1"`
	CreatedAt          int64         `json:"created_at" gorm:"index:idx_org_charge_time;index:idx_org_member_charge_time"`
	UpdatedAt          int64         `json:"updated_at" gorm:"index:idx_charge_review"`
}

// Rows are append-only. Balance and Reserved are the post-operation wallet
// values, so a delayed replay returns the original receipt.
type OrganizationLedger struct {
	ID             int    `json:"id" gorm:"index:idx_org_ledger_kind_id,priority:2"`
	OrganizationID int    `json:"organization_id" gorm:"not null;uniqueIndex:idx_org_operation;index:idx_org_ledger_time;index:idx_org_ledger_charge"`
	OperationID    string `json:"operation_id" gorm:"size:128;not null;uniqueIndex:idx_org_operation"`
	Fingerprint    string `json:"-" gorm:"size:64;not null"`
	Kind           string `json:"kind" gorm:"size:16;not null;index:idx_org_ledger_kind_id,priority:1"`
	Reference      string `json:"reference,omitempty" gorm:"size:128;index"`
	ChargeID       string `json:"charge_id,omitempty" gorm:"size:128;index:idx_org_ledger_charge"`
	MemberID       int    `json:"member_id,omitempty"`
	TokenID        int    `json:"token_id,omitempty"`
	Period         string `json:"period,omitempty" gorm:"size:16"`
	Status         string `json:"status" gorm:"size:16"`
	Amount         int64  `json:"amount"`
	BalanceDelta   int64  `json:"balance_delta"`
	ReservedDelta  int64  `json:"reserved_delta"`
	Balance        int64  `json:"balance"`
	Reserved       int64  `json:"reserved"`
	ActorID        int    `json:"actor_id,omitempty"`
	Reason         string `json:"reason,omitempty" gorm:"size:512"`
	RequestID      string `json:"request_id,omitempty" gorm:"size:128"`
	CreatedAt      int64  `json:"created_at" gorm:"index:idx_org_ledger_time"`
}

func (OrganizationLedger) TableName() string { return "organization_ledger" }

// Amount is the target cumulative reservation for reserve/increase, the new
// charge for one segment, or the final total (including segments) for settle.
// Refund and reversal name the original settlement or credit in Reference.
type OrganizationOperation struct {
	task           *taskTransition
	OrganizationID int
	OperationID    string
	Kind           string
	ChargeID       string
	Reference      string
	Amount         int64
	Actor          Actor
	Attempt        *OrganizationCharge
	Usage          string
}

func (op OrganizationOperation) financialAdjustment() bool {
	return op.Kind == OrgCredit || op.Kind == OrgReverse || op.Kind == OrgRefund
}

func validOperationID(id string) bool {
	return validOrganizationText(id, 128) && strings.TrimSpace(id) == id
}

func (op OrganizationOperation) fingerprint() (string, error) {
	if op.OrganizationID <= 0 || !validOperationID(op.OperationID) || op.Amount < 0 || op.Amount > common.MaxWalletQuota {
		return "", ErrOrganizationOperation
	}
	if op.Kind == OrgCredit || op.Kind == OrgReverse {
		if op.ChargeID != "" {
			return "", ErrOrganizationOperation
		}
	} else if !validOperationID(op.ChargeID) || op.Amount > common.MaxQuota {
		return "", ErrOrganizationOperation
	}
	if op.Kind == OrgReverse || op.Kind == OrgRefund {
		if !validOperationID(op.Reference) || op.Reference == op.OperationID {
			return "", ErrOrganizationOperation
		}
	} else if op.Reference != "" {
		return "", ErrOrganizationOperation
	}
	admission := op.Kind == OrgReserve || op.Kind == OrgIncrease
	if admission != (op.Attempt != nil) || admission && op.Amount == common.MaxQuota {
		return "", ErrOrganizationOperation
	}
	if op.financialAdjustment() && (op.Amount == 0 || !validOrganizationText(strings.TrimSpace(op.Actor.Reason), 512) || !validOperationID(op.Actor.RequestID)) {
		return "", ErrOrganizationOperation
	}
	switch op.Kind {
	case OrgReserve, OrgIncrease, OrgSegment, OrgSettle, OrgCredit, OrgReverse, OrgRefund:
	case OrgRelease, OrgReview:
		if op.Amount != 0 {
			return "", ErrOrganizationOperation
		}
	default:
		return "", ErrOrganizationOperation
	}
	// HTTP retries may have different request IDs. Only the business terms
	// and the effective attempt identity determine replay equivalence.
	fields := []any{op.OrganizationID, op.OperationID, op.Kind, op.ChargeID, op.Reference, op.Amount, op.Actor.UserID, op.Actor.SiteID, op.Actor.Reason, op.Usage}
	if a := op.Attempt; a != nil {
		if a.OrganizationID != op.OrganizationID || a.ChargeID != "" && a.ChargeID != op.ChargeID ||
			a.SiteID <= 0 || a.MemberID <= 0 || a.UserID <= 0 || a.TokenID < 0 ||
			a.ContractID <= 0 || a.ContractVersion <= 0 || a.ModelGroupID <= 0 ||
			a.Price.Model != a.Model || a.Price.ChannelID != a.ChannelID || a.Price.Validate() != nil {
			return "", ErrOrganizationOperation
		}
		fields = append(fields, a.SiteID, a.MemberID, a.UserID, a.TokenID, a.ContractID, a.ContractVersion, a.ModelGroupID, a.Model, a.ChannelID, a.Price.Revision)
		if a.TaskID != "" || a.TaskSnapshot != "" {
			if !validOperationID(a.TaskID) || len(a.TaskSnapshot) != 64 || !a.Price.TaskUsageBilling {
				return "", ErrOrganizationOperation
			}
			fields = append(fields, a.TaskID, a.TaskSnapshot)
		}
	}
	if op.task != nil {
		fields = append(fields, op.task.task.TaskID, op.task.task.Status)
	}
	b, err := common.Marshal(fields)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

func organizationReceipt(tx *gorm.DB, op OrganizationOperation, fingerprint string) (*OrganizationLedger, error) {
	var receipt OrganizationLedger
	err := tx.Where("organization_id = ? AND operation_id = ?", op.OrganizationID, op.OperationID).Take(&receipt).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if receipt.OperationID != op.OperationID || receipt.Fingerprint != fingerprint {
		return nil, ErrOrganizationConflict
	}
	return &receipt, nil
}

// Note: .agents/notes/implemented/architecture/2026-12-29-organization-ledger.md
func ApplyOrganizationOperation(op OrganizationOperation) (*OrganizationLedger, error) {
	return applyOrganizationOperationAt(op, time.Time{})
}

func applyOrganizationOperationAt(op OrganizationOperation, now time.Time) (*OrganizationLedger, error) {
	fingerprint, err := op.fingerprint()
	if err != nil {
		return nil, err
	}
	var receipt *OrganizationLedger
	var committing bool
	err = op.Actor.db().Transaction(func(tx *gorm.DB) error {
		// Acquire the SQLite writer reservation before any reads. PostgreSQL
		// and MySQL instead lock this organization's wallet row.
		if tx.Dialector.Name() == "sqlite" {
			if err := requireChargeUpdate(tx.Model(&OrganizationWallet{}).Where("organization_id = ?", op.OrganizationID).
				UpdateColumn("version", gorm.Expr("version"))); err != nil {
				return err
			}
		}
		var wallet OrganizationWallet
		if err := lockForUpdate(tx).Where("organization_id = ?", op.OrganizationID).Take(&wallet).Error; err != nil {
			return err
		}
		if op.financialAdjustment() {
			if err := requirePlatformActor(tx, op.Actor); err != nil {
				return err
			}
		}
		existing, err := organizationReceipt(tx, op, fingerprint)
		if err != nil || existing != nil {
			receipt = existing
			return err
		}
		if now.IsZero() {
			now = tx.NowFunc()
		}
		receipt = &OrganizationLedger{
			OrganizationID: op.OrganizationID, OperationID: op.OperationID, Kind: op.Kind,
			Reference: op.Reference, ChargeID: op.ChargeID, Amount: op.Amount,
			Fingerprint: fingerprint, ActorID: op.Actor.UserID, RequestID: op.Actor.RequestID,
			Reason: auditCredential.ReplaceAllString(common.MaskSensitiveInfo(op.Actor.Reason), "***"), CreatedAt: now.Unix(),
		}
		if op.Kind == OrgCredit || op.Kind == OrgReverse {
			if err := adjustOrganizationCredit(tx, op, receipt); err != nil {
				return err
			}
		} else if err := changeOrganizationCharge(tx, op, wallet, receipt, now); err != nil {
			return err
		}
		if !validWalletAmount(wallet.Balance) || !validUsageAmount(wallet.Reserved) {
			return ErrOrganizationOperation
		}
		receipt.Balance = wallet.Balance + receipt.BalanceDelta
		receipt.Reserved = wallet.Reserved + receipt.ReservedDelta
		if !validWalletAmount(receipt.Balance) || !validUsageAmount(receipt.Reserved) || !validVersion(wallet.Version) {
			return ErrOrganizationOperation
		}
		if err := requireChargeUpdate(tx.Model(&OrganizationWallet{}).
			Where("organization_id = ? AND version = ?", op.OrganizationID, wallet.Version).
			UpdateColumns(map[string]any{"balance": receipt.Balance, "reserved": receipt.Reserved, "version": wallet.Version + 1})); err != nil {
			return err
		}
		if err := tx.Create(receipt).Error; err != nil {
			return err
		}
		if op.financialAdjustment() {
			if err := WriteOrganizationAudit(tx, op.Actor, op.OrganizationID, receipt.ID, "wallet."+op.Kind,
				strconv.FormatInt(wallet.Balance, 10), strconv.FormatInt(receipt.Balance, 10)); err != nil {
				return err
			}
		}
		committing = true
		return nil
	})
	if err != nil {
		// A transport failure during COMMIT does not imply a rollback.
		if committing && op.Actor.remote == nil {
			found, readErr := organizationReceipt(DB, op, fingerprint)
			if readErr != nil {
				return nil, errors.Join(err, readErr)
			}
			if found != nil {
				return found, nil
			}
		}
		return nil, err
	}
	return receipt, nil
}

func validWalletAmount(value int64) bool {
	return value >= -common.MaxWalletQuota && value <= common.MaxWalletQuota
}

func validUsageAmount(value int64) bool {
	return value >= 0 && value <= common.MaxWalletQuota
}

func validVersion(version int64) bool {
	return version > 0 && version < math.MaxInt64
}

func requireChargeUpdate(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrOrganizationConflict
	}
	return nil
}

func originalOrganizationEntry(tx *gorm.DB, op OrganizationOperation, kind string) (*OrganizationLedger, error) {
	var entry OrganizationLedger
	err := tx.Where("organization_id = ? AND operation_id = ? AND kind = ?", op.OrganizationID, op.Reference, kind).Take(&entry).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrOrganizationConflict
	}
	if err != nil {
		return nil, err
	}
	if entry.ChargeID != op.ChargeID || entry.OperationID != op.Reference || entry.Kind != kind || !validUsageAmount(entry.Amount) {
		return nil, ErrOrganizationConflict
	}
	return &entry, nil
}

func adjustOrganizationCredit(tx *gorm.DB, op OrganizationOperation, entry *OrganizationLedger) error {
	entry.Status = ChargeSettled
	entry.BalanceDelta = op.Amount
	if op.Kind == OrgCredit {
		return nil
	}
	original, err := originalOrganizationEntry(tx, op, OrgCredit)
	if err != nil {
		return err
	}
	var reversed int64
	if err := tx.Model(&OrganizationLedger{}).Where("organization_id = ? AND kind = ? AND reference = ?", op.OrganizationID, OrgReverse, op.Reference).
		Select("COALESCE(SUM(amount), 0)").Scan(&reversed).Error; err != nil {
		return err
	}
	if !validUsageAmount(reversed) || op.Amount > original.Amount-reversed {
		return ErrOrganizationConflict
	}
	entry.BalanceDelta = -op.Amount
	return nil
}

// UsagePeriodKey fixes the accounting period at first admission. Subsequent
// writes use the stored key even if the clock or member policy has changed.
func UsagePeriodKey(org Organization, member OrganizationMember, now time.Time) (string, error) {
	switch member.LimitType {
	case "monthly":
		if org.BillingTimezone == "" {
			return "", ErrOrganizationOperation
		}
		location, err := time.LoadLocation(org.BillingTimezone)
		if err != nil {
			return "", err
		}
		return now.In(location).Format("2006-01"), nil
	case "cumulative", "unlimited":
		return member.LimitType, nil
	default:
		return "", ErrOrganizationOperation
	}
}

type chargeMutation struct {
	charge OrganizationCharge
	member OrganizationMember
	period MemberUsagePeriod
	token  Token
}

// The wallet already serializes mutations for this tenant. The initial
// projection is only a locator. Lock the period, then the key, then the charge
// and verify the same version before applying any change.
func (m *chargeMutation) load(tx *gorm.DB, op OrganizationOperation, now time.Time) error {
	first := op.Kind == OrgReserve
	if first {
		a := op.Attempt
		m.charge = OrganizationCharge{
			OrganizationID: op.OrganizationID, ChargeID: op.ChargeID, SiteID: a.SiteID,
			MemberID: a.MemberID, UserID: a.UserID, TokenID: a.TokenID,
			ContractID: a.ContractID, ContractVersion: a.ContractVersion, Model: a.Model,
			Status: ChargeReserved, Version: 1, CreatedAt: now.Unix(), TaskID: a.TaskID,
		}
	} else {
		err := tx.Select("id", "organization_id", "charge_id", "site_id", "member_id", "user_id", "token_id", "period", "version").
			Where("organization_id = ? AND charge_id = ?", op.OrganizationID, op.ChargeID).Take(&m.charge).Error
		if err != nil {
			return err
		}
		if m.charge.ChargeID != op.ChargeID {
			return ErrOrganizationConflict
		}
	}
	c := &m.charge
	if op.Attempt != nil {
		var org Organization
		if err := lockForUpdate(tx).Where("id = ? AND status = ?", c.OrganizationID, "active").Take(&org).Error; err != nil {
			return err
		}
		if err := lockForUpdate(tx).Where("id = ? AND organization_id = ? AND user_id = ? AND status = ?",
			c.MemberID, c.OrganizationID, c.UserID, MemberActive).Take(&m.member).Error; err != nil {
			return err
		}
		if err := ValidateMemberLimit(m.member.LimitType, m.member.LimitQuota); err != nil {
			return err
		}
		period, err := UsagePeriodKey(org, m.member, now)
		if err != nil {
			return err
		}
		if first {
			c.Period = period
		} else if period != c.Period && (m.member.LimitType != "monthly" || c.Period == "unlimited" || c.Period == "cumulative") {
			return ErrOrganizationConflict
		}
	}
	if first {
		usage := MemberUsagePeriod{OrganizationID: c.OrganizationID, MemberID: c.MemberID, Period: c.Period}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&usage).Error; err != nil {
			return err
		}
	}
	if err := lockForUpdate(tx).Where("organization_id = ? AND member_id = ? AND period = ?", c.OrganizationID, c.MemberID, c.Period).
		Take(&m.period).Error; err != nil {
		return err
	}
	if c.TokenID != 0 {
		err := lockForUpdate(tx.Unscoped()).Select("id", "remain_quota", "used_quota", "reserved_quota", "unlimited_quota", "status", "expired_time", "deleted_at").
			Where("id = ? AND site_id = ? AND organization_id = ? AND member_id = ? AND user_id = ?",
				c.TokenID, c.SiteID, c.OrganizationID, c.MemberID, c.UserID).Take(&m.token).Error
		if err != nil {
			return err
		}
		if first {
			c.KeyUnlimited = m.token.UnlimitedQuota
		}
		if op.Attempt != nil && (m.token.DeletedAt.Valid || m.token.Status != common.TokenStatusEnabled ||
			m.token.ExpiredTime != -1 && m.token.ExpiredTime <= now.Unix()) {
			return ErrSiteMismatch
		}
	}
	if !first {
		if err := lockForUpdate(tx).Where("id = ? AND organization_id = ? AND version = ?", c.ID, op.OrganizationID, c.Version).Take(c).Error; err != nil {
			return err
		}
		if c.MemberID != m.period.MemberID || c.Period != m.period.Period || c.TokenID != m.token.Id ||
			c.Reserved < 0 || c.Reserved > common.MaxQuota || c.Charged < 0 || c.Charged > common.MaxQuota ||
			c.Refunded < 0 || c.Refunded > c.Charged || !validVersion(c.Version) {
			return ErrOrganizationOperation
		}
	}
	if !validUsageAmount(m.period.Used) || !validUsageAmount(m.period.Reserved) || !validVersion(m.period.Version) ||
		!validWalletAmount(int64(m.token.RemainQuota)) || !validUsageAmount(int64(m.token.UsedQuota)) || !validUsageAmount(m.token.ReservedQuota) {
		return ErrOrganizationOperation
	}
	return nil
}

func (m *chargeMutation) reserve(tx *gorm.DB, op OrganizationOperation, wallet OrganizationWallet) error {
	c, a := &m.charge, op.Attempt
	if c.Status != ChargeReserved || c.TaskID != a.TaskID || c.UserID != a.UserID || c.MemberID != a.MemberID || c.SiteID != a.SiteID ||
		c.TokenID != a.TokenID || c.ContractID != a.ContractID || c.ContractVersion != a.ContractVersion || c.Model != a.Model ||
		c.KeyUnlimited != m.token.UnlimitedQuota {
		return ErrOrganizationConflict
	}
	// Count this request's own remaining reservation as available to it.
	// A cheaper retry keeps all unused quota until the final settlement.
	required := max(c.Reserved, op.Amount-c.Charged)
	if !validWalletAmount(wallet.Balance) || !validUsageAmount(wallet.Reserved) || wallet.Reserved < c.Reserved ||
		m.period.Reserved < c.Reserved || c.TokenID > 0 && m.token.ReservedQuota < c.Reserved {
		return ErrOrganizationOperation
	}
	available := wallet.Balance - wallet.Reserved + c.Reserved
	if available <= 0 || required > available {
		return ErrOrganizationFunds
	}
	if m.member.LimitType != "unlimited" {
		remaining := m.member.LimitQuota - m.period.Used - m.period.Reserved + c.Reserved
		if remaining <= 0 || required > remaining {
			return ErrOrganizationFunds
		}
	}
	if c.TokenID > 0 && !c.KeyUnlimited {
		remaining := int64(m.token.RemainQuota) - m.token.ReservedQuota + c.Reserved
		if remaining <= 0 || required > remaining {
			return ErrOrganizationFunds
		}
	}
	c.Reserved = required
	c.TaskSnapshot = a.TaskSnapshot
	c.ModelGroupID, c.ChannelID, c.Price = a.ModelGroupID, a.ChannelID, a.Price
	// CandidatesSnapshot remains the trusted first-admission set on retry.
	if err := validateChargeAttempt(tx, c, op.Kind == OrgReserve); err != nil {
		return err
	}
	if c.CandidatesSnapshot == "" || c.Price.Validate() != nil {
		return ErrContractPrice
	}
	snapshot, err := common.Marshal(c.Price)
	if err != nil {
		return err
	}
	c.PriceSnapshot = string(snapshot)
	return nil
}

func (m *chargeMutation) advance(tx *gorm.DB, op OrganizationOperation, wallet OrganizationWallet) error {
	c := &m.charge
	switch op.Kind {
	case OrgReserve, OrgIncrease:
		return m.reserve(tx, op, wallet)
	case OrgSegment:
		if c.Status != ChargeReserved || op.Amount > common.MaxQuota-c.Charged {
			return ErrOrganizationConflict
		}
		c.Charged += op.Amount
		c.Reserved = max(0, c.Reserved-op.Amount)
	case OrgSettle:
		if c.Status != ChargeReserved && c.Status != ChargeReview || op.Amount < c.Charged {
			return ErrOrganizationConflict
		}
		c.Status, c.Charged, c.Reserved = ChargeSettled, op.Amount, 0
	case OrgRelease:
		if c.Status != ChargeReserved && c.Status != ChargeReview || c.Charged != 0 {
			return ErrOrganizationConflict
		}
		c.Status, c.Reserved = ChargeReleased, 0
	case OrgReview:
		if c.Status != ChargeReserved {
			return ErrOrganizationConflict
		}
		c.Status = ChargeReview
	case OrgRefund:
		if c.Status != ChargeSettled || op.Amount > c.Charged-c.Refunded {
			return ErrOrganizationConflict
		}
		entry, err := originalOrganizationEntry(tx, op, OrgSettle)
		if err != nil {
			return err
		}
		if entry.Amount != c.Charged {
			return ErrOrganizationConflict
		}
		c.Refunded += op.Amount
		if c.Refunded == c.Charged {
			c.Status = ChargeRefunded
		}
	default:
		return ErrOrganizationOperation
	}
	if op.Usage != "" && (op.Kind == OrgSegment || op.Kind == OrgSettle || op.Kind == OrgReview) {
		c.Usage = op.Usage
	}
	return nil
}

func (m *chargeMutation) persistUsage(tx *gorm.DB, entry *OrganizationLedger) error {
	p := m.period
	used := p.Used - entry.BalanceDelta
	held := p.Reserved + entry.ReservedDelta
	if !validUsageAmount(used) || !validUsageAmount(held) {
		return ErrOrganizationOperation
	}
	if err := requireChargeUpdate(tx.Model(&MemberUsagePeriod{}).Where("id = ? AND version = ?", p.ID, p.Version).
		UpdateColumns(map[string]any{"used": used, "reserved": held, "version": p.Version + 1})); err != nil {
		return err
	}
	if m.charge.TokenID == 0 || entry.BalanceDelta == 0 && entry.ReservedDelta == 0 {
		return nil
	}
	key := m.token
	remaining := int64(key.RemainQuota)
	if !m.charge.KeyUnlimited {
		remaining += entry.BalanceDelta
	}
	keyUsed := int64(key.UsedQuota) - entry.BalanceDelta
	keyHeld := key.ReservedQuota + entry.ReservedDelta
	if !validUsageAmount(keyUsed) || !validUsageAmount(keyHeld) || !validWalletAmount(remaining) {
		return ErrOrganizationOperation
	}
	return requireChargeUpdate(tx.Unscoped().Model(&Token{}).
		Where("id = ? AND organization_id = ? AND used_quota = ? AND reserved_quota = ? AND remain_quota = ?",
			key.Id, m.charge.OrganizationID, key.UsedQuota, key.ReservedQuota, key.RemainQuota).
		UpdateColumns(map[string]any{"used_quota": keyUsed, "reserved_quota": keyHeld, "remain_quota": remaining}))
}

func changeOrganizationCharge(tx *gorm.DB, op OrganizationOperation, wallet OrganizationWallet, entry *OrganizationLedger, now time.Time) error {
	var m chargeMutation
	if err := m.load(tx, op, now); err != nil {
		return err
	}
	c := &m.charge
	if op.task != nil {
		if err := op.task.persist(tx, c, op); err != nil {
			return err
		}
	}
	beforeHeld, beforeNet := c.Reserved, c.Charged-c.Refunded
	if err := m.advance(tx, op, wallet); err != nil {
		return err
	}
	entry.MemberID, entry.TokenID, entry.Period, entry.Status = c.MemberID, c.TokenID, c.Period, c.Status
	entry.ReservedDelta = c.Reserved - beforeHeld
	entry.BalanceDelta = beforeNet - (c.Charged - c.Refunded)
	if err := m.persistUsage(tx, entry); err != nil {
		return err
	}
	c.UpdatedAt = now.Unix()
	if op.Kind == OrgReserve {
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(c)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 || c.ID == 0 {
			return ErrOrganizationConflict
		}
		return nil
	}
	return requireChargeUpdate(tx.Model(&OrganizationCharge{}).
		Where("id = ? AND organization_id = ? AND version = ?", c.ID, c.OrganizationID, c.Version).
		UpdateColumns(map[string]any{
			"model_group_id": c.ModelGroupID, "channel_id": c.ChannelID, "price_snapshot": c.PriceSnapshot, "task_snapshot": c.TaskSnapshot, "usage": c.Usage,
			"status": c.Status, "reserved": c.Reserved, "charged": c.Charged, "refunded": c.Refunded,
			"version": c.Version + 1, "updated_at": c.UpdatedAt,
		}))
}
