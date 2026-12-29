package cprtransfer

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// ErrBusy means no private exchange started. It says nothing about the
// health of the gateway or the model serving the request.
var ErrBusy = errors.New("CPR local capacity exhausted")

type Options struct {
	Channel        int
	Identity       []string
	Session        string
	Stream, Manual bool
	Config         *dto.CPRChannelConfig
}

type Pending struct {
	sample
	key    digest
	writer *entry
	next   index
}

// Finish runs after the reply plugin and the ordinary response and accounting
// handlers. No reader or request context escapes into the candidate index.
func (p *Pending) Finish(success bool, output float64) {
	p.failed = !success
	p.output = output
	if !success {
		p.next = index{}
	}
	release(p.key, p.writer, p.next, int(p.raw), p.refill)
	p.record()
}

type Attempt struct {
	*Pending
	profile        *Profile
	caps           capabilities
	rawBody        []byte
	tx             transaction
	old            index
	spans          []span
	lease          *uploadLease
	prepared       *frame
	preparedMS     float64
	resource       string
	FallbackReason string
}

func (a *Attempt) Private() bool { return a.rawBody != nil }
func (a *Attempt) DirectUpload(upload *common.UpstreamUpload, n int64) {
	a.wire = n
	a.directReason = a.FallbackReason
	upload.Protocol, upload.FallbackReason, upload.Resource = "direct-http", a.FallbackReason, a.resource
}

const alphaSearchPath = "/v1/alpha/search"

func privateRoute(req *http.Request) bool {
	// Do not normalize a custom route into a private receiver endpoint.
	if req.URL.EscapedPath() != req.URL.Path || req.URL.RawQuery != "" || req.URL.ForceQuery || req.URL.Fragment != "" {
		return false
	}
	switch req.URL.Path {
	case "/v1/responses", "/v1/chat/completions", alphaSearchPath:
		return true
	default:
		return false
	}
}

func (p *Profile) ineligibleReason(req *http.Request, o Options) string {
	if req.Method != http.MethodPost || !privateRoute(req) || req.GetBody == nil || req.ContentLength <= 0 || req.ContentLength > int64(p.maxRawBytes()) {
		return "unsupported_request"
	}
	if !o.Manual {
		if o.Config.SamplePermyriad != 10000 && !Sample(o.Session, o.Config.SamplePermyriad) {
			return "not_sampled"
		}
		if req.URL.Path == "/v1/responses" && !o.Stream && !o.Config.SyncResponses {
			return "route_disabled"
		}
		if req.URL.Path == "/v1/chat/completions" && !(o.Stream && o.Config.ChatSSE || !o.Stream && o.Config.ChatJSON) {
			return "route_disabled"
		}
	}
	for _, name := range []string{"Idempotency-Key", "X-Idempotency-Key", "Content-Encoding", "Digest", "Content-Digest", "Content-MD5", "Signature", "Signature-Input", "Expect", "Trailer"} {
		if len(req.Header.Values(name)) > 0 {
			return "unsupported_request"
		}
	}
	media, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || len(req.Header.Values("Content-Type")) != 1 || !slices.Contains([]string{"application/json", "application/json; charset=utf-8", "application/json;charset=utf-8"}, strings.ToLower(req.Header.Get("Content-Type"))) {
		return "unsupported_request"
	}
	for k, v := range params {
		if k != "charset" || !strings.EqualFold(v, "utf-8") {
			return "unsupported_request"
		}
	}
	count, size := 0, 0
	for k, values := range req.Header {
		for _, v := range values {
			count++
			size += 32 + len(k) + len(v)
		}
	}
	if count > 112 || size >= 30<<10 {
		return "unsupported_request"
	}
	return ""
}

func readSource(ctx context.Context, req *http.Request) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if source, ok := req.Body.(interface{ MemoryBytes() ([]byte, error) }); ok {
		b, err := source.MemoryBytes()
		if err != nil {
			return nil, err
		}
		if b != nil {
			if int64(len(b)) != req.ContentLength {
				return nil, ErrProtocol
			}
			return b, nil
		}
	}
	r, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b := make([]byte, int(req.ContentLength))
	for pos := 0; pos < len(b); pos += block {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(r, b[pos:min(len(b), pos+block)]); err != nil {
			return nil, err
		}
	}
	if n, err := io.ReadFull(r, make([]byte, 1)); n != 0 || err != io.EOF {
		return nil, ErrProtocol
	}
	return b, nil
}

