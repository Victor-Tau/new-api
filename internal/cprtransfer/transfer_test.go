package cprtransfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Read the shared reference frames independently of the receiver. Re-encode
// the same fields and compare headers, allowing different Zstd bitstreams.
func TestCPRWireVectors(t *testing.T) {
	b, err := os.ReadFile("../../cpr-transfer/tests/vectors.json")
	require.NoError(t, err)
	dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
	require.NoError(t, err)
	defer dec.Close()
	for _, prefix := range []string{"", "zstd."} {
		get := func(k string) string { return gjson.GetBytes(b, prefix+k).String() }
		original := func(name string) []byte {
			if prefix == "" {
				return []byte(get(name))
			}
			var chunks []string
			for _, item := range gjson.GetBytes(b, prefix+name+"_input").Array() {
				chunks = append(chunks, `"`+strings.Repeat(item.Get("text").String(), int(item.Get("repeat").Int()))+`"`)
			}
			return []byte(get("prefix") + strings.Join(chunks, ",") + get("suffix"))
		}
		base := original("first")
		for _, kind := range []string{"full_hex", "delta_hex", "recovery_hex"} {
			if prefix != "" && kind == "recovery_hex" {
				continue
			}
			t.Run(prefix+kind, func(t *testing.T) {
				want := original("next")
				if kind == "full_hex" {
					want = base
				}
				packet, err := hex.DecodeString(get(kind))
				require.NoError(t, err)
				require.GreaterOrEqual(t, len(packet), headerSize)
				value := func(i int) int { return int(binary.BigEndian.Uint32(packet[i:])) }
				literal := packet[headerSize:]
				require.Equal(t, value(112), len(literal))
				if packet[5] == 1 {
					literal, err = dec.DecodeAll(literal, nil)
					require.NoError(t, err)
				}
				var spans []span
				if packet[4] == 1 {
					off, n, pos := value(100), value(104), value(108)
					spans = []span{{off, n, pos}}
					literal = bytes.Join([][]byte{literal[:pos], base[off : off+n], literal[pos:]}, nil)
				}
				require.Equal(t, want, literal)
				tx := transaction{[16]byte(packet[8:]), [16]byte(packet[24:]), digest(packet[40:]), int64(binary.BigEndian.Uint64(packet[88:])), sha256.Sum256(want)}
				f, err := tx.encode(t.Context(), want, false, [16]byte(packet[72:]), spans, packet[6], maxEncoded)
				require.NoError(t, err)
				generated, err := io.ReadAll(f.reader())
				require.NoError(t, err)
				if prefix == "" {
					require.Equal(t, packet, generated)
				} else {
					assert.Equal(t, packet[:112], generated[:112])
					assert.Equal(t, packet[116:148], generated[116:148])
				}
			})
		}
	}
}

func TestCPRPlanningAndLease(t *testing.T) {
	data := bytes.Repeat([]byte{'a'}, 16*block)
	altered := bytes.Clone(data)
	altered[8*block] = 'b'
	scanBody := func(b []byte, moved bool) index {
		x, err := scan(t.Context(), b, moved)
		require.NoError(t, err)
		return x
	}
	x, y := scanBody(data, false), scanBody(altered, false)
	one, n := plan(x, y, len(data), false)
	require.Len(t, one, 1)
	require.Equal(t, 8*block, n)
	spans, n := plan(x, y, len(data), true)
	require.Len(t, spans, 2)
	require.Equal(t, 15*block, n)
	tx := newTransaction(strings.Repeat("a", 32), scope("owner"), altered)
	f, err := tx.encode(t.Context(), altered, false, randomID(), spans, 0, maxEncoded)
	require.NoError(t, err)
	assert.Equal(t, "589824,458752,65536", f.extra)
	img := `"data:image/png;base64,` + strings.Repeat("abcd", 4*block) + `"`
	shifted := []byte("new" + img)
	for _, enabled := range []bool{false, true} {
		matches, _ := plan(scanBody([]byte(img), enabled), scanBody(shifted, enabled), len(shifted), false)
		assert.Equal(t, enabled, len(matches) == 1)
	}
	id := scope("abc", "d")
	assert.NotEqual(t, id, scope("ab", "cd"))
	owner, _ := lease(id, 123)
	require.NotNil(t, owner)
	other, _ := lease(id, 123)
	assert.Nil(t, other)
	x.until = time.Now().Add(time.Minute)
	release(id, owner, x, 100, false)
	owner, old := lease(id, 123)
	require.Equal(t, x.blocks, old.blocks)
	Invalidate(123)
	release(id, owner, y, 200, false)
	owner, old = lease(id, 123)
	require.Empty(t, old.blocks)
	x.until = time.Now().Add(-time.Second)
	release(id, owner, x, 100, false)
	owner, old = lease(id, 123)
	require.Empty(t, old.blocks)
	release(id, owner, index{}, 0, true)
}

