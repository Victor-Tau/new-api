package channel

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

func TestApplyUpstreamBodyMetadataSetsReplayableMetadata(t *testing.T) {
	t.Parallel()

	payload := []byte(`{"model":"test-model","messages":[{"role":"user","content":"hi"}]}`)

	body, closer, err := relaycommon.NewOutboundJSONBody(payload)
	require.NoError(t, err)
	defer closer.Close()

	// NewRequest cannot infer ContentLength or GetBody for this body type.
	req, err := http.NewRequest(http.MethodPost, "https://example.com/v1/chat/completions", body)
	require.NoError(t, err)
	assert.Nil(t, req.GetBody)
	assert.Zero(t, req.ContentLength)

	ApplyUpstreamBodyMetadata(req, body)

	assert.EqualValues(t, len(payload), req.ContentLength)
	require.NotNil(t, req.GetBody)

	// Drain the primary body as the transport does on the first attempt, then
	// make sure GetBody can replay the complete payload repeatedly.
	sent, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	assert.Equal(t, payload, sent)

	for i := range 2 {
		rc, err := req.GetBody()
		require.NoError(t, err)
		replay, err := io.ReadAll(rc)
		require.NoError(t, err)
		require.NoError(t, rc.Close())
		assert.Equal(t, payload, replay, "replay %d must equal the original payload", i+1)
	}
}

func TestApplyUpstreamBodyMetadataHidesRawBodyStorageCloser(t *testing.T) {
	t.Parallel()

	payload := []byte(`{"model":"test-model","input":"raw storage"}`)
	storage, err := common.CreateBodyStorage(payload)
	require.NoError(t, err)
	defer storage.Close()

	req, err := http.NewRequest(http.MethodPost, "https://example.com/v1/chat/completions", storage)
	require.NoError(t, err)
	_, exposesStorageBeforeApply := req.Body.(common.BodyStorage)
	require.True(t, exposesStorageBeforeApply)

	ApplyUpstreamBodyMetadata(req, storage)

	_, exposesStorageAfterApply := req.Body.(common.BodyStorage)
	assert.False(t, exposesStorageAfterApply)
	assert.EqualValues(t, len(payload), req.ContentLength)
	require.NotNil(t, req.GetBody)

	sent, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	assert.Equal(t, payload, sent)
	require.NoError(t, req.Body.Close())

	replayBody, err := req.GetBody()
	require.NoError(t, err, "closing the HTTP request body must not close the shared storage")
	replay, err := io.ReadAll(replayBody)
	require.NoError(t, err)
	require.NoError(t, replayBody.Close())
	assert.Equal(t, payload, replay)
}

func TestApplyUpstreamBodyMetadataKeepsNativeMetadataForNonReplayableBody(t *testing.T) {
	tests := []struct {
		name string
		body func() io.Reader
	}{
		{name: "bytes reader", body: func() io.Reader { return bytes.NewReader([]byte("original")) }},
		{name: "bytes buffer", body: func() io.Reader { return bytes.NewBufferString("original") }},
		{name: "strings reader", body: func() io.Reader { return strings.NewReader("original") }},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			body := test.body()
			req, err := http.NewRequest(http.MethodPost, "https://example.com/v1/chat/completions", body)
			require.NoError(t, err)
			require.NotNil(t, req.GetBody, "net/http must derive GetBody for the concrete reader")

			ApplyUpstreamBodyMetadata(req, body)

			rc, err := req.GetBody()
			require.NoError(t, err)
			got, err := io.ReadAll(rc)
			require.NoError(t, err)
			require.NoError(t, rc.Close())
			assert.Equal(t, "original", string(got), "an already correct GetBody must not be overwritten")
			assert.EqualValues(t, len("original"), req.ContentLength, "native content length must not be overwritten")
		})
	}
}

