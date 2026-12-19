package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const weatherCallText = `<tool_calls>[{"name":"weather","arguments":{"city":"Paris"}}]</tool_calls>`

func TestToolCompatibilityChatResponse(t *testing.T) {
	for _, tc := range []struct {
		name, content, reason           string
		required, wantError, invalidate bool
	}{
		{name: "auto answer", content: "Looks good", reason: "stop"},
		{name: "required missing", content: "Looks good", reason: "stop", required: true, wantError: true, invalidate: true},
		{name: "filtered", content: weatherCallText, reason: "content_filter", required: true},
		{name: "truncated", content: weatherCallText, reason: "length"},
		{name: "invalid target", content: `<tool_calls>[{"name":"unknown","arguments":{}}]</tool_calls>`, reason: "stop", invalidate: true},
		{name: "example", content: "For instance, " + weatherCallText, reason: "stop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.IsStream = false
			invalidations := 0
			info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, Required: tc.required, OnFailure: func() { invalidations++ }}
			body, err := common.Marshal(dto.OpenAITextResponse{
				Choices: []dto.OpenAITextResponseChoice{{Message: dto.Message{Role: "assistant", Content: tc.content}, FinishReason: tc.reason}},
				Usage:   dto.Usage{PromptTokens: 7, CompletionTokens: 9, TotalTokens: 16},
			})
			require.NoError(t, err)
			_, apiErr := OpenaiHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))})
			if tc.invalidate {
				assert.Equal(t, 1, invalidations)
			} else {
				assert.Zero(t, invalidations)
			}
			if tc.wantError {
				require.NotNil(t, apiErr)
				assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
				assert.Empty(t, w.Body.String())
				return
			}
			require.Nil(t, apiErr)
			assert.Equal(t, tc.content, gjson.Get(w.Body.String(), "choices.0.message.content").String())
			assert.Equal(t, tc.reason, gjson.Get(w.Body.String(), "choices.0.finish_reason").String())
			assert.False(t, gjson.Get(w.Body.String(), "choices.0.message.tool_calls").Exists())
		})
	}
}

func TestChatToResponsesEmulatedFunction(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.RelayFormat, info.IsStream = types.RelayFormatOpenAIResponses, false
	info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}
	body := `{"model":"gpt-test","choices":[{"message":{"role":"assistant","content":"<tool_calls>[{\"name\":\"weather\",\"arguments\":{\"city\":\"Paris\"}}]</tool_calls>"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":7,"total_tokens":12}}`
	usage, apiErr := OaiChatToResponsesHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, apiErr)
	assert.Equal(t, 12, usage.TotalTokens)
	output := gjson.Get(w.Body.String(), "output.0")
	assert.Equal(t, "function_call", output.Get("type").String())
	assert.Equal(t, "weather", output.Get("name").String())
	assert.NotEmpty(t, output.Get("call_id").String())
	assert.JSONEq(t, `{"city":"Paris"}`, output.Get("arguments").String())
}

