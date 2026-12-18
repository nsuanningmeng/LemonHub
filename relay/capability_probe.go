package relay

import (
	"errors"
	"io"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// PreparedCapabilityRequest captures the exact body after model mapping, prompt
// injection, conversion and overrides. Only the probe worker may dispatch it,
// once it has checked the final payload and reserved its independent budget.
type PreparedCapabilityRequest struct {
	Adaptor channel.Adaptor
	Body    []byte
}

func (p *PreparedCapabilityRequest) capture(a channel.Adaptor, body io.Reader) *types.NewAPIError {
	// The largest synthetic request contains 262144 words of at most
	// six bytes each. Check the actual outbound storage before allocating.
	b, ok := body.(common.ReplayableBody)
	if !ok || b.Size() <= 0 || b.Size() > 2<<20 {
		return types.NewError(errors.New("unsupported probe body size"), types.ErrorCodeReadRequestBodyFailed)
	}
	// ReadFull can finish without reaching EOF. Explicitly close the replay
	// cursor so disk-backed bodies can be removed when preparation returns.
	reader, err := b.NewReader()
	if err != nil {
		return types.NewError(errors.New("cannot open probe body"), types.ErrorCodeReadRequestBodyFailed)
	}
	defer reader.Close()
	data := make([]byte, b.Size())
	if _, err := io.ReadFull(reader, data); err != nil {
		return types.NewError(errors.New("cannot capture probe body"), types.ErrorCodeReadRequestBodyFailed)
	}
	p.Adaptor, p.Body = a, data
	return nil
}

// PrepareCapabilityRequest runs only the preparation stage. The private helpers
// receive a non-nil output explicitly, never through client-controlled metadata.
// This path has no upstream call, retry, health update, or user settlement.
func PrepareCapabilityRequest(c *gin.Context, info *relaycommon.RelayInfo) (*PreparedCapabilityRequest, error) {
	var prepared PreparedCapabilityRequest
	var err *types.NewAPIError
	info.IsChannelTest = true
	info.CapabilityWire, info.CapabilityInput = nil, nil
	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		err = textHelper(c, info, &prepared)
	case types.RelayFormatOpenAIResponses:
		err = responsesHelper(c, info, &prepared)
	case types.RelayFormatClaude:
		err = claudeHelper(c, info, &prepared)
	case types.RelayFormatGemini:
		err = geminiHelper(c, info, &prepared)
	default:
		return nil, errors.New("unsupported capability probe format")
	}
	if err != nil || prepared.Adaptor == nil {
		return nil, errors.New("cannot prepare capability probe")
	}
	// A synthetic sample only funds one dispatch of the validated bytes.
	// Conversion can arm tool compatibility on the attempt's ChannelMeta.
	// Do not let a channel check or prompt fallback replace this payload.
	info.ToolChatRequest, info.ToolCompatibility = nil, nil
	return &prepared, nil
}
