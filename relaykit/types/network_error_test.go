package types

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNetworkMetadataIsPrivateAcrossProtocols(t *testing.T) {
	failure := WithOpenAIError(OpenAIError{
		Message: "failed", Type: "lookup host.invalid: no such host", Param: "private",
		Metadata: []byte(`{"debug":[{"host":"internal","port":1234}]}`),
		Code:     map[string]any{"address": "private"},
	}, 502)
	rendered := failure.ToOpenAIError()
	assert.Equal(t, kitutil.NetworkErrorMessage, rendered.Message)
	assert.Empty(t, rendered.Metadata)
	assert.Empty(t, rendered.Param)
	assert.Equal(t, ErrorCodeBadResponseStatusCode, rendered.Code)
	assert.Equal(t, string(ErrorTypeUpstreamError), rendered.Type)
	claude := failure.ToClaudeError()
	assert.Equal(t, kitutil.NetworkErrorMessage, claude.Message)
	assert.Equal(t, string(ErrorTypeUpstreamError), claude.Type)
	require.NotEmpty(t, failure.Metadata)
	assert.Contains(t, failure.Error(), "internal")
	failure.ApplyUserMessageOverride("Custom notice")
	assert.Equal(t, "Custom notice", failure.ToOpenAIError().Message)
}
