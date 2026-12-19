package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayToolLearnsFromRealFailuresWithoutReplay(t *testing.T) {
	for _, tc := range []struct {
		name, message    string
		paid, stream     bool
		strategy, reason string
	}{
		{"native challenge passes but real call ignored", "", true, false, "prompt", "missing_required"},
		{"HTTP 200 followed by error with no probe budget", "upstream did not return a required function call", false, true, "prompt", "missing_required"},
		{"HTTP 200 followed by v0.5.34 error", "upstream did not return a valid function call", false, true, "prompt", "missing_required"},
		{"native returns text instead", "", false, false, "repair", "text_call"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, _ := cancellationHostFixture(t, "openai")
			setupToolProbeBudget(t)
			if !tc.paid {
				require.NoError(t, model.SaveToolProbeSettings(model.ToolProbeSettings{Enabled: true}))
			}
			model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
			var challenges, actual atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				req := gjson.ParseBytes(body)
				if req.Get("tools.0.function.name").Str == "verify_tool" {
					challenges.Add(1)
					assert.NotContains(t, req.Raw, "weather")
					nonce := req.Get("tools.0.function.parameters.properties.key.enum.0").Str
					_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"tool_calls":[{"type":"function","id":"challenge","function":{"name":"verify_tool","arguments":"{\"key\":\"%s\"}"}}]},"finish_reason":"tool_calls"}]}`, nonce)
					return
				}
				turn := actual.Add(1)
				prompt := tc.strategy == "prompt" && turn%2 == 0
				assert.Equal(t, !prompt, req.Get("tools").Exists())
				assert.Contains(t, req.Raw, "weather")
				text := "ignored"
				if tc.strategy == "repair" {
					text = compatibilityTextCall
				}
				if prompt {
					text = "<tool_calls>[" + compatibilityTextCall + "]</tool_calls>"
				}
				if tc.stream && !prompt {
					w.Header().Set("Content-Type", "text/event-stream")
					if turn == 3 {
						_, _ = io.WriteString(w, "event: error\ndata: "+`{"message":"`+tc.message+`","code":502}`+"\n\n")
					} else {
						_, _ = io.WriteString(w, "data: "+`{"error":{"message":"`+tc.message+`","code":502}}`+"\n\ndata: [DONE]\n\n")
					}
					return
				}
				mock := toolCompatibilityUpstream{t: t, stream: tc.stream}
				mock.reply(w, "real", text)
			}))
			defer upstream.Close()
			ch := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeOpenAI)
			ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
			require.NoError(t, db.Save(&ch).Error)
			body := strings.Replace(compatibilityBody, `"auto"`, `"required"`, 1)
			if tc.stream {
				body = `{"stream":true,` + body[1:]
			}
			attempts := 4
			if tc.strategy == "repair" {
				attempts = 3
			}
			for turn := 1; turn <= attempts; turn++ {
				rec, _ := runProtocolConversionRelay(t, user, token, ch, "/v1/chat/completions", body, types.RelayFormatOpenAI)
				waitCancellationHostWork(t)
				require.EqualValues(t, turn, actual.Load(), "no generated turn should be replayed")
				if turn == 1 || tc.strategy == "prompt" && turn == 3 {
					assert.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
					assert.NotContains(t, rec.Body.String(), "ignored")
					assert.NotContains(t, rec.Body.String(), "[DONE]")
					if turn == 1 {
						assertRecoveryNoWalletDebit(t, db, user, token)
					}
					continue
				}
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				assert.Contains(t, rec.Body.String(), `"name":"weather"`)
				assert.Contains(t, rec.Body.String(), `"id":"call_lh_`)
				if turn == 2 && tc.strategy == "prompt" {
					rows, err := model.ListChannelToolStrategies(t.Context(), ch.Id)
					require.NoError(t, err)
					require.Len(t, rows, 1)
					assert.Equal(t, 1, rows[0].Failures)
					assert.NotEqual(t, "prompt", rows[0].Strategy, "prompt delivery is not proof of repeated native failure")
					// Simulate the next instance after the temporary policy expires.
					require.NoError(t, db.Model(&model.ToolCompatibility{}).Where("cache_key = ?", rows[0].CacheKey).Update("observed_at", time.Now().Add(-16*time.Minute).Unix()).Error)
					service.ForgetToolStrategy(rows[0].CacheKey)
				}
			}
			if tc.paid {
				assert.EqualValues(t, 1, challenges.Load())
			} else {
				assert.Zero(t, challenges.Load())
			}
			rows, err := model.ListChannelToolStrategies(t.Context(), ch.Id)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Equal(t, tc.strategy, rows[0].Strategy)
			assert.Equal(t, tc.reason, rows[0].LastFailure)
			assert.Equal(t, tc.stream, rows[0].Stream)
			assert.Equal(t, "chat", rows[0].UpstreamProtocol)
			var count int64
			require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&count).Error)
			assert.EqualValues(t, 2, count)
		})
	}
}