// Prepare never contacts the origin. A fallback decision is possible only
// here, before the first private exchange has started.
func (p *Profile) Prepare(req *http.Request, o Options) (*Attempt, error) {
	cfg := o.Config
	a := &Attempt{Pending: &Pending{sample: sample{id: o.Channel, raw: req.ContentLength}}, profile: p}
	private := cfg.Mode == "private"
	observe := cfg.Mode == "observe"
	search := req.URL.Path == alphaSearchPath
	cacheOK := !search && cfg.CacheRequests && p.CacheAllowed() && !o.Manual && o.Session != ""
	if !private && (!observe || !cacheOK) {
		return a, nil
	}
	if reason := p.ineligibleReason(req, o); reason != "" {
		if private {
			a.FallbackReason = reason
		}
		if private && o.Manual && privateRoute(req) {
			return nil, ErrProtocol
		}
		return a, nil
	}
	ctx := req.Context()
	if private {
		caps, err := p.capabilities(ctx, false)
		if err != nil {
			if errors.Is(err, ErrOffline) && cfg.OnUnavailable == "direct_mesh" && !o.Manual {
				a.FallbackReason = "offline"
				return a, nil
			}
			return nil, err
		}
		if req.ContentLength > int64(caps.MaxRaw) || !slices.Contains(caps.Routes, strings.TrimPrefix(req.URL.Path, "/v1/")) {
			a.FallbackReason = "capability_unavailable"
			if o.Manual && !search {
				return nil, ErrProtocol
			}
			return a, nil
		}
		a.caps = caps
		if search {
			// Alpha Search accepts one raw FULL + NO_STORE even for large JSON.
			a.caps.MaxZstd = 0
		}
		cacheOK = cacheOK && caps.Cache
	}
	needCPU := !search && req.ContentLength >= minCompress
	if err := a.acquire(ctx, needCPU, httpAdmissionWait); err != nil {
		if !errors.Is(err, ErrBusy) {
			return nil, err
		}
		if observe || (cfg.OnUnavailable == "direct_mesh" && !o.Manual) {
			if private {
				a.FallbackReason = CapacityReason(err)
			}
			return a, nil
		}
		return nil, err
	}
	if needCPU {
		defer EndEncoder()
	}
	b, err := readSource(ctx, req)
	if err != nil {
		a.Close()
		return nil, err
	}
	if req.URL.Path == "/v1/responses" && (bytes.Contains(b, []byte(`"previous_response_id"`)) || bytes.Contains(b, []byte(`"background"`)) || bytes.Contains(b, []byte(`\u`))) && (ojson.GetBytesNoCopy(b, "previous_response_id").Exists() || ojson.GetBytesNoCopy(b, "background").Bool()) {
		// Stateful or background requests can still use the private byte
		// transport. Never retain or reuse a snapshot for these requests.
		if !private {
			a.Close()
			return a, nil
		}
		cacheOK = false
	}
	id := randomID()
	a.key = scope(string(id[:]))
	if private && !search && !cacheOK && !o.Manual {
		a.FallbackReason = "cache_disabled"
		if cfg.CacheRequests && p.CacheAllowed() && a.caps.Cache && o.Session == "" {
			a.FallbackReason = "no_session"
		}
	}
	if cacheOK {
		model := ojson.GetBytesNoCopy(b, "model").Str
		x, err := scan(ctx, b, cfg.MovedImages && (observe || a.caps.MovedImages))
		if err != nil {
			a.Close()
			return nil, err
		}
		cfgBytes, _ := common.Marshal(cfg)
		a.key = scope(append(o.Identity, p.Generation, req.URL.Path, model, o.Session, string(cfgBytes), a.caps.Epoch)...)
		a.session = a.key
		a.writer, a.old = lease(a.key, o.Channel)
		if a.writer != nil {
			a.next = x
			copies, total := plan(a.old, x, len(b), cfg.MultiCopy && (observe || a.caps.Multi))
			a.spans, a.reusable, a.hit = copies, int64(total), total > 0
		}
		if private {
			a.recordPlan()
		}
	}
	// Count only admitted business requests after the route, payload and
	// cache policy gates. Manual probes bypass sampling and stay separate.
	a.eligible = !o.Manual
	a.private = private
	if observe {
		ttl := time.Minute
		if p.policy != nil {
			ttl = time.Duration(p.policy.TTLSeconds) * time.Second
		}
		a.next.until = time.Now().Add(ttl)
		a.Close()
	} else {
		a.rawBody = b
		a.tx = newTransaction(a.caps.Epoch, a.key, b)
		// Keep the encoder from planning through actual compression. Never
		// release it between these stages and then queue again during Send.
		start := time.Now()
		a.prepared, err = a.tx.encode(ctx, b, a.writer == nil, a.old.base, a.spans, 0, a.caps.MaxZstd)
		a.preparedMS = float64(time.Since(start).Microseconds()) / 1000
		if err != nil {
			release(a.key, a.writer, index{}, 0, false)
			a.Close()
			return nil, err
		}
	}
	return a, nil
}

