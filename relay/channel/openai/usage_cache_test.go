package openai

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenAIUsageCacheAliases(t *testing.T) {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}
	for _, tc := range []struct {
		name, body  string
		read, write int
	}{
		{"step compatible", `{"usage":{"prompt_tokens":1000,"cached_tokens":800,"prompt_tokens_details":{"cache_creation_input_tokens":100}}}`, 800, 100},
		{"canonical count wins", `{"usage":{"prompt_tokens":1000,"cached_tokens":800,"prompt_tokens_details":{"cached_tokens":400}}}`, 400, 0},
		{"explicit zero wins", `{"usage":{"prompt_tokens":1000,"cached_tokens":800,"prompt_tokens_details":{"cached_tokens":0}}}`, 0, 0},
		{"invalid alias ignored", `{"usage":{"prompt_tokens":1000,"cached_tokens":1001}}`, 0, 0},
		{"deepseek compatible", `{"usage":{"prompt_tokens":1000,"prompt_cache_hit_tokens":800}}`, 800, 0},
		{"llama timings", `{"usage":{"prompt_tokens":1000},"timings":{"cache_n":700}}`, 700, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var payload struct {
				Usage dto.Usage `json:"usage"`
			}
			require.NoError(t, common.UnmarshalJsonStr(tc.body, &payload))
			applyUsagePostProcessing(info, &payload.Usage, []byte(tc.body))
			assert.Equal(t, tc.read, payload.Usage.PromptTokensDetails.CachedTokens)
			assert.Equal(t, tc.write, payload.Usage.PromptTokensDetails.CacheCreationTokensTotal())
		})
	}
}
