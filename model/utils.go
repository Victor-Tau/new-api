package model

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/bytedance/gopkg/util/gopool"
	"golang.org/x/sync/semaphore"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	BatchUpdateTypeUserQuota = iota
	BatchUpdateTypeTokenQuota
	BatchUpdateTypeUsedQuota
	BatchUpdateTypeChannelUsedQuota
	BatchUpdateTypeRequestCount
	BatchUpdateTypeCount
)

// BatchUpdateReceipt records only the last committed batch of a process-local
// writer. It does not persist queued deltas or recover them after a crash.
// Old writer rows are retained: deleting a live writer's receipt could replay an
// uncertain commit. Storage grows by one row per process that writes a batch.
type BatchUpdateReceipt struct {
	ID        string `gorm:"primaryKey;size:64"`
	BatchID   string `gorm:"not null;size:64"`
	UpdatedAt int64  `gorm:"type:bigint;index"`
}

// A wallet and its settlement tokens form one retry unit. Independent token
// reservations and channel statistics can be persisted separately.
type batchRow struct{ kind, id int }

type batchDelta struct {
	quota, used, requests int
	tokens                map[int]int
}

type batchStores map[batchRow]batchDelta

var (
	// Only the writer holds the semaphore during SQL. The mutex protects the
	// handoff between live and pending rows, including rolled-back rows.
	batchUpdateFlushLock = semaphore.NewWeighted(1)
	batchUpdateReceiptID = common.GetUUID()
	batchUpdateMu        sync.Mutex
	batchUpdateStores    = make(batchStores)
	pendingBatchStores   batchStores
	pendingBatchID       string
	batchGeneration      uint64
)

func InitBatchUpdater(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	interval := max(time.Second, time.Duration(common.BatchUpdateInterval)*time.Second)
	gopool.Go(func() {
		defer close(done)
		timer := time.NewTimer(interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if err := batchUpdateContext(ctx); err != nil && ctx.Err() == nil {
					common.SysError(common.LogText("batch update failed, retaining deltas for retry: %v", err))
				}
				timer.Reset(interval)
			}
		}
	})
	return done
}

// FlushBatchUpdate resolves a retained snapshot before draining newer deltas.
// No in-memory queue can recover uncommitted work after a process crash.
func FlushBatchUpdate(ctx context.Context) error {
	backoff := 200 * time.Millisecond
	for {
		wrote, err := writeAccountingBatch(ctx)
		if err == nil {
			if !wrote {
				return nil
			}
			backoff = 200 * time.Millisecond
			continue
		}
		if ctx.Err() != nil {
			return errors.Join(err, ctx.Err())
		}
		common.SysError(common.LogText("batch update failed, retaining deltas for retry: %v", err))
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errors.Join(err, ctx.Err())
		case <-timer.C:
		}
		backoff = min(time.Second, 2*backoff)
	}
}

func addNewRecord(kind, id, value int) {
	row := batchRow{kind, id}
	delta := batchDelta{quota: value}
	switch kind {
	case BatchUpdateTypeUsedQuota:
		row.kind = BatchUpdateTypeUserQuota
		delta = batchDelta{used: value}
	case BatchUpdateTypeRequestCount:
		row.kind = BatchUpdateTypeUserQuota
		delta = batchDelta{requests: value}
	}
	batchUpdateMu.Lock()
	mergeBatchDeltaLocked(row, delta)
	batchUpdateMu.Unlock()
}

func mergeBatchDeltaLocked(row batchRow, delta batchDelta) {
	current := batchUpdateStores[row]
	current.quota = sumBatchDelta(row.kind, row.id, current.quota, delta.quota)
	current.used = sumBatchDelta(BatchUpdateTypeUsedQuota, row.id, current.used, delta.used)
	current.requests = sumBatchDelta(BatchUpdateTypeRequestCount, row.id, current.requests, delta.requests)
	for id, value := range delta.tokens {
		if current.tokens == nil {
			current.tokens = make(map[int]int)
		}
		current.tokens[id] = sumBatchDelta(BatchUpdateTypeTokenQuota, id, current.tokens[id], value)
	}
	batchUpdateStores[row] = current
}

func sumBatchDelta(type_, id, old, value int) int {
	sum := old + value
	if (value > 0 && sum < old) || (value < 0 && sum > old) {
		common.SysError(common.LogText("batch update overflow: type=%d id=%d old=%d value=%d", type_, id, old, value))
		if value > 0 {
			return math.MaxInt
		}
		return math.MinInt
	}
	return sum
}

func pendingWalletDeltaLocked(id int) int {
	row := batchRow{BatchUpdateTypeUserQuota, id}
	return sumBatchDelta(row.kind, id, batchUpdateStores[row].quota, pendingBatchStores[row].quota)
}

func batchUpdate() error {
	return batchUpdateContext(context.Background())
}

func batchUpdateContext(ctx context.Context) error {
	_, err := writeAccountingBatch(ctx)
	return err
}

