package toolcompat

import (
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	searchClient = `{"type":"tool_search","execution":"client","parameters":{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}}`
	searchCall   = `{"type":"tool_search_call","call_id":"s1","execution":"client","arguments":{"query":"fixture"}}`
	searchFn     = `{"type":"function","name":"fix_add","parameters":{"type":"object","properties":{"op":{"type":"string"}},"required":["op"],"additionalProperties":false}}`
	searchResult = `{"type":"tool_search_output","call_id":"s1","execution":"client","status":"completed","tools":[` + searchFn + `]}`
	searchPair   = searchCall + "," + searchResult
)

func TestResponsesSearchLoadedTools(t *testing.T) {
	const lite = `{"type":"additional_tools","role":"developer","tools":[` + searchClient + `]},`
	const scoped = `{"type":"namespace","name":"fixture","tools":[` + searchFn + `]}`
	const top = `"tools":[` + searchClient + `],`
	const valid = `{"op":"+"}`
	for _, tc := range []struct {
		name, fields, history, namespace, args string
		want                                   error
	}{
		{"standard", top, searchPair, "", valid, nil},
		{"deferred function with its own scope", top, strings.Replace(searchPair, `"name":"fix_add"`, `"name":"fix_add","defer_loading":true`, 1), "fix_add", valid, nil},
		{"unrelated scope", top, searchPair, "another", valid, ErrToolChoiceViolation},
		{"lite", "", lite + searchPair, "", valid, nil},
		{"history without repeated search declaration", "", searchPair, "", valid, nil},
		{"namespace", "", lite + strings.Replace(searchPair, searchFn, scoped, 1), "fixture", valid, nil},
		{"namespace required", "", lite + strings.Replace(searchPair, searchFn, scoped, 1), "", valid, ErrToolChoiceViolation},
		{"wrong argument type", top, searchPair, "", `{"op":7}`, ErrInvalidCall},
		{"forced loaded function", `"tool_choice":{"type":"function","name":"fix_add"},`, lite + searchPair, "", valid, nil},
		{"forced search excludes function", top + `"tool_choice":{"type":"tool_search","execution":"client"},`, searchPair, "", valid, ErrToolChoiceViolation},
		{"choice none", top + `"tool_choice":"none",`, searchPair, "", valid, ErrToolChoiceViolation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := "{" + tc.fields + `"input":[` + tc.history + `]}`
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr(wire, &req))
			for _, d := range []*ResponseDeclarations{ResponsesRequestTools(&req), ResponsesWireTools([]byte(wire))} {
				key := ResponseTool{Type: "function", Namespace: tc.namespace, Name: "fix_add"}
				assert.ErrorIs(t, d.CheckArguments(key, tc.args), tc.want)
				assert.False(t, d.Allows(ResponseTool{Type: "function", Name: "unknown"}))
				assert.False(t, d.Allows(ResponseTool{Type: "custom", Name: "fix_add"}))
			}
		})
	}
}

func TestResponsesSearchRejectsInvalidHistory(t *testing.T) {
	emptyResult := strings.Replace(searchResult, searchFn, "", 1)
	for _, tc := range []struct{ name, history string }{
		{"no call", searchResult},
		{"result before call", searchResult + "," + searchCall},
		{"missing IDs", strings.ReplaceAll(searchPair, `"call_id":"s1",`, "")},
		{"different IDs", searchCall + "," + strings.Replace(searchResult, "s1", "s2", 1)},
		{"duplicate call", searchCall + "," + searchPair},
		{"call ID belongs to another kind", `{"type":"function_call","name":"other","call_id":"s1","arguments":"{}"},` + searchPair},
		{"user message role", searchCall + "," + strings.Replace(searchResult, `"tools":`, `"role":"user","tools":`, 1)},
		{"replayed output", searchPair + "," + searchResult},
		{"expired ID used for later search", searchCall + "," + emptyResult + "," + strings.Replace(searchCall, "s1", "s2", 1) + "," + searchResult},
		{"ambiguous ID", searchCall + "," + strings.Replace(searchResult, `"call_id":`, `"call_id":"s1","call_id":`, 1)},
		{"ambiguous replay", searchPair + "," + strings.Replace(searchResult, `"call_id":`, `"call_id":"s2","call_id":`, 1)},
		{"ambiguous item type", searchPair + `,{"type":"message","type":"tool_search_output","call_id":"s1","execution":"client","status":"completed","tools":[]}`},
		{"ambiguous other call", searchPair + `,{"type":"function_call","call_id":"s2","call_id":"s1","name":"other","arguments":"{}"}`},
		{"incomplete call", strings.Replace(searchPair, `"arguments":`, `"status":"incomplete","arguments":`, 1)},
		{"incomplete output", strings.Replace(searchPair, "completed", "incomplete", 1)},
		{"missing call execution", strings.Replace(searchPair, `"execution":"client",`, "", 1)},
		{"missing result execution", searchCall + "," + strings.Replace(searchResult, `"execution":"client",`, "", 1)},
		{"server output", searchCall + "," + strings.Replace(searchResult, "client", "server", 1)},
		{"invalid query", strings.Replace(searchPair, `"query":"fixture"`, `"query":12`, 1)},
		{"nested in ordinary result", searchCall + `,{"type":"function_call_output","call_id":"s1","output":` + searchResult + `}`},
		{"removed from history", searchCall + "," + emptyResult},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := `{"tools":[` + searchClient + `],"input":[` + tc.history + `]}`
			d := ResponsesWireTools([]byte(wire))
			assert.False(t, d.Allows(ResponseTool{Type: "function", Name: "fix_add"}))
		})
	}
}