func TestApplyUpstreamBodyMetadataKeepsExistingGetBody(t *testing.T) {
	t.Parallel()

	payload := []byte(`{"model":"test-model"}`)
	body, closer, err := relaycommon.NewOutboundJSONBody(payload)
	require.NoError(t, err)
	defer closer.Close()

	req, err := http.NewRequest(http.MethodPost, "https://example.com/v1/chat/completions", body)
	require.NoError(t, err)
	req.ContentLength = 99
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader([]byte("existing"))), nil
	}

	ApplyUpstreamBodyMetadata(req, body)

	assert.EqualValues(t, len(payload), req.ContentLength)
	rc, err := req.GetBody()
	require.NoError(t, err)
	got, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	assert.Equal(t, "existing", string(got))
}

func TestApplyUpstreamBodyMetadataEmptyStorageRemainsReplayable(t *testing.T) {
	t.Parallel()

	storage, err := common.CreateBodyStorage(nil)
	require.NoError(t, err)
	defer storage.Close()
	body := common.NewReplayableBodyReader(storage)

	req, err := http.NewRequest(http.MethodPost, "https://example.com/v1/chat/completions", body)
	require.NoError(t, err)
	ApplyUpstreamBodyMetadata(req, body)

	assert.Zero(t, req.ContentLength)
	require.NotNil(t, req.GetBody)
	rc, err := req.GetBody()
	require.NoError(t, err)
	replay, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	assert.Empty(t, replay)
}

// stubTaskAdaptor implements just enough of TaskAdaptor for DoTaskApiRequest.
type stubTaskAdaptor struct {
	TaskAdaptor
	baseURL     string
	capturedReq *http.Request
}

func (s *stubTaskAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	return s.baseURL + "/v1/video/generations", nil
}

func (s *stubTaskAdaptor) BuildRequestHeader(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	s.capturedReq = req
	return nil
}

// TestDoTaskApiRequest_KeepsReplayableGetBody guards against reintroducing the
// hand-rolled GetBody override that wrapped the already consumed request
// reader: any transport-level retry would then have silently replayed an empty
// body. net/http derives a correct snapshot-based GetBody from the
// *bytes.Reader bodies the task adaptors pass in, and it must be left intact.
func TestDoTaskApiRequest_KeepsReplayableGetBody(t *testing.T) {
	service.InitHttpClient()

	payload := []byte(`{"model":"test-model","prompt":"hello"}`)

	type receivedBody struct {
		body []byte
		err  error
	}
	receivedCh := make(chan receivedBody, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		receivedCh <- receivedBody{body: body, err: err}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", bytes.NewReader(payload))

	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{},
	}

	adaptor := &stubTaskAdaptor{baseURL: server.URL}
	resp, err := DoTaskApiRequest(adaptor, ctx, info, bytes.NewReader(payload))
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	received := <-receivedCh
	require.NoError(t, received.err)
	assert.Equal(t, payload, received.body)

	req := adaptor.capturedReq
	require.NotNil(t, req)
	require.NotNil(t, req.GetBody)
	// Even after the request body has been fully written, GetBody must still
	// return the complete payload, repeatedly.
	for i := range 2 {
		rc, err := req.GetBody()
		require.NoError(t, err)
		replay, err := io.ReadAll(rc)
		require.NoError(t, err)
		require.NoError(t, rc.Close())
		assert.Equal(t, payload, replay, "replay %d must equal the original payload", i+1)
	}
}

type h2ServerResult struct {
	err           error
	streamCount   int
	attemptBodies [][]byte
}

func acceptH2TestConnection(ln net.Listener) (net.Conn, *http2.Framer, error) {
	conn, err := ln.Accept()
	if err != nil {
		return nil, nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))

	preface := make([]byte, len(http2.ClientPreface))
	if _, err := io.ReadFull(conn, preface); err != nil {
		conn.Close()
		return nil, nil, fmt.Errorf("read client preface: %w", err)
	}
	if !bytes.Equal(preface, []byte(http2.ClientPreface)) {
		conn.Close()
		return nil, nil, fmt.Errorf("unexpected client preface")
	}

	framer := http2.NewFramer(conn, conn)
	framer.ReadMetaHeaders = hpack.NewDecoder(4096, nil)
	if err := framer.WriteSettings(); err != nil {
		conn.Close()
		return nil, nil, err
	}
	return conn, framer, nil
}

