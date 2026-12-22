package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/QuantumNous/new-api/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	liteEcho       = `{"type":"function","name":"echo_word","parameters":{"type":"object","properties":{"word":{"type":"string"}},"required":["word"]}}`
	liteExec       = `{"type":"namespace","name":"functions","tools":[{"type":"custom","name":"exec","format":{"type":"text"}}]}`
	liteSearch     = `{"type":"tool_search","execution":"client"}`
	liteInput      = `"input":[{"type":"message","role":"user","content":"Run"},{"type":"additional_tools","role":"developer","tools":[` + liteExec + `,` + liteSearch + `]},{"type":"additional_tools","role":"developer","tools":[` + liteEcho + `]}]`
	liteCall       = `{"type":"function_call","id":"fc","name":"echo_word","call_id":"call_test_1","status":"completed","arguments":"{\"word\":\"lemon\"}"}`
	liteCustom     = `{"type":"custom_tool_call","id":"ct","namespace":"functions","name":"exec","call_id":"call_test_2","status":"completed","input":"text(1)"}`
	liteSearchCall = `{"type":"tool_search_call","execution":"client","call_id":"call_test_3","status":"completed","arguments":{"query":"add"}}`
	shellCall      = `{"type":"shell_call","id":"sh","call_id":"call_shell","status":"completed","action":{"commands":["pwd"]}}`
	webSearchCall  = `{"type":"web_search_call","id":"web","status":"completed","action":{"type":"search","query":"fruit"}}`
)

func TestResponsesLiteCallAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name, fields, items string
		valid               bool
	}{
		{"namespace function", `"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"functions","tools":[` + liteEcho + `]}]}]`, strings.Replace(liteCall, `"name":`, `"namespace":"functions","name":`, 1), true},
		{"later function", liteInput, liteCall, true},
		{"mixed top and lite", `"tools":[` + liteEcho + `], "input":[{"type":"additional_tools","role":"developer","tools":[` + liteExec + `]}]`, liteCustom + `,` + liteCall, true},
		{"search only", liteInput, liteSearchCall, true},
		{"unlisted name", liteInput, strings.Replace(liteCall, "echo_word", "other", 1), false},
		{"wrong namespace", liteInput, strings.Replace(liteCustom, "functions", "other", 1), false},
		{"wrong type", liteInput, strings.Replace(liteCustom, "exec", "echo_word", 1), false},
		{"missing argument", liteInput, strings.Replace(liteCall, `\"word\"`, `\"other\"`, 1), false},
		{"forbidden", liteInput + `,"tool_choice":"none"`, liteSearchCall, false},
		{"unexpected search", `"tools":[` + liteEcho + `]`, liteCall + `,` + liteSearchCall, false},
		{"string search arguments", liteInput, strings.Replace(liteSearchCall, `{"query":"add"}`, `"{}"`, 1), false},
		{"client call with server search", `"tools":[{"type":"tool_search","execution":"server"}]`, liteSearchCall, false},
		{"implicit functions", liteInput, strings.Replace(liteCustom, `"namespace":"functions",`, "", 1), true},
		{"null default namespace", liteInput, strings.Replace(liteCustom, `"functions"`, `null`, 1), true},
		{"empty default namespace", liteInput, strings.Replace(liteCustom, `"functions"`, `""`, 1), true},
		{"missing non-default namespace", strings.Replace(liteInput, `"functions"`, `"fixture"`, 1), strings.Replace(liteCustom, `"namespace":"functions",`, "", 1), false},
		{"qualified name is not a namespace", liteInput, strings.Replace(liteCustom, `"namespace":"functions","name":"exec"`, `"name":"functions.exec"`, 1), false},
		{"conflicting definitions", `"tools":[{"type":"function","name":"echo_word"}],` + liteInput, liteCall, false},
		{"malformed search", liteInput, strings.Replace(liteSearchCall, "call_test_3", "", 1), false},
		{"parallel disabled", liteInput + `,"parallel_tool_calls":false`, liteCall + `,` + liteCustom, false},
		{"later invalid call", liteInput, liteCall + "," + strings.Replace(liteCustom, "exec", "unlisted", 1), false},
		{"same call id", liteInput, liteCall + `,` + strings.Replace(liteCustom, "call_test_2", "call_test_1", 1), false},
		{"forced name", liteInput + `,"tool_choice":{"type":"function","name":"echo_word"}`, liteCustom, false},
		{"subset", liteInput + `,"tool_choice":{"type":"allowed_tools","mode":"auto","tools":[{"type":"function","name":"echo_word"}]}`, liteCustom, false},
		{"auto subset allowed", liteInput + `,"tool_choice":{"type":"allowed_tools","mode":"auto","tools":[{"type":"function","name":"echo_word"}]}`, liteCall, true},
		{"required", liteInput + `,"tool_choice":"required"`, responsesToolMessage(t, "No call"), false},
		{"plain text", liteInput, responsesToolMessage(t, "OK"), true},
		{"required shell", `"tools":[{"type":"shell","environment":{"type":"local"}}],"tool_choice":"required"`, shellCall, true},
		{"forced computer", `"tools":[{"type":"computer_use_preview","display_width":1024,"display_height":768,"environment":"browser"}],"tool_choice":{"type":"computer_use_preview"}`, `{"type":"computer_call","id":"cu","call_id":"call_cu","status":"completed","action":{"type":"screenshot"}}`, true},
		{"required hosted tool", `"tools":[{"type":"web_search"},` + liteEcho + `],"tool_choice":"required"`, webSearchCall, true},
		{"forced function cannot use hosted tool", `"tools":[{"type":"web_search"},` + liteEcho + `],"tool_choice":{"type":"function","name":"echo_word"}`, webSearchCall, false},
		{"forbidden hosted call", `"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"web_search"}]}],"tool_choice":"none"`, webSearchCall, false},
		{"forced function cannot add a hosted search", `"tools":[{"type":"web_search"},` + liteEcho + `],"tool_choice":{"type":"function","name":"echo_word"}`, liteCall + "," + webSearchCall, false},
		{"hosted only requires a call", `"tools":[{"type":"web_search"}],"tool_choice":"required"`, responsesToolMessage(t, "No search"), false},
		{"repeated shell call ID", `"tools":[{"type":"shell"}]`, shellCall + "," + strings.Replace(shellCall, `"sh"`, `"sh2"`, 1), false},
		{"parallel shell forbidden", `"tools":[{"type":"shell"},` + liteEcho + `],"parallel_tool_calls":false`, shellCall + "," + liteCall, false},
		{"empty", liteInput, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr("{"+tc.fields+"}", &req))
			info.Request, info.RelayFormat, info.RelayMode, info.IsStream = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses, false
			wire := `{"status":"completed","output":[` + tc.items + `]}`
			usage, err := OaiResponsesHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(wire))})
			if tc.valid {
				require.Nil(t, err)
				require.NotNil(t, usage)
				assert.JSONEq(t, wire, w.Body.String())
				return
			}
			require.NotNil(t, err)
			assert.Equal(t, http.StatusBadGateway, err.StatusCode)
			assert.Nil(t, usage)
			assert.Empty(t, w.Body.String())
		})
	}
}

