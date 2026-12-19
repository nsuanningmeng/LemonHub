package gemini

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestGeminiOutputLimitOnWire(t *testing.T) {
	const model = "gemini-4-carbon"
	for _, limit := range []*uint{nil, common.GetPointer(uint(0)), common.GetPointer(uint(768))} {
		info := mappedNativeGeminiInfo(false)
		info.UpstreamModelName = model
		a := &Adaptor{}
		chat, err := a.ConvertOpenAIRequest(nil, info, &dto.GeneralOpenAIRequest{
			Model: model, MaxCompletionTokens: limit, Messages: []dto.Message{{Role: "user", Content: "hello"}},
		})
		require.NoError(t, err)
		legacyChat, err := a.ConvertOpenAIRequest(nil, info, &dto.GeneralOpenAIRequest{
			Model: model, MaxTokens: limit, Messages: []dto.Message{{Role: "user", Content: "hello"}},
		})
		require.NoError(t, err)
		claude, err := a.ConvertClaudeRequest(nil, info, &dto.ClaudeRequest{
			Model: model, MaxTokens: limit, Messages: []dto.ClaudeMessage{{Role: "user", Content: "hello"}},
		})
		require.NoError(t, err)
		responses, err := a.ConvertOpenAIResponsesRequest(nil, info, dto.OpenAIResponsesRequest{
			Model: model, MaxOutputTokens: limit, Input: mustGeminiRawMessage(t, "hello"),
		})
		require.NoError(t, err)
		native, err := a.ConvertGeminiRequest(nil, info, &dto.GeminiChatRequest{
			GenerationConfig: dto.GeminiChatGenerationConfig{MaxOutputTokens: limit},
		})
		require.NoError(t, err)
		for source, request := range map[string]any{"chat": chat, "chat max_tokens": legacyChat, "claude": claude, "responses": responses, "native": native} {
			wire, err := common.Marshal(request)
			require.NoError(t, err)
			got := gjson.GetBytes(wire, "generationConfig.maxOutputTokens")
			if limit == nil {
				assert.False(t, got.Exists(), source)
			} else {
				assert.Equal(t, fmt.Sprint(*limit), got.Raw, source)
			}
		}
	}
}

func TestGeminiStreamOutputMetering(t *testing.T) {
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previous })
	const answer = `data: {"candidates":[{"content":{"parts":[{"text":"answer"}]},"finishReason":"STOP"}]}` + "\n\n"
	const measuredPrompt = `data: {"usageMetadata":{"promptTokenCount":44170,"cachedContentTokenCount":17,"promptTokensDetails":[{"modality":"IMAGE","tokenCount":200}],"cacheTokensDetails":[{"modality":"IMAGE","tokenCount":17}],"totalTokenCount":44170}}` + "\n\n"
	for _, tc := range []struct {
		name, first, last            string
		prompt, completion           int
		included, estimated, overrun bool
	}{
		{"separate counts", measuredPrompt, `{"candidatesTokenCount":652,"thoughtsTokenCount":632,"totalTokenCount":45454}`, 44170, 1284, false, false, true},
		{"thoughts already counted", measuredPrompt, `{"promptTokenCount":44170,"candidatesTokenCount":1056,"thoughtsTokenCount":1024,"totalTokenCount":45226}`, 44170, 1056, true, false, true},
		{"total alone with local prompt", "", `{"totalTokenCount":45454}`, 44000, 1454, false, true, false},
		{"cumulative frame supersedes earlier counts", `data: {"usageMetadata":{"promptTokenCount":44170,"candidatesTokenCount":510,"thoughtsTokenCount":190,"totalTokenCount":44870}}` + "\n\n", `{"promptTokenCount":44170,"candidatesTokenCount":550,"thoughtsTokenCount":200,"totalTokenCount":44920}`, 44170, 750, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info := mappedNativeGeminiInfo(true)
			info.SetEstimatePromptTokens(44000)
			info.RelayFormat, info.ShouldIncludeUsage = types.RelayFormatOpenAI, true
			info.Request = &dto.GeneralOpenAIRequest{MaxTokens: common.GetPointer(uint(768))}
			wire := tc.first + answer + `data: {"usageMetadata":` + tc.last + "}\n\n"
			usage, apiErr := GeminiChatStreamHandler(c, info, &http.Response{
				StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(wire)),
			})
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, tc.prompt, usage.PromptTokens)
			assert.Equal(t, tc.completion, usage.CompletionTokens)
			assert.Contains(t, recorder.Body.String(), fmt.Sprintf(`"completion_tokens":%d`, tc.completion))
			require.NotNil(t, usage.BillingUsage)
			assert.Equal(t, tc.estimated, usage.BillingUsage.Estimated)
			bill := usage.BillingUsage.GeminiUsageMetadata
			require.NotNil(t, bill)
			assert.Equal(t, tc.prompt, bill.PromptTokenCount)
			if tc.first == measuredPrompt {
				assert.Equal(t, 17, bill.CachedContentTokenCount)
				assert.Equal(t, 200, usage.PromptTokensDetails.ImageTokens)
				require.Len(t, bill.CacheTokensDetails, 1)
				assert.Equal(t, 17, bill.CacheTokensDetails[0].TokenCount)
			}
			assert.Equal(t, tc.completion, bill.TotalTokenCount-bill.PromptTokenCount)
			assert.Equal(t, tc.overrun, info.StreamOutcome().OutputOverrun)
			other := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, -1, 1)
			log, err := common.Marshal(other)
			require.NoError(t, err)
			evidence := gjson.GetBytes(log, "admin_info.gemini_output_tokens")
			assert.Equal(t, tc.overrun, evidence.Exists())
			if tc.overrun {
				assert.EqualValues(t, 768, evidence.Get("limit").Uint())
				assert.EqualValues(t, tc.completion, evidence.Get("completion").Int())
				assert.EqualValues(t, gjson.Get(tc.last, "candidatesTokenCount").Int(), evidence.Get("candidates").Int())
				assert.EqualValues(t, gjson.Get(tc.last, "thoughtsTokenCount").Int(), evidence.Get("thoughts").Int())
				assert.Equal(t, tc.included, evidence.Get("thoughts_in_candidates").Bool())
				assert.NotContains(t, recorder.Body.String(), "gemini_output_tokens")
			}
			info.ResetStreamOutcome()
			assert.False(t, info.StreamOutcome().OutputOverrun)
			assert.Nil(t, info.StreamOutcome().GeminiOutputTokens)
		})
	}
}

