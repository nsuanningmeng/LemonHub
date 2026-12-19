package channel

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestNativeToolProbeFallback(t *testing.T) {
	service.InitHttpClient()
	enum := regexp.MustCompile(`"enum":\["([a-f0-9]+)"\]`)
	for _, tc := range []struct {
		format                       types.RelayFormat
		schema, system, limit, reply string
	}{
		{types.RelayFormatOpenAIResponses, "tools.0.parameters", "instructions", "max_output_tokens",
			`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":%s}]}]}`},
		{types.RelayFormatClaude, "tools.0.input_schema", "system", "max_tokens",
			`{"stop_reason":"end_turn","content":[{"type":"text","text":%s}]}`},
		{types.RelayFormatGemini, "tools.0.functionDeclarations.0.parameters", "systemInstruction.parts.0.text", "generationConfig.maxOutputTokens",
			`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":%s}]}}]}`},
	} {
		t.Run(string(tc.format), func(t *testing.T) {
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				raw, err := io.ReadAll(req.Body)
				assert.NoError(t, err)
				payload := gjson.ParseBytes(raw)
				assert.NotContains(t, payload.Raw, "PRIVATE")
				assert.Equal(t, "5000000000000000001", payload.Get("route").Raw)
				assert.EqualValues(t, 128, payload.Get(tc.limit).Int())
				if tc.format == types.RelayFormatGemini {
					assert.False(t, payload.Get("model").Exists())
					assert.False(t, payload.Get("stream").Exists())
					assert.Equal(t, "0", payload.Get("generationConfig.temperature").Raw)
				} else {
					assert.Equal(t, "o3", payload.Get("model").String())
				}
				if attempts.Add(1) == 1 {
					assert.NotEmpty(t, payload.Get(tc.schema+".properties.key.enum.0").String())
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":{"message":"Function calling is not supported","code":400}}`)
					return
				}
				assert.False(t, payload.Get("tools").Exists())
				match := enum.FindStringSubmatch(payload.Get(tc.system).Str)
				if !assert.Len(t, match, 2) {
					return
				}
				text, err := common.Marshal(fmt.Sprintf(`<tool_calls>[{"name":"verify_tool","arguments":{"key":"%s"}}]</tool_calls>`, match[1]))
				assert.NoError(t, err)
				_, _ = fmt.Fprintf(w, tc.reply, text)
			}))
			defer server.Close()
			check := &channelToolCheck{}
			require.NoError(t, common.UnmarshalJsonStr(`{"route":5000000000000000001,"generationConfig":{"temperature":0,"maxOutputTokens":16},"metadata":{"user_id":"PRIVATE"}}`, &check.fields))
			probe := toolProbe{
				format: tc.format, check: check, url: server.URL, model: "o3", header: http.Header{},
				info: &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, TokenKey: "PRIVATE"},
			}
			assert.Equal(t, service.ToolPrompt, probe.detect(t.Context()))
			assert.EqualValues(t, 2, attempts.Load())
			require.NotNil(t, check.reply)
			assert.NoError(t, check.reply.Body.Close())
		})
	}
}

