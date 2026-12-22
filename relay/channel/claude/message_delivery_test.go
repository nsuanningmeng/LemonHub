package claude

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func claudeDeliveryFixture(body string) (*gin.Context, *httptest.ResponseRecorder, *http.Response, *relaycommon.RelayInfo) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "public-model"},
		StartTime:   time.Now(),
	}
	return c, w, resp, info
}

func TestClaudeMessageDelivery(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		wantError  bool
	}{
		{"text without optional stop reason", `{"type":"message","role":"assistant","content":[{"type":"text","text":"ok"}]}`, false},
		{"tool", `{"type":"message","content":[{"type":"tool_use","id":"tool","name":"lookup","input":{}}],"stop_reason":"tool_use"}`, false},
		{"empty", `{"type":"message","content":[],"stop_reason":"end_turn"}`, true},
		{"blank", `{"type":"message","content":[{"type":"text","text":"  "}]}`, true},
		{"embedded error", `{"type":"message","error":{"message":"untyped"},"content":[{"type":"text","text":"ok"}]}`, true},
		{"refusal", `{"type":"message","content":[{"type":"text","text":"sorry"}],"stop_reason":"refusal"}`, false},
		{"token limit", `{"type":"message","content":[{"type":"text","text":"partial"}],"stop_reason":"max_tokens"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w, resp, info := claudeDeliveryFixture(tc.body)
			_, err := ClaudeHandler(c, resp, info)
			if tc.wantError {
				require.NotNil(t, err)
				assert.Empty(t, w.Body.String())
				return
			}
			require.Nil(t, err)
			assert.Equal(t, tc.body, w.Body.String())
		})
	}
}

func TestClaudeStreamDeliveryAndPartialUsage(t *testing.T) {
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = old })
	const start = `data: {"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"public-model","content":[],"usage":{"input_tokens":10,"output_tokens":0}}}` + "\n\n"
	const text = `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}` + "\n\n"
	const tool = `data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tool","name":"lookup","input":{}}}` + "\n\n"
	const failure = `data: {"type":"error","error":{"message":"untyped"}}` + "\n\n"
	const delta = `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}` + "\n\n"
	const stop = `data: {"type":"message_stop"}` + "\n\n"
	for _, tc := range []struct {
		name, body                    string
		responses, wantError, partial bool
	}{
		{name: "text", body: start + text + delta + stop},
		{name: "tool", body: start + tool + delta + stop},
		{name: "empty", body: start + delta + stop, wantError: true},
		{name: "truncated", body: start + text + delta, wantError: true, partial: true},
		{name: "token limit", body: start + text + strings.Replace(delta, "end_turn", "max_tokens", 1) + stop},
		{name: "embedded error", body: start + text + failure + delta + stop, wantError: true, partial: true},
		{name: "Responses text", body: start + text + delta + stop, responses: true},
		{name: "Responses empty", body: start + delta + stop, responses: true, wantError: true},
		{name: "Responses truncated", body: start + text + delta, responses: true, wantError: true, partial: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w, resp, info := claudeDeliveryFixture(tc.body)
			info.IsStream = true
			handler := ClaudeStreamHandler
			if tc.responses {
				info.RelayFormat = types.RelayFormatOpenAIResponses
				handler = ClaudeResponsesStreamHandler
			}
			usage, err := handler(c, resp, info)
			if tc.wantError {
				require.NotNil(t, err)
				assert.Nil(t, usage)
				assert.NotContains(t, w.Body.String(), "event: message_stop")
				assert.NotContains(t, w.Body.String(), "event: response.completed")
				assert.Equal(t, tc.partial, info.StreamOutcome().PartialUsage != nil)
				return
			}
			require.Nil(t, err)
			require.NotNil(t, usage)
			assert.Equal(t, 2, usage.CompletionTokens)
			if tc.responses {
				assert.Contains(t, w.Body.String(), "event: response.completed")
			} else {
				assert.Contains(t, w.Body.String(), "message_delta")
			}
		})
	}
}

type claudeDeliveryWriter struct {
	*httptest.ResponseRecorder
	failOn string
}

func (w *claudeDeliveryWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.failOn) {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseRecorder.Write(p)
}

func (w *claudeDeliveryWriter) WriteString(p string) (int, error) {
	return w.Write([]byte(p))
}

func TestClaudePartialBillingOnlyIncludesWrittenContent(t *testing.T) {
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = old })
	const start = `data: {"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"public-model","content":[],"usage":{"input_tokens":12,"cache_read_input_tokens":3,"output_tokens":1}}}` + "\n\n"
	const text = `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"hello from the first block"}}` + "\n\n"
	const delta = `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hidden content must never count"}}` + "\n\n"
	const failure = `data: {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}` + "\n\n"
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses} {
		for _, tc := range []struct {
			name, body, failOn string
			delivered, retry   bool
		}{
			{"before start", failure, "unused", false, true},
			{"metadata", start + failure, "unused", false, false},
			{"failed first content", start + text + failure, "hello from", false, false},
			{"first block", start + text + failure, "unused", true, false},
			{"malformed tool delta", start + text + `data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta"}}` + "\n\n", "unused", true, false},
			{"failed second content", start + text + delta + failure, "hidden content", true, false},
		} {
			t.Run(string(format)+"/"+tc.name, func(t *testing.T) {
				_, _, resp, info := claudeDeliveryFixture(tc.body)
				w := &claudeDeliveryWriter{httptest.NewRecorder(), tc.failOn}
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
				info.IsStream, info.DisablePing, info.RelayFormat = true, true, format
				handler := ClaudeStreamHandler
				if format == types.RelayFormatOpenAIResponses {
					handler = ClaudeResponsesStreamHandler
				}
				usage, apiErr := handler(c, resp, info)
				require.NotNil(t, apiErr)
				assert.Nil(t, usage)
				assert.Equal(t, !tc.retry, types.IsSkipRetryError(apiErr))
				assert.NotContains(t, w.Body.String(), "hidden content")
				assert.NotContains(t, w.Body.String(), "[DONE]")
				assert.NotContains(t, w.Body.String(), "response.completed")
				if tc.retry {
					assert.Empty(t, w.Body.String())
					assert.Empty(t, info.StreamOutcome().ResponseFailure)
				}
				partial := info.StreamOutcome().PartialUsage
				if !tc.delivered {
					assert.Nil(t, partial)
					assert.NotContains(t, w.Body.String(), "hello from")
					return
				}
				assert.Contains(t, w.Body.String(), "hello from")
				require.NotNil(t, partial)
				require.NotNil(t, partial.BillingUsage)
				require.NotNil(t, partial.BillingUsage.ClaudeUsage)
				billed := partial.BillingUsage.ClaudeUsage
				assert.Equal(t, 12, billed.InputTokens)
				assert.Equal(t, 3, billed.CacheReadInputTokens)
				assert.Equal(t, service.CountTextToken("hello from the first block", "public-model"), billed.OutputTokens)
				assert.Equal(t, billed.OutputTokens, partial.CompletionTokens)
			})
		}
	}
}