func TestResponsesNativeToolStreamIntegrity(t *testing.T) {
	const done = `{"type":"response.output_item.done","output_index":0,"item":` + liteCall + `}`
	const shellDone = `{"type":"response.output_item.done","output_index":0,"item":` + shellCall + `}`
	const terminal = `{"type":"response.completed","response":{"status":"completed"}}`
	const search = `{"type":"response.output_item.done","output_index":0,"item":` + webSearchCall + `}`
	const clientSearch = `{"type":"response.output_item.done","output_index":0,"item":` + liteSearchCall + `}`
	const searchSnapshot = `{"type":"response.completed","response":{"status":"completed","output":[` + liteSearchCall + `]}}`
	const both = `"tools":[` + liteEcho + `,{"type":"namespace","name":"functions","tools":[` + liteEcho + `]}]`
	scopedDone := strings.Replace(done, `"name":`, `"namespace":"functions","name":`, 1)
	// A required call keeps preceding text pending until the batch is
	// validated. Neither ordering may reuse another item's index or ID.
	const required = liteInput + `,"tool_choice":"required"`
	const argsDone = `{"type":"response.function_call_arguments.done","item_id":"fc","call_id":"call_test_1","name":"echo_word","arguments":"{\"word\":\"lemon\"}"}`
	const inputDone = `{"type":"response.custom_tool_call_input.done","item_id":"ct","call_id":"call_test_2","name":"exec","input":"text(1)"}`
	const functionStart = `{"type":"response.output_item.added","item":{"type":"function_call","id":"fc","name":"echo_word","arguments":""}}`
	const functionSnapshot = `{"type":"response.completed","response":{"status":"completed","output":[` + liteCall + `]}}`
	const svgDelta = `{"type":"response.function_call_arguments.delta","item_id":"fc","delta":"{\"word\":\"<svg>鹈鹕 &amp; 自行车</svg>\"}"}`
	const svg = `<svg>鹈鹕 &amp; 自行车</svg>`
	const escapedSVG = `\\u003csvg\\u003e鹈鹕 \\u0026amp; 自行车\\u003c/svg\\u003e`
	svgArgs := strings.Replace(argsDone, "lemon", svg, 1)
	svgDone := strings.Replace(done, "lemon", escapedSVG, 1)
	svgSnapshot := strings.Replace(functionSnapshot, "lemon", svg, 1)
	const searchStart = `{"type":"response.output_item.added","output_index":0,"item":{"type":"tool_search_call","status":"in_progress","execution":"client","arguments":{"query":"add"}}}`
	parallelSearch := []string{
		searchStart,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"tool_search_call","status":"in_progress","arguments":null}}`,
		strings.NewReplacer(`"output_index":0`, `"output_index":1`, "call_test_3", "call_test_4", `"add"`, `"subtract"`).Replace(clientSearch),
		clientSearch, terminal,
	}
	withFilter := strings.Replace(clientSearch, `"query":"add"`, `"query":"add","filter":{"n":1,"a":"b"}`, 1)
	filterSnapshot := strings.Replace(searchSnapshot, `"query":"add"`, `"filter":{"a":"\u0062","n":1.0},"query":"add"`, 1)
	indexedCompletion := strings.Replace(done, `"id":"fc",`, "", 1)
	const single = `"parallel_tool_calls":false,"tools":[` + liteEcho + `]`
	second := strings.NewReplacer(`"output_index":0`, `"output_index":1`, `"fc"`, `"fc2"`, "call_test_1", "call_test_2").Replace(done)
	sameIndex := `{"type":"response.output_item.done","output_index":0,"item":` + responsesToolMessage(t, "Answer") + `}`
	sameID := `{"type":"response.output_item.done","output_index":1,"item":` + strings.Replace(responsesToolMessage(t, "Answer"), "msg_1", "fc", 1) + `}`
	const provisional = `{"type":"response.output_item.added","output_index":0,"item":{"id":"ts","type":"tool_search_call","execution":"client","call_id":"pending","arguments":{}}}`
	searchItem := strings.Replace(liteSearchCall, `"type":`, `"id":"ts","type":`, 1)
	finalized := strings.Replace(clientSearch, liteSearchCall, searchItem, 1)
	mixedSnapshot := `{"type":"response.completed","response":{"status":"completed","output":[` + searchItem + `,` + liteCall + `]}}`
	otherFunction := strings.Replace(done, `"output_index":0`, `"output_index":1`, 1)
	for _, tc := range []struct {
		name, fields  string
		policy, valid bool
		frames        []string
	}{
		{"parallel function and provisional search", liteInput, false, true, []string{provisional, otherFunction, finalized, mixedSnapshot}},
		{"parallel function cannot reuse provisional search ID", liteInput, false, false, []string{
			provisional, finalized, strings.Replace(otherFunction, "call_test_1", "pending", 1), strings.Replace(mixedSnapshot, "call_test_1", "pending", 1),
		}},
		{"search cannot take a completed function ID", liteInput, false, false, []string{
			provisional, otherFunction, strings.Replace(finalized, "call_test_3", "call_test_1", 1), strings.Replace(mixedSnapshot, "call_test_3", "call_test_1", 1),
		}},
		{"ordinary function ID cannot change", liteInput, false, false, []string{
			strings.NewReplacer("item.done", "item.added", "call_test_1", "pending").Replace(done), done, functionSnapshot,
		}},
		{"ordinary function cannot take an object argument event", liteInput, false, false, []string{
			functionStart, strings.Replace(argsDone, `"{\"word\":\"lemon\"}"`, `{"word":"lemon"}`, 1), done, functionSnapshot,
		}},
		{"search fragment cannot complete an ordinary function", liteInput, false, false, []string{
			functionStart, strings.Replace(argsDone, "function_call_arguments", "tool_search_call_arguments", 1), done, functionSnapshot,
		}},
		{"pure function policy repeats completion", `"tools":[` + liteEcho + `]`, true, false, []string{done, done, terminal}},
		{"pure function policy sparse single call", single, true, true, []string{functionStart, indexedCompletion, functionSnapshot}},
		{"pure function policy still forbids parallel", single, true, false, []string{done, second, terminal}},
		{"added changes from global to scoped", both, false, false, []string{strings.Replace(done, "item.done", "item.added", 1), scopedDone, terminal}},
		{"snapshot changes from global to scoped", both, false, false, []string{done, `{"type":"response.completed","response":{"status":"completed","output":[` + strings.Replace(liteCall, `"name":`, `"namespace":"functions","name":`, 1) + `]}}`}},
		{"completed item restarted", liteInput, false, false, []string{done, strings.Replace(done, "item.done", "item.added", 1), terminal}},
		{"snapshot changes tool to message", liteInput, false, false, []string{done, `{"type":"response.completed","response":{"status":"completed","output":[` + responsesToolMessage(t, "Answer") + `]}}`}},
		{"message reuses tool index", required, false, false, []string{done, sameIndex, terminal}},
		{"tool reuses message index", required, false, false, []string{sameIndex, done, terminal}},
		{"message reuses tool ID", required, false, false, []string{done, sameID, terminal}},
		{"tool reuses message ID", required, false, false, []string{sameID, done, terminal}},
		{"arguments alone cannot satisfy required choice", required, false, false, []string{argsDone, terminal}},
		{"custom input without an output item", liteInput, false, false, []string{inputDone, terminal}},
		{"arguments linked to a completed item", required, false, true, []string{argsDone, done, terminal}},
		{"snapshot links function item to indexed completion", required, false, true, []string{functionStart, indexedCompletion, functionSnapshot}},
		{"standard function escapes SVG at item done", `"tools":[` + liteEcho + `]`, false, true, []string{functionStart, svgDelta, svgArgs, svgDone, svgSnapshot}},
		{"lite function escapes SVG after deltas", liteInput, false, true, []string{functionStart, svgDelta, strings.Replace(svgArgs, svg, escapedSVG, 1), svgDone, svgSnapshot}},
		{"function changed content", liteInput, false, false, []string{functionStart, svgDelta, svgDone, strings.Replace(svgSnapshot, "自行车", "汽车", 1)}},
		{"function duplicate input keys", liteInput, false, false, []string{functionStart, strings.Replace(svgDelta, `\"word\":`, `\"word\":\"other\",\"word\":`, 1), svgDone, svgSnapshot}},
		{"function changed integer ID", liteInput, false, false, []string{
			strings.Replace(svgArgs, `\"word\":`, `\"id\":9007199254740992,\"word\":`, 1),
			strings.Replace(svgDone, `\"word\":`, `\"id\":9007199254740993,\"word\":`, 1), terminal,
		}},
		{"equivalent function objects must match schema", liteInput, false, false, []string{
			strings.Replace(svgArgs, `\"word\"`, `\"other\"`, 1), strings.Replace(svgDone, `\"word\"`, `\"other\"`, 1), terminal,
		}},
		{"custom input preserves literal escapes", liteInput, false, false, []string{
			strings.Replace(inputDone, "text(1)", `{\"word\":\"<svg>\"}`, 1),
			`{"type":"response.output_item.done","item":` + strings.Replace(liteCustom, "text(1)", `{\"word\":\"\\u003csvg\\u003e\"}`, 1) + `}`, terminal,
		}},
		{"link cannot conceal a duplicate completion", required, false, false, []string{functionStart, indexedCompletion, done, functionSnapshot}},
		{"link cannot change the completed index", required, false, false, []string{functionStart, strings.Replace(indexedCompletion, `"output_index":0`, `"output_index":1`, 1), functionSnapshot}},
		{"shell repeats completion", `"tools":[{"type":"shell"}]`, false, false, []string{shellDone, shellDone, terminal}},
		{"shell interrupted", `"tools":[{"type":"shell"}]`, false, false, []string{shellDone}},
		{"unfinished shell", `"tools":[{"type":"shell"}]`, false, false, []string{`{"type":"response.output_item.added","output_index":0,"item":{"type":"shell_call","id":"sh","call_id":"call_shell","status":"in_progress"}}`, terminal}},
		{"shell snapshot only", `"tools":[{"type":"shell"}]`, false, true, []string{`{"type":"response.output_item.added","output_index":0,"item":{"type":"shell_call","id":"sh","call_id":"call_shell","status":"in_progress"}}`, `{"type":"response.completed","response":{"status":"completed","output":[` + shellCall + `]}}`}},
		{"required hosted stream", `"tools":[{"type":"web_search"},` + liteEcho + `],"tool_choice":"required"`, false, true, []string{search, terminal}},
		{"disabled hosted stream", `"tools":[{"type":"web_search"}],"tool_choice":"none"`, false, false, []string{search, terminal}},
		{"disabled hosted snapshot", `"tools":[{"type":"web_search"}],"tool_choice":"none"`, false, false, []string{`{"type":"response.completed","response":{"status":"completed","output":[` + webSearchCall + `]}}`}},
		{"required shell stream", `"tools":[{"type":"shell"}],"tool_choice":"required"`, false, true, []string{shellDone, terminal}},
		{"formatted search object", liteInput, false, true, []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"tool_search_call","call_id":"call_test_3","execution":"client","arguments":{ }}}`,
			clientSearch, strings.Replace(searchSnapshot, `"query":"add"`, `"query": "add"`, 1),
		}},
		{"partial arguments and equivalent nested objects", liteInput, false, true, []string{searchStart, withFilter, filterSnapshot}},
		{"parallel client searches finish in reverse order", liteInput, false, true, parallelSearch},
		{"serial search refuses the entire parallel batch", liteInput + `,"parallel_tool_calls":false`, false, false, parallelSearch},
		{"final objects cannot gain fields", liteInput, false, false, []string{clientSearch, filterSnapshot}},
		{"conflicting nested value", liteInput, false, false, []string{withFilter, strings.Replace(filterSnapshot, "1.0", "1.1", 1)}},
		{"duplicate nested value", liteInput, false, false, []string{withFilter, strings.Replace(filterSnapshot, `"n":1.0`, `"n":1,"n":1`, 1)}},
		{"conflicting search numbers", liteInput, false, false, []string{
			strings.Replace(clientSearch, `"add"`, `9007199254740992`, 1), strings.Replace(searchSnapshot, `"add"`, `9007199254740993`, 1),
		}},
		{"ambiguous search snapshot", liteInput, false, false, []string{clientSearch, strings.Replace(searchSnapshot, `"query":"add"`, `"query":"other","query":"add"`, 1)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr("{"+tc.fields+"}", &req))
			info.Request, info.RelayFormat, info.RelayMode = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses
			if tc.policy {
				info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"echo_word": true}, NativeOnly: true, Parallel: string(req.ParallelToolCalls) != "false"}
			}
			body := "data: " + strings.Join(tc.frames, "\n\ndata: ") + "\n\n"
			usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			if tc.valid {
				require.Nil(t, err)
				require.NotNil(t, usage)
				assert.Equal(t, strings.Count(body, "response.output_item.done"), strings.Count(w.Body.String(), "event: response.output_item.done"))
				assert.Equal(t, 1, strings.Count(w.Body.String(), "event: response.completed"))
				return
			}
			require.NotNil(t, err)
			assert.Nil(t, usage)
			assert.Empty(t, w.Body.String())
			assert.Nil(t, info.ResponsesUsageInfo)
		})
	}
}

func TestResponsesClientSearchStreamIdentity(t *testing.T) {
	const created = `{"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}`
	const added = `{"type":"response.output_item.added","output_index":0,"item":{"type":"tool_search_call","id":"ts_1","status":"in_progress","execution":"client","call_id":"call_test_3","arguments":{}}}`
	const minimal = `{"type":"response.output_item.done","item":{"type":"tool_search_call","call_id":"call_test_3","execution":"client","arguments":{"query":"add"}}}`
	const full = `{"type":"tool_search_call","id":"ts_1","status":"completed","execution":"client","call_id":"call_test_3","arguments":{"query":"add"}}`
	const done = `{"type":"response.output_item.done","output_index":0,"item":` + full + `}`
	const snapshot = `{"type":"response.completed","response":{"id":"resp_1","output":[` + full + `]}}`
	const terminal = `{"type":"response.completed","response":{"id":"resp_1"}}`
	withoutCallID := strings.Replace(added, `"call_id":"call_test_3"`, `"call_id":null`, 1)
	skeleton := strings.Replace(withoutCallID, `"execution":"client","call_id":null,"arguments":{}`, `"arguments":null`, 1)
	provisional := strings.Replace(added, "call_test_3", "provisional", 1)
	completedStart := strings.Replace(added, "in_progress", "completed", 1)
	const delta = `{"type":"response.function_call_arguments.delta","item_id":"ts_1","output_index":0,"delta":"{\"query\": \"add\"}"}`
	const argsDone = `{"type":"response.function_call_arguments.done","item_id":"ts_1","output_index":0,"arguments":"{\"query\":\"add\"}"}`
	searchDelta := strings.Replace(delta, "function_call_arguments", "tool_search_call_arguments", 1)
	searchArgsDone := strings.Replace(argsDone, "function_call_arguments", "tool_search_call_arguments", 1)
	searchObject := strings.Replace(searchArgsDone, `"{\"query\":\"add\"}"`, `{"query":"add"}`, 1)
	for _, tc := range []struct {
		name    string
		frames  []string
		failure string
	}{
		{"only call ID", []string{minimal, terminal}, ""},
		{"provisional search ID confirmed by snapshot", []string{provisional, done, snapshot}, ""},
		{"empty placeholder despite completed added status", []string{completedStart, done, snapshot}, ""},
		{"completed added item with provisional ID", []string{
			strings.NewReplacer("call_test_3", "pending", `"arguments":{}`, `"arguments":{"query":"add"}`).Replace(completedStart), done, snapshot,
		}, ""},
		{"provisional ID does not relax arguments", []string{
			strings.Replace(provisional, `"arguments":{}`, `"arguments":{"query":"other"}`, 1), done, snapshot,
		}, "invalid_tool"},
		{"provisional ID needs stable index", []string{provisional, strings.Replace(done, `"output_index":0,`, "", 1), snapshot}, "invalid_tool"},
		{"provisional ID needs stable item", []string{provisional, strings.Replace(done, `"id":"ts_1",`, "", 1), snapshot}, "invalid_tool"},
		{"no change by snapshot alone", []string{provisional, snapshot}, "invalid_tool"},
		{"no return to provisional ID", []string{provisional, done, strings.Replace(snapshot, "call_test_3", "provisional", 1)}, "invalid_tool"},
		{"no unconfirmed final ID", []string{provisional, done, strings.Replace(snapshot, `"call_id":"call_test_3",`, "", 1)}, "invalid_tool"},
		{"sparse repeated snapshot", []string{added, done, `{"type":"response.completed","response":{"status":"completed","output":[{"type":"tool_search_call","id":"ts_1","status":"completed"}]}}`}, ""},
		{"search with generic argument frames", []string{added, delta, argsDone, done, snapshot}, ""},
		{"search with object argument event", []string{added, searchDelta, searchObject, done, snapshot}, ""},
		{"search with object delta", []string{added, strings.NewReplacer(".done", ".delta", `"arguments":`, `"delta":`).Replace(searchObject), searchArgsDone, done, snapshot}, ""},
		{"search argument delta conflicts", []string{added, strings.Replace(searchDelta, "add", "wrong", 1), searchObject, done, snapshot}, "invalid_tool"},
		{"search argument completion conflicts", []string{added, strings.Replace(searchArgsDone, "add", "wrong", 1), done, snapshot}, "invalid_tool"},
		{"search fragment must match the item", []string{added, strings.Replace(searchArgsDone, "ts_1", "ts_2", 1), done, snapshot}, "invalid_tool"},
		{"search delta cannot hide duplicate keys", []string{
			added, strings.Replace(delta, `\"query\":`, `\"query\":\"other\",\"query\":`, 1), argsDone, done, snapshot,
		}, "invalid_tool"},
		{"object done on a generic argument event", []string{added, strings.Replace(searchObject, "tool_search_call_arguments", "function_call_arguments", 1), done, snapshot}, ""},
		{"only added can supply provisional ID", []string{
			withoutCallID, strings.Replace(argsDone, `"item_id":`, `"call_id":"pending","item_id":`, 1), done, snapshot,
		}, "invalid_tool"},
		{"search argument event after done", []string{added, done, searchArgsDone, snapshot}, "invalid_tool"},
		{"search arguments cannot finish call", []string{added, searchArgsDone, terminal}, "invalid_tool"},
		{"generic arguments cannot name a different tool", []string{added, strings.Replace(delta, `"item_id"`, `"name":"echo_word","item_id"`, 1), done, snapshot}, "invalid_tool"},
		{"early skeleton", []string{skeleton, done, snapshot}, ""},
		{"placeholder input", []string{strings.Replace(added, `"arguments":{}`, `"arguments":""`, 1), done, snapshot}, ""},
		{"query prefix", []string{strings.Replace(added, `"arguments":{}`, `"arguments":{"query":"ad"}`, 1), done, snapshot}, ""},
		{"progress cannot reopen completed search arguments", []string{
			done,
			strings.NewReplacer("response.completed", "response.in_progress", `"status":"completed"`, `"status":"in_progress"`).Replace(snapshot),
			strings.Replace(snapshot, `"query":"add"`, `"query":"address"`, 1),
		}, "invalid_tool"},
		{"no execution before terminal link", []string{skeleton, minimal, snapshot}, ""},
		{"no completion", []string{skeleton, terminal}, "invalid_tool"},
		{"unknown execution", []string{strings.Replace(added, "client", "other", 1), done, snapshot}, "invalid_tool"},
		{"arguments must finish as object", []string{skeleton, strings.Replace(done, `{"query":"add"}`, `""`, 1), snapshot}, "invalid_tool"},
		{"nonempty string is not an input placeholder", []string{strings.Replace(added, `"arguments":{}`, `"arguments":"{}"`, 1), done, snapshot}, "invalid_tool"},
		{"added already contradicts done", []string{strings.Replace(added, `"arguments":{}`, `"arguments":{"query":"other"}`, 1), done, snapshot}, "invalid_tool"},
		{"index and item ID omitted on done", []string{added, minimal, terminal}, ""},
		{"item ID supplied by terminal", []string{minimal, snapshot}, ""},
		{"snapshot links separate IDs", []string{withoutCallID, minimal, snapshot}, ""},
		{"snapshot links indexed completion", []string{
			strings.Replace(withoutCallID, `"output_index":0,`, "", 1),
			strings.Replace(minimal, `"item":`, `"output_index":0,"item":`, 1), snapshot,
		}, ""},
		{"no proof linking IDs", []string{withoutCallID, minimal, terminal}, "invalid_tool"},
		{"snapshot contradicts added ID", []string{withoutCallID, minimal, strings.Replace(snapshot, "ts_1", "ts_2", 1)}, "invalid_tool"},
		{"snapshot contradicts done arguments", []string{withoutCallID, minimal, strings.Replace(snapshot, `"add"`, `"other"`, 1)}, "invalid_tool"},
		{"late output index", []string{strings.Replace(added, `"output_index":0,`, "", 1), minimal, snapshot}, ""},
		{"done supplies first nonzero index", []string{
			strings.Replace(added, `"output_index":0,`, "", 1),
			strings.Replace(minimal, `"item":`, `"output_index":1,"item":`, 1),
			strings.Replace(snapshot, `"output":[`, `"output":[{"type":"reasoning","id":"rs_1","summary":[]},`, 1),
		}, ""},
		{"reasoning before unindexed search", []string{minimal, strings.Replace(snapshot, `"output":[`, `"output":[{"type":"reasoning","id":"rs_1","summary":[]},`, 1)}, ""},
		{"two completions", []string{minimal, done, snapshot}, "invalid_tool"},
		{"conflicting item ID", []string{added, minimal, strings.Replace(snapshot, "ts_1", "ts_2", 1)}, "invalid_tool"},
		{"conflicting index", []string{added, strings.Replace(done, `"output_index":0`, `"output_index":1`, 1), terminal}, "invalid_tool"},
		{"conflicting call ID", []string{added, strings.Replace(done, "call_test_3", "call_test_4", 1), terminal}, "invalid_tool"},
		{"conflicting execution", []string{strings.Replace(added, "client", "server", 1), done, snapshot}, "invalid_tool"},
		{"no execution on done", []string{added, strings.Replace(minimal, `"execution":"client",`, "", 1), snapshot}, "invalid_tool"},
		{"missing call ID", []string{added, strings.Replace(done, `"call_id":"call_test_3",`, "", 1), terminal}, "invalid_tool"},
		{"interrupted", []string{added, minimal}, "abnormal_end"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr(`{"parallel_tool_calls":false,"input":[{"type":"additional_tools","role":"developer","tools":[`+liteSearch+`]}]}`, &req))
			info.Request, info.RelayFormat, info.RelayMode = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses
			body := "data: " + created + "\n\ndata: " + strings.Join(tc.frames, "\n\ndata: ") + "\n\n"
			usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			wire := w.Body.String()
			assert.Equal(t, tc.failure, info.StreamOutcome().ResponseFailure)
			if tc.failure != "" {
				require.NotNil(t, err)
				assert.Nil(t, usage)
				assert.Equal(t, 1, strings.Count(wire, "event: response.failed"))
				assert.NotContains(t, wire, "event: response.output_item.done")
				assert.NotContains(t, wire, "event: response.completed")
				return
			}
			require.Nil(t, err)
			require.NotNil(t, usage)
			assert.Equal(t, service.CountTextToken(`{"query":"add"}`, info.UpstreamModelName), usage.CompletionTokens)
			assert.Equal(t, 1, strings.Count(wire, "event: response.output_item.done"))
			assert.Equal(t, 1, strings.Count(wire, "event: response.completed"))
			assert.Contains(t, wire, `"call_id":"call_test_3"`)
		})
	}
}