func TestChatToolCompatibilityStream(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatClaude, types.RelayFormatOpenAIResponses, types.RelayFormatGemini} {
		t.Run(string(format), func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.RelayFormat = format
			info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, Parallel: true}
			frames := []string{
				`{"id":"a","model":"gpt-test","choices":[{"index":0,"delta":{"content":"<to"}}]}`,
				`{"id":"a","model":"gpt-test","choices":[{"index":0,"delta":{"content":"ol_calls>[{\"name\":\"weather\",\"arguments\":{\"city\":\"Paris\"}},"}}]}`,
				`{"id":"a","model":"gpt-test","choices":[{"index":0,"delta":{"content":"{\"name\":\"weather\",\"arguments\":{\"city\":\"Lyon\"}}]</tool_calls>"}}]}`,
				`{"id":"a","model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop","vendor":123}],"usage":{"prompt_tokens":6,"completion_tokens":7,"total_tokens":13}}`,
				`[DONE]`,
			}
			resp := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("data: " + strings.Join(frames, "\n\ndata: ") + "\n\n"))}
			handle := OaiStreamHandler
			if format == types.RelayFormatOpenAIResponses {
				handle = OaiChatToResponsesStreamHandler
			}
			usage, apiErr := handle(c, info, resp)
			require.Nil(t, apiErr)
			assert.Equal(t, 13, usage.TotalTokens)
			body := w.Body.String()
			assert.NotContains(t, body, "ol_calls>")
			assert.NotContains(t, body, "ol_calls\\u003e")
			assert.Contains(t, body, "Paris")
			assert.Contains(t, body, "Lyon")
			switch format {
			case types.RelayFormatOpenAI:
				assert.Equal(t, 1, strings.Count(body, "[DONE]"))
				assert.NotContains(t, body, `"usage"`)
				assert.Equal(t, 1, strings.Count(body, `"finish_reason":"tool_calls"`))
				var calls []dto.ToolCallResponse
				for _, line := range strings.Split(body, "\n") {
					if !strings.Contains(line, `"finish_reason":"tool_calls"`) {
						continue
					}
					chunk := strings.TrimPrefix(line, "data: ")
					assert.EqualValues(t, 123, gjson.Get(chunk, "choices.0.vendor").Int())
					require.NoError(t, common.UnmarshalJsonStr(gjson.Get(chunk, "choices.0.delta.tool_calls").Raw, &calls))
				}
				require.Len(t, calls, 2)
				assert.NotEmpty(t, calls[0].ID)
				assert.NotEqual(t, calls[0].ID, calls[1].ID)
				for i, tc := range calls {
					require.NotNil(t, tc.Index)
					assert.Equal(t, i, *tc.Index)
					assert.Equal(t, "weather", tc.Function.Name)
				}
			case types.RelayFormatClaude:
				assert.Equal(t, 2, strings.Count(body, `"type":"tool_use"`))
				assert.Contains(t, body, `"stop_reason":"tool_use"`)
			case types.RelayFormatOpenAIResponses:
				assert.Contains(t, body, `"type":"response.completed"`)
				assert.Equal(t, 2, strings.Count(body, `"type":"response.function_call_arguments.done"`))
			case types.RelayFormatGemini:
				assert.Equal(t, 2, strings.Count(body, `"functionCall"`))
			}
		})
	}
}

func TestChatToolCompatibilityTerminal(t *testing.T) {
	for _, tc := range []struct {
		name, text, terminal string
		call                 bool
	}{
		{"done only", weatherCallText, "data: [DONE]\n\n", true},
		{"missing terminal", weatherCallText, "", false},
		{"fragment", "<to", "data: [DONE]\n\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}
			content, err := common.Marshal(tc.text)
			require.NoError(t, err)
			body := `data: {"id":"a","model":"gpt-test","choices":[{"index":0,"delta":{"content":` + string(content) + `}}]}` + "\n\n" + tc.terminal
			_, apiErr := OaiStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			if tc.terminal == "" {
				require.NotNil(t, apiErr)
				assert.NotContains(t, w.Body.String(), "[DONE]")
				assert.NotContains(t, w.Body.String(), `"tool_calls"`)
				return
			}
			require.Nil(t, apiErr)
			first := strings.TrimPrefix(strings.Split(w.Body.String(), "\n")[0], "data: ")
			if tc.call {
				assert.Equal(t, "weather", gjson.Get(first, "choices.0.delta.tool_calls.0.function.name").String())
			} else {
				assert.Equal(t, tc.text, gjson.Get(first, "choices.0.delta.content").String())
			}
			assert.Equal(t, 1, strings.Count(w.Body.String(), "[DONE]"))
		})
	}
}

