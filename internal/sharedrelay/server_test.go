package sharedrelay

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/internal/meshtest"
	"github.com/QuantumNous/new-api/internal/publication"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fixture struct {
	t         *testing.T
	s         *server
	mux       *http.ServeMux
	snapshot  *publication.Snapshot
	candidate Candidate
	body      []byte
	calls     atomic.Int32
	peer      string
}

func setup(t *testing.T, stream bool, answer string) *fixture {
	t.Helper()
	t.Setenv("RELAY_DISABLED_CHANNELS_FILE", "")
	f := &fixture{t: t, peer: domain.Enterprise}
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		assert.Equal(t, "Bearer upstream-secret", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("Cookie"))
		assert.Equal(t, "/v1/chat/completions", r.URL.RequestURI())
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Contains(t, string(body), `"model":"private"`)
		assert.NotContains(t, string(body), "sensitive")
		assert.Equal(t, stream, bytes.Contains(body, []byte(`"include_usage":true`)))
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(upstream.Close)
	t.Setenv("RELAY_UPSTREAM_CHANNEL_8", fmt.Sprintf(`{"base_url":%q,"key":"upstream-secret"}`, upstream.URL))
	f.snapshot = &publication.Snapshot{Target: domain.Relay, Version: 4, ExpiresAt: time.Now().Add(time.Hour).Unix(), Channels: []publication.Channel{
		{ID: 8, Type: constant.ChannelTypeOpenAI, Models: "public", ModelMapping: `{"public":"private"}`, CredentialRef: "CHANNEL_8", BaseURL: upstream.URL},
	}}
	j, err := openJournal(t.TempDir())
	require.NoError(t, err)
	f.s = &server{
		journal: j, current: func() (*publication.Snapshot, error) { return f.snapshot, nil }, now: time.Now,
		client: upstream.Client(),
	}
	f.mux = http.NewServeMux()
	f.s.register(f.mux)
	f.body, err = EncodeChat(dto.GeneralOpenAIRequest{Model: "public", Stream: &stream, Messages: []dto.Message{{Role: "user", Content: "private-prompt"}},
		User: common.RawMessage(`"sensitive"`), Metadata: common.RawMessage(`{"cookie":"sensitive"}`)})
	require.NoError(t, err)
	f.candidate = Candidate{Domain: domain.Enterprise, SiteID: 3, RequestID: common.NewRequestId(), AttemptID: uuid.NewString(),
		Model: "public", PolicyVersion: 4, ChannelID: 8, Stream: stream, Digest: Digest(f.body)}
	return f
}

func (f *fixture) invoke(path string, body any) *httptest.ResponseRecorder {
	data, err := common.Marshal(body)
	if e, ok := body.(Execution); ok {
		data, err = encodeHeader(e)
		data = append(data, e.Body...)
	}
	if err != nil {
		panic(err)
	}
	return meshtest.Call(f.t, f.mux, f.peer, domain.Relay, path, data)
}

func (f *fixture) authorize(t *testing.T) Execution {
	t.Helper()
	resp := f.invoke(planPath, f.candidate)
	require.Equal(t, http.StatusOK, resp.Code)
	var p Plan
	require.NoError(t, common.DecodeStrictJSON(resp.Body, &p))
	require.Equal(t, f.candidate, p.Candidate)
	require.Zero(t, f.calls.Load())
	return Execution{Reference: Reference{Domain: p.Domain, RequestID: p.RequestID, AttemptID: p.AttemptID, SiteID: p.SiteID, PlanID: p.PlanID,
		SettlementID: uuid.NewString()}, Deadline: time.Now().Add(time.Minute).Unix(), Body: f.body}
}

const reply = `{"choices":[{"message":{"content":"private-answer"}}],"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10,"cost":"opaque"}}`