func TestClaudeStreamCancelledAfterStartIsFree(t *testing.T) {
	c, _, _, info := claudeDeliveryFixture("")
	ctx, cancel := context.WithCancel(c.Request.Context())
	t.Cleanup(cancel)
	c.Request = c.Request.WithContext(ctx)
	stream := NewStream(c, info)
	require.Nil(t, stream.HandleData(c, info, `{"type":"message_start","message":{"id":"msg","model":"test","usage":{"input_tokens":12,"output_tokens":1}}}`, false))
	cancel()
	_, err := stream.Finish(c, info, nil)
	require.Nil(t, err)
	assert.True(t, info.IsPureDownstreamCancellation())
	assert.True(t, info.StreamOutcome().CancelledWithoutBillableOutput)
	assert.Nil(t, info.StreamOutcome().PartialUsage)
}

func TestClaudeStreamMissingFinalCountUsesDeliveredText(t *testing.T) {
	c, _, _, info := claudeDeliveryFixture("")
	stream := NewStream(c, info)
	for _, frame := range []string{
		`{"type":"message_start","message":{"id":"msg","model":"test","usage":{"input_tokens":12,"output_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"hello from the first block"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`,
		`{"type":"message_stop"}`,
	} {
		require.Nil(t, stream.HandleData(c, info, frame, false))
	}
	usage, err := stream.Finish(c, info, nil)
	require.Nil(t, err)
	require.NotNil(t, usage)
	require.NotNil(t, usage.BillingUsage)
	require.NotNil(t, usage.BillingUsage.ClaudeUsage)
	assert.Equal(t, service.EstimateTokenByModel("test", "hello from the first block"), usage.BillingUsage.ClaudeUsage.OutputTokens)
	assert.True(t, usage.BillingUsage.Estimated)
	assert.True(t, info.StreamOutcome().UpstreamCompleted)
}
