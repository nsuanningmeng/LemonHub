package gemini

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGemini25EffortSuffixUsesModelBudget(t *testing.T) {
	for _, tc := range []struct {
		model string
		want  int
	}{
		{"gemini-2.5-pro-xhigh", 32768}, {"gemini-2.5-pro-max", 32768}, {"gemini-2.5-pro-high", 24576},
		{"gemini-2.5-flash-max", 24576}, {"gemini-2.5-flash-lite-xhigh", 24576},
	} {
		t.Run(tc.model, func(t *testing.T) {
			info := &convmeta.Values{UpstreamModelName: tc.model, ChannelMetaAttached: true, Options: &convmeta.Options{Gemini: convmeta.GeminiOptions{ThinkingAdapterEnabled: true}}}
			req := &dto.GeminiChatRequest{}
			ApplyThinkingConfig(req, info)
			require.NotNil(t, req.GenerationConfig.ThinkingConfig)
			require.NotNil(t, req.GenerationConfig.ThinkingConfig.ThinkingBudget)
			assert.Equal(t, tc.want, *req.GenerationConfig.ThinkingConfig.ThinkingBudget)
			assert.Empty(t, req.GenerationConfig.ThinkingConfig.ThinkingLevel)
			info.Options.Gemini.ThinkingAdapterEnabled = false
			req = &dto.GeminiChatRequest{}
			ApplyThinkingConfig(req, info)
			assert.Nil(t, req.GenerationConfig.ThinkingConfig)
		})
	}
}

func TestGeminiArgonEffortSuffixUsesSupportedLevels(t *testing.T) {
	for _, tc := range []struct{ suffix, want string }{{"minimal", "low"}, {"low", "low"}, {"medium", "medium"}, {"high", "high"}, {"xhigh", "high"}, {"max", "high"}} {
		info := &convmeta.Values{UpstreamModelName: "gemini-4-argon-" + tc.suffix, ChannelMetaAttached: true, Options: &convmeta.Options{Gemini: convmeta.GeminiOptions{ThinkingAdapterEnabled: true}}}
		req := &dto.GeminiChatRequest{}
		ApplyThinkingConfig(req, info)
		require.NotNil(t, req.GenerationConfig.ThinkingConfig)
		assert.Equal(t, tc.want, req.GenerationConfig.ThinkingConfig.ThinkingLevel)
		assert.Nil(t, req.GenerationConfig.ThinkingConfig.ThinkingBudget)
	}
}

func TestGeminiThinkingLevels(t *testing.T) {
	for _, tc := range []struct{ model, effort, want string }{
		{"gemini-helium", "minimal", "minimal"},
		{"gemini-helium-preview", "max", "xhigh"},
		{"gemini-4-neon-preview", "max", "xhigh"},
		{"gemini-4-hydrogen", "minimal", "low"},
		{"gemini-4-hydrogen-2026", "xhigh", "xhigh"},
		{"gemini-4-carbon", "xhigh", "high"},
		{"gemini-4-carbon", "medium", "medium"},
		{"gemini-3-pro", "high", "high"},
	} {
		t.Run(tc.model+"/"+tc.effort, func(t *testing.T) {
			info := &convmeta.Values{UpstreamModelName: tc.model + "-" + tc.effort, ChannelMetaAttached: true, Options: &convmeta.Options{Gemini: convmeta.GeminiOptions{ThinkingAdapterEnabled: true}}}
			req := &dto.GeminiChatRequest{}
			ApplyThinkingConfig(req, info)
			require.NotNil(t, req.GenerationConfig.ThinkingConfig)
			assert.Equal(t, tc.want, req.GenerationConfig.ThinkingConfig.ThinkingLevel)
			assert.Nil(t, req.GenerationConfig.ThinkingConfig.ThinkingBudget)
			assert.Equal(t, tc.want, info.GetReasoningEffort())
		})
	}
}

func TestGemini4ExplicitThinkingConfigTakesPrecedence(t *testing.T) {
	info := &convmeta.Values{UpstreamModelName: "gemini-4-hydrogen-low", ChannelMetaAttached: true, Options: &convmeta.Options{Gemini: convmeta.GeminiOptions{ThinkingAdapterEnabled: true}}}
	req := &dto.GeminiChatRequest{}
	req.GenerationConfig.ThinkingConfig = &dto.GeminiThinkingConfig{ThinkingLevel: "MAX"}
	ApplyThinkingConfig(req, info)
	require.NotNil(t, req.GenerationConfig.ThinkingConfig)
	assert.Equal(t, "xhigh", req.GenerationConfig.ThinkingConfig.ThinkingLevel)
	assert.False(t, req.GenerationConfig.ThinkingConfig.IncludeThoughts)

	info.UpstreamModelName = "gemini-4-argon"
	req = &dto.GeminiChatRequest{}
	ApplyThinkingConfig(req, info, dto.GeneralOpenAIRequest{ReasoningEffort: "max"})
	require.NotNil(t, req.GenerationConfig.ThinkingConfig)
	assert.Equal(t, "high", req.GenerationConfig.ThinkingConfig.ThinkingLevel)
	req = &dto.GeminiChatRequest{}
	ApplyThinkingConfig(req, info, dto.GeneralOpenAIRequest{})
	assert.Nil(t, req.GenerationConfig.ThinkingConfig)
}

func TestGeminiHeliumEffortAndNativeBudget(t *testing.T) {
	info := &convmeta.Values{UpstreamModelName: "gemini-helium", ChannelMetaAttached: true, Options: &convmeta.Options{Gemini: convmeta.GeminiOptions{ThinkingAdapterEnabled: true}}}
	req := &dto.GeminiChatRequest{}
	chat := dto.GeneralOpenAIRequest{ReasoningEffort: "xhigh"}
	ApplyThinkingConfig(req, info, chat)
	require.NotNil(t, req.GenerationConfig.ThinkingConfig)
	assert.Equal(t, "xhigh", req.GenerationConfig.ThinkingConfig.ThinkingLevel)

	req.GenerationConfig.ThinkingConfig = &dto.GeminiThinkingConfig{ThinkingBudget: new(int)}
	ApplyThinkingConfig(req, info, chat)
	assert.Empty(t, req.GenerationConfig.ThinkingConfig.ThinkingLevel)
	require.NotNil(t, req.GenerationConfig.ThinkingConfig.ThinkingBudget)
	assert.Zero(t, *req.GenerationConfig.ThinkingConfig.ThinkingBudget)
}
