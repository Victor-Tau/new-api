package helper

import (
	"github.com/QuantumNous/new-api/pkg/modelmapping"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

func ModelMappedHelper(c *gin.Context, info *relaycommon.RelayInfo, request dto.Request) error {
	if info.ChannelMeta == nil {
		info.ChannelMeta = &relaycommon.ChannelMeta{}
	}

	mapping, err := modelmapping.Parse(c.GetString("model_mapping"))
	if err != nil {
		return err
	}
	upstream, err := modelmapping.Resolve(mapping, info.OriginModelName)
	if err != nil {
		return err
	}
	if upstream != info.OriginModelName {
		info.UpstreamModelName = upstream
		info.IsModelMapped = true
	}

	if request != nil {
		request.SetModelName(info.UpstreamModelName)
	}
	return nil
}
