package toolcompat

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOnlyExplicitToolRejectionAllowsReplay(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   Rejection
	}{
		{400, `{"error":{"message":"This model does not support tools."}}`, RejectFunctions},
		{400, `{"error":{"message":"tools not supported"},"usage":{"completion_tokens":0},"choices":[]}`, RejectFunctions},
		{400, `{"error":{"message":"tools not supported"},"choices":[{"message":{"content":"answer"}}]}`, NoRejection},
		{400, `{"error":{"message":"tools not supported"},"content":[{"type":"tool_use"}]}`, NoRejection},
		{422, `{"error":{"message":"tools not supported"},"response":{"output":[{"type":"function_call"}]}}`, NoRejection},
		{422, `{"error":{"message":"tools not supported"},"usageMetadata":{"candidatesTokenCount":"23"}}`, NoRejection},
		{422, `{"error":{"message":"tools not supported"},"candidates":[{"finishReason":"STOP"}]}`, NoRejection},
		{422, `data: {"error":{"message":"tools not supported"}}`, NoRejection},
		{400, `{"error":{"message":"This model does not support tool choice."}}`, RejectOptions},
		{400, `tool-choice is unsupported`, RejectOptions},
		{400, `{"error":{"status":"INVALID_ARGUMENT","code":400,"message":"Function calling is not supported for this model."}}`, RejectFunctions},
		{400, `{"error":{"type":"invalid_request_error","message":"This model does not support tool use."}}`, RejectFunctions},
		{400, `functionCallingConfig not supported`, RejectOptions},
		{400, `toolConfig.functionCallingConfig is unsupported`, NoRejection},
		{400, `functionDeclarations[0].parameters is unsupported`, NoRejection},
		{400, `disable_parallel_tool_use is unsupported`, RejectOptions},
		{400, `parallel tool calls are not supported`, RejectOptions},
		{400, `{"error":{"message":"Unknown parameter: 'tools'."}}`, RejectFunctions},
		{400, `{"error":{"param":"tool_choice","code":"unsupported_parameter"}}`, RejectOptions},
		{400, `{"error":{"param":"parallel_tool_calls","code":"unsupported_parameter"}}`, RejectOptions},
		{400, `{"error":{"message":"tools not supported","type":"rate_limit_error"}}`, NoRejection},
		{400, `{"error":{"message":"tools not supported","code":429}}`, NoRejection},
		{400, `{"error":{"message":"tools not allowed","type":"permission_error"}}`, NoRejection},
		{400, `{"error":{"message":"temperature not supported when using tools","param":"temperature"}}`, NoRejection},
		{400, `{"error":{"message":"temperature is not supported when using tools"}}`, NoRejection},
		{400, `{"error":{"message":"tool names with spaces are not allowed"}}`, NoRejection},
		{400, `{"error":{"message":"unsupported tool type: custom"}}`, NoRejection},
		{400, `{"status":429,"error":{"message":"tools not supported"}}`, NoRejection},
		{400, `{"error":{"message":"tools not supported"`, NoRejection},
		{422, `{"detail":[{"msg":"validation failed","input":"tools not supported"}]}`, NoRejection},
		{422, `{"detail":"role 'tool' is not permitted"}`, RejectFunctions},
		{400, `当前模型不支持工具调用`, RejectFunctions},
		{400, `当前模型不支持工具。`, RejectFunctions},
		{400, `当前模型不支持tool_choice`, RejectOptions},
		{400, `当前模型不支持 parallel_tool_calls 参数`, RejectOptions},
		{400, `当前模型不支持工具名称中的空格`, NoRejection},
		{400, `当前模型不支持tools参数中的特殊字符`, NoRejection},
		{400, `不支持tool_choice.function.name`, NoRejection},
		{400, `{"error":{"message":"tools.0.function.parameters: unsupported value"}}`, NoRejection},
		{400, `{"error":{"message":"unsupported schema for tool weather"}}`, NoRejection},
		{400, `{"error":{"message":"temperature unsupported"},"request":{"tools":[]}}`, NoRejection},
		{401, `{"error":{"message":"tools not allowed"}}`, NoRejection},
		{429, `tools not supported`, NoRejection},
		{503, `tools not supported`, NoRejection},
	} {
		assert.Equal(t, tc.want, ClassifyRejection(tc.status, []byte(tc.body)), "%d %s", tc.status, tc.body)
	}
}

func TestRequiredCallErrorEvidence(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`{"error":{"message":"upstream did not return a required function call","code":502}}`, true},
		{`{"error":{"message":"upstream did not return a valid function call (request id: 20261219012345678901234abcdefghABCDEFGH)"}}`, true},
		{`{"type":"error","message":"upstream did not return a valid function call"}`, true},
		{`{"error":{"message":"upstream did not return a valid function call","code":429}}`, false},
		{`{"error":{"message":"upstream did not return a valid function call (request id: malformed)"}}`, false},
		{`{"message":"upstream did not return a valid function call"}`, false},
		{`{"error":{"message":"upstream did not return a valid function call"}`, false},
	} {
		var evidence string
		p := Policy{Required: true, OnObservation: func(reason string) { evidence = reason }}
		assert.Equal(t, tc.want, p.EmbeddedError([]byte(tc.body)), tc.body)
		if tc.want {
			assert.Equal(t, "missing_required", evidence)
		} else {
			assert.Empty(t, evidence)
		}
		p.Required = false
		assert.False(t, p.EmbeddedError([]byte(tc.body)), tc.body)
	}
}
