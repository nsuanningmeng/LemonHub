package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayNativeToolCompatibility(t *testing.T) {
	operation_setting.SetToolPriceForTest("weather:gpt-4o*", 1)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("weather:gpt-4o*") })
	enum := regexp.MustCompile(`"enum":\["([a-f0-9]+)"\]`)
	for _, tc := range []struct {
		format               types.RelayFormat
		kind                 int
		path, request, reply string
		system, call, answer string
		history, textPath    string
	}{
		{
			format: types.RelayFormatGemini, kind: constant.ChannelTypeGemini,
			path:    "/v1beta/models/gpt-4o:generateContent",
			request: `{"contents":[{"role":"user","parts":[{"text":"Private question about Paris"}]}],"tools":[{"functionDeclarations":[{"name":"weather","parameters":{"type":"OBJECT","properties":{"city":{"type":"STRING"}}}}]}]}`,
			reply:   `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":%s}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":35,"candidatesTokenCount":20,"totalTokenCount":55}}`,
			system:  "systemInstruction.parts.0.text", call: "candidates.0.content.parts.0.functionCall", answer: "candidates.0.content.parts.0.text",
			history: "contents", textPath: "parts.0.text",
		},
		{
			format: types.RelayFormatClaude, kind: constant.ChannelTypeAnthropic,
			path:    "/v1/messages",
			request: `{"model":"gpt-4o","max_tokens":128,"messages":[{"role":"user","content":"Private question about Paris"}],"tools":[{"name":"weather","input_schema":{"type":"object","properties":{"city":{"type":"string"}}}}]}`,
			reply:   `{"id":"msg_1","type":"message","role":"assistant","model":"gpt-4o","content":[{"type":"text","text":%s}],"stop_reason":"end_turn","usage":{"input_tokens":35,"output_tokens":20}}`,
			system:  "system", call: "content.0", answer: "content.0.text",
			history: "messages", textPath: "content.0.text",
		},
		{
			format: types.RelayFormatOpenAIResponses, kind: constant.ChannelTypeOpenAI,
			path:    "/v1/responses",
			request: `{"model":"gpt-4o","input":[{"role":"user","content":"Private question about Paris"}],"tools":[{"type":"function","name":"weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}]}`,
			reply:   `{"id":"resp_1","object":"response","model":"gpt-4o","status":"completed","output":[{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":%s}]}],"usage":{"input_tokens":35,"output_tokens":20,"total_tokens":55}}`,
			system:  "instructions", call: "output.0", answer: "output.0.content.0.text",
			history: "input", textPath: "content",
		},
	} {
		t.Run(string(tc.format), func(t *testing.T) {
			db, user, token, _ := cancellationHostFixture(t, "openai")
			require.NoError(t, db.AutoMigrate(&model.ToolCompatibility{}))
			model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, tc.path, r.URL.Path)
				data, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				req := gjson.ParseBytes(data)
				system := req.Get(tc.system).Str
				turn := calls.Add(1)
				if turn <= 2 {
					assert.NotContains(t, req.Raw, "Private question")
					assert.NotContains(t, req.Raw, "weather")
				} else {
					assert.Contains(t, req.Raw, "Private question")
					assert.Contains(t, system, "weather")
					assert.NotContains(t, req.Raw, "verify_tool")
				}
				if turn != 1 {
					assert.False(t, req.Get("tools").Exists())
				}
				var text string
				switch turn {
				case 1:
					assert.Contains(t, req.Get("tools").Raw, "verify_tool")
					text = "No function was called."
				case 2:
					assert.Contains(t, system, "verify_tool")
					match := enum.FindStringSubmatch(system)
					if !assert.Len(t, match, 2) {
						return
					}
					text = fmt.Sprintf(`<tool_calls>[{"name":"verify_tool","arguments":{"key":"%s"}}]</tool_calls>`, match[1])
				case 3:
					text = "<tool_calls>[" + compatibilityTextCall + "]</tool_calls>"
				case 4:
					history := req.Get(tc.history)
					previous := history.Get("1." + tc.textPath).Str
					assert.Contains(t, previous, "weather")
					assert.Contains(t, previous, "Paris")
					assert.Equal(t, "user", history.Get("2.role").Str)
					assert.Contains(t, history.Get("2."+tc.textPath).Str, "Sunny")
					assert.NotContains(t, system, "Sunny")
					text = "Paris is sunny."
				default:
					t.Errorf("unexpected upstream request %d", turn)
				}
				content, err := common.Marshal(text)
				assert.NoError(t, err)
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, tc.reply, content)
			}))
			t.Cleanup(upstream.Close)
			ch := lifecycleHostChannel(t, db, upstream.URL, tc.kind)
			// Existing Gemini channels with no saved switch use the default.
			if tc.kind != constant.ChannelTypeGemini {
				ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
				require.NoError(t, db.Save(&ch).Error)
			}
			first, _ := runProtocolConversionRelay(t, user, token, ch, tc.path, tc.request, tc.format)
			require.Equal(t, http.StatusOK, first.Code, first.Body.String())
			require.EqualValues(t, 3, calls.Load())
			call := gjson.GetBytes(first.Body.Bytes(), tc.call)
			require.Equal(t, "weather", call.Get("name").Str, first.Body.String())
			assert.NotContains(t, first.Body.String(), "<tool_calls>")
			var history string
			switch tc.format {
			case types.RelayFormatGemini:
				assert.JSONEq(t, `{"city":"Paris"}`, call.Get("args").Raw)
				history = fmt.Sprintf(`%s,{"role":"user","parts":[{"functionResponse":{"name":"weather","response":{"result":"Sunny"}}}]}`, gjson.GetBytes(first.Body.Bytes(), "candidates.0.content").Raw)
			case types.RelayFormatClaude:
				assert.Equal(t, "tool_use", call.Get("type").Str)
				assert.Equal(t, "tool_use", gjson.GetBytes(first.Body.Bytes(), "stop_reason").Str)
				assert.JSONEq(t, `{"city":"Paris"}`, call.Get("input").Raw)
				require.NotEmpty(t, call.Get("id").Str)
				history = fmt.Sprintf(`{"role":"assistant","content":[%s]},{"role":"user","content":[{"type":"tool_result","tool_use_id":%s,"content":"Sunny"}]}`, call.Raw, call.Get("id").Raw)
			case types.RelayFormatOpenAIResponses:
				assert.Equal(t, "function_call", call.Get("type").Str)
				assert.JSONEq(t, `{"city":"Paris"}`, call.Get("arguments").Str)
				require.NotEmpty(t, call.Get("call_id").Str)
				history = fmt.Sprintf(`%s,{"type":"function_call_output","call_id":%s,"output":"Sunny"}`, call.Raw, call.Get("call_id").Raw)
			}
			followup := strings.Replace(tc.request, `],"tools"`, ","+history+`],"tools"`, 1)
			last, _ := runProtocolConversionRelay(t, user, token, ch, tc.path, followup, tc.format)
			require.Equal(t, http.StatusOK, last.Code, last.Body.String())
			assert.Equal(t, "Paris is sunny.", gjson.GetBytes(last.Body.Bytes(), tc.answer).Str)
			assert.EqualValues(t, 4, calls.Load(), "the next turn should reuse the discovered strategy")
			var logs []model.Log
			require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error)
			require.Len(t, logs, 2, "only client requests should be charged")
			assert.JSONEq(t, `[{"name":"weather","count":1,"price":1}]`, gjson.Get(logs[0].Other, "tool_surcharges").Raw)
			assert.False(t, gjson.Get(logs[1].Other, "tool_surcharges").Exists())
			for _, log := range logs {
				assert.Equal(t, 35, log.PromptTokens)
				assert.Equal(t, 20, log.CompletionTokens)
			}
		})
	}
}