func readH2TestRequest(framer *http2.Framer) (uint32, []byte, error) {
	var streamID uint32
	var body []byte
	for {
		frame, err := framer.ReadFrame()
		if err != nil {
			return 0, nil, fmt.Errorf("read frame: %w", err)
		}
		switch f := frame.(type) {
		case *http2.SettingsFrame:
			if !f.IsAck() {
				if err := framer.WriteSettingsAck(); err != nil {
					return 0, nil, err
				}
			}
		case *http2.MetaHeadersFrame:
			streamID = f.Header().StreamID
			if f.StreamEnded() {
				return streamID, body, nil
			}
		case *http2.DataFrame:
			if streamID == 0 {
				streamID = f.Header().StreamID
			}
			if f.Header().StreamID != streamID {
				continue
			}
			body = append(body, f.Data()...)
			if f.StreamEnded() {
				return streamID, body, nil
			}
		}
	}
}

func writeH2TestResponse(framer *http2.Framer, streamID uint32) error {
	var hpackBuf bytes.Buffer
	henc := hpack.NewEncoder(&hpackBuf)
	if err := henc.WriteField(hpack.HeaderField{Name: ":status", Value: "200"}); err != nil {
		return err
	}
	if err := framer.WriteHeaders(http2.HeadersFrameParam{
		StreamID:      streamID,
		BlockFragment: hpackBuf.Bytes(),
		EndHeaders:    true,
	}); err != nil {
		return err
	}
	return framer.WriteData(streamID, true, []byte(`{}`))
}

func awaitH2ServerResult(t *testing.T, resultCh <-chan h2ServerResult) h2ServerResult {
	t.Helper()
	select {
	case result := <-resultCh:
		return result
	case <-time.After(20 * time.Second):
		t.Fatal("timed out waiting for HTTP/2 test server")
		return h2ServerResult{}
	}
}

// runResetOnFirstStreamServer speaks just enough raw HTTP/2 to emulate an
// upstream that accepts the first request, waits until the request body has
// been fully written, and then resets the stream with REFUSED_STREAM (the
// retry-safe reset some proxy/CDN-fronted upstreams send under load or during
// graceful shutdown, see RFC 9113 section 8.7). When expectRetry is true it
// serves the retried stream a 200 response; otherwise it stops after the reset.
func runResetOnFirstStreamServer(ln net.Listener, expectRetry bool) <-chan h2ServerResult {
	resCh := make(chan h2ServerResult, 1)
	go func() {
		res := h2ServerResult{}
		defer func() { resCh <- res }()

		conn, framer, err := acceptH2TestConnection(ln)
		if err != nil {
			res.err = err
			return
		}
		defer conn.Close()

	attempts:
		for attempt := 0; ; attempt++ {
			streamID, body, err := readH2TestRequest(framer)
			if err != nil {
				res.err = err
				return
			}
			res.streamCount++
			res.attemptBodies = append(res.attemptBodies, body)

			if attempt == 0 {
				if err := framer.WriteRSTStream(streamID, http2.ErrCodeRefusedStream); err != nil {
					res.err = err
					return
				}
				if !expectRetry {
					break attempts
				}
				continue
			}

			if err := writeH2TestResponse(framer, streamID); err != nil {
				res.err = err
			}
			return
		}
	}()
	return resCh
}

func runGoAwayAfterFirstRequestServer(ln net.Listener) <-chan h2ServerResult {
	resCh := make(chan h2ServerResult, 1)
	go func() {
		res := h2ServerResult{}
		defer func() { resCh <- res }()

		for attempt := range 2 {
			conn, framer, err := acceptH2TestConnection(ln)
			if err != nil {
				res.err = err
				return
			}
			streamID, body, err := readH2TestRequest(framer)
			if err != nil {
				conn.Close()
				res.err = err
				return
			}
			res.streamCount++
			res.attemptBodies = append(res.attemptBodies, body)

			if attempt == 0 {
				err = framer.WriteGoAway(0, http2.ErrCodeNo, nil)
				conn.Close()
				if err != nil {
					res.err = err
					return
				}
				continue
			}

			err = writeH2TestResponse(framer, streamID)
			conn.Close()
			if err != nil {
				res.err = err
			}
			return
		}
	}()
	return resCh
}

