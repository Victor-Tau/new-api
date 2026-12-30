package relay

import (
	"bytes"
	"errors"
	"io"

	"github.com/QuantumNous/new-api/common"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

var errInvalidSocketCreate = errors.New("invalid response.create")

// PrepareSocketCreate shares the normal Responses converter with HTTP. This
// runs with the full channel exclusively at the authenticated execution peer.
// It never invokes customer middleware, reservations or usage settlement.
func PrepareSocketCreate(c *gin.Context, frame []byte, model string) (relaychannel.Adaptor, *relaycommon.RelayInfo, []byte, error) {
	envelope, streamID, err := parseResponsesWSEnvelope(frame)
	if err != nil || envelope.Type != responsesWSEventTypeResponseCreate {
		return nil, nil, nil, errInvalidSocketCreate
	}
	create, err := normalizeResponsesWSCreateEvent(frame, envelope, streamID)
	if err != nil || create.Request.Model != model {
		return nil, nil, nil, errInvalidSocketCreate
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(create.Body))
	c.Request.ContentLength = int64(len(create.Body))
	defer common.CleanupBodyStorage(c)
	info := relaycommon.GenRelayInfoResponsesWebSocket(c, &create.Request, create.Body)
	info.IsStream = true
	adaptor, body, closer, problem := PrepareResponsesRequest(c, info, &create.Request)
	if problem != nil {
		return nil, nil, nil, problem
	}
	defer closer.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		return nil, nil, nil, err
	}
	event, err := buildResponsesWSCreateEvent(data, create.Generate, streamID)
	return adaptor, info, event, err
}