func TestNativeToolProbeReplies(t *testing.T) {
	const (
		responses  = types.RelayFormatOpenAIResponses
		claude     = types.RelayFormatClaude
		gemini     = types.RelayFormatGemini
		output     = `{"status":"completed","output":[{"type":"function_call","name":"verify_tool","call_id":"c","arguments":"{\"key\":\"nonce\"}"}]}`
		geminiCall = `{"functionCall":{"name":"verify_tool","args":{"key":"nonce"}}}`
	)
	for _, tc := range []struct {
		name   string
		format types.RelayFormat
		body   string
		want   string
	}{
		{"Responses JSON", responses, output, "native"},
		{"Responses terminal snapshot", responses, `data: {"type":"response.completed","response":` + output + `}`, "native"},
		{"Responses argument fragments", responses, `data: {"type":"response.output_item.added","item":{"type":"function_call","call_id":"c","name":"verify_tool"}}

data: {"type":"response.function_call_arguments.delta","delta":"{\"key\":"}

data: {"type":"response.function_call_arguments.delta","delta":"\"nonce\"}"}

data: {"type":"response.completed","response":{"status":"completed"}}`, "native"},
		{"Responses text snapshots", responses, `data: {"type":"response.output_text.delta","delta":"answer"}

data: {"type":"response.output_text.done","text":"answer"}

data: {"type":"response.completed","response":{"status":"completed"}}`, "answer"},
		{"Responses truncated", responses, `data: {"type":"response.output_text.delta","delta":"answer"}`, ""},
		{"Responses incomplete arguments", responses, `{"status":"completed","output":[{"type":"function_call","name":"verify_tool","call_id":"c","arguments":"{"}]}`, ""},
		{"Responses filtered", responses, `data: {"type":"response.incomplete","response":{"status":"incomplete"}}`, ""},
		{"Responses refusal", responses, `{"status":"completed","output":[{"type":"message","content":[{"type":"refusal","refusal":"no"}]}]}`, ""},
		{"Responses rejection", responses, `data: {"type":"response.failed","response":{"status":"failed","error":{"param":"tools","code":"unsupported_parameter"}}}`, "rejected"},
		{"Responses metered wrapper", responses, `data: {"type":"response.failed","usage":{"output_tokens":17},"response":{"status":"failed","error":{"param":"tools","code":"unsupported_parameter"}}}`, ""},
		{"Responses rejection after text", responses, `data: {"type":"response.output_text.delta","delta":"partial"}

data: {"type":"response.failed","response":{"error":{"param":"tools","code":"unsupported_parameter"}}}`, ""},
		{"Claude JSON", claude, `{"content":[{"type":"tool_use","id":"call","name":"verify_tool","input":{"key":"nonce"}}],"stop_reason":"tool_use"}`, "native"},
		{"Claude argument fragments", claude, `data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"c","name":"verify_tool","input":{}}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"key\":"}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"nonce\"}"}}

data: {"type":"content_block_stop","index":1}

data: {"type":"message_delta","delta":{"stop_reason":"tool_use"}}

data: {"type":"message_stop"}`, "native"},
		{"Claude text", claude, `data: {"type":"content_block_start","content_block":{"type":"text","text":"an"}}

data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"swer"}}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}

data: {"type":"message_stop"}`, "answer"},
		{"Claude exhaustion", claude, `{"content":[{"type":"text","text":"partial"}],"stop_reason":"max_tokens"}`, ""},
		{"Claude rejection", claude, `data: {"type":"error","error":{"type":"invalid_request_error","message":"tools not supported"}}`, "rejected"},
		{"Claude rejection after tool block", claude, `data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"c","name":"verify_tool","input":{}}}

data: {"type":"error","error":{"type":"invalid_request_error","message":"tools not supported"}}`, ""},
		{"Claude rate limit", claude, `data: {"type":"error","error":{"type":"rate_limit_error","message":"tools not allowed"}}`, ""},
		{"Gemini JSON without ID", gemini, `{"candidates":[{"content":{"parts":[` + geminiCall + `]},"finishReason":"STOP"}]}`, "native"},
		{"Gemini function alias", gemini, `data: {"candidates":[{"content":{"parts":[{"function_call":{"name":"verify_tool","args":{"key":"nonce"}}}]},"finishReason":"STOP"}]}`, "native"},
		{"Gemini ambiguous call aliases", gemini, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"verify_tool","args":{"key":"nonce"}},"function_call":{"name":"other","args":{}}}]},"finishReason":"STOP"}]}`, ""},
		{"Gemini cited response", gemini, `{"candidates":[{"content":{"parts":[{"text":"answer"}]},"citationMetadata":{"citationSources":[{"uri":"https://example.org"}]},"finishReason":"STOP"}]}`, ""},
		{"Gemini separate finish", gemini, `data: {"candidates":[{"content":{"parts":[` + geminiCall + `]}}]}

data: {"candidates":[{"finishReason":"STOP"}]}`, "native"},
		{"Gemini duplicate calls", gemini, `{"candidates":[{"content":{"parts":[` + geminiCall + `,` + geminiCall + `]},"finishReason":"STOP"}]}`, ""},
		{"Gemini ignores thoughts", gemini, `data: {"candidates":[{"content":{"parts":[{"thought":true,"text":"private"},{"text":"an"}]}}]}

data: {"candidates":[{"content":{"parts":[{"text":"swer"}]},"finishReason":"STOP"}]}`, "answer"},
		{"Gemini safety", gemini, `{"candidates":[{"content":{"parts":[` + geminiCall + `]},"finishReason":"SAFETY"}]}`, ""},
		{"Gemini rejection", gemini, `{"error":{"code":400,"message":"Function calling is not supported","status":"INVALID_ARGUMENT"}}`, "rejected"},
		{"Gemini rejection after thoughts", gemini, `data: {"candidates":[{"content":{"parts":[{"thought":true,"text":"thinking"}]}}]}

data: {"error":{"code":400,"message":"Function calling is not supported","status":"INVALID_ARGUMENT"}}`, ""},
		{"oversized JSON", responses, output + strings.Repeat(" ", maxProbeBytes), ""},
		{"oversized stream", responses, "data: " + strings.Repeat(" ", maxProbeBytes) + `{"type":"response.completed","response":` + output + `}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := toolProbe{format: tc.format, stream: strings.HasPrefix(tc.body, "data:"), check: &channelToolCheck{}}
			resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}
			call, text, ok := probe.readNativeReply(resp)
			require.Equal(t, tc.want != "", ok)
			if ok && probe.stream {
				assert.False(t, probe.check.firstEvent.IsZero())
			}
			if tc.want == "native" {
				assert.NotEmpty(t, call.ID)
				assert.True(t, matchesToolProbe(call, "nonce"))
			} else {
				assert.Empty(t, call.ID)
				if tc.want == "answer" {
					assert.Equal(t, tc.want, text)
				} else {
					assert.Empty(t, text)
				}
			}
		})
	}
}
