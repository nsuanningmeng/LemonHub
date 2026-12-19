package gemini

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiInvalidGenerationNeverCompletes(t *testing.T) {
	const thought = `{"candidates":[{"content":{"parts":[{"thought":true,"text":"thinking"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":22125,"candidatesTokenCount":1056,"thoughtsTokenCount":1024,"totalTokenCount":24205}}`
	const empty = `{"candidates":[{"content":{"parts":[{"text":"   "}]},"finishReason":"STOP"}]}`
	const delta = `{"candidates":[{"content":{"parts":[{"text":"partial"}]}}]}`
	const failure = `{"error":{"code":502,"message":"private upstream detail"}}`
	const stop = `{"candidates":[{"finishReason":"STOP"}]}`
	for _, format := range []types.RelayFormat{types.RelayFormatGemini, types.RelayFormatOpenAI, types.RelayFormatClaude, types.RelayFormatOpenAIResponses} {
		t.Run(string(format), func(t *testing.T) {
			for _, tc := range []struct {
				name   string
				stream bool
				data   []string
			}{
				{"only reasoning", false, []string{thought}},
				{"only reasoning stream", true, []string{thought, "[DONE]"}},
				{"empty stop", false, []string{empty}},
				{"empty stream", true, []string{empty}},
				{"no usage or finish", true, []string{`{"candidates":[{"content":{"parts":[]}}]}`}},
				{"error", false, []string{failure}},
				{"error stream", true, []string{failure, "[DONE]"}},
				{"premature EOF", true, []string{delta}},
				{"late error after stop", true, []string{delta, stop, failure, "[DONE]"}},
				{"malformed frame", true, []string{delta, "{", "[DONE]"}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					body, _, apiErr := geminiToolReply(t, format, nil, tc.stream, tc.data...)
					require.NotNil(t, apiErr, body)
					assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
					assert.True(t, types.IsSkipRetryError(apiErr))
					assert.NotContains(t, apiErr.Error(), "private upstream detail")
					for _, forbidden := range []string{"private upstream detail", `"finish_reason":"stop"`, `"finishReason":"STOP"`, "message_stop", "response.completed", "[DONE]"} {
						assert.NotContains(t, body, forbidden)
					}
					if tc.data[0] == delta {
						assert.Contains(t, body, "partial")
					}
				})
			}
		})
	}
}

func TestGeminiCompletionCountsRespectReportedTotal(t *testing.T) {
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previous })
	for _, tc := range []struct {
		total string
		want  int
	}{
		{"24205", 2080}, // The two counts are disjoint.
		{"23181", 1056}, // This provider includes thoughts in candidates.
	} {
		t.Run(tc.total, func(t *testing.T) {
			const prefix = `data: {"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":22125,"candidatesTokenCount":1056,"thoughtsTokenCount":1024,"totalTokenCount":`
			body := prefix + tc.total + "}}\n\n"
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			info := mappedNativeGeminiInfo(true)
			limit := uint(768)
			info.Request = &dto.GeminiChatRequest{GenerationConfig: dto.GeminiChatGenerationConfig{MaxOutputTokens: &limit}}
			usage, apiErr := GeminiTextGenerationStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, tc.want, usage.CompletionTokens)
			assert.True(t, info.StreamOutcome().OutputOverrun)
			require.NotNil(t, usage.BillingUsage)
			meta := usage.BillingUsage.GeminiUsageMetadata
			require.NotNil(t, meta)
			assert.Equal(t, tc.want, meta.CandidatesTokenCount+meta.ThoughtsTokenCount)
		})
	}
}

