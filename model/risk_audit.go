package model

import (
	"context"
	"errors"
	"math"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
)

const (
	RiskAudit    = "audit"
	RiskBlock    = "block_session"
	RiskMissing  = "missing_session"
	maxRiskRules = 100
)

type RiskRule struct {
	ID              int    `json:"id" gorm:"primaryKey"`
	Enabled         bool   `json:"enabled"`
	ErrorCode       string `json:"error_code" gorm:"size:128"`
	StatusCode      int    `json:"status_code"`
	ChannelID       int    `json:"channel_id"`
	Action          string `json:"action" gorm:"size:32"`
	DurationMinutes int    `json:"duration_minutes"`
}

// A block is an event with a live deadline. Keep the original reason and
// duration after release, rule deletion or another concurrent upstream error.
type RiskEvent struct {
	ID               int    `json:"id" gorm:"primaryKey"`
	CreatedAt        int64  `json:"created_at"`
	RuleID           int    `json:"rule_id"`
	UserID           int    `json:"user_id" gorm:"uniqueIndex:idx_risk_active,where:active = true"`
	ChannelID        int    `json:"channel_id"`
	RequestID        string `json:"request_id" gorm:"size:64"`
	InboundSessionID string `json:"inbound_session_id" gorm:"size:256;uniqueIndex:idx_risk_active,where:active = true"`
	ErrorCode        string `json:"error_code" gorm:"size:128"`
	StatusCode       int    `json:"status_code"`
	Action           string `json:"action" gorm:"size:32"`
	ExpiresAt        int64  `json:"expires_at"`
	Active           bool   `json:"-"`
	ReleasedAt       int64  `json:"released_at,omitempty"`
	ReleasedBy       int    `json:"released_by,omitempty"`
}

var (
	ErrInvalidRiskRule = errors.New("invalid risk rule")
	ErrRiskRuleLimit   = errors.New("risk rule limit reached")
	riskCodePattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	// This distribution runs a single New API instance. Publish immutable
	// rules only after commit. The deadline avoids SQL on the default path.
	riskWrites   sync.Mutex
	riskRules    atomic.Pointer[[]RiskRule]
	riskAccounts sync.Map // user ID -> latest active deadline, no session IDs
)

func (r *RiskRule) validate() error {
	r.ErrorCode = strings.TrimSpace(r.ErrorCode)
	if r.ID < 0 || r.ChannelID < 0 || !riskCodePattern.MatchString(r.ErrorCode) ||
		r.StatusCode != 0 && (r.StatusCode < 400 || r.StatusCode > 599) ||
		r.DurationMinutes < 0 || r.DurationMinutes > 525600 ||
		!(r.Action == RiskBlock || r.Action == RiskAudit && r.DurationMinutes == 0) {
		return ErrInvalidRiskRule
	}
	return nil
}

func riskRulesFrom(tx *gorm.DB) ([]RiskRule, error) {
	var rules []RiskRule
	err := tx.Order("id ASC").Find(&rules).Error
	return rules, err
}

func enabledRiskRules(tx *gorm.DB) ([]RiskRule, error) {
	return riskRulesFrom(tx.Where("enabled = true"))
}

func activeBlocks(tx *gorm.DB, now int64) *gorm.DB {
	return tx.Model(&RiskEvent{}).Where("active = true AND (expires_at = 0 OR expires_at > ?)", now)
}

type riskAccount struct {
	UserID   int
	Deadline int64
}

func riskDeadlines(tx *gorm.DB) *gorm.DB {
	return activeBlocks(tx, time.Now().Unix()).Select("user_id, MAX(CASE WHEN expires_at = 0 THEN ? ELSE expires_at END) AS deadline", int64(math.MaxInt64)).Group("user_id")
}

func InitRiskAudit() error {
	riskWrites.Lock()
	defer riskWrites.Unlock()
	rules, err := enabledRiskRules(DB)
	if err != nil {
		return err
	}
	var accounts []riskAccount
	if err := riskDeadlines(DB).Scan(&accounts).Error; err != nil {
		return err
	}
	riskAccounts.Clear()
	for _, a := range accounts {
		riskAccounts.Store(a.UserID, a.Deadline)
	}
	riskRules.Store(&rules)
	return nil
}

func ListRiskAudit() ([]RiskRule, []RiskEvent, error) {
	rules, err := riskRulesFrom(DB)
	if err != nil {
		return nil, nil, err
	}
	var events []RiskEvent
	err = DB.Order("id DESC").Limit(100).Find(&events).Error
	return rules, events, err
}

func ListRiskBlocks(offset, limit int) ([]RiskEvent, int64, error) {
	var blocks []RiskEvent
	var count int64
	query := activeBlocks(DB, time.Now().Unix())
	if err := query.Count(&count).Error; err != nil {
		return nil, 0, err
	}
	err := query.Order("id DESC").Offset(offset).Limit(limit).Find(&blocks).Error
	return blocks, count, err
}

