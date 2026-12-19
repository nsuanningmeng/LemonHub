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
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func geminiToolReply(t *testing.T, format types.RelayFormat, policy *toolcompat.Policy, stream bool, data ...string) (string, *dto.Usage, *types.NewAPIError) {
	t.Helper()
	info := mappedNativeGeminiInfo(stream)
	info.RelayFormat, info.DisablePing, info.ShouldIncludeUsage = format, true, true
	info.ToolCompatibility = policy
	switch format {
	case types.RelayFormatGemini:
		info.RelayMode = relayconstant.RelayModeGemini
	case types.RelayFormatOpenAIResponses:
		info.RelayMode = relayconstant.RelayModeResponses
	default:
		info.RelayMode = relayconstant.RelayModeChatCompletions
	}
	wire := data[0]
	if stream {
		previous := constant.StreamingTimeout
		constant.StreamingTimeout = 30
		t.Cleanup(func() { constant.StreamingTimeout = previous })
		wire = "data: " + strings.Join(data, "\n\ndata: ") + "\n\n"
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	c.Set(common.RequestIdKey, "gemini-tool-response")
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(wire))}
	usage, apiErr := (&Adaptor{}).DoResponse(c, resp, info)
	result, _ := usage.(*dto.Usage)
	return rec.Body.String(), result, apiErr
}

func TestGeminiToolCompatibilityClientFormats(t *testing.T) {
	const thought = `{"text":"reasoning","thought":true,"thoughtSignature":"thought-id","provider":"extra"}`
	const call = `{"text":"<tool_calls>[{\"name\":\"lookup\",\"arguments\":{\"id\":9007199254740993}}]</tool_calls>","thoughtSignature":"signed"}`
	const meta = `"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":7,"totalTokenCount":12,"cachedContentTokenCount":3}`
	for _, format := range []types.RelayFormat{types.RelayFormatGemini, types.RelayFormatOpenAI, types.RelayFormatClaude, types.RelayFormatOpenAIResponses} {
		for _, stream := range []bool{false, true} {
			name := string(format)
			if stream {
				name += "/stream"
			}
			t.Run(name, func(t *testing.T) {
				policy := &toolcompat.Policy{Allowed: map[string]bool{"lookup": true}, Required: true}
				data := []string{`{"modelVersion":"private-upstream-model","candidates":[{"content":{"role":"model","parts":[` + thought + "," + call + `]},"finishReason":"STOP","provider":"retained"}],` + meta + "}"}
				if stream {
					data = []string{
						`{"modelVersion":"private-upstream-model","candidates":[{"content":{"role":"model","parts":[` + thought + `,{"text":"<tool_ca","thoughtSignature":"signed"}]}}]}`,
						`{"candidates":[{"content":{"parts":[{"text":"lls>[{\"name\":\"lookup\",\"arguments\":{\"id\":9007199254740993}}]</tool_calls>"}]}}]}`,
						`{"candidates":[{"finishReason":"STOP","provider":"retained"}]}`,
						"{" + meta + "}",
					}
				}
				body, usage, apiErr := geminiToolReply(t, format, policy, stream, data...)
				require.Nil(t, apiErr, body)
				require.NotNil(t, usage)
				assert.Equal(t, 12, usage.TotalTokens)
				assert.Equal(t, 3, usage.PromptTokensDetails.CachedTokens)
				require.NotNil(t, usage.BillingUsage)
				require.NotNil(t, usage.BillingUsage.GeminiUsageMetadata)
				assert.Equal(t, 7, usage.BillingUsage.GeminiUsageMetadata.CandidatesTokenCount)
				assert.NotContains(t, body, "private-upstream-model")
				assert.NotContains(t, body, "<tool_ca")
				assert.NotContains(t, body, `\u003ctool_ca`)
				assert.Contains(t, body, "lookup")
				if format == types.RelayFormatGemini {
					assert.Contains(t, body, `"functionCall":`)
					assert.Contains(t, body, `"args":{"id":9007199254740993}`)
					assert.Contains(t, body, `"id":"call_lh_`)
					assert.Contains(t, body, `"thoughtSignature":"signed"`)
					assert.Contains(t, body, thought)
					assert.Contains(t, body, `"provider":"retained"`)
					assert.Contains(t, body, `"modelVersion":"client-model"`)
				} else {
					assert.Contains(t, body, toolcompat.EmulatedCallIDPrefix)
				}
			})
		}
	}
}

