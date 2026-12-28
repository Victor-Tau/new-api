package cprtransfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

const (
	headerSize    = 148
	maxRaw        = 24 << 20
	maxEncoded    = 16 << 20
	minCompress   = 32 << 10
	wsEncoderWait = 250 * time.Millisecond
)

var ErrWSFrameTooLarge = errors.New("CPR WebSocket create exceeds the transfer limit")

var jobs = make(chan struct{}, 1)
var buffers = make(chan struct{}, 2)

func TryEncoder() bool {
	select {
	case jobs <- struct{}{}:
		return true
	default:
		return false
	}
}
func EndEncoder() { <-jobs }

type transaction struct {
	epoch, tx [16]byte
	key       digest
	expires   int64
	hash      digest
}

func newTransaction(epoch string, k digest, b []byte) transaction {
	id, _ := hex.DecodeString(epoch)
	return transaction{[16]byte(id), randomID(), k, time.Now().Add(time.Minute).UnixMilli(), sha256.Sum256(b)}
}

type frame struct {
	head  [headerSize]byte
	data  [][]byte
	extra string
	size  int
}

func (f *frame) reader() io.Reader {
	parts := []io.Reader{bytes.NewReader(f.head[:])}
	for _, b := range f.data {
		parts = append(parts, bytes.NewReader(b))
	}
	return io.MultiReader(parts...)
}

type bounded struct {
	bytes.Buffer
	limit int
}

func (b *bounded) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, io.ErrShortWrite
	}
	return b.Buffer.Write(p)
}

func compress(ctx context.Context, parts [][]byte, limit int) ([]byte, error) {
	dst := &bounded{limit: limit}
	enc, err := zstd.NewWriter(dst,
		zstd.WithEncoderConcurrency(1), zstd.WithLowerEncoderMem(true),
		zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithWindowSize(1<<20),
		zstd.WithAllLitEntropyCompression(true),
	)
	if err != nil {
		return nil, err
	}
	for _, p := range parts {
		for len(p) > 0 {
			if err := ctx.Err(); err != nil {
				enc.Close()
				return nil, err
			}
			n := min(len(p), block)
			if _, err := enc.Write(p[:n]); err != nil {
				enc.Close()
				return nil, nil
			}
			p = p[n:]
		}
	}
	if err := enc.Close(); err != nil {
		return nil, nil
	}
	return dst.Bytes(), nil
}

func (tx transaction) encode(ctx context.Context, raw []byte, noStore bool, base [16]byte, spans []span, exchange byte, limit int) (*frame, error) {
	f := &frame{}
	h := f.head[:]
	copy(h, "CPR1")
	if noStore {
		h[4] = 2
	}
	h[6] = exchange
	copy(h[8:], tx.epoch[:])
	copy(h[24:], tx.tx[:])
	copy(h[40:], tx.key[:])
	binary.BigEndian.PutUint64(h[88:], uint64(tx.expires))
	put := func(i, v int) { binary.BigEndian.PutUint32(h[i:], uint32(v)) }
	put(96, len(raw))
	cursor, copied := 0, 0
	var extra []string
	for i, s := range spans {
		head := s.start - copied
		if i == 0 {
			h[4] = 1
			copy(h[72:], base[:])
			put(100, s.offset)
			put(104, s.count)
			put(108, head)
		} else {
			extra = append(extra, fmt.Sprintf("%d,%d,%d", s.offset, s.count, head))
		}
		f.data = append(f.data, raw[cursor:s.start])
		cursor = s.start + s.count
		copied += s.count
	}
	f.extra = strings.Join(extra, ";")
	f.data = append(f.data, raw[cursor:])
	wire := len(raw) - copied
	if wire >= minCompress {
		encoded, err := compress(ctx, f.data, min(wire-1, maxEncoded, limit))
		if err != nil {
			return nil, err
		}
		if len(encoded) > 0 {
			h[5] = 1
			wire = len(encoded)
			f.data = [][]byte{encoded}
		}
	}
	put(112, wire)
	f.size = headerSize + wire
	copy(h[116:], tx.hash[:])
	return f, ctx.Err()
}

// WS creates are independent NO_STORE messages, bound to a single authenticated
// connection. They never reuse an HTTP snapshot or change the native event.
func WSFrame(ctx context.Context, epoch string, b []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validID(epoch) || len(b) == 0 {
		return nil, ErrProtocol
	}
	if len(b) > maxRaw {
		return nil, ErrWSFrameTooLarge
	}
	// Small FULL messages always use identity. Only large creates need a
	// compression slot, shared with HTTP and other private connections.
	if len(b) >= minCompress {
		select {
		case jobs <- struct{}{}:
			defer EndEncoder()
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wsEncoderWait):
			return nil, ErrBusy
		}
	}
	id := randomID()
	f, err := newTransaction(epoch, scope(string(id[:])), b).encode(ctx, b, true, [16]byte{}, nil, 0, maxEncoded)
	if err != nil {
		return nil, err
	}
	out := make([]byte, f.size)
	_, err = io.ReadFull(f.reader(), out)
	return out, err
}