func newH2PriorKnowledgeClient(ln net.Listener) (*http.Client, *http2.Transport) {
	transport := &http2.Transport{
		AllowHTTP: true,
		DialTLSContext: func(ctx context.Context, network, _ string, _ *tls.Config) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, network, ln.Addr().String())
		},
	}
	return &http.Client{Transport: transport, Timeout: 15 * time.Second}, transport
}

func newPassThroughBody(t *testing.T, payload []byte) (common.ReplayableBody, common.BodyStorage) {
	t.Helper()
	storage, err := common.CreateBodyStorage(payload)
	require.NoError(t, err)
	return common.NewReplayableBodyReader(storage), storage
}

// TestUpstreamGetBody_HTTP2RetryAfterUpstreamStreamReset exercises the actual
// failure this change fixes: an HTTP/2 upstream resets the stream with a
// retryable error after the request body has been written. With GetBody wired
// up the transport must transparently retry, and the retried request must
// carry the complete body.
func TestUpstreamGetBody_HTTP2RetryAfterUpstreamStreamReset(t *testing.T) {
	payload := []byte(`{"model":"test-model","messages":[{"role":"user","content":"retry me"}]}`)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	resCh := runResetOnFirstStreamServer(ln, true)

	client, transport := newH2PriorKnowledgeClient(ln)
	defer transport.CloseIdleConnections()

	// Build the upstream request exactly the way DoApiRequest does: pass the
	// original replayable body to the metadata helper after NewRequest.
	body, closer, err := relaycommon.NewOutboundJSONBody(payload)
	require.NoError(t, err)
	defer closer.Close()

	req, err := http.NewRequest(http.MethodPost, "http://upstream.test/v1/chat/completions", body)
	require.NoError(t, err)
	ApplyUpstreamBodyMetadata(req, body)
	require.NotNil(t, req.GetBody)

	resp, err := client.Do(req)
	require.NoError(t, err, "the transport must transparently retry after RST_STREAM")
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	srv := awaitH2ServerResult(t, resCh)
	require.NoError(t, srv.err)
	assert.Equal(t, 2, srv.streamCount, "the request must have been attempted twice")
	require.Len(t, srv.attemptBodies, 2)
	assert.Equal(t, payload, srv.attemptBodies[0], "first attempt must carry the full body")
	assert.Equal(t, payload, srv.attemptBodies[1], "the retried request must carry the complete body")
}

func TestUpstreamGetBody_HTTP2RetryAfterUpstreamStreamReset_PassThrough(t *testing.T) {
	payload := []byte(`{"model":"test-model","messages":[{"role":"user","content":"pass through"}]}`)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	resCh := runResetOnFirstStreamServer(ln, true)

	client, transport := newH2PriorKnowledgeClient(ln)
	defer transport.CloseIdleConnections()

	body, storage := newPassThroughBody(t, payload)
	defer storage.Close()
	req, err := http.NewRequest(http.MethodPost, "http://upstream.test/v1/chat/completions", body)
	require.NoError(t, err)
	ApplyUpstreamBodyMetadata(req, body)
	require.NotNil(t, req.GetBody)
	assert.EqualValues(t, len(payload), req.ContentLength)

	resp, err := client.Do(req)
	require.NoError(t, err, "the transport must transparently retry a pass-through body after RST_STREAM")
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	srv := awaitH2ServerResult(t, resCh)
	require.NoError(t, srv.err)
	assert.Equal(t, 2, srv.streamCount)
	require.Len(t, srv.attemptBodies, 2)
	assert.Equal(t, payload, srv.attemptBodies[0])
	assert.Equal(t, payload, srv.attemptBodies[1])
}

