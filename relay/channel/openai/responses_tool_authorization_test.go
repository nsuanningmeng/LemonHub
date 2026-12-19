package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesToolAuthorizationRejectsMismatchedCallsBeforeDelivery(t *testing.T) {
	for _, tc := range []struct {
		name, frame string
	}{
		{"completed snapshot", `{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","call_id":"call1","name":"weather","arguments":"{}"},{"type":"shell_call","call_id":"unexpected"}]}}`},
		{"limited snapshot", `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"computer_call","call_id":"unexpected"}]}}`},
		{"finished item", `{"type":"response.output_item.done","item":{"type":"local_shell_call","call_id":"unexpected"}}`},
		{"finished input", `{"type":"response.custom_tool_call_input.done","input":"unexpected"}`},
		{"unexpected item on metadata", `{"type":"response.in_progress","item":{"type":"function_call","name":"other","call_id":"unexpected","arguments":"{}"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.RelayFormat = types.RelayFormatOpenAIResponses
			info.Request = &dto.OpenAIResponsesRequest{Tools: []byte(`[{"type":"function","name":"weather"}]`)}
			var failures int
			info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, OnFailure: func() { failures++ }}
			body := "data: " + tc.frame + "\n\n"
			usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.NotNil(t, err)
			assert.True(t, types.IsSkipRetryError(err))
			assert.Nil(t, usage)
			assert.Empty(t, w.Body.String())
			assert.Equal(t, 1, failures)
			assert.Equal(t, "invalid_tool", info.StreamOutcome().ResponseFailure)
		})
	}
}

func TestResponsesToolAuthorizationPreservesProviderState(t *testing.T) {
	const custom = `{"type":"custom_tool_call","name":"custom","call_id":"call1","input":"ok","status":"completed"}`
	for _, tc := range []struct {
		name   string
		req    *dto.OpenAIResponsesRequest
		policy *toolcompat.Policy
		item   string
	}{
		{"explicit custom tool", &dto.OpenAIResponsesRequest{Tools: []byte(`[{"type":"custom","name":"custom"}]`)}, nil, custom},
		{"previous response", &dto.OpenAIResponsesRequest{PreviousResponseID: "resp_1"}, &toolcompat.Policy{Allowed: map[string]bool{}}, custom},
		{"conversation", &dto.OpenAIResponsesRequest{Conversation: []byte(`"conv_1"`)}, &toolcompat.Policy{Allowed: map[string]bool{}}, custom},
		{"hosted search", &dto.OpenAIResponsesRequest{Tools: []byte(`[{"type":"function","name":"weather"}]`)}, &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}, `{"type":"web_search_call","status":"completed","id":"search1"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.RelayFormat = types.RelayFormatOpenAIResponses
			info.Request, info.ToolCompatibility = tc.req, tc.policy
			body := `data: {"type":"response.output_item.done","item":` + tc.item + "}\n\n" +
				`data: {"type":"response.completed","response":{"status":"completed","output":[` + tc.item + `],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}` + "\n\n"
			usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, err)
			require.NotNil(t, usage)
			assert.Equal(t, 5, usage.TotalTokens)
			assert.Contains(t, w.Body.String(), tc.item)
			assert.Empty(t, info.StreamOutcome().ResponseFailure)
		})
	}
}

func TestResponsesToolAuthorizationKeepsSearchAndUsageOnFailure(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.RelayFormat = types.RelayFormatOpenAIResponses
	info.WebSearchBillingKey = "deepseek_search"
	info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}
	body := `data: {"type":"response.failed","response":{"status":"failed","error":{"code":"rate_limit_exceeded","message":"limit"},"output":[{"type":"apply_patch_call","call_id":"unexpected"},{"type":"web_search_call","id":"s_1","status":"completed"}],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}` + "\n\n"
	usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, err)
	require.NotNil(t, usage)
	assert.Equal(t, 5, usage.TotalTokens)
	assert.Equal(t, http.StatusTooManyRequests, info.StreamOutcome().UpstreamFailureStatus)
	assert.Contains(t, w.Body.String(), "event: response.failed")
	assert.Contains(t, w.Body.String(), "web_search_call")
	assert.NotContains(t, w.Body.String(), "unexpected")
	require.NotNil(t, info.ResponsesUsageInfo)
	require.NotNil(t, info.BuiltInTools["deepseek_search"])
	assert.Equal(t, 1, info.BuiltInTools["deepseek_search"].CallCount)
}

func TestResponsesToolAuthorizationPreservesDeliveredText(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.RelayFormat = types.RelayFormatOpenAIResponses
	info.ToolCompatibility = &toolcompat.Policy{NativeOnly: true, Allowed: map[string]bool{"weather": true}}
	body := `data: {"type":"response.output_text.delta","delta":"Delivered text."}` + "\n\n" +
		`data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"custom_tool_call","call_id":"unexpected"}],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}` + "\n\n"
	usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, err)
	require.NotNil(t, usage)
	assert.Equal(t, 5, usage.TotalTokens)
	assert.Equal(t, "invalid_tool", info.StreamOutcome().ResponseFailure)
	require.NotNil(t, info.StreamOutcome().PartialUsage)
	assert.Equal(t, 5, info.StreamOutcome().PartialUsage.TotalTokens)
	assert.Contains(t, w.Body.String(), "Delivered text.")
	assert.NotContains(t, w.Body.String(), "unexpected")
	assert.NotContains(t, w.Body.String(), "response.completed")
	assert.Equal(t, 1, strings.Count(w.Body.String(), "event: response.failed"))
}
