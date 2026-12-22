package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesStreamProjectsNetworkErrorsAfterClassification(t *testing.T) {
	const delta = `{"type":"response.output_text.delta","delta":"dial tcp 192.0.2.11:443 in generated text"}`
	const failed = `{"type":"response.failed","sequence_number":9007199254740993,"response":{"status":"failed","error":{"code":"rate_limit_exceeded","message":"dial tcp 192.0.2.10:443: refused","metadata":{"host":"node.invalid","port":443}},"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}`
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.RelayFormat = types.RelayFormatOpenAIResponses
	body := "data: " + delta + "\n\ndata: " + failed + "\n\n"
	usage, apiErr := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 5, usage.TotalTokens)
	assert.Equal(t, http.StatusTooManyRequests, info.StreamOutcome().UpstreamFailureStatus)
	assert.Equal(t, "stream_error", info.StreamOutcome().ResponseFailure)
	wire := w.Body.String()
	assert.Equal(t, 1, strings.Count(wire, "event: response.failed\n"))
	assert.Contains(t, wire, delta)
	assert.Contains(t, wire, `"sequence_number":9007199254740993`)
	assert.Contains(t, wire, kitutil.NetworkErrorMessage)
	assert.NotContains(t, wire, "192.0.2.10")
	assert.NotContains(t, wire, "node.invalid")
}

func TestRealtimePublicErrorsPreserveSuccessFramesAndUsage(t *testing.T) {
	client, downstream := realtimeShutdownWebsocketPair(t)
	target, upstream := realtimeShutdownWebsocketPair(t)
	c, info := streamFrameFixture(t, httptest.NewRecorder())
	info.ClientWs, info.TargetWs = downstream, target
	info.PriceData.FreeModel = true
	finished := make(chan *dto.RealtimeUsage, 1)
	go func() {
		_, usage := OpenaiRealtimeHandler(c, info)
		finished <- usage
	}()
	require.NoError(t, client.SetReadDeadline(time.Now().Add(5*time.Second)))
	const ok = `{"type":"response.done", "response":{"status":"completed","output":[{"message":"dial tcp 192.0.2.11:443 in generated text"}],"usage":{"total_tokens":3,"input_tokens":3}}}`
	const detail = `{"message":"dial tcp 192.0.2.10:443: refused","metadata":{"host":"node.invalid","port":443}}`
	for _, input := range []string{
		ok,
		`{"type":"error","error":` + detail + `}`,
		`{"type":"conversation.item.input_audio_transcription.failed","error":` + detail + `}`,
		`{"type":"response.done","response":{"status":"failed","status_details":{"type":"failed","error":` + detail + `},"usage":{"total_tokens":2,"output_tokens":2}}}`,
	} {
		require.NoError(t, upstream.WriteMessage(websocket.TextMessage, []byte(input)))
		_, wire, err := client.ReadMessage()
		require.NoError(t, err)
		if input == ok {
			assert.Equal(t, ok, string(wire))
			continue
		}
		assert.Contains(t, string(wire), kitutil.NetworkErrorMessage)
		assert.NotContains(t, string(wire), "192.0.2.10")
		assert.NotContains(t, string(wire), "node.invalid")
	}
	require.NoError(t, client.Close())
	select {
	case usage := <-finished:
		require.NotNil(t, usage)
		assert.Equal(t, 5, usage.TotalTokens)
		assert.Equal(t, 3, usage.InputTokens)
		assert.Equal(t, 2, usage.OutputTokens)
	case <-time.After(5 * time.Second):
		t.Fatal("realtime relay did not stop after disconnect")
	}
}

func TestImageStreamProjectsOnlyFailureEvents(t *testing.T) {
	const completed = `{"type":"image_generation.completed", "error":null,"message":"dial tcp 192.0.2.11:443 in generated text","usage":{"input_tokens":3,"output_tokens":2}}`
	for _, failure := range []string{
		`data: {"type":"upstream_error","error":{"message":"dial tcp 192.0.2.10:443: refused"}}`,
		"event: error\n" + `data: {"message":"dial tcp 192.0.2.10:443: refused"}`,
	} {
		w := httptest.NewRecorder()
		c, info := streamFrameFixture(t, w)
		body := "data: " + completed + "\n\n" + failure + "\n\n"
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
		usage, apiErr := OpenaiImageStreamHandler(c, info, resp)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 5, usage.TotalTokens)
		assert.Contains(t, w.Body.String(), completed)
		assert.Contains(t, w.Body.String(), kitutil.NetworkErrorMessage)
		assert.NotContains(t, w.Body.String(), "192.0.2.10")
	}
}

func TestImageAndCompactionProjectUntypedErrorDetails(t *testing.T) {
	const body = `{"error":{"message":"dial tcp 192.0.2.10:443: refused"},"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}`
	for _, image := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, info := streamFrameFixture(t, w)
		info.IsStream = false
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
		var usage *dto.Usage
		var apiErr *types.NewAPIError
		if image {
			usage, apiErr = OpenaiImageHandler(c, info, resp)
		} else {
			usage, apiErr = OaiResponsesCompactionHandler(c, resp)
		}
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 5, usage.TotalTokens)
		assert.Contains(t, w.Body.String(), kitutil.NetworkErrorMessage)
		assert.NotContains(t, w.Body.String(), "192.0.2.10")
	}
}
