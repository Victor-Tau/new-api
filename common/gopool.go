package common

import (
	"context"
	"math"
	"sync"
	"sync/atomic"

	"github.com/bytedance/gopkg/util/gopool"
	"golang.org/x/sync/semaphore"
)

var relayGoPool gopool.Pool

func init() {
	relayGoPool = gopool.NewPool("gopool.RelayPool", math.MaxInt32, gopool.NewConfig())
	relayGoPool.SetPanicHandler(func(ctx context.Context, i any) {
		if stopChan, ok := ctx.Value("stop_chan").(chan bool); ok {
			SafeSendBool(stopChan, true)
		}
		SysError(LogText("panic in gopool.RelayPool: %v", i))
	})
}

func RelayCtxGo(ctx context.Context, f func()) {
	relayGoPool.CtxGo(ctx, f)
}

// Billing workers acquire capacity before enqueueing work on the shared
// pool. Backpressure stays on the caller and no financial task is dropped.
// Refunds can schedule token adjustments, so they must use separate slots.
type billingWorkers struct {
	slots   *semaphore.Weighted
	active  atomic.Int64
	delayed atomic.Int64
	mu      sync.Mutex
	pending int
	idle    chan struct{}
}

const billingWorkerLimit = 32

var (
	RefundWorkers     = billingWorkers{slots: semaphore.NewWeighted(billingWorkerLimit)}
	ReminderWorkers   = billingWorkers{slots: semaphore.NewWeighted(billingWorkerLimit)}
	TokenDeltaWorkers = billingWorkers{slots: semaphore.NewWeighted(billingWorkerLimit)}
)

func (w *billingWorkers) Go(task func()) {
	// Include callers waiting for capacity. Shutdown must leave slots free
	// for late submissions from handlers that are still unwinding.
	w.mu.Lock()
	w.pending++
	w.mu.Unlock()
	if !w.slots.TryAcquire(1) {
		w.delayed.Add(1)
		_ = w.slots.Acquire(context.Background(), 1)
	}
	w.active.Add(1)
	gopool.Go(func() {
		defer func() {
			w.active.Add(-1)
			w.slots.Release(1)
			w.mu.Lock()
			w.pending--
			if w.pending == 0 && w.idle != nil {
				close(w.idle)
				w.idle = nil
			}
			w.mu.Unlock()
		}()
		task()
	})
}

type BillingWorkerStats struct {
	Limit   int   `json:"limit"`
	Active  int64 `json:"active"`
	Delayed int64 `json:"delayed"`
}

func (w *billingWorkers) Stats() BillingWorkerStats {
	return BillingWorkerStats{Limit: billingWorkerLimit, Active: w.active.Load(), Delayed: w.delayed.Load()}
}

// WaitForBillingWorkers runs after HTTP shutdown, with producers drained
// before the token cache tasks they may have submitted.
func WaitForBillingWorkers(ctx context.Context) error {
	for _, w := range []*billingWorkers{&RefundWorkers, &ReminderWorkers, &TokenDeltaWorkers} {
		w.mu.Lock()
		if w.pending == 0 {
			w.mu.Unlock()
			continue
		}
		if w.idle == nil {
			w.idle = make(chan struct{})
		}
		idle := w.idle
		w.mu.Unlock()
		if err := WaitForShutdown(ctx, idle); err != nil {
			return err
		}
	}
	return nil
}
