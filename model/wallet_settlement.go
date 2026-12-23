package model

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// WalletWriteReceipt is inserted before any balance mutation, on the same
// physical transaction as both debits. The gateway generates the request ID.
// Prefixes distinguish the initial hold from the positive settlement.
type WalletWriteReceipt struct {
	ID        string `gorm:"type:varchar(80);primaryKey"`
	UserID    int
	TokenID   int
	Debit     int64
	Usage     int64
	CreatedAt int64 `gorm:"index"`
}

var walletConfirmedAfterError, walletUncertain atomic.Int64

// All amounts are validated per request before grouping. At most 32
// int32 charges reach the same row, even when every request shares an ID.
type walletCharge struct {
	requestID, tokenKey string
	syncBatchCache      func()
	walletGeneration    *string
	tokenGeneration     string
	user, token         int
	debit, usage        int
	err                 error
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
func TryReserveWalletUsage(requestID string, userID, tokenID int, key string, amount int) (bool, error) {
	if common.BatchUpdateEnabled || userID <= 0 || tokenID <= 0 || amount <= 0 || amount > common.MaxQuota {
		return false, nil
	}
	var generation string
	if common.RedisEnabled {
		tokenResult, err := cacheTryReserveTokenQuota(tokenID, key, int64(amount))
		if err != nil || tokenResult != cacheQuotaOK {
			if err != nil {
				discardQuotaCache(tokenID, key)
			}
			return false, nil
		}
		userResult, current, err := cacheTryReserveUserQuota(userID, int64(amount))
		generation = current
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
	item := &walletCharge{requestID: requestID, user: userID, token: tokenID, debit: amount, err: errWriteAborted}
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
		// A reload after the rejected hold already reflects the uncharged balance.
		userErr := common.RDB.Eval(context.Background(), matchQuotaGeneration+userQuotaDeltaScript, []string{getUserCacheKey(userID)}, amount, userID, userCacheSchemaVersion, generation).Err()
		tokenResult, tokenErr := cacheApplyTokenQuotaDelta(tokenID, key, int64(amount))
		if userErr != nil || tokenErr != nil || tokenResult != cacheQuotaOK {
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
func SettleWalletTokenUsage(requestID string, userID, tokenID int, key string, debit, usage int) error {
	if userID <= 0 || tokenID <= 0 || debit <= 0 || debit > usage || usage > common.MaxQuota {
		return errors.New("invalid wallet or token settlement")
	}
	item := &walletCharge{requestID: requestID, user: userID, token: tokenID, tokenKey: key, debit: debit, usage: usage, err: errWriteAborted}
	walletCharges.submit(walletLane(userID), item, writeWalletSettlements)
	if item.err != nil {
		discardQuotaCache(userID)
		discardQuotaCache(tokenID, key)
		return item.err
	}
	item.syncCache()
	return nil
}

// Same-account streams often finish together. Publish the committed batch
// once, outside the SQL lane, before any caller checks its reminder. Keep
// per-request deltas for mixed identities or partially failed batches.
func writeWalletSettlements(lane int, items []*walletCharge) error {
	if common.RedisEnabled {
		for i, item := range items {
			if i > 0 && item.user == items[0].user && item.token == items[0].token && item.tokenKey == items[0].tokenKey {
				item.walletGeneration, item.tokenGeneration = items[0].walletGeneration, items[0].tokenGeneration
				continue
			}
			item.walletGeneration, item.tokenGeneration = settlementCacheGenerations(item.user, &SettlementToken{ID: item.token, Key: item.tokenKey})
		}
	}
	err := writeWalletCharges(lane, items)
	if err != nil || !common.RedisEnabled || len(items) < 2 {
		return err
	}
	first := items[0]
	total := 0
	for _, item := range items {
		if item.user != first.user || item.token != first.token || item.tokenKey != first.tokenKey || item.debit > math.MaxInt-total {
			return nil
		}
		total += item.debit
	}
	apply := sync.OnceFunc(func() { first.applyCacheDebit(total) })
	for _, item := range items {
		item.syncBatchCache = apply
	}
	return nil
}

func (item *walletCharge) syncCache() {
	if item.syncBatchCache != nil {
		item.syncBatchCache()
		return
	}
	item.applyCacheDebit(item.debit)
}

func (item *walletCharge) applyCacheDebit(debit int) {
	if !common.RedisEnabled {
		return
	}
	publishSettlementCache(item.user, &SettlementToken{ID: item.token, Key: item.tokenKey}, int64(debit), item.walletGeneration, item.tokenGeneration)
}

var errWalletTokenWrite = errors.New("wallet token write failed")

func writeWalletCharges(_ int, items []*walletCharge) error {
	var receipts []WalletWriteReceipt
	committing, insertFailed := false, false
	apply := func(tx *gorm.DB) error {
		if common.WalletWriteReceipts {
			receipts = make([]WalletWriteReceipt, len(items))
			for i, item := range items {
				if item.requestID == "" || len(item.requestID) > 64 {
					return errors.New("invalid wallet receipt request ID")
				}
				stage := "settle:"
				if item.usage == 0 {
					stage = "hold:"
				}
				receipts[i] = WalletWriteReceipt{ID: stage + item.requestID, UserID: item.user, TokenID: item.token, Debit: int64(item.debit), Usage: int64(item.usage)}
			}
			if err := tx.Create(&receipts).Error; err != nil {
				insertFailed = true
				return err
			}
		}
		if err := applyWalletCharges(tx, items); err != nil {
			return err
		}
		committing = true
		return nil
	}
	err := DB.Transaction(apply)
	// Retry only when the token UPDATE failed before COMMIT, rolling
	// back the whole batch including its receipts and user counters.
	if !committing && errors.Is(err, errWalletTokenWrite) {
		err = DB.Transaction(apply)
	}
	// A uniqueness error is returned to the duplicate caller. It can never
	// confirm a new mutation. Only a COMMIT error after a successful insert
	// may be resolved by reading matching receipts on a fresh transaction.
	if committing && err != nil {
		if len(receipts) > 0 && walletReceiptsCommitted(receipts) {
			walletConfirmedAfterError.Add(int64(len(items)))
			err = nil
		} else {
			err = fmt.Errorf("%w: %w", ErrSettlementCommitUnknown, err)
			walletUncertain.Add(int64(len(items)))
			for _, item := range items {
				common.SysError(common.LogText("wallet commit uncertain: request_id=%q user_id=%d token_id=%d debit=%d usage=%d", item.requestID, item.user, item.token, item.debit, item.usage))
			}
		}
	}
	// Insert failure precedes all balance writes. Isolate a duplicate
	// receipt or a missing account without replaying a possible commit.
	if !committing && len(items) > 1 && (insertFailed || errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, errWalletCondition)) {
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

func walletReceiptsCommitted(receipts []WalletWriteReceipt) bool {
	expected := make(map[string]WalletWriteReceipt, len(receipts))
	for _, r := range receipts {
		expected[r.ID] = r
	}
	var rows []WalletWriteReceipt
	if err := DB.Where("id IN ?", slices.Collect(maps.Keys(expected))).Find(&rows).Error; err != nil || len(rows) != len(receipts) {
		return false
	}
	for _, r := range rows {
		if r != expected[r.ID] {
			return false
		}
	}
	return true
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
	} else {
		tokenTx = tokenTx.Unscoped()
	}
	result = tokenTx.Updates(map[string]any{
		"remain_quota":  accountChange("remain_quota - ", tokenIDs, tokens, debit),
		"used_quota":    accountChange("used_quota + ", tokenIDs, tokens, debit),
		"accessed_time": common.GetTimestamp(),
	})
	if result.Error != nil {
		if !reserve {
			return fmt.Errorf("%w: %w", errWalletTokenWrite, result.Error)
		}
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