func TestResponsesInterruptedClientSearchBatch(t *testing.T) {
	operation_setting.SetToolPriceForTest("echo_word", 1)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("echo_word") })
	const input = `{"input":[{"type":"additional_tools","role":"developer","tools":[` + liteSearch + `]},` + liteSearchCall + `,{"type":"tool_search_output","execution":"client","status":"completed","call_id":"call_test_3","tools":[` + liteEcho + `]}]}`
	const text = `{"type":"response.output_text.delta","delta":"Partial answer"}`
	nextSearch := strings.Replace(liteSearchCall, "call_test_3", "next_search", 1)
	for _, tc := range []struct {
		name, call, terminal string
		keepSnapshot         bool
	}{
		{"search cancelled", nextSearch, `{"type":"response.cancelled","response":{"status":"cancelled","output":[` + nextSearch + `]}}`, false},
		{"loaded tool cancelled", liteCall, `{"type":"response.canceled","response":{"status":"canceled","output":[` + liteCall + `]}}`, false},
		{"loaded tool without a complete terminal", liteCall, `{"type":"response.incomplete","response":{"status":"incomplete"}}`, false},
		{"known token limit keeps completed snapshot", liteCall, `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[` + liteCall + `]}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr(input, &req))
			info.Request, info.RelayFormat, info.RelayMode = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses
			done := `{"type":"response.output_item.done","output_index":0,"item":` + tc.call + `}`
			body := "data: " + strings.Join([]string{text, done, tc.terminal}, "\n\ndata: ") + "\n\n"
			usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, err)
			require.NotNil(t, usage)
			wire := w.Body.String()
			assert.Contains(t, wire, "Partial answer")
			assert.True(t, info.StreamOutcome().OtherUpstreamTerminal)
			assert.NotContains(t, wire, "event: response.output_item.done")
			assert.NotContains(t, wire, "event: response.completed")
			assert.NotContains(t, wire, "event: response.failed")
			if tc.keepSnapshot {
				assert.Contains(t, wire, tc.terminal)
			} else {
				assert.NotContains(t, wire, "call_id")
				if info.ResponsesUsageInfo != nil {
					assert.NotContains(t, info.BuiltInTools, "echo_word")
				}
			}
		})
	}
}

func TestResponsesLiteGenerationRetry(t *testing.T) {
	const busy = `"error":{"type":"overloaded_error","message":"busy"}`
	for _, tc := range []struct {
		name  string
		body  io.Reader
		retry bool
	}{
		{"overloaded before generation", strings.NewReader("{" + busy + "}"), true},
		{"overloaded with output", strings.NewReader(`{` + busy + `,"output":[` + liteCustom + `]}`), false},
		{"truncated output", io.MultiReader(strings.NewReader(`{"output":[`+liteCall), iotest.ErrReader(io.ErrUnexpectedEOF)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr("{"+liteInput+"}", &req))
			info.Request, info.RelayFormat, info.RelayMode, info.IsStream = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses, false
			usage, err := OaiResponsesHandler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(tc.body)})
			require.NotNil(t, err)
			assert.Nil(t, usage)
			assert.Empty(t, w.Body.String())
			assert.Equal(t, !tc.retry, types.IsSkipRetryError(err))
			if tc.retry {
				assert.Equal(t, http.StatusServiceUnavailable, err.StatusCode)
				assert.Empty(t, info.StreamOutcome().ResponseFailure)
			} else {
				assert.Equal(t, "abnormal_end", info.StreamOutcome().ResponseFailure)
			}
		})
	}
}

func TestResponsesLiteParallelStream(t *testing.T) {
	operation_setting.SetToolPriceForTest("echo_word", 1)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("echo_word") })
	frames := []string{
		`{"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","name":"echo_word","id":"fc","call_id":"call_test_1","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc","delta":"{\"word\":"}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"custom_tool_call","namespace":"functions","name":"exec","id":"ct","call_id":"call_test_2","input":""}}`,
		`{"type":"response.custom_tool_call_input.delta","output_index":1,"item_id":"ct","delta":"text("}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc","delta":"\"lemon\"}"}`,
		`{"type":"response.custom_tool_call_input.delta","output_index":1,"item_id":"ct","delta":"1)"}`,
		`{"type":"response.function_call_arguments.done","item_id":"fc","arguments":"{\"word\":\"lemon\"}"}`,
		`{"type":"response.custom_tool_call_input.done","item_id":"ct","input":"text(1)"}`,
		`{"type":"response.output_item.done","output_index":0,"item":` + liteCall + `}`,
		`{"type":"response.output_item.done","output_index":1,"item":` + liteCustom + `}`,
		`{"type":"response.completed","response":{"status":"completed","output":[` + liteCall + `,` + liteCustom + `]}}`,
	}
	withTerminal := func(terminal string) []string {
		return append(frames[:len(frames)-1:len(frames)-1], terminal)
	}
	withCustomDelta := func(delta string) []string {
		events := append([]string(nil), frames...)
		events[4] = delta
		return events
	}
	last := frames[len(frames)-1]
	for _, tc := range []struct {
		name    string
		events  []string
		failure string
	}{
		{"parallel", frames, ""},
		{"custom delta identified only by call ID", withCustomDelta(`{"type":"response.custom_tool_call_input.delta","call_id":"call_test_2","delta":"text("}`), ""},
		{"custom delta names another call", withCustomDelta(`{"type":"response.custom_tool_call_input.delta","item_id":"ct","call_id":"call_test_1","delta":"text("}`), "invalid_tool"},
		{"duplicate delta call ID field", withCustomDelta(`{"type":"response.custom_tool_call_input.delta","item_id":"ct","call_id":"call_test_1","call_id":"call_test_2","delta":"text("}`), "invalid_tool"},
		{"snapshot only", frames[len(frames)-1:], ""},
		{"interrupted", frames[:len(frames)-1], "abnormal_end"},
		{"provider failure", withTerminal(`{"type":"response.failed","response":{"status":"failed","error":{"code":"rate_limit_exceeded","message":"limit"},"output":[` + liteCustom + `,` + liteSearchCall + `]}}`), "stream_error"},
		{"no terminal output", withTerminal(`{"type":"response.completed","response":{"status":"completed"}}`), ""},
		{"conflicting input", withTerminal(strings.Replace(last, "text(1)", "text(2)", 1)), "invalid_tool"},
		{"blank terminal input", withTerminal(strings.Replace(last, "text(1)", "", 1)), "invalid_tool"},
		{"implicit terminal namespace", withTerminal(strings.Replace(last, `"namespace":"functions",`, "", 1)), ""},
		{"conflicting terminal namespace", withTerminal(strings.Replace(last, `"functions"`, `"fixture"`, 1)), "invalid_tool"},
		{"repeated item completion", append(withTerminal(frames[len(frames)-2]), last), "invalid_tool"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr("{"+liteInput+"}", &req))
			info.Request, info.RelayFormat, info.RelayMode = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses
			body := "data: " + strings.Join(tc.events, "\n\ndata: ") + "\n\n"
			usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			wire := w.Body.String()
			assert.Equal(t, tc.failure, info.StreamOutcome().ResponseFailure)
			if tc.failure != "" {
				if tc.failure == "stream_error" {
					assert.Contains(t, wire, "rate_limit_exceeded")
					assert.NotContains(t, wire, "upstream_stream_interrupted")
				} else {
					assert.Contains(t, wire, "upstream_stream_interrupted")
				}
				require.NotNil(t, err)
				assert.Nil(t, usage)
				assert.Equal(t, 1, strings.Count(wire, "event: response.failed"))
				assert.NotContains(t, wire, "response.completed")
				assert.NotContains(t, wire, "call_test_")
				return
			}
			require.Nil(t, err, wire)
			require.NotNil(t, usage)
			assert.Equal(t, service.CountTextToken(`{"word":"lemon"}text(1)`, info.UpstreamModelName), usage.CompletionTokens)
			require.NotNil(t, info.ResponsesUsageInfo)
			require.Contains(t, info.BuiltInTools, "echo_word")
			assert.Equal(t, 1, info.BuiltInTools["echo_word"].CallCount)
			var got []string
			for _, line := range strings.Split(wire, "\n") {
				if data, ok := strings.CutPrefix(line, "data: "); ok {
					got = append(got, data)
				}
			}
			assert.Equal(t, tc.events, got)
		})
	}
}

func TestResponsesInterruptedNativeCalls(t *testing.T) {
	operation_setting.SetToolPriceForTest("echo_word", 1)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("echo_word") })
	const message = `{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Partial answer"}]}`
	// The text has only its upstream index. Removing the preceding tool
	// from the snapshot must not count the same text a second time.
	const partial = `{"type":"response.output_text.delta","output_index":1,"delta":"Partial answer"}`
	const standard = `"tools":[` + liteEcho + `,` + liteExec + `]`
	const continuation = `,"incomplete_details":{"reason":"interrupted"}`
	const measured = `,"usage":{"input_tokens":8,"output_tokens":9,"total_tokens":17}`
	for _, tc := range []struct {
		name, request, item, status, details string
		stream, keep                         bool
	}{
		{"standard failed", standard, liteCall, "failed", `,"error":{"code":"server_error","message":"generation failed"}`, true, false},
		{"standard cancelled", standard, liteCall, "cancelled", "", true, false},
		{"lite canceled exec", liteInput, liteCustom, "canceled", measured, true, false},
		{"standard incomplete", standard, liteCall, "incomplete", "", false, false},
		{"lite cancelled JSON", liteInput, liteCustom, "cancelled", "", false, false},
		{"lite incomplete exec", liteInput, liteCustom, "incomplete", "", true, false},
		{"explicit cancellation wins", standard, liteCall, "cancelled", continuation, true, false},
		{"Codex continuation", liteInput, liteCustom, "incomplete", continuation, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr("{"+tc.request+"}", &req))
			info.Request, info.RelayFormat, info.RelayMode, info.IsStream = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses, tc.stream
			snapshot := `{"status":"` + tc.status + `","output":[` + tc.item + "," + message + "]" + tc.details + "}"
			handler, body := OaiResponsesHandler, snapshot
			if tc.stream {
				handler = OaiResponsesStreamHandler
				done := `{"type":"response.output_item.done","output_index":0,"item":` + tc.item + `}`
				terminal := `{"type":"response.` + tc.status + `","response":` + snapshot + "}"
				body = "data: " + strings.Join([]string{partial, done, terminal}, "\n\ndata: ") + "\n\n"
			}
			usage, err := handler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, err)
			require.NotNil(t, usage)
			wire := w.Body.String()
			assert.Contains(t, wire, "Partial answer")
			assert.Contains(t, wire, `"status":"`+tc.status+`"`)
			if tc.keep {
				assert.Equal(t, 1, strings.Count(wire, "event: response.output_item.done"))
				assert.Contains(t, wire, tc.item)
				return
			}
			assert.NotContains(t, wire, "event: response.output_item.done")
			assert.NotContains(t, wire, "call_id")
			if info.ResponsesUsageInfo != nil {
				assert.NotContains(t, info.BuiltInTools, "echo_word")
			}
			if tc.details == measured {
				assert.Equal(t, 17, usage.TotalTokens)
			} else {
				assert.Equal(t, service.CountTextToken("Partial answer", info.UpstreamModelName), usage.CompletionTokens)
			}
		})
	}
}
func TestResponsesPartialUsageIncludesReleasedText(t *testing.T) {
	const text = `{"type":"response.output_text.delta","output_index":0,"delta":"<tool_calls> unfinished generated content"}`
	const fail = `{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"failed"}}}`
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}
	body := "data: " + text + "\n\ndata: " + fail + "\n\n"
	usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, err)
	require.NotNil(t, usage)
	require.Contains(t, w.Body.String(), "unfinished generated content")
	assert.Equal(t, service.CountTextToken("<tool_calls> unfinished generated content", info.UpstreamModelName), usage.CompletionTokens)
}