func TestGeminiNativeStreamCorrectsRejectedTools(t *testing.T) {
	operation_setting.SetToolPriceForTest("weather:gpt-4o*", 1)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("weather:gpt-4o*") })
	db, user, token, _ := cancellationHostFixture(t, "openai")
	require.NoError(t, db.AutoMigrate(&model.ToolCompatibility{}))
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	var calls atomic.Int32
	nonce := regexp.MustCompile(`"enum":\["([a-f0-9]+)"\]`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "alt=sse", r.URL.RawQuery)
		assert.True(t, strings.HasSuffix(r.URL.Path, ":streamGenerateContent"))
		req := gjson.ParseBytes(raw)
		decl := req.Get("tools.0.functionDeclarations.0")
		system := req.Get("systemInstruction.parts.0.text").Str
		w.Header().Set("Content-Type", "text/event-stream")
		var part string
		switch calls.Add(1) {
		case 1:
			assert.Equal(t, "verify_tool", decl.Get("name").Str)
			key := decl.Get("parameters.properties.key.enum.0").Str
			assert.NotEmpty(t, key)
			part = `{"functionCall":{"name":"verify_tool","args":{"key":"` + key + `"}}}`
		case 2:
			assert.Equal(t, "weather", decl.Get("name").Str)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Function calling is not supported for this model."}}`)
			return
		case 3:
			assert.False(t, decl.Exists())
			assert.NotContains(t, system, "weather")
			match := nonce.FindStringSubmatch(system)
			if !assert.Len(t, match, 2) {
				return
			}
			part = `{"text":"<tool_calls>[{\"name\":\"verify_tool\",\"arguments\":{\"key\":\"` + match[1] + `\"}}]</tool_calls>"}`
		case 4, 5:
			assert.False(t, req.Get("tools").Exists())
			assert.Contains(t, system, "weather")
			_, _ = io.WriteString(w, "data: "+`{"candidates":[{"content":{"role":"model","parts":[{"text":"<tool_ca"}]}}]}`+"\n\n")
			part = `{"text":"lls>[{\"name\":\"weather\",\"arguments\":{\"city\":\"Paris\"}}]</tool_calls>"}`
		default:
			t.Error("unexpected extra attempt")
			return
		}
		_, _ = fmt.Fprintf(w, "data: "+`{"candidates":[{"content":{"role":"model","parts":[%s]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":35,"candidatesTokenCount":20,"totalTokenCount":55}}`+"\n\n", part)
	}))
	t.Cleanup(server.Close)
	ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeGemini)
	for _, want := range []int32{4, 5} {
		rec, _ := runProtocolConversionRelay(t, user, token, ch, "/v1beta/models/gpt-4o:streamGenerateContent?alt=sse&trace=private", `{"contents":[{"role":"user","parts":[{"text":"Paris?"}]}],"tools":[{"functionDeclarations":[{"name":"weather","parameters":{"type":"OBJECT"}}]}]}`, types.RelayFormatGemini)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, want, calls.Load(), rec.Body.String())
		body := rec.Body.String()
		assert.NotContains(t, body, "verify_tool")
		assert.NotContains(t, body, "tool_ca")
		assert.Contains(t, body, `"functionCall"`)
		assert.Contains(t, body, `"id":"call_lh_`)
		assert.Contains(t, body, `"city":"Paris"`)
	}
	var logs []model.Log
	require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
	require.Len(t, logs, 2)
	for _, log := range logs {
		assert.JSONEq(t, `[{"name":"weather","count":1,"price":1}]`, gjson.Get(log.Other, "tool_surcharges").Raw)
	}
}

