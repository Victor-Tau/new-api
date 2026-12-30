package sharedrelay

import (
	"bytes"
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
	"github.com/QuantumNous/new-api/internal/meshtest"
	"github.com/QuantumNous/new-api/internal/publication"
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
		client: upstream.Client(), plans: make(map[attemptKey]Plan), planned: make(map[siteKey]int), running: make(map[siteKey]int),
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
	f.s.mu.Lock()
	f.s.plans = make(map[attemptKey]Plan)
	f.s.mu.Unlock()
	retry := f.invoke(executePath, exec)
	require.Equal(t, http.StatusOK, retry.Code)
	var got frame
	require.NoError(t, common.DecodeStrictJSON(retry.Body, &got))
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, false, reply)
			e := f.authorize(t)
			tc.change(f)
			w := f.invoke(executePath, e)
			require.Equal(t, http.StatusOK, w.Code)
			var got frame
			require.NoError(t, common.DecodeStrictJSON(w.Body, &got))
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
	require.NoError(t, common.DecodeStrictJSON(f.invoke(executePath, e).Body, &got))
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
			lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
			require.GreaterOrEqual(t, len(lines), 2)
			var first, last frame
			require.NoError(t, common.UnmarshalJsonStr(lines[0], &first))
			assert.Contains(t, string(first.Data), "part")
			require.NoError(t, common.UnmarshalJsonStr(lines[len(lines)-1], &last))
			require.NotNil(t, last.Receipt)
			assert.Equal(t, tc.status, last.Receipt.Status)
			assert.Equal(t, http.StatusOK, f.invoke(executePath, e).Code)
			assert.EqualValues(t, 1, f.calls.Load())
		})
	}
}