func TestRelayToolValidationWhenLearningDisabled(t *testing.T) {
	db, user, token, _ := cancellationHostFixture(t, "openai")
	setupToolProbeBudget(t)
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	var actual atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actual.Add(1)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"unauthorized","type":"function","function":{"name":"erase","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":35,"completion_tokens":20,"total_tokens":55}}`)
	}))
	defer upstream.Close()
	ch := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeOpenAI)
	ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: false})
	require.NoError(t, db.Save(&ch).Error)
	for _, choice := range []string{`"none"`, `{"type":"function","function":{"name":"weather"}}`} {
		body := `{"model":"gpt-4o","messages":[{"role":"user","content":"Paris"}],"tools":[{"type":"function","function":{"name":"weather"}},{"type":"function","function":{"name":"erase"}}],"tool_choice":` + choice + `}`
		rec, _ := runProtocolConversionRelay(t, user, token, ch, "/v1/chat/completions", body, types.RelayFormatOpenAI)
		waitCancellationHostWork(t)
		require.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "unauthorized")
		assertRecoveryNoWalletDebit(t, db, user, token)
	}
	assert.EqualValues(t, 2, actual.Load())
	rows, err := model.ListChannelToolStrategies(t.Context(), ch.Id)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestGeminiRetainsForcedFunctionCardinality(t *testing.T) {
	db, user, token, _ := cancellationHostFixture(t, "openai")
	setupToolProbeBudget(t)
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	var actual atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actual.Add(1)
		data, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		config := gjson.GetBytes(data, "toolConfig.functionCallingConfig")
		assert.Equal(t, "ANY", config.Get("mode").Str)
		assert.JSONEq(t, `["weather"]`, config.Get("allowedFunctionNames").Raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"weather","id":"first","args":{}}},{"functionCall":{"name":"weather","id":"second","args":{}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":35,"candidatesTokenCount":20,"totalTokenCount":55}}`)
	}))
	defer upstream.Close()
	ch := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeGemini)
	ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: false})
	require.NoError(t, db.Save(&ch).Error)
	const chat = `{"model":"gpt-4o","messages":[{"role":"user","content":"Paris"}],"tools":[{"type":"function","function":{"name":"weather"}}],"tool_choice":`
	for _, tc := range []struct {
		format     types.RelayFormat
		path, body string
		status     int
	}{
		{types.RelayFormatOpenAI, "/v1/chat/completions", chat + `{"type":"function","function":{"name":"weather"}}}`, http.StatusBadGateway},
		{types.RelayFormatOpenAIResponses, "/v1/responses", `{"model":"gpt-4o","input":"Paris","tools":[{"type":"function","name":"weather"}],"tool_choice":{"type":"function","name":"weather"}}`, http.StatusBadGateway},
		{types.RelayFormatClaude, "/v1/messages", `{"model":"gpt-4o","max_tokens":128,"messages":[{"role":"user","content":"Paris"}],"tools":[{"name":"weather","input_schema":{"type":"object"}}],"tool_choice":{"type":"tool","name":"weather"}}`, http.StatusBadGateway},
		{types.RelayFormatOpenAI, "/v1/chat/completions", chat + `{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[{"type":"function","function":{"name":"weather"}}]}}}`, http.StatusOK},
	} {
		rec, _ := runProtocolConversionRelay(t, user, token, ch, tc.path, tc.body, tc.format)
		waitCancellationHostWork(t)
		assert.Equal(t, tc.status, rec.Code, rec.Body.String())
		if tc.status == http.StatusOK {
			assert.EqualValues(t, 2, gjson.GetBytes(rec.Body.Bytes(), "choices.0.message.tool_calls.#").Int())
		} else {
			assert.NotContains(t, rec.Body.String(), "weather")
			assertRecoveryNoWalletDebit(t, db, user, token)
		}
	}
	assert.EqualValues(t, 4, actual.Load())
}