func TestPlanBoundToSiteAndExactBodyAndExecuteOnceAfterRestart(t *testing.T) {
	f := setup(t, false, reply)
	f.peer = domain.Platform
	assert.Equal(t, http.StatusForbidden, f.invoke(planPath, f.candidate).Code)
	f.peer = domain.Retail
	assert.Equal(t, http.StatusForbidden, f.invoke(planPath, f.candidate).Code)
	f.peer = domain.Enterprise
	for _, change := range []func(*Candidate){
		func(c *Candidate) { c.Model = "private" },
		func(c *Candidate) { c.ChannelID = 9 },
		func(c *Candidate) { c.PolicyVersion-- },
	} {
		c := f.candidate
		change(&c)
		assert.Equal(t, http.StatusForbidden, f.invoke(planPath, c).Code)
	}
	exec := f.authorize(t)
	for _, change := range []func(*Execution){
		func(e *Execution) { e.SiteID++ },
		func(e *Execution) { e.Body = []byte(`{"model":"private"}`) },
		func(e *Execution) { e.RequestID = "unexpected" },
	} {
		e := exec
		change(&e)
		assert.Equal(t, http.StatusConflict, f.invoke(executePath, e).Code)
	}
	assert.Zero(t, f.calls.Load())
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			w := f.invoke(executePath, exec)
			assert.Contains(t, []int{http.StatusOK, http.StatusConflict}, w.Code)
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, f.calls.Load())
	record, err := os.ReadFile(f.s.journal.path(f.peer, exec.AttemptID))
	require.NoError(t, err)
	for _, secret := range []string{"upstream-secret", "private-prompt", "private-answer", "opaque", "sensitive"} {
		assert.NotContains(t, string(record), secret)
	}
	// Restart with an empty plan cache. Only the durable receipt survives.
	f.s.admission = newAdmission()
	retry := f.invoke(executePath, exec)
	require.Equal(t, http.StatusOK, retry.Code)
	var got frame
	got.Receipt, err = readFrames(retry.Body, exec.Reference, func(_ int, _ string, b []byte) { got.Data = append(got.Data, b...) })
	require.NoError(t, err)
	require.NotNil(t, got.Receipt)
	require.Equal(t, Completed, got.Receipt.Status)
	assert.Equal(t, 10, got.Receipt.Usage.Total)
	assert.Empty(t, got.Data)
	conflict := exec
	conflict.SettlementID = uuid.NewString()
	assert.Equal(t, http.StatusConflict, f.invoke(executePath, conflict).Code)
	assert.EqualValues(t, 1, f.calls.Load())
	f.peer = domain.Retail
	assert.Equal(t, http.StatusForbidden, f.invoke(executePath, exec).Code)
	assert.Equal(t, http.StatusNotFound, f.invoke(receiptPath, exec.Reference).Code)
	f.peer = domain.Enterprise
	r := f.invoke(receiptPath, exec.Reference)
	require.Equal(t, http.StatusOK, r.Code)
	var receipt Receipt
	require.NoError(t, common.DecodeStrictJSON(r.Body, &receipt))
	require.Equal(t, *got.Receipt, receipt)
	receipt.Status = Unknown
	receipt.Usage = nil
	assert.Equal(t, http.StatusConflict, f.invoke(ackPath, receipt).Code)
	require.NoError(t, f.s.journal.prune(time.Now().Add(48*time.Hour)))
	assert.Equal(t, http.StatusOK, f.invoke(receiptPath, exec.Reference).Code)
	for range 2 {
		assert.Equal(t, http.StatusNoContent, f.invoke(ackPath, got.Receipt).Code)
	}
	require.NoError(t, f.s.journal.prune(time.Now().Add(48*time.Hour)))
	assert.Equal(t, http.StatusNotFound, f.invoke(receiptPath, exec.Reference).Code)
}

func TestExecutionRechecksPolicyAndLocalCredentialScope(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*fixture)
	}{
		{"changed", func(f *fixture) { f.snapshot.Version++ }},
		{"revoked", func(f *fixture) { f.snapshot.Channels = nil }},
		{"expired", func(f *fixture) { f.s.now = func() time.Time { return time.Now().Add(31 * time.Second) } }},
		{"destination", func(f *fixture) { f.snapshot.Channels[0].BaseURL = "https://example.invalid" }},
		{"key", func(f *fixture) { f.snapshot.Channels[0].CredentialRef = "CHANNEL_9" }},
		{"retired credential", func(f *fixture) {
			f.t.Setenv("RELAY_UPSTREAM_CHANNEL_8", fmt.Sprintf(`{"base_url":%q,"key":%q}`, f.snapshot.Channels[0].BaseURL, `{"type":"plugin_credential"}`))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, false, reply)
			e := f.authorize(t)
			tc.change(f)
			w := f.invoke(executePath, e)
			require.Equal(t, http.StatusOK, w.Code)
			var got frame
			var err error
			got.Receipt, err = readFrames(w.Body, e.Reference, nil)
			require.NoError(t, err)
			require.NotNil(t, got.Receipt)
			assert.Equal(t, Declined, got.Receipt.Status)
			assert.Zero(t, f.calls.Load())
		})
	}
}

