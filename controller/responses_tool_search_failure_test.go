package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	searchFailureRequest = `{"model":"gpt-4o","stream":true,"parallel_tool_calls":false,"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"tool_search","execution":"client","parameters":{"type":"object","properties":{"query":{"type":"string"}},"required":["query"],"additionalProperties":false}}]},` + liteMessage + `]}`
	searchAdded          = `{"type":"response.output_item.added","output_index":0,"item":{"type":"tool_search_call","id":"ts_1","status":"in_progress","arguments":null}}`
	searchCall           = `{"type":"tool_search_call","id":"ts_1","status":"completed","execution":"client","call_id":"call_search","arguments":{"query":"fixture_query"}}`
	searchDone           = `{"type":"response.output_item.done","output_index":0,"item":` + searchCall + `}`
	searchUsage          = `"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}`
	searchCompleted      = `{"type":"response.completed","response":{"status":"completed","output":[` + searchCall + `],` + searchUsage + `}}`
)

func TestRelayResponsesLiteToolSearchFailure(t *testing.T) {
	const failed = `{"type":"response.failed","response":{"status":"failed","error":{"code":"source_failure","message":"search unavailable"},"output":[` + searchCall + `],` + searchUsage + `}}`
	const upstreamError = `{"type":"error","code":"source_failure","message":"search unavailable"}`
	invalid := strings.Replace(searchCompleted, `"fixture_query"`, `123`, 1)
	for _, tc := range []struct {
		name, preference, terminal, reason, source string
		events                                     []string
	}{
		{"truncated transport", "wallet_only", "response.failed", "abnormal_end", "upstream_disconnect", []string{searchAdded, searchDone}},
		{"failed snapshot with usage", "subscription_only", "response.failed", "stream_error", "upstream_error", []string{searchAdded, searchDone, failed}},
		{"upstream error event", "wallet_only", "error", "stream_error", "upstream_error", []string{searchAdded, upstreamError}},
		{"invalid query type", "subscription_only", "response.failed", "invalid_tool", "tool_arguments", []string{searchAdded, invalid}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "responses")
			reserved := observeCancellationReservation(t, db, user, token, sub)
			body := "data: " + cancelHostCreated + "\n\ndata: " + strings.Join(tc.events, "\n\ndata: ") + "\n\n"
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				assert.Equal(t, "true", r.Header.Get(liteHeader))
				w.Header().Set("Content-Type", "text/event-stream")
				if tc.source == "upstream_disconnect" {
					// A short HTTP body causes a real unexpected EOF in the upstream reader.
					w.Header().Set("Content-Length", strconv.Itoa(len(body)+1))
				}
				_, _ = io.WriteString(w, body)
			}))
			t.Cleanup(server.Close)
			ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
			c, w := runReadinessHost(t, user, token, ch, tc.preference, "/v1/responses", "application/json", []byte(searchFailureRequest), func(c *gin.Context, _ *lifecycleHostWriter) {
				c.Request.Header.Set(liteHeader, "true")
			})
			assert.EqualValues(t, 1, calls.Load())
			assert.Len(t, c.GetStringSlice("use_channel"), 1)
			require.Equal(t, http.StatusOK, w.Code)
			wire := w.Body.String()
			events := toolUsageHostEvents(t, wire)
			require.Len(t, events, 2, wire)
			assert.Equal(t, "response.created", events[0]["type"])
			assert.Equal(t, tc.terminal, events[1]["type"])
			assert.NotContains(t, wire, "tool_search_call")
			assert.NotContains(t, wire, "call_search")
			if tc.source == "upstream_error" {
				assert.Contains(t, wire, "source_failure")
				assert.NotContains(t, wire, "upstream_stream_interrupted")
			}

			assertCancellationBalances(t, db, user, token, sub, tc.preference, 0, "refunded")
			reserved(tc.preference)
			var logs []model.Log
			require.NoError(t, db.Where("type IN ?", []int{model.LogTypeConsume, model.LogTypeError}).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, model.LogTypeError, logs[0].Type)
			assert.False(t, logs[0].IsRetry)
			assert.Equal(t, tc.reason, gjson.Get(logs[0].Other, "admin_info.response_failure").Str)
			assert.Equal(t, tc.source, gjson.Get(logs[0].Other, "admin_info.response_failure_source").Str)
			assert.NotContains(t, logs[0].Other, "fixture_query")
		})
	}
}

func TestRelayResponsesLiteToolSearchAbortedJSON(t *testing.T) {
	request := strings.Replace(searchFailureRequest, `"stream":true`, `"stream":false`, 1)
	for _, status := range []string{"cancelled", "incomplete"} {
		t.Run(status, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "responses")
			reply := `{"status":"` + status + `","output":[` + searchCall + `],` + searchUsage + `}`
			server := liteUpstream(t, liteTurn{request, "true", http.StatusOK, reply})
			ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
			c, w := runReadinessHost(t, user, token, ch, "wallet_only", "/v1/responses", "application/json", []byte(request), func(c *gin.Context, _ *lifecycleHostWriter) {
				c.Request.Header.Set(liteHeader, "true")
			})
			assert.Len(t, c.GetStringSlice("use_channel"), 1)
			assert.Equal(t, http.StatusBadGateway, w.Code)
			assert.NotContains(t, w.Body.String(), "call_search")
			assertCancellationBalances(t, db, user, token, sub, "wallet_only", 0, "refunded")
		})
	}
}

