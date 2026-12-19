package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayToolLearnsFromRealFailuresWithoutReplay(t *testing.T) {
	for _, tc := range []struct {
		name             string
		paid, stream     bool
		strategy, reason string
	}{
		{"native challenge passes but real call ignored", true, false, "prompt", "missing_required"},
		{"HTTP 200 followed by error with no probe budget", false, true, "prompt", "missing_required"},
		{"native returns text instead", false, false, "repair", "text_call"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, _ := cancellationHostFixture(t, "openai")
			setupToolProbeBudget(t)
			if !tc.paid {
				require.NoError(t, model.SaveCapabilitySettings(model.CapabilitySettings{Enabled: true}))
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
				prompt := tc.strategy == "prompt" && turn == 3
				assert.Equal(t, !prompt, req.Get("tools").Exists())
				assert.Contains(t, req.Raw, "weather")
				text := "ignored"
				if tc.strategy == "repair" {
					text = compatibilityTextCall
				}
				if prompt {
					text = "<tool_calls>[" + compatibilityTextCall + "]</tool_calls>"
				}
				if tc.stream && turn < 3 {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: "+`{"error":{"message":"upstream did not return a required function call","code":502}}`+"\n\ndata: [DONE]\n\n")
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
			for turn := 1; turn <= 3; turn++ {
				rec, _ := runProtocolConversionRelay(t, user, token, ch, "/v1/chat/completions", body, types.RelayFormatOpenAI)
				waitCancellationHostWork(t)
				require.EqualValues(t, turn, actual.Load(), "no generated turn should be replayed")
				if turn < 3 {
					assert.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
					assert.NotContains(t, rec.Body.String(), "ignored")
					assert.NotContains(t, rec.Body.String(), "[DONE]")
					assertRecoveryNoWalletDebit(t, db, user, token)
					continue
				}
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				assert.Contains(t, rec.Body.String(), `"name":"weather"`)
				assert.Contains(t, rec.Body.String(), `"id":"call_lh_`)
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
			assert.EqualValues(t, 1, count)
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
