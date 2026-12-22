package model

import (
	"database/sql"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// Callers wait for their own batch. By default only requests waiting
// behind an in-flight write are grouped. Logs can opt into a short window.
const maxSynchronousBatch = 32

type synchronousWrites[T any] struct {
	mu    sync.Mutex
	tail  map[int]*writeBatch[T]
	stats WriteBatchStats
}

type writeBatch[T any] struct {
	items     []T
	started   bool
	done      chan struct{}
	err       error
	queuedAt  time.Time
	joinDelay time.Duration
	full      chan struct{}
}

// WaitMicros sums each queued item's wait until its batch starts. WriteMicros
// counts the write callback once per batch, including database pool waits.
type WriteBatchStats struct {
	WaitingItems   int   `json:"waiting_items"`
	WaitingBatches int   `json:"waiting_batches"`
	ActiveBatches  int   `json:"active_batches"`
	Batches        int64 `json:"batches"`
	Items          int64 `json:"items"`
	FailedBatches  int64 `json:"failed_batches"`
	WaitMicros     int64 `json:"wait_us"`
	WriteMicros    int64 `json:"write_us"`
}

func (w *synchronousWrites[T]) snapshot() WriteBatchStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stats
}

var errWriteAborted = errors.New("batch write aborted")

func (w *synchronousWrites[T]) submit(key int, item T, write func(int, []T) error) error {
	return w.submitWithin(key, item, 0, write)
}

// Only the first batch on an idle lane may wait for a collection window.
// Queued batches already overlap another write and incur no extra delay.
func (w *synchronousWrites[T]) submitWithin(key int, item T, window time.Duration, write func(int, []T) error) error {
	w.mu.Lock()
	previous := w.tail[key]
	if previous != nil && !previous.started && len(previous.items) < maxSynchronousBatch {
		previous.joinDelay += time.Since(previous.queuedAt)
		w.stats.WaitingItems++
		previous.items = append(previous.items, item)
		if previous.full != nil && len(previous.items) == maxSynchronousBatch {
			close(previous.full)
		}
		w.mu.Unlock()
		<-previous.done
		return previous.err
	}
	if w.tail == nil {
		w.tail = make(map[int]*writeBatch[T])
	}
	batch := &writeBatch[T]{
		items:   []T{item},
		started: previous == nil && window <= 0,
		done:    make(chan struct{}),
		err:     errWriteAborted,
	}
	w.tail[key] = batch
	var waited time.Duration
	if !batch.started {
		if previous == nil {
			batch.full = make(chan struct{})
		}
		batch.queuedAt = time.Now()
		w.stats.WaitingBatches++
		w.stats.WaitingItems++
		w.mu.Unlock()
		if previous != nil {
			<-previous.done
		} else {
			timer := time.NewTimer(window)
			select {
			case <-timer.C:
			case <-batch.full:
				timer.Stop()
			}
		}
		w.mu.Lock()
		batch.started = true
		w.stats.WaitingBatches--
		w.stats.WaitingItems -= len(batch.items)
		// Later arrivals waited less than the first item. Track the sum
		// without retaining a separate timestamp for every caller.
		waited = time.Since(batch.queuedAt)*time.Duration(len(batch.items)) - batch.joinDelay
	}
	w.stats.ActiveBatches++
	w.mu.Unlock()
	started := time.Now()
	// Unblock waiters even if a database callback panics.
	defer func() {
		elapsed := time.Since(started)
		w.mu.Lock()
		w.stats.ActiveBatches--
		w.stats.Batches++
		w.stats.Items += int64(len(batch.items))
		// Publish waits with the completed items, even if the write
		// straddles two sampling windows.
		w.stats.WaitMicros += waited.Microseconds()
		w.stats.WriteMicros += elapsed.Microseconds()
		if batch.err != nil {
			w.stats.FailedBatches++
		}
		if w.tail[key] == batch {
			delete(w.tail, key)
		}
		w.mu.Unlock()
		close(batch.done)
	}()
	batch.err = write(key, batch.items)
	return batch.err
}

var userUsageWrites, channelUsageWrites synchronousWrites[int]

var logFallbackItems, logFailedItems, logUncertainItems atomic.Int64
var dashboardSaved, dashboardRetried, dashboardUncertain atomic.Int64

