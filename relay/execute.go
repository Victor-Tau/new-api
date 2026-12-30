package relay

import (
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"strings"
)

// ExecuteAttempt adapts one authorized attempt. Selection, retry, reservation
// and the decision to post usage belong to the caller.
func ExecuteAttempt(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	switch info.RelayFormat {
	case types.RelayFormatOpenAIRealtime:
		return WssHelper(c, info)
	case types.RelayFormatClaude:
		return ClaudeHelper(c, info)
	case types.RelayFormatGemini:
		return geminiRelayHandler(c, info)
	default:
		return relayHandler(c, info)
	}
}

func relayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	switch info.RelayMode {
	case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
		err = ImageHelper(c, info)
	case relayconstant.RelayModeAudioSpeech:
		fallthrough
	case relayconstant.RelayModeAudioTranslation:
		fallthrough
	case relayconstant.RelayModeAudioTranscription:
		err = AudioHelper(c, info)
	case relayconstant.RelayModeRerank:
		err = RerankHelper(c, info)
	case relayconstant.RelayModeEmbeddings:
		err = EmbeddingHelper(c, info)
	case relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact:
		err = ResponsesHelper(c, info)
	case relayconstant.RelayModeAlphaSearch:
		err = AlphaSearchHelper(c, info)
	case relayconstant.RelayModeToolsSearch, relayconstant.RelayModeToolsFetch:
		err = DeepSeekToolsHelper(c, info)
	default:
		err = TextHelper(c, info)
	}
	return err
}

func geminiRelayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	if strings.Contains(c.Request.URL.Path, "embed") {
		err = GeminiEmbeddingHandler(c, info)
	} else {
		err = GeminiHelper(c, info)
	}
	return err
}