func TestCPRBoundaries(t *testing.T) {
	p := &Profile{}
	o := Options{Session: "s", Stream: true, Config: &dto.CPRChannelConfig{SamplePermyriad: 10000}}
	for _, boundary := range []int{32 << 10, 256 << 10, 1 << 20, 4 << 20, 10 << 20, 16 << 20, 20 << 20, 24 << 20} {
		for _, size := range []int{boundary - 1, boundary, boundary + 1} {
			data := bytes.Repeat([]byte{'x'}, size)
			req, err := http.NewRequest("POST", "https://origin.test/v1/responses", bytes.NewReader(data))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			assert.Equal(t, size > 0 && size <= defaultRaw, p.ineligibleReason(req, o) == "")
			if size <= defaultRaw {
				tx := newTransaction(strings.Repeat("f", 32), scope("owner"), data)
				f, err := tx.encode(t.Context(), data, true, [16]byte{}, nil, 0, maxEncoded)
				require.NoError(t, err)
				assert.EqualValues(t, 2, f.head[4])
				assert.Equal(t, size >= 32<<10, f.head[5] == 1)
				assert.LessOrEqual(t, f.size, headerSize+maxEncoded)
			}
		}
	}
	req, err := http.NewRequest("POST", "https://origin.test/v1/responses", strings.NewReader("sample"))
	require.NoError(t, err)
	for _, n := range []int64{5, 7} {
		req.ContentLength = n
		_, err := readSource(t.Context(), req)
		require.Error(t, err)
	}
	req.ContentLength = -1
	assert.NotEmpty(t, p.ineligibleReason(req, o))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req.ContentLength = 6
	_, err = readSource(ctx, req)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestCPRRawLimitAppliesBeforeCompressionForHTTPAndWebSocket(t *testing.T) {
	epoch := strings.Repeat("c", 32)
	opts := Options{Stream: true, Config: &dto.CPRChannelConfig{Mode: "private", PrivateWS: true, SamplePermyriad: 10000}}
	body := bytes.Repeat([]byte{'x'}, (32<<20)+1)
	for _, tc := range []struct {
		name                       string
		sender, receiver, expected int
	}{
		{"smaller sender", 1, 64, 1},
		{"smaller receiver", 64, 1, 1},
		{"raised limit", 32, 32, 32},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &Profile{
				policy:     &TransportSettings{MaxRawMiB: tc.sender, PrivateWS: true},
				caps:       capabilities{Epoch: epoch, Routes: []string{"responses"}, WS: true, MaxRaw: tc.receiver << 20, MaxFrame: (tc.receiver << 20) + headerSize, MaxZstd: maxEncoded},
				checkAfter: time.Now().Add(time.Minute),
			}
			session := p.WSConnection(epoch, true, opts)
			limit := tc.expected << 20
			for _, size := range []int{limit + 1, limit} {
				req, err := http.NewRequest(http.MethodPost, "https://origin.test/v1/responses", bytes.NewReader(body[:size]))
				require.NoError(t, err)
				req.Header.Set("Content-Type", "application/json")
				a, err := p.Prepare(req, opts)
				require.NoError(t, err)
				assert.Equal(t, size <= limit, a.Private())
				a.Close()
				create, packet, err := session.PrepareWS(t.Context(), body[:size])
				if size > limit {
					require.ErrorIs(t, err, ErrWSFrameTooLarge)
					assert.Empty(t, packet)
					continue
				}
				require.NoError(t, err)
				assert.EqualValues(t, size, binary.BigEndian.Uint32(packet[96:]))
				assert.LessOrEqual(t, len(packet), headerSize+maxEncoded)
				create.Finish(true, 0)
			}
		})
	}
}

func TestCPRIdentityAndMiss(t *testing.T) {
	h := http.Header{}
	h.Set("Session-Id", "test")
	s := Session(h)
	require.NotEmpty(t, s)
	h.Add("Session_id", "test")
	require.Empty(t, Session(h))
	assert.False(t, Sample(s, 0))
	assert.True(t, Sample(s, 10000))
	selected := false
	for _, n := range []int{100, 500, 2000, 5000, 10000} {
		now := Sample(s, n)
		if selected {
			assert.True(t, now, "increasing a rollout cannot drop an enrolled session")
		}
		selected = now
		assert.Equal(t, now, Sample(s, n))
	}
	for _, ip := range []string{"203.0.113.7:443", "[::]:443", "origin.test:443", "0.0.0.0:80"} {
		_, err := target("https://origin.test", ip, nil, nil)
		assert.ErrorIs(t, err, ErrProfile)
	}
	base := randomID()
	h = http.Header{}
	h.Set("X-CPRT-Result", "miss_not_sent")
	h.Set("X-CPRT-Base", hex.EncodeToString(base[:]))
	h.Set("Cache-Control", "no-store")
	resp := &http.Response{StatusCode: 409, Header: h, Body: http.NoBody}
	require.True(t, trustedMiss(resp, base))
	for _, key := range []string{"X-CPRT-Result", "X-CPRT-Base", "X-CPRT-Snapshot", "X-CPRT-Code", "Cache-Control"} {
		resp.Header = h.Clone()
		resp.Header.Add(key, "bad")
		assert.False(t, trustedMiss(resp, base))
	}
	resp.Header = h
	resp.Body = io.NopCloser(strings.NewReader("not empty"))
	assert.False(t, trustedMiss(resp, base))
}

