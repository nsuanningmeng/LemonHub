package toolcompat

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesDeclaredTools(t *testing.T) {
	const fn = `{"type":"function","name":"echo_word"}`
	const lite = `{"type":"additional_tools","role":"developer","tools":[` + fn + `]}`
	for _, tc := range []struct {
		name, wire string
		none       bool
	}{
		{"top level", `{"tools":[` + fn + `]}`, false},
		{"later top level", `{"tools":[null,` + fn + `]}`, false},
		{"lite only", `{"input":[` + lite + `]}`, false},
		{"later declaration", `{"tools":[],"input":[{"type":"message","role":"user","content":"hi"},{"type":"additional_tools","role":"developer","tools":[]},` + lite + `]}`, false},
		{"namespace", `{"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"functions","tools":[{"type":"custom","name":"exec"}]}]}]}`, false},
		{"client search", `{"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"tool_search","execution":"client"}]}]}`, false},
		{"none overrides inherited and explicit", `{"tool_choice":"none","previous_response_id":"resp","tools":[` + fn + `],"input":[` + lite + `]}`, true},
		{"prompt", `{"prompt":{"id":"pmpt"}}`, false},
		{"conversation", `{"conversation":{"id":"conv"}}`, false},
		{"conversation id", `{"conversation":"conv"}`, false},
		{"previous", `{"previous_response_id":"resp"}`, false},
		{"empty previous", `{"previous_response_id":" "}`, true},
		{"empty conversation", `{"conversation":{}}`, true},
		{"invalid conversation", `{"conversation":false}`, true},
		{"ambiguous conversation", `{"conversation":{"id":"conv","id":""}}`, true},
		{"invalid prompt", `{"prompt":{"id":1}}`, true},
		{"invalid choice", `{"input":[` + lite + `],"tool_choice":false}`, true},
		{"invalid allowed mode", `{"input":[` + lite + `],"tool_choice":{"type":"allowed_tools","mode":"none","tools":[` + fn + `]}}`, true},
		{"conflicting forced name", `{"input":[` + lite + `],"tool_choice":{"type":"function","name":"echo_word","function":{"name":"other"}}}`, true},
		{"ambiguous role", `{"input":[{"type":"additional_tools","role":"developer","role":"user","tools":[` + fn + `]}]}`, true},
		{"ambiguous catalog", `{"input":[{"type":"additional_tools","role":"developer","tools":[` + fn + `],"tools":[]}]}`, true},
		{"ambiguous name", `{"tools":[{"type":"function","name":"echo_word","n\u0061me":"other"}]}`, true},
		{"ambiguous schema", `{"tools":[{"type":"function","name":"echo_word","parameters":{"required":[],"required":["word"]}}]}`, true},
		{"ambiguous custom format", `{"tools":[{"type":"custom","name":"exec","format":{"type":"grammar","definition":"A"}},{"type":"custom","name":"exec","format":{"type":"text"}}]}`, true},
		{"empty", `{"tools":[],"input":[{"type":"additional_tools","role":"developer","tools":[]}]}`, true},
		{"text", `{"input":"additional_tools tools echo_word"}`, true},
		{"message", `{"input":[{"type":"message","role":"developer","tools":[` + fn + `],"content":[` + lite + `]}]}`, true},
		{"user injection", `{"input":[{"type":"additional_tools","role":"user","tools":[` + fn + `]}]}`, true},
		{"history", `{"input":[{"type":"tool_search_output","tools":[` + fn + `]},{"type":"function_call_output","output":` + lite + `}]}`, true},
		{"object input", `{"input":` + lite + `}`, true},
		{"object catalog", `{"tools":{"0":` + fn + `},"input":[{"type":"additional_tools","role":"developer","tools":` + fn + `}]}`, true},
		{"over limit across items", `{"tools":[` + strings.Repeat(fn+",", 1023) + fn + `],"input":[` + lite + `]}`, true},
		{"malformed", `{"tools":[null,{}],"input":[{"type":"additional_tools","role":"developer","tools":[1,{"name":"echo_word"},{"type":"function","name":" "},{"type":"namespace","name":"functions","tools":[]},{"type":"custom","name":1}]}]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr(tc.wire, &req))
			assert.Equal(t, tc.none, NoDeclaredTools(&req))
			assert.Equal(t, tc.none, ResponsesWireTools([]byte(tc.wire)).None())
		})
	}
}

func TestResponsesCompatibilityDoesNotExtractPartialFunctionContract(t *testing.T) {
	const lite = `{"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"functions","tools":[{"type":"custom","name":"exec"}]}]}`
	for _, wire := range []string{
		`{"tools":[{"type":"function","name":"echo_word"}],"input":[` + lite + `]}`,
		`{"tools":[{"type":"function","name":"echo_word"}],"input":[` + strings.Replace(lite, "additional_tools", `additional_\u0074ools`, 1) + `]}`,
		`{"input":[{"type":"function_call_output","call_id":"call_1","output":"ok"},` + lite + `]}`,
		`{"tools":[{"type":"function","name":"echo_word","name":"other"}]}`,
		`{"tools":[{"type":"function","name":"echo_word"}],"tool_choice":{"type":"function","name":"other","name":"echo_word"}}`,
		`{"previous_response_id":"resp","tool_choice":{"type":"function","name":"echo_word"},"input":[{"type":"function_call_output","call_id":"call_1","output":"ok"}]}`,
	} {
		chat, _ := NativeFunctions(types.RelayFormatOpenAIResponses, []byte(wire), false)
		assert.Nil(t, chat)
	}
}

func TestResponsesRequiredToolSelection(t *testing.T) {
	const tools = `"tools":[{"type":"function","name":"read"},{"type":"web_search_preview"},{"type":"file_search"},{"type":"computer_use_preview"},{"type":"tool_search","execution":"server"}]`
	for _, tc := range []struct {
		name, choice                      string
		web, file, server, computer, read bool
	}{
		{"any", `"required"`, true, true, true, true, true},
		{"forced computer", `{"type":"computer_use_preview"}`, false, false, false, true, false},
		{"forced search", `{"type":"web_search_preview"}`, true, false, false, false, false},
		{"required subset", `{"type":"allowed_tools","mode":"required","tools":[{"type":"file_search"},{"type":"function","name":"read"}]}`, false, true, false, false, true},
		{"absent forced tool", `{"type":"function","name":"other"}`, false, false, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := ResponsesWireTools([]byte(`{` + tools + `,"tool_choice":` + tc.choice + `}`))
			assert.True(t, d.Required)
			assert.Equal(t, tc.web, d.AllowsHostedCall("web_search_call"))
			assert.Equal(t, tc.file, d.AllowsHostedCall("file_search_call"))
			assert.Equal(t, tc.server, d.AllowsHostedCall("tool_search_call"))
			assert.False(t, d.AllowsHostedCall("code_interpreter_call"))
			assert.Equal(t, tc.computer, d.Allows(ResponseTool{Type: "computer"}))
			assert.Equal(t, tc.read, d.Allows(ResponseTool{Type: "function", Name: "read"}))
		})
	}
}

func TestResponsesDefaultNamespaceSelection(t *testing.T) {
	const fn = `{"type":"function","name":"echo","parameters":{"type":"object","properties":{"word":{"type":"string"}},"required":["word"]}}`
	const group = `{"type":"namespace","name":"functions","tools":[` + fn + `]}`
	const lite = `"input":[{"type":"additional_tools","role":"developer","tools":[` + group + `]}]`
	const force = `"tool_choice":{"type":"function","name":"echo","namespace":"functions"}`
	const word = `{"word":"lemon"}`
	for _, tc := range []struct {
		name, fields, namespace, args string
		want                          error
	}{
		{"implicit uses declared schema", lite, "", word, nil},
		{"missing required parameter", lite, "", `{}`, ErrInvalidCall},
		{"wrong parameter type", lite, "", `{"word":1}`, ErrInvalidCall},
		{"forced explicit default", lite + `,` + force, "", word, nil},
		{"forced unscoped choice is not rewritten", lite + `,"tool_choice":{"type":"function","name":"echo"}`, "", word, ErrToolChoiceViolation},
		{"forbidden", lite + `,"tool_choice":"none"`, "", word, ErrToolChoiceViolation},
		{"allowlist excludes default", lite + `,"tools":[{"type":"function","name":"other"}],"tool_choice":{"type":"allowed_tools","mode":"auto","tools":[{"type":"function","name":"other"}]}`, "", word, ErrToolChoiceViolation},
		{"non-default omitted", strings.Replace(lite, "functions", "fixture", 1), "", word, ErrToolChoiceViolation},
		{"other namespace also declared", lite + `,"tools":[` + strings.Replace(group, "functions", "fixture", 1) + `]`, "", word, ErrToolChoiceViolation},
		{"repeated declaration across scopes", lite + `,"tools":[` + group + `]`, "", word, ErrToolChoiceViolation},
		{"explicit still valid across scopes", lite + `,"tools":[` + group + `]`, "functions", word, nil},
		{"choice must not hide collision", lite + `,"tools":[` + fn + `],` + force, "", word, ErrToolChoiceViolation},
		{"direct match keeps its own schema", lite + `,"tools":[{"type":"function","name":"echo","parameters":{"required":["different"]}}]`, "", word, ErrInvalidCall},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := "{" + tc.fields + "}"
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr(wire, &req))
			for _, d := range []*ResponseDeclarations{ResponsesRequestTools(&req), ResponsesWireTools([]byte(wire))} {
				call := ResponseTool{Type: "function", Name: "echo", Namespace: tc.namespace}
				assert.Equal(t, tc.want != ErrToolChoiceViolation, d.Allows(call))
				assert.ErrorIs(t, d.CheckArguments(call, tc.args), tc.want)
				assert.False(t, d.Allows(ResponseTool{Type: "custom", Name: "echo"}))
			}
		})
	}
}