func TestGeminiRequiredCallTrialSeparatesStreamModes(t *testing.T) {
	db, user, token, _ := cancellationHostFixture(t, "openai")
	setupToolProbeBudget(t)
	require.NoError(t, model.SaveToolProbeSettings(model.ToolProbeSettings{Enabled: true}))
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false

	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		req := gjson.ParseBytes(data)
		assert.NotContains(t, req.Raw, "verify_tool")
		stream := strings.HasSuffix(r.URL.Path, ":streamGenerateContent")
		turn := requests.Add(1)
		assert.Equal(t, turn%2 == 1, stream)
		if turn <= 2 {
			assert.Equal(t, "ANY", req.Get("toolConfig.functionCallingConfig.mode").Str)
			assert.Equal(t, "weather", req.Get("tools.0.functionDeclarations.0.name").Str)
			if stream {
				// HTTP 200 with visible thought, then STOP without a call.
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: "+`{"candidates":[{"content":{"parts":[{"text":"thinking","thought":true}]}}]}`+"\n\ndata: "+`{"candidates":[{"finishReason":"STOP"}]}`+"\n\n")
			} else {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, `{"error":{"message":"upstream did not return a valid function call"}}`)
			}
			return
		}
		assert.False(t, req.Get("tools").Exists())
		assert.False(t, req.Get("toolConfig").Exists())
		assert.Contains(t, req.Get("systemInstruction.parts.0.text").Str, "weather")
		if turn == 5 {
			// An upstream gateway can reject a completed prompt attempt too.
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":{"message":"upstream did not return a valid function call (request id: 20261219012345678901234abcdefghABCDEFGH)"}}`)
			return
		}
		const reply = `{"candidates":[{"content":{"role":"model","parts":[{"text":"<tool_calls>[{\"name\":\"weather\",\"arguments\":{\"city\":\"Paris\"}}]</tool_calls>"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":35,"candidatesTokenCount":20,"totalTokenCount":55}}`
		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: "+reply+"\n\n")
		} else {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, reply)
		}
	}))
	defer upstream.Close()
	ch := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeGemini)
	const chat = `{"stream":true,"model":"gpt-4o","messages":[{"role":"user","content":"Paris"}],"tools":[{"type":"function","function":{"name":"weather"}}],"tool_choice":{"type":"function","function":{"name":"weather"}}}`
	const gemini = `{"contents":[{"role":"user","parts":[{"text":"Paris"}]}],"tools":[{"functionDeclarations":[{"name":"weather","parameters":{"type":"OBJECT"}}]}],"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["weather"]}}}`
	for turn := 1; turn <= 5; turn++ {
		path, body, format := "/v1/chat/completions", chat, types.RelayFormatOpenAI
		if turn%2 == 0 {
			path, body, format = "/v1beta/models/gpt-4o:generateContent", gemini, types.RelayFormatGemini
		}
		rec, _ := runProtocolConversionRelay(t, user, token, ch, path, body, format)
		waitCancellationHostWork(t)
		require.EqualValues(t, turn, requests.Load(), "no charged probes or generated-request retries")
		if turn <= 2 || turn == 5 {
			if turn == 1 {
				assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				assert.NotContains(t, rec.Body.String(), "[DONE]")
			} else {
				assert.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
			}
			assert.Contains(t, rec.Body.String(), "upstream did not return a valid function call")
			if turn <= 2 {
				assertRecoveryNoWalletDebit(t, db, user, token)
			}
			continue
		}
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"name":"weather"`)
		assert.Contains(t, rec.Body.String(), `"id":"call_lh_`)
		assert.Contains(t, rec.Body.String(), "Paris")
	}
	rows, err := model.ListChannelToolStrategies(t.Context(), ch.Id)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.NotEqual(t, rows[0].Stream, rows[1].Stream)
	for _, row := range rows {
		assert.Equal(t, "gemini", row.UpstreamProtocol)
		assert.Equal(t, "prompt", row.ForcedTrialStrategy)
		assert.Greater(t, row.ForcedTrialUntil, time.Now().Unix())
		assert.Equal(t, 1, row.Failures)
		assert.Zero(t, row.DegradedAt)
	}
	var count int64
	require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&count).Error)
	assert.EqualValues(t, 2, count)
}