func TestResponsesSearchCatalogBoundaries(t *testing.T) {
	key := ResponseTool{Type: "function", Name: "fix_add"}
	for _, fields := range []string{"", `,"execution":"server"`, `,"execution":"local"`, `,"execution":"client","parameters":"invalid"`} {
		wire := `{"tools":[{"type":"tool_search"` + fields + `}],"input":[` + searchPair + `]}`
		assert.False(t, ResponsesWireTools([]byte(wire)).Allows(key))
	}

	// A search result cannot weaken an existing schema or enable other capabilities.
	wire := `{"tools":[` + searchClient + `,` + searchFn + `],"input":[` + strings.Replace(searchPair, searchFn, `{"type":"function","name":"fix_add"}`, 1) + `]}`
	assert.Error(t, ResponsesWireTools([]byte(wire)).CheckArguments(key, "{}"))
	wire = `{"input":[` + strings.Replace(searchPair, searchFn, `{"type":"shell"},{"type":"web_search"},`+searchClient, 1) + `]}`
	assert.True(t, ResponsesWireTools([]byte(wire)).None())
	wire = `{"input":[` + strings.Replace(searchPair, searchFn, `{"type":"custom","name":"edit"}`, 1) + `]}`
	d := ResponsesWireTools([]byte(wire))
	assert.NoError(t, d.CheckArguments(ResponseTool{Type: "custom", Name: "edit"}, "edit source"))
	assert.False(t, d.Allows(ResponseTool{Type: "function", Name: "edit"}))

	// Provider-held history remains opaque. A local pair, in contrast,
	// cannot be emulated from only the top-level function catalog.
	wire = `{"previous_response_id":"resp","input":[` + searchResult + `]}`
	assert.True(t, ResponsesWireTools([]byte(wire)).Inherits())
	wire = `{"tools":[{"type":"function","name":"other"}],"input":[` + searchPair + `]}`
	chat, _ := NativeFunctions(types.RelayFormatOpenAIResponses, []byte(wire), true)
	assert.Nil(t, chat)
	assert.True(t, HasAdditionalTools([]byte("["+searchPair+"]")))
}

func TestResponsesSearchPreservesOrdinaryHistory(t *testing.T) {
	const top = `{"tools":[{"type":"function","name":"other"}],"input":[`
	chat, _ := NativeFunctions(types.RelayFormatOpenAIResponses, []byte(top+`{"type":"tool_search_output","execution":"client","tools":[]}]}`), false)
	assert.NotNil(t, chat)

	// The catalog limit counts definitions, not previous function calls.
	var history strings.Builder
	history.WriteString(top)
	for i := 0; i <= maxNativeTools; i++ {
		fmt.Fprintf(&history, `{"type":"function_call","call_id":"c%d","name":"other","arguments":"{}"},{"type":"function_call_output","call_id":"c%d","output":"ok"},`, i, i)
	}
	d := ResponsesWireTools([]byte(history.String() + searchPair + "]}"))
	assert.True(t, d.Allows(ResponseTool{Type: "function", Name: "other"}))
	assert.True(t, d.Allows(ResponseTool{Type: "function", Name: "fix_add"}))
}

func TestResponsesSearchPreservesExplicitScope(t *testing.T) {
	const scoped = `{"type":"namespace","name":"fix_add","tools":[{"type":"function","name":"fix_add","parameters":{"type":"object","required":["alt"]}}]}`
	deferred := strings.Replace(searchFn, `"name":"fix_add"`, `"name":"fix_add","defer_loading":true`, 1)
	key := ResponseTool{Type: "function", Name: "fix_add", Namespace: "fix_add"}
	for _, defs := range []string{scoped + "," + deferred, deferred + "," + scoped} {
		wire := `{"input":[` + strings.Replace(searchPair, searchFn, defs, 1) + `]}`
		d := ResponsesWireTools([]byte(wire))
		assert.NoError(t, d.CheckArguments(key, `{"alt":1}`))
		assert.ErrorIs(t, d.CheckArguments(key, `{"op":"+"}`), ErrInvalidCall)
		forced := `{"tool_choice":{"type":"function","name":"fix_add"},` + wire[1:]
		assert.False(t, ResponsesWireTools([]byte(forced)).Allows(key))
	}
}

