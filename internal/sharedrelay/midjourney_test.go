package sharedrelay

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMidjourneyRelayReceiptAndOwnership(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		assert.Equal(t, "mj-fixture-key", r.Header.Get("Mj-Api-Secret"))
		assert.Empty(t, r.Header.Get("Authorization"))
		assert.Equal(t, "/mj/submit/imagine", r.URL.RequestURI())
		if n == 1 {
			_, _ = io.WriteString(w, `{"code":22,"result":"private-id","properties":{"numberOfQueues":1}}`)
		} else {
			w.WriteHeader(502)
		}
	}))
	t.Cleanup(provider.Close)
	t.Setenv("RELAY_DISABLED_CHANNELS_FILE", "")
	t.Setenv("RELAY_UPSTREAM_CHANNEL_8", fmt.Sprintf(`{"type":2,"base_url":%q,"key":"mj-fixture-key"}`, provider.URL))
	snapshot := &publication.Snapshot{Target: domain.Relay, Version: 5, ExpiresAt: time.Now().Add(time.Hour).Unix(), Channels: []publication.Channel{
		{ID: 8, Type: constant.ChannelTypeMidjourney, Models: "mj_imagine", CredentialRef: "CHANNEL_8", BaseURL: provider.URL},
	}}
	dir := t.TempDir()
	start := func() *fixture {
		j, err := openJournal(dir)
		require.NoError(t, err)
		f := &fixture{t: t, peer: domain.Retail, mux: http.NewServeMux(), s: &server{current: func() (*publication.Snapshot, error) { return snapshot, nil }, journal: j, now: time.Now, client: provider.Client(), plans: map[attemptKey]Plan{}, planned: map[siteKey]int{}, running: map[siteKey]int{}}}
		f.s.register(f.mux)
		return f
	}
	f := start()
	op := service.MJOperation{SiteID: 2, TaskID: uuid.NewString(), RequestID: uuid.NewString(), ChannelID: 8, Version: 5, Model: "mj_imagine",
		Path: "/mj/submit/imagine", Deadline: time.Now().Add(time.Minute).Unix(), Body: common.RawMessage(`{"prompt":"private-prompt"}`)}
	f.peer = domain.Enterprise
	assert.Equal(t, 403, f.invoke(service.MJPath, op).Code)
	f.peer = domain.Retail
	for _, path := range []string{"https://example.org", "/mj/submit/../imagine", "/mj/submit/imagine?x=1", "/mj/submit/blend"} {
		bad := op
		bad.Path = path
		assert.Equal(t, 400, f.invoke(service.MJPath, bad).Code)
	}
	plan := func() {
		op.PlanID = ""
		res := f.invoke(service.MJPath, op)
		require.Equal(t, 200, res.Code)
		var prepared service.MJReply
		require.NoError(t, common.DecodeStrictJSON(res.Body, &prepared))
		require.Len(t, prepared.PlanID, 36)
		op.PlanID = prepared.PlanID
	}
	plan()
	changed := op
	changed.Body = common.RawMessage(`{"prompt":"changed"}`)
	assert.Equal(t, 409, f.invoke(service.MJPath, changed).Code)
	require.Zero(t, calls.Load())
	response := f.invoke(service.MJPath, op)
	require.Equal(t, 200, response.Code)
	var reply service.MJReply
	require.NoError(t, common.DecodeStrictJSON(response.Body, &reply))
	require.NotNil(t, reply.Receipt)
	require.True(t, reply.Receipt.Accepted)
	require.Equal(t, "private-id", reply.Receipt.UpstreamID)
	raw, err := os.ReadFile(f.s.journal.path(domain.Retail, op.TaskID))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "private-prompt")
	assert.NotContains(t, string(raw), "mj-fixture-key")
	f = start()
	assert.Equal(t, 409, f.invoke(service.MJPath, op).Code)
	lookup := op
	lookup.Body = nil
	lookup.Path = "receipt"
	require.Equal(t, 200, f.invoke(service.MJPath, lookup).Code)
	lookup.SiteID++
	assert.Equal(t, 404, f.invoke(service.MJPath, lookup).Code)
	lookup.SiteID--
	lookup.Path = "ack"
	require.Equal(t, 200, f.invoke(service.MJPath, lookup).Code)
	require.Equal(t, 200, f.invoke(service.MJPath, lookup).Code)
	read := op
	read.Body, read.Path, read.UpstreamID, read.KeySlot, read.ProviderBinding = nil, "poll", reply.Receipt.UpstreamID, &reply.Receipt.KeySlot, reply.Receipt.ProviderBinding
	_, _, _, err = f.s.mjChannel(read)
	require.NoError(t, err)
	read.UpstreamID = "unrelated"
	require.Equal(t, 403, f.invoke(service.MJPath, read).Code)
	op.TaskID = uuid.NewString()
	plan()
	assert.Equal(t, 502, f.invoke(service.MJPath, op).Code)
	lookup.Path, lookup.TaskID, lookup.PlanID = "receipt", op.TaskID, op.PlanID
	assert.Equal(t, 409, f.invoke(service.MJPath, lookup).Code)
	assert.Equal(t, 409, f.invoke(service.MJPath, op).Code)
	path := filepath.Join(dir, "disabled.json")
	require.NoError(t, os.WriteFile(path, []byte("[8]"), 0600))
	op.TaskID = uuid.NewString()
	plan()
	t.Setenv("RELAY_DISABLED_CHANNELS_FILE", path)
	blocked := f.invoke(service.MJPath, op)
	require.Equal(t, 200, blocked.Code)
	var denied service.MJReply
	require.NoError(t, common.DecodeStrictJSON(blocked.Body, &denied))
	require.NotNil(t, denied.Receipt)
	assert.False(t, denied.Receipt.Accepted)
	assert.EqualValues(t, 2, calls.Load())
}

func TestMidjourneyImageAccessAndActionValidation(t *testing.T) {
	saved, base := common.CryptoSecret, system_setting.ServerAddress
	t.Cleanup(func() { common.CryptoSecret, system_setting.ServerAddress = saved, base })
	common.CryptoSecret, system_setting.ServerAddress = uuid.NewString(), "https://retail.example.org"
	task := model.Midjourney{Id: 1, SiteID: 2, UserId: 3, MjId: uuid.NewString(), ImageUrl: "https://images.example.org/example.png", Posting: model.MJAccepted}
	image, err := url.Parse(service.MJImageURL(&task))
	require.NoError(t, err)
	require.Equal(t, "retail.example.org", image.Hostname())
	access, expiry := image.Query().Get("access"), image.Query().Get("expires")
	require.True(t, service.VerifyMJImage(&task, access, expiry))
	assert.False(t, service.VerifyMJImage(&task, access, "1"))
	assert.False(t, service.VerifyMJImage(&task, strings.Repeat("x", 43), expiry))
	task.UserId++
	assert.False(t, service.VerifyMJImage(&task, access, expiry))
	for _, id := range []string{"MJ", "MJ::JOB", "MJ::JOB::upsample", "MJ::JOB::variation"} {
		assert.NotNil(t, service.CoverPlusActionToNormalAction(&dto.MidjourneyRequest{CustomId: id}))
	}
	for _, content := range []string{"id ", "id v", "id v9", "id u15", " v1"} {
		assert.Nil(t, service.ConvertSimpleChangeParams(content))
	}
	assert.True(t, service.ValidMJPath("/mj/submit/simple-change", []byte(`{"content":"1234 u1"}`), "mj_upscale"))
}
