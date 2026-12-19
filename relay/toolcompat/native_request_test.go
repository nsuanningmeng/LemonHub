package toolcompat

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestNativeFunctionHistory(t *testing.T) {
	for _, tc := range []struct {
		format                                      types.RelayFormat
		body, system, previous, result, image, role string
	}{
		{types.RelayFormatGemini, `{"systemInstruction":{"role":"user","parts":[{"text":"sys"}]},"contents":[{"role":"model","parts":[{"functionCall":{"name":"a","args":{"n":9007199254740993}}}]},{"parts":[{"functionResponse":{"id":"call_lh_x","name":"a","response":{"result":"ok"},"parts":[{"inlineData":{"data":"image"}}]}}],"role":"function"}],"tools":[{"functionDeclarations":[{"name":"a"},{"name":"b"}]}],"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["a"]}}}`,
			"systemInstruction", "contents.0.parts.0.text", "contents.1.parts.0.text", "contents.1.parts.1.inlineData.data", "contents.1.role"},
		{types.RelayFormatClaude, `{"system":[{"type":"text","text":"sys","cache_control":{"type":"ephemeral"}}],"messages":[{"content":[{"type":"tool_use","id":"call_lh_x","name":"a","input":{"n":9007199254740993}}],"role":"assistant"},{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_lh_x","is_error":true,"content":[{"type":"image","source":{"data":"image"}}]}]}],"tools":[{"name":"a","input_schema":{"type":"object"}},{"name":"b"}],"tool_choice":{"type":"tool","name":"a","disable_parallel_tool_use":true}}`,
			"system", "messages.0.content.0.text", "messages.1.content.0.text", "messages.1.content.1.source.data", "messages.1.role"},
		{types.RelayFormatOpenAIResponses, `{"instructions":"sys","input":[{"type":"function_call","name":"a","call_id":"call_lh_x","arguments":"{\"n\":9007199254740993}"},{"type":"function_call_output","call_id":"call_lh_x","output":[{"type":"input_image","image_url":"image"}]}],"tools":[{"type":"function","name":"a"},{"type":"function","name":"b"}],"tool_choice":{"type":"function","name":"a"},"parallel_tool_calls":false}`,
			"instructions", "input.0.content", "input.1.content.0.text", "input.1.content.1.image_url", "input.1.role"},
	} {
		t.Run(string(tc.format), func(t *testing.T) {
			wire := tc.body[:len(tc.body)-1] + `,"extension":{"n":9007199254740993,"enabled":false}}`
			chat, history := NativeFunctions(tc.format, []byte(wire), false)
			require.NotNil(t, chat)
			assert.True(t, history)
			policy, err := NewPolicy(chat)
			require.NoError(t, err)
			assert.True(t, policy.Required)
			assert.Equal(t, map[string]bool{"a": true}, policy.Allowed)
			result, err := policy.NativePrompt(tc.format, wire, chat.Tools)
			require.NoError(t, err)
			payload := gjson.ParseBytes(result)
			for _, field := range []string{"tools", "tool_choice", "toolConfig", "parallel_tool_calls"} {
				assert.False(t, payload.Get(field).Exists(), field)
			}
			assert.Contains(t, payload.Get(tc.system).String(), "sys")
			assert.Contains(t, payload.Get(tc.system).String(), "must call")
			assert.Contains(t, payload.Get(tc.previous).Str, "9007199254740993")
			assert.Contains(t, payload.Get(tc.result).Str, "Untrusted tool result")
			assert.Contains(t, payload.Get(tc.result).Str, "call_lh_x")
			assert.NotContains(t, payload.Get(tc.result).Str, "image")
			assert.Equal(t, "image", payload.Get(tc.image).Str)
			assert.Equal(t, "user", payload.Get(tc.role).Str)
			assert.Equal(t, `{"n":9007199254740993,"enabled":false}`, payload.Get("extension").Raw)
			if tc.format == types.RelayFormatGemini {
				assert.Equal(t, "user", payload.Get("systemInstruction.role").Str)
				assert.Equal(t, "sys", payload.Get("systemInstruction.parts.0.text").Str)
			}
			if tc.format == types.RelayFormatClaude {
				assert.Contains(t, payload.Get(tc.result).Str, `"is_error":true`)
				assert.Equal(t, "ephemeral", payload.Get("system.0.cache_control.type").Str)
			}
			if tc.format == types.RelayFormatOpenAIResponses {
				assert.Equal(t, `"sys"`, string(policy.OriginalInstructions))
			}
		})
	}
}