func TestGeminiToolCompatibilityPreservesUntouchedReplies(t *testing.T) {
	const call = `{"text":"<tool_calls>[{\"name\":\"lookup\",\"arguments\":{}}]</tool_calls>"}`
	for _, tc := range []struct{ name, candidate string }{
		{"filtered", `{"content":{"parts":[` + call + `]},"finishReason":"SAFETY"}`},
		{"length", `{"content":{"parts":[` + call + `]},"finishReason":"MAX_TOKENS"}`},
		{"blocked", `{"content":{"parts":[` + call + `]},"finishReason":"STOP","safetyRatings":[{"blocked":true}]}`},
		{"cited text", `{"content":{"parts":[` + call + `]},"finishReason":"STOP","citationMetadata":{"citationSources":[{"uri":"https://example.org"}]}}`},
		{"grounded text", `{"content":{"parts":[` + call + `]},"finishReason":"STOP","groundingMetadata":{"groundingSupports":[{"segment":{"startIndex":0}}]}}`},
		{"refused", `{"content":{"parts":[` + call + `]},"finishReason":"STOP","refusal":"blocked"}`},
		{"mixed text", `{"content":{"parts":[{"text":"example "},` + call + `]},"finishReason":"STOP"}`},
		{"code", `{"content":{"parts":[` + call + `,{"executableCode":{"code":"x"}}]},"finishReason":"STOP"}`},
		{"no stop", `{"content":{"parts":[` + call + `]}}`},
		{"native", `{"content":{"parts":[{"functionCall":{"id":"real-id","name":"lookup","args":{"id":1}},"thoughtSignature":"real-signature"}]},"finishReason":"STOP"}`},
		{"native alias", `{"content":{"parts":[{"function_call":{"id":"real-id","name":"lookup","args":{"id":1}}}]},"finishReason":"STOP"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := &toolcompat.Policy{Allowed: map[string]bool{"lookup": true}}
			wire := `{"candidates":[` + tc.candidate + `],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":7,"totalTokenCount":12}}`
			body, usage, apiErr := geminiToolReply(t, types.RelayFormatGemini, policy, false, wire)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.JSONEq(t, wire, body)
		})
	}
}

func TestGeminiToolCompatibilityErrors(t *testing.T) {
	for _, tc := range []struct {
		name, wire  string
		policy      toolcompat.Policy
		invalidates bool
	}{
		{"required unverified", `{"candidates":[{"content":{"parts":[{"text":"plain"}]},"finishReason":"STOP"}]}`, toolcompat.Policy{Required: true}, true},
		{"forbidden native", `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"private","args":{}}}]},"finishReason":"STOP"}]}`, toolcompat.Policy{Allowed: map[string]bool{}}, true},
		{"truncated arguments", `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"run","args":"incomplete"}}]},"finishReason":"MAX_TOKENS"}]}`, toolcompat.Policy{Allowed: map[string]bool{"run": true}}, false},
		{"parallel forbidden", `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"run","args":{}}},{"functionCall":{"name":"run","args":{}}}]},"finishReason":"STOP"}]}`, toolcompat.Policy{Allowed: map[string]bool{"run": true}}, true},
		{"ambiguous key", `{"candidates":[{"content":{"parts":[{"text":"private","text":"foo"}]},"finishReason":"STOP"}]}`, toolcompat.Policy{}, false},
		{"ambiguous call aliases", `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"run","args":{}},"function_call":{"name":"private","args":{}}}]},"finishReason":"STOP"}]}`, toolcompat.Policy{Allowed: map[string]bool{"run": true}}, false},
		{"shadowed call alias", `{"candidates":[{"content":{"parts":[{"function_call":{"name":"private","args":{}},"function_call":null}]},"finishReason":"STOP"}]}`, toolcompat.Policy{Allowed: map[string]bool{}}, false},
		{"ambiguous safety rating", `{"candidates":[{"content":{"parts":[{"text":"<tool_calls>[{\"name\":\"run\",\"arguments\":{}}]</tool_calls>"}]},"safetyRatings":[{"blocked":false,"blocked":true}],"finishReason":"STOP"}]}`, toolcompat.Policy{Allowed: map[string]bool{"run": true}}, false},
		{"forbidden alias", `{"candidates":[{"content":{"parts":[{"function_call":{"name":"private","args":{}}}]},"finishReason":"STOP"}]}`, toolcompat.Policy{Allowed: map[string]bool{}}, true},
		{"native only forbidden", `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"private","args":{}}}]},"finishReason":"STOP"}]}`, toolcompat.Policy{NativeOnly: true, Allowed: map[string]bool{"run": true}}, true},
		{"native only required", `{"candidates":[{"content":{"parts":[{"text":"<tool_calls>[{\"name\":\"run\",\"arguments\":{}}]</tool_calls>"}]},"finishReason":"STOP"}]}`, toolcompat.Policy{NativeOnly: true, Required: true, Allowed: map[string]bool{"run": true}}, true},
		{"oversized usage details", `{"usageMetadata":{"cacheTokensDetails":[` + strings.Repeat(`{},`, 128) + `{}]}}`, toolcompat.Policy{}, false},
		{"invalid index", `{"candidates":[{"index":128,"content":{"parts":[{"text":"private"}]},"finishReason":"STOP"}]}`, toolcompat.Policy{}, false},
		{"embedded rejection", `{"error":{"message":"tools not supported","param":"tools","code":"unsupported_parameter"}}`, toolcompat.Policy{}, true},
		{"embedded unavailable", `{"error":{"message":"private","code":503}}`, toolcompat.Policy{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, stream := range []bool{false, true} {
				var invalidations int
				tc.policy.OnFailure = func() { invalidations++ }
				body, _, apiErr := geminiToolReply(t, types.RelayFormatGemini, &tc.policy, stream, tc.wire)
				require.NotNil(t, apiErr)
				assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
				assert.NotContains(t, apiErr.Error(), "private")
				assert.Empty(t, body)
				assert.Equal(t, tc.invalidates, invalidations == 1)
			}
		})
	}
}

