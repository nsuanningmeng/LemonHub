package relayconvert

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestConversionPreservesClientSchemaPropertyOrder(t *testing.T) {
	const schema = `{"type":"object","properties":{"reasoning":{"type":"string"},"answer":{"type":"string"}},"required":["reasoning","answer"]}`
	tests := []struct {
		name   string
		source string
		target types.RelayFormat
	}{
		{"chat to Claude", "chat", types.RelayFormatClaude},
		{"chat to Responses", "chat", types.RelayFormatOpenAIResponses},
		{"chat to Gemini JSON schema", "chat", types.RelayFormatGemini},
		{"Responses to chat", "responses", types.RelayFormatOpenAI},
		{"Responses to Claude", "responses", types.RelayFormatClaude},
		{"Responses to Gemini JSON schema", "responses", types.RelayFormatGemini},
		{"Claude to chat", "claude", types.RelayFormatOpenAI},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var request any
			switch tt.source {
			case "chat":
				r := &dto.GeneralOpenAIRequest{}
				require.NoError(t, kitutil.UnmarshalJsonStr(`{"model":"target","max_tokens":100,"messages":[{"role":"user","content":"hi"}],"response_format":{"type":"json_schema","json_schema":{"name":"result","schema":`+schema+`}},"tools":[{"type":"function","function":{"name":"lookup","parameters":`+schema+`}}]}`, r))
				request = r
			case "responses":
				r := &dto.OpenAIResponsesRequest{}
				require.NoError(t, kitutil.UnmarshalJsonStr(`{"model":"target","max_output_tokens":100,"input":"hi","text":{"format":{"type":"json_schema","name":"result","schema":`+schema+`}},"tools":[{"type":"function","name":"lookup","parameters":`+schema+`}]}`, r))
				request = r
			case "claude":
				r := &dto.ClaudeRequest{}
				require.NoError(t, kitutil.UnmarshalJsonStr(`{"model":"target","max_tokens":100,"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"lookup","input_schema":`+schema+`}]}`, r))
				request = r
			}
			before, err := kitutil.Marshal(request)
			require.NoError(t, err)
			info := &convmeta.Values{Options: &convmeta.Options{Gemini: convmeta.GeminiOptions{SupportsJSONSchema: func(string) bool { return true }}}}
			converted, err := ConvertRequest(context.Background(), info, tt.target, request)
			require.NoError(t, err)
			wire, err := kitutil.Marshal(converted.Value)
			require.NoError(t, err)
			assert.Contains(t, string(wire), schema)
			assert.NotContains(t, string(wire), `"properties":{"answer"`)
			after, err := kitutil.Marshal(request)
			require.NoError(t, err)
			assert.Equal(t, before, after)
		})
	}
}

