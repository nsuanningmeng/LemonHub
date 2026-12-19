package dto

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiToolAliasesPreserveHistoryAndCallIDs(t *testing.T) {
	var req GeminiChatRequest
	require.NoError(t, kitutil.UnmarshalJsonStr(`{
		"contents":[
			{"role":"model","parts":[{"function_call":{"id":"call_lh_1","name":"lookup","args":{"key":"one"}},"thoughtSignature":"signature"}]},
			{"role":"user","parts":[{"function_response":{"id":"call_lh_1","name":"lookup","response":{"ok":false},"willContinue":false,"parts":[{"inlineData":{"mimeType":"image/png","data":"AQ=="}}]}}]}
		],
		"tool_config":{"function_calling_config":{"mode":"ANY","allowed_function_names":["lookup"]},"includeServerSideToolInvocations":false}
	}`, &req))
	data, err := kitutil.Marshal(req)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"contents":[
			{"role":"model","parts":[{"functionCall":{"id":"call_lh_1","name":"lookup","args":{"key":"one"}},"thoughtSignature":"signature"}]},
			{"role":"user","parts":[{"functionResponse":{"id":"call_lh_1","name":"lookup","response":{"ok":false},"willContinue":false,"parts":[{"inlineData":{"mimeType":"image/png","data":"AQ=="}}]}}]}
		],
		"generationConfig":{},
		"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["lookup"]},"includeServerSideToolInvocations":false}
	}`, string(data))
}

func TestGeminiMixedToolAliasesPreserveExplicitConstraints(t *testing.T) {
	var req GeminiChatRequest
	require.NoError(t, kitutil.UnmarshalJsonStr(`{
		"toolConfig":{"includeServerSideToolInvocations":false,"functionCallingConfig":{"mode":"ANY"}},
		"tool_config":{"includeServerSideToolInvocations":true,"function_calling_config":{"mode":"AUTO","allowed_function_names":["lookup"]}}
	}`, &req))
	require.NotNil(t, req.ToolConfig)
	require.NotNil(t, req.ToolConfig.IncludeServerSideToolInvocations)
	assert.False(t, *req.ToolConfig.IncludeServerSideToolInvocations)
	require.NotNil(t, req.ToolConfig.FunctionCallingConfig)
	assert.Equal(t, FunctionCallingConfigMode("ANY"), req.ToolConfig.FunctionCallingConfig.Mode)
	assert.Equal(t, []string{"lookup"}, req.ToolConfig.FunctionCallingConfig.AllowedFunctionNames)
}