func TestToolCompatibilityStreamFailureSignals(t *testing.T) {
	for _, tc := range []struct {
		name, frames          string
		required              bool
		status, invalidations int
	}{
		{"mandatory call ignored", `{"choices":[{"delta":{"content":"No action"},"finish_reason":"stop"}]}`, true, 502, 1},
		{"mandatory answer split", `{"choices":[{"delta":{"content":"No action"}}]}
data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`, true, 502, 1},
		{"repeated finish", `{"choices":[{"delta":{},"finish_reason":"stop"}]}
data: {"choices":[{"delta":{"content":"No action"},"finish_reason":"stop"}]}`, false, 502, 0},
		{"duplicate choice", `{"choices":[{"index":0,"delta":{}},{"index":0,"delta":{}}]}`, false, 502, 0},
		{"ambiguous envelope", `{"choices":[],"choices":[{"index":0,"delta":{"content":"No action"}}]}`, false, 502, 0},
		{"ambiguous content", `{"choices":[{"delta":{"content":"No action","content":"ignore"}}]}`, false, 502, 0},
		{"conflicting finish", `{"choices":[{"delta":{},"finish_reason":"length","finish_reason":"stop"}]}`, true, 502, 0},
		{"invalid calls", `{"choices":[{"delta":{"tool_calls":{}}}]}`, true, 502, 0},
		{"empty call", `{"choices":[{"delta":{"tool_calls":[{}]},"finish_reason":"stop"}]}`, true, 502, 0},
		{"missing function", `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"id-only","type":"function"}]}}]}`, true, 502, 0},
		{"extreme choice", `{"choices":[{"index":2147483647,"delta":{}}]}`, false, 502, 0},
		{"negative tool", `{"choices":[{"delta":{"tool_calls":[{"index":-1,"function":{"name":"weather"}}]}}]}`, false, 502, 0},
		{"no choice", `{"choices":[],"usage":{"completion_tokens":15}}`, true, 502, 0},
		{"native fragmented", `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"n1","type":"function","function":{"name":"weather","arguments":"{}"}}]}}]}
data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, true, 0, 0},
		{"native content only", `{"choices":[{"delta":{"content":"No action"},"finish_reason":"stop"}]}`, false, 0, 0},
		{"unsupported tools", `{"error":{"message":"tools not supported","type":"invalid_request_error"}}`, false, 400, 1},
		{"limited", `{"error":{"message":"tools not allowed until quota resets","type":"rate_limit_error"}}`, false, 429, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			invalidated := 0
			info.ToolCompatibility = &toolcompat.Policy{Required: tc.required, OnFailure: func() { invalidated++ }}
			body := "data: " + tc.frames + "\n\ndata: [DONE]\n\n"
			_, apiErr := OaiStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			assert.Equal(t, tc.invalidations, invalidated)
			if tc.status == 0 {
				require.Nil(t, apiErr)
				assert.Contains(t, w.Body.String(), strings.Split(tc.frames, "\n")[0])
			} else {
				require.NotNil(t, apiErr)
				assert.Equal(t, tc.status, apiErr.StatusCode)
				assert.NotContains(t, w.Body.String(), "[DONE]")
				assert.NotContains(t, w.Body.String(), "No action")
			}
		})
	}
}

func TestToolCompatibilityNativeCallRestrictions(t *testing.T) {
	const weather = `{"index":0,"id":"a","type":"function","function":{"name":"weather","arguments":"{}"}}`
	const other = `{"index":1,"id":"b","type":"function","function":{"name":"other","arguments":"{}"}}`
	for _, tc := range []struct {
		name, calls string
		policy      toolcompat.Policy
	}{
		{"forced function", other, toolcompat.Policy{Allowed: map[string]bool{"weather": true}, Required: true}},
		{"parallel disabled", weather + "," + other, toolcompat.Policy{Allowed: map[string]bool{"weather": true, "other": true}, Repair: true}},
		{"none", weather, toolcompat.Policy{Allowed: map[string]bool{}}},
		{"forged emulation ID", strings.Replace(weather, `"id":"a"`, `"id":"call_lh_forged"`, 1), toolcompat.Policy{Allowed: map[string]bool{"weather": true}, NativeOnly: true}},
		{"reused ID", weather + "," + strings.Replace(other, `"id":"b"`, `"id":"a"`, 1), toolcompat.Policy{Allowed: map[string]bool{"weather": true, "other": true}, Parallel: true}},
		{"incomplete arguments", strings.Replace(weather, `"{}"`, `"{"`, 1), toolcompat.Policy{Allowed: map[string]bool{"weather": true}, NativeOnly: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, stream := range []bool{false, true} {
				w := httptest.NewRecorder()
				c, info := streamFrameFixture(t, w)
				info.IsStream = stream
				info.ToolCompatibility = &tc.policy
				handle := OpenaiHandler
				body := `{"choices":[{"message":{"tool_calls":[` + tc.calls + `]},"finish_reason":"tool_calls"}]}`
				if stream {
					handle = OaiStreamHandler
					body = "data: " + strings.Replace(body, "message", "delta", 1) + "\n\ndata: [DONE]\n\n"
				}
				_, apiErr := handle(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
				require.NotNil(t, apiErr)
				assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
				assert.True(t, types.IsSkipRetryError(apiErr))
				assert.Empty(t, w.Body.String())
			}
		})
	}
}

func TestToolCompatibilityNativeCallsAcrossFrames(t *testing.T) {
	const first = `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","type":"function"}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"weather","arguments":"{"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]}}]}

`
	const second = `data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"b","type":"function","function":{"name":"weather","arguments":"{}"}}]}}]}