func TestGeminiStreamSplitOutputCountersRequireMatchingTotal(t *testing.T) {
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previous })
	const thinking = `data: {"candidates":[{"content":{"parts":[{"thought":true,"text":"thinking"}]}}],"usageMetadata":{"promptTokenCount":44170,"thoughtsTokenCount":632,"totalTokenCount":44802}}` + "\n\n"
	const visible = `data: {"candidates":[{"content":{"parts":[{"text":"answer"}]},"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":652,"totalTokenCount":%d}}` + "\n\n"
	for _, tc := range []struct {
		name              string
		total, completion int
	}{
		{"split", 45454, 1284},
		{"updated cumulative output", 44822, 652},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			info := mappedNativeGeminiInfo(true)
			info.Request = &dto.GeminiChatRequest{GenerationConfig: dto.GeminiChatGenerationConfig{MaxOutputTokens: common.GetPointer(uint(768))}}
			wire := thinking + fmt.Sprintf(visible, tc.total)
			usage, err := GeminiTextGenerationStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(wire))})
			require.Nil(t, err)
			require.NotNil(t, usage)
			assert.Equal(t, tc.completion, usage.CompletionTokens)
			assert.Equal(t, tc.total, usage.TotalTokens)
			assert.Equal(t, tc.completion > 768, info.StreamOutcome().OutputOverrun)
		})
	}
}

func TestGeminiTotalOnlyEstimatesWithinReportedUsage(t *testing.T) {
	const answer = "My short answer"
	const raw = `{"candidates":[{"content":{"parts":[{"text":"My short answer"}]},"finishReason":"STOP"}],"usageMetadata":{"totalTokenCount":45454,"toolUsePromptTokenCount":5}}`
	for _, estimate := range []int{0, 59600} {
		t.Run(fmt.Sprint(estimate), func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			info := mappedNativeGeminiInfo(false)
			info.SetEstimatePromptTokens(estimate)
			info.Request = &dto.GeminiChatRequest{GenerationConfig: dto.GeminiChatGenerationConfig{MaxOutputTokens: common.GetPointer(uint(768))}}
			usage, err := GeminiTextGenerationHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(raw))})
			require.Nil(t, err)
			require.NotNil(t, usage)
			output := service.EstimateTokenByModel(info.UpstreamModelName, answer)
			assert.Positive(t, output)
			assert.Equal(t, output, usage.CompletionTokens)
			assert.Equal(t, 45454-output, usage.PromptTokens)
			assert.Equal(t, 45454, usage.TotalTokens)
			require.NotNil(t, usage.BillingUsage)
			assert.True(t, usage.BillingUsage.Estimated)
			m := usage.BillingUsage.GeminiUsageMetadata
			require.NotNil(t, m)
			assert.Equal(t, 5, m.ToolUsePromptTokenCount)
			assert.Equal(t, 45454-output-5, m.PromptTokenCount)
			assert.Equal(t, output, m.CandidatesTokenCount)
			assert.False(t, info.StreamOutcome().OutputOverrun)
		})
	}
}
