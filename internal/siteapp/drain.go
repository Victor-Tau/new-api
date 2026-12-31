package siteapp

import (
	"context"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
	"net"
	"net/http"
	"sync"
	"time"
)

type httpConnectionContextKey struct{}

// Shutdown does not wait for hijacked connections. Track handlers until their
// deferred settlements finish, passing the original ResponseWriter through.
type httpAccountingDrain struct {
	rejected    *gin.Engine
	handler     http.Handler
	mu          sync.Mutex
	connections map[net.Conn]int
	done        chan struct{}
}

func (d *httpAccountingDrain) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	conn, _ := r.Context().Value(httpConnectionContextKey{}).(net.Conn)
	d.mu.Lock()
	if d.done != nil {
		d.mu.Unlock()
		middleware.RejectPublicRequest(d.rejected, w, r, http.StatusServiceUnavailable)
		return
	}
	if d.connections == nil {
		d.connections = make(map[net.Conn]int)
	}
	d.connections[conn]++
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.connections[conn]--
		if d.connections[conn] == 0 {
			delete(d.connections, conn)
		}
		if d.done != nil && len(d.connections) == 0 {
			close(d.done)
		}
	}()
	d.handler.ServeHTTP(w, r)
}

func (d *httpAccountingDrain) Drain(ctx context.Context) error {
	d.mu.Lock()
	var connections []net.Conn
	if d.done == nil {
		d.done = make(chan struct{})
		if len(d.connections) == 0 {
			close(d.done)
		}
		for conn := range d.connections {
			if conn != nil {
				connections = append(connections, conn)
			}
		}
	}
	done := d.done
	d.mu.Unlock()
	for _, conn := range connections {
		_ = conn.Close()
	}
	return common.WaitForShutdown(ctx, done)
}

type accountingShutdown struct {
	drainHandlers, stopTasks func(context.Context) error
	waitEmails, waitRefunds  func(context.Context) error
	stopUpdater              context.CancelFunc
	updaterDone              <-chan struct{}
	flush                    func(context.Context) error
}

// A stuck WebSocket must not delay cancellation of the task runner or consume
// the deadline for already submitted work. Always reserve a fresh SQL window.
func shutdownAccounting(s accountingShutdown, producerTimeout, workerTimeout, persistTimeout time.Duration) error {
	producers, cancelProducers := context.WithTimeout(context.Background(), producerTimeout)
	var wg sync.WaitGroup
	var tasksErr, emailsErr, refundsErr, updaterErr, flushErr error
	wg.Go(func() { tasksErr = s.stopTasks(producers) })
	handlersErr := s.drainHandlers(producers)
	wg.Wait()
	cancelProducers()

	workers, cancelWorkers := context.WithTimeout(context.Background(), workerTimeout)
	wg.Go(func() { emailsErr = s.waitEmails(workers) })
	wg.Go(func() { refundsErr = s.waitRefunds(workers) })
	if s.stopUpdater != nil {
		s.stopUpdater()
		updaterErr = common.WaitForShutdown(workers, s.updaterDone)
	}
	wg.Wait()
	cancelWorkers()

	if s.flush != nil {
		persist, cancel := context.WithTimeout(context.Background(), persistTimeout)
		flushErr = s.flush(persist)
		cancel()
	}

	var errs []error
	for _, stage := range []struct {
		name string
		err  error
	}{
		{"HTTP handlers", handlersErr}, {"system tasks", tasksErr},
		{"account emails", emailsErr}, {"billing refunds", refundsErr},
		{"batch updater", updaterErr}, {"batch flush", flushErr},
	} {
		if stage.err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", stage.name, stage.err))
		}
	}
	return errors.Join(errs...)
}
