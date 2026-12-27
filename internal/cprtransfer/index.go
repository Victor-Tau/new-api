package cprtransfer

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

var processKey = func() (key [32]byte) { rand.Read(key[:]); return }()

type digest = [32]byte

func scope(fields ...string) digest {
	h := hmac.New(sha256.New, processKey[:])
	for _, f := range fields {
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(f))))
		h.Write([]byte(f))
	}
	return digest(h.Sum(nil))
}

// Only a stable, unambiguous session can opt into sharing across requests.
// Never infer session identity from an address or a common prompt.
func Session(h http.Header) string {
	values := make([]string, 3)
	for i, name := range []string{"Session-Id", "Thread-Id", "Conversation-Id"} {
		v := append(slices.Clone(h.Values(name)), h.Values(strings.ReplaceAll(name, "-", "_"))...)
		if len(v) == 0 {
			continue
		}
		if len(v) != 1 || len(v[0]) > 256 || strings.TrimSpace(v[0]) == "" || strings.ContainsAny(v[0], "\x00\r\n") {
			return ""
		}
		values[i] = v[0]
	}
	if values[0] == "" && values[2] == "" {
		return ""
	}
	return strings.Join(values, "\x00")
}

func Sample(session string, n int) bool {
	if session == "" || n <= 0 {
		return false
	}
	v := scope(session)
	return int(binary.BigEndian.Uint32(v[:])%10000) < n
}

const block = 64 << 10

type imageRange struct {
	hash        digest
	start, size int
}
type index struct {
	anchor int
	blocks []digest
	images []imageRange
	base   [16]byte
	until  time.Time
}

type span struct{ offset, count, start int }

func scan(ctx context.Context, b []byte, moved bool) (index, error) {
	var x index
	prefix := b[:min(len(b), block)]
	for _, field := range []string{`"input":[`, `"messages":[`} {
		if i := bytes.Index(prefix, []byte(field)); i >= 0 {
			x.anchor = i + len(field)
			break
		}
	}
	x.blocks = make([]digest, 0, (len(b)-x.anchor)/block)
	for i := x.anchor; i+block <= len(b); i += block {
		if err := ctx.Err(); err != nil {
			return index{}, err
		}
		x.blocks = append(x.blocks, sha256.Sum256(b[i:i+block]))
	}
	if moved {
		// Hash the exact original encoded string, including its MIME prefix.
		for i := 0; i < len(b) && len(x.images) < 32; {
			start := bytes.Index(b[i:], []byte("data:image/"))
			if start < 0 {
				break
			}
			start += i
			end := bytes.IndexByte(b[start:], '"')
			if end < 0 {
				break
			}
			i = start + end + 1
			if end >= block && bytes.Contains(b[start:start+128], []byte(";base64,")) {
				x.images = append(x.images, imageRange{sha256.Sum256(b[start : i-1]), start, end})
			}
		}
	}
	return x, nil
}

func plan(old, now index, size int, multi bool) ([]span, int) {
	var matches []span
	for i := 0; i < min(len(old.blocks), len(now.blocks)); {
		first := i
		for i < min(len(old.blocks), len(now.blocks)) && old.blocks[i] == now.blocks[i] {
			i++
		}
		if i > first {
			matches = append(matches, span{old.anchor + first*block, (i - first) * block, now.anchor + first*block})
		}
		i++
	}
	for _, a := range now.images {
		for _, b := range old.images {
			if a.hash == b.hash && a.size == b.size {
				matches = append(matches, span{b.start, b.size, a.start})
				break
			}
		}
	}
	slices.SortStableFunc(matches, func(a, b span) int { return b.count - a.count })
	var selected []span
	total := 0
	for _, s := range matches {
		if slices.ContainsFunc(selected, func(v span) bool { return s.start < v.start+v.count && v.start < s.start+s.count }) {
			continue
		}
		selected = append(selected, s)
		total += s.count
		if !multi || len(selected) == 4 {
			break
		}
	}
	if total < 256<<10 || 2*total < size {
		return nil, 0
	}
	slices.SortFunc(selected, func(a, b span) int { return a.start - b.start })
	return selected, total
}

// Bound even concurrent writers. Each entry holds at most two indexes during
// renewal (384 blocks and 32 image ranges per index). A writer never waits for
// another generation's SSE completion.
type entry struct {
	index
	expiry  *time.Timer
	writing bool
	channel int
	size    int
}

var cache = struct {
	sync.Mutex
	entries map[digest]*entry
}{entries: make(map[digest]*entry)}

// Called with cache locked. Stop the old deadline on renewal, eviction
// or revocation rather than accumulating timers for high-turn sessions.
func discard(k digest) {
	if e := cache.entries[k]; e != nil && e.expiry != nil {
		e.expiry.Stop()
	}
	delete(cache.entries, k)
}

func lease(k digest, id int) (*entry, index) {
	cache.Lock()
	defer cache.Unlock()
	now := time.Now()
	var victim digest
	var earliest time.Time
	for key, v := range cache.entries {
		if v.writing {
			continue
		}
		if !now.Before(v.until) {
			discard(key)
			continue
		}
		if earliest.IsZero() || v.until.Before(earliest) {
			victim, earliest = key, v.until
		}
	}
	e := cache.entries[k]
	if e == nil {
		if len(cache.entries) >= 192 {
			if earliest.IsZero() {
				return nil, index{}
			}
			discard(victim)
		}
		e = &entry{channel: id}
		cache.entries[k] = e
	}
	if e.writing {
		return nil, index{}
	}
	e.writing = true
	return e, e.index
}

func Invalidate(channel int) {
	cache.Lock()
	defer cache.Unlock()
	forgetCPRSessions(channel)
	for k, v := range cache.entries {
		if v.channel == channel {
			discard(k)
		}
	}
}

func release(k digest, e *entry, x index, size int, miss bool) {
	if e == nil {
		return
	}
	cache.Lock()
	defer cache.Unlock()
	if cache.entries[k] != e {
		return
	}
	e.writing = false
	if time.Now().Before(x.until) {
		e.index, e.size = x, size
		// Drop idle indexes even if there is no subsequent traffic. A
		// renewed lease has its own deadline and must survive this callback.
		deadline := x.until
		if e.expiry != nil {
			e.expiry.Stop()
		}
		e.expiry = time.AfterFunc(time.Until(deadline), func() {
			cache.Lock()
			defer cache.Unlock()
			if current := cache.entries[k]; current != nil && current.until.Equal(deadline) {
				if current.writing {
					current.index = index{}
					current.size = 0
				} else {
					discard(k)
				}
			}
		})
		// Simulate a bounded receiver in observe mode, oldest expiry first.
		for {
			total := 0
			var victim digest
			var earliest time.Time
			for key, v := range cache.entries {
				total += v.size
				if !v.writing && (earliest.IsZero() || v.until.Before(earliest)) {
					victim, earliest = key, v.until
				}
			}
			if total <= 128<<20 || earliest.IsZero() {
				break
			}
			discard(victim)
		}
	} else if miss || !time.Now().Before(e.until) {
		discard(k)
	}
}