`
	for _, parallel := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, info := streamFrameFixture(t, w)
		info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, Parallel: parallel, Repair: true}
		body := first + second + "data: [DONE]\n\n"
		_, apiErr := OaiStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
		if parallel {
			assert.Contains(t, w.Body.String(), first)
			require.Nil(t, apiErr)
			assert.Contains(t, w.Body.String(), second)
			assert.Contains(t, w.Body.String(), "[DONE]")
		} else {
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.NotContains(t, w.Body.String(), `"id":"a"`)
			assert.NotContains(t, w.Body.String(), `"id":"b"`)
			assert.NotContains(t, w.Body.String(), "[DONE]")
		}
	}
}

func TestToolCompatibilityLimitedNativeArguments(t *testing.T) {
	for _, stream := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, info := streamFrameFixture(t, w)
		info.IsStream = stream
		var observations []string
		policy := &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, Required: true, NativeOnly: true, OnObservation: func(reason string) { observations = append(observations, reason) }}
		info.ToolCompatibility = policy
		const message = `{"tool_calls":[{"index":0,"id":"unfinished","type":"function","function":{"name":"weather","arguments":"{"}}]}`
		const usageJSON = `"usage":{"prompt_tokens":22,"completion_tokens":7,"total_tokens":29}`
		body := `{"choices":[{"message":` + message + `,"finish_reason":"length"}],` + usageJSON + `}`
		handle := OpenaiHandler
		if stream {
			handle = OaiStreamHandler
			body = `data: {"choices":[{"delta":` + message + `}]}

data: {"choices":[{"delta":{},"finish_reason":"length"}],` + usageJSON + `}

data: [DONE]

`
		}
		usage, apiErr := handle(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 7, usage.CompletionTokens)
		assert.NotContains(t, w.Body.String(), "unfinished")
		assert.Contains(t, w.Body.String(), "length")
		policy.CommitObservation()
		assert.Empty(t, observations)
	}
}

func TestToolCompatibilityRequiredTextHeldUntilCall(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses} {
		t.Run(string(format), func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.RelayFormat = format
			invalidations := 0
			info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, Required: true, OnFailure: func() { invalidations++ }}
			body := `data: {"choices":[{"delta":{"content":"ordinary answer"}}]}

data: {"choices":[{"delta":{"content":" more"}}]}

data: [DONE]

