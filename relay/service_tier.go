package relay

import (
	"io"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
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

// A mapped request owns its outbound storage for this attempt only. Leave
// the original request available for retries, including disk-backed bodies.
func mappedPassthroughBody(c *gin.Context, info *relaycommon.RelayInfo, storage common.BodyStorage) (common.BodyStorage, *types.NewAPIError) {
	tier := info.ForcedServiceTier(c)
	if !info.IsModelMapped && tier == nil {
		return storage, nil
	}
	body, err := storage.Bytes()
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	if strings.HasPrefix(c.ContentType(), "multipart/form-data") {
		body, err = requestplugin.MapFormModel(c.GetHeader("Content-Type"), body, info.UpstreamModelName)
	} else {
		doc := ojson.NewDoc(body)
		if info.IsModelMapped {
			err = relaycommon.SetJSONMember(doc, "", "model", info.UpstreamModelName)
		}
		if err == nil && tier != nil {
			err = relaycommon.SetJSONMember(doc, "", "service_tier", tier.Value)
		}
		body = doc.Bytes()
	}
	if err != nil {
		return nil, newConvertRequestFailedError(c, info, err)
	}
	mapped, err := common.CreateBodyStorage(body)
	if err != nil {
		return nil, newConvertRequestFailedError(c, info, err)
	}
	return mapped, nil
}

func prepareTextPassthrough(c *gin.Context, info *relaycommon.RelayInfo, original common.BodyStorage) (common.ReplayableBody, io.Closer, *types.NewAPIError) {
	storage, apiErr := mappedPassthroughBody(c, info, original)
	if apiErr != nil {
		return nil, nil, apiErr
	}
	if apiErr := requestplugin.PassThrough(c, info, storage); apiErr != nil {
		if storage != original {
			storage.Close()
		}
		return nil, nil, apiErr
	}
	observeUpstreamServiceTier(info, nil, storage)
	if info.ChannelType != constant.ChannelTypeCPR && common.DebugEnabled && info.RelayFormat == types.RelayFormatOpenAI {
		if debugBytes, err := storage.Bytes(); err == nil {
			logger.LogDebug(c, "requestBody: %s", debugBytes)
		}
	}
	reader := common.NewReplayableBodyReader(storage)
	if storage != original {
		return reader, storage, nil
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
