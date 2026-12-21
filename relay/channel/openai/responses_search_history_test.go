package openai

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesSearchHistoryCallIDs(t *testing.T) {
	const history = `{"type":"additional_tools","role":"developer","tools":[` + liteSearch + `]},` + liteSearchCall +
		`,{"type":"tool_search_output","call_id":"call_test_3","execution":"client","status":"completed","tools":[` + liteEcho + `]}`
	const executed = history + "," + liteCall + `,{"type":"function_call_output","call_id":"call_test_1","output":"lemon"}`
	// Only call_id connects an item to an execution. A new item ID cannot
	// make an old call safe to repeat, and equal arguments can be intentional.
	next := strings.Replace(liteCall, `"fc"`, `"fc_next"`, 1)
	for _, tc := range []struct {
		name, input, call string
		valid             bool
	}{
		{"function reuses search ID", history, strings.Replace(next, "call_test_1", "call_test_3", 1), false},
		{"search repeats completed search", history, liteSearchCall, false},
		{"function repeats completed function", executed, next, false},
		{"same arguments with new ID", executed, strings.Replace(next, "call_test_1", "call_new", 1), true},
	} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", tc.name, stream), func(t *testing.T) {
				w := httptest.NewRecorder()
				c, info := streamFrameFixture(t, w)
				wire := `{"input":[` + tc.input + `]}`
				var req dto.OpenAIResponsesRequest
				require.NoError(t, common.UnmarshalJsonStr(wire, &req))
				info.Request, info.RelayFormat, info.RelayMode, info.IsStream = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses, stream
				info.ResponseDeclarations = toolcompat.ResponsesWireTools([]byte(wire))
				body := `{"status":"completed","output":[` + tc.call + `]}`
				handle := OaiResponsesHandler
				if stream {
					handle = OaiResponsesStreamHandler
					body = `data: {"type":"response.output_item.done","output_index":0,"item":` + tc.call + "}\n\n" +
						`data: {"type":"response.completed","response":` + body + "}\n\n"
				}
				usage, err := handle(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))})
				if tc.valid {
					require.Nil(t, err)
					require.NotNil(t, usage)
					assert.Contains(t, w.Body.String(), "call_new")
					return
				}
				require.NotNil(t, err)
				assert.Equal(t, http.StatusBadGateway, err.StatusCode)
				assert.Empty(t, w.Body.String())
				assert.Nil(t, usage)
				assert.Nil(t, info.ResponsesUsageInfo)
			})
		}
	}
}