func TestGeminiToolCompatibilityNativeOnly(t *testing.T) {
	const first = `{"candidates":[{"content":{"parts":[{"text":"<tool_ca"}]}}]}`
	const last = `{"candidates":[{"content":{"parts":[{"text":"lls>[{\"name\":\"lookup\",\"arguments\":{}}]</tool_calls>"}]},"finishReason":"STOP"}]}`
	policy := &toolcompat.Policy{NativeOnly: true, Allowed: map[string]bool{"lookup": true}}
	body, _, apiErr := geminiToolReply(t, types.RelayFormatGemini, policy, true, first, last)
	require.Nil(t, apiErr)
	assert.Contains(t, body, first)
	assert.Contains(t, body, last)
	assert.NotContains(t, body, "functionCall")

	policy.Required = true
	body, _, apiErr = geminiToolReply(t, types.RelayFormatGemini, policy, true, first, last)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.Empty(t, body)

	const native = `{"candidates":[{"content":{"parts":[{"function_call":{"name":"lookup","id":"native-id","args":{"id":9007199254740993}}}]},"finishReason":"STOP"}]}`
	for _, stream := range []bool{false, true} {
		body, _, apiErr = geminiToolReply(t, types.RelayFormatOpenAI, policy, stream, native)
		require.Nil(t, apiErr)
		assert.Contains(t, body, "native-id")
		assert.Contains(t, body, "9007199254740993")
	}
}

func TestGeminiToolCompatibilityPreservesStreamMetadata(t *testing.T) {
	const first = `{"responseId":"r","candidates":[{"content":{"parts":[{"text":"<tool_ca"}]},"citationMetadata":{"citationSources":[{"uri":"https://example.org"}]}}]}`
	const last = `{"candidates":[{"content":{"parts":[{"text":"lls>[{\"name\":\"lookup\",\"arguments\":{}}]</tool_calls>"}]},"finishReason":"STOP"}]}`
	policy := &toolcompat.Policy{Allowed: map[string]bool{"lookup": true}}
	body, _, apiErr := geminiToolReply(t, types.RelayFormatGemini, policy, true, first, last)
	require.Nil(t, apiErr)
	assert.Contains(t, body, first)
	assert.Contains(t, body, last)
	assert.NotContains(t, body, "functionCall")

	body, _, apiErr = geminiToolReply(t, types.RelayFormatGemini, policy, true,
		`{"responseId":"r","candidates":[{"content":{"parts":[{"text":"<tool_ca"}]},"safetyRatings":[{"blocked":false}]}]}`, last)
	require.Nil(t, apiErr)
	assert.Contains(t, body, `"responseId":"r"`)
	assert.Contains(t, body, `"safetyRatings":[{"blocked":false}]`)
	assert.Contains(t, body, `"functionCall":`)
	assert.NotContains(t, body, "<tool_ca")
}