func (a *Attempt) recordPlan() {
	switch {
	case a.writer == nil:
		a.FallbackReason = "cache_busy"
	case a.old.base == [16]byte{}:
		a.FallbackReason = "no_snapshot"
	case !a.hit:
		a.FallbackReason = "no_match"
	}
}

func (a *Attempt) upload(f *frame, protocol string, started time.Time) *common.UpstreamUpload {
	encoding := "cpr-full"
	if f.head[4] == 1 {
		encoding = "cpr-delta"
	}
	if f.head[5] == 1 {
		encoding += "-zstd"
	}
	if f.head[6] == 1 {
		encoding += "-refill"
	}
	return &common.UpstreamUpload{
		Encoding: encoding, Protocol: protocol, FallbackReason: a.FallbackReason,
		OriginalBytes: common.GetPointer(a.raw), EncodedBytes: common.GetPointer(int64(f.size)),
		ReusedBytes: common.GetPointer(a.reusable), EncodeMS: common.GetPointer(float64(time.Since(started).Microseconds()) / 1000),
	}
}

func Strip(h http.Header) {
	for k := range h {
		if strings.HasPrefix(strings.ToLower(k), "x-cprt-") {
			delete(h, k)
		}
	}
}

func single(h http.Header, k, want string) bool {
	v := h.Values("X-Cprt-" + k)
	return len(v) == 1 && v[0] == want
}

func (tx transaction) verified(resp *http.Response, n byte) bool {
	h := resp.Header
	return resp.ProtoMajor == 2 && single(h, "Epoch", hex.EncodeToString(tx.epoch[:])) && single(h, "Tx", hex.EncodeToString(tx.tx[:])) && single(h, "Exchange", strconv.Itoa(int(n)))
}

func trustedMiss(resp *http.Response, base [16]byte) bool {
	h := resp.Header
	if resp.StatusCode != 409 || resp.ContentLength != 0 || !single(h, "Result", "miss_not_sent") || !single(h, "Base", hex.EncodeToString(base[:])) ||
		len(h.Values("Cache-Control")) != 1 || h.Get("Cache-Control") != "no-store" {
		return false
	}
	for k := range h {
		if strings.HasPrefix(strings.ToLower(k), "x-cprt-") && !slices.Contains([]string{"X-Cprt-Result", "X-Cprt-Epoch", "X-Cprt-Tx", "X-Cprt-Base", "X-Cprt-Exchange"}, k) {
			return false
		}
	}
	n, err := io.ReadFull(resp.Body, make([]byte, 1))
	return n == 0 && err == io.EOF && len(resp.Trailer) == 0
}

// Capacity is checked before the private receiver reads a frame. It has
// no transaction ID yet. Accept only its exact empty HTTP/2 control reply
// on the pinned private client, and never use it to replay the request.
func remoteUploadBusy(resp *http.Response) bool {
	if !capacityResponse(resp, "remote_upload_busy") || resp.ProtoMajor != 2 {
		return false
	}
	n, err := io.ReadFull(resp.Body, make([]byte, 1))
	return n == 0 && err == io.EOF && len(resp.Trailer) == 0
}

func (a *Attempt) refillFrame(ctx context.Context) (*frame, error) {
	limit := a.caps.MaxZstd
	if limit > 0 && len(a.rawBody) >= minCompress {
		switch err := acquireEncoder(ctx, httpAdmissionWait); {
		case err == nil:
			defer EndEncoder()
		case errors.Is(err, ErrEncoderBusy):
			// A trusted MISS permits a FULL with identity literals. Honor
			// MaxFrame below even if the uncompressed body is too large.
			limit = 0
			a.resource = "encoder"
		default:
			return nil, err
		}
	}
	return a.tx.encode(ctx, a.rawBody, false, a.old.base, nil, 1, limit)
}

