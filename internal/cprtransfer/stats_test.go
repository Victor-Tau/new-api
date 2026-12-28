package cprtransfer

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCPRObservedBytesCompareTheSameCompletedRequests(t *testing.T) {
	const channel = 901301
	t.Cleanup(func() {
		Invalidate(channel)
		recent.Lock()
		defer recent.Unlock()
		for i, s := range recent.samples {
			if s.id == channel {
				recent.samples[i] = sample{}
			}
		}
	})
	p := &Profile{config: config{AllowCache: true}}
	o := Options{
		Channel: channel, Stream: true, Session: "synthetic-chat",
		Config: &dto.CPRChannelConfig{Mode: "observe", CacheRequests: true, SamplePermyriad: 10000},
	}
	const raw = 1<<20 + 1000
	const start = `{"model":"test","input":"`
	body := append([]byte(start), bytes.Repeat([]byte("x"), raw-len(start)-2)...)
	body = append(body, '"', '}')
	// The relay supplies direct upload lengths after its single encode.
	var late sample
	for _, wire := range []int64{512 << 10, 514 << 10} {
		req, err := http.NewRequest(http.MethodPost, "https://cpr.test/v1/responses", bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		a, err := p.Prepare(req, o)
		require.NoError(t, err)
		require.False(t, a.Private())
		a.DirectUpload(&common.UpstreamUpload{}, wire)
		a.Finish(true, 600)
		late = a.sample
		a.Close()
		require.NoError(t, req.Body.Close())
	}
	stats := Stats(channel)
	assert.Equal(t, 2, stats["eligible"])
	assert.Equal(t, 1, stats["sessions"])
	assert.Equal(t, 2, stats["observed"])
	assert.Equal(t, 1, stats["observed_hits"])
	assert.Equal(t, 0, stats["hits"])
	assert.Equal(t, int64(1<<20), stats["reusable_bytes"])
	assert.Equal(t, int64(2*raw), stats["observed_raw_bytes"])
	assert.Equal(t, int64(1026<<10), stats["observed_wire_bytes"])
	assert.Equal(t, int64(2*headerSize+512<<10+1000), stats["estimated_private_bytes"])

	// An upload of unknown length and a cancelled transfer are counted,
	// but neither one's declared length contributes to savings.
	sample{id: channel, raw: -1, wire: -1}.record()
	sample{id: channel, raw: raw, wire: 100, failed: true}.record()
	sample{id: channel, raw: raw, wire: 4500, private: true, eligible: true, hit: true}.record()
	stats = Stats(channel)
	assert.Equal(t, 5, stats["requests"])
	assert.Equal(t, 3, stats["eligible"])
	assert.Equal(t, 3, stats["measured"])
	assert.Equal(t, 1, stats["failures"])
	assert.Equal(t, 1, stats["hits"])
	assert.Equal(t, int64(4500), stats["private_wire_bytes"])
	assert.Equal(t, int64(1026<<10+4500), stats["wire_bytes"])
	assert.Equal(t, int64(3*raw), stats["raw_bytes"])
	assert.Zero(t, Stats(channel + 1)["requests"])
	Invalidate(channel)
	late.record()
	stats = Stats(channel)
	assert.Zero(t, stats["sessions"])
	assert.Equal(t, 6, stats["requests"])
}
