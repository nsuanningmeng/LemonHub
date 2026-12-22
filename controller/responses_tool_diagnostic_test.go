package controller

import (
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayResponsesSearchDiagnostics(t *testing.T) {
	const requestID = "search-diagnostic-fixture"
	missing := strings.Replace(searchDone, `"execution":"client",`, "", 1)
	missingJSON := `{"status":"completed","output":[` + gjson.Get(missing, "item").Raw + `]}`
	conflict := strings.Replace(searchCompleted, "call_search", "other-call", 1)
	unsafe := strings.NewReplacer("completed", "private-status", "client", "private-execution").Replace(searchDone)
	const upstream = `{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"private-reason"},"output":[` + searchCall + `]}}`
	for _, tc := range []struct {
		name, enabled, event, origin, reason string
		frames                               []string
	}{
		{"off", "", "", "", "", []string{missing}},
		{"missing execution", "true", "response.output_item.done", "local_validation", "missing_execution", []string{missing}},
		{"missing execution JSON", "true", "json", "local_validation", "missing_execution", []string{missingJSON}},
		{"contradictory ID", "true", "response.completed", "local_validation", "search_call_id_conflict", []string{searchDone, conflict}},
		{"unknown labels", "true", "response.output_item.done", "local_validation", "", []string{unsafe}},
		{"source failure", "true", "response.failed", "upstream", "upstream_error", []string{upstream}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RESPONSES_TOOL_DIAGNOSTICS", tc.enabled)
			db, user, token, sub := cancellationHostFixture(t, "responses")
			request, body := searchFailureRequest, tc.frames[0]
			if tc.event == "json" {
				request = strings.Replace(request, `"stream":true`, `"stream":false`, 1)
			} else {
				body = "data: " + cancelHostCreated + "\n\ndata: " + searchAdded + "\n\ndata: " + strings.Join(tc.frames, "\n\ndata: ") + "\n\n"
			}
			up := liteUpstream(t, liteTurn{request, "true", http.StatusOK, body})
			ch := lifecycleHostChannel(t, db, up.URL, constant.ChannelTypeOpenAI)
			c, w := runReadinessHost(t, user, token, ch, "subscription_only", "/v1/responses", "application/json", []byte(request), func(c *gin.Context, _ *lifecycleHostWriter) {
				c.Set(common.RequestIdKey, requestID)
				c.Request.Header.Set(liteHeader, "true")
			})
			assert.Len(t, c.GetStringSlice("use_channel"), 1)
			if tc.event == "json" {
				assert.Equal(t, http.StatusBadGateway, w.Code)
			} else {
				assert.Equal(t, 1, strings.Count(w.Body.String(), "event: response.failed"))
			}
			assert.NotContains(t, w.Body.String(), "event: response.output_item.done")
			assert.NotContains(t, w.Body.String(), "response_tool_diagnostic")
			assertCancellationBalances(t, db, user, token, sub, "subscription_only", 0, "refunded")
			var logs []model.Log
			require.NoError(t, db.Where("type IN ?", []int{model.LogTypeConsume, model.LogTypeError}).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, model.LogTypeError, logs[0].Type)
			diag := gjson.Get(logs[0].Other, "admin_info.response_tool_diagnostic")
			if tc.enabled == "" {
				assert.False(t, diag.Exists())
				return
			}
			require.True(t, diag.IsObject())
			assert.Equal(t, requestID, diag.Get("request_id").Str)
			assert.Equal(t, tc.origin, diag.Get("origin").Str)
			assert.Equal(t, tc.event, diag.Get("event_type").Str)
			assert.Equal(t, "tool_search_call", diag.Get("tool_type").Str)
			assert.Equal(t, "object", diag.Get("arguments_type").Str)
			if tc.reason != "" {
				assert.Equal(t, tc.reason, diag.Get("reason").Str)
				assert.Equal(t, "completed", diag.Get("status").Str)
			} else {
				assert.Equal(t, "other", diag.Get("status").Str)
				assert.Equal(t, "other", diag.Get("execution").Str)
			}
			if tc.reason == "missing_execution" {
				assert.JSONEq(t, `["execution"]`, diag.Get("missing_fields").Raw)
			}
			for _, secret := range []string{"fixture_query", "private-", "call_search", "other-call", token.Key} {
				assert.NotContains(t, diag.Raw, secret)
			}
			public, _, err := model.GetUserLogs(user.Id, model.LogTypeError, 0, 0, "", "", 0, 10, "", requestID, "")
			require.NoError(t, err)
			require.Len(t, public, 1)
			assert.NotContains(t, public[0].Other, "response_tool_diagnostic")
		})
	}
}