func TestUpstreamGetBody_HTTP2RetryAfterGracefulGoAway_PassThrough(t *testing.T) {
	payload := []byte(`{"model":"test-model","messages":[{"role":"user","content":"go away"}]}`)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	resCh := runGoAwayAfterFirstRequestServer(ln)

	client, transport := newH2PriorKnowledgeClient(ln)
	defer transport.CloseIdleConnections()

	body, storage := newPassThroughBody(t, payload)
	defer storage.Close()
	req, err := http.NewRequest(http.MethodPost, "http://upstream.test/v1/chat/completions", body)
	require.NoError(t, err)
	ApplyUpstreamBodyMetadata(req, body)
	require.NotNil(t, req.GetBody)

	resp, err := client.Do(req)
	require.NoError(t, err, "the transport must retry on a new connection after graceful GOAWAY")
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	srv := awaitH2ServerResult(t, resCh)
	require.NoError(t, srv.err)
	assert.Equal(t, 2, srv.streamCount)
	require.Len(t, srv.attemptBodies, 2)
	assert.Equal(t, payload, srv.attemptBodies[0])
	assert.Equal(t, payload, srv.attemptBodies[1])
}

// TestUpstreamGetBody_HTTP2CannotRetryWithoutGetBody documents the pre-fix
// behavior: without GetBody the transport cannot safely retry once the body
// has been written, and the whole relay request fails.
func TestUpstreamGetBody_HTTP2CannotRetryWithoutGetBody(t *testing.T) {
	payload := []byte(`{"model":"test-model","messages":[{"role":"user","content":"retry me"}]}`)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	resCh := runResetOnFirstStreamServer(ln, false)

	client, transport := newH2PriorKnowledgeClient(ln)
	defer transport.CloseIdleConnections()

	body, closer, err := relaycommon.NewOutboundJSONBody(payload)
	require.NoError(t, err)
	defer closer.Close()

	req, err := http.NewRequest(http.MethodPost, "http://upstream.test/v1/chat/completions", body)
	require.NoError(t, err)
	req.ContentLength = body.Size()
	assert.Nil(t, req.GetBody)

	resp, err := client.Do(req) //nolint:bodyclose // Do fails, no body to close
	require.Error(t, err)
	assert.Nil(t, resp)
	require.ErrorContains(t, err, "cannot retry err")
	require.ErrorContains(t, err, "Request.Body was written")

	srv := awaitH2ServerResult(t, resCh)
	require.NoError(t, srv.err)
	assert.Equal(t, 1, srv.streamCount)
	require.Len(t, srv.attemptBodies, 1)
	assert.Equal(t, payload, srv.attemptBodies[0])
}

