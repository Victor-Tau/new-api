package sharedrelay

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
)

var ErrNotSent = errors.New("relay execution not sent")

func call(ctx context.Context, path string, body, out any) error {
	raw, err := common.Marshal(body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := mesh.Do(ctx, domain.Relay, path, raw)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent && out == nil {
		return nil
	}
	if resp.StatusCode != http.StatusOK || out == nil {
		return errInvalid
	}
	return common.DecodeStrictJSON(io.LimitReader(resp.Body, 64<<10), out)
}

func RequestPlan(ctx context.Context, c Candidate) (*Plan, error) {
	var plan Plan
	if err := call(ctx, planPath, c, &plan); err != nil {
		return nil, err
	}
	if plan.Candidate != c || len(plan.PlanID) != 36 || plan.ExpiresAt <= time.Now().Unix() {
		return nil, errInvalid
	}
	return &plan, nil
}

func Execute(ctx context.Context, e Execution, send func([]byte)) (*Receipt, error) {
	return ExecuteResponse(ctx, e, func(_ int, _ string, data []byte) { send(data) })
}

func ExecuteResponse(ctx context.Context, e Execution, send func(int, string, []byte)) (*Receipt, error) {
	return ExecuteWithAudit(ctx, e, send, nil)
}

func ExecuteWithAudit(ctx context.Context, e Execution, send func(int, string, []byte), audit func(*PluginAudit)) (*Receipt, error) {
	raw, err := common.Marshal(e)
	if err != nil {
		return nil, ErrNotSent
	}
	var connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }})
	ctx, cancel := context.WithDeadline(ctx, time.Unix(e.Deadline, 0).Add(10*time.Second))
	defer cancel()
	resp, err := mesh.Do(ctx, domain.Relay, executePath, raw)
	if err != nil {
		if !connected.Load() {
			return nil, ErrNotSent
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errInvalid
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(nil, maxResponse*2)
	audited := false
	for scanner.Scan() {
		var reply frame
		if common.Unmarshal(scanner.Bytes(), &reply) != nil {
			return nil, errInvalid
		}
		if reply.Audit != nil {
			if audited || len(reply.Data) > 0 || reply.Receipt != nil || !reply.Audit.Valid() {
				return nil, errInvalid
			}
			if audit != nil {
				audit(reply.Audit)
			}
			audited = true
			continue
		}
		if reply.Receipt != nil && len(reply.Data) == 0 && reply.Receipt.Valid(e.Reference) {
			return reply.Receipt, nil
		}
		if reply.Receipt != nil || len(reply.Data) == 0 || len(reply.Data) > maxResponse || (reply.Status != 0 && (reply.Status < 200 || reply.Status > 299)) {
			return nil, errInvalid
		}
		send(reply.Status, reply.ContentType, reply.Data)
	}
	return nil, io.ErrUnexpectedEOF
}

func Lookup(ctx context.Context, ref Reference) (*Receipt, error) {
	var r Receipt
	if err := call(ctx, receiptPath, ref, &r); err != nil {
		return nil, err
	}
	if !r.Valid(ref) {
		return nil, errInvalid
	}
	return &r, nil
}

func Ack(ctx context.Context, r *Receipt) error {
	return call(ctx, ackPath, r, nil)
}