// UsageWriteStats contains process totals and current queue depths only.
// IDs and SQL text must never become metric labels.
type UsageWriteStats struct {
	WalletConfirmedAfterError int64                     `json:"wallet_confirmed_after_error"`
	WalletUncertain           int64                     `json:"wallet_uncertain"`
	WalletHolds               WriteBatchStats           `json:"wallet_token_reserves"`
	WalletCharges             WriteBatchStats           `json:"wallet_token_settlements"`
	WalletSettlements         WriteBatchStats           `json:"wallet_settlements"`
	RefundWorkers             common.BillingWorkerStats `json:"refund_workers"`
	ReminderWorkers           common.BillingWorkerStats `json:"reminder_workers"`
	TokenDeltaWorkers         common.BillingWorkerStats `json:"token_delta_workers"`
	UserReserves              WriteBatchStats           `json:"user_reserves"`
	TokenReserves             WriteBatchStats           `json:"token_reserves"`
	UserDebits                WriteBatchStats           `json:"user_debits"`
	TokenDebits               WriteBatchStats           `json:"token_debits"`
	User                      WriteBatchStats           `json:"user"`
	Channel                   WriteBatchStats           `json:"channel"`
	Log                       WriteBatchStats           `json:"log"`
	LogFallbackItems          int64                     `json:"log_fallback_items"`
	LogFailedItems            int64                     `json:"log_failed_items"`
	LogUncertainItems         int64                     `json:"log_uncertain_items"`
	DashboardPending          int                       `json:"dashboard_pending"`
	DashboardSaved            int64                     `json:"dashboard_saved"`
	DashboardRetried          int64                     `json:"dashboard_retried"`
	DashboardUncertain        int64                     `json:"dashboard_uncertain"`
	SharedPool                bool                      `json:"shared_pool"`
	MainPool                  *WritePoolStats           `json:"main_pool,omitempty"`
	LogPool                   *WritePoolStats           `json:"log_pool,omitempty"`
}

type WritePoolStats struct {
	MaxOpen    int   `json:"max_open"`
	Open       int   `json:"open"`
	InUse      int   `json:"in_use"`
	WaitCount  int64 `json:"wait_count"`
	WaitMicros int64 `json:"wait_us"`
}

func writePoolStats(pool *sql.DB) *WritePoolStats {
	if pool == nil {
		return nil
	}
	stats := pool.Stats()
	return &WritePoolStats{
		MaxOpen:    stats.MaxOpenConnections,
		Open:       stats.OpenConnections,
		InUse:      stats.InUse,
		WaitCount:  stats.WaitCount,
		WaitMicros: stats.WaitDuration.Microseconds(),
	}
}

func GetUsageWriteStats() UsageWriteStats {
	CacheQuotaDataLock.Lock()
	pending := len(CacheQuotaData)
	CacheQuotaDataLock.Unlock()
	var mainPool, logPool *sql.DB
	if DB != nil {
		mainPool, _ = DB.DB()
	}
	if LOG_DB != nil {
		logPool, _ = LOG_DB.DB()
	}
	shared := mainPool != nil && logPool == mainPool
	if shared {
		logPool = nil
	}
	return UsageWriteStats{
		WalletConfirmedAfterError: walletConfirmedAfterError.Load(),
		WalletUncertain:           walletUncertain.Load(),
		WalletHolds:               walletHolds.snapshot(),
		WalletCharges:             walletCharges.snapshot(),
		WalletSettlements:         walletSettlements.snapshot(),
		RefundWorkers:             common.RefundWorkers.Stats(),
		ReminderWorkers:           common.ReminderWorkers.Stats(),
		TokenDeltaWorkers:         common.TokenDeltaWorkers.Stats(),
		UserReserves:              userReserves.snapshot(),
		TokenReserves:             tokenReserves.snapshot(),
		UserDebits:                userDebits.snapshot(),
		TokenDebits:               tokenDebits.snapshot(),
		User:                      userUsageWrites.snapshot(),
		Channel:                   channelUsageWrites.snapshot(),
		Log:                       consumeLogWrites.snapshot(),
		LogFallbackItems:          logFallbackItems.Load(),
		LogFailedItems:            logFailedItems.Load(),
		LogUncertainItems:         logUncertainItems.Load(),
		DashboardPending:          pending,
		DashboardSaved:            dashboardSaved.Load(),
		DashboardRetried:          dashboardRetried.Load(),
		DashboardUncertain:        dashboardUncertain.Load(),
		SharedPool:                shared,
		MainPool:                  writePoolStats(mainPool),
		LogPool:                   writePoolStats(logPool),
	}
}

// Keep even out-of-band adjustments from overflowing a merged counter.
// Wallet and token balances never pass through these groups.
func recordUsage(w *synchronousWrites[int], id, quota int, update func(id, quota, count int) error) {
	if quota > math.MaxInt/maxSynchronousBatch || quota < math.MinInt/maxSynchronousBatch {
		update(id, quota, 1)
		return
	}
	w.submit(id, quota, func(id int, deltas []int) error {
		total := 0
		for _, delta := range deltas {
			total += delta
		}
		return update(id, total, len(deltas))
	})
}