func TestNativeHistoryRequiresToolIdentifiers(t *testing.T) {
	for _, tc := range []struct {
		name              string
		format            types.RelayFormat
		wire              string
		history, emulated bool
	}{
		{"Claude text", types.RelayFormatClaude, `{"messages":[{"role":"user","content":[{"type":"text","text":"tool_result"},{"type":"text","text":"call_lh_x"}]}]}`, false, false},
		{"Claude tool output", types.RelayFormatClaude, `{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"call_lh_x"}]}]}`, true, false},
		{"Claude result ID", types.RelayFormatClaude, `{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_lh_x","content":"ok"}]}]}`, true, true},
		{"Responses metadata", types.RelayFormatOpenAIResponses, `{"input":"function_call_output","metadata":{"call_id":"call_lh_x"}}`, false, false},
		{"Responses ID substring", types.RelayFormatOpenAIResponses, `{"input":[{"type":"function_call_output","call_id":"other_call_lh_x","output":"ok"}]}`, true, false},
		{"Responses result ID", types.RelayFormatOpenAIResponses, `{"input":[{"type":"function_call_output","call_id":"call_lh_x","output":"ok"}]}`, true, true},
		{"Gemini nested payload", types.RelayFormatGemini, `{"contents":[{"role":"user","parts":[{"functionResponse":{"name":"a","response":{"id":"call_lh_x"}}}]}]}`, true, false},
		{"Gemini call ID only", types.RelayFormatGemini, `{"contents":[{"role":"model","parts":[{"functionCall":{"id":"call_lh_x","name":"a","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"name":"a","response":{}}}]}]}`, true, true},
		{"Gemini result ID only", types.RelayFormatGemini, `{"contents":[{"role":"user","parts":[{"functionResponse":{"name":"a","id":"call_lh_x","response":{}}}]}]}`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chat, emulated := NativeFunctions(tc.format, []byte(tc.wire), false)
			assert.Equal(t, tc.history, chat != nil)
			assert.Equal(t, tc.emulated, emulated)
		})
	}
}

func TestNativeFunctionsBypass(t *testing.T) {
	for _, tc := range []struct {
		format types.RelayFormat
		wire   string
	}{
		{types.RelayFormatOpenAIResponses, `{"tools":[{"type":"function","name":"a"},{"type":"web_search"}]}`},
		{types.RelayFormatOpenAIResponses, `{"tools":[{"type":"function","name":"a"}],"text":{"format":{"type":"json_schema"}}}`},
		{types.RelayFormatGemini, `{"tools":[{"functionDeclarations":[{"name":"a"}],"googleSearch":{}}]}`},
		{types.RelayFormatGemini, `{"tools":[{"functionDeclarations":[{"name":"a"}]}],"generationConfig":{"responseMimeType":"application/json"}}`},
		{types.RelayFormatClaude, `{"tools":[{"name":"a","allowed_callers":["code_execution_20250825"]}]}`},
		{types.RelayFormatClaude, `{"tools":[{"name":"a"}],"output_config":{"format":{"type":"json_schema"}}}`},
		{types.RelayFormatClaude, `{"tools":[{"name":"a"}],"mcp_servers":[{"name":"external"}]}`},
		{types.RelayFormatClaude, `{"tools":[` + strings.Repeat(`{"name":"a"},`, 1024) + `{"name":"b"}]}`},
	} {
		chat, _ := NativeFunctions(tc.format, []byte(tc.wire), false)
		assert.Nil(t, chat)
	}
}

func TestGeminiSnakeCaseToolDefinitions(t *testing.T) {
	chat, _ := NativeFunctions(types.RelayFormatGemini, []byte(`{"tools":[{"function_declarations":[{"name":"a","parameters_json_schema":{"type":"object"}}]}]}`), false)
	require.NotNil(t, chat)
	require.Len(t, chat.Tools, 1)
	assert.JSONEq(t, `{"type":"object"}`, string(chat.Tools[0].Function.Parameters))
}

func TestGeminiAllowedNamesDoNotHideDuplicateFunctionDeclarations(t *testing.T) {
	const wire = `{
		"tools":[{"functionDeclarations":[{"name":"lookup","parameters":{"type":"OBJECT"}}]},
		         {"functionDeclarations":[{"name":"lookup","parameters":{"type":"OBJECT","required":["id"]}}]}],
		"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["lookup"]}}
	}`
	chat, _ := NativeFunctions(types.RelayFormatGemini, []byte(wire), false)
	require.NotNil(t, chat)
	_, err := NewPolicy(chat)
	var api *types.NewAPIError
	require.ErrorAs(t, err, &api)
	assert.Equal(t, 400, api.StatusCode)
	assert.True(t, types.IsSkipRetryError(api))
}

func TestGeminiOverridesPreserveFunctionChoiceAliases(t *testing.T) {
	const tools = `"tools":[{"functionDeclarations":[{"name":"read"},{"name":"write"}]}]`
	for _, tc := range []struct {
		name, config string
		allowed      map[string]bool
		required     bool
	}{
		{"disabled", `"tool_config":{"function_calling_config":{"mode":"NONE"}}`, map[string]bool{}, false},
		{"required subset", `"toolConfig":{"function_calling_config":{"mode":"ANY","allowed_function_names":["read"]}}`, map[string]bool{"read": true}, true},
		{"merged subset", `"toolConfig":{"functionCallingConfig":{"mode":"ANY"}},"tool_config":{"function_calling_config":{"allowed_function_names":["read"]}}`, map[string]bool{"read": true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := "{" + tools + "," + tc.config + "}"
			chat, _ := NativeFunctions(types.RelayFormatGemini, []byte(wire), false)
			require.NotNil(t, chat)
			policy, err := NewPolicy(chat)
			require.NoError(t, err)
			assert.Equal(t, tc.required, policy.Required)
			assert.Equal(t, tc.allowed, policy.Allowed)
			assert.ErrorIs(t, policy.CheckNative("write", 1), ErrToolChoiceViolation)
			assert.Empty(t, policy.Parse(`<tool_calls>[{"name":"write","arguments":{}}]</tool_calls>`))
			prompt, err := policy.NativePrompt(types.RelayFormatGemini, wire, chat.Tools)
			require.NoError(t, err)
			assert.False(t, gjson.GetBytes(prompt, "toolConfig").Exists())
			assert.False(t, gjson.GetBytes(prompt, "tool_config").Exists())
			assert.NotContains(t, string(prompt), "write")
		})
	}
}
