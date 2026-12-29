package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
)

func TestGeminiPriceMetadataWithoutTokenCounting(t *testing.T) {
	for _, maxTokens := range []uint{0, 8000} {
		req := &dto.GeminiChatRequest{GenerationConfig: dto.GeminiChatGenerationConfig{MaxOutputTokens: &maxTokens}}
		assert.Equal(t, req.GetTokenCountMeta().MaxTokens, fastTokenCountMetaForPricing(req).MaxTokens)
	}
}
