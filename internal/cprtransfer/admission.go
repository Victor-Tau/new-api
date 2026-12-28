package cprtransfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A single wait budget covers both resources before the first exchange.
// Direct compression is optional and never queues behind private uploads.
const httpAdmissionWait = 50 * time.Millisecond

var (
	ErrUploadBufferBusy = fmt.Errorf("upload buffer: %w", ErrBusy)
	ErrEncoderBusy      = fmt.Errorf("encoder: %w", ErrBusy)
	ErrRemoteUploadBusy = errors.New("CPR remote upload capacity exhausted")
	buffers             = admissionPool{slots: make(chan struct{}, 2), busy: ErrUploadBufferBusy}
	jobs                = admissionPool{slots: make(chan struct{}, 1), busy: ErrEncoderBusy}
	// Only the holder of the single encoder slot reads or writes this.
	encoderStart         time.Time
	remoteUploadRejected atomic.Uint64
)

func CapacityReason(err error) string {
	switch {
	case errors.Is(err, ErrUploadBufferBusy):
		return "upload_buffer_busy"
	case errors.Is(err, ErrEncoderBusy):
		return "encoder_busy"
	case errors.Is(err, ErrRemoteUploadBusy):
		return "remote_upload_busy"
	}
	return ""
}

type admissionPool struct {
	slots                         chan struct{}
	busy                          error
	mu                            sync.Mutex
	current, peak                 int
	acquired, rejected, cancelled uint64
	wait, hold                    time.Duration
}

func (p *admissionPool) snapshot() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return map[string]any{
		"limit": cap(p.slots), "current": p.current, "peak": p.peak,
		"acquired": p.acquired, "busy": p.rejected, "cancelled": p.cancelled,
		"wait_us_total": p.wait.Microseconds(), "held_us_total": p.hold.Microseconds(),
	}
}

func (p *admissionPool) acquire(ctx context.Context, wait time.Duration) (time.Time, error) {
	started := time.Now()
	err := ctx.Err()
	if err == nil {
		select {
		case p.slots <- struct{}{}:
		default:
			err = p.busy
			if wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case p.slots <- struct{}{}:
					err = nil
				case <-ctx.Done():
					err = ctx.Err()
				case <-timer.C:
				}
				timer.Stop()
			}
		}
	}
	// Cancellation wins over a simultaneous release or admission timeout.
	if cause := ctx.Err(); cause != nil {
		if err == nil {
			<-p.slots
		}
		err = cause
	}
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.wait += now.Sub(started)
	switch err {
	case nil:
		p.acquired++
		p.current++
		p.peak = max(p.peak, p.current)
	case p.busy:
		p.rejected++
	default:
		p.cancelled++
	}
	return now, err
}

func (p *admissionPool) release(start time.Time) {
	p.mu.Lock()
	p.hold += time.Since(start)
	p.current--
	p.mu.Unlock()
	<-p.slots
}

func acquireEncoder(ctx context.Context, wait time.Duration) error {
	start, err := jobs.acquire(ctx, wait)
	if err == nil {
		encoderStart = start
	}
	return err
}

func TryEncoder() bool {
	return acquireEncoder(context.Background(), 0) == nil
}
func EndEncoder() { jobs.release(encoderStart) }

// An HTTP transport may still be reading a request after returning response
// headers or an error. The attempt and each live reader own separate refs.
type uploadLease struct {
	start time.Time
	refs  atomic.Int32
}

func (l *uploadLease) release() {
	if l.refs.Add(-1) == 0 {
		buffers.release(l.start)
	}
}

type leasedBody struct {
	mu    sync.Mutex
	body  io.ReadCloser
	lease *uploadLease
}

func (b *leasedBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	body := b.body
	if body == nil {
		b.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	// Close may overlap this read and must be able to unblock it.
	b.lease.refs.Add(1)
	b.mu.Unlock()
	defer b.lease.release()
	return body.Read(p)
}

func (b *leasedBody) Close() error {
	b.mu.Lock()
	body := b.body
	b.body = nil
	b.mu.Unlock()
	if body == nil {
		return nil
	}
	defer b.lease.release()
	return body.Close()
}

func (a *Attempt) TrackBody(req *http.Request) {
	if a.lease != nil && req.Body != nil {
		a.lease.refs.Add(1)
		req.Body = &leasedBody{body: req.Body, lease: a.lease}
	}
}

func (a *Attempt) acquire(ctx context.Context, needCPU bool, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	start, err := buffers.acquire(ctx, wait)
	if err == nil {
		a.lease = &uploadLease{start: start}
		a.lease.refs.Store(1)
		if needCPU {
			err = acquireEncoder(ctx, time.Until(deadline))
		}
	}
	if err != nil {
		a.Close()
		a.resource = strings.TrimSuffix(CapacityReason(err), "_busy")
	}
	return err
}

func (a *Attempt) Close() {
	a.rawBody = nil
	a.prepared = nil
	if a.lease != nil {
		a.lease.release()
		a.lease = nil
	}
}

func (a *Attempt) TryDirectEncoder(ctx context.Context) bool {
	// A private resource timeout already exhausted the admission budget.
	if a.resource != "" {
		return false
	}
	if err := a.acquire(ctx, true, 0); err != nil {
		if a.FallbackReason == "" {
			a.FallbackReason = CapacityReason(err)
		}
		return false
	}
	return true
}
