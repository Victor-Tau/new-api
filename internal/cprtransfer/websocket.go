package cprtransfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
)

var ErrWSFrameTooLarge = errors.New("CPR WebSocket create exceeds the transfer limit")

// Every authenticated connection has a distinct random namespace. Its request
// worker checks the pinned channel and credential generation before each turn.
type WSConnection struct {
	profile             *Profile
	caps                capabilities
	channel             int
	namespace           [16]byte
	cache, multi, moved bool
	noCacheReason       string
	DirectReason        string
}

func (p *Profile) WSConnection(epoch string, selected bool, o Options) *WSConnection {
	allow := p.CacheAllowed()
	p.mu.Lock()
	defer p.mu.Unlock()
	c := &WSConnection{profile: p, channel: o.Channel, namespace: randomID(), caps: p.caps}
	cfg := o.Config
	switch {
	case cfg.Mode != "private":
	case !cfg.PrivateWS:
		c.DirectReason = "ws_disabled"
	case !selected:
		c.DirectReason = "not_sampled"
	case epoch == "":
		c.DirectReason = "capability_unavailable"
		if errors.Is(p.lastErr, ErrOffline) {
			c.DirectReason = "offline"
		}
	default:
		c.noCacheReason = "cache_disabled"
		if !o.Manual && cfg.CacheRequests && allow && c.caps.Cache {
			c.cache = c.caps.WSDelta && c.caps.Epoch == epoch
			if !c.cache {
				c.noCacheReason = "capability_unavailable"
			}
		}
		c.multi = cfg.MultiCopy && c.caps.Multi
		c.moved = cfg.MovedImages && c.caps.MovedImages
	}
	c.caps.Epoch = epoch
	return c
}

// Index literal byte positions only. Never materialize or reserialize a JSON
// item when reconstructing a create. Extra positions cover shifted images and
// tool results even if the containing message or call id has changed.
func scanWS(ctx context.Context, b []byte, moved bool) (index, error) {
	x, err := scan(ctx, b, false)
	if err != nil {
		return index{}, err
	}
	add := func(start, n int) {
		if n >= 16 && len(x.ranges) < 128 && start >= 0 && start <= len(b)-n {
			x.ranges = append(x.ranges, hashedRange{sha256.Sum256(b[start : start+n]), start, n})
		}
	}
	input := ojson.GetBytesNoCopy(b, "input")
	if !input.Exists() {
		return x, nil
	}
	// In addition to 64 KiB blocks, index short common prefixes. These
	// capture the history of small appending conversations.
	for n := 16; n < block && n < len(input.Raw); n *= 2 {
		add(input.Index, n)
	}
	if moved {
		x.addImages(b, 16)
	}
	if input.IsArray() {
		input.ForEach(func(_, item ojson.Result) bool {
			if ctx.Err() != nil || len(x.ranges) >= 128 {
				return false
			}
			if !moved && strings.Contains(item.Raw, "data:image/") {
				return true
			}
			add(item.Index, len(item.Raw))
			switch item.Get("type").Str {
			case "function_call_output", "custom_tool_call_output", "computer_call_output", "tool_result":
				for _, field := range []string{"output", "content"} {
					result := item.Get(field)
					add(result.Index, len(result.Raw))
				}
			}
			return true
		})
	}
	return x, ctx.Err()
}

type WSCreate struct {
	*Attempt
	Upload *common.UpstreamUpload
	acked  bool
}