func TestRelayResponsesLiteToolSearchHeartbeatFailure(t *testing.T) {
	db, user, token, sub := cancellationHostFixture(t, "responses")
	body := "data: " + cancelHostCreated + "\n\ndata: " + searchAdded + "\n\n: heartbeat\n\ndata: " + searchDone + "\n\ndata: " + searchCompleted + "\n\n"
	server := liteUpstream(t, liteTurn{searchFailureRequest, "true", http.StatusOK, body})
	ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
	c, w := runReadinessHost(t, user, token, ch, "subscription_only", "/v1/responses", "application/json", []byte(searchFailureRequest), func(c *gin.Context, writer *lifecycleHostWriter) {
		c.Request.Header.Set(liteHeader, "true")
		writer.failWriteNeedle = ": keep-alive"
	})
	require.True(t, w.failed.Load())
	assert.Len(t, c.GetStringSlice("use_channel"), 1)
	assert.NotContains(t, w.Body.String(), "tool_search_call")
	assertCancellationBalances(t, db, user, token, sub, "subscription_only", 0, "refunded")
	var logs []model.Log
	require.NoError(t, db.Where("type = ?", model.LogTypeError).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, "downstream_write", gjson.Get(logs[0].Other, "admin_info.response_failure_source").Str)
}

func TestRelayResponsesLiteToolSearchOverrides(t *testing.T) {
	second := strings.NewReplacer("ts_1", "ts_2", "call_search", "call_other").Replace(searchCall)
	parallel := strings.Replace(searchFailureRequest, `"parallel_tool_calls":false`, `"parallel_tool_calls":true`, 1)
	forced := strings.Replace(searchFailureRequest, `"input":`, `"tools":[`+liteFunction+`],"tool_choice":{"type":"function","name":"echo_word"},"input":`, 1)
	for _, tc := range []struct {
		name, request, override, outbound string
		calls                             []string
		passthrough, allowed              bool
	}{
		{
			"keep client serial limit", searchFailureRequest,
			`{"mode":"set","path":"parallel_tool_calls","value":true}`,
			parallel, []string{searchCall, second}, false, false,
		},
		{
			"single call still permitted", searchFailureRequest,
			`{"mode":"set","path":"parallel_tool_calls","value":true}`,
			parallel, []string{searchCall}, true, true,
		},
		{
			"respect original forced tool", forced,
			`{"mode":"set","path":"tool_choice","value":"auto"}`,
			strings.Replace(forced, `{"type":"function","name":"echo_word"}`, `"auto"`, 1), []string{searchCall}, true, false,
		},
		{
			"respect original search parameters", searchFailureRequest,
			`{"mode":"set","path":"input.0.tools.0.parameters.properties.query.type","value":"integer"}`,
			strings.Replace(searchFailureRequest, `"type":"string"`, `"type":"integer"`, 1),
			[]string{strings.Replace(searchCall, `"fixture_query"`, "7", 1)}, false, false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "responses")
			frames := []string{cancelHostCreated, searchAdded}
			for i, call := range tc.calls {
				frames = append(frames, `{"type":"response.output_item.done","output_index":`+strconv.Itoa(i)+`,"item":`+call+`}`)
			}
			frames = append(frames, strings.Replace(searchCompleted, searchCall, strings.Join(tc.calls, ","), 1))
			server := liteUpstream(t, liteTurn{tc.outbound, "true", http.StatusOK, "data: " + strings.Join(frames, "\n\ndata: ") + "\n\n"})
			ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
			ch.SetSetting(dto.ChannelSettings{PassThroughBodyEnabled: tc.passthrough})
			ch.ParamOverride = common.GetPointer(`{"operations":[` + tc.override + `]}`)
			require.NoError(t, db.Save(&ch).Error)
			c, w := runReadinessHost(t, user, token, ch, "wallet_only", "/v1/responses", "application/json", []byte(tc.request), func(c *gin.Context, _ *lifecycleHostWriter) {
				c.Request.Header.Set(liteHeader, "true")
			})
			assert.Len(t, c.GetStringSlice("use_channel"), 1)
			if tc.allowed {
				assert.Equal(t, 1, strings.Count(w.Body.String(), "event: response.output_item.done"))
				assert.Contains(t, w.Body.String(), "event: response.completed")
				assertCancellationBalances(t, db, user, token, sub, "wallet_only", 18, "settled")
				return
			}
			assert.NotContains(t, w.Body.String(), "tool_search_call")
			assert.Contains(t, w.Body.String(), "event: response.failed")
			assertCancellationBalances(t, db, user, token, sub, "wallet_only", 0, "refunded")
		})
	}
}

