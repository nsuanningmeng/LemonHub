package toolcompat

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseCallsPreservesArgumentBytesAndAssignsFreshIDs(t *testing.T) {
	p := Policy{Allowed: map[string]bool{"lookup": true}, Parallel: true}
	args := `{"id":9007199254740993,"prices":[0.000000001,1],"nested":{"x":"</tool_calls>"}}`
	text := ` <tool_calls>[{"name":"lookup","arguments":` + args + `},{"name":"lookup","arguments":{}}]</tool_calls> `
	calls := p.Parse(text)
	require.Len(t, calls, 2)
	assert.NotEqual(t, calls[0].ID, calls[1].ID)
	assert.True(t, strings.HasPrefix(calls[0].ID, "call_"))
	assert.Nil(t, calls[0].Index)
	assert.Equal(t, "function", calls[0].Type)
	assert.Equal(t, "lookup", calls[0].Function.Name)
	assert.Equal(t, args, calls[0].Function.Arguments)
	assert.Equal(t, "{}", calls[1].Function.Arguments)
}

func TestRepairRestrictsAlternateDialectsToCompleteCalls(t *testing.T) {
	for _, text := range []string{
		`<tool_call>{"name":"lookup","arguments":{"id":7}}</tool_call>`,
		`{"function":"lookup","parameters":{"id":7}}`,
		`{"name":"lookup","arguments":"{\"id\":7}"}`,
	} {
		p := Policy{Allowed: map[string]bool{"lookup": true}}
		assert.Nil(t, p.Parse(text))
		p.Repair = true
		assert.True(t, p.PossiblePrefix(text[:4]))
		calls := p.Parse(text)
		require.Len(t, calls, 1)
		assert.Equal(t, `{"id":7}`, calls[0].Function.Arguments)
	}
}

func TestParseRejectsAmbiguousIncompleteAndUnauthorizedCalls(t *testing.T) {
	p := Policy{Allowed: map[string]bool{"lookup": true}, Parallel: true, Repair: true}
	const call = `{"name":"lookup","arguments":{}}`
	assert.True(t, p.PossiblePrefix(" \n<tool_"))
	assert.False(t, p.PossiblePrefix("Here is an example"))
	for _, text := range []string{
		"Example: <tool_call>" + call + "</tool_call>",
		"<tool_calls>[" + call + "]</tool_calls> after",
		"<tool_calls>[" + call + "]",
		"<tool_calls>[" + call + `,{"name":"delete","arguments":{}}]</tool_calls>`,
		`{"name":"lookup","arguments":{},"example":true}`,
		`{"name":"lookup","name":"delete","arguments":{}}`,
		`{"name":"lookup","arguments":{"nested":[{"id":0,"\u0069d":2}]}}`,
		`{"name":"lookup","arguments":[]}`,
		`{"name":"lookup","arguments":"not json"}`,
		`{"name":"lookup","parameters":{}}`,
		`{"name":"lookup","arguments":{"n":` + strings.Repeat("[", 10001) + "1" + strings.Repeat("]", 10001) + "}}",
		`{"name":"lookup","arguments":null}`,
		`{"name":"lookup","arguments":{}}{}`,
		"<tool_calls>[" + strings.Repeat(call+",", 128) + call + "]</tool_calls>",
		call + strings.Repeat(" ", 1<<20),
	} {
		assert.Nil(t, p.Parse(text), "%.100s", text)
	}
}
