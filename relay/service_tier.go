package relay

import (
	"io"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func withServiceTier(body []byte, value string) ([]byte, error) {
	doc := ojson.NewDoc(body)
	if err := relaycommon.SetJSONMember(doc, "", "service_tier", value); err != nil {
		return nil, err
	}
	return doc.Bytes(), nil
}

// FinalizeTextRequest applies the channel policy after conversion, filtering
// and overrides so egress checks and logs see the tier sent upstream.
func FinalizeTextRequest(c *gin.Context, info *relaycommon.RelayInfo, body []byte) ([]byte, *types.NewAPIError) {
	if tier := info.ForcedServiceTier(c); tier != nil {
		var err error
		body, err = withServiceTier(body, tier.Value)
		if err != nil {
			return nil, newConvertRequestFailedError(c, info, err)
		}
	}
	if apiErr := requestplugin.Egress(c, info, body); apiErr != nil {
		return nil, apiErr
	}
	observeUpstreamServiceTier(info, body, nil)
	return body, nil
}

// Only a forced tier needs new storage. Keep the original body available for
// retries and leave unmodified disk-backed requests on disk.
func prepareTextPassthrough(c *gin.Context, info *relaycommon.RelayInfo, storage common.BodyStorage) (common.ReplayableBody, io.Closer, *types.NewAPIError) {
	var owned common.BodyStorage
	if tier := info.ForcedServiceTier(c); tier != nil {
		body, err := storage.Bytes()
		if err != nil {
			return nil, nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		body, err = withServiceTier(body, tier.Value)
		if err != nil {
			return nil, nil, newConvertRequestFailedError(c, info, err)
		}
		owned, err = common.CreateBodyStorage(body)
		if err != nil {
			return nil, nil, newConvertRequestFailedError(c, info, err)
		}
		storage = owned
	}
	if apiErr := requestplugin.PassThrough(c, info, storage); apiErr != nil {
		if owned != nil {
			owned.Close()
		}
		return nil, nil, apiErr
	}
	observeUpstreamServiceTier(info, nil, storage)
	if common.DebugEnabled && info.RelayFormat == types.RelayFormatOpenAI {
		if debugBytes, err := storage.Bytes(); err == nil {
			logger.LogDebug(c, "requestBody: %s", debugBytes)
		}
	}
	reader := common.NewReplayableBodyReader(storage)
	if owned != nil {
		return reader, owned, nil
	}
	return reader, io.NopCloser(reader), nil
}

// observeUpstreamServiceTier records the tier in the prepared upstream body.
// Passthrough bodies can be on disk, so read only the field needed for the log.
func observeUpstreamServiceTier(info *relaycommon.RelayInfo, body []byte, storage common.BodyStorage) {
	var field ojson.Result
	if storage != nil {
		fields, err := common.ReadBodyJSONFields(storage, "service_tier")
		if err == nil && len(fields) > 0 {
			field = fields[0]
		}
	} else {
		field = ojson.GetBytesNoCopy(body, "service_tier")
	}
	info.UpstreamServiceTier = ""
	if field.Type == ojson.String {
		if tier := strings.TrimSpace(field.Str); len(tier) <= 64 {
			info.UpstreamServiceTier = strings.Clone(tier)
		}
	}
}
