package claude

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	claudeToolStart = `{"type":"message_start","message":{"role":"assistant","type":"message","id":"msg_a","model":"private-upstream-model","content":[],"usage":{"input_tokens":9,"cache_read_input_tokens":4}}}`
	claudeTextStart = `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`
	claudeTextEnd   = `{"type":"content_block_stop","index":0}`
	claudeToolEnd   = `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":12}}`
	claudeToolStop  = `{"type":"message_stop"}`
	claudeToolText  = `<tool_calls>[{"name":"find","arguments":{"id":9007199254740993}},{"name":"save","arguments":{}}]</tool_calls>`
)

func claudeToolReply(t *testing.T, format types.RelayFormat, policy *toolcompat.Policy, events ...string) (string, *dto.Usage, *types.NewAPIError) {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	info := mappedClaudeResponseInfo(format)
	info.StartTime = time.Now()
	info.ToolCompatibility = policy
	response := &http.Response{StatusCode: 200, Header: make(http.Header)}
	var usage *dto.Usage
	var apiErr *types.NewAPIError
	if len(events) == 1 {
		response.Body = io.NopCloser(strings.NewReader(events[0]))
		usage, apiErr = ClaudeHandler(c, response, info)
	} else {
		previous := constant.StreamingTimeout
		constant.StreamingTimeout = 30
		t.Cleanup(func() { constant.StreamingTimeout = previous })
		info.IsStream = true
		response.Body = io.NopCloser(strings.NewReader("data: " + strings.Join(events, "\n\ndata: ") + "\n\n"))
		if format == types.RelayFormatOpenAIResponses {
			usage, apiErr = ClaudeResponsesStreamHandler(c, response, info)
		} else {
			usage, apiErr = ClaudeStreamHandler(c, response, info)
		}
	}
	return w.Body.String(), usage, apiErr
}

func TestClaudeToolRepliesPreserveUsageAndArgumentsAcrossFormats(t *testing.T) {
	text, err := common.Marshal(claudeToolText)
	require.NoError(t, err)
	suffix, err := common.Marshal(strings.TrimPrefix(claudeToolText, "<tool"))
	require.NoError(t, err)
	body := `{"type":"message","id":"msg_a","model":"private-upstream-model","role":"assistant","extra":17,"stop_reason":"end_turn","content":[{"type":"text","text":` + string(text) + `}],"usage":{"input_tokens":9,"cache_read_input_tokens":4,"output_tokens":12}}`
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses} {
		t.Run(string(format), func(t *testing.T) {
			policy := &toolcompat.Policy{Allowed: map[string]bool{"find": true, "save": true}, Parallel: true, Required: true}
			reply, usage, apiErr := claudeToolReply(t, format, policy, body)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 9, usage.PromptTokens)
			assert.Equal(t, 4, usage.PromptTokensDetails.CachedTokens)
			assert.Equal(t, 12, usage.CompletionTokens)
			assert.NotContains(t, reply, "private-upstream-model")
			assert.NotContains(t, reply, "tool_calls>")
			assert.Contains(t, reply, "9007199254740993")
			assert.Contains(t, reply, toolcompat.EmulatedCallIDPrefix)
			assert.Contains(t, reply, `"name":"save"`)
			if format == types.RelayFormatClaude {
				assert.Equal(t, "tool_use", gjson.Get(reply, "stop_reason").Str)
				assert.Equal(t, "tool_use", gjson.Get(reply, "content.0.type").Str)
				assert.Equal(t, "9007199254740993", gjson.Get(reply, "content.0.input.id").Raw)
				assert.Equal(t, "17", gjson.Get(reply, "extra").Raw)
			}
			stream, streamUsage, apiErr := claudeToolReply(t, format, policy, claudeToolStart, claudeTextStart,
				`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"<tool"}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":`+string(suffix)+`}}`,
				claudeTextEnd, claudeToolEnd, claudeToolStop)
			require.Nil(t, apiErr)
			require.NotNil(t, streamUsage)
			assert.Equal(t, usage.PromptTokens, streamUsage.PromptTokens)
			assert.Equal(t, usage.PromptTokensDetails.CachedTokens, streamUsage.PromptTokensDetails.CachedTokens)
			assert.Equal(t, usage.CompletionTokens, streamUsage.CompletionTokens)
			assert.NotContains(t, stream, "private-upstream-model")
			assert.NotContains(t, stream, "<tool")
			assert.Contains(t, stream, "9007199254740993")
			assert.Contains(t, stream, `"name":"save"`)
			switch format {
			case types.RelayFormatClaude:
				assert.Equal(t, 2, strings.Count(stream, "event: content_block_start"))
				assert.Equal(t, 2, strings.Count(stream, `"type":"input_json_delta"`))
				assert.Equal(t, 2, strings.Count(stream, "event: content_block_stop"))
				assert.Contains(t, stream, `"stop_reason":"tool_use"`)
				assert.Equal(t, 1, strings.Count(stream, "event: message_stop"))
			case types.RelayFormatOpenAI:
				assert.Contains(t, stream, `"finish_reason":"tool_calls"`)
				assert.Equal(t, 1, strings.Count(stream, "[DONE]"))
			case types.RelayFormatOpenAIResponses:
				assert.Contains(t, stream, "response.function_call_arguments.done")
				assert.Equal(t, 1, strings.Count(stream, "event: response.completed"))
			}
		})
	}
}