func TestCPRRequestCompression(t *testing.T) {
	prev := common.GetDiskCacheConfig()
	t.Cleanup(func() { common.SetDiskCacheConfig(prev) })
	for _, tc := range []struct {
		name             string
		size             int
		limit            int64
		media, encoding  string
		compressed, disk bool
	}{
		{"disabled", 65536, 0, "application/json", "", false, false},
		{"below", 32767, cprDecodedLimit, "application/json", "", false, false},
		{"threshold", 32768, cprDecodedLimit, "application/json; charset=utf-8", "", true, false},
		{"limit", 131072, 131072, "application/json", "", true, true},
		{"too large", 131073, 131072, "application/json", "", false, false},
		{"encoded", 65536, cprDecodedLimit, "application/json", "gzip", false, false},
		{"explicit identity", 65536, cprDecodedLimit, "application/json", "identity", false, false},
		{"multipart", 65536, cprDecodedLimit, "multipart/form-data", "", false, false},
		{"other", 65536, cprDecodedLimit, "text/plain", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: tc.disk, ThresholdMB: 0, MaxSizeMB: 64, Path: dir})
			const end = `","unknown":null,"temperature":0,"store":false}`
			const prefix = `{"input":"`
			payload := prefix + strings.Repeat("a", tc.size-len(prefix)-len(end)) + end
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			req, err := http.NewRequest(http.MethodPost, "https://fixture.invalid/v1/responses", strings.NewReader(payload))
			require.NoError(t, err)
			req.Header.Set("Content-Type", tc.media)
			if tc.encoding != "" {
				req.Header.Set("Content-Encoding", tc.encoding)
			}
			upload, storage, err := prepareCPRUpload(c.Request.Context(), req, tc.limit)
			require.NoError(t, err)
			require.NotNil(t, upload)
			if tc.encoding == "" || tc.encoding == "identity" {
				require.NotNil(t, upload.OriginalBytes)
				assert.EqualValues(t, len(payload), *upload.OriginalBytes)
			} else {
				assert.Nil(t, upload.OriginalBytes)
			}
			require.NotNil(t, upload.EncodedBytes)
			assert.Equal(t, req.ContentLength, *upload.EncodedBytes)
			if !tc.compressed {
				assert.Nil(t, storage)
				assert.Equal(t, tc.encoding, req.Header.Get("Content-Encoding"))
				if tc.encoding != "" && tc.encoding != "identity" {
					assert.Equal(t, "preencoded", upload.Encoding)
				} else {
					assert.Equal(t, "identity", upload.Encoding)
				}
				data, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				assert.Equal(t, payload, string(data))
				require.NoError(t, req.Body.Close())
				return
			}
			require.NotNil(t, storage)
			assert.Equal(t, tc.disk, storage.IsDisk())
			assert.Equal(t, "zstd", req.Header.Get("Content-Encoding"))
			require.NotNil(t, upload.EncodeMS)
			first, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.NoError(t, req.Body.Close())
			assert.EqualValues(t, len(first), req.ContentLength)
			assert.Less(t, len(first), len(payload))
			for range 2 {
				replay, err := req.GetBody()
				require.NoError(t, err)
				wire, err := io.ReadAll(replay)
				require.NoError(t, err)
				require.NoError(t, replay.Close())
				assert.Equal(t, first, wire)
			}
			dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
			require.NoError(t, err)
			defer dec.Close()
			data, err := dec.DecodeAll(first, nil)
			require.NoError(t, err)
			assert.Equal(t, payload, string(data))
			require.NoError(t, storage.Close())
			_, err = req.GetBody()
			require.ErrorIs(t, err, common.ErrStorageClosed)
			if !tc.disk {
				return
			}
			entries, err := os.ReadDir(common.GetDiskCacheDir())
			require.NoError(t, err)
			assert.Empty(t, entries)
		})
	}
}

// Keep the code fixture identical to the 1 and 4 MiB transport trials.
// Changed identifiers prevent the test from measuring a single repeated line.
func TestCPRCodeSavings(t *testing.T) {
	for _, size := range []int{1 << 20, 4 << 20} {
		const prefix = `{"model":"fixture","stream":true,"input":"`
		const suffix = `","tools":[],"temperature":0,"extension":null}`
		n := size - len(prefix) - len(suffix)
		var text strings.Builder
		text.Grow(n + 160)
		rng := rand.NewChaCha8([32]byte{5, 8, 13})
		for i := 0; text.Len() < n; i++ {
			fmt.Fprintf(&text, "func resolve%d(items []Entry) (int, bool) { for idx, item := range items { if item.ID == 0x%016x { return idx, true } }; return -1, false } ", i, rng.Uint64())
		}
		original := prefix + text.String()[:n] + suffix
		req, err := http.NewRequest(http.MethodPost, "https://example.invalid/v1/responses", strings.NewReader(original))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		upload, storage, err := prepareCPRUpload(t.Context(), req, cprDecodedLimit)
		require.NoError(t, err)
		require.NotNil(t, storage)
		require.Equal(t, "zstd", upload.Encoding)
		assert.LessOrEqual(t, req.ContentLength, int64(size/2))
		dec, err := zstd.NewReader(req.Body, zstd.WithDecoderConcurrency(1))
		require.NoError(t, err)
		decoded, err := io.ReadAll(dec)
		dec.Close()
		require.NoError(t, err)
		require.NoError(t, req.Body.Close())
		require.NoError(t, storage.Close())
		require.True(t, bytes.Equal(decoded, []byte(original)), "decoded %d-byte payload must match exactly", size)
		t.Logf("code original=%d zstd=%d", size, req.ContentLength)
	}
}