// A writer may not advance its receipt until the previous commit is confirmed.
func writeAccountingBatch(ctx context.Context) (bool, error) {
	if err := batchUpdateFlushLock.Acquire(ctx, 1); err != nil {
		return false, err
	}
	defer batchUpdateFlushLock.Release(1)

	batchUpdateMu.Lock()
	if pendingBatchID == "" && len(batchUpdateStores) > 0 {
		batchGeneration++
		pendingBatchID = common.GetUUID()
		pendingBatchStores, batchUpdateStores = batchUpdateStores, make(batchStores)
	}
	batchID, stores := pendingBatchID, pendingBatchStores
	batchUpdateMu.Unlock()
	if batchID == "" {
		return false, nil
	}

	common.SysLog(common.LogText("batch update started"))
	rows := slices.SortedFunc(maps.Keys(stores), func(a, b batchRow) int {
		return cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.id, b.id))
	})
	db := DB.WithContext(ctx)
	var failed *batchRow
	err := applyAccountingBatch(db, batchUpdateReceiptID, batchID, func(tx *gorm.DB) error {
		for _, row := range rows {
			if err := row.apply(tx, stores[row]); err != nil {
				failed = &row
				return err
			}
		}
		return nil
	})
	// Only a failed UPDATE inside the callback proves this transaction never
	// reached COMMIT. A receipt or commit error must retry the original snapshot.
	var rowErr error
	if failed != nil && ctx.Err() == nil {
		rowErr = fmt.Errorf("type=%d id=%d: %w", failed.kind, failed.id, err)
		failed.requeue()
		err = nil
		if len(stores) > 0 {
			err = applyAccountingBatch(db, batchUpdateReceiptID, batchID, func(tx *gorm.DB) error {
				for _, row := range rows {
					if row == *failed {
						continue
					}
					if err := row.applyIsolated(tx, stores[row]); err != nil {
						return err
					}
				}
				return nil
			})
		}
	}
	if err != nil {
		return false, errors.Join(rowErr, err)
	}
	batchUpdateMu.Lock()
	pendingBatchStores, pendingBatchID = nil, ""
	batchUpdateMu.Unlock()
	common.SysLog(common.LogText("batch update finished"))
	return true, rowErr
}

func (row batchRow) apply(tx *gorm.DB, delta batchDelta) error {
	switch row.kind {
	case BatchUpdateTypeUserQuota:
		for _, id := range slices.Sorted(maps.Keys(delta.tokens)) {
			if err := settleBatchToken(tx, id, delta.tokens[id]); err != nil {
				return err
			}
		}
		return updateUserQuotaUsedQuotaAndRequestCount(tx, row.id, delta.quota, delta.used, delta.requests)
	case BatchUpdateTypeTokenQuota:
		return settleBatchToken(tx, row.id, delta.quota)
	case BatchUpdateTypeChannelUsedQuota:
		return updateChannelUsedQuota(tx, row.id, delta.quota)
	default:
		return fmt.Errorf("unknown batch update type %d", row.kind)
	}
}

func settleBatchToken(tx *gorm.DB, id, quota int) error {
	// Settle soft-deleted tokens without restoring them. Skip hard-deleted rows.
	err := applyTokenQuotaDelta(tx.Unscoped(), id, quota)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	return err
}

func (row batchRow) requeue() {
	batchUpdateMu.Lock()
	defer batchUpdateMu.Unlock()
	mergeBatchDeltaLocked(row, pendingBatchStores[row])
	delete(pendingBatchStores, row)
}

// MySQL cannot prepare savepoint statements. Use the underlying transaction
// and check each result, including rollback failures hidden by some dialects.
func (row batchRow) applyIsolated(tx *gorm.DB, delta batchDelta) error {
	conn := tx.Statement.ConnPool
	if prepared, ok := conn.(*gorm.PreparedStmtTX); ok {
		conn = prepared.Tx
	}
	ctx := tx.Statement.Context
	if _, err := conn.ExecContext(ctx, "SAVEPOINT accounting_row"); err != nil {
		return err
	}
	if err := row.apply(tx, delta); err != nil {
		if _, rollbackErr := conn.ExecContext(ctx, "ROLLBACK TO SAVEPOINT accounting_row"); rollbackErr != nil {
			return errors.Join(err, rollbackErr)
		}
		row.requeue()
	}
	_, err := conn.ExecContext(ctx, "RELEASE SAVEPOINT accounting_row")
	return err
}

// applyAccountingBatch commits SQL increments and their receipt atomically.
// Each serialized writer retains its batch ID until the outcome is resolved.
func applyAccountingBatch(db *gorm.DB, writerID, batchID string, apply func(*gorm.DB) error) error {
	return db.Transaction(func(tx *gorm.DB) error {
		// The old server-side COMMIT may still be finishing after the client sees
		// an error. Claim the writer first: its unique key waits even on a first
		// batch, and on SQLite acquires the write lock before any snapshot read.
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&BatchUpdateReceipt{ID: writerID, BatchID: ""}).Error; err != nil {
			return err
		}
		var receipt BatchUpdateReceipt
		// MySQL REPEATABLE READ needs a current read after waiting for the commit.
		if err := lockForUpdate(tx).Where("id = ?", writerID).Take(&receipt).Error; err != nil {
			return err
		}
		if receipt.BatchID == batchID {
			return nil
		}
		if err := apply(tx); err != nil {
			return err
		}
		return tx.Model(&BatchUpdateReceipt{}).Where("id = ?", writerID).Update("batch_id", batchID).Error
	})
}

func RecordExist(err error) (bool, error) {
	if err == nil {
		return true, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return false, err
}

func shouldUpdateRedis(fromDB bool, err error) bool {
	return common.RedisEnabled && fromDB && err == nil
}
