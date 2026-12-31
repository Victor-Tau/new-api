package model

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"gorm.io/gorm"
)

func init() {
	RegisterDomainTables(domain.Retail, &SharedRelayAttempt{})
	RegisterDomainTables(domain.Enterprise, &SharedRelayAttempt{})
}

// SharedRelayAttempt belongs to the paying site. No prompts, request headers,
// upstream credentials or API keys belong in an execution journal.
type SharedRelayAttempt struct {
	AttemptID         string `gorm:"primaryKey;size:36"`
	RequestID         string `gorm:"not null;index;size:128"`
	PlanID            string `gorm:"not null;uniqueIndex;size:36"`
	SettlementID      string `gorm:"not null;index;size:128"`
	Domain            string `gorm:"not null;size:16"`
	SiteID            int
	OrganizationID    int
	MemberID          int
	Stream            bool
	Playground        bool
	Protocol          string
	ChannelType       int
	Group             string
	LogUsage          bool
	PriceSnapshot     string
	TargetState       string
	ActualQuota       int
	Meter             string
	SubscriptionDelta int64
	UserID            int
	TokenID           int
	ChannelID         int
	PolicyVersion     int64
	Model             string
	FundingSource     string
	SubscriptionID    int
	Reserved          int
	Deadline          int64
	State             string `gorm:"not null;index;size:16"`
	Receipt           string `gorm:"type:text"`
	NextCheck         int64  `gorm:"index"`
	CreatedAt         int64
	UpdatedAt         int64
}

const (
	RelayAwaiting = "awaiting"
	RelayReview   = "review"
	RelaySettled  = "settled"
	RelayDeclined = "declined"
)

// CaptureRelayReceipt grants exactly one live request the right to settle.
// If the process dies after this gate, the record remains in review. Replaying
// an unacknowledged receipt must never repeat a wallet delta.
func CaptureRelayReceipt(db *gorm.DB, attemptID, receipt string) (bool, error) {
	if receipt == "" || attemptID == "" {
		return false, errors.New("missing relay receipt")
	}
	query := db.Model(&SharedRelayAttempt{}).Where("attempt_id = ? AND state IN ? AND receipt = ? AND target_state = ?", attemptID, []string{RelayAwaiting, RelayReview}, "", "").
		Updates(map[string]any{"state": RelayReview, "receipt": receipt, "next_check": time.Now().Unix() + 60})
	if query.Error != nil || query.RowsAffected == 1 {
		return query.RowsAffected == 1, query.Error
	}
	var existing SharedRelayAttempt
	if err := db.Select("receipt").Where("attempt_id = ?", attemptID).Take(&existing).Error; err != nil {
		return false, err
	}
	if existing.Receipt != receipt {
		return false, errors.New("conflicting relay receipt")
	}
	return false, nil
}

// PrepareSharedPosting freezes the exact posting before moving money. A
// restart may replay this decision, but cannot substitute current prices.
func PrepareSharedPosting(id, state string, quota int, meter string) (*SharedRelayAttempt, error) {
	if id == "" || quota < 0 || quota > common.MaxQuota || (state != RelaySettled && state != RelayDeclined) ||
		state == RelayDeclined && (quota != 0 || meter != "") {
		return nil, ErrOrganizationOperation
	}
	query := DB.Model(&SharedRelayAttempt{}).Where("domain = ? AND attempt_id = ? AND state IN ? AND target_state = ''", domain.Current(), id, []string{RelayAwaiting, RelayReview})
	if state == RelaySettled {
		query = query.Where("receipt <> ''")
	}
	if err := query.Updates(map[string]any{"state": RelayReview, "actual_quota": quota, "target_state": state, "meter": meter, "next_check": time.Now().Unix() + 60}).Error; err != nil {
		return nil, err
	}
	var a SharedRelayAttempt
	if err := DB.Where("domain = ? AND attempt_id = ?", domain.Current(), id).Take(&a).Error; err != nil {
		return nil, err
	}
	if a.TargetState != state || a.ActualQuota != quota || a.Meter != meter {
		return nil, ErrOrganizationConflict
	}
	return &a, nil
}

