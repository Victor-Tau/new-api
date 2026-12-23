package model

import (
	"context"
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

type cacheQuotaResult int

const (
	cacheQuotaInsufficient cacheQuotaResult = iota
	cacheQuotaOK
	cacheQuotaMiss
)

// A single Redis can serve both direct and batch writers. Only the batch
// writer knows when its queue has drained, so keep this marker for the
// lifetime of the counter. Neither marker creates a missing user hash.
const claimWalletCounter = `
redis.call('HSETNX', KEYS[1], 'QuotaGeneration', ARGV[4])
if ARGV[5] == '1' then
  redis.call('HSETNX', KEYS[1], 'BatchQuota', '1')
end
`

const userQuotaReserveScript = `
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or tonumber(redis.call('HGET', KEYS[1], 'CacheSchema') or '0') ~= tonumber(ARGV[3])
  or redis.call('HEXISTS', KEYS[1], 'Quota') == 0 then
  return 'miss'
end
local quota = tonumber(redis.call('HGET', KEYS[1], 'Quota'))
if quota == nil or quota < tonumber(ARGV[1]) then
  return 'insufficient'
end
redis.call('HINCRBY', KEYS[1], 'Quota', -tonumber(ARGV[1]))
` + claimWalletCounter + `
return redis.call('HGET', KEYS[1], 'QuotaGeneration')`

const userQuotaDeltaScript = `
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or tonumber(redis.call('HGET', KEYS[1], 'CacheSchema') or '0') ~= tonumber(ARGV[3])
  or redis.call('HEXISTS', KEYS[1], 'Quota') == 0 then
  return -1
end
redis.call('HINCRBY', KEYS[1], 'Quota', ARGV[1])
` + claimWalletCounter + `
return 1`

// Reload a stale direct-only balance from SQL. If this counter also
// includes queued changes, undo only the rejected reservation.
const rejectedWalletReservationScript = matchQuotaGeneration + `
if redis.call('HEXISTS', KEYS[1], 'BatchQuota') == 0 then
  return redis.call('DEL', KEYS[1])
end
` + userQuotaDeltaScript

var tokenQuotaReserveScript = redis.NewScript(`
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or redis.call('HEXISTS', KEYS[1], 'RemainQuota') == 0
  or redis.call('HEXISTS', KEYS[1], 'UsedQuota') == 0 then
  return -1
end
local remain = tonumber(redis.call('HGET', KEYS[1], 'RemainQuota'))
if remain == nil or remain < tonumber(ARGV[1]) then
  return 0
end
redis.call('HINCRBY', KEYS[1], 'RemainQuota', -tonumber(ARGV[1]))
redis.call('HINCRBY', KEYS[1], 'UsedQuota', tonumber(ARGV[1]))
redis.call('HSET', KEYS[1], 'AccessedTime', ARGV[3])
return 1`)

const tokenQuotaDeltaScript = `
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or redis.call('HEXISTS', KEYS[1], 'RemainQuota') == 0
  or redis.call('HEXISTS', KEYS[1], 'UsedQuota') == 0 then
  return -1
end
redis.call('HINCRBY', KEYS[1], 'RemainQuota', tonumber(ARGV[1]))
redis.call('HINCRBY', KEYS[1], 'UsedQuota', -tonumber(ARGV[1]))
redis.call('HSET', KEYS[1], 'AccessedTime', ARGV[3])
return 1`

var (
	userReserve = redis.NewScript(userQuotaReserveScript)
	userDelta   = redis.NewScript(userQuotaDeltaScript)
	tokenDelta  = redis.NewScript(tokenQuotaDeltaScript)
)

func quotaResultFromLua(result int, err error) (cacheQuotaResult, error) {
	if err != nil {
		return cacheQuotaMiss, err
	}
	switch result {
	case 1:
		return cacheQuotaOK, nil
	case 0:
		return cacheQuotaInsufficient, nil
	default:
		return cacheQuotaMiss, nil
	}
}

func cacheTryReserveUserQuota(userID int, amount int64) (cacheQuotaResult, string, error) {
	result, err := userReserve.Run(context.Background(), common.RDB,
		[]string{getUserCacheKey(userID)}, amount, userID, userCacheSchemaVersion, common.GetUUID(), common.BatchUpdateEnabled).Text()
	if err != nil || result == "miss" {
		return cacheQuotaMiss, "", err
	}
	if result == "insufficient" {
		return cacheQuotaInsufficient, "", nil
	}
	return cacheQuotaOK, result, nil
}

func cacheApplyUserQuotaDelta(userID int, delta int64) (cacheQuotaResult, error) {
	result, err := userDelta.Run(context.Background(), common.RDB,
		[]string{getUserCacheKey(userID)}, delta, userID, userCacheSchemaVersion, common.GetUUID(), common.BatchUpdateEnabled).Int()
	return quotaResultFromLua(result, err)
}

func cacheTryReserveTokenQuota(id int, key string, amount int64) (cacheQuotaResult, error) {
	result, err := tokenQuotaReserveScript.Run(context.Background(), common.RDB,
		[]string{getTokenCacheKey(key)}, amount, id, common.GetTimestamp()).Int()
	return quotaResultFromLua(result, err)
}

func cacheApplyTokenQuotaDelta(id int, key string, delta int64) (cacheQuotaResult, error) {
	result, err := tokenDelta.Run(context.Background(), common.RDB,
		[]string{getTokenCacheKey(key)}, delta, id, common.GetTimestamp()).Int()
	return quotaResultFromLua(result, err)
}

func applyUserQuotaDelta(tx *gorm.DB, id, delta int) error {
	result := tx.Model(&User{}).Where("id = ?", id).Update("quota", gorm.Expr("quota + ?", delta))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// An error can arrive after the debit commits. Discard the cached balance
// instead of assuming a rollback and granting a compensating credit.
func discardQuotaCache(id int, tokenKey ...string) {
	if !common.RedisEnabled || common.BatchUpdateEnabled {
		return
	}
	var err error
	if len(tokenKey) == 0 {
		err = invalidateUserCache(id)
	} else {
		err = invalidateTokenCacheForMutation(tokenKey[0])
	}
	if err != nil {
		common.SysError(common.LogText("failed to invalidate quota cache: id=%d token=%t error=%v", id, len(tokenKey) > 0, err))
	}
}

// singleQuotaUpdate is only for one atomic UPDATE, without associations or
// dependent writes. Keep the balance predicate and the delta in that same
// statement. Multi-step operations still need their own transaction.
func singleQuotaUpdate(row any) *gorm.DB {
	return DB.Session(&gorm.Session{SkipDefaultTransaction: true}).Model(row)
}

// The balance check must cover the entire sum. A zero-row conditional
// UPDATE changes nothing, so smaller callers can compete individually.
// Never retry an error: the database may already have committed the debit.
type reservation struct {
	amount     int
	cached     bool // Redis already checked and deducted this amount
	walletUser int  // only reserve if this user has no active subscription
	reserved   bool
	err        error
}

var userReserves, tokenReserves synchronousWrites[*reservation]
var userDebits, tokenDebits synchronousWrites[int]

func (r *reservation) persist(id int, token bool) (bool, error) {
	queue := &userReserves
	if token {
		queue = &tokenReserves
	}
	r.err = errWriteAborted
	queue.submit(id, r, func(id int, pending []*reservation) error {
		batch := pending
		for len(pending) > 0 {
			first := pending[0]
			total, n := first.amount, 1
			for _, next := range pending[1:] {
				if next.cached != first.cached || next.walletUser != first.walletUser || next.amount > math.MaxInt-total {
					break
				}
				total += next.amount
				n++
			}
			group := pending[:n]
			pending = pending[n:]
			ok, err := first.update(id, total, token)
			if !ok && err == nil && n > 1 {
				for _, item := range group {
					item.reserved, item.err = item.update(id, item.amount, token)
				}
				continue
			}
			for _, item := range group {
				item.reserved, item.err = ok, err
			}
		}
		// Return a representative failure for batch metrics. Each caller
		// observes only its own outcome, including a partial fallback.
		for _, item := range batch {
			if item.err != nil {
				return item.err
			}
		}
		return nil
	})
	return r.reserved, r.err
}

func (r *reservation) update(id, amount int, token bool) (bool, error) {
	var result *gorm.DB
	if token {
		tx := singleQuotaUpdate(&Token{}).Where("id = ?", id)
		if r.walletUser > 0 {
			sub := DB.Model(&UserSubscription{}).Select("1").
				Where("user_id = ? AND status = ? AND end_time > ?", r.walletUser, "active", common.GetTimestamp())
			tx = tx.Where("user_id = ? AND NOT EXISTS (?)", r.walletUser, sub)
		}
		tx = tx.Where("remain_quota >= ?", amount)
		result = tx.Updates(map[string]any{
			"remain_quota":  gorm.Expr("remain_quota + ?", -amount),
			"used_quota":    gorm.Expr("used_quota + ?", amount),
			"accessed_time": common.GetTimestamp(),
		})
	} else {
		tx := singleQuotaUpdate(&User{}).Where("id = ?", id)
		tx = tx.Where("quota >= ?", amount)
		result = tx.Update("quota", gorm.Expr("quota + ?", -amount))
	}
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 0 && r.cached && r.walletUser == 0 {
		// Only on a cache/DB disagreement, distinguish a missing row
		// from an insufficient balance. Never retry an ambiguous write.
		var row any = &User{}
		if token {
			row = &Token{}
		}
		return false, DB.Select("id").Where("id = ?", id).Take(row).Error
	}
	return result.RowsAffected == 1, nil
}

// Only combine positive debits. Credits have separate upper bounds and
// refunds must not offset a concurrent reservation.
func debitQuota(w *synchronousWrites[int], id, amount int, debit func(int, int) error) error {
	if amount <= 0 || amount > math.MaxInt/maxSynchronousBatch {
		return debit(id, amount)
	}
	return w.submit(id, amount, func(id int, amounts []int) error {
		total := 0
		for _, value := range amounts {
			total += value
		}
		return debit(id, total)
	})
}

func reserveUserQuotaDB(id, amount int) (bool, error) {
	return (&reservation{amount: amount}).persist(id, false)
}

// TryReserveUserQuota atomically checks and deducts a user's wallet quota.
// 同步预扣必须同时满足数据库余额下限。异步批更新仍以缓存余额为准。
// Redis 异常或水合失败时降级为数据库条件更新，保证服务可用。
func TryReserveUserQuota(id int, quota int) (bool, error) {
	if quota < 0 {
		return false, errors.New("quota cannot be negative")
	}
	if quota == 0 {
		return true, nil
	}
	if !common.RedisEnabled {
		return reserveUserQuotaDB(id, quota)
	}

	result, generation, err := cacheTryReserveUserQuota(id, int64(quota))
	if err == nil && result == cacheQuotaMiss {
		if _, hydrateErr := GetUserCache(id); hydrateErr == nil {
			result, generation, err = cacheTryReserveUserQuota(id, int64(quota))
		}
	}
	if err != nil || result == cacheQuotaMiss {
		if err != nil {
			common.SysLog(common.LogText("user quota cache reserve unavailable, falling back to database: %s", err.Error()))
		}
		return reserveUserQuotaDB(id, quota)
	}
	if result == cacheQuotaInsufficient {
		return false, nil
	}
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUserQuota, id, -quota)
		return true, nil
	}
	ok, err := (&reservation{amount: quota, cached: true}).persist(id, false)
	if !ok {
		if err != nil {
			discardQuotaCache(id)
		} else if cacheErr := common.RDB.Eval(context.Background(), rejectedWalletReservationScript, []string{getUserCacheKey(id)}, quota, id, userCacheSchemaVersion, generation).Err(); cacheErr != nil {
			common.SysError(common.LogText("failed to sync settlement for user %d: %s", id, cacheErr))
		}
	}
	return ok, err
}