func TestResponsesSearchRepeatedDeferredFunction(t *testing.T) {
	const top = `{"tool_choice":{"type":"function","name":"fix_add"},"tools":[` + searchFn + `],"input":[`
	deferred := strings.Replace(searchFn, `"name":"fix_add"`, `"name":"fix_add","defer_loading":true`, 1)
	deferred = strings.Replace(deferred, `"type":"object","properties":{"op":{"type":"string"}}`, `"properties":{"op":{"type":"string"}}, "type": "object"`, 1)
	var req dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(top+strings.Replace(searchPair, searchFn, deferred, 1)+`]}`, &req))
	body, err := common.Marshal(req)
	require.NoError(t, err)
	d := ResponsesWireTools(body)
	d.LimitClientTools(&req)
	for _, namespace := range []string{"", "fix_add"} {
		key := ResponseTool{Type: "function", Namespace: namespace, Name: "fix_add"}
		assert.NoError(t, d.CheckArguments(key, `{"op":"+"}`))
		assert.ErrorIs(t, d.CheckArguments(key, `{"op":3}`), ErrInvalidCall)
	}
}

func TestResponsesSearchChannelOverrides(t *testing.T) {
	const wire = `{"tools":[` + searchClient + `],"input":[` + searchPair + `]}`
	var original dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(wire, &original))
	key := ResponseTool{Type: "function", Name: "fix_add"}
	for _, altered := range []string{
		strings.ReplaceAll(wire, `"s1"`, `"s2"`),
		strings.Replace(wire, searchFn, `{"type":"function","name":"fix_add"}`, 1),
	} {
		d := ResponsesWireTools([]byte(altered))
		d.LimitClientTools(&original)
		assert.False(t, d.Allows(key))
	}
	require.NoError(t, common.UnmarshalJsonStr(`{"parallel_tool_calls":false,`+wire[1:], &original))
	d := ResponsesWireTools([]byte(wire))
	d.LimitClientTools(&original)
	assert.True(t, d.Allows(key))
	assert.False(t, d.AllowsParallel(key, false))

	require.NoError(t, common.UnmarshalJsonStr(`{"tool_choice":{"type":"tool_search","execution":"client"},`+wire[1:], &original))
	d = ResponsesWireTools([]byte(strings.Replace(wire, searchClient, searchClient+","+searchFn, 1)))
	d.LimitClientTools(&original)
	assert.False(t, d.Allows(key))
}

func TestResponsesSearchEnforcesBothContracts(t *testing.T) {
	const wire = `{"tools":[` + searchClient + `,` + searchFn + `,{"type":"web_search"}]}`
	force := `{"tool_choice":{"type":"tool_search","execution":"client"},` + wire[1:]
	search := ResponseTool{Type: "tool_search"}
	var req dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(force, &req))
	d := ResponsesWireTools([]byte(wire))
	d.LimitClientTools(&req)
	assert.True(t, d.Required)
	assert.True(t, d.Allows(search))
	assert.False(t, d.Allows(ResponseTool{Type: "function", Name: "fix_add"}))
	assert.True(t, d.ForbidsHostedCall("web_search_call"))

	other := `{"type":"function","name":"fix_add"}`
	for _, choice := range []string{other, `{"type":"allowed_tools","mode":"auto","tools":[` + other + `]}`} {
		selected := ResponsesWireTools([]byte(`{"tool_choice":` + choice + "," + wire[1:]))
		selected.LimitClientTools(&req)
		assert.False(t, selected.Allows(ResponseTool{Type: "function", Name: "fix_add"}))
		assert.False(t, selected.Allows(search))
	}

	// A channel can narrow the accepted values. It cannot widen the
	// client's schema or erase it through a tool_choice override.
	narrow := strings.Replace(wire, `"type":"string"`, `"enum":["fixture",42]`, 1)
	d = ResponsesWireTools([]byte(narrow))
	d.LimitClientTools(&req)
	assert.NoError(t, d.CheckArguments(search, `{"query":"fixture"}`))
	assert.ErrorIs(t, d.CheckArguments(search, `{"query":42}`), ErrInvalidCall)
	assert.ErrorIs(t, d.CheckArguments(search, `{"query":"other"}`), ErrInvalidCall)
}