type cancelOnRead struct {
	io.Reader
	cancel context.CancelFunc
}

func (r cancelOnRead) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.cancel()
	return n, err
}

func TestCPRUploadAbortClosesDiskAndOriginalStaysReadable(t *testing.T) {
	prev := common.GetDiskCacheConfig()
	common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: true, ThresholdMB: 0, MaxSizeMB: 64, Path: t.TempDir()})
	t.Cleanup(func() { common.SetDiskCacheConfig(prev) })
	data := strings.Repeat("fixture", 65536)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, err := http.NewRequest(http.MethodPost, "https://example.invalid/v1/responses", strings.NewReader(data))
	require.NoError(t, err)
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(cancelOnRead{strings.NewReader(data), cancel}), nil }
	storage, err := encodeCPRBody(ctx, req)
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, storage)
	entries, err := os.ReadDir(common.GetDiskCacheDir())
	require.NoError(t, err)
	assert.Empty(t, entries)
	original, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	assert.Equal(t, data, string(original))
	require.NoError(t, req.Body.Close())
}

func TestCPRNoSavingsDiscardsEncodedCopy(t *testing.T) {
	// An already dense block exercises the speculative output limit without
	// depending on the encoder's ratio for any particular JSON text.
	payload := make([]byte, 65536)
	_, err := rand.NewChaCha8([32]byte{1}).Read(payload)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, "https://example.invalid/v1/responses", bytes.NewReader(payload))
	require.NoError(t, err)
	storage, err := encodeCPRBody(t.Context(), req)
	require.NoError(t, err)
	assert.Nil(t, storage)
	unchanged, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	assert.Equal(t, payload, unchanged)
	require.NoError(t, req.Body.Close())
}

func TestCPRUnknownDeliveryOnReusedConnection(t *testing.T) {
	for _, key := range []string{"Idempotency-Key", "X-Idempotency-Key"} {
		t.Run(key, func(t *testing.T) {
			var calls atomic.Int32
			firstPeer := make(chan string, 1)
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					firstPeer <- r.RemoteAddr
					w.WriteHeader(http.StatusNoContent)
					return
				}
				n := calls.Add(1)
				_, err := io.Copy(io.Discard, r.Body)
				assert.NoError(t, err)
				assert.Equal(t, "provided", r.Header.Get(key))
				assert.Equal(t, "zstd", r.Header.Get("Content-Encoding"))
				if n == 1 {
					assert.Equal(t, <-firstPeer, r.RemoteAddr)
					// The entire generation body was received, but the server failed
					// before any response bytes reached the client.
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(http.StatusCreated)
			}))
			defer upstream.Close()
			service.InitHttpClient()
			client := service.GetHttpClient()
			original := client.Transport
			client.Transport = upstream.Client().Transport
			defer func() { client.Transport = original }()
			warm, err := client.Get(upstream.URL)
			require.NoError(t, err)
			require.NoError(t, warm.Body.Close())
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			common.StartRelayTiming(c)
			req, err := http.NewRequest(http.MethodPost, upstream.URL+"/v1/responses", strings.NewReader(`{"input":"`+strings.Repeat("a", 48000)+`"}`))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(key, "provided")
			upload, storage, err := prepareCPRUpload(c.Request.Context(), req, cprDecodedLimit)
			require.NoError(t, err)
			require.NotNil(t, storage)
			defer storage.Close()
			resp, err := doRequest(c, req, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}, upload)
			if resp != nil {
				resp.Body.Close()
			}
			assert.Error(t, err)
			assert.EqualValues(t, 1, calls.Load(), "an idempotency header is not a guarantee of upstream deduplication")
			replay, e := req.GetBody()
			require.NoError(t, e)
			require.NoError(t, replay.Close())
		})
	}
}

