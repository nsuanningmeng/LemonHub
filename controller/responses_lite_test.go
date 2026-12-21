package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	liteHeader         = "X-OpenAI-Internal-Codex-Responses-Lite"
	liteFunction       = `{"type":"function","name":"echo_word","description":"Echo one word","parameters":{"type":"object","properties":{"word":{"type":"string"}},"required":["word"],"additionalProperties":false},"strict":true}`
	liteFunctionCall   = `{"type":"function_call","id":"fc_1","status":"completed","name":"echo_word","call_id":"call_test_1","arguments":"{\"word\":\"lemon\"}"}`
	liteFunctionOutput = `{"type":"function_call_output","call_id":"call_test_1","output":"{\"word\":\"lemon\"}"}`
	liteExec           = `{"type":"namespace","name":"functions","description":"Code mode","tools":[{"type":"custom","name":"exec","format":{"type":"grammar","syntax":"lark","definition":"start: \"return\" ESCAPED_STRING \";\"\n%import common.ESCAPED_STRING\n%import common.WS\n%ignore WS"}},{"type":"function","name":"wait","parameters":{"type":"object"}}]}`
	liteExecCall       = `{"type":"custom_tool_call","id":"ct_1","status":"completed","namespace":"functions","name":"exec","call_id":"call_exec","input":"return \"lemon\";\n"}`
	liteExecOutput     = `{"type":"custom_tool_call_output","id":"ctco_1","call_id":"call_exec","output":[{"type":"input_text","text":"Script completed\n"},{"type":"input_text","text":"{\"content\":[{\"type\":\"text\",\"text\":\"lemon\"}]}"}]}`
	liteFunctionInput  = `[{"type":"additional_tools","role":"developer","tools":[` + liteFunction + `]},` + liteMessage + `]`
	liteMessage        = `{"type":"message","role":"user","content":[{"type":"input_text","text":"Call the tool once with lemon."}]}`
	liteAnswer         = `{"type":"message","id":"msg_2","role":"assistant","status":"completed","content":[{"type":"output_text","text":"lemon"}]}`
)

type liteTurn struct {
	request, header string
	status          int
	reply           string
}

// Every expected HTTP exchange consumes exactly one turn, including retries.
// Compare requests after the server drains so test assertions stay on the test goroutine.
func liteUpstream(t *testing.T, turns ...liteTurn) *httptest.Server {
	t.Helper()
	var calls atomic.Int32
	seen := make([]struct {
		method, path, header string
		body                 []byte
		err                  error
	}, len(turns))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1) - 1)
		if i >= len(turns) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		seen[i].method, seen[i].path, seen[i].header = r.Method, r.URL.Path, r.Header.Get(liteHeader)
		seen[i].body, seen[i].err = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if gjson.Get(turns[i].request, "stream").Bool() {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		w.WriteHeader(turns[i].status)
		io.WriteString(w, turns[i].reply)
	}))
	t.Cleanup(func() {
		server.Close()
		require.Equal(t, len(turns), int(calls.Load()), "unexpected request count")
		for i, got := range seen {
			require.NoError(t, got.err)
			assert.Equal(t, http.MethodPost, got.method)
			assert.Equal(t, "/v1/responses", got.path)
			assert.Equal(t, turns[i].header, got.header, "turn %d", i)
			require.NotEqual(t, "verify_tool", gjson.GetBytes(got.body, "tools.0.name").Str, "unexpected compatibility probe")
			assert.JSONEq(t, turns[i].request, string(got.body), "turn %d", i)
		}
	})
	return server
}

