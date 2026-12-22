package common

import (
	"context"
	"math"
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
}

const billingWorkerLimit = 32

var (
	RefundWorkers     = billingWorkers{slots: semaphore.NewWeighted(billingWorkerLimit)}
	ReminderWorkers   = billingWorkers{slots: semaphore.NewWeighted(billingWorkerLimit)}
	TokenDeltaWorkers = billingWorkers{slots: semaphore.NewWeighted(billingWorkerLimit)}
)

func (w *billingWorkers) Go(task func()) {
	if !w.slots.TryAcquire(1) {
		w.delayed.Add(1)
		_ = w.slots.Acquire(context.Background(), 1)
	}
	w.active.Add(1)
	gopool.Go(func() {
		defer func() {
			w.active.Add(-1)
			w.slots.Release(1)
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
		if err := w.slots.Acquire(ctx, billingWorkerLimit); err != nil {
			return err
		}
		w.slots.Release(billingWorkerLimit)
	}
	return nil
}
