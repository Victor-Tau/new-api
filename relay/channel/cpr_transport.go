package channel

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
)

// A capability belongs to the route selected by the adaptor, never to a
// hostname inferred from a client header or another route on the channel.
func checkCPRTarget(a Adaptor, info *relaycommon.RelayInfo, target *url.URL, host, scheme string) (dto.AdvancedCustomRoute, error) {
	provider, ok := a.(interface {
		CPRRoute() dto.AdvancedCustomRoute
	})
	if info.ChannelMeta == nil || !constant.SupportsProtectedCPRRoute(info.ChannelType) {
		return dto.AdvancedCustomRoute{}, nil
	}
	if info.ChannelType == constant.ChannelTypeCPR {
		if !ok || target == nil || info.ChannelOtherSettings.CPR == nil || info.ChannelSetting.Proxy != "" ||
			info.ChannelSetting.TLSInsecureSkipVerify || common.TLSInsecureSkipVerify ||
			target.Scheme != scheme || target.User != nil || target.ForceQuery || target.Fragment != "" ||
			(host != "" && host != target.Host) || "https://"+target.Host != info.ChannelBaseUrl ||
			!common.IsCPRPath(target.EscapedPath()) || !matchesCPRRoute(provider.CPRRoute(), info, target) {
			return dto.AdvancedCustomRoute{}, types.NewError(errors.New("invalid CPR transport target"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
		route := provider.CPRRoute()
		// A custom path still uses the pinned client and delivery protections.
		// Only native generation paths accept direct Zstd encoding.
		route.CPRTransport = true
		return route, nil
	}
	if !ok {
		return dto.AdvancedCustomRoute{}, nil
	}
	route := provider.CPRRoute()
	if !route.CPRTransport {
		return dto.AdvancedCustomRoute{}, nil
	}
	// The adaptor validates the saved route. Check again after resolving
	// the URL and applying header overrides, before signing or dialing.
	saved, err := url.Parse(strings.TrimSpace(route.UpstreamPath))
	if err != nil || saved.Scheme != "https" || target.Scheme != scheme || target.User != nil ||
		target.Host != saved.Host || (host != "" && host != saved.Host) || target.EscapedPath() != strings.TrimSpace(route.IncomingPath) ||
		info.ChannelSetting.TLSInsecureSkipVerify || common.TLSInsecureSkipVerify {
		return dto.AdvancedCustomRoute{}, types.NewError(errors.New("invalid CPR transport target"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	return route, nil
}

// Only Gemini streaming changes a fixed route at dispatch. Reconstruct
// that exact path and query from the saved route, never from client options.
func matchesCPRRoute(route dto.AdvancedCustomRoute, info *relaycommon.RelayInfo, target *url.URL) bool {
	upstream, query := route.UpstreamPath, ""
	gemini := route.IsNative() && info.RelayFormat == types.RelayFormatGemini && route.IncomingPath == "/v1beta/models/{model}:generateContent" ||
		route.Converter == relayconvert.ConverterOpenAIChatToGeminiContent || route.Converter == relayconvert.ConverterOpenAIResponsesToGemini
	if gemini && info.IsStream && target.Scheme == "https" {
		if path, ok := strings.CutSuffix(upstream, ":generateContent"); ok {
			upstream = path + ":streamGenerateContent"
		}
		if strings.HasSuffix(upstream, ":streamGenerateContent") {
			query = "alt=sse"
		}
	}
	return upstream == info.ChannelBaseUrl+target.EscapedPath() && target.RawQuery == query
}

const (
	cprZstdThreshold = 32 << 10
	cprDecodedLimit  = 64 << 20 // CPR default responsesMaxDecompressedBodyBytes
	// Bound speculative output even when the disk cache is disabled. If it
	// overflows we still have the untouched original for the first send.
	cprMaxEncodedBytes = 4 << 20
)

// Keep the legacy protected route's encoder settings independent of the
// dedicated CPR channel. Base64 images have few repeated strings but a
// small alphabet, so entropy coding still pays off on literal-only blocks.
type cprEncodingPolicy struct {
	attempt          *cprtransfer.Attempt
	maxBytes         int64
	compressLiterals bool
}

type cancellableBody struct {
	ctx context.Context
	src io.Reader
}

func (r cancellableBody) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

// Encode from a separate cursor. Joining the writer before returning is
// essential: an overflow, disk error or cancellation may stop the reader early.
func encodeCPRBody(ctx context.Context, req *http.Request) (common.BodyStorage, error) {
	return encodeCPRBodyWithPolicy(ctx, req, cprEncodingPolicy{maxBytes: cprMaxEncodedBytes})
}

func encodeCPRBodyWithPolicy(ctx context.Context, req *http.Request, policy cprEncodingPolicy) (common.BodyStorage, error) {
	src, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	defer src.Close()
	reader, writer := io.Pipe()
	opts := []zstd.EOption{zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1), zstd.WithLowerEncoderMem(true)}
	if policy.compressLiterals {
		opts = append(opts, zstd.WithAllLitEntropyCompression(true))
	}
	encoder, err := zstd.NewWriter(writer, opts...)
	if err != nil {
		reader.Close()
		writer.Close()
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		n, err := io.Copy(encoder, cancellableBody{ctx, io.LimitReader(src, req.ContentLength+1)})
		if err == nil && n != req.ContentLength {
			err = io.ErrUnexpectedEOF
		}
		if closeErr := encoder.Close(); err == nil {
			err = closeErr
		}
		writer.CloseWithError(err)
	}()
	storage, err := common.CreateBodyStorageFromReader(reader, req.ContentLength, min(req.ContentLength-1, policy.maxBytes))
	reader.Close()
	<-done
	if ctx.Err() != nil {
		if storage != nil {
			storage.Close()
		}
		return nil, ctx.Err()
	}
	if errors.Is(err, common.ErrRequestBodyTooLarge) {
		return nil, nil
	}
	return storage, err
}

// Prepare a single attempt after all JSON edits, before signing. A zero
// limit disables compression without disabling delivery protection.
func prepareCPRUpload(ctx context.Context, req *http.Request, limit int64) (*common.UpstreamUpload, common.BodyStorage, error) {
	return prepareCPRUploadWithPolicy(ctx, req, limit, cprEncodingPolicy{maxBytes: cprMaxEncodedBytes})
}

func prepareCPRUploadWithPolicy(ctx context.Context, req *http.Request, limit int64, policy cprEncodingPolicy) (*common.UpstreamUpload, common.BodyStorage, error) {
	upload := &common.UpstreamUpload{Encoding: "identity"}
	if req.ContentLength > 0 || req.Body == nil || req.Body == http.NoBody {
		upload.EncodedBytes = common.GetPointer(req.ContentLength)
	}
	if values := req.Header.Values("Content-Encoding"); len(values) != 0 {
		if len(values) != 1 || (values[0] != "" && !strings.EqualFold(values[0], "identity")) {
			upload.Encoding = "preencoded"
		} else {
			upload.OriginalBytes = upload.EncodedBytes
		}
		return upload, nil, nil
	}
	upload.OriginalBytes = upload.EncodedBytes
	if req.GetBody == nil || req.ContentLength < cprZstdThreshold || req.ContentLength > limit {
		return upload, nil, nil
	}
	mediaType, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" || len(req.Header.Values("Content-Type")) != 1 ||
		req.Header.Get("Content-MD5") != "" || req.Header.Get("Content-Digest") != "" || req.Header.Get("Digest") != "" {
		return upload, nil, nil
	}
	if policy.attempt != nil {
		if !policy.attempt.TryDirectEncoder(ctx) {
			if cause := ctx.Err(); cause != nil {
				return nil, nil, types.NewErrorWithStatusCode(cause, "request_cancelled", http.StatusRequestTimeout, types.ErrOptionWithSkipRetry())
			}
			return upload, nil, nil
		}
		defer cprtransfer.EndEncoder()
	}
	start := time.Now()
	storage, err := encodeCPRBodyWithPolicy(ctx, req, policy)
	upload.EncodeMS = common.GetPointer(float64(time.Since(start).Microseconds()) / 1000)
	if err != nil {
		if cause := ctx.Err(); cause != nil {
			return nil, nil, types.NewErrorWithStatusCode(cause, "request_cancelled", http.StatusRequestTimeout, types.ErrOptionWithSkipRetry())
		}
		return nil, nil, types.NewError(err, types.ErrorCodeDoRequestFailed, types.ErrOptionWithSkipRetry(), types.ErrOptionWithHideErrMsg("request encoding failed"))
	}
	if storage == nil {
		if policy.attempt != nil {
			policy.attempt.Close()
		}
		return upload, nil, nil
	}
	body, err := storage.NewReader()
	if err != nil {
		storage.Close()
		return nil, nil, err
	}
	req.Body.Close()
	req.Body = body
	req.GetBody = storage.NewReader
	req.ContentLength = storage.Size()
	req.Header.Del("Content-Length")
	req.Header.Set("Content-Encoding", "zstd")
	upload.EncodedBytes = common.GetPointer(storage.Size())
	upload.Encoding = "zstd"
	return upload, storage, nil
}

// Only the two retry fields defined by the peer are eligible. Keep zero,
// reject ambiguous duplicates and never project arbitrary upstream text.
func copyCPRRetryAdvice(c *gin.Context, header http.Header) {
	for _, name := range []string{"Retry-After", "Retry-After-Ms"} {
		values := header.Values(name)
		if len(values) != 1 {
			continue
		}
		value := strings.Trim(values[0], " \t")
		if n, err := strconv.ParseUint(value, 10, 64); err == nil {
			c.Header(name, strconv.FormatUint(n, 10))
		} else if name == "Retry-After" {
			if date, err := http.ParseTime(value); err == nil {
				c.Header(name, date.UTC().Format(http.TimeFormat))
			}
		}
	}
}
