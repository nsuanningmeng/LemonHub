package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Verify the gateway's wire contract with a simulated DeepSeek endpoint.
// A model alias alone must not convert the protocol or opt into Lite.
func TestRelayDeepSeekToolRoutes(t *testing.T) {
	const scoped = `[{"role":"developer","type":"additional_tools","tools":[` + liteExec + `]},` + liteMessage + `]`
	const chatCall = `{"id":"call_test_1","type":"function","function":{"name":"echo_word","arguments":"{\"word\":\"lemon\"}"}}`
	for _, tc := range []struct {
		name, path, upstream, fields, call string
		lite                               bool
	}{
		{"Lite", "/v1/responses", "/responses", `"input":` + scoped, liteExecCall, true},
		{"Responses", "/v1/responses", "/responses", `"input":[` + liteMessage + `],"tools":[` + liteFunction + `]`, liteFunctionCall, false},
		{"Chat", "/v1/chat/completions", "/v1/chat/completions", `"messages":[{"role":"user","content":"call echo_word"}],"tools":[{"type":"function","function":{"name":"echo_word","parameters":{"type":"object"}}}]`, chatCall, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, _ := cancellationHostFixture(t, "openai")
			common.RetryTimes = 0
			model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
			reply := `{"model":"deepseek-v4-pro","status":"completed","output":[` + tc.call + `],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`
			callPath := "output.0"
			if tc.path == "/v1/chat/completions" {
				reply = `{"model":"deepseek-v4-pro","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[` + tc.call + `]}}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`
				callPath = "choices.0.message.tool_calls.0"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, tc.upstream, r.URL.Path)
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.Equal(t, "deepseek-v4-pro", gjson.GetBytes(body, "model").Str)
				if tc.lite {
					assert.Equal(t, "true", r.Header.Get(liteHeader))
					assert.JSONEq(t, scoped, gjson.GetBytes(body, "input").Raw)
					assert.False(t, gjson.GetBytes(body, "tools").Exists())
				} else {
					assert.Empty(t, r.Header.Get(liteHeader))
					assert.JSONEq(t, gjson.Get("{"+tc.fields+"}", "tools").Raw, gjson.GetBytes(body, "tools").Raw)
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, reply)
			}))
			defer server.Close()
			ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeDeepSeek)
			ch.ModelMapping = common.GetPointer(`{"gpt-4o":"deepseek-v4-pro"}`)
			request := `{"model":"gpt-4o",` + tc.fields + `}`
			_, w := runReadinessHost(t, user, token, ch, "wallet_only", tc.path, "application/json", []byte(request), func(c *gin.Context, _ *lifecycleHostWriter) {
				if tc.lite || tc.path == "/v1/chat/completions" {
					c.Request.Header.Set(liteHeader, "true")
				}
			})
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.JSONEq(t, tc.call, gjson.GetBytes(w.Body.Bytes(), callPath).Raw)
		})
	}
}
