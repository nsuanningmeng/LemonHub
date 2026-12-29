package claude

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeFirstResponseSkipsMetadata(t *testing.T) {
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = old })
	for _, tc := range []struct {
		name, event string
		want        bool
	}{
		{"empty block", `{"type":"content_block_start","content_block":{"type":"text","text":""}}`, false},
		{"heartbeat", `{"type":"ping"}`, false},
		{"text", `{"type":"content_block_delta","delta":{"type":"text_delta","text":" "}}`, true},
		{"thinking", `{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"think"}}`, true},
		{"tool", `{"type":"content_block_start","content_block":{"type":"tool_use","name":"weather","id":"tool_1"}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			info := relaycommon.GenRelayInfoClaude(c, &dto.ClaudeRequest{Model: "test"})
			info.DisablePing = true
			body := strings.Join([]string{`data: {"type":"message_start","message":{"id":"msg"}}`, "data: " + tc.event, `data: {"type":"message_stop"}`, ""}, "\n\n")
			var received []string
			err := scanClaudeStream(c, &http.Response{Body: io.NopCloser(strings.NewReader(body))}, info, &ClaudeResponseInfo{}, func(data string, _ *helper.StreamResult) { received = append(received, data) })
			require.Nil(t, err)
			require.Len(t, received, 3)
			assert.Equal(t, tc.event, received[1])
			assert.Equal(t, tc.want, info.HasSendResponse())
		})
	}
}