func TestRelayResponsesLiteRoundTrip(t *testing.T) {
	operation_setting.SetToolPriceForTest("echo_word", 1)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("echo_word") })
	oldCache := ratio_setting.CacheRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(oldCache)) })
	require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(`{"gpt-4o":0.5}`))

	for _, tc := range []struct {
		name, top, additional, call, output string
		compatibility                       bool
	}{
		{"top level control", liteFunction, "", liteFunctionCall, liteFunctionOutput, false},
		{"function", "", liteFunction, liteFunctionCall, liteFunctionOutput, false},
		{"custom", "", liteExec, liteExecCall, liteExecOutput, false},
		{"mixed with compatibility", liteFunction, liteExec, liteExecCall, liteExecOutput, true},
		{"search", "",
			`{"type":"tool_search","execution":"client","parameters":{"type":"object","properties":{"query":{"type":"string"}}}}`,
			`{"type":"tool_search_call","id":"ts_1","status":"completed","call_id":"call_search","execution":"client","arguments":{"query":"lemon"}}`,
			`{"type":"tool_search_output","call_id":"call_search","execution":"client","status":"completed","tools":[` + liteFunction + `]}`, false},
	} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", tc.name, stream), func(t *testing.T) {
				db, user, token, sub := cancellationHostFixture(t, "openai")
				model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
				if !stream {
					common.RetryTimes = 0
				}
				var top, additional string
				if tc.top != "" {
					top = `"tools":[` + tc.top + `],`
				}
				if tc.additional != "" {
					additional = `{"type":"additional_tools","role":"developer","id":"at_1","tools":[` + tc.additional + `]},`
				}
				first := fmt.Sprintf(`{"model":"gpt-4o","stream":%t,"store":false,"tool_choice":"auto",%s"input":[%s%s`, stream, top, additional, liteMessage)
				turns := []liteTurn{
					{first + `]}`, "true", http.StatusOK, ""},
					{first + `,` + tc.call + `,` + tc.output + `]}`, "true", http.StatusOK, ""},
				}
				items := []string{tc.call, liteAnswer}
				for i, item := range items {
					response := fmt.Sprintf(`{"id":"resp_%d","model":"gpt-4o","status":"completed","output":[%s],"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":2,"total_tokens":12}}`, i, item)
					turns[i].reply = response
					if stream {
						frames := []string{
							fmt.Sprintf(`{"type":"response.created","response":{"id":"resp_%d","model":"gpt-4o","status":"in_progress"}}`, i),
							`{"type":"response.output_item.done","output_index":0,"item":` + item + `}`,
							`{"type":"response.completed","response":` + response + `}`,
						}
						turns[i].reply = "data: " + strings.Join(frames, "\n\ndata: ") + "\n\n"
					}
				}
				server := liteUpstream(t, turns...)
				ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
				if tc.compatibility {
					// Exercise a stable route eligible for probes. A mixed catalog
					// must stay native even with compatibility enabled.
					setupToolProbeBudget(t)
					ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
					require.NoError(t, db.Save(&ch).Error)
				}
				request := turns[0].request
				for i, want := range items {
					_, w := runReadinessHost(t, user, token, ch, "wallet_only", "/v1/responses", "application/json", []byte(request), func(c *gin.Context, _ *lifecycleHostWriter) {
						c.Request.Header.Set(liteHeader, "true")
						c.Set(common.RequestIdKey, fmt.Sprintf("lite-request-%d", i))
					})
					require.Equal(t, http.StatusOK, w.Code, w.Body.String())
					result := w.Body.String()
					if stream {
						events := toolUsageHostEvents(t, result)
						require.Equal(t, 3, len(events))
						assert.Equal(t, "response.created", events[0]["type"])
						assert.Equal(t, "response.output_item.done", events[1]["type"])
						require.Equal(t, "response.completed", events[2]["type"])
						snapshot, err := common.Marshal(events[2]["response"])
						require.NoError(t, err)
						result = string(snapshot)
						assert.Equal(t, events[1]["item"], gjson.Get(result, "output.0").Value())
					}
					require.Len(t, gjson.Get(result, "output").Array(), 1)
					item := gjson.Get(result, "output.0").Raw
					require.JSONEq(t, want, item)
					if i == 0 {
						request = first + `,` + item + `,` + tc.output + `]}`
					}
				}
				waitCancellationHostWork(t)
				var logs []model.Log
				require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error)
				require.Len(t, logs, 2)
				total := 0
				for i, entry := range logs {
					assert.Equal(t, 10, entry.PromptTokens)
					assert.Equal(t, 2, entry.CompletionTokens)
					assert.Equal(t, int64(4), gjson.Get(entry.Other, "cache_tokens").Int())
					quota := 16 // Six uncached inputs + four half-price inputs + two outputs at 4x.
					if i == 0 && tc.call == liteFunctionCall {
						assert.JSONEq(t, `[{"name":"echo_word","count":1,"price":1}]`, gjson.Get(entry.Other, "tool_surcharges").Raw)
						quota += 500
					} else {
						assert.False(t, gjson.Get(entry.Other, "tool_surcharges").Exists())
					}
					assert.Equal(t, quota, entry.Quota)
					total += quota
				}
				assertCancellationBalances(t, db, user, token, sub, "wallet_only", total, "settled")
			})
		}
	}
}

