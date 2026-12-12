package helper

import (
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

func ModelMappedHelper(c *gin.Context, info *relaycommon.RelayInfo, request dto.Request) error {
	if info.ChannelMeta == nil {
		info.ChannelMeta = &relaycommon.ChannelMeta{}
	}

	upstream, err := info.MappedModel(c)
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
