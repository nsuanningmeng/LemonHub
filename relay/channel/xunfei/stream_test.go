package xunfei

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestXunfeiCancellationAndTerminalUsage(t *testing.T) {
	for _, scenario := range []string{"cancel", "stream", "buffered"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var upgrader websocket.Upgrader
			serverDone := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(serverDone)
				conn, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer conn.Close()
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
				if scenario == "cancel" {
					cancel()
					_, _, _ = conn.ReadMessage()
					return
				}
				_ = conn.WriteJSON(map[string]any{"payload": map[string]any{"choices": map[string]any{"status": 1, "text": []map[string]string{{"content": "hello"}}}}})
				_ = conn.WriteJSON(map[string]any{"payload": map[string]any{"choices": map[string]any{"status": 2, "text": []map[string]string{{"content": "!"}}}, "usage": map[string]any{"text": map[string]int{"prompt_tokens": 12, "completion_tokens": 2, "total_tokens": 14}}}})
			}))
			defer server.Close()
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
			info := &relaycommon.RelayInfo{IsStream: scenario != "buffered", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "SparkDesk"}}
			var usage *dto.Usage
			var apiErr *types.NewAPIError
			done := make(chan struct{})
			go func() {
				defer close(done)
				usage, apiErr = xunfeiChat(c, info, dto.GeneralOpenAIRequest{}, "general", "ws"+strings.TrimPrefix(server.URL, "http"), "test-app")
			}()
			select {
			case <-done:
			case <-time.After(8 * time.Second):
				t.Fatal("websocket reader did not stop")
			}
			select {
			case <-serverDone:
			case <-time.After(8 * time.Second):
				t.Fatal("upstream connection not released")
			}
			require.Nil(t, apiErr)
			if scenario == "cancel" {
				assert.True(t, info.StreamOutcome().CancelledWithoutBillableOutput)
				assert.Empty(t, rec.Body.String())
				return
			}
			require.NotNil(t, usage)
			assert.Equal(t, 14, usage.TotalTokens)
			assert.Contains(t, rec.Body.String(), "hello")
			assert.Contains(t, rec.Body.String(), "!")
			assert.Equal(t, info.IsStream, strings.Contains(rec.Body.String(), "[DONE]"))
		})
	}
}
