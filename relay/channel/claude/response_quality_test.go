package claude

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeExplicitNoneWithMixedTools(t *testing.T) {
	// Hosted tools bypass prompt emulation. The client's explicit choice
	// still determines whether a custom tool_use may be delivered.
	const request = `{"tools":[{"name":"find","input_schema":{"type":"object"}},{"type":"web_search_20250305","name":"web_search"}],"tool_choice":{"type":"%s"}}`
	const reply = `{"type":"message","role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"call_1","name":"find","input":{}}],"usage":{"input_tokens":5,"output_tokens":9}}`
	for _, choice := range []string{"none", "auto"} {
		t.Run(choice, func(t *testing.T) {
			var req dto.ClaudeRequest
			require.NoError(t, common.UnmarshalJsonStr(fmt.Sprintf(request, choice), &req))
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			info := mappedClaudeResponseInfo(types.RelayFormatClaude)
			info.Request = &req
			resp := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(reply))}
			usage, err := ClaudeHandler(c, resp, info)
			if choice == "none" {
				require.NotNil(t, err)
				assert.Equal(t, http.StatusBadGateway, err.StatusCode)
				assert.Nil(t, usage)
				assert.NotContains(t, w.Body.String(), "call_1")
				return
			}
			require.Nil(t, err)
			require.NotNil(t, usage)
			assert.Contains(t, w.Body.String(), "call_1")
		})
	}
}

func TestClaudeThinkingOnlyAbortsBeforeSuccessTerminal(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses} {
		t.Run(string(format), func(t *testing.T) {
			body, usage, err := claudeToolReply(t, format, nil, claudeToolStart, `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"private"}}`, claudeToolEnd, claudeToolStop)
			require.NotNil(t, err)
			assert.Nil(t, usage)
			assert.NotContains(t, body, "message_stop")
			assert.NotContains(t, body, "response.completed")
			assert.NotContains(t, body, "[DONE]")
		})
	}
}

func TestClaudeRejectBrokenNativeCallBeforeDelivery(t *testing.T) {
	body, usage, err := claudeToolReply(t, types.RelayFormatClaude, &toolcompat.Policy{Allowed: map[string]bool{"find": true}}, claudeToolStart, `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"invalid_call","name":"find","input":{}}}`, `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{not_json"}}`, claudeTextEnd, claudeToolEnd, claudeToolStop)
	require.NotNil(t, err)
	assert.Nil(t, usage)
	assert.NotContains(t, body, "invalid_call")
	assert.NotContains(t, body, "message_stop")
}

func TestClaudeLimitedToolArgumentsDoNotDegrade(t *testing.T) {
	var observations []string
	policy := &toolcompat.Policy{Allowed: map[string]bool{"find": true}, Required: true, OnObservation: func(reason string) { observations = append(observations, reason) }}
	limited := `{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":12}}`
	body, usage, err := claudeToolReply(t, types.RelayFormatClaude, policy, claudeToolStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"unfinished","name":"find","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{"}}`,
		claudeTextEnd, limited, claudeToolStop)
	require.Nil(t, err)
	require.NotNil(t, usage)
	assert.Equal(t, 12, usage.CompletionTokens)
	assert.Contains(t, body, "max_tokens")
	assert.NotContains(t, body, "unfinished")
	assert.Empty(t, observations)
}

func TestClaudeInvisibleOutputAndErrorEventsCannotComplete(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses} {
		t.Run(string(format), func(t *testing.T) {
			for _, frame := range []string{
				`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"\u200b\u2060"}}`,
				"\n\nevent: error\ndata: " + `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"PRIVATE_FAILURE"}}`,
			} {
				body, usage, err := claudeToolReply(t, format, nil, claudeToolStart, frame, claudeToolEnd, claudeToolStop)
				require.NotNil(t, err)
				assert.Nil(t, usage)
				assert.NotContains(t, body, "PRIVATE_FAILURE")
				assert.NotContains(t, body, "message_stop")
				assert.NotContains(t, body, "response.completed")
				assert.NotContains(t, body, "[DONE]")
			}
		})
	}
}

func TestClaudeToolBufferNeverReleasesSSEErrorAsCall(t *testing.T) {
	policy := &toolcompat.Policy{Allowed: map[string]bool{"find": true}, Required: true}
	call := "\n\nevent: error\ndata: " + `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"hidden_call","name":"find","input":{}}}`
	end := `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":12}}`
	body, usage, err := claudeToolReply(t, types.RelayFormatClaude, policy, claudeToolStart, call, claudeTextEnd, end, claudeToolStop)
	require.NotNil(t, err)
	assert.Nil(t, usage)
	assert.NotContains(t, body, "hidden_call")
	assert.NotContains(t, body, "message_stop")
}