func TestRelayResponsesTerminalFailureDiagnostics(t *testing.T) {
	t.Setenv("RESPONSES_TOOL_DIAGNOSTICS", "true")
	const request = `{"model":"gpt-4o","stream":true,"input":[{"type":"additional_tools","role":"developer","tools":[` + liteExec + `]},` + liteMessage + `]}`
	const done = `{"type":"response.output_item.done","output_index":1,"item":` + liteExecCall + `}`
	const measured = `"usage":{"input_tokens":10,"output_tokens":2394,"total_tokens":2404}`
	for _, tc := range []struct {
		name, sse, data, status, failure string
	}{
		{"SSE field", "event: error\n", `{"type":"response.completed","response":{"status":"completed",` + measured + `}}`, "completed", "sse_error_event"},
		{"top level error", "", `{"type":"response.completed","error":{"message":"private-error"},"response":{"status":"completed",` + measured + `}}`, "completed", "event_error"},
		{"response error", "", `{"type":"response.completed","error":{},"response":{"error":{"code":"private-code"},"status":"completed",` + measured + `}}`, "completed", "response_error"},
		{"failed status", "", `{"type":"response.done","response":{"status":"failed",` + measured + `}}`, "failed", "failed_status"},
		{"failed event", "", `{"type":"response.failed","response":{` + measured + `}}`, "missing", "failure_event"},
		{"conflicting status", "", `{"type":"response.completed","response":{"status":"in_progress",` + measured + `}}`, "in_progress", "completed_status_conflict"},
		{"unknown status", "", `{"type":"response.done","response":{"status":"private-status",` + measured + `}}`, "other", "completed_status_conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "responses")
			// The measured partial answer must leave room above the reminder threshold.
			user.Quota = 20000
			require.NoError(t, db.Model(&user).Update("quota", user.Quota).Error)
			body := "data: " + strings.Join([]string{cancelHostCreated, cancelHostText, done}, "\n\ndata: ") + "\n\n" + tc.sse + "data: " + tc.data + "\n\n"
			up := liteUpstream(t, liteTurn{request, "true", http.StatusOK, body})
			ch := lifecycleHostChannel(t, db, up.URL, constant.ChannelTypeOpenAI)
			c, w := runReadinessHost(t, user, token, ch, "wallet_only", "/v1/responses", "application/json", []byte(request), func(c *gin.Context, _ *lifecycleHostWriter) {
				c.Request.Header.Set(liteHeader, "true")
			})
			assert.Len(t, c.GetStringSlice("use_channel"), 1)
			assert.NotContains(t, w.Body.String(), "call_exec")
			assert.NotContains(t, w.Body.String(), "terminal_failure")
			assert.Equal(t, 1, strings.Count(w.Body.String(), "event: response.failed"))
			assertCancellationBalances(t, db, user, token, sub, "wallet_only", 10+4*2394, "settled")
			var logs []model.Log
			require.NoError(t, db.Where("type IN ?", []int{model.LogTypeConsume, model.LogTypeError}).Find(&logs).Error)
			require.Len(t, logs, 2)
			for _, log := range logs {
				if log.Type == model.LogTypeConsume {
					assert.Equal(t, 2394, log.CompletionTokens)
				} else {
					assert.Contains(t, log.Content, "upstream response was interrupted")
				}
				diag := gjson.Get(log.Other, "admin_info.response_tool_diagnostic")
				assert.Equal(t, "upstream", diag.Get("origin").Str)
				assert.Equal(t, "upstream_error", diag.Get("reason").Str)
				assert.Equal(t, "custom_tool_call", diag.Get("tool_type").Str)
				assert.Equal(t, "completed", diag.Get("status").Str)
				assert.Equal(t, tc.status, diag.Get("response_status").Str)
				assert.Equal(t, tc.failure, diag.Get("terminal_failure").Str)
				for _, secret := range []string{"private-", "call_exec", "lemon", token.Key} {
					assert.NotContains(t, diag.Raw, secret)
				}
			}
		})
	}
}

func TestRelayResponsesParallelArgumentDiagnostics(t *testing.T) {
	t.Setenv("RESPONSES_TOOL_DIAGNOSTICS", "true")
	const request = `{"model":"gpt-4o","stream":true,"parallel_tool_calls":true,"tools":[` + liteFunction + `,{"type":"tool_search","execution":"client"}],"input":[` + liteMessage + `]}`
	const search = `{"type":"response.output_item.added","output_index":0,"item":{"type":"tool_search_call","id":"private-ts","status":"in_progress","execution":"client","call_id":"private-search","arguments":{}}}`
	const function = `{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"private-fn","name":"echo_word","status":"in_progress","call_id":"private-func","arguments":""}}`
	for _, tc := range []struct {
		name, first, second, ref, args, kind, reason string
	}{
		{"search by item", search, function, `"item_id":"private-ts"`, "private-query", "tool_search_call", "invalid_search_arguments"},
		{"search by call", search, function, `"call_id":"private-search"`, "private-query", "tool_search_call", "invalid_search_arguments"},
		{"function by index", function, search, `"output_index":1`, "", "function_call", "missing_arguments"},
		{"unknown item", search, function, `"item_id":"private-unknown"`, "", "missing", "missing_arguments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "responses")
			failure := `{"type":"response.function_call_arguments.done",` + tc.ref + `,"arguments":"` + tc.args + `"}`
			body := "data: " + strings.Join([]string{cancelHostCreated, tc.first, tc.second, failure}, "\n\ndata: ") + "\n\n"
			up := liteUpstream(t, liteTurn{request, "", http.StatusOK, body})
			ch := lifecycleHostChannel(t, db, up.URL, constant.ChannelTypeOpenAI)
			c, w := runReadinessHost(t, user, token, ch, "wallet_only", "/v1/responses", "application/json", []byte(request), nil)
			assert.Len(t, c.GetStringSlice("use_channel"), 1)
			assert.Equal(t, 1, strings.Count(w.Body.String(), "event: response.failed"))
			assert.NotContains(t, w.Body.String(), "event: response.output_item")
			assert.NotContains(t, w.Body.String(), "private-")
			assertCancellationBalances(t, db, user, token, sub, "wallet_only", 0, "refunded")
			var logs []model.Log
			require.NoError(t, db.Where("type IN ?", []int{model.LogTypeConsume, model.LogTypeError}).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, model.LogTypeError, logs[0].Type)
			diag := gjson.Get(logs[0].Other, "admin_info.response_tool_diagnostic")
			assert.Equal(t, tc.kind, diag.Get("tool_type").Str)
			assert.Equal(t, tc.reason, diag.Get("reason").Str)
			assert.NotContains(t, diag.Raw, "private-")
			assert.NotContains(t, diag.Raw, "echo_word")
		})
	}
}
