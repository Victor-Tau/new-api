package model

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// All amounts are validated per request before grouping. At most 32
// int32 charges reach the same row, even when every request shares an ID.
type walletCharge struct {
	user, token  int
	debit, usage int
	err          error
}

type accountDelta struct {
	debit, usage, requests int64
	owner                  int
}

var walletCharges, walletHolds synchronousWrites[*walletCharge]

// A rejected conditional update aborts the whole transaction. It is safe
// to reconsider the funding preference only when no COMMIT was attempted.
var errWalletCondition = errors.New("wallet reservation conditions not met")

// TryReserveWalletUsage is the subscription-first fast path. Keep the
// wallet and token in the same database transaction. The ordinary selector
// handles active subscriptions, cold counters and insufficient balances.
func TryReserveWalletUsage(userID, tokenID int, key string, amount int) (bool, error) {
	if common.BatchUpdateEnabled || userID <= 0 || tokenID <= 0 || amount <= 0 || amount > common.MaxQuota {
		return false, nil
	}
	if common.RedisEnabled {
		tokenResult, err := cacheTryReserveTokenQuota(tokenID, key, int64(amount))
		if err != nil || tokenResult != cacheQuotaOK {
			if err != nil {
				discardQuotaCache(tokenID, key)
			}
			return false, nil
		}
		userResult, err := cacheTryReserveUserQuota(userID, int64(amount))
		if err != nil || userResult != cacheQuotaOK {
			if err != nil {
				discardQuotaCache(userID)
			}
			if result, restoreErr := cacheApplyTokenQuotaDelta(tokenID, key, int64(amount)); restoreErr != nil || result != cacheQuotaOK {
				discardQuotaCache(tokenID, key)
				return false, errors.New("token quota compensation failed")
			}
			return false, nil
		}
	}
	item := &walletCharge{user: userID, token: tokenID, debit: amount, err: errWriteAborted}
	walletHolds.submit(walletLane(userID), item, writeWalletCharges)
	if item.err == nil {
		return true, nil
	}
	if !errors.Is(item.err, errWalletCondition) {
		discardQuotaCache(userID)
		discardQuotaCache(tokenID, key)
		return false, item.err
	}
	if common.RedisEnabled {
		userResult, userErr := cacheApplyUserQuotaDelta(userID, int64(amount))
		tokenResult, tokenErr := cacheApplyTokenQuotaDelta(tokenID, key, int64(amount))
		if userErr != nil || userResult != cacheQuotaOK || tokenErr != nil || tokenResult != cacheQuotaOK {
			discardQuotaCache(userID)
			discardQuotaCache(tokenID, key)
			return false, errors.New("wallet quota compensation failed")
		}
	}
	return false, nil
}

func walletLane(userID int) int {
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		return 0
	}
	return userID % 2
}

// SettleWalletTokenUsage commits the positive text settlement and its token
// charge together. Idle lanes start immediately. Only outstanding requests
// waiting on the same lane can form a batch.
func SettleWalletTokenUsage(userID, tokenID int, key string, debit, usage int) error {
	if userID <= 0 || tokenID <= 0 || debit <= 0 || debit > usage || usage > common.MaxQuota {
		return errors.New("invalid wallet or token settlement")
	}
	item := &walletCharge{user: userID, token: tokenID, debit: debit, usage: usage, err: errWriteAborted}
	walletCharges.submit(walletLane(userID), item, writeWalletCharges)
	if item.err != nil {
		discardQuotaCache(userID)
		discardQuotaCache(tokenID, key)
		return item.err
	}
	if err := cacheDecrUserQuota(userID, int64(debit)); err != nil {
		discardQuotaCache(userID)
		common.SysLog(common.LogText("failed to decrease user quota: %s", err.Error()))
	}
	queueTokenQuotaCacheDelta(tokenID, key, -debit)
	return nil
}