func TestCPRDirectUploadBudgets(t *testing.T) {
	// The same JSON must use identity at 4 MiB and fit the dedicated 16 MiB
	// budget. The next image exceeds both limits even after Zstd compression.
	image := make([]byte, 17<<20)
	_, err := rand.NewChaCha8([32]byte{3, 5, 8}).Read(image)
	require.NoError(t, err)
	for _, sample := range []struct {
		name string
		n    int
		text string
	}{
		{"image", 6 << 20, ""},
		{"mixed", 6 << 20, strings.Repeat("source line ", 100000)},
		{"oversize", 17 << 20, ""},
	} {
		prefix := `{"input":"data:image/png;base64,`
		if sample.text != "" {
			prefix = `{"text":"` + sample.text + `","input":"data:image/png;base64,`
		}
		body := base64.StdEncoding.AppendEncode([]byte(prefix), image[:sample.n])
		body = append(body, '"', '}')
		for _, capBytes := range []int64{4 << 20, 16 << 20} {
			req, err := http.NewRequest("POST", "https://origin.test/v1/responses", bytes.NewReader(body))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			up, storage, err := prepareCPRUploadWithPolicy(t.Context(), req, cprDecodedLimit, cprEncodingPolicy{maxBytes: capBytes, compressLiterals: true})
			require.NoError(t, err)
			var source io.Reader = req.Body
			if int64(sample.n) < capBytes {
				require.NotNil(t, storage)
				require.Equal(t, "zstd", up.Encoding)
				require.LessOrEqual(t, req.ContentLength, capBytes)
				require.Greater(t, req.ContentLength, int64(4<<20))
				require.Less(t, req.ContentLength, int64(len(body))*9/10)
				dec, err := zstd.NewReader(req.Body, zstd.WithDecoderConcurrency(1))
				require.NoError(t, err)
				source = dec
				defer dec.Close()
			} else {
				require.Nil(t, storage)
				require.Equal(t, "identity", up.Encoding)
				require.EqualValues(t, len(body), req.ContentLength)
			}
			raw, err := io.ReadAll(source)
			require.NoError(t, err)
			require.True(t, bytes.Equal(body, raw))
			require.NoError(t, req.Body.Close())
			if storage != nil {
				require.NoError(t, storage.Close())
			}
			t.Logf("CPR direct %s raw=%d limit=%d encoding=%s sent=%d", sample.name, len(body), capBytes, up.Encoding, req.ContentLength)
		}
	}
}

func TestCPRDirectCompressionOnlyCompetesForEligibleBodies(t *testing.T) {
	require.True(t, cprtransfer.TryEncoder())
	defer cprtransfer.EndEncoder()
	for _, tc := range []struct {
		size        int
		contentType string
		reason      string
	}{
		{cprZstdThreshold - 1, "application/json", ""},
		{cprZstdThreshold, "application/octet-stream", ""},
		{cprZstdThreshold, "application/json", "encoder_busy"},
	} {
		body := strings.Repeat("x", tc.size)
		req, err := http.NewRequest(http.MethodPost, "https://origin.test/v1/responses", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", tc.contentType)
		a := &cprtransfer.Attempt{Pending: &cprtransfer.Pending{}}
		upload, storage, err := prepareCPRUploadWithPolicy(t.Context(), req, cprDecodedLimit, cprEncodingPolicy{attempt: a, maxBytes: 16 << 20, compressLiterals: true})
		require.NoError(t, err)
		require.Nil(t, storage)
		a.DirectUpload(upload, req.ContentLength)
		assert.Equal(t, "identity", upload.Encoding)
		assert.Equal(t, "direct-http", upload.Protocol)
		assert.Equal(t, tc.reason, upload.FallbackReason)
		assert.Equal(t, strings.TrimSuffix(tc.reason, "_busy"), upload.Resource)
		got, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		assert.Equal(t, body, string(got))
		require.NoError(t, req.Body.Close())
		a.Close()
	}
}