func TestClaudeToolSchemaFlattensTopLevelObjectBranches(t *testing.T) {
	for _, tc := range []struct{ name, schema, properties, required string }{
		{
			"oneOf keeps common constraints and original order",
			`{"additionalProperties":false,"oneOf":[{"type":"object","properties":{"z":{"type":"string"},"name":{"type":"string"}},"required":["z","name"]},{"type":"object","properties":{"z":{ "type": "string" },"enable":{"type":"boolean"}},"required":["enable","z"]}]}`,
			`{"z":{"type":"string"},"name":{"type":"string"},"enable":{"type":"boolean"}}`,
			`["z"]`,
		},
		{
			"allOf combines required with top-level values",
			`{"additionalProperties":false,"properties":{"mode":{"type":"string"}},"required":["mode"],"allOf":[{"properties":{"x.y":{"type":"integer"}},"required":["x.y"]},{"properties":{"a":{"type":"boolean"}},"required":["a","mode"]}]}`,
			`{"mode":{"type":"string"},"x.y":{"type":"integer"},"a":{"type":"boolean"}}`,
			`["mode","x.y","a"]`,
		},
		{
			"allOf enforces the root and every branch on the same property",
			`{"additionalProperties":false,"properties":{"id":{"type":"integer"}},"allOf":[{"properties":{"id":{"minimum":1}}},{"properties":{"id":{"maximum":5}}}]}`,
			`{"id":{"allOf":[{"type":"integer"},{"minimum":1},{"maximum":5}]}}`,
			"",
		},
		{
			"alternatives cannot bypass root or independent group constraints",
			`{"additionalProperties":false,"properties":{"id":{"type":"string"}},"oneOf":[{"properties":{"id":{"const":"a"}}},{"properties":{"id":{"const":"b"}}}],"anyOf":[{"properties":{"id":{"maxLength":5}}},{"properties":{"id":{"minLength":7}}}]}`,
			`{"id":{"allOf":[{"type":"string"},{"anyOf":[{"const":"a"},{"const":"b"}]},{"anyOf":[{"maxLength":5},{"minLength":7}]}]}}`,
			"",
		},
		{
			"anyOf preserves distinct large numbers and nested constraints",
			`{"additionalProperties":false,"anyOf":[{"properties":{"id":{"const":9007199254740992},"p":{"oneOf":[{"type":"boolean"},{"type":"string"}]}},"required":["id"]},{"properties":{"id":{"const":9007199254740993}}}]}`,
			`{"id":{"anyOf":[{"const":9007199254740992},{"const":9007199254740993}]},"p":{"oneOf":[{"type":"boolean"},{"type":"string"}]}}`,
			"",
		},
	} {
		for _, source := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses} {
			t.Run(tc.name+"/"+string(source), func(t *testing.T) {
				var req any
				if source == types.RelayFormatOpenAI {
					req = &dto.GeneralOpenAIRequest{}
					require.NoError(t, kitutil.UnmarshalJsonStr(`{"model":"m","max_tokens":100,"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"private-name","parameters":`+tc.schema+`}}]}`, req))
				} else {
					req = &dto.OpenAIResponsesRequest{}
					require.NoError(t, kitutil.UnmarshalJsonStr(`{"model":"m","max_output_tokens":100,"input":"hi","tools":[{"type":"function","name":"private-name","parameters":`+tc.schema+`}]}`, req))
				}
				before, err := kitutil.Marshal(req)
				require.NoError(t, err)
				info := &batch7RouteDiagnosticMeta{Values: &convmeta.Values{}}
				converted, err := ConvertRequest(context.Background(), info, types.RelayFormatClaude, req)
				require.NoError(t, err)
				wire, err := kitutil.Marshal(converted.Value)
				require.NoError(t, err)
				var out struct {
					Tools []dto.Tool `json:"tools"`
				}
				require.NoError(t, kitutil.Unmarshal(wire, &out))
				require.Len(t, out.Tools, 1)
				schema := out.Tools[0].InputSchema
				assert.Equal(t, tc.properties, string(kitutil.ObjectMember(schema, "properties")))
				assert.Equal(t, tc.required, string(kitutil.ObjectMember(schema, "required")))
				assert.Equal(t, `"object"`, string(kitutil.ObjectMember(schema, "type")))
				assert.Equal(t, "false", string(kitutil.ObjectMember(schema, "additionalProperties")))
				for _, key := range []string{"oneOf", "anyOf", "allOf"} {
					assert.Nil(t, kitutil.ObjectMember(schema, key))
				}
				require.Len(t, info.Diagnostics, 1)
				assert.Equal(t, source, info.Diagnostics[0].Source)
				assert.Equal(t, "claude_top_level_schema_union_flattened", info.Diagnostics[0].Code)
				assert.NotContains(t, info.Diagnostics[0].Message, "private-name")
				after, err := kitutil.Marshal(req)
				require.NoError(t, err)
				assert.Equal(t, before, after)
			})
		}
	}
}

func TestClaudeToolSchemaRejectsLossOfStrictOrUnsupportedConstraints(t *testing.T) {
	for _, input := range []string{
		`"strict":true,"parameters":{"oneOf":[{"properties":{"x":{"type":"string"}}},{"required":["x"]}]}`,
		`"parameters":{"allOf":[{"$ref":"#/$defs/private-name"}]}`,
		`"parameters":{"anyOf":[{"type":"integer"},{"type":"object"}]}`,
		`"parameters":{"oneOf":[]}`,
		`"parameters":{"oneOf":[{"properties":{}}],"oneOf":[{"required":["id"]}]}`,
	} {
		req := &dto.OpenAIResponsesRequest{}
		require.NoError(t, kitutil.UnmarshalJsonStr(`{"model":"m","max_output_tokens":100,"input":"hi","tools":[{"type":"function","name":"private-name",`+input+`}]}`, req))
		_, err := ConvertRequest(context.Background(), nil, types.RelayFormatClaude, req)
		var api *types.NewAPIError
		require.ErrorAs(t, err, &api)
		assert.Equal(t, 400, api.StatusCode)
		assert.True(t, types.IsSkipRetryError(api))
		assert.NotContains(t, err.Error(), "private-name")
	}
}