func TestEmergencyDisableOverridesPlansAndRollback(t *testing.T) {
	f := setup(t, false, reply)
	path := filepath.Join(t.TempDir(), "disabled.json")
	t.Setenv("RELAY_DISABLED_CHANNELS_FILE", path)
	assert.Equal(t, http.StatusForbidden, f.invoke(planPath, f.candidate).Code)
	for _, invalid := range []string{"null", "[0]", "[9] trailing", "[", strings.Repeat(" ", 64<<10) + "[]"} {
		require.NoError(t, os.WriteFile(path, []byte(invalid), 0600))
		assert.Equal(t, http.StatusForbidden, f.invoke(planPath, f.candidate).Code)
	}
	require.NoError(t, os.WriteFile(path, []byte("[9]"), 0600))
	e := f.authorize(t)
	require.NoError(t, os.WriteFile(path, []byte("[8,9]"), 0600))
	var got frame
	var err error
	got.Receipt, err = readFrames(f.invoke(executePath, e).Body, e.Reference, nil)
	require.NoError(t, err)
	require.NotNil(t, got.Receipt)
	assert.Equal(t, Declined, got.Receipt.Status)
	f.snapshot.Version++
	f.candidate.PolicyVersion = f.snapshot.Version
	f.candidate.AttemptID = uuid.NewString()
	assert.Equal(t, http.StatusForbidden, f.invoke(planPath, f.candidate).Code)
	require.NoError(t, os.WriteFile(path, []byte("[]"), 0600))
	f.authorize(t)
	assert.Zero(t, f.calls.Load())
}

func TestStreamNeedsTerminalAndUnambiguousUsage(t *testing.T) {
	start := "data: {\"choices\":[{\"delta\":{\"content\":\"part\"}}]}\n\n"
	usage := "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":3,\"total_tokens\":10}}\n\n"
	done := "data: [DONE]\n\n"
	for _, tc := range []struct{ name, body, status string }{
		{"complete", start + usage + done, Completed},
		{"aborted", start, Unknown},
		{"missing usage", start + done, Unknown},
		{"no end", start + usage, Unknown},
		{"duplicate usage", start + usage + usage + done, Unknown},
		{"negative", start + strings.Replace(usage, ":3", ":-3", 1) + done, Unknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, true, tc.body)
			e := f.authorize(t)
			w := f.invoke(executePath, e)
			require.Equal(t, http.StatusOK, w.Code)
			var data bytes.Buffer
			last, err := readFrames(w.Body, e.Reference, func(_ int, _ string, b []byte) { data.Write(b) })
			require.NoError(t, err)
			assert.Contains(t, data.String(), "part")
			require.NotNil(t, last)
			assert.Equal(t, tc.status, last.Status)
			assert.Equal(t, http.StatusOK, f.invoke(executePath, e).Code)
			assert.EqualValues(t, 1, f.calls.Load())
		})
	}
}

func TestSlowJournalDoesNotSerializeIndependentAttempts(t *testing.T) {
	f := setup(t, false, reply)
	first := f.authorize(t)
	f.candidate.AttemptID = uuid.NewString()
	second := f.authorize(t)
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	f.s.beforeCommit = func(record *entry) error {
		if record.Result.AttemptID == first.AttemptID {
			close(entered)
			<-release
			return os.ErrPermission
		}
		return nil
	}
	done := make(chan int, 1)
	go func() { done <- f.invoke(executePath, first).Code }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first attempt did not reach admission")
	}
	require.Zero(t, f.calls.Load())
	other := make(chan int, 1)
	go func() { other <- f.invoke(executePath, second).Code }()
	select {
	case code := <-other:
		require.Equal(t, 200, code)
	case <-time.After(5 * time.Second):
		t.Fatal("unrelated attempt blocked on journal")
	}
	require.EqualValues(t, 1, f.calls.Load())
	resume()
	require.Equal(t, http.StatusServiceUnavailable, <-done)
	require.EqualValues(t, 1, f.calls.Load())
	require.Equal(t, http.StatusNotFound, f.invoke(receiptPath, first.Reference).Code)
}

