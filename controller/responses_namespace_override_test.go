package controller

import (
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// An unqualified call can stand for functions.echo_word only when the client
// and the upstream agree on its identity, authorization and arguments.
func TestRelayResponsesDefaultNamespaceOverrides(t *testing.T) {
	const scoped = `"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"functions","tools":[` + liteFunction + `]}]},` + liteMessage + `]`
	const other = `"tools":[{"type":"function","name":"other"}],`
	const allowOther = `"tool_choice":{"type":"allowed_tools","mode":"auto","tools":[{"type":"function","name":"other"}]},`
	second := strings.NewReplacer("fc_1", "fc_2", "call_test_1", "call_test_2").Replace(liteFunctionCall)
	for _, tc := range []struct {
		name, original, override, outbound, call string
		passthrough, allowed                     bool
	}{
		{
			name:     "parallel override cannot multiply implicit calls",
			original: `"parallel_tool_calls":false,` + scoped,
			override: `{"mode":"set","path":"parallel_tool_calls","value":true}`,
			outbound: `"parallel_tool_calls":true,` + scoped,
			call:     liteFunctionCall + "," + second,
		},
		{
			name:        "forced choice still limits a mixed batch",
			original:    `"tool_choice":{"type":"function","namespace":"functions","name":"echo_word"},` + scoped,
			override:    `{"mode":"set","path":"tool_choice","value":"auto"}`,
			outbound:    `"tool_choice":"auto",` + scoped,
			call:        liteFunctionCall + "," + strings.Replace(second, `"name":`, `"namespace":"functions","name":`, 1),
			passthrough: true,
		},
		{
			name:     "parallel override preserves a single implicit call",
			original: `"parallel_tool_calls":false,` + scoped,
			override: `{"mode":"set","path":"parallel_tool_calls","value":true}`,
			outbound: `"parallel_tool_calls":true,` + scoped,
			call:     liteFunctionCall,
			allowed:  true,
		},
		{
			name:     "original choice excludes tool",
			original: other + allowOther + scoped,
			override: `{"mode":"set","path":"tool_choice","value":"auto"}`,
			outbound: other + `"tool_choice":"auto",` + scoped,
			call:     liteFunctionCall,
		},
		{
			name:        "original schema rejects arguments",
			original:    scoped,
			override:    `{"mode":"set","path":"input.0.tools.0.tools.0.parameters.properties.word.type","value":"integer"}`,
			outbound:    strings.Replace(scoped, `"string"`, `"integer"`, 1),
			call:        strings.Replace(liteFunctionCall, `\"lemon\"`, "7", 1),
			passthrough: true,
		},
		{
			name:     "removed global name still conflicts",
			original: `"tools":[` + liteFunction + `],` + scoped,
			override: `{"mode":"set","path":"tools","value":[]}`,
			outbound: `"tools":[],` + scoped,
			call:     liteFunctionCall,
		},
		{
			name:        "renamed tool absent from original catalog",
			original:    scoped,
			override:    `{"mode":"set","path":"input.0.tools.0.tools.0.name","value":"other_word"}`,
			outbound:    strings.Replace(scoped, "echo_word", "other_word", 1),
			call:        strings.Replace(liteFunctionCall, "echo_word", "other_word", 1),
			passthrough: true,
		},
		{
			name:     "unrelated override preserves implicit call",
			original: scoped,
			override: `{"mode":"set","path":"temperature","value":0}`,
			outbound: `"temperature":0,` + scoped,
			call:     liteFunctionCall,
			allowed:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "responses")
			model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
			const prefix = `{"model":"gpt-4o",`
			reply := `{"model":"gpt-4o","status":"completed","output":[` + tc.call + `],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`
			server := liteUpstream(t, liteTurn{prefix + tc.outbound + "}", "true", http.StatusOK, reply})
			ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
			ch.SetSetting(dto.ChannelSettings{PassThroughBodyEnabled: tc.passthrough})
			ch.ParamOverride = common.GetPointer(`{"operations":[` + tc.override + `]}`)
			require.NoError(t, db.Save(&ch).Error)
			_, w := runReadinessHost(t, user, token, ch, "wallet_only", "/v1/responses", "application/json", []byte(prefix+tc.original+"}"), func(c *gin.Context, _ *lifecycleHostWriter) {
				c.Request.Header.Set(liteHeader, "true")
			})
			if tc.allowed {
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				assert.JSONEq(t, tc.call, gjson.GetBytes(w.Body.Bytes(), "output.0").Raw)
				assertCancellationBalances(t, db, user, token, sub, "wallet_only", 18, "settled")
				return
			}
			require.Equal(t, http.StatusBadGateway, w.Code, w.Body.String())
			assert.NotContains(t, w.Body.String(), "call_test_1")
			assertCancellationBalances(t, db, user, token, sub, "wallet_only", 0, "refunded")
		})
	}
}
