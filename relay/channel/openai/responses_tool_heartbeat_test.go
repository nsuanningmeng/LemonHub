package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type codexHeartbeatWriter struct {
	*httptest.ResponseRecorder
	progress chan string
}

func (w *codexHeartbeatWriter) Flush() {
	w.ResponseRecorder.Flush()
	if strings.Contains(w.Body.String(), `data: {"type":"ping"}`) {
		select {
		case w.progress <- w.Body.String():
		default:
		}
	}
}

// Withhold the rest of the upstream response until Codex has received an
// actual SSE event. Comments alone do not wake its eventsource reader.
func TestResponsesBufferedCodexToolHeartbeat(t *testing.T) {
	settings := operation_setting.GetGeneralSetting()
	enabled, seconds := settings.PingIntervalEnabled, settings.PingIntervalSeconds
	settings.PingIntervalEnabled, settings.PingIntervalSeconds = false, 1
	t.Cleanup(func() { settings.PingIntervalEnabled, settings.PingIntervalSeconds = enabled, seconds })
	w := &codexHeartbeatWriter{httptest.NewRecorder(), make(chan string, 1)}
	c, info := streamFrameFixture(t, w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("X-OpenAI-Internal-Codex-Responses-Lite", "true")
	var req dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(`{"model":"gpt-6.3-astra","stream":true,`+liteInput+`}`, &req))
	info.Request, info.RelayFormat, info.RelayMode, info.DisablePing = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses, false
	const created = `{"type":"response.created","response":{"id":"resp","status":"in_progress"}}`
	const added = `{"type":"response.output_item.added","output_index":0,"item":{"type":"custom_tool_call","id":"ct","name":"exec","namespace":"functions","call_id":"call_test_2","input":"","status":"in_progress"}}`
	const delta = `{"type":"response.custom_tool_call_input.delta","item_id":"ct","output_index":0,"delta":"text(1)"}`
	const done = `{"type":"response.output_item.done","output_index":0,"item":` + liteCustom + `}`
	const terminal = `{"type":"response.completed","response":{"status":"completed","output":[` + liteCustom + `],"usage":{"input_tokens":10,"output_tokens":2394,"total_tokens":2404}}}`
	reader, writer := io.Pipe()
	finished := make(chan struct{})
	var usage *dto.Usage
	var apiErr *types.NewAPIError
	go func() {
		defer close(finished)
		usage, apiErr = OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: reader})
	}()
	defer func() {
		_ = writer.Close()
		<-finished
	}()
	_, err := io.WriteString(writer, "data: "+strings.Join([]string{created, added, delta}, "\n\ndata: ")+"\n\n")
	require.NoError(t, err)
	select {
	case wire := <-w.progress:
		assert.Contains(t, wire, created)
		assert.NotContains(t, wire, "custom_tool_call")
		assert.NotContains(t, wire, "text(1)")
		assert.NotContains(t, wire, "response.completed")
	case <-time.After(5 * time.Second):
		t.Fatal("Codex received no SSE event while the tool was held for validation")
	}
	_, err = io.WriteString(writer, "data: "+done+"\n\ndata: "+terminal+"\n\n")
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	<-finished
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 2394, usage.CompletionTokens)
	assert.EqualValues(t, 5, info.ReceivedResponseCount)
	wire := w.Body.String()
	for _, event := range []string{added, delta, done, terminal} {
		assert.Equal(t, 1, strings.Count(wire, event))
	}
	assert.NotContains(t, wire, "response.failed")
}
