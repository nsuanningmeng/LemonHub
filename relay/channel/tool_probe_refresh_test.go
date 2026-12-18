package channel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type refreshProbeAdaptor struct {
	Adaptor
	header    http.Header
	err       error
	deadlines []time.Time
}

func (a *refreshProbeAdaptor) SetupRequestHeader(c *gin.Context, header *http.Header, info *relaycommon.RelayInfo) error {
	if a.err != nil {
		return a.err
	}
	if !info.IsChannelTest || info.Request != nil || info.ToolChatRequest != nil {
		return errors.New("unexpected client data on probe")
	}
	if deadline, ok := c.Request.Context().Deadline(); ok {
		a.deadlines = append(a.deadlines, deadline)
	}
	SetupApiRequestHeader(info, c, header)
	header.Set("Authorization", "Bearer "+info.ApiKey)
	a.header = *header
	return nil
}

func TestToolProbeSharesForegroundDeadline(t *testing.T) {
	service.InitHttpClient()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ignored"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(server.Close)
	short, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for _, parent := range []context.Context{t.Context(), short} {
		adapter := &refreshProbeAdaptor{}
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
		probe := toolProbe{adaptor: adapter, info: info, model: "model", url: server.URL}
		assert.Equal(t, service.ToolUnknown, probe.detect(parent))
		require.Len(t, adapter.deadlines, 2)
		assert.Equal(t, adapter.deadlines[0], adapter.deadlines[1], "the fallback must not reset the native probe's deadline")
		if parent == short {
			deadline, _ := short.Deadline()
			assert.Equal(t, deadline, adapter.deadlines[0])
		}
	}
}

func TestToolProbeDetachedRefresh(t *testing.T) {
	service.InitHttpClient()
	for _, tc := range []struct {
		name   string
		stream bool
		want   service.ToolStrategy
		calls  int32
	}{
		{"native stream", true, service.ToolNative, 1},
		{"enterprise prompt fallback", false, service.ToolPrompt, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				assert.Equal(t, "/route/chat?deployment=fixed", r.RequestURI)
				assert.Equal(t, "upstream.test", r.Host)
				assert.Equal(t, "Bearer original", r.Header.Get("Authorization"))
				assert.Equal(t, "static", r.Header.Get("X-Route"))
				assert.Empty(t, r.Header.Get("X-Client"))
				assert.Empty(t, r.Header.Get("Idempotency-Key"))
				assert.Empty(t, r.Header.Get("X-Idempotency-Key"))
				raw, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.NotContains(t, string(raw), "private")
				body := gjson.ParseBytes(raw)
				assert.Equal(t, "mapped-model", body.Get("model").String())
				assert.Equal(t, tc.stream, body.Get("stream").Bool())
				if tc.stream {
					assert.Equal(t, "text/event-stream", r.Header.Get("Accept"))
					key := body.Get("tools.0.function.parameters.properties.key.enum.0").String()
					assert.NotEmpty(t, key)
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"id":"c","type":"function","function":{"name":"verify_tool","arguments":"{\"key\":\"%s\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", key)
					return
				}
				if body.Get("tools").Exists() {
					_, _ = io.WriteString(w, `{"success":true,"data":{"choices":[{"message":{"content":"ignored"},"finish_reason":"stop"}]}}`)
					return
				}
				match := regexp.MustCompile(`"enum":\["(.*?)"\]`).FindStringSubmatch(body.Get("messages.0.content").String())
				if assert.Len(t, match, 2) {
					_, _ = fmt.Fprintf(w, `{"success":true,"data":{"choices":[{"message":{"content":"<tool_calls>[{\"name\":\"verify_tool\",\"arguments\":{\"key\":\"%s\"}}]</tool_calls>"},"finish_reason":"stop"}]}}`, match[1])
				}
			}))
			t.Cleanup(server.Close)

			enterprise := !tc.stream
			adapter := &refreshProbeAdaptor{}
			request := &dto.GeneralOpenAIRequest{Messages: []dto.Message{{Role: "user", Content: "private"}}}
			info := &relaycommon.RelayInfo{
				Request: request, UseRuntimeHeadersOverride: true,
				RuntimeHeadersOverride: map[string]any{"X-Client": "private"},
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType: constant.ChannelTypeOpenRouter, ApiKey: "original", ToolChatRequest: request,
					ChannelOtherSettings: dto.ChannelOtherSettings{OpenRouterEnterprise: &enterprise},
					HeadersOverride: map[string]any{
						"Host": "upstream.test", "X-Route": "static", "X-Client": "{client_header:X-Client}",
						"Idempotency-Key": "one", "X-Idempotency-Key": "two",
					},
				},
			}
			probe := toolProbe{adaptor: adapter, info: info, model: "mapped-model", stream: tc.stream, url: server.URL + "/route/chat?deployment=fixed"}
			detect := probe.backgroundDetector()
			require.NotNil(t, detect)
			require.NotNil(t, adapter.header)
			require.Zero(t, calls.Load(), "preparing a refresh must not contact the upstream")

			// Simulate a retry replacing the channel before the refresh runs.
			enterprise = false
			adapter.err = errors.New("adaptor no longer available")
			require.Len(t, adapter.header["Authorization"], 1)
			adapter.header["Authorization"][0] = "changed"
			info.HeadersOverride["X-Route"] = "other"
			info.ChannelSetting.Proxy = "invalid://proxy"
			info.ChannelMeta = &relaycommon.ChannelMeta{ApiKey: "other"}
			cancelled, cancel := context.WithCancel(t.Context())
			cancel()
			assert.Equal(t, service.ToolUnknown, detect(cancelled))
			assert.Zero(t, calls.Load())
			assert.Equal(t, tc.want, detect(t.Context()))
			assert.Equal(t, tc.calls, calls.Load())
		})
	}
}

func TestToolProbeSkipsUnsafeRefresh(t *testing.T) {
	adapter := &refreshProbeAdaptor{}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeVertexAi}}
	probe := toolProbe{adaptor: adapter, info: info, url: "https://example.com/v1/chat/completions"}
	assert.Nil(t, probe.backgroundDetector())
	assert.Nil(t, adapter.header, "Vertex auth must not run on the request path")
	info.ChannelType = constant.ChannelTypeOpenAI
	adapter.err = errors.New("failed auth")
	assert.Nil(t, probe.backgroundDetector())
}