func TestRelayResponsesLiteUpstreamRejection(t *testing.T) {
	db, user, token, sub := cancellationHostFixture(t, "openai")
	reserved := observeCancellationReservation(t, db, user, token, sub)
	common.RetryTimes = 0
	const request = `{"model":"gpt-4o","input":` + liteFunctionInput + `}`
	rejection := liteTurn{request, "", http.StatusBadRequest, `{"error":{"type":"invalid_request_error","code":"unsupported_tool","message":"Unsupported SIWC tool"}}`}
	server := liteUpstream(t, rejection, rejection)
	direct, err := server.Client().Post(server.URL+"/v1/responses", "application/json", strings.NewReader(request))
	require.NoError(t, err)
	defer direct.Body.Close()
	body, err := io.ReadAll(direct.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, direct.StatusCode)
	ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
	_, w := runReadinessHost(t, user, token, ch, "wallet_only", "/v1/responses", "application/json", []byte(request), nil)
	assert.Equal(t, direct.StatusCode, w.Code)
	assert.Equal(t, gjson.GetBytes(body, "error.code").String(), gjson.GetBytes(w.Body.Bytes(), "error.code").String())
	assert.Contains(t, w.Body.String(), gjson.GetBytes(body, "error.message").String())
	assertCancellationBalances(t, db, user, token, sub, "wallet_only", 0, "refunded")
	reserved("wallet_only")
}

// Both channels see the same original body. Only one attempt overrides the
// declaration. A 503 can retry, while a generated unauthorized call cannot.
func TestRelayResponsesLiteChannelRetry(t *testing.T) {
	const request = `{"model":"gpt-4o","input":` + liteFunctionInput + `}`
	const override = `{"operations":[{"mode":"set","path":"input.0.tools.0.name","value":"other_word"}]}`
	for _, tc := range []struct {
		name                  string
		overrideAttempt       int
		wantStatus, wantQuota int
	}{
		{"discard first override", 1, http.StatusOK, 18},
		{"validate backup override", 2, http.StatusBadGateway, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "openai")
			turns := []liteTurn{
				{request, "false", http.StatusServiceUnavailable, `{"error":{"message":"unavailable"}}`},
				{request, "true", http.StatusOK, `{"model":"gpt-4o","status":"completed","output":[` + liteFunctionCall + `],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`},
			}
			turns[tc.overrideAttempt-1].request = strings.Replace(request, "echo_word", "other_word", 1)
			server := liteUpstream(t, turns...)
			// Only the backup has a routing entry, so the retry is deterministic.
			backup := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
			backup.SetSetting(dto.ChannelSettings{PassThroughBodyEnabled: true})
			initial := model.Channel{Id: backup.Id + 1, Type: constant.ChannelTypeOpenAI, Name: "first", Key: "fixture", BaseURL: &server.URL, Status: common.ChannelStatusEnabled}
			initial.HeaderOverride = common.GetPointer(`{"X-OpenAI-Internal-Codex-Responses-Lite":"false"}`)
			if tc.overrideAttempt == 1 {
				initial.ParamOverride = common.GetPointer(override)
			} else {
				backup.ParamOverride = common.GetPointer(override)
			}
			require.NoError(t, db.Create(&initial).Error)
			require.NoError(t, db.Save(&backup).Error)
			c, w := runReadinessHost(t, user, token, initial, "wallet_only", "/v1/responses", "application/json", []byte(request), func(c *gin.Context, _ *lifecycleHostWriter) {
				c.Request.Header.Set(liteHeader, "true")
			})
			require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
			assert.Equal(t, []string{fmt.Sprint(initial.Id), fmt.Sprint(backup.Id)}, c.GetStringSlice("use_channel"))
			if tc.wantStatus == http.StatusOK {
				assert.JSONEq(t, liteFunctionCall, gjson.GetBytes(w.Body.Bytes(), "output.0").Raw)
			} else {
				assert.NotContains(t, w.Body.String(), "call_test_1")
			}
			assertCancellationBalances(t, db, user, token, sub, "wallet_only", tc.wantQuota, "")
		})
	}
}