func writeWalletCharges(_ int, items []*walletCharge) error {
	committing := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := applyWalletCharges(tx, items); err != nil {
			return err
		}
		committing = true
		return nil
	})
	// Isolate a missing or reassigned account only after the transaction
	// body was rejected. Never replay a COMMIT error or driver failure.
	if !committing && len(items) > 1 && (errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, errWalletCondition)) {
		var first error
		for i := range items {
			if single := writeWalletCharges(0, items[i:i+1]); single != nil && first == nil {
				first = single
			}
		}
		return first
	}
	for _, item := range items {
		item.err = err
	}
	return err
}

func applyWalletCharges(tx *gorm.DB, items []*walletCharge) error {
	users := make(map[int]accountDelta, len(items))
	tokens := make(map[int]accountDelta, len(items))
	for _, item := range items {
		user := users[item.user]
		user.debit += int64(item.debit)
		user.usage += int64(item.usage)
		user.requests++
		users[item.user] = user
		token := tokens[item.token]
		if token.owner != 0 && token.owner != item.user {
			return gorm.ErrRecordNotFound
		}
		token.owner = item.user
		token.debit += int64(item.debit)
		tokens[item.token] = token
	}
	userIDs := slices.Sorted(maps.Keys(users))
	// Holds and final charges have separate queues. A positive settlement
	// always records usage, a hold may never create wallet or token debt.
	reserve := items[0].usage == 0
	debit := func(d accountDelta) int64 { return d.debit }
	userTx := tx.Model(&User{}).Where("id IN ?", userIDs)
	updates := map[string]any{"quota": accountChange("quota - ", userIDs, users, debit)}
	miss := gorm.ErrRecordNotFound
	if reserve {
		miss = errWalletCondition
		active := tx.Model(&UserSubscription{}).Select("1").Where("user_id IN ? AND status = ? AND end_time > ?", userIDs, "active", common.GetTimestamp())
		userTx = userTx.Where("quota >= ? AND NOT EXISTS (?)", accountChange("", userIDs, users, debit), active)
	} else {
		updates["used_quota"] = accountChange("used_quota + ", userIDs, users, func(d accountDelta) int64 { return d.usage })
		updates["request_count"] = accountChange("request_count + ", userIDs, users, func(d accountDelta) int64 { return d.requests })
	}
	result := userTx.Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != int64(len(users)) {
		return miss
	}
	tokenIDs := slices.Sorted(maps.Keys(tokens))
	owner := accountChange("", tokenIDs, tokens, func(d accountDelta) int64 { return int64(d.owner) })
	tokenTx := tx.Model(&Token{}).Where("id IN ? AND user_id = ?", tokenIDs, owner)
	if reserve {
		tokenTx = tokenTx.Where("remain_quota >= ?", accountChange("", tokenIDs, tokens, debit))
	}
	result = tokenTx.Updates(map[string]any{
		"remain_quota":  accountChange("remain_quota - ", tokenIDs, tokens, debit),
		"used_quota":    accountChange("used_quota + ", tokenIDs, tokens, debit),
		"accessed_time": common.GetTimestamp(),
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != int64(len(tokens)) {
		return miss
	}
	return nil
}

// SQL identifiers and operators are internal constants. Bind all IDs and
// amounts. Uniform deltas (including one hot account) need one parameter.
func accountChange(prefix string, ids []int, rows map[int]accountDelta, value func(accountDelta) int64) clause.Expr {
	first := value(rows[ids[0]])
	for _, id := range ids[1:] {
		if value(rows[id]) == first {
			continue
		}
		args := make([]any, 0, 2*len(ids))
		for _, key := range ids {
			args = append(args, key, value(rows[key]))
		}
		return gorm.Expr(prefix+"CASE id"+strings.Repeat(" WHEN ? THEN ?", len(ids))+" ELSE 0 END", args...)
	}
	return gorm.Expr(prefix+"?", first)
}