// PostSharedRetail puts the state transition, funding adjustment, API token,
// user and channel counters in the same transaction. A retry after a lost
// commit acknowledges the existing posting instead of repeating a delta.
// Note: .agents/notes/implemented/architecture/2026-12-30-shared-relay.md
func PostSharedRetail(id string) (int64, error) {
	if domain.Current() != domain.Retail || common.BatchUpdateEnabled || common.RedisEnabled {
		return 0, ErrSiteMismatch
	}
	var applied int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		var a SharedRelayAttempt
		if err := lockForUpdate(tx).Where("domain = ? AND attempt_id = ?", domain.Retail, id).Take(&a).Error; err != nil {
			return err
		}
		if a.TargetState != RelaySettled && a.TargetState != RelayDeclined || a.ActualQuota < 0 || a.ActualQuota > common.MaxQuota ||
			a.Reserved < 0 || a.Reserved > common.MaxQuota || a.TargetState == RelayDeclined && a.ActualQuota != 0 ||
			a.TargetState == RelaySettled && a.Receipt == "" {
			return ErrOrganizationOperation
		}
		if a.State == a.TargetState {
			applied = a.SubscriptionDelta
			return nil
		}
		if a.State != RelayReview {
			return ErrOrganizationConflict
		}
		delta := a.ActualQuota - a.Reserved
		var err error
		switch a.FundingSource {
		case "wallet":
			if delta < 0 {
				err = increaseUserQuota(tx, a.UserID, -delta)
			} else if delta > 0 {
				err = applyUserQuotaDelta(tx, a.UserID, -delta)
			}
		case "subscription":
			applied, err = a.settleSubscription(tx, int64(delta))
		case "":
			if a.Reserved != 0 || a.ActualQuota != 0 {
				return ErrOrganizationOperation
			}
		default:
			return ErrOrganizationOperation
		}
		if err != nil {
			return err
		}
		if delta != 0 && !a.Playground {
			token := tx.Unscoped().Where("site_id = ? AND user_id = ? AND organization_id = 0", a.SiteID, a.UserID)
			if err := applyTokenQuotaDelta(token, a.TokenID, -delta); err != nil {
				return err
			}
		}
		if a.TargetState == RelaySettled {
			if err := updateUserQuotaUsedQuotaAndRequestCount(tx, a.UserID, 0, a.ActualQuota, 1); err != nil {
				return err
			}
			if err := updateChannelUsedQuota(tx, a.ChannelID, a.ActualQuota); err != nil {
				return err
			}
		}
		return a.markPosted(tx, applied)
	})
	return applied, err
}

func (a SharedRelayAttempt) settleSubscription(tx *gorm.DB, delta int64) (int64, error) {
	var rec SubscriptionPreConsumeRecord
	if err := lockForUpdate(tx).Where("request_id = ? AND user_id = ? AND user_subscription_id = ?", a.RequestID, a.UserID, a.SubscriptionID).Take(&rec).Error; err != nil {
		return 0, err
	}
	if rec.Status != "consumed" || rec.PreConsumed != int64(a.Reserved) {
		return 0, ErrOrganizationConflict
	}
	var sub UserSubscription
	if err := lockForUpdate(tx).Where("id = ? AND user_id = ?", a.SubscriptionID, a.UserID).Take(&sub).Error; err != nil {
		return 0, err
	}
	if delta == 0 {
		return 0, nil
	}
	// A late credit must not change the newly reset period.
	if sub.LastResetTime > rec.CreatedAt || delta < 0 && sub.AmountUsed < -delta {
		return 0, ErrOrganizationConflict
	}
	if a.TargetState == RelayDeclined {
		if err := tx.Model(&rec).Update("status", "refunded").Error; err != nil {
			return 0, err
		}
	}
	return settleSubscriptionDeltaTx(tx, &sub, delta)
}

