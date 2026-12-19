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