func TestCPRObserveNoRetention(t *testing.T) {
	req, err := http.NewRequest("POST", "https://origin.test/v1/responses", strings.NewReader(`{"model":"demo","input":"`+strings.Repeat("x", 1<<20)+`"}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	p := &Profile{config: config{AllowCache: true}}
	o := Options{Channel: 99, Session: "stable", Identity: []string{"user", "token", "group", "key"}, Stream: true, Config: &dto.CPRChannelConfig{Mode: "observe", SamplePermyriad: 10000}}
	defer Invalidate(o.Channel)
	for _, tc := range []struct{ allowed, success, hit bool }{{false, true, false}, {true, false, false}, {true, true, false}, {true, true, true}} {
		o.Config.CacheRequests = tc.allowed
		a, err := p.Prepare(req, o)
		require.NoError(t, err)
		assert.False(t, a.Private())
		assert.Equal(t, tc.hit, a.hit)
		assert.Equal(t, tc.allowed, a.writer != nil)
		a.Finish(tc.success, 0)
		a.Close()
	}
	for i := range o.Identity {
		old := o.Identity[i]
		o.Identity[i] = "changed"
		a, err := p.Prepare(req, o)
		require.NoError(t, err)
		assert.False(t, a.hit)
		a.Finish(true, 0)
		a.Close()
		o.Identity[i] = old
	}
}

func TestCPRPrivateFailClosed(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Empty(t, r.Header.Get("Authorization"))
		assert.Equal(t, 2, r.ProtoMajor)
		http.Redirect(w, r, "https://unapproved.invalid/", 307)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	for _, tc := range []struct {
		name     string
		pool     *x509.CertPool
		arrivals int32
	}{
		{"wrong.test", roots, 0}, {"example.com", x509.NewCertPool(), 0}, {"example.com", roots, 1},
	} {
		raw := "https://" + tc.name
		endpoint, err := target(raw, server.Listener.Addr().String(), tc.pool, nil)
		require.NoError(t, err)
		_, err = endpoint.dial(t.Context(), "tcp", "another.test:443")
		require.ErrorIs(t, err, ErrProfile)
		p := &Profile{config: config{Transfer: raw}, private: endpoint.client(true)}
		require.ErrorIs(t, p.Health(t.Context()), ErrProtocol)
		_, _, _, err = p.WebSocket(t.Context(), true, true)
		require.ErrorIs(t, err, ErrProtocol)
		o := Options{Stream: true, Session: "session", Config: &dto.CPRChannelConfig{Mode: "private", OnUnavailable: "direct_mesh", SamplePermyriad: 10000}}
		req, err := http.NewRequest("POST", "https://origin.test/v1/responses", strings.NewReader(strings.Repeat("a", 1<<20)))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		_, err = p.Prepare(req, o)
		require.ErrorIs(t, err, ErrProtocol)
		assert.Equal(t, tc.arrivals, calls.Load())
		p.private.CloseIdleConnections()
	}
}

type cancelAfterBlock struct {
	io.Reader
	cancel context.CancelFunc
}

func (r cancelAfterBlock) Read(b []byte) (int, error) {
	n, err := r.Reader.Read(b)
	r.cancel()
	return n, err
}

func TestCPRAdmissionCancellation(t *testing.T) {
	req, err := http.NewRequest("POST", "https://origin.test/v1/responses", bytes.NewReader(bytes.Repeat([]byte("x"), 10<<20)))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	p := &Profile{config: config{AllowCache: true}, caps: capabilities{Epoch: strings.Repeat("b", 32), Routes: []string{"responses"}, MaxRaw: defaultRaw, Cache: true}, checkAfter: time.Now().Add(time.Minute)}
	o := Options{Channel: 81, Session: "only", Stream: true, Config: &dto.CPRChannelConfig{Mode: "private", CacheRequests: true, SamplePermyriad: 10000}}
	defer Invalidate(o.Channel)
	a, err := p.Prepare(req, o)
	require.NoError(t, err)
	defer a.Close()
	require.NotNil(t, a.writer)
	concurrent, err := p.Prepare(req, o)
	require.NoError(t, err)
	defer concurrent.Close()
	require.True(t, concurrent.Private())
	require.Nil(t, concurrent.writer)
	_, err = p.Prepare(req, o)
	assert.ErrorIs(t, err, ErrBusy)
	// The full channel configuration is part of the cache scope. Keep the
	// original policy intact for the concurrent requests below.
	bypass, cfg := o, *o.Config
	cfg.OnUnavailable = "direct_mesh"
	bypass.Config = &cfg
	fallback, err := p.Prepare(req, bypass)
	require.NoError(t, err)
	defer fallback.Close()
	require.False(t, fallback.Private())
	if fallback.TryDirectEncoder(t.Context()) {
		EndEncoder()
		t.Fatal("fallback unexpectedly obtained a third upload slot")
	}
	concurrent.Close()
	// While a 10 MiB upload still owns the first slot, stop reading a 20 MiB
	// request in the second slot. The next request must be admitted immediately.
	partialCtx, stop := context.WithCancel(t.Context())
	defer stop()
	partial := req.WithContext(partialCtx)
	partial.ContentLength = 20 << 20
	partial.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(cancelAfterBlock{bytes.NewReader(make([]byte, block)), stop}), nil
	}
	_, err = p.Prepare(partial, o)
	require.ErrorIs(t, err, context.Canceled)
	next, err := p.Prepare(req, o)
	require.NoError(t, err)
	defer next.Close()
	require.True(t, next.Private())
	require.Nil(t, next.writer)
	next.Close()
	a.Close()
	a.Finish(false, 0)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = p.Prepare(req.WithContext(ctx), o)
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, buffers.slots)
	assert.Empty(t, jobs.slots)
}

// Exhaust the application's temporary-file allowance, never the host
// filesystem. A reader failure must not turn into an origin request or
// surrender the original cursor to a failed encoding attempt.
func TestCPRStorageQuota(t *testing.T) {
	old := common.GetDiskCacheConfig()
	t.Cleanup(func() { common.SetDiskCacheConfig(old) })
	common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: true, ThresholdMB: 0, MaxSizeMB: 1, Path: t.TempDir()})
	before := common.GetDiskCacheStats()
	raw := bytes.Repeat([]byte("x"), 1<<20)
	storage, err := common.CreateBodyStorage(raw)
	require.NoError(t, err)
	defer storage.Close()
	require.True(t, storage.IsDisk())
	require.False(t, common.IsDiskCacheAvailable(1))
	p := &Profile{config: config{AllowCache: true}, caps: capabilities{Epoch: strings.Repeat("e", 32), Routes: []string{"responses"}, MaxRaw: defaultRaw}, checkAfter: time.Now().Add(time.Minute)}
	opts := Options{Stream: true, Session: "quota", Config: &dto.CPRChannelConfig{Mode: "private", SamplePermyriad: 10000, OnUnavailable: "direct_mesh"}}
	body := common.NewReplayableBodyReader(storage)
	req, err := http.NewRequest("POST", "https://origin.test/v1/responses", body)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.ContentLength = body.Size()
	req.GetBody = func() (io.ReadCloser, error) { return nil, syscall.ENOSPC }
	attempt, err := p.Prepare(req, opts)
	require.Nil(t, attempt)
	require.ErrorIs(t, err, syscall.ENOSPC)
	require.Empty(t, buffers.slots)
	require.Empty(t, jobs.slots)
	req.GetBody = body.NewReader
	a, err := p.Prepare(req, opts)
	require.NoError(t, err)
	require.True(t, a.Private())
	assert.Equal(t, raw, a.rawBody)
	a.Close()
	head := make([]byte, 8)
	_, err = io.ReadFull(req.Body, head)
	require.NoError(t, err)
	assert.Equal(t, raw[:8], head)
	require.NoError(t, req.Body.Close())
	require.NoError(t, storage.Close())
	after := common.GetDiskCacheStats()
	assert.Equal(t, before.ActiveDiskFiles, after.ActiveDiskFiles)
	assert.Equal(t, before.ActiveMemoryBuffers, after.ActiveMemoryBuffers)
	assert.Equal(t, before.CurrentDiskUsageBytes, after.CurrentDiskUsageBytes)
	files, err := os.ReadDir(common.GetDiskCacheDir())
	require.NoError(t, err)
	assert.Empty(t, files)
}

func TestCPRPrivateCompressionBudget(t *testing.T) {
	// Even after removing base64 redundancy this image exceeds the negotiated
	// 16 MiB ceiling. Send the original bytes once, with no truncated prefix.
	image := make([]byte, 17<<20)
	_, err := rand.NewChaCha8([32]byte{11, 9}).Read(image)
	require.NoError(t, err)
	prefix := []byte(`{"input":"data:image/png;base64,`)
	small := base64.StdEncoding.AppendEncode(prefix, image[:6<<20])
	small = append(small, '"', '}')
	first := newTransaction(strings.Repeat("a", 32), scope("test"), small)
	encoded, err := first.encode(t.Context(), small, true, [16]byte{}, nil, 0, maxEncoded)
	require.NoError(t, err)
	require.EqualValues(t, 1, encoded.head[5])
	require.Less(t, encoded.size, len(small)*9/10)
	dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
	require.NoError(t, err)
	defer dec.Close()
	restored, err := dec.DecodeAll(encoded.data[0], nil)
	require.NoError(t, err)
	require.True(t, bytes.Equal(small, restored))
	body := base64.StdEncoding.AppendEncode(prefix, image)
	body = append(body, '"', '}')
	require.Less(t, len(body), defaultRaw)
	tx := newTransaction(strings.Repeat("a", 32), scope("test"), body)
	f, err := tx.encode(t.Context(), body, true, [16]byte{}, nil, 0, maxEncoded)
	require.NoError(t, err)
	require.Zero(t, f.head[5])
	require.Equal(t, headerSize+len(body), f.size)
	require.Len(t, f.data, 1)
	assert.True(t, bytes.Equal(body, f.data[0]))
	assert.Equal(t, tx.hash, sha256.Sum256(f.data[0]))
}

func TestCPRWSFrameRejectedBeforeEncoding(t *testing.T) {
	epoch := strings.Repeat("c", 32)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := WSFrame(ctx, epoch, []byte("cancelled"))
	require.ErrorIs(t, err, context.Canceled)
	_, err = WSFrame(t.Context(), epoch, make([]byte, defaultRaw+1))
	require.ErrorIs(t, err, ErrWSFrameTooLarge)
}

func TestCPRSmallHTTPNoSessionUsesPrivateIdentity(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "https://origin.test/v1/responses", strings.NewReader(`{"model":"demo","stream":true,"input":"hi"}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	p := &Profile{config: config{AllowCache: true}, caps: capabilities{Epoch: strings.Repeat("f", 32), Routes: []string{"responses"}, MaxRaw: defaultRaw, Cache: true}, checkAfter: time.Now().Add(time.Minute)}
	o := Options{Channel: 921, Stream: true, Config: &dto.CPRChannelConfig{Mode: "private", SamplePermyriad: 10000, CacheRequests: true}}
	require.True(t, TryEncoder())
	defer EndEncoder()
	a, err := p.Prepare(req, o)
	require.NoError(t, err)
	defer a.Close()
	require.True(t, a.Private())
	assert.Nil(t, a.writer)
	assert.Equal(t, "no_session", a.FallbackReason)
	f, err := a.tx.encode(t.Context(), a.rawBody, true, [16]byte{}, nil, 0, maxEncoded)
	require.NoError(t, err)
	assert.Zero(t, f.head[5])
	assert.EqualValues(t, 2, f.head[4])
	assert.Equal(t, "cpr-http", a.upload(f, "cpr-http", time.Now()).Protocol)
}

func TestCPRWSReusesShiftedImagesAndToolOutput(t *testing.T) {
	ctx := t.Context()
	epoch := strings.Repeat("b", 32)
	p := &Profile{config: config{AllowCache: true}, caps: capabilities{Epoch: epoch, MaxRaw: defaultRaw, TTL: 60000, Cache: true, WS: true, WSDelta: true, Multi: true, MovedImages: true, MaxZstd: maxEncoded}}
	opts := Options{Channel: 922, Config: &dto.CPRChannelConfig{Mode: "private", PrivateWS: true, MultiCopy: true, MovedImages: true, CacheRequests: true}}
	defer Invalidate(opts.Channel)
	session := p.WSConnection(epoch, true, opts)
	dataURI := "data:image/jpeg;base64," + strings.Repeat("YQ==", 300)
	result := strings.Repeat("result", 150)
	first := []byte(`{"type":"response.create","model":"x","input":[{"type":"input_image","image_url":"` + dataURI + `","detail":"low"},{"type":"function_call_output","call_id":"a","output":"` + result + `"}]}`)
	second := []byte(`{"type":"response.create","model":"x","input":[{"type":"function_call_output","call_id":"b","output":"` + result + `"},{"type":"input_image","image_url":"` + dataURI + `","detail":"high"}]}`)
	create, full, err := session.PrepareWS(ctx, first)
	require.NoError(t, err)
	require.Zero(t, full[4])
	require.Equal(t, "cpr-full", create.Upload.Encoding)
	assert.Equal(t, "no_snapshot", create.Upload.FallbackReason)
	ack := make([]byte, 40)
	copy(ack, "CPA1")
	copy(ack[4:], full[24:40])
	copy(ack[20:], bytes.Repeat([]byte{1}, 16))
	binary.BigEndian.PutUint32(ack[36:], 60000)
	_, err = create.Receipt(ctx, ack)
	require.NoError(t, err)
	_, err = create.Receipt(ctx, ack)
	require.ErrorIs(t, err, ErrProtocol)
	create.Finish(true, 0)
	create, delta, err := session.PrepareWS(ctx, second)
	require.NoError(t, err)
	require.EqualValues(t, 1, delta[4])
	require.Positive(t, delta[7])
	require.Equal(t, ack[20:36], delta[72:88])
	assert.Equal(t, "cpr-ws", create.Upload.Protocol)
	assert.Equal(t, "cpr-delta", create.Upload.Encoding)
	assert.EqualValues(t, len(second), *create.Upload.OriginalBytes)
	assert.EqualValues(t, len(delta), *create.Upload.EncodedBytes)
	assert.GreaterOrEqual(t, *create.Upload.ReusedBytes, int64(len(dataURI)+len(result)))
	assert.NotContains(t, string(delta), dataURI)
	assert.NotContains(t, string(delta), result)
	assert.Less(t, len(delta), len(second)/2)
	_, err = create.Receipt(ctx, ack)
	require.ErrorIs(t, err, ErrProtocol)
	create.Finish(false, 0)

	other := p.WSConnection(epoch, true, opts)
	w, packet, err := other.PrepareWS(ctx, second)
	require.NoError(t, err)
	assert.Zero(t, packet[4])
	assert.NotEqual(t, full[40:72], packet[40:72])
	w.Finish(false, 0)
	Invalidate(opts.Channel)
	w, packet, err = session.PrepareWS(ctx, second)
	require.NoError(t, err)
	assert.Zero(t, packet[4])
	w.Finish(false, 0)

	p.caps.WSDelta = false
	legacy := p.WSConnection(epoch, true, opts)
	w, packet, err = legacy.PrepareWS(ctx, first)
	require.NoError(t, err)
	assert.EqualValues(t, 2, packet[4])
	assert.Nil(t, w.writer)
	w.Finish(true, 0)
}

func TestCPRWSShortAppendAndMovedImagePolicy(t *testing.T) {
	planTurns := func(first, second string, moved bool) int64 {
		x, err := scanWS(t.Context(), []byte(first), moved)
		require.NoError(t, err)
		y, err := scanWS(t.Context(), []byte(second), moved)
		require.NoError(t, err)
		_, n := selectCopies(x, y, 16, true)
		return int64(n)
	}
	history := strings.Repeat("hello ", 32)
	assert.Positive(t, planTurns(`{"input":"`+history+`"}`, `{"input":"`+history+`next"}`, false))
	image := "data:image/png;base64," + strings.Repeat("abcd", 100)
	before := `{"input":[{"type":"input_image","image_url":"` + image + `"}]}`
	after := `{"input":[{"role":"user","content":"new"},{"type":"input_image","image_url":"` + image + `"}]}`
	assert.Zero(t, planTurns(before, after, false))
	assert.GreaterOrEqual(t, planTurns(before, after, true), int64(len(image)))
}

func TestCPRAlphaSearchOnlyUsesNegotiatedIdentityRoute(t *testing.T) {
	p := &Profile{config: config{AllowCache: true}, caps: capabilities{Epoch: strings.Repeat("e", 32), Routes: []string{"responses"}, MaxRaw: defaultRaw, MaxZstd: maxEncoded, Cache: true}, checkAfter: time.Now().Add(time.Minute)}
	o := Options{Session: "test", Config: &dto.CPRChannelConfig{Mode: "private", CacheRequests: true, SamplePermyriad: 10000}}
	raw := `{"query":"` + strings.Repeat("search", 8192) + `"}`
	prepare := func(path string) *Attempt {
		req, err := http.NewRequest(http.MethodPost, "https://origin.test"+path, strings.NewReader(raw))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		a, err := p.Prepare(req, o)
		require.NoError(t, err)
		t.Cleanup(a.Close)
		return a
	}
	old := prepare(alphaSearchPath)
	assert.False(t, old.Private())
	assert.Equal(t, "capability_unavailable", old.FallbackReason)
	p.caps.Routes = append(p.caps.Routes, "alpha/search")
	for _, path := range []string{"/v1/alpha/search?extra=1", "/v1/alpha/%73earch", "/custom/search"} {
		assert.False(t, prepare(path).Private())
	}
	o.Manual = true
	custom := prepare("/custom/responses")
	assert.False(t, custom.Private())
	assert.Equal(t, "unsupported_request", custom.FallbackReason)
	o.Manual = false
	require.True(t, TryEncoder())
	defer EndEncoder()
	a := prepare(alphaSearchPath)
	require.True(t, a.Private())
	require.Nil(t, a.writer)
	f, err := a.tx.encode(t.Context(), a.rawBody, a.writer == nil, a.old.base, a.spans, 0, a.caps.MaxZstd)
	require.NoError(t, err)
	assert.EqualValues(t, 2, f.head[4])
	assert.Zero(t, f.head[5])
	assert.Equal(t, raw, string(f.data[0]))
}

func TestCPRStatefulHTTPKeepsPrivateTransportWithoutRetention(t *testing.T) {
	p := &Profile{config: config{AllowCache: true}, caps: capabilities{Epoch: strings.Repeat("a", 32), Routes: []string{"responses"}, MaxRaw: defaultRaw, Cache: true}, checkAfter: time.Now().Add(time.Minute)}
	o := Options{Session: "session", Config: &dto.CPRChannelConfig{Mode: "private", SamplePermyriad: 10000, CacheRequests: true, SyncResponses: true}}
	for _, body := range []string{`{"model":"m","input":"hi","previous_response_id":"r"}`, `{"model":"m","background":true}`} {
		req, err := http.NewRequest(http.MethodPost, "https://origin.test/v1/responses", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		a, err := p.Prepare(req, o)
		require.NoError(t, err)
		assert.True(t, a.Private())
		assert.Equal(t, body, string(a.rawBody))
		assert.Nil(t, a.writer)
		a.Close()
	}
}

func TestCPRLocalCapacityIsAttributedToTheContendedResource(t *testing.T) {
	p := &Profile{caps: capabilities{Epoch: strings.Repeat("a", 32), Routes: []string{"responses"}, MaxRaw: defaultRaw, MaxZstd: maxEncoded}, checkAfter: time.Now().Add(time.Minute)}
	o := Options{Stream: true, Config: &dto.CPRChannelConfig{Mode: "private", SamplePermyriad: 10000, OnUnavailable: "direct_mesh"}}
	request := func(n int) *http.Request {
		r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://origin.test/v1/responses", strings.NewReader(strings.Repeat("x", n)))
		require.NoError(t, err)
		r.Header.Set("Content-Type", "application/json")
		t.Cleanup(func() { r.Body.Close() })
		return r
	}
	require.True(t, TryEncoder())
	defer EndEncoder()
	small := request(minCompress - 1)
	large := request(minCompress)
	first, err := p.Prepare(small, o)
	require.NoError(t, err)
	defer first.Close()
	require.True(t, first.Private())
	fallback, err := p.Prepare(large, o)
	require.NoError(t, err)
	require.False(t, fallback.Private())
	assert.Equal(t, "encoder_busy", fallback.FallbackReason)
	fallback.Close()
	second, err := p.Prepare(small, o)
	require.NoError(t, err)
	defer second.Close()
	require.True(t, second.Private())
	for _, r := range []*http.Request{small, large} {
		fallback, err := p.Prepare(r, o)
		require.NoError(t, err)
		require.False(t, fallback.Private())
		assert.Equal(t, "upload_buffer_busy", fallback.FallbackReason)
		fallback.Close()
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	_, err = p.Prepare(small.WithContext(ctx), o)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	o.Manual = true
	_, err = p.Prepare(small, o)
	require.ErrorIs(t, err, ErrBusy)
}

func TestCPRWSRequiresUnambiguousPrivateCapacityResponse(t *testing.T) {
	before := wsCapacityMetrics()
	epoch := strings.Repeat("a", 32)
	h := make(http.Header)
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", "0")
	h.Set("X-Cprt-Result", "rejected")
	h.Set("X-Cprt-Code", "ws_session_busy")
	r := http.Response{StatusCode: 503, ProtoMajor: 1, ProtoMinor: 1, Header: h, Body: http.NoBody}
	assert.False(t, WSBusyResponse(epoch, nil))
	assert.False(t, WSBusyResponse("", &r))
	for _, key := range []string{"X-Cprt-Result", "X-Cprt-Code", "Cache-Control", "Content-Length"} {
		invalid := r
		invalid.Header = h.Clone()
		invalid.Header.Del(key)
		assert.False(t, WSBusyResponse(epoch, &invalid), key)
		invalid.Header = h.Clone()
		invalid.Header.Add(key, h.Get(key))
		assert.False(t, WSBusyResponse(epoch, &invalid), key)
	}
	for _, alter := range []func(*http.Response){
		func(r *http.Response) { r.StatusCode = 401 },
		func(r *http.Response) { r.ProtoMinor = 0 },
		func(r *http.Response) { r.ContentLength = 1 },
		func(r *http.Response) { r.TransferEncoding = []string{"chunked"} },
		func(r *http.Response) { r.Header.Set("X-Cprt-Tx", "untrusted") },
		func(r *http.Response) { r.Header.Set("X-Cprt-Result", "origin") },
		func(r *http.Response) { r.Header.Set("X-Cprt-Code", "remote_upload_busy") },
	} {
		invalid := r
		invalid.Header = h.Clone()
		alter(&invalid)
		assert.False(t, WSBusyResponse(epoch, &invalid))
	}
	assert.True(t, WSBusyResponse(epoch, &r))
	RecordWSFallback(true)
	RecordWSFallback(false)
	after := wsCapacityMetrics()
	for _, key := range []string{"ws_busy", "ws_fallback_connected", "ws_fallback_failed"} {
		assert.Equal(t, before[key]+1, after[key], key)
	}
}

func TestCPRPrivateWaitsForBriefHeaderContention(t *testing.T) {
	// In a virtual clock, 33 ms after the third admission starts, the
	// transport releases the first request. Both body sizes stay private.
	synctest.Test(t, func(t *testing.T) {
		old := buffers.slots
		buffers.slots = make(chan struct{}, cap(old))
		defer func() { buffers.slots = old }()
		p := &Profile{caps: capabilities{Epoch: strings.Repeat("d", 32), Routes: []string{"responses"}, MaxRaw: defaultRaw, MaxZstd: maxEncoded}, checkAfter: time.Now().Add(time.Minute)}
		opts := Options{Stream: true, Config: &dto.CPRChannelConfig{Mode: "private", SamplePermyriad: 10000, OnUnavailable: "direct_mesh"}}
		prepare := func(size int) *Attempt {
			r, err := http.NewRequest(http.MethodPost, "https://origin.test/v1/responses", strings.NewReader(strings.Repeat("a", size)))
			require.NoError(t, err)
			defer r.Body.Close()
			r.Header.Set("Content-Type", "application/json")
			a, err := p.Prepare(r, opts)
			require.NoError(t, err)
			require.True(t, a.Private())
			return a
		}
		for _, size := range []int{1024, 289937} {
			first, second := prepare(1024), prepare(1024)
			start := time.Now()
			time.AfterFunc(33*time.Millisecond, first.Close)
			next := prepare(size)
			assert.Equal(t, 33*time.Millisecond, time.Since(start))
			assert.Equal(t, size >= minCompress, next.prepared.head[5] == 1)
			next.Close()
			second.Close()
			require.Empty(t, buffers.slots)
			require.Empty(t, jobs.slots)
		}
	})
}

func TestCPRUploadLeaseSurvivesEarlyResponse(t *testing.T) {
	a := &Attempt{}
	require.True(t, a.TryDirectEncoder(t.Context()))
	EndEncoder()
	req, err := http.NewRequest(http.MethodPost, "https://origin.test", strings.NewReader("still writing"))
	require.NoError(t, err)
	a.TrackBody(req)
	a.Close()
	a.Close()
	require.Equal(t, 1, buffers.snapshot()["current"])
	got, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	assert.Equal(t, "still writing", string(got))
	require.NoError(t, req.Body.Close())
	require.NoError(t, req.Body.Close())
	assert.Zero(t, buffers.snapshot()["current"])
	assert.Empty(t, buffers.slots)
}

func TestCPRPrivateCapacityRejectDoesNotReplayOrTrip(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, err := io.Copy(io.Discard, r.Body)
		assert.NoError(t, err)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Length", "0")
		w.Header().Set("X-Cprt-Result", "rejected")
		w.Header().Set("X-Cprt-Code", "remote_upload_busy")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	p := &Profile{config: config{Transfer: server.URL}, private: server.Client(), caps: capabilities{Epoch: strings.Repeat("e", 32), Routes: []string{"responses"}, MaxRaw: defaultRaw, MaxFrame: defaultRaw + headerSize}, checkAfter: time.Now().Add(time.Minute)}
	o := Options{Stream: true, Config: &dto.CPRChannelConfig{Mode: "private", SamplePermyriad: 10000, OnUnavailable: "direct_mesh"}}
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://origin.test/v1/responses", strings.NewReader("{}"))
	require.NoError(t, err)
	r.Header.Set("Content-Type", "application/json")
	a, err := p.Prepare(r, o)
	require.NoError(t, err)
	before := remoteUploadRejected.Load()
	timing := &common.RelayTiming{}
	_, err = a.Send(r, timing)
	a.Close()
	require.ErrorIs(t, err, ErrRemoteUploadBusy)
	assert.Nil(t, p.lastErr)
	assert.EqualValues(t, 1, calls.Load())
	assert.Equal(t, before+1, remoteUploadRejected.Load())
	_, stages := timing.Snapshot()
	require.Len(t, stages.Attempts, 1)
	assert.Equal(t, 503, stages.Attempts[0].Status)
	require.NotNil(t, stages.Attempts[0].Upload)
	assert.Equal(t, "remote_upload_busy", stages.Attempts[0].Upload.FallbackReason)
	assert.Equal(t, "remote_upload", stages.Attempts[0].Upload.Resource)
}

func TestCPRRejectAmbiguousCapacitySignals(t *testing.T) {
	h := make(http.Header)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Cprt-Result", "rejected")
	h.Set("X-Cprt-Code", "remote_upload_busy")
	for _, key := range []string{"X-Cprt-Tx", "X-Cprt-Result", "X-Cprt-Code", "Cache-Control"} {
		r := &http.Response{StatusCode: 503, ProtoMajor: 2, Header: h.Clone(), Body: http.NoBody}
		r.Header.Add(key, "origin")
		assert.False(t, remoteUploadBusy(r))
	}
	r := &http.Response{StatusCode: 503, ProtoMajor: 2, Header: h, Body: io.NopCloser(strings.NewReader("error"))}
	assert.False(t, remoteUploadBusy(r))
	r.Body = http.NoBody
	r.Trailer = h
	assert.False(t, remoteUploadBusy(r))
	r.Trailer = nil
	h.Set("X-Cprt-Code", "busy")
	assert.False(t, remoteUploadBusy(r))
	h.Set("X-Cprt-Code", "remote_upload_busy")
	h.Set("X-Cprt-Result", "origin")
	assert.False(t, remoteUploadBusy(r))
}

func TestCPRRefillFallsBackToFullIdentityWhenEncoderRemainsOccupied(t *testing.T) {
	require.True(t, TryEncoder())
	defer EndEncoder()
	data := bytes.Repeat([]byte("input"), minCompress)
	a := &Attempt{caps: capabilities{MaxZstd: maxEncoded}, rawBody: data, tx: newTransaction(strings.Repeat("d", 32), scope("refill"), data)}
	f, err := a.refillFrame(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 0, f.head[5])
	require.EqualValues(t, 1, f.head[6])
	assert.Equal(t, data, bytes.Join(f.data, nil))
	assert.Equal(t, "encoder", a.resource)
	assert.Equal(t, 1, jobs.snapshot()["current"])
}