func TestRelayResponsesLiteToolSearchChannelRetry(t *testing.T) {
	db, user, token, sub := cancellationHostFixture(t, "responses")
	reserved := observeCancellationReservation(t, db, user, token, sub)
	initialBody := strings.Replace(searchFailureRequest, `"query":{"type":"string"}`, `"query":{"type":"integer"}`, 1)
	frames := []string{cancelHostCreated, searchAdded, searchDone, searchCompleted}
	server := liteUpstream(t,
		liteTurn{initialBody, "true", http.StatusServiceUnavailable, `{"error":{"message":"unavailable"}}`},
		liteTurn{searchFailureRequest, "true", http.StatusOK, "data: " + strings.Join(frames, "\n\ndata: ") + "\n\n"},
	)
	// Only the backup has a routing entry. Its string schema must be used
	// even though the initial channel overrode the query type.
	backup := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
	initial := model.Channel{
		Id: backup.Id + 1, Type: constant.ChannelTypeOpenAI, Name: "first", Key: "fixture", BaseURL: &server.URL, Status: common.ChannelStatusEnabled,
		ParamOverride: common.GetPointer(`{"operations":[{"mode":"set","path":"input.0.tools.0.parameters.properties.query.type","value":"integer"}]}`),
	}
	require.NoError(t, db.Create(&initial).Error)
	c, w := runReadinessHost(t, user, token, initial, "subscription_only", "/v1/responses", "application/json", []byte(searchFailureRequest), func(c *gin.Context, _ *lifecycleHostWriter) {
		c.Request.Header.Set(liteHeader, "true")
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []string{strconv.Itoa(initial.Id), strconv.Itoa(backup.Id)}, c.GetStringSlice("use_channel"))
	assert.Equal(t, 1, strings.Count(w.Body.String(), "event: response.output_item.done"))
	assert.Equal(t, 1, strings.Count(w.Body.String(), "event: response.completed"))
	assert.NotContains(t, w.Body.String(), "response.failed")
	assertCancellationBalances(t, db, user, token, sub, "subscription_only", 18, "settled")
	reserved("subscription_only")
	var failures, consumes []model.Log
	require.NoError(t, db.Where("type = ?", model.LogTypeError).Find(&failures).Error)
	require.Len(t, failures, 1)
	assert.True(t, failures[0].IsRetry)
	assert.Equal(t, initial.Id, failures[0].ChannelId)
	require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Find(&consumes).Error)
	require.Len(t, consumes, 1)
	assert.Equal(t, backup.Id, consumes[0].ChannelId)
	assert.Equal(t, 18, consumes[0].Quota)
	assert.False(t, gjson.Get(consumes[0].Other, "admin_info.response_failure_source").Exists())
}

func TestRelayResponsesLiteToolSearchCancellation(t *testing.T) {
	for _, tc := range []struct {
		cancelOn, preference string
		events               []string
	}{
		{"response.created", "subscription_only", []string{cancelHostCreated, searchAdded}},
		{"response.output_item.done", "wallet_only", []string{cancelHostCreated, searchAdded, searchDone, searchCompleted}},
	} {
		t.Run(tc.cancelOn, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "responses")
			reserved := observeCancellationReservation(t, db, user, token, sub)
			body := "data: " + strings.Join(tc.events, "\n\ndata: ") + "\n\n"
			server := liteUpstream(t, liteTurn{searchFailureRequest, "true", http.StatusOK, body})
			ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
			c, w := runReadinessHost(t, user, token, ch, tc.preference, "/v1/responses", "application/json", []byte(searchFailureRequest), func(c *gin.Context, writer *lifecycleHostWriter) {
				c.Request.Header.Set(liteHeader, "true")
				writer.cancelOnFlush = tc.cancelOn
			})
			assert.Len(t, c.GetStringSlice("use_channel"), 1)
			require.True(t, w.cancelled.Load(), w.Body.String())
			wire := w.Body.String()
			assert.NotContains(t, wire, "response.failed")
			assert.NotContains(t, wire, "response.completed")
			waitCancellationHostWork(t)
			reserved(tc.preference)
			var logs []model.Log
			require.NoError(t, db.Where("type IN ?", []int{model.LogTypeConsume, model.LogTypeError}).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.False(t, gjson.Get(logs[0].Other, "admin_info.response_failure_source").Exists())
			if tc.cancelOn == "response.created" {
				assert.NotContains(t, wire, "tool_search_call")
				assert.Equal(t, model.LogTypeError, logs[0].Type)
				assertLifecycleNeutralAudit(t, db, ch)
				assertCancellationBalances(t, db, user, token, sub, tc.preference, 0, "refunded")
				return
			}
			assert.Equal(t, 1, strings.Count(wire, "event: response.output_item.done"))
			assert.Equal(t, 1, strings.Count(wire, "fixture_query"))
			assert.Equal(t, model.LogTypeConsume, logs[0].Type)
			assert.Equal(t, 10, logs[0].PromptTokens)
			assert.Equal(t, 2, logs[0].CompletionTokens)
			assert.False(t, gjson.Get(logs[0].Other, "tool_surcharges").Exists())
			assert.Equal(t, 18, logs[0].Quota)
			assertCancellationBalances(t, db, user, token, sub, tc.preference, 18, "settled")
		})
	}
}