// TryReserveTokenQuota atomically checks and deducts a token quota. Unlimited
// tokens skip the balance check but still update remain/used accounting.
func TryReserveTokenQuota(id int, key string, quota int, unlimited bool) (bool, error) {
	if quota < 0 {
		return false, errors.New("quota cannot be negative")
	}
	if quota == 0 {
		return true, nil
	}
	if unlimited {
		return true, DecreaseTokenQuota(id, key, quota)
	}
	return reserveToken(id, key, quota, 0)
}

// TryReserveWalletToken folds subscription selection into the first token
// UPDATE. A miss requires the normal funding decision. No subscription state
// survives the statement. This path requires immediate persistence.
func TryReserveWalletToken(userID, id int, key string, quota int) (bool, error) {
	if userID <= 0 || quota <= 0 || common.BatchUpdateEnabled {
		return false, nil
	}
	return reserveToken(id, key, quota, userID)
}

func reserveToken(id int, key string, quota, walletUser int) (bool, error) {
	request := &reservation{amount: quota, walletUser: walletUser}
	if !common.RedisEnabled {
		return request.persist(id, true)
	}

	result, err := cacheTryReserveTokenQuota(id, key, int64(quota))
	if err == nil && result == cacheQuotaMiss {
		if _, hydrateErr := GetTokenByKey(key, true); hydrateErr == nil {
			result, err = cacheTryReserveTokenQuota(id, key, int64(quota))
		}
	}
	if err != nil || result == cacheQuotaMiss {
		if err != nil {
			common.SysLog(common.LogText("token quota cache reserve unavailable, falling back to database: %s", err.Error()))
		}
		return request.persist(id, true)
	}
	if result == cacheQuotaInsufficient {
		return false, nil
	}
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeTokenQuota, id, -quota)
		return true, nil
	}
	request.cached = true
	ok, err := request.persist(id, true)
	if ok {
		return true, nil
	}
	if err != nil || walletUser == 0 {
		discardQuotaCache(id, key)
		return false, err
	}
	// A subscription probe that matched no row definitely did not
	// debit the token. Restore its reservation before the full decision.
	compensated, compensateErr := cacheApplyTokenQuotaDelta(id, key, int64(quota))
	if compensateErr != nil || compensated != cacheQuotaOK {
		discardQuotaCache(id, key)
		common.SysError(common.LogText("failed to compensate reserved token quota: result=%d error=%v", compensated, compensateErr))
		return false, errors.New("token quota compensation failed")
	}
	return false, nil
}

