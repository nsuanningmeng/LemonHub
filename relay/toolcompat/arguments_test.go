package toolcompat

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRealToolEvidenceRespectsFinalSchema(t *testing.T) {
	var req dto.GeneralOpenAIRequest
	require.NoError(t, common.UnmarshalJsonStr(`{"tool_choice":"required","tools":[{"type":"function","function":{"name":"read","parameters":{"type":"OBJECT","required":["id"],"properties":{"id":{"type":"INTEGER"},"mode":{"type":"STRING","enum":["short"]}},"additionalProperties":false}}}]}`, &req))
	p, err := NewPolicy(&req)
	require.NoError(t, err)
	for _, args := range []string{`{}`, `{"id":"x"}`, `{"id":0.9}`, `{"id":1,"mode":"other"}`, `{"id":1,"op":"del"}`, `{"id":1,"id":2}`, `null`, `{broken`} {
		assert.Empty(t, p.Parse(`<tool_calls>[{"name":"read","arguments":`+args+`}]</tool_calls>`), args)
	}
	require.Len(t, p.Parse(`<tool_calls>[{"name":"read","arguments":{"id":9007199254740993}}]</tool_calls>`), 1)
}

func TestNativeAndRepairedCallsUseDeclaredArgumentTypes(t *testing.T) {
	var req dto.GeneralOpenAIRequest
	require.NoError(t, common.UnmarshalJsonStr(`{"tools":[{"type":"function","function":{"name":"read","parameters":{"type":"object","properties":{
		"id":{"type":["integer","null"]},
		"page":{"type":"integer"},
		"mode":{"enum":["summary","full"]},
		"version":{"enum":[9007199254740993,-2.5,false]},
		"fields":{"type":["array","null"],"items":{"type":"STRING"}}
	}}}}]}`, &req))
	p, err := NewPolicy(&req)
	require.NoError(t, err)
	p.Repair = true
	for _, tc := range []struct {
		args  string
		valid bool
	}{
		{`{"id":null,"fields":null}`, true},
		{`{"id":9007199254740993,"mode":"summary","fields":["id"]}`, true},
		{`{"id":"1"}`, false},
		{`{"id":0.1}`, false},
		{`{"fields":true}`, false},
		{`{"fields":[2]}`, false},
		{`{"mode":true}`, false},
		{`{"version":9007199254740992}`, false},
		{`{"version":9007199254740993.0}`, true},
		{`{"version":-25e-1}`, true},
		{`{"version":2.5}`, false},
		{`{"version":false}`, true},
		{`{"version":true}`, false},
		{`{"page":9007199254740993.5}`, false},
		{`{"page":1e-400}`, false},
		{`{"page":120.000e-1}`, true},
		{`{"page":0.012e3}`, true},
	} {
		t.Run(tc.args, func(t *testing.T) {
			err := p.CheckArguments("read", tc.args)
			calls := p.Parse(`{"name":"read","arguments":` + tc.args + `}`)
			if !tc.valid {
				assert.ErrorIs(t, err, ErrInvalidCall)
				assert.Empty(t, calls)
				return
			}
			require.NoError(t, err)
			require.Len(t, calls, 1)
			assert.Equal(t, tc.args, calls[0].Function.Arguments)
		})
	}
}
