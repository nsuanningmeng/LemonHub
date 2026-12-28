package dto

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRealtimeUsageDetailAliases(t *testing.T) {
	var usage RealtimeUsage
	require.NoError(t, kitutil.UnmarshalJsonStr(`{"total_tokens":377,"input_tokens":336,"output_tokens":41,"input_tokens_details":{"text_tokens":228,"audio_tokens":108},"output_tokens_details":{"text_tokens":9,"audio_tokens":32}}`, &usage))
	assert.Equal(t, 377, usage.TotalTokens)
	assert.Equal(t, 108, usage.InputTokenDetails.AudioTokens)
	assert.Equal(t, 228, usage.InputTokenDetails.TextTokens)
	assert.Equal(t, 9, usage.OutputTokenDetails.TextTokens)
	assert.Equal(t, 32, usage.OutputTokenDetails.AudioTokens)
	require.NoError(t, kitutil.UnmarshalJsonStr(`{"input_token_details":{"audio_tokens":0},"input_tokens_details":{"audio_tokens":99},"output_token_details":{"text_tokens":8},"output_tokens_details":{"text_tokens":42}}`, &usage))
	assert.Zero(t, usage.InputTokenDetails.AudioTokens)
	assert.Equal(t, 8, usage.OutputTokenDetails.TextTokens)
}