func TestPendingSyncCountsAgainstConcurrencyAndFailureReleasesSlot(t *testing.T) {
	a := newAdmission()
	now := time.Now().Unix()
	for i := range 34 {
		p := Plan{Candidate: Candidate{Domain: domain.Retail, SiteID: 9, AttemptID: uuid.NewString()}, PlanID: uuid.NewString(), ExpiresAt: now + 30}
		_, code := a.apply("reserve", p, now, 0)
		require.Equal(t, 200, code)
		_, code = a.apply("execute", p, now, now+100)
		if i == 32 {
			require.Equal(t, 429, code)
			a.apply("release", p, 0, 0)
			continue
		}
		require.Equal(t, 200, code)
	}
}

func TestIdleSocketDoesNotBlockHTTPAndActiveTurnSharesCapacity(t *testing.T) {
	f := setup(t, false, reply)
	g := relaychannel.SocketGrant{SiteID: 3, ChannelID: 8, Model: "public", Version: 4, Realtime: true}
	socket := &socketSession{server: f.s, peer: f.peer, grant: g}
	for range 40 {
		_, err := socket.authorize(g.Model)
		require.NoError(t, err)
	}
	now := f.s.now().Unix()
	for range 31 {
		p := Plan{Candidate: f.candidate, PlanID: uuid.NewString(), ExpiresAt: now + 30}
		p.AttemptID = uuid.NewString()
		_, status := f.s.admission.apply("reserve", p, now, 0)
		require.Equal(t, 200, status)
		_, status = f.s.admission.apply("execute", p, now, now+60)
		require.Equal(t, 200, status)
	}
	_, err := socket.check(g.Model, true)
	require.NoError(t, err)
	checkHTTP := func(want int) {
		p := Plan{Candidate: f.candidate, PlanID: uuid.NewString(), ExpiresAt: now + 30}
		p.AttemptID = uuid.NewString()
		_, status := f.s.admission.apply("reserve", p, now, 0)
		require.Equal(t, 200, status)
		_, status = f.s.admission.apply("execute", p, now, now+60)
		require.Equal(t, want, status)
		if status == 200 {
			f.s.release(p.Domain, p.SiteID)
		}
	}
	checkHTTP(429)
	socket.finish(false)
	socket.finish(false)
	checkHTTP(200)
	_, err = socket.check(g.Model, true)
	require.NoError(t, err)
	checkHTTP(429)
	socket.finish(true)
	f.snapshot.ExpiresAt = now
	_, err = socket.check(g.Model, true)
	require.ErrorIs(t, err, errInvalid)
}

func TestRetiredEndpointsAndChannelsCannotDispatch(t *testing.T) {
	f := setup(t, false, reply)
	for _, action := range []string{"plan", "execute", "poll", "content", "receipt"} {
		assert.Equal(t, http.StatusNotFound, f.invoke("/relay/task/"+action, struct{}{}).Code)
	}
	f.candidate.Protocol = "openai"
	for _, kind := range []int{36, 50, 52, 54, 55, 61} {
		f.snapshot.Channels[0].Type = kind
		assert.Error(t, ValidateRoute(f.snapshot.Channels[0]))
		assert.Equal(t, http.StatusForbidden, f.invoke(planPath, f.candidate).Code)
	}
	assert.Zero(t, f.calls.Load())
}