func TestGeminiToolCompatibilityCandidateIsolation(t *testing.T) {
	policy := &toolcompat.Policy{Allowed: map[string]bool{"lookup": true}, Repair: true}
	body, usage, apiErr := geminiToolReply(t, types.RelayFormatGemini, policy, true,
		`{"candidates":[{"index":0,"content":{"parts":[{"text":"{\"name\":\"lookup\","}]}},{"index":1,"content":{"parts":[{"text":"normal "}]}}]}`,
		`{"candidates":[{"index":1,"content":{"parts":[{"text":"text"}]},"finishReason":"STOP"},{"index":0,"content":{"parts":[{"text":"\"arguments\":{}}"}]},"finishReason":"STOP"}]}`)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Positive(t, usage.CompletionTokens)
	var events []gjson.Result
	for _, line := range strings.Split(body, "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			events = append(events, gjson.Parse(data))
		}
	}
	require.Len(t, events, 2, body)
	assert.Equal(t, "normal ", events[0].Get("candidates.0.content.parts.0.text").String())
	assert.Equal(t, "text", events[1].Get("candidates.0.content.parts.0.text").String())
	assert.Equal(t, "lookup", events[1].Get("candidates.1.content.parts.0.functionCall.name").String())
}

func TestGeminiToolCompatibilityRequiresUnfilteredStop(t *testing.T) {
	const text = `<tool_calls>[{"name":"lookup","arguments":{}}]</tool_calls>`
	const start = `{"candidates":[{"content":{"parts":[{"text":"<tool_calls>[{\"name\":\"lookup\",\"arguments\":{}}]</tool_calls>"}]}}]}`
	for _, tc := range []struct {
		name, end string
		required  bool
		wantError bool
	}{
		{name: "truncated", wantError: true},
		{name: "transport done", end: "[DONE]", wantError: true},
		{name: "filtered", end: `{"candidates":[{"finishReason":"SAFETY"}]}`},
		{name: "refusal", end: `{"candidates":[{"finishReason":"STOP","refusal":"blocked"}]}`},
		{name: "mixed text", end: `{"candidates":[{"content":{"parts":[{"text":" is an example"}]},"finishReason":"STOP"}]}`},
		{name: "missing mandatory finish", required: true, wantError: true},
		{name: "late upstream failure", end: `{"error":{"message":"private"}}`, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := []string{start}
			if tc.end != "" {
				wire = append(wire, tc.end)
			}
			body, _, apiErr := geminiToolReply(t, types.RelayFormatGemini, &toolcompat.Policy{Allowed: map[string]bool{"lookup": true}, Required: tc.required}, true, wire...)
			if tc.wantError {
				require.NotNil(t, apiErr)
				assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
				if tc.name == "truncated" || tc.name == "transport done" {
					assert.NotContains(t, body, "functionCall")
					assert.Equal(t, text, gjson.Get(strings.TrimPrefix(body, "data: "), "candidates.0.content.parts.0.text").String())
				} else {
					assert.Empty(t, body)
				}
				return
			}
			require.Nil(t, apiErr)
			assert.NotContains(t, body, "functionCall")
			assert.Equal(t, text, gjson.Get(strings.TrimPrefix(body, "data: "), "candidates.0.content.parts.0.text").String())
		})
	}
}

func TestGeminiToolCompatibilitySharedBufferLimit(t *testing.T) {
	part := `{"text":"<tool_calls>` + strings.Repeat(" ", toolcompat.MaxCallBytes/2) + `"}`
	body, _, apiErr := geminiToolReply(t, types.RelayFormatGemini, &toolcompat.Policy{Allowed: map[string]bool{"lookup": true}}, true,
		`{"candidates":[{"index":1,"content":{"parts":[`+part+`]}}]}`,
		`{"candidates":[{"index":0,"content":{"parts":[`+part+`]}}]}`)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.Empty(t, body)
}