func TestClaudeToolStreamReleasesPlainAutoAndRequiresCompletion(t *testing.T) {
	policy := &toolcompat.Policy{Allowed: map[string]bool{"find": true, "save": true}, Parallel: true}
	stream := &claudeToolStream{policy: policy}
	info := &ClaudeResponseInfo{}
	_, err := stream.frame(claudeToolStart, info, false, false)
	require.NoError(t, err)
	_, err = stream.frame(claudeTextStart, info, false, false)
	require.NoError(t, err)
	plain := `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ordinary answer"}}`
	frames, err := stream.frame(plain, info, false, false)
	require.NoError(t, err)
	assert.Equal(t, []string{claudeTextStart, plain}, frames)

	text, err := common.Marshal(claudeToolText)
	require.NoError(t, err)
	delta := `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":` + string(text) + `}}`
	first := []string{claudeToolStart, claudeTextStart, delta, claudeTextEnd}
	for _, reason := range []string{"refusal", "max_tokens", "stop_sequence", "content_filter"} {
		body, usage, apiErr := claudeToolReply(t, types.RelayFormatClaude, policy, append(first, strings.Replace(claudeToolEnd, "end_turn", reason, 1), claudeToolStop)...)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Contains(t, body, reason)
		assert.Contains(t, body, "text_delta")
		assert.NotContains(t, body, "input_json_delta")
	}
	body, _, apiErr := claudeToolReply(t, types.RelayFormatClaude, policy, append(first, claudeToolEnd)...)
	require.NotNil(t, apiErr)
	assert.NotContains(t, body, "input_json_delta")
	assert.NotContains(t, body, "message_stop")
	body, _, apiErr = claudeToolReply(t, types.RelayFormatClaude, policy, append(first,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":"example"}}`,
		`{"type":"content_block_stop","index":1}`, claudeToolEnd, claudeToolStop)...)
	require.Nil(t, apiErr)
	assert.Contains(t, body, "example")
	assert.NotContains(t, body, "input_json_delta")
}