// PrepareWS acquires the same bounded writer lease as HTTP. Only a digest
// index survives a completed turn. The raw create is held until ACK solely
// when an authenticated MISS could still need a single FULL.
func (c *WSConnection) PrepareWS(ctx context.Context, b []byte) (*WSCreate, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if !validID(c.caps.Epoch) || len(b) == 0 {
		return nil, nil, ErrProtocol
	}
	if len(b) > maxRaw || c.caps.MaxRaw > 0 && len(b) > c.caps.MaxRaw {
		return nil, nil, ErrWSFrameTooLarge
	}
	started := time.Now()
	if len(b) >= minCompress {
		select {
		case jobs <- struct{}{}:
			defer EndEncoder()
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(wsEncoderWait):
			return nil, nil, ErrBusy
		}
	}
	a := &Attempt{
		Pending: &Pending{sample: sample{id: c.channel, raw: int64(len(b)), eligible: true, private: true}},
		profile: c.profile, caps: c.caps,
	}
	if c.cache {
		x, err := scanWS(ctx, b, c.moved)
		if err != nil {
			return nil, nil, err
		}
		a.key = scope("ws", string(c.namespace[:]), ojson.GetBytesNoCopy(b, "model").Str)
		a.writer, a.old = lease(a.key, c.channel)
		if a.writer != nil {
			a.session = a.key
			a.next = x
			// Fixed-size history and shifted pieces compete for four slots.
			copies, total := selectCopies(a.old, x, 16, c.multi)
			a.spans, a.reusable, a.hit = copies, int64(total), total > 0
		}
		a.recordPlan()
	} else {
		a.FallbackReason = c.noCacheReason
	}
	if a.writer == nil {
		random := randomID()
		a.key = scope(string(random[:]))
	}
	a.tx = newTransaction(c.caps.Epoch, a.key, b)
	w := &WSCreate{Attempt: a}
	frame, err := w.packet(ctx, b, 0, started)
	if err != nil {
		release(a.key, a.writer, index{}, 0, false)
		return nil, nil, err
	}
	if a.hit {
		a.rawBody = b
	}
	return w, frame, nil
}

func (w *WSCreate) packet(ctx context.Context, b []byte, exchange byte, started time.Time) ([]byte, error) {
	f, err := w.tx.encode(ctx, b, w.writer == nil, w.old.base, w.spans, exchange, w.caps.MaxZstd)
	if err != nil {
		return nil, err
	}
	// In WS only, byte 7 is the length of the HTTP X-CPRT-Copies table
	// carried between the header and the literal payload.
	if f.extra != "" {
		f.head[7] = byte(len(f.extra))
		f.data = append([][]byte{[]byte(f.extra)}, f.data...)
		f.size += len(f.extra)
	}
	if f.size > maxRaw+headerSize || w.caps.MaxFrame > 0 && f.size > w.caps.MaxFrame {
		return nil, ErrWSFrameTooLarge
	}
	out := make([]byte, f.size)
	if _, err = io.ReadFull(f.reader(), out); err != nil {
		return nil, err
	}
	w.wire += int64(f.size)
	w.Upload = w.upload(f, "cpr-ws", started)
	w.Upload.EncodedBytes = common.GetPointer(w.wire)
	return out, nil
}

// Pongs terminate at the private hop. Native CPR messages, including binary
// messages and error events, can never trigger recovery.
func (w *WSCreate) Receipt(ctx context.Context, p []byte) ([]byte, error) {
	if w == nil || w.writer == nil || w.acked || len(p) != 40 || !bytes.Equal(p[4:20], w.tx.tx[:]) {
		return nil, ErrProtocol
	}
	id := [16]byte(p[20:36])
	ttl := int(binary.BigEndian.Uint32(p[36:]))
	switch string(p[:4]) {
	case "CPA1":
		if ttl > min(w.caps.TTL, 60000) || (id == [16]byte{}) != (ttl == 0) {
			return nil, ErrProtocol
		}
		w.rawBody = nil
		w.acked = true
		if ttl > 0 {
			w.next.base = id
			w.next.until = time.Now().Add(time.Duration(ttl-min(ttl/4, 2000)) * time.Millisecond)
		}
		return nil, nil
	case "CPM1":
		if !w.hit || w.refill || id != w.old.base || ttl != 0 || time.Now().UnixMilli() >= w.tx.expires || !w.mayRefill() {
			return nil, ErrProtocol
		}
		started := time.Now()
		if len(w.rawBody) >= minCompress {
			select {
			case jobs <- struct{}{}:
				defer EndEncoder()
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wsEncoderWait):
				return nil, ErrBusy
			}
		}
		w.refill, w.hit, w.spans = true, false, nil
		w.reusable, w.FallbackReason = 0, "cache_miss"
		packet, err := w.packet(ctx, w.rawBody, 1, started)
		w.rawBody = nil
		return packet, err
	default:
		return nil, ErrProtocol
	}
}

func WSFrame(ctx context.Context, epoch string, b []byte) ([]byte, error) {
	c := &WSConnection{caps: capabilities{Epoch: epoch, MaxZstd: maxEncoded}}
	_, packet, err := c.PrepareWS(ctx, b)
	return packet, err
}