func TestGeminiToolCompatibilityBypass(t *testing.T) {
	db, user, token, _ := cancellationHostFixture(t, "openai")
	require.NoError(t, db.AutoMigrate(&model.ToolCompatibility{}))
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		calls.Add(1)
		assert.NotContains(t, string(raw), "verify_tool")
		assert.Equal(t, "weather", gjson.GetBytes(raw, "tools.0.functionDeclarations.0.name").Str)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":35,"candidatesTokenCount":20,"totalTokenCount":55}}`)
	}))
	t.Cleanup(server.Close)
	ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeGemini)
	const prefix = `{"contents":[{"role":"user","parts":[{"text":"Paris?"}]}],"tools":[{"functionDeclarations":[{"name":"weather","parameters":{"type":"OBJECT"}}]}`
	for _, tc := range []struct{ name, setting, suffix string }{
		{"explicit opt out", `{"tool_call_compatibility_enabled":false}`, `]}`},
		{"passthrough", `{"pass_through_body_enabled":true}`, `]}`},
		{"hosted search", `{}`, `,{"googleSearch":{}}]}`},
		{"structured response", `{}`, `],"generationConfig":{"responseMimeType":"application/json"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch.Setting = &tc.setting
			require.NoError(t, db.Save(&ch).Error)
			rec, _ := runProtocolConversionRelay(t, user, token, ch, "/v1beta/models/gpt-4o:generateContent", prefix+tc.suffix, types.RelayFormatGemini)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.EqualValues(t, 1, calls.Swap(0))
		})
	}
	var strategies int64
	require.NoError(t, db.Model(&model.ToolCompatibility{}).Count(&strategies).Error)
	assert.Zero(t, strategies)
}

func TestGeminiNativeToolChoiceOnFirstRequest(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		inconclusive, example bool
	}{
		{name: "verified native"},
		{name: "inconclusive probe", inconclusive: true},
		{name: "literal example", example: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, _ := cancellationHostFixture(t, "openai")
			require.NoError(t, db.AutoMigrate(&model.ToolCompatibility{}))
			model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				w.Header().Set("Content-Type", "application/json")
				decl := gjson.GetBytes(raw, "tools.0.functionDeclarations.0")
				part := `{"functionCall":{"name":"erase","args":{}}}`
				if decl.Get("name").Str == "verify_tool" {
					if tc.inconclusive {
						w.WriteHeader(http.StatusTooManyRequests)
						return
					}
					key := decl.Get("parameters.properties.key.enum.0").Str
					assert.NotEmpty(t, key)
					part = `{"functionCall":{"name":"verify_tool","args":{"key":"` + key + `"}}}`
				} else {
					attempts.Add(1)
					if tc.example {
						part = `{"text":"<tool_calls>[{\"name\":\"lookup\",\"arguments\":{}}]</tool_calls>"}`
					}
				}
				_, _ = fmt.Fprintf(w, `{"candidates":[{"content":{"role":"model","parts":[%s]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":35,"candidatesTokenCount":20,"totalTokenCount":55}}`, part)
			}))
			t.Cleanup(server.Close)
			ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeGemini)
			request := `{"contents":[{"role":"user","parts":[{"text":"Paris?"}]}],"tools":[{"functionDeclarations":[{"name":"lookup"},{"name":"erase"}]}]`
			if !tc.example {
				request += `,"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["lookup"]}}`
			}
			rec, _ := runProtocolConversionRelay(t, user, token, ch, "/v1beta/models/gpt-4o:generateContent", request+"}", types.RelayFormatGemini)
			require.EqualValues(t, 1, attempts.Load())
			if tc.example {
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				assert.Equal(t, `<tool_calls>[{"name":"lookup","arguments":{}}]</tool_calls>`, gjson.Get(rec.Body.String(), "candidates.0.content.parts.0.text").Str)
				return
			}
			assert.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
			assert.NotContains(t, rec.Body.String(), "erase")
		})
	}
}