`
			handle := OaiStreamHandler
			if format == types.RelayFormatOpenAIResponses {
				handle = OaiChatToResponsesStreamHandler
			}
			_, apiErr := handle(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.Equal(t, 1, invalidations)
			assert.Empty(t, w.Body.String())
		})
	}
}

func TestToolCompatibilityKeepsMixedChoicesIndependent(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.IsStream = false
	info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}
	content, err := common.Marshal(weatherCallText)
	require.NoError(t, err)
	body := `{"vendor":"unchanged","choices":[
		{"index":2,"message":{"content":"plain answer"},"finish_reason":"stop"},
		{"index":0,"message":{"content":` + string(content) + `,"trace":"kept"},"finish_reason":"stop"},
		{"index":1,"message":{"content":null,"tool_calls":[{"id":"native","type":"function","function":{"name":"weather","arguments":"{}"}}]},"finish_reason":"tool_calls"}
	],"usage":{"prompt_tokens":5,"completion_tokens":7,"total_tokens":12}}`
	_, apiErr := OpenaiHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, apiErr)
	result := gjson.Parse(w.Body.String())
	assert.Equal(t, "unchanged", result.Get("vendor").Str)
	assert.Equal(t, "plain answer", result.Get("choices.0.message.content").Str)
	assert.Equal(t, "kept", result.Get("choices.1.message.trace").Str)
	assert.Equal(t, "tool_calls", result.Get("choices.1.finish_reason").Str)
	assert.Equal(t, "weather", result.Get("choices.1.message.tool_calls.0.function.name").Str)
	assert.Equal(t, "native", result.Get("choices.2.message.tool_calls.0.id").Str)
}

func TestToolCompatibilityPendingBudgetSharedAcrossChoices(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	invalidations := 0
	info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, OnFailure: func() { invalidations++ }}
	// The first choice is a complete marker. Neither choice can be promoted
	// at [DONE] when the second would exceed the aggregate storage limit.
	first, err := common.Marshal(weatherCallText + strings.Repeat(" ", 1<<19))
	require.NoError(t, err)
	body := `data: {"choices":[{"index":0,"delta":{"content":` + string(first) + `}},{"index":1,"delta":{"content":"<tool_calls>` + strings.Repeat("x", 1<<19) + `"}}]}` + "\n\ndata: [DONE]\n\n"
	_, apiErr := OaiStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.Zero(t, w.Body.Len())
	assert.Zero(t, invalidations)
}

func TestToolCompatibilityRejectsOversizedResponse(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.IsStream = false
	info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}
	body := `{"choices":[{"message":{"content":"` + strings.Repeat("x", 16<<20) + `"},"finish_reason":"stop"}]}`
	_, apiErr := OpenaiHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.Zero(t, w.Body.Len())
}

func TestToolCompatibilityOversizedStreamIsNotRetried(t *testing.T) {
	// On an oversized line bufio.Scanner may also report a final partial
	// JSON frame. Its parse error must not mask the non-retryable read error.
	body := `data: {"choices":[{"delta":{"content":"` + strings.Repeat("x", 16<<20) + `"},"finish_reason":"stop"}]}`
	for _, format := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses} {
		t.Run(string(format), func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.RelayFormat = format
			info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}
			handle := OaiStreamHandler
			if format == types.RelayFormatOpenAIResponses {
				handle = OaiChatToResponsesStreamHandler
			}
			_, apiErr := handle(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.True(t, types.IsSkipRetryError(apiErr))
			assert.Zero(t, w.Body.Len())
		})
	}
}

func TestToolCompatibilityEstimatedUsageUsesUpstreamText(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.RelayFormat, info.RelayMode = types.RelayFormatGemini, relayconstant.RelayModeGemini
	info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}
	text, err := common.Marshal(weatherCallText)
	require.NoError(t, err)
	body := `data: {"choices":[{"delta":{"content":` + string(text) + `},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"
	usage, apiErr := OaiStreamHandler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Contains(t, w.Body.String(), `"functionCall"`)
	assert.Positive(t, usage.CompletionTokens)
	assert.Equal(t, service.EstimateTokenByModel(info.UpstreamModelName, weatherCallText), usage.CompletionTokens)
}

func TestToolCompatibilityThinkingTransitionDoesNotRepeatCall(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.ChannelSetting.ThinkingToContent = true
	info.ShouldIncludeUsage = true
	info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}
	content, err := common.Marshal(weatherCallText)
	require.NoError(t, err)
	body := `data: {"choices":[{"delta":{"reasoning_content":"thinking"}}]}

data: {"choices":[{"delta":{"content":` + string(content) + `},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}

data: [DONE]

`
	_, apiErr := OaiStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, apiErr)
	result := w.Body.String()
	assert.Equal(t, 1, strings.Count(result, `"finish_reason":"tool_calls"`))
	assert.Equal(t, 1, strings.Count(result, `"name":"weather"`))
	assert.Equal(t, 1, strings.Count(result, `"total_tokens":3`))
	assert.Contains(t, result, "/think")
}