type walletSettlement struct {
	debit int
	usage int
}

var walletSettlements synchronousWrites[walletSettlement]

// SettleWalletUsage applies the remaining charge and the full request's
// usage to the same row in one statement. A failed UPDATE must not trigger
// another charge or a separate counter increment.
func SettleWalletUsage(id, debit, usage int) error {
	if debit <= 0 || debit > usage || usage > common.MaxQuota {
		return errors.New("invalid wallet settlement")
	}
	err := walletSettlements.submit(id, walletSettlement{debit, usage}, func(id int, items []walletSettlement) error {
		var debitTotal, usageTotal int64
		for _, item := range items {
			debitTotal += int64(item.debit)
			usageTotal += int64(item.usage)
		}
		result := singleQuotaUpdate(&User{}).Where("id = ?", id).Updates(map[string]any{
			"quota":         gorm.Expr("quota - ?", debitTotal),
			"used_quota":    gorm.Expr("used_quota + ?", usageTotal),
			"request_count": gorm.Expr("request_count + ?", len(items)),
		})
		if result.Error != nil {
			return errors.Join(ErrSettlementCommitUnknown, result.Error)
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
	if err != nil {
		discardQuotaCache(id)
		return err
	}
	if cacheErr := cacheDecrUserQuota(id, int64(debit)); cacheErr != nil {
		common.SysLog(common.LogText("failed to decrease user quota: %s", cacheErr.Error()))
	}
	return nil
}
