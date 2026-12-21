package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesLiteCustomUsageWithoutUpstreamTotals(t *testing.T) {
	const added = `{"type":"response.output_item.added","output_index":0,"item":{"type":"custom_tool_call","namespace":"functions","name":"exec","id":"ct","call_id":"call_test_2","input":""}}`
	const delta = `{"type":"response.custom_tool_call_input.delta","output_index":0,"delta":"text(1)"}`
	const inputDone = `{"type":"response.custom_tool_call_input.done","item_id":"ct","input":"text(1)"}`
	const done = `{"type":"response.output_item.done","item":` + liteCustom + `}`
	const terminal = `{"type":"response.completed","response":{"status":"completed","output":[` + liteCustom + `]}}`
	const noSnapshot = `{"type":"response.completed","response":{"status":"completed"}}`
	for _, tc := range []struct {
		name   string
		events []string
	}{
		{"index and ID refer to one output", []string{added, delta, inputDone, done, terminal}},
		{"completed input without deltas", []string{added, inputDone, noSnapshot}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := streamFrameFixture(t, httptest.NewRecorder())
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr("{"+liteInput+"}", &req))
			info.Request, info.RelayFormat, info.RelayMode = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses
			body := "data: " + strings.Join(tc.events, "\n\ndata: ") + "\n\n"
			usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, err)
			require.NotNil(t, usage)
			assert.Equal(t, info.GetEstimatePromptTokens(), usage.PromptTokens)
			assert.Equal(t, service.CountTextToken("text(1)", info.UpstreamModelName), usage.CompletionTokens)
		})
	}
}

func TestResponsesLiteSearchUsesDeclaredPriceOnce(t *testing.T) {
	const search = `{"type":"web_search_call","id":"ws","status":"completed"}`
	const file = `{"type":"file_search_call","id":"fs","status":"completed"}`
	const output = `{"status":"completed","output":[` + search + `,` + file + `]}`
	const terminal = "data: " + `{"type":"response.completed","response":` + output + `}` + "\n\n"
	const done = "data: " + `{"type":"response.output_item.done","output_index":0,"item":` + search + `}` + "\n\n"
	for _, tc := range []struct {
		name, body string
		stream     bool
	}{
		{"json", output, false},
		{"snapshot", terminal, true},
		{"item and snapshot", done + terminal, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := streamFrameFixture(t, httptest.NewRecorder())
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr(`{"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"web_search"},{"type":"file_search","vector_store_ids":["vs"]}]}]}`, &req))
			info.Request, info.RelayFormat, info.RelayMode, info.IsStream = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses, tc.stream
			handler := OaiResponsesHandler
			if tc.stream {
				handler = OaiResponsesStreamHandler
			}
			_, err := handler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body))})
			require.Nil(t, err)
			require.NotNil(t, info.ResponsesUsageInfo)
			assert.NotContains(t, info.BuiltInTools, dto.BuildInToolWebSearchPreview)
			for _, key := range []string{dto.BuildInToolWebSearch, dto.BuildInToolFileSearch} {
				require.Contains(t, info.BuiltInTools, key)
				assert.Equal(t, 1, info.BuiltInTools[key].CallCount)
			}
		})
	}
}

func TestResponsesLiteSearchBeforeGenerationFailure(t *testing.T) {
	for _, kind := range []string{dto.BuildInToolWebSearch, dto.BuildInToolFileSearch} {
		t.Run(kind, func(t *testing.T) {
			c, info := streamFrameFixture(t, httptest.NewRecorder())
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr(`{"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"web_search"},{"type":"file_search","vector_store_ids":["vs"]}]}]}`, &req))
			info.Request, info.RelayFormat, info.RelayMode = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses
			const snapshot = `{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"generation failed after search"},"output":[{"id":"ws","type":"web_search_call","status":"completed"},{"id":"invalid","type":"web_search_call","status":"failed"}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`
			failed := strings.ReplaceAll(snapshot, "web_search_call", kind+"_call")
			usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("data: " + failed + "\n\n"))})
			require.Nil(t, err)
			require.NotNil(t, usage)
			assert.Equal(t, 12, usage.TotalTokens)
			assert.Equal(t, "stream_error", info.StreamOutcome().ResponseFailure)
			require.Contains(t, info.BuiltInTools, kind)
			assert.Equal(t, 1, info.BuiltInTools[kind].CallCount)
		})
	}
}
