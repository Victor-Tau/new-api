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

var walletCharges synchronousWrites[*walletCharge]

// SettleWalletTokenUsage commits the positive text settlement and its token
// charge together. Idle lanes start immediately. Only outstanding requests
// waiting on the same lane can form a batch.
func SettleWalletTokenUsage(userID, tokenID int, key string, debit, usage int) error {
	if userID <= 0 || tokenID <= 0 || debit <= 0 || debit > usage || usage > common.MaxQuota {
		return errors.New("invalid wallet or token settlement")
	}
	item := &walletCharge{user: userID, token: tokenID, debit: debit, usage: usage, err: errWriteAborted}
	lane := userID % 2
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		lane = 0
	}
	walletCharges.submit(lane, item, writeWalletCharges)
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
	if !committing && len(items) > 1 && errors.Is(err, gorm.ErrRecordNotFound) {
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
	result := tx.Model(&User{}).Where("id IN ?", userIDs).Updates(map[string]any{
		"quota":         accountChange("quota - ", userIDs, users, func(d accountDelta) int64 { return d.debit }),
		"used_quota":    accountChange("used_quota + ", userIDs, users, func(d accountDelta) int64 { return d.usage }),
		"request_count": accountChange("request_count + ", userIDs, users, func(d accountDelta) int64 { return d.requests }),
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != int64(len(users)) {
		return gorm.ErrRecordNotFound
	}
	tokenIDs := slices.Sorted(maps.Keys(tokens))
	owner := accountChange("", tokenIDs, tokens, func(d accountDelta) int64 { return int64(d.owner) })
	debit := func(d accountDelta) int64 { return d.debit }
	result = tx.Model(&Token{}).Where("id IN ? AND user_id = ?", tokenIDs, owner).Updates(map[string]any{
		"remain_quota":  accountChange("remain_quota - ", tokenIDs, tokens, debit),
		"used_quota":    accountChange("used_quota + ", tokenIDs, tokens, debit),
		"accessed_time": common.GetTimestamp(),
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != int64(len(tokens)) {
		return gorm.ErrRecordNotFound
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