func TestRetiredTaskReceiptIsPreservedForReconciliation(t *testing.T) {
	f := setup(t, false, reply)
	e := f.authorize(t)
	path := f.s.journal.path(f.peer, e.AttemptID)
	// Match the complete HTTP identity. The old binding alone must prevent
	// a replay or acknowledgement through a live protocol.
	header, err := common.Marshal(e)
	require.NoError(t, err)
	receipt := Receipt{Reference: e.Reference, EventID: uuid.NewString(), Status: Unknown}
	raw, err := common.Marshal(map[string]any{
		"fingerprint": Digest(header, []byte(Digest(e.Body))),
		"deadline":    e.Deadline,
		"result":      receipt,
		"task":        map[string]string{"UpstreamTaskID": "prior-id"},
		"acked":       true,
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0600))
	assert.Equal(t, http.StatusNotFound, f.invoke(receiptPath, e.Reference).Code)
	assert.Equal(t, http.StatusConflict, f.invoke(ackPath, receipt).Code)
	assert.Equal(t, http.StatusConflict, f.invoke(executePath, e).Code)
	require.NoError(t, f.s.journal.prune(time.Now().Add(48*time.Hour)))
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, raw, after)
	assert.Zero(t, f.calls.Load())
}

func TestBinaryExecuteWireKeepsNineMiBIntact(t *testing.T) {
	payload := bytes.Repeat([]byte{0, 1, 2, 3, 4, 5, 255, 128}, (9<<20)/8)
	req := Request{Path: "/v1/audio/transcriptions", Header: http.Header{"Content-Type": {"audio/wav"}}}
	meta, err := encodeHeader(req)
	require.NoError(t, err)
	e := Execution{Reference: Reference{Domain: domain.Enterprise, SiteID: 1, RequestID: uuid.NewString(), AttemptID: uuid.NewString(), PlanID: uuid.NewString(), SettlementID: uuid.NewString()}, Deadline: time.Now().Add(time.Minute).Unix()}
	header, err := encodeHeader(e)
	require.NoError(t, err)
	raw := bytes.Join([][]byte{header, meta, payload}, nil)
	require.Equal(t, len(header)+len(meta)+9<<20, len(raw))
	require.Less(t, len(raw)-(9<<20), 512)
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wire := mesh.RelayBytes(r.Context())
		require.EqualValues(t, len(raw), r.ContentLength)
		require.Equal(t, len(raw), len(wire))
		var exec Execution
		route, err := decodeHeader(wire, &exec)
		require.NoError(t, err)
		require.Equal(t, e.Reference, exec.Reference)
		require.Equal(t, Digest(meta, payload), Digest(route))
		var decoded Request
		data, err := decodeHeader(route, &decoded)
		require.NoError(t, err)
		require.Equal(t, req, decoded)
		require.True(t, bytes.Equal(payload, data))
		w.WriteHeader(http.StatusNoContent)
	})
	result := meshtest.Call(t, mux, e.Domain, domain.Relay, executePath, raw)
	require.Equal(t, http.StatusNoContent, result.Code)
	t.Logf("execute bytes=%d body=%d headers=%d", len(raw), len(payload), len(header)+len(meta))
}

func TestLegacyUnconfirmedReceiptCanBeRecoveredAndAcknowledged(t *testing.T) {
	f := setup(t, false, reply)
	ref := Reference{Domain: f.peer, SiteID: 3, RequestID: "old", AttemptID: uuid.NewString(), PlanID: uuid.NewString(), SettlementID: "original"}
	old := fmt.Sprintf(`{"fingerprint":"%s","deadline":1,"result":{"domain":"enterprise","site_id":3,"request_id":"old","attempt_id":%q,"plan_id":%q,"settlement_id":"original","event_id":%q,"status":"completed","usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}}}`, Digest([]byte("previous encoded request")), ref.AttemptID, ref.PlanID, uuid.NewString())
	path := f.s.journal.path(f.peer, ref.AttemptID)
	require.NoError(t, os.WriteFile(path, []byte(old), 0600))
	result := f.invoke(receiptPath, ref)
	require.Equal(t, http.StatusOK, result.Code)
	var receipt Receipt
	require.NoError(t, common.DecodeStrictJSON(result.Body, &receipt))
	require.Equal(t, 10, receipt.Usage.Total)
	require.Equal(t, http.StatusNoContent, f.invoke(ackPath, receipt).Code)
	record, err := f.s.journal.load(f.peer, ref.AttemptID)
	require.NoError(t, err)
	require.True(t, record.Acked)
	require.Zero(t, f.calls.Load())
}

type disconnectedWriter struct {
	http.ResponseWriter
	cancel context.CancelFunc
}