func TestForcedTrialDoesNotChangeAutomaticOrStrictCalls(t *testing.T) {
	db, user, token, _ := cancellationHostFixture(t, "openai")
	setupToolProbeBudget(t)
	require.NoError(t, model.SaveToolProbeSettings(model.ToolProbeSettings{Enabled: true}))
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	var actual atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "weather", gjson.GetBytes(raw, "tools.0.function.name").Str)
		if actual.Add(1) == 3 {
			assert.True(t, gjson.GetBytes(raw, "tools.0.function.strict").Bool())
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"native-id","type":"function","function":{"name":"weather","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":35,"completion_tokens":20,"total_tokens":55}}`)
			return
		}
		mock := toolCompatibilityUpstream{t: t}
		mock.reply(w, "real", "ordinary response")
	}))
	defer upstream.Close()
	ch := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeOpenAI)
	ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
	require.NoError(t, db.Save(&ch).Error)
	required := strings.Replace(compatibilityBody, `"auto"`, `"required"`, 1)
	strict := strings.Replace(required, `"parameters"`, `"strict":true,"parameters"`, 1)
	for i, body := range []string{required, compatibilityBody, strict} {
		rec, _ := runProtocolConversionRelay(t, user, token, ch, "/v1/chat/completions", body, types.RelayFormatOpenAI)
		waitCancellationHostWork(t)
		require.EqualValues(t, i+1, actual.Load())
		rows, err := model.ListChannelToolStrategies(t.Context(), ch.Id)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		if i == 0 {
			assert.Equal(t, http.StatusBadGateway, rec.Code)
		} else {
			assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		}
		if i == 2 {
			assert.Contains(t, rec.Body.String(), "native-id")
			assert.Zero(t, rows[0].Failures)
			assert.Empty(t, rows[0].ForcedTrialStrategy)
		} else {
			assert.Equal(t, "prompt", rows[0].ForcedTrialStrategy)
		}
	}
}

func TestRelayToolDynamicHeadersStillEnforceAllowedCalls(t *testing.T) {
	db, user, token, _ := cancellationHostFixture(t, "openai")
	setupToolProbeBudget(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "Bearer alternate", r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"unauthorized","type":"function","function":{"name":"erase","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":35,"completion_tokens":20,"total_tokens":55}}`)
	}))
	defer upstream.Close()
	ch := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeOpenAI)
	ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
	override := `{"operations":[{"mode":"set_header","path":"Authorization","value":"Bearer alternate"}]}`
	ch.ParamOverride = &override
	require.NoError(t, db.Save(&ch).Error)
	rec, _ := runProtocolConversionRelay(t, user, token, ch, "/v1/chat/completions", compatibilityBody, types.RelayFormatOpenAI)
	waitCancellationHostWork(t)
	assert.Equal(t, http.StatusBadGateway, rec.Code)
	assert.NotContains(t, rec.Body.String(), "unauthorized")
	assert.EqualValues(t, 1, calls.Load())
	assertRecoveryNoWalletDebit(t, db, user, token)
	rows, err := model.ListChannelToolStrategies(t.Context(), ch.Id)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestRelayToolHTTPFailureAfterGenerationNeverReplays(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		reason string
	}{
		{"200 conflicting error and completion", 200, `{"choices":[{"message":{"content":"private-id"}}],"error":{"message":"provider failed after generation","code":502},"usage":{"completion_tokens":4}}`, ""},
		{"200 truncated", 200, `{"choices":[{"message":{"content":"private-id`, ""},
		{"400 after tool output", 400, `{"choices":[{"message":{"tool_calls":[{"id":"private-id"}]}}],"error":{"message":"tools are not supported"}}`, ""},
		{"422 after usage", 422, `{"usage":{"output_tokens":24},"error":{"message":"unsupported tool_choice"}}`, ""},
		{"500 missing mandatory call", 500, `{"error":{"message":"upstream did not return a required function call","code":502}}`, "missing_required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, _ := cancellationHostFixture(t, "openai")
			setupToolProbeBudget(t)
			require.NoError(t, model.SaveToolProbeSettings(model.ToolProbeSettings{Enabled: true}))
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.name == "200 truncated" {
					w.Header().Set("Content-Length", "500")
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer upstream.Close()
			ch := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeOpenAI)
			ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
			require.NoError(t, db.Save(&ch).Error)
			body := strings.Replace(compatibilityBody, `"auto"`, `"required"`, 1)
			rec, _ := runProtocolConversionRelay(t, user, token, ch, "/v1/chat/completions", body, types.RelayFormatOpenAI)
			waitCancellationHostWork(t)
			assert.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
			assert.NotContains(t, rec.Body.String(), "private-id")
			assert.EqualValues(t, 1, calls.Load())
			assertRecoveryNoWalletDebit(t, db, user, token)
			rows, err := model.ListChannelToolStrategies(t.Context(), ch.Id)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Equal(t, tc.reason, rows[0].LastFailure)
		})
	}
}