func (a SharedRelayAttempt) markPosted(tx *gorm.DB, applied int64) error {
	updates := map[string]any{"state": a.TargetState, "subscription_delta": applied}
	if a.Receipt == "" {
		updates["next_check"] = 0
	}
	return tx.Model(&a).Where("state = ? AND target_state = ?", RelayReview, a.TargetState).Updates(updates).Error
}

// PairedCharge locates the exact original hold even after a site, membership
// or contract was disabled. No current authorization or price can replace it.
func (a SharedRelayAttempt) PairedCharge() (*OrganizationCharge, error) {
	if domain.Current() != domain.Enterprise || a.Domain != domain.Enterprise || a.FundingSource != "organization" {
		return nil, ErrSiteMismatch
	}
	var charge OrganizationCharge
	err := DB.Where("organization_id = ? AND charge_id = ? AND site_id = ? AND member_id = ? AND user_id = ? AND token_id = ?", a.OrganizationID, a.SettlementID, a.SiteID, a.MemberID, a.UserID, a.TokenID).Take(&charge).Error
	if err != nil {
		return nil, err
	}
	var hold OrganizationLedger
	err = DB.Where("organization_id = ? AND charge_id = ? AND kind = ? AND request_id = ?", a.OrganizationID, a.SettlementID, OrgReserve, a.RequestID).Take(&hold).Error
	if err != nil {
		return nil, err
	}
	if hold.Amount != int64(a.Reserved) || charge.Model != a.Model || charge.ChannelID != a.ChannelID || charge.TaskID != "" ||
		common.UnmarshalJsonStr(charge.PriceSnapshot, &charge.Price) != nil || charge.Price.Validate() != nil || charge.Price.Revision != a.PriceSnapshot {
		return nil, ErrContractPrice
	}
	return &charge, nil
}

func (a SharedRelayAttempt) PostSharedEnterprise() error {
	if _, err := a.PairedCharge(); err != nil {
		return err
	}
	kind := OrgReview
	var usage string
	switch a.TargetState {
	case RelaySettled:
		if a.Meter == "" || a.Receipt == "" {
			return ErrOrganizationOperation
		}
		kind = OrgSettle
		usage = a.Meter
	case RelayDeclined:
		kind = OrgRelease
	case "":
	default:
		return ErrOrganizationOperation
	}
	_, err := ApplyOrganizationOperation(OrganizationOperation{
		OrganizationID: a.OrganizationID, ChargeID: a.SettlementID, Kind: kind, OperationID: kind + ":" + a.SettlementID,
		Actor: Actor{SiteID: a.SiteID, UserID: a.UserID, RequestID: a.RequestID}, Amount: int64(a.ActualQuota), Usage: usage,
	})
	if err != nil || kind == OrgReview {
		return err
	}
	return a.markPosted(DB, 0)
}

// The log database may be separate. Serialize live delivery and recovery by
// the opaque event ID there, without ever joining against another domain.
func RecordSharedRetailLog(event string, row *Log) error {
	if domain.Current() != domain.Retail || event == "" || row.Type != LogTypeConsume ||
		row.SiteID <= 0 || row.OrganizationID != 0 || row.UserId <= 0 || row.RequestId == "" {
		return ErrSiteMismatch
	}
	return LOG_DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(58842, hashtext(?))", event).Error; err != nil {
			return err
		}
		var prior Log
		result := tx.Where("request_id = ? AND type = ? AND site_id = ?", row.RequestId, LogTypeConsume, row.SiteID).Limit(1).Find(&prior)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return tx.Create(row).Error
		}
		if prior.UserId != row.UserId || prior.TokenId != row.TokenId || prior.ChannelId != row.ChannelId || prior.Quota != row.Quota ||
			prior.PromptTokens != row.PromptTokens || prior.CompletionTokens != row.CompletionTokens {
			return ErrOrganizationConflict
		}
		return nil
	})
}