func TestGeminiDeliveryDistinguishesBillingOutcomes(t *testing.T) {
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previous })
	const thought = `data: {"candidates":[{"content":{"parts":[{"thought":true,"text":"reasoning"}]}}]}` + "\n\n"
	const text = `data: {"candidates":[{"content":{"parts":[{"text":"real answer"}]}}]}` + "\n\n"
	const usage = `data: {"usageMetadata":{"promptTokenCount":44172,"candidatesTokenCount":2,"totalTokenCount":44174}}` + "\n\n"
	const stop = `data: {"candidates":[{"finishReason":"STOP"}]}` + "\n\n"
	for _, tc := range []struct {
		name, frames, failure          string
		partial, cancelled, customStop bool
	}{
		{"reasoning cannot fund a local estimate", thought + stop, "reasoning_only", false, false, false},
		{"metadata cannot certify delivery", usage, "abnormal_end", false, false, false},
		{"partial output retains billing snapshot", text + usage, "abnormal_end", true, false, false},
		{"tool not requested", `data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"danger","args":{}}}]},"finishReason":"STOP"}]}`, "invalid_tool", false, false, false},
		{"limited thought", thought + strings.Replace(stop, "STOP", "MAX_TOKENS", 1), "", false, false, false},
		{"safety", strings.Replace(stop, "STOP", "SAFETY", 1), "", false, false, false},
		{"explicit stop", stop, "", false, false, true},
		{"reasoning despite explicit stop", thought + stop, "reasoning_only", false, false, true},
		{"cancelled before generation", "", "", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			if tc.cancelled {
				ctx, cancel := context.WithCancel(c.Request.Context())
				cancel()
				c.Request = c.Request.WithContext(ctx)
			}
			info := mappedNativeGeminiInfo(true)
			req := &dto.GeminiChatRequest{}
			if tc.customStop {
				req.GenerationConfig.StopSequences = []string{"answer"}
			}
			info.Request, info.RelayFormat = req, types.RelayFormatGemini
			info.SetEstimatePromptTokens(44172)
			usage, apiErr := GeminiTextGenerationStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(tc.frames))})
			outcome := info.StreamOutcome()
			assert.Equal(t, tc.failure, outcome.ResponseFailure)
			assert.Equal(t, tc.cancelled, outcome.CancelledWithoutBillableOutput)
			assert.Equal(t, tc.cancelled, info.IsPureDownstreamCancellation())
			if tc.failure == "" {
				assert.Nil(t, apiErr)
				assert.NotNil(t, usage)
			} else {
				require.NotNil(t, apiErr)
				assert.True(t, types.IsSkipRetryError(apiErr))
			}
			if tc.partial {
				require.NotNil(t, usage)
				assert.Same(t, usage, outcome.PartialUsage)
				assert.Equal(t, 44174, usage.TotalTokens)
			} else {
				assert.Nil(t, outcome.PartialUsage)
			}
		})
	}
}

func TestGeminiInvalidToolCallNeverReachesClients(t *testing.T) {
	for _, tc := range []struct {
		name, parts string
	}{
		{"invalid arguments", `{"functionCall":{"name":"lookup","args":"{}"}}`},
		{"duplicate ID", `{"functionCall":{"name":"lookup","args":{},"id":"x"}},{"functionCall":{"name":"lookup","args":{},"id":"x"}}`},
		{"hidden call", `{"thought":true,"functionCall":{"name":"lookup","args":{}}}`},
		{"reasoning only", `{"thought":true,"text":"<tool_calls>[{\"name\":\"lookup\",\"arguments\":{}}]</tool_calls>"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, stream := range []bool{false, true} {
				policy := &toolcompat.Policy{Allowed: map[string]bool{"lookup": true}, Parallel: true}
				raw := `{"candidates":[{"content":{"parts":[` + tc.parts + `]},"finishReason":"STOP"}]}`
				body, usage, apiErr := geminiToolReply(t, types.RelayFormatGemini, policy, stream, raw)
				require.NotNil(t, apiErr)
				assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
				assert.Empty(t, body)
				assert.Nil(t, usage)
			}
		})
	}
}

func TestGeminiCallsWaitForValidatedStreamEnd(t *testing.T) {
	const call = `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{"id":9007199254740993},"id":"first"}}]}}]}`
	const stop = `{"candidates":[{"finishReason":"STOP"}]}`
	const duplicate = `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{},"id":"first"}}]},"finishReason":"STOP"}]}`
	for _, format := range []types.RelayFormat{types.RelayFormatGemini, types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses, types.RelayFormatClaude} {
		t.Run(string(format), func(t *testing.T) {
			safety := strings.Replace(stop, "STOP", "SAFETY", 1)
			for _, data := range [][]string{
				{call}, {call, duplicate}, {call, stop, `{"error":{"code":502}}`}, {call, safety},
				{call, stop, safety}, {call, stop, `{"promptFeedback":{"blockReason":"SAFETY"}}`},
			} {
				policy := &toolcompat.Policy{Allowed: map[string]bool{"lookup": true}, Parallel: true, NativeOnly: true}
				body, usage, apiErr := geminiToolReply(t, format, policy, true, data...)
				require.NotNil(t, apiErr)
				assert.Empty(t, body)
				assert.Nil(t, usage)
			}
			policy := &toolcompat.Policy{Allowed: map[string]bool{"lookup": true}, Parallel: true, NativeOnly: true}
			body, _, apiErr := geminiToolReply(t, format, policy, true, call, stop)
			require.Nil(t, apiErr)
			assert.Contains(t, body, "first")
			assert.Contains(t, body, "9007199254740993")
		})
	}
}
