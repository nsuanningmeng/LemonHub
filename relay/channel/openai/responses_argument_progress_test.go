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
	"github.com/tidwall/gjson"
)

func TestResponsesArgumentProgressSnapshots(t *testing.T) {
	const created = `{"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}`
	const searchAdded = `{"type":"response.output_item.added","output_index":0,"item":{"type":"tool_search_call","id":"ts","call_id":"call_test_3","execution":"client","status":"in_progress","arguments":{}}}`
	const progress = `{"type":"response.in_progress","response":{"status":"in_progress","output":[{"type":"tool_search_call","id":"ts","call_id":"call_test_3","execution":"client","status":"in_progress","arguments":{"query":"a"}}]}}`
	const head = `{"type":"response.tool_search_call_arguments.delta","item_id":"ts","delta":"{\"query\":\"a"}`
	const tail = `{"type":"response.tool_search_call_arguments.delta","item_id":"ts","delta":"dd\"}"}`
	const first = `{"type":"response.tool_search_call_arguments.delta","item_id":"ts","delta":"{\"query\":\"a\"}"}`
	const second = `{"type":"response.tool_search_call_arguments.delta","item_id":"ts","delta":"{\"query\":\"add\"}"}`
	const argsDone = `{"type":"response.tool_search_call_arguments.done","item_id":"ts","arguments":{"query":"add"}}`
	search := strings.Replace(liteSearchCall, `"type":`, `"id":"ts","type":`, 1)
	const functionAdded = `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc","call_id":"call_test_1","name":"echo_word","status":"in_progress","arguments":""}}`
	const functionDelta = `{"type":"response.function_call_arguments.delta","item_id":"fc","delta":"{\"word\":\"lemon\"}"}`
	const functionProgress = `{"type":"response.in_progress","response":{"status":"in_progress","output":[` + liteCall + `]}}`

	const functionHead = `{"type":"response.function_call_arguments.delta","item_id":"fc","delta":"{\"word\":\"le"}`
	const functionTail = `{"type":"response.function_call_arguments.delta","item_id":"fc","delta":"mon\"}"}`
	prefix := strings.NewReplacer(`"completed"`, `"in_progress"`, `lemon\"}`, `le`).Replace(functionProgress)
	for _, tc := range []struct {
		name, added, item string
		frames            []string
		valid             bool
	}{
		{"search split around progress", searchAdded, search, []string{head, progress, tail}, true},
		{"search split before arguments done", searchAdded, search, []string{head, progress, tail, argsDone}, true},
		{"progress cannot separate two search objects", searchAdded, search, []string{first, progress, second}, false},
		{"arguments done cannot replace two objects", searchAdded, search, []string{first, progress, second, argsDone}, false},
		{"progress conflicts with search input", searchAdded, search, []string{head, strings.Replace(progress, `"a"`, `"b"`, 1), tail}, false},
		{"function split around progress", functionAdded, liteCall, []string{functionHead, prefix, functionTail}, true},
		{"function progress conflicts with input", functionAdded, liteCall, []string{functionHead, strings.Replace(prefix, `\"le`, `\"or`, 1), functionTail}, false},
		{"function snapshot matches input", functionAdded, liteCall, []string{functionDelta, functionProgress}, true},
		{"progress cannot separate two function objects", functionAdded, liteCall, []string{functionDelta, functionProgress, functionDelta}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr(`{"tools":[`+liteSearch+`,`+liteEcho+`]}`, &req))
			info.Request, info.RelayFormat, info.RelayMode = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses
			done := `{"type":"response.output_item.done","output_index":0,"item":` + tc.item + `}`
			completed := `{"type":"response.completed","response":{"status":"completed","output":[` + tc.item + `]}}`
			frames := append([]string{created, tc.added}, tc.frames...)
			body := "data: " + strings.Join(append(frames, done, completed), "\n\ndata: ") + "\n\n"
			usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			wire := w.Body.String()
			if tc.valid {
				require.Nil(t, err)
				require.NotNil(t, usage)
				args := gjson.Get(tc.item, "arguments").String()
				assert.Equal(t, service.CountTextToken(args, info.UpstreamModelName), usage.CompletionTokens)
				assert.Contains(t, wire, done)
				assert.Equal(t, 1, strings.Count(wire, "event: response.output_item.done"))
				assert.Equal(t, 1, strings.Count(wire, "event: response.completed"))
				return
			}
			require.NotNil(t, err)
			assert.Nil(t, usage)
			assert.Equal(t, "invalid_tool", info.StreamOutcome().ResponseFailure)
			assert.Equal(t, 1, strings.Count(wire, "event: response.failed"))
			assert.NotContains(t, wire, "event: response.output_item")
			assert.NotContains(t, wire, "event: response.completed")
		})
	}
}