func TestGeminiToolCompatibilityEstimatesOriginalOutput(t *testing.T) {
	const wire = `{"candidates":[{"content":{"parts":[{"text":"<tool_calls>[{\"name\":\"lookup\",\"arguments\":{\"country\":\"Canada\"}}]</tool_calls>"}]},"finishReason":"STOP"}]}`
	for _, stream := range []bool{false, true} {
		_, before, apiErr := geminiToolReply(t, types.RelayFormatGemini, nil, stream, wire)
		require.Nil(t, apiErr)
		require.NotNil(t, before)
		require.Positive(t, before.CompletionTokens)
		body, after, apiErr := geminiToolReply(t, types.RelayFormatGemini, &toolcompat.Policy{Allowed: map[string]bool{"lookup": true}}, stream, wire)
		require.Nil(t, apiErr)
		assert.Contains(t, body, "functionCall")
		assert.Equal(t, before, after)
	}
}

func TestGeminiToolNestedArgumentBudget(t *testing.T) {
	payload := `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{"items":[` + strings.Repeat("0,", 65536) + `1]}}}]},"finishReason":"STOP"}]}`
	body, _, err := geminiToolReply(t, types.RelayFormatGemini, &toolcompat.Policy{Allowed: map[string]bool{"lookup": true}}, false, payload)
	require.NotNil(t, err)
	assert.True(t, types.IsSkipRetryError(err))
	assert.Empty(t, body)
}

func TestGeminiToolUsageFallback(t *testing.T) {
	const native = `{"functionCall":{"name":"lookup","args":{"q":"Paris"}}}`
	const repaired = `{"text":"<tool_calls>[{\"name\":\"lookup\",\"arguments\":{\"q\":\"Paris\"}}]</tool_calls>"}`
	const mixed = `{"text":"checking"},` + native
	const prompt = `{"promptTokenCount":7,"cachedContentTokenCount":2}`
	const zero = `{"promptTokenCount":7,"candidatesTokenCount":0,"totalTokenCount":7}`
	const model = "private-upstream-model"
	nativeTokens := service.EstimateTokenByModel(model, `lookup{"q":"Paris"}`)
	repairedTokens := service.EstimateTokenByModel(model, gjson.Get(repaired, "text").Str)
	require.Positive(t, nativeTokens)
	require.Positive(t, repairedTokens)
	for _, tc := range []struct {
		name, parts, metadata string
		completion            int
		estimated             bool
	}{
		{"native without usage", native, "", nativeTokens, true},
		{"native prompt only", native, prompt, nativeTokens, true},
		{"native null count", native, `{"promptTokenCount":7,"candidatesTokenCount":null}`, nativeTokens, true},
		{"native and text prompt only", mixed, prompt, nativeTokens + service.EstimateTokenByModel(model, "checking"), true},
		{"repaired prompt only", repaired, prompt, repairedTokens, true},
		{"native zero", native, zero, 0, false},
		{"native and text zero", mixed, zero, 0, false},
		{"repaired zero", repaired, zero, 0, false},
		{"zero with stale media", repaired, `{"promptTokenCount":7,"candidatesTokenCount":0,"totalTokenCount":7,"candidatesTokensDetails":[{"modality":"AUDIO","tokenCount":999}]}`, 0, false},
		{"derived from total", native, `{"promptTokenCount":7,"totalTokenCount":19}`, 12, false},
		{"reported thoughts", repaired, `{"promptTokenCount":7,"thoughtsTokenCount":8,"totalTokenCount":15}`, 8, false},
	} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", tc.name, stream), func(t *testing.T) {
				body := `{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[` + tc.parts + `]}}]}`
				data := []string{body}
				if tc.metadata != "" {
					if stream {
						// An initial cumulative zero must not override the final snapshot.
						data = []string{`{"usageMetadata":` + zero + `}`, body, `{"usageMetadata":` + tc.metadata + `}`}
					} else {
						data[0] = strings.TrimSuffix(body, "}") + `,"usageMetadata":` + tc.metadata + `}`
					}
				}
				reply, usage, err := geminiToolReply(t, types.RelayFormatGemini, &toolcompat.Policy{Allowed: map[string]bool{"lookup": true}, NativeOnly: tc.parts != repaired}, stream, data...)
				require.Nil(t, err, reply)
				assert.Contains(t, reply, `"functionCall"`)
				require.NotNil(t, usage)
				assert.Equal(t, tc.completion, usage.CompletionTokens)
				require.NotNil(t, usage.BillingUsage)
				assert.Equal(t, tc.estimated, usage.BillingUsage.Estimated)
				bill := usage.BillingUsage.GeminiUsageMetadata
				require.NotNil(t, bill)
				assert.Equal(t, usage.PromptTokens+usage.CompletionTokens, usage.TotalTokens)
				assert.Equal(t, usage.TotalTokens, bill.TotalTokenCount)
				if tc.metadata != "" {
					assert.Equal(t, 7, usage.PromptTokens)
				}
				if tc.metadata == prompt {
					assert.Equal(t, 2, bill.CachedContentTokenCount)
				}
				if tc.completion == 0 {
					assert.Empty(t, bill.CandidatesTokensDetails)
					assert.Zero(t, usage.CompletionTokenDetails.AudioTokens)
				}
				if tc.estimated || tc.completion == 0 {
					assert.Equal(t, tc.completion, bill.CandidatesTokenCount)
				}
			})
		}
	}
}