func TestClaudeToolPolicyRejectsWrongNativeOrMissingRequiredCall(t *testing.T) {
	failed := 0
	policy := &toolcompat.Policy{Allowed: map[string]bool{"find": true}, Required: true, OnFailure: func() { failed++ }}
	for _, events := range [][]string{
		{`{"type":"message","stop_reason":"tool_use","content":[{"type":"tool_use","name":"save","id":"wrong","input":{}}]}`},
		{claudeToolStart, `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"save","id":"wrong","input":{}}}`, claudeTextEnd, claudeToolEnd, claudeToolStop},
		{claudeToolStart, claudeTextStart, `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"no call"}}`, claudeTextEnd, claudeToolEnd, claudeToolStop},
	} {
		before := failed
		body, _, apiErr := claudeToolReply(t, types.RelayFormatClaude, policy, events...)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
		assert.NotContains(t, body, "wrong")
		assert.NotContains(t, body, "no call")
		assert.Equal(t, before+1, failed)
	}
}

func TestClaudeToolTextRequiresOneUnambiguousAnswer(t *testing.T) {
	text, err := common.Marshal(claudeToolText)
	require.NoError(t, err)
	body := `{"type":"message","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":` + string(text) + `}]}`
	policy := &toolcompat.Policy{Allowed: map[string]bool{"find": true, "save": true}, Parallel: true}
	for _, tc := range []struct {
		name   string
		policy *toolcompat.Policy
		input  string
	}{
		{"disabled", nil, body},
		{"native", &toolcompat.Policy{}, body},
		{"refusal", policy, strings.Replace(body, "end_turn", "refusal", 1)},
		{"citations", policy, strings.Replace(body, `"text":`, `"citations":[{"type":"page_location"}],"text":`, 1)},
		{"mixed", policy, strings.Replace(body, `"content":[`, `"content":[{"type":"text","text":"example"},`, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply, _, apiErr := claudeToolReply(t, types.RelayFormatClaude, tc.policy, tc.input)
			require.Nil(t, apiErr)
			assert.JSONEq(t, tc.input, reply)
		})
	}
	duplicate := strings.Replace(body, `"text":`, `"text":"example","Text":`, 1)
	reply, _, apiErr := claudeToolReply(t, types.RelayFormatClaude, policy, duplicate)
	require.NotNil(t, apiErr)
	assert.Empty(t, reply)
}

func TestClaudeStreamToolEvidenceOnlyFromCapabilityErrors(t *testing.T) {
	for _, tc := range []struct {
		errorType    string
		wantFailures int
	}{
		{"invalid_request_error", 1},
		{"rate_limit_error", 0},
	} {
		failures := 0
		policy := &toolcompat.Policy{Allowed: map[string]bool{"find": true}, OnFailure: func() { failures++ }}
		reply, _, apiErr := claudeToolReply(t, types.RelayFormatClaude, policy, claudeToolStart, claudeTextStart,
			`{"type":"error","error":{"type":"`+tc.errorType+`","message":"tools not supported"}}`)
		require.NotNil(t, apiErr)
		assert.Equal(t, tc.wantFailures, failures)
		assert.NotContains(t, reply, "message_stop")
	}
}

func TestClaudeOversizedCandidateDoesNotRetryOrEmitCalls(t *testing.T) {
	policy := &toolcompat.Policy{Allowed: map[string]bool{"find": true}}
	large := strings.Repeat("x", toolcompat.MaxCallBytes)
	delta := `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"<tool_calls>` + large + `"}}`
	reply, _, apiErr := claudeToolReply(t, types.RelayFormatClaude, policy, claudeToolStart, claudeTextStart, delta, claudeTextEnd, claudeToolEnd, claudeToolStop)
	require.NotNil(t, apiErr)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.NotContains(t, reply, "content_block_start")
	assert.NotContains(t, reply, "message_stop")
}

func TestClaudeToolNestedArgumentBudget(t *testing.T) {
	payload := `{"type":"message","role":"assistant","content":[{"type":"tool_use","id":"a","name":"lookup","input":{"items":[` + strings.Repeat("0,", 65536) + `1]}}],"stop_reason":"tool_use"}`
	body, _, err := claudeToolReply(t, types.RelayFormatClaude, &toolcompat.Policy{Allowed: map[string]bool{"lookup": true}}, payload)
	require.NotNil(t, err)
	assert.True(t, types.IsSkipRetryError(err))
	assert.Empty(t, body)
}