func TestChatToolCompatibilityRefusalNeverReleasesNativeCall(t *testing.T) {
	const call = `{"tool_calls":[{"id":"blocked-id","type":"function","function":{"name":"weather","arguments":"{}"}}]}`
	for _, stream := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, info := streamFrameFixture(t, w)
		info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}
		info.IsStream = stream
		handle := OpenaiHandler
		body := `{"choices":[{"message":{"refusal":"denied",` + call[1:] + `,"finish_reason":"stop"}]}`
		if stream {
			handle = OaiStreamHandler
			body = `data: {"choices":[{"delta":` + call + `}]}` + "\n\n" + `data: {"choices":[{"delta":{"refusal":"denied"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"
		}
		_, err := handle(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
		require.Nil(t, err)
		assert.Contains(t, w.Body.String(), "denied")
		assert.NotContains(t, w.Body.String(), "blocked-id")
	}
}

func TestNativeToolCompletionUsageAndMalformedMetering(t *testing.T) {
	const choices = `"choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"weather","arguments":"{\"city\":\"Paris\"}"}}]},"finish_reason":"tool_calls"}]`
	for _, tc := range []struct{ name, field string }{
		{"absent", ""},
		{"explicit zero", `,"usage":{"prompt_tokens":3,"completion_tokens":0,"total_tokens":3}`},
		{"malformed", `,"usage":{"completion_tokens":"bad"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, converted := range []bool{false, true} {
				w := httptest.NewRecorder()
				c, info := streamFrameFixture(t, w)
				info.IsStream = false
				info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, NativeOnly: true}
				body := "{" + choices + tc.field + "}"
				handler := OpenaiHandler
				if converted {
					info.RelayFormat = types.RelayFormatOpenAIResponses
					handler = OaiChatToResponsesHandler
				}
				usage, err := handler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
				if tc.name == "malformed" {
					require.NotNil(t, err)
					assert.Equal(t, http.StatusBadGateway, err.StatusCode)
					assert.Equal(t, "invalid_tool", info.StreamOutcome().ResponseFailure)
					assert.Nil(t, usage)
					assert.Empty(t, w.Body.String())
					continue
				}
				require.Nil(t, err)
				require.NotNil(t, usage)
				expected := 0
				if tc.field == "" {
					expected = service.CountTextToken(`weather{"city":"Paris"}`, info.UpstreamModelName)
					require.Positive(t, expected)
				}
				assert.Equal(t, expected, usage.CompletionTokens)
				assert.Equal(t, 3+expected, usage.TotalTokens)
				if !converted {
					assert.EqualValues(t, expected, gjson.Get(w.Body.String(), "usage.completion_tokens").Int())
				}
			}
		})
	}
}

func TestResponsesNativeToolUsageOnChatConversion(t *testing.T) {
	const snapshot = `{"status":"completed","output":[{"type":"function_call","id":"fc_native","call_id":"native","name":"weather","arguments":"{\"city\":\"Paris\"}"}]}`
	for _, buffered := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, info := streamFrameFixture(t, w)
		info.IsStream = false
		info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, NativeOnly: true}
		handler := OaiResponsesToChatHandler
		body := snapshot
		if buffered {
			handler = OaiResponsesToChatBufferedStreamHandler
			body = `data: {"type":"response.completed","response":` + snapshot + "}\n\n"
		}
		usage, err := handler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
		require.Nil(t, err)
		require.NotNil(t, usage)
		assert.Equal(t, service.CountTextToken(`{"city":"Paris"}`, info.UpstreamModelName), usage.CompletionTokens)
		assert.Equal(t, 3+usage.CompletionTokens, usage.TotalTokens)
		assert.Contains(t, w.Body.String(), "Paris")
	}
}