func TestRelayResponsesLiteInterruptedStream(t *testing.T) {
	db, user, token, sub := cancellationHostFixture(t, "openai")
	reserved := observeCancellationReservation(t, db, user, token, sub)
	const request = `{"model":"gpt-4o","stream":true,"input":` + liteFunctionInput + `}`
	// EOF after the last call does not commit the batch.
	const partial = "data: " + cancelHostCreated + "\n\ndata: " + `{"type":"response.output_item.done","output_index":0,"item":` + liteFunctionCall + `}` + "\n\n"
	server := liteUpstream(t, liteTurn{request, "", http.StatusOK, partial})
	ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
	_, w := runReadinessHost(t, user, token, ch, "wallet_only", "/v1/responses", "application/json", []byte(request), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	events := toolUsageHostEvents(t, w.Body.String())
	require.Len(t, events, 2)
	assert.Equal(t, "response.created", events[0]["type"])
	assert.Equal(t, "response.failed", events[1]["type"])
	assert.NotContains(t, w.Body.String(), "call_test_1")
	assertCancellationBalances(t, db, user, token, sub, "wallet_only", 0, "refunded")
	reserved("wallet_only")
}

func TestRelayResponsesLiteLossyConversion(t *testing.T) {
	const first = `{"model":"gpt-4o","input":` + liteFunctionInput + `}`
	const followup = `{"model":"gpt-4o","previous_response_id":"resp_first","input":` + liteFunctionInput + `}`
	for _, tc := range []struct {
		name, converter, upstream, request string
		retry                              bool
	}{
		{"no backup", responsesToClaudeHostConverter, "/v1/messages", first, false},
		{"native backup", responsesToClaudeHostConverter, "/v1/messages", first, true},
		{"stateful chat conversion", relayconvert.ConverterOpenAIResponsesToOpenAIChat, "/v1/chat/completions", followup, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "openai")
			model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
			// A converter that cannot represent scoped declarations must not
			// issue a tool-less generation or authorize its output.
			unsupported := liteUpstream(t)
			config := dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/responses", UpstreamPath: tc.upstream, Converter: tc.converter}}}
			settings, err := common.Marshal(dto.ChannelOtherSettings{AdvancedCustom: &config})
			require.NoError(t, err)
			initial := model.Channel{Id: 7479, Type: constant.ChannelTypeAdvancedCustom, Name: "converter", Key: "fixture", BaseURL: &unsupported.URL, Status: common.ChannelStatusEnabled, OtherSettings: string(settings)}
			require.NoError(t, initial.ValidateSettings())
			require.NoError(t, db.Create(&initial).Error)
			common.RetryTimes = 0
			if tc.retry {
				common.RetryTimes = 1
				backup := liteUpstream(t, liteTurn{tc.request, "true", http.StatusOK, `{"model":"gpt-4o","status":"completed","output":[` + liteFunctionCall + `],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`})
				ch := lifecycleHostChannel(t, db, backup.URL, constant.ChannelTypeOpenAI)
				ch.SetSetting(dto.ChannelSettings{PassThroughBodyEnabled: true})
				require.NoError(t, db.Save(&ch).Error)
			}
			_, w := runReadinessHost(t, user, token, initial, "wallet_only", "/v1/responses", "application/json", []byte(tc.request), func(c *gin.Context, _ *lifecycleHostWriter) {
				c.Request.Header.Set(liteHeader, "true")
			})
			if tc.retry {
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				assert.JSONEq(t, liteFunctionCall, gjson.GetBytes(w.Body.Bytes(), "output.0").Raw)
				assertCancellationBalances(t, db, user, token, sub, "wallet_only", 18, "settled")
				return
			}
			require.Equal(t, http.StatusBadGateway, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "additional_tools")
			assertCancellationBalances(t, db, user, token, sub, "wallet_only", 0, "refunded")
		})
	}
}