func (a *Attempt) exchange(req *http.Request, timing *common.RelayTiming, tx transaction, n byte) (*http.Response, error) {
	ctx := req.Context()
	started := time.Now()
	f := a.prepared
	a.prepared = nil
	if n == 1 {
		var err error
		f, err = a.refillFrame(ctx)
		if err != nil {
			return nil, err
		}
		if !a.mayRefill() {
			return nil, ErrProtocol
		}
	}
	if f == nil {
		return nil, ErrProtocol
	}
	if f.size > a.caps.MaxFrame || time.Now().UnixMilli() >= tx.expires {
		return nil, ErrProtocol
	}
	outer, err := http.NewRequestWithContext(ctx, http.MethodPost, a.profile.Transfer+"/transfer"+req.URL.Path, f.reader())
	if err != nil {
		return nil, err
	}
	outer.Header = req.Header.Clone()
	outer.Header.Del("Content-Length")
	outer.Header.Set("X-CPRT-Origin-Content-Type", outer.Header.Get("Content-Type"))
	outer.Header.Set("Content-Type", "application/vnd.newapi.cpr-transfer.v1")
	outer.Header.Set("Accept-Encoding", "identity")
	if f.extra != "" {
		outer.Header.Set("X-CPRT-Copies", f.extra)
	}
	outer.ContentLength = int64(f.size)
	upload := a.upload(f, "cpr-http", started)
	if n == 0 {
		upload.EncodeMS = common.GetPointer(a.preparedMS)
	} else {
		upload.Resource = a.resource
	}
	a.TrackBody(outer)
	resp, err := timing.DoUpstream(a.profile.private, outer, a.id, upload)
	if err != nil {
		return nil, err
	}
	a.wire += outer.ContentLength
	if !tx.verified(resp, n) {
		defer resp.Body.Close()
		if remoteUploadBusy(resp) {
			remoteUploadRejected.Add(1)
			timing.SetUploadResult(upload, "remote_upload_busy", "remote_upload")
			return nil, ErrRemoteUploadBusy
		}
		return nil, ErrProtocol
	}
	if single(resp.Header, "Result", "miss_not_sent") {
		if n != 0 || len(a.spans) == 0 || !trustedMiss(resp, a.old.base) {
			resp.Body.Close()
			return nil, ErrProtocol
		}
		timing.SetUploadResult(upload, "cache_miss", "")
	}
	return resp, nil
}

// A channel edit can revoke a still active lease while the first exchange
// is in flight. Re-read the profile as well, so a credential rotation or a
// manifest revocation cannot send an extra body on the previous pool.
func (a *Attempt) mayRefill() bool {
	current, err := Resolve(a.profile.name, a.profile.Origin)
	if err != nil || current != a.profile || !current.CacheAllowed() {
		return false
	}
	cache.Lock()
	defer cache.Unlock()
	return a.writer != nil && cache.entries[a.key] == a.writer && a.writer.writing
}

func (a *Attempt) Send(req *http.Request, timing *common.RelayTiming) (*http.Response, error) {
	defer req.Body.Close()
	tx := a.tx
	for n := byte(0); n < 2; n++ {
		resp, err := a.exchange(req, timing, tx, n)
		if err != nil {
			if req.Context().Err() == nil && !errors.Is(err, ErrRemoteUploadBusy) {
				a.profile.trip(ErrProtocol)
			}
			return nil, err
		}
		h := resp.Header
		if !single(h, "Result", "origin") {
			refill := single(h, "Result", "miss_not_sent") && req.Context().Err() == nil && time.Now().UnixMilli() < tx.expires
			resp.Body.Close()
			if !refill || !a.mayRefill() {
				a.profile.trip(ErrProtocol)
				return nil, ErrProtocol
			}
			a.refill, a.hit, a.spans = true, false, nil
			a.reusable, a.FallbackReason = 0, "cache_miss"
			continue
		}
		if len(h.Values("X-CPRT-Base")) > 0 || len(h.Values("X-CPRT-Code")) > 0 {
			resp.Body.Close()
			return nil, ErrProtocol
		}
		if resp.StatusCode == 200 && a.writer != nil && len(h.Values("X-CPRT-Snapshot")) == 1 && len(h.Values("X-CPRT-Ttl-Ms")) == 1 {
			id := h.Get("X-CPRT-Snapshot")
			ttl, err := strconv.Atoi(h.Get("X-CPRT-Ttl-Ms"))
			if validID(id) && err == nil && ttl > 0 && ttl <= min(a.caps.TTL, 60000) {
				v, _ := hex.DecodeString(id)
				a.next.base = [16]byte(v)
				a.next.until = time.Now().Add(time.Duration(ttl-min(ttl/4, 2000)) * time.Millisecond)
			}
		}
		Strip(h)
		resp.Request = req
		return resp, nil
	}
	return nil, ErrProtocol
}