func (w disconnectedWriter) Write([]byte) (int, error) {
	w.cancel()
	return 0, io.ErrClosedPipe
}

func TestClientDisconnectDoesNotAbandonUpstreamReceipt(t *testing.T) {
	const stream = "data: {\"choices\":[{\"delta\":{\"content\":\"part\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":3,\"total_tokens\":10}}\n\ndata: [DONE]\n\n"
	f := setup(t, true, stream)
	e := f.authorize(t)
	header, err := encodeHeader(e)
	require.NoError(t, err)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		f.mux.ServeHTTP(disconnectedWriter{w, cancel}, r.WithContext(ctx))
		require.ErrorIs(t, ctx.Err(), context.Canceled)
	})
	w := meshtest.Call(t, handler, f.peer, domain.Relay, executePath, append(header, e.Body...))
	require.Equal(t, 200, w.Code)
	result := f.invoke(receiptPath, e.Reference)
	require.Equal(t, 200, result.Code)
	var receipt Receipt
	require.NoError(t, common.DecodeStrictJSON(result.Body, &receipt))
	require.Equal(t, Completed, receipt.Status)
	require.Equal(t, 10, receipt.Usage.Total)
	require.EqualValues(t, 1, f.calls.Load())
}

func TestTruncatedOrOversizedRelayFrameNeverSuppliesAReceipt(t *testing.T) {
	ref := Reference{Domain: domain.Retail, AttemptID: uuid.NewString()}
	for _, data := range [][]byte{
		{0, 0, 0, 1, 65},
		{128, 0, 0, 1, '{'},
		{128, 0, 0, 2, '{', '}', 0, 0, 0, 2, 65},
		{128, 255, 255, 255},
		{127, 255, 255, 255},
	} {
		receipt, err := readFrames(bytes.NewReader(data), ref, func(int, string, []byte) { t.Fatal("unexpected frame") })
		require.Error(t, err)
		require.Nil(t, receipt)
	}
}

func TestDispatchRequiresMatchingProtocolAndOriginalBody(t *testing.T) {
	payload := []byte{0, 128, 255, 0, '\n'}
	for _, tc := range []struct{ protocol, path string }{
		{"openai", "/v1/chat/completions"},
		{"openai_responses", "/v1/responses"},
		{"openai_responses_compaction", "/v1/responses/compact"},
		{"openai_alpha_search", "/v1/alpha/search"},
		{"deepseek_tools", "/v1/tools/search"},
		{"claude", "/v1/messages"},
		{"embedding", "/v1/embeddings"},
		{"rerank", "/v1/rerank"},
		{"gemini", "/v1beta/models/X:streamGenerateContent"},
		{"gemini", "/v1/engines/X/embeddings"},
		{"openai_audio", "/v1/audio/transcriptions"},
		{"openai_image", "/v1/images/generations"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			meta, err := encodeHeader(Request{Path: tc.path})
			require.NoError(t, err)
			packet := append(meta, payload...)
			var decoded Request
			body, err := dispatchRequest(tc.protocol, packet, &decoded)
			require.NoError(t, err)
			assert.Equal(t, tc.path, decoded.Path)
			assert.Equal(t, payload, body)
			_, err = dispatchRequest("unknown", packet, &decoded)
			require.Error(t, err)
			_, err = dispatchRequest(tc.protocol, meta, &decoded)
			require.Error(t, err)
		})
	}
}

func TestAdmissionDeadlineBoundsMatchOriginMaximum(t *testing.T) {
	a := newAdmission()
	now := time.Now().Unix()
	for _, tc := range []struct {
		delta  int64
		status int
	}{
		{0, 429}, {1, 200}, {int64(MaxDuration / time.Second), 200}, {int64(MaxDuration/time.Second) + 1, 429},
	} {
		p := Plan{Candidate: Candidate{Domain: domain.Enterprise, SiteID: 7, AttemptID: uuid.NewString()}, PlanID: uuid.NewString(), ExpiresAt: now + 1}
		_, status := a.apply("reserve", p, now, 0)
		require.Equal(t, 200, status)
		_, status = a.apply("execute", p, now, now+tc.delta)
		assert.Equal(t, tc.status, status)
	}
}