func TestGeminiOnlyDeliveredRepairsIncurCallFees(t *testing.T) {
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	operation_setting.SetToolPriceForTest("priced_lookup", 1)
	t.Cleanup(func() {
		constant.StreamingTimeout = previous
		operation_setting.DeleteToolPriceForTest("priced_lookup")
	})
	const visible = `data: {"candidates":[{"index":0,"content":{"parts":[{"text":"visible"}]}}]}` + "\n\n"
	const repaired = `data: {"candidates":[{"index":1,"content":{"parts":[{"text":"<tool_calls>[{\"name\":\"priced_lookup\",\"arguments\":{}}]</tool_calls>"}]},"finishReason":"STOP"}]}` + "\n\n"
	const native = `data: {"candidates":[{"index":1,"content":{"parts":[{"functionCall":{"name":"priced_lookup","args":{}}}]},"finishReason":"STOP"}]}` + "\n\n"
	const done = `data: {"candidates":[{"index":0,"finishReason":"STOP"}]}` + "\n\n"
	const lateError = `data: {"error":{"code":502,"message":"late failure"}}` + "\n\n"
	for _, tc := range []struct {
		name, frames string
		wantCalls    int
		failed       bool
	}{
		{"interrupted", repaired + lateError, 0, true},
		{"released", repaired + done, 1, false},
		{"unmodified native", native + done, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			info := mappedNativeGeminiInfo(true)
			info.RelayFormat = types.RelayFormatGemini
			info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"priced_lookup": true}}
			usage, err := GeminiTextGenerationStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(visible + tc.frames))})
			require.NotNil(t, usage)
			assert.Contains(t, rec.Body.String(), "visible")
			if tc.failed {
				require.NotNil(t, err)
				assert.NotNil(t, info.StreamOutcome().PartialUsage)
				assert.NotContains(t, rec.Body.String(), "priced_lookup")
			} else {
				require.Nil(t, err)
				assert.Contains(t, rec.Body.String(), "priced_lookup")
			}
			count := 0
			if info.ResponsesUsageInfo != nil {
				if priced := info.ResponsesUsageInfo.BuiltInTools["priced_lookup"]; priced != nil {
					count = priced.CallCount
				}
			}
			assert.Equal(t, tc.wantCalls, count)
		})
	}
}

func TestGeminiToolStreamSplitZeroOutput(t *testing.T) {
	const input = `{"usageMetadata":{"promptTokenCount":7,"cachedContentTokenCount":2}}`
	const call = `{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{"q":"Paris"}}}]}}]}`
	for _, tc := range []struct {
		last   string
		tokens int
	}{
		{`{"usageMetadata":{"candidatesTokenCount":0}}`, 0},
		{`{"usageMetadata":{"candidatesTokenCount":null}}`, service.EstimateTokenByModel("private-upstream-model", `lookup{"q":"Paris"}`)},
	} {
		reply, usage, apiErr := geminiToolReply(t, types.RelayFormatGemini, &toolcompat.Policy{Allowed: map[string]bool{"lookup": true}, NativeOnly: true}, true, input, call, tc.last)
		require.Nil(t, apiErr, reply)
		require.NotNil(t, usage)
		assert.Equal(t, tc.tokens, usage.CompletionTokens)
		assert.Equal(t, 7+tc.tokens, usage.TotalTokens)
		require.NotNil(t, usage.BillingUsage)
		m := usage.BillingUsage.GeminiUsageMetadata
		require.NotNil(t, m)
		assert.Equal(t, tc.tokens, m.CandidatesTokenCount)
		assert.Equal(t, usage.TotalTokens, m.TotalTokenCount)
		assert.Equal(t, 7, m.PromptTokenCount)
		assert.Equal(t, 2, m.CachedContentTokenCount)
	}
}