func SaveRiskRule(rule RiskRule) error {
	if err := rule.validate(); err != nil {
		return err
	}
	return editRiskRules(func(tx *gorm.DB) *gorm.DB {
		if rule.ID == 0 {
			var total int64
			if err := tx.Model(&RiskRule{}).Count(&total).Error; err != nil {
				tx.AddError(err)
				return tx
			}
			if total >= maxRiskRules {
				tx.AddError(ErrRiskRuleLimit)
				return tx
			}
			return tx.Create(&rule)
		}
		return tx.Model(&rule).Select("*").Omit("id").Updates(&rule)
	})
}

func DeleteRiskRule(id int) error {
	return editRiskRules(func(tx *gorm.DB) *gorm.DB { return tx.Delete(&RiskRule{}, id) })
}

func editRiskRules(edit func(*gorm.DB) *gorm.DB) error {
	riskWrites.Lock()
	defer riskWrites.Unlock()
	var rules []RiskRule
	err := DB.Transaction(func(tx *gorm.DB) error {
		result := edit(tx)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		var err error
		rules, err = enabledRiskRules(tx)
		return err
	})
	if err == nil {
		riskRules.Store(&rules)
	}
	return err
}

func ReleaseRiskBlock(id, actor int) error {
	riskWrites.Lock()
	defer riskWrites.Unlock()
	var block RiskEvent
	var remaining riskAccount
	err := DB.Transaction(func(tx *gorm.DB) error {
		now := time.Now().Unix()
		if err := activeBlocks(tx, now).Select("user_id").First(&block, id).Error; err != nil {
			return err
		}
		result := activeBlocks(tx, now).Where("id = ?", id).Updates(map[string]any{"active": false, "released_at": now, "released_by": actor})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		return riskDeadlines(tx).Where("user_id = ?", block.UserID).Scan(&remaining).Error
	})
	if err == nil {
		if remaining.Deadline == 0 {
			riskAccounts.Delete(block.UserID)
		} else {
			riskAccounts.Store(block.UserID, remaining.Deadline)
		}
	}
	return err
}

func RiskRulesEnabled() bool {
	rules := riskRules.Load()
	return rules != nil && len(*rules) > 0
}

// Only users with a live block need a database lookup. Neither an unrelated
// user's session header nor their latency depends on another account's ban.
func RiskBlocksActive(userID int) bool {
	deadline, ok := riskAccounts.Load(userID)
	if !ok {
		return false
	}
	if deadline.(int64) > time.Now().Unix() {
		return true
	}
	riskAccounts.CompareAndDelete(userID, deadline)
	return false
}

func RiskSessionBlocked(ctx context.Context, userID int, session string) (bool, error) {
	if session == "" || userID <= 0 || !RiskBlocksActive(userID) {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var count int64
	err := activeBlocks(DB.WithContext(ctx), time.Now().Unix()).Where("user_id = ? AND inbound_session_id = ?", userID, session).Count(&count).Error
	return count > 0, err
}

// The most restrictive matching action wins. Resolve ties in creation order.
func MatchRiskRule(channel, status int, code string) (RiskRule, bool) {
	var match RiskRule
	rules := riskRules.Load()
	if rules == nil || channel <= 0 || !riskCodePattern.MatchString(code) {
		return match, false
	}
	for _, r := range *rules {
		if r.ChannelID != 0 && r.ChannelID != channel || r.StatusCode != 0 && r.StatusCode != status || !strings.EqualFold(code, r.ErrorCode) {
			continue
		}
		if r.Action == RiskBlock {
			return r, true
		}
		if match.ID == 0 {
			match = r
		}
	}
	return match, match.ID != 0
}

func RecordRiskEvent(rule RiskRule, event RiskEvent) error {
	// Finish the short write even if the caller disconnects while receiving
	// an upstream rejection. No prompt, upstream message or token is copied.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	event.RuleID, event.Action, event.CreatedAt = rule.ID, rule.Action, time.Now().Unix()
	if rule.Action == RiskBlock && event.InboundSessionID == "" {
		event.Action = RiskMissing
	}
	if event.Action != RiskBlock {
		return DB.WithContext(ctx).Create(&event).Error
	}
	if rule.DurationMinutes > 0 {
		event.ExpiresAt = event.CreatedAt + int64(rule.DurationMinutes)*60
	}
	riskWrites.Lock()
	defer riskWrites.Unlock()
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Concurrent requests may already have been sent. Keep the longer
		// restriction and give a renewed block a new ID for safe release.
		var previous RiskEvent
		q := tx.Where("user_id = ? AND inbound_session_id = ? AND active = true", event.UserID, event.InboundSessionID).Limit(1).Find(&previous)
		if q.Error != nil {
			return q.Error
		}
		if previous.ID != 0 {
			if previous.ExpiresAt == 0 || event.ExpiresAt != 0 && previous.ExpiresAt >= event.ExpiresAt {
				return tx.Create(&event).Error
			}
			if err := tx.Model(&previous).Update("active", false).Error; err != nil {
				return err
			}
		}
		event.Active = true
		return tx.Create(&event).Error
	})
	if err == nil && event.Active {
		until := event.ExpiresAt
		if until == 0 {
			until = math.MaxInt64
		}
		current, _ := riskAccounts.Load(event.UserID)
		previous, _ := current.(int64)
		riskAccounts.Store(event.UserID, max(previous, until))
	}
	return err
}
