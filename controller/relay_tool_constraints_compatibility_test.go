package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayToolCompatibilitySourceConstraints(t *testing.T) {
	db, user, token, _ := cancellationHostFixture(t, "openai")
	require.NoError(t, db.AutoMigrate(&model.ToolCompatibility{}))
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	var calls atomic.Int32
	var received atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		received.Store(string(raw))
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"real","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"{}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":35,"completion_tokens":20,"total_tokens":55}}`)
	}))
	t.Cleanup(upstream.Close)
	ch := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeOpenAI)
	// Mistral rebuilds the Chat body without response_format and legacy
	// functions. A Responses route can also drop constraints via overrides.
	mistral := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeMistral)
	responsesChannel := toolUsageHostChannel(t, db, upstream.URL)
	responsesChannel.ParamOverride = common.GetPointer(`{"operations":[{"mode":"delete","path":"response_format"},{"mode":"delete","path":"tools.1"}]}`)
	for _, channel := range []*model.Channel{&ch, &mistral, &responsesChannel} {
		channel.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
		require.NoError(t, db.Save(channel).Error)
	}

	const chat = `{"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}],"tools":[{"type":"function","function":{"name":"weather"}}],`
	const responses = `{"model":"gpt-4o","input":"Hello","tools":[{"type":"function","name":"weather"}`
	const claude = `{"model":"gpt-4o","max_tokens":128,"messages":[{"role":"user","content":"Hello"}],"tools":[{"name":"weather","input_schema":{"type":"object"}}`
	const gemini = `{"contents":[{"role":"user","parts":[{"text":"Hello"}]}],"toolConfig":{"functionCallingConfig":{"mode":"NONE"}},"tools":[{"functionDeclarations":[{"name":"weather","parameters":{"type":"OBJECT"}}]`
	for _, tc := range []struct {
		name   string
		format types.RelayFormat
		body   string
		bypass bool
	}{
		{"Chat JSON", types.RelayFormatOpenAI, chat + `"response_format":{"type":"json_object"}}`, true},
		{"Chat legacy functions", types.RelayFormatOpenAI, chat + `"functions":[{"name":"legacy"}]}`, true},
		{"Chat web search", types.RelayFormatOpenAI, chat + `"web_search_options":{}}`, true},
		{"Chat provider search", types.RelayFormatOpenAI, chat + `"web_search":{"enable":true}}`, true},
		{"Chat search disabled", types.RelayFormatOpenAI, chat + `"enable_search":false,"web_search":{"enable":false},"search_parameters":{"mode":"off"},"response_format":{"type":"text"},"tool_choice":"none"}`, false},
		{"Responses JSON", types.RelayFormatOpenAIResponses, responses + `],"text":{"format":{"type":"json_schema","name":"result","schema":{"type":"object"}}}}`, true},
		{"Responses mixed tools", types.RelayFormatOpenAIResponses, responses + `,{"type":"web_search_preview"}]}`, true},
		{"Responses plain text", types.RelayFormatOpenAIResponses, responses + `],"text":{"format":{"type":"text"}},"tool_choice":"none"}`, false},
		{"Claude mixed tools", types.RelayFormatClaude, claude + `,{"type":"web_search_20250305","name":"web_search"}]}`, true},
		{"Claude MCP", types.RelayFormatClaude, claude + `],"mcp_servers":[{"type":"url","name":"remote","url":"https://example.com"}]}`, true},
		{"Claude output format", types.RelayFormatClaude, claude + `],"output_format":{"type":"json_schema","schema":{"type":"object"}}}`, true},
		{"Claude output config", types.RelayFormatClaude, claude + `],"output_config":{"format":{"type":"json_schema","schema":{"type":"object"}}}}`, true},
		{"Gemini mixed tools", types.RelayFormatGemini, gemini + `},{"googleSearch":{}}]}`, true},
		{"Gemini embedded built-in", types.RelayFormatGemini, gemini + `,"urlContext":{}}]}`, true},
		{"Gemini JSON MIME", types.RelayFormatGemini, gemini + `}],"generationConfig":{"responseMimeType":"application/json"}}`, true},
		{"Gemini response schema", types.RelayFormatGemini, gemini + `}],"generationConfig":{"responseSchema":{"type":"OBJECT"}}}`, true},
		{"Gemini JSON schema", types.RelayFormatGemini, gemini + `}],"generationConfig":{"responseJsonSchema":{"type":"object"}}}`, true},
		{"Claude effort only", types.RelayFormatClaude, claude + `],"output_config":{"effort":"high"},"tool_choice":{"type":"none"}}`, false},
		{"Gemini plain text", types.RelayFormatGemini, gemini + `}],"generationConfig":{"responseMimeType":"text/plain"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, channel := "/v1/messages", ch
			switch tc.format {
			case types.RelayFormatOpenAI:
				path, channel = "/v1/chat/completions", mistral
			case types.RelayFormatOpenAIResponses:
				path, channel = "/v1/responses", responsesChannel
			case types.RelayFormatGemini:
				path = "/v1beta/models/gpt-4o:generateContent"
			}
			rec, _ := runProtocolConversionRelay(t, user, token, channel, path, tc.body, tc.format)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.EqualValues(t, 1, calls.Swap(0), "no probe or retry")
			body := received.Load().(string)
			assert.False(t, gjson.Get(body, "tool_choice").Exists(), body)
			// For ordinary function-only turns, NONE strips declarations.
			// Bypassed turns must retain the original converter's output.
			if tc.bypass {
				assert.Equal(t, "weather", gjson.Get(body, "tools.0.function.name").String(), body)
			} else {
				assert.False(t, gjson.Get(body, "tools").Exists(), body)
			}
		})
	}
}
