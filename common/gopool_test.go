package common

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingWorkerBackpressureAndDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var finished atomic.Int32
		before := RefundWorkers.Stats()
		for range before.Limit {
			RefundWorkers.Go(func() {
				<-release
				TokenDeltaWorkers.Go(func() { finished.Add(1) })
			})
		}
		submitted := make(chan struct{})
		go func() {
			RefundWorkers.Go(func() { finished.Add(1) })
			close(submitted)
		}()
		synctest.Wait()
		assert.EqualValues(t, before.Limit, RefundWorkers.Stats().Active)
		assert.Equal(t, before.Delayed+1, RefundWorkers.Stats().Delayed)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		require.ErrorIs(t, WaitForBillingWorkers(ctx), context.Canceled)
		close(release)
		<-submitted
		require.NoError(t, WaitForBillingWorkers(t.Context()))
		assert.EqualValues(t, before.Limit+1, finished.Load())
		assert.Zero(t, RefundWorkers.Stats().Active)
		assert.Zero(t, TokenDeltaWorkers.Stats().Active)
	})
}
