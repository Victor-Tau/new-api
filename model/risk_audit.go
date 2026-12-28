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
	"unicode"
	"unicode/utf8"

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
	UserMessage     string `json:"user_message" gorm:"size:512"`
	SortOrder       int    `json:"-" gorm:"not null;default:0"`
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
	UserMessage      string `json:"-" gorm:"size:512"`
}

var (
	ErrInvalidRiskRule  = errors.New("invalid risk rule")
	ErrRiskRuleLimit    = errors.New("risk rule limit reached")
	ErrRiskOrderChanged = errors.New("risk rule order changed")
	riskCodePattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	// This distribution runs a single New API instance. Publish immutable
	// rules only after commit. The deadline avoids SQL on the default path.
	riskWrites   sync.Mutex
	riskRules    atomic.Pointer[[]RiskRule]
	riskAccounts sync.Map // user ID -> latest active deadline, no session IDs
)

func (r *RiskRule) validate() error {
	r.ErrorCode = strings.TrimSpace(r.ErrorCode)
	r.UserMessage = strings.TrimSpace(r.UserMessage)
	if r.ID < 0 || r.ChannelID < 0 || !riskCodePattern.MatchString(r.ErrorCode) ||
		utf8.RuneCountInString(r.UserMessage) > 512 || strings.IndexFunc(r.UserMessage, unicode.IsControl) >= 0 ||
		r.StatusCode != 0 && (r.StatusCode < 400 || r.StatusCode > 599) ||
		r.DurationMinutes < 0 || r.DurationMinutes > 525600 ||
		!(r.Action == RiskBlock || r.Action == RiskAudit && r.DurationMinutes == 0) {
		return ErrInvalidRiskRule
	}
	return nil
}

func riskRulesFrom(tx *gorm.DB) ([]RiskRule, error) {
	var rules []RiskRule
	// Until the first explicit reorder, keep the legacy block-first priority.
	err := tx.Order("sort_order ASC, CASE WHEN action = 'block_session' THEN 0 ELSE 1 END, id ASC").Find(&rules).Error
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
	return editRiskRules(func(tx *gorm.DB) error {
		if rule.ID == 0 {
			current, err := riskRulesFrom(tx)
			if err != nil {
				return err
			}
			if len(current) >= maxRiskRules {
				return ErrRiskRuleLimit
			}
			rule.SortOrder = 0
			if n := len(current); n > 0 && current[n-1].SortOrder > 0 {
				rule.SortOrder = current[n-1].SortOrder + 1
			}
			return tx.Create(&rule).Error
		}
		return checkRiskWrite(tx.Model(&rule).Select("*").Omit("id", "sort_order").Updates(&rule))
	})
}

func DeleteRiskRule(id int) error {
	return editRiskRules(func(tx *gorm.DB) error { return checkRiskWrite(tx.Delete(&RiskRule{}, id)) })
}

func checkRiskWrite(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// ReorderRiskRules accepts only a permutation of the full current list,
// including disabled rules. Reject stale edits without overwriting a newer order.
func ReorderRiskRules(previous, ids []int) error {
	if len(ids) == 0 || len(ids) > maxRiskRules || len(previous) != len(ids) {
		return ErrInvalidRiskRule
	}
	return editRiskRules(func(tx *gorm.DB) error {
		current, err := riskRulesFrom(tx)
		if err != nil {
			return err
		}
		if len(current) != len(ids) {
			return ErrRiskOrderChanged
		}
		remaining := make(map[int]bool, len(ids))
		for i, rule := range current {
			if rule.ID != previous[i] {
				return ErrRiskOrderChanged
			}
			remaining[rule.ID] = true
		}
		for _, id := range ids {
			if !remaining[id] {
				return ErrInvalidRiskRule
			}
			delete(remaining, id)
		}
		for i, id := range ids {
			if err := checkRiskWrite(tx.Model(&RiskRule{}).Where("id = ?", id).Update("sort_order", i+1)); err != nil {
				return err
			}
		}
		return nil
	})
}

func editRiskRules(edit func(*gorm.DB) error) error {
	riskWrites.Lock()
	defer riskWrites.Unlock()
	var rules []RiskRule
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := edit(tx); err != nil {
			return err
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
	blocked, _, err := RiskSessionBlock(ctx, userID, session)
	return blocked, err
}

func RiskSessionBlock(ctx context.Context, userID int, session string) (bool, string, error) {
	if session == "" || userID <= 0 || !RiskBlocksActive(userID) {
		return false, "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var event RiskEvent
	q := activeBlocks(DB.WithContext(ctx), time.Now().Unix()).Select("user_message").
		Where("user_id = ? AND inbound_session_id = ?", userID, session).Limit(1).Find(&event)
	return q.RowsAffected != 0, event.UserMessage, q.Error
}

// Match in the same order shown in the console, skipping disabled rules.
func MatchRiskRule(channel, status int, code string) (RiskRule, bool) {
	rules := riskRules.Load()
	if rules == nil || channel <= 0 || !riskCodePattern.MatchString(code) {
		return RiskRule{}, false
	}
	for _, r := range *rules {
		if r.ChannelID != 0 && r.ChannelID != channel || r.StatusCode != 0 && r.StatusCode != status || !strings.EqualFold(code, r.ErrorCode) {
			continue
		}
		return r, true
	}
	return RiskRule{}, false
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
	event.UserMessage = rule.UserMessage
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
