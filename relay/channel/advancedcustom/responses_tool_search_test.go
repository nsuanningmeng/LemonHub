package advancedcustom

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/require"
)

func TestResponsesClientSearchConversion(t *testing.T) {
	const message = `{"type":"message","role":"user","content":"Find a tool."}`
	const call = `{"type":"tool_search_call","execution":"client","call_id":"s1","arguments":{"query":"mail"}}`
	const result = `{"type":"tool_search_output","execution":"client","status":"completed","call_id":"s1","tools":[`
	const empty = result + `]}`
	const loaded = result + `{"type":"function","name":"send_mail"}]}`
	for _, route := range []struct{ converter, upstream string }{
		{relayconvert.ConverterOpenAIResponsesToOpenAIChat, "/v1/chat/completions"},
		{relayconvert.ConverterOpenAIResponsesToClaudeMessages, "/v1/messages"},
		{relayconvert.ConverterOpenAIResponsesToGemini, "/v1beta/models/{model}:generateContent"},
	} {
		for _, tc := range []struct {
			name, fields string
			lossy        bool
		}{
			{"top level client", `"tools":[{"type":"tool_search","execution":"client"}],"input":[` + message + `]`, true},
			{"loaded function", `"input":[` + message + `,` + call + `,` + loaded + `]`, true},
			{"empty client result", `"input":[` + message + `,` + call + `,` + empty + `]`, true},
			{"provider-held search call", `"previous_response_id":"resp_1","input":[` + empty + `]`, true},
			{"server search", `"tools":[{"type":"tool_search","execution":"server"}],"input":[` + message + `]`, false},
			{"ordinary history", `"input":[` + message + `,{"type":"tool_search_output","execution":"client","tools":[]}]`, false},
		} {
			t.Run(route.converter+"/"+tc.name, func(t *testing.T) {
				info := advancedCustomRelayInfo(&dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
					IncomingPath: "/v1/responses", UpstreamPath: route.upstream, Converter: route.converter,
				}}})
				info.RelayFormat = types.RelayFormatOpenAIResponses
				info.RelayMode = relayconstant.RelayModeResponses
				info.RequestURLPath = "/v1/responses"
				c := advancedCustomGinContext("/v1/responses")
				var req dto.OpenAIResponsesRequest
				require.NoError(t, common.UnmarshalJsonStr(`{"model":"gpt-test","max_output_tokens":100,`+tc.fields+`}`, &req))
				adaptor := &Adaptor{}
				adaptor.Init(info)
				converted, err := adaptor.ConvertOpenAIResponsesRequest(c, info, req)
				if tc.lossy {
					require.ErrorIs(t, err, toolcompat.ErrUnsupportedClientToolSearch)
					require.Nil(t, converted)
					return
				}
				require.NoError(t, err)
				require.NotNil(t, converted)
			})
		}
	}
}
