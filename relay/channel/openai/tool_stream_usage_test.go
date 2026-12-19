package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestChatToolStreamUsage(t *testing.T) {
	const native = `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"weather","arguments":"{\"city\":"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Paris\"}"}}]},"finish_reason":"tool_calls"}]}

`
	const repaired = `data: {"choices":[{"delta":{"reasoning_content":"Check the weather for the specified city."}}]}

data: {"choices":[{"delta":{"content":"<tool_calls>[{\"name\":\"weather\",\"arguments\":{\"city\":\"Paris\"}}]</tool_calls>"},"finish_reason":"stop"}]}

`
	const zero = `data: {"choices":[],"usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}}` + "\n\n"
	for _, format := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses} {
		for _, tc := range []struct{ name, body, generated string }{
			{"native without usage", native, `weather{"city":"Paris"}`},
			{"explicit zero", native + zero, ""},
			{"repaired with reasoning", repaired, "Check the weather for the specified city." + weatherCallText},
		} {
			t.Run(string(format)+"/"+tc.name, func(t *testing.T) {
				w := httptest.NewRecorder()
				c, info := streamFrameFixture(t, w)
				info.RelayFormat, info.ShouldIncludeUsage = format, true
				info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}
				handle := OaiStreamHandler
				meter := "usage"
				if format == types.RelayFormatOpenAIResponses {
					handle = OaiChatToResponsesStreamHandler
					meter = "response.usage"
				}
				body := tc.body + "data: [DONE]\n\n"
				usage, apiErr := handle(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
				require.Nil(t, apiErr)
				require.NotNil(t, usage)
				require.Contains(t, w.Body.String(), "Paris")
				prompt, completion := 0, 0
				if tc.generated != "" {
					prompt = info.GetEstimatePromptTokens()
					completion = service.EstimateTokenByModel(info.UpstreamModelName, tc.generated)
					require.Positive(t, completion)
				}
				assert.Equal(t, prompt, usage.PromptTokens)
				assert.Equal(t, completion, usage.CompletionTokens)
				assert.Equal(t, prompt+completion, usage.TotalTokens)
				var totals []int64
				for line := range strings.Lines(w.Body.String()) {
					data, ok := strings.CutPrefix(line, "data: ")
					if total := gjson.Get(data, meter+".total_tokens"); ok && total.Exists() {
						totals = append(totals, total.Int())
					}
				}
				assert.Equal(t, []int64{int64(usage.TotalTokens)}, totals)
			})
		}
	}
}

func TestChatToResponsesStreamToolUsageWithoutPolicy(t *testing.T) {
	const body = `data: {"choices":[{"delta":{"reasoning_content":"Check it first."}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"weather","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}

data: [DONE]

`
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.RelayFormat = types.RelayFormatOpenAIResponses
	usage, apiErr := OaiChatToResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Contains(t, w.Body.String(), "weather")
	assert.Equal(t, service.EstimateTokenByModel(info.UpstreamModelName, "Check it first.weather{}"), usage.CompletionTokens)
	assert.Equal(t, usage.PromptTokens+usage.CompletionTokens, usage.TotalTokens)
}

func TestChatToResponsesPartialUsageExcludesUndeliveredTool(t *testing.T) {
	const body = `data: {"choices":[{"delta":{"content":"Delivered text."}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"weather","arguments":"{\"city\":"}}]},"finish_reason":"tool_calls"}]}

data: [DONE]

`
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.RelayFormat = types.RelayFormatOpenAIResponses
	info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}
	_, apiErr := OaiChatToResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.NotNil(t, apiErr)
	assert.Contains(t, w.Body.String(), "Delivered text.")
	assert.NotContains(t, w.Body.String(), "weather")
	partial := info.StreamOutcome().PartialUsage
	require.NotNil(t, partial)
	assert.Equal(t, service.EstimateTokenByModel(info.UpstreamModelName, "Delivered text."), partial.CompletionTokens)
}
