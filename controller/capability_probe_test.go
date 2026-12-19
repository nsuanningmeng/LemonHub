package controller

import (
	"context"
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
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCapabilitySampleWireAndSingleDispatch(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	saved := *settings
	t.Cleanup(func() { *settings = saved })
	settings.PassThroughRequestEnabled = false

	for _, tt := range []struct {
		protocol                                     string
		channelType                                  int
		model, path, capField, systemField, response string
		upgrade                                      bool
	}{
		{"chat", constant.ChannelTypeOpenAI, "gpt-5", "/v1/chat/completions", "max_completion_tokens", "messages.0.content", `{"choices":[{"message":{"content":"%s"},"finish_reason":"stop"}],"usage":{"prompt_tokens":497,"completion_tokens":13}}`, false},
		{"chat", constant.ChannelTypeOpenAI, "gpt-4o", "/v1/responses", "max_output_tokens", "instructions", `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"%s"}]}],"usage":{"input_tokens":497,"total_tokens":510}}`, true},
		{"responses", constant.ChannelTypeOpenAI, "gpt-4o", "/v1/responses", "max_output_tokens", "instructions", `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"%s"}]}],"usage":{"input_tokens":497,"total_tokens":510}}`, false},
		{"claude", constant.ChannelTypeAnthropic, "claude-test", "/v1/messages", "max_tokens", "system", `{"stop_reason":"end_turn","content":[{"type":"text","text":"%s"}],"usage":{"input_tokens":97,"cache_creation_input_tokens":100,"cache_read_input_tokens":300,"output_tokens":13}}`, false},
		{"claude", constant.ChannelTypeSiliconFlow, "claude-test", "/v1/chat/completions", "max_tokens", "messages.0.content", `{"choices":[{"message":{"content":"%s"},"finish_reason":"stop"}],"usage":{"prompt_tokens":497,"completion_tokens":13}}`, false},
		{"gemini", constant.ChannelTypeGemini, "gemini-test", ":generateContent", "generationConfig.maxOutputTokens", "systemInstruction.parts.0.text", `{"candidates":[{"content":{"parts":[{"text":"%s"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":497,"candidatesTokenCount":13,"totalTokenCount":510}}`, false},
	} {
		t.Run(tt.protocol+tt.path, func(t *testing.T) {
			settings.ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{Enabled: tt.upgrade, AllChannels: true, ModelPatterns: []string{"^alias$"}}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				assert.True(t, strings.HasSuffix(r.URL.Path, tt.path), r.URL.Path)
				data, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				wire := gjson.ParseBytes(data)
				assert.EqualValues(t, 128, wire.Get(tt.capField).Int())
				assert.Contains(t, wire.Get(tt.systemField).String(), "PREFIX=")
				if tt.protocol != "responses" {
					assert.Contains(t, wire.Get(tt.systemField).String(), "channel rule")
				}
				if tt.channelType == constant.ChannelTypeOpenAI {
					assert.Equal(t, tt.model, wire.Get("model").String())
					assert.Equal(t, "Bearer selected", r.Header.Get("Authorization"))
				}
				var answer []string
				for _, name := range []string{"PREFIX", "HEAD", "MIDDLE", "TAIL"} {
					token := regexp.MustCompile(name + "=([0-9A-F]{12})").FindSubmatch(data)
					if !assert.Len(t, token, 2) {
						return
					}
					answer = append(answer, string(token[1]))
				}
				fmt.Fprintf(w, tt.response, strings.Join(answer, " "))
			}))
			defer server.Close()
			ch := &model.Channel{Id: 11, Status: common.ChannelStatusEnabled, Type: tt.channelType, Key: "other\nselected",
				ChannelInfo:  model.ChannelInfo{IsMultiKey: true, MultiKeyMode: constant.MultiKeyModePolling},
				ModelMapping: common.GetPointer(fmt.Sprintf(`{"alias":"%s"}`, tt.model)),
				Setting:      common.GetPointer(`{"system_prompt":"channel rule","system_prompt_override":true}`), BaseURL: &server.URL}
			p := model.ChannelCapability{ChannelID: 11, Model: "alias", UpstreamModel: tt.model, Protocol: tt.protocol, KeyFingerprint: service.CapabilityKeyFingerprint("selected")}
			sample, err := prepareCapabilitySample(context.Background(), ch, p, 512)
			require.NoError(t, err)
			assert.Zero(t, requests.Load(), "preparation cannot contact a provider before a budget reservation")
			wantProtocol := tt.protocol
			if tt.upgrade {
				wantProtocol = "responses"
			} else if tt.channelType == constant.ChannelTypeSiliconFlow {
				wantProtocol = "chat"
			}
			assert.Equal(t, wantProtocol, sample.Protocol)
			assert.Equal(t, p.KeyFingerprint, sample.KeyFingerprint)
			assert.GreaterOrEqual(t, sample.ReservedTokens, 512+128)
			assert.Zero(t, ch.ChannelInfo.MultiKeyPollingIndex)
			result := sample.Run()
			assert.Equal(t, capabilitySampleResult{Status: "ok", Tokens: 510, InputTokens: 497, Instruction: true, Head: true, Middle: true, Tail: true}, result)
			assert.Equal(t, result, sample.Run())
			assert.EqualValues(t, 1, requests.Load())
		})
	}
}

func TestCapabilitySampleRejectsUnfundableRequests(t *testing.T) {
	ch := &model.Channel{Id: 11, Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeOpenAI, Key: "test", BaseURL: common.GetPointer("http://127.0.0.1:1")}
	p := model.ChannelCapability{ChannelID: 11, Model: "gpt-4o", Protocol: "chat"}
	for _, override := range []string{
		`{"n":3}`, `{"max_tokens":10000}`, `{"stream":true}`, `{"tools":[{"type":"web_search"}]}`,
		`{"operations":[{"path":"messages.0","mode":"delete"}]}`,
		`{"operations":[{"path":"max_tokens","mode":"delete"}]}`,
		`{"operations":[{"path":"messages.1.content","mode":"append","value":"extra input"}]}`,
		`{"operations":[{"mode":"copy","from":"messages","to":"metadata"}]}`,
	} {
		ch.ParamOverride = &override
		_, err := prepareCapabilitySample(context.Background(), ch, p, 512)
		assert.Error(t, err, override)
	}
	ch.ParamOverride = nil
	ch.ChannelInfo = model.ChannelInfo{IsMultiKey: true, MultiKeyStatusList: map[int]int{0: common.ChannelStatusAutoDisabled}}
	_, err := prepareCapabilitySample(context.Background(), ch, p, 512)
	assert.Error(t, err)
}

func TestCapabilityGeminiProbeLimitsAndUsage(t *testing.T) {
	settings := model_setting.GetGeminiSettings()
	saved := *settings
	global := model_setting.GetGlobalSettings()
	passThrough := global.PassThroughRequestEnabled
	selfUse := operation_setting.SelfUseModeEnabled
	t.Cleanup(func() {
		*settings = saved
		global.PassThroughRequestEnabled = passThrough
		operation_setting.SelfUseModeEnabled = selfUse
	})
	settings.ThinkingAdapterEnabled = true
	settings.VersionSettings = map[string]string{"default": "v1beta"}
	global.PassThroughRequestEnabled = false
	operation_setting.SelfUseModeEnabled = true
	for _, tt := range []struct {
		upstream, endpoint, thinking string
		limit, thoughts              int
	}{
		{"gemini-2.5-flash", "gemini-2.5-flash", `{"thinkingBudget":0}`, 128, 0},
		{"gemini-2.5-pro-thinking-8192", "gemini-2.5-pro", `{"thinkingBudget":128}`, 256, 128},
		{"gemini-3-flash-preview", "gemini-3-flash-preview", `{"thinkingLevel":"minimal"}`, 128, 8},
		{"gemini-3.1-pro-preview", "gemini-3.1-pro-preview", `{"thinkingLevel":"low"}`, 256, 64},
		{"gemini-4-hydrogen", "gemini-4-hydrogen", `{"thinkingLevel":"low"}`, 256, 72},
		{"custom-text", "custom-text", "", 128, 0},
	} {
		t.Run(tt.upstream, func(t *testing.T) {
			var requests atomic.Int32
			codes := regexp.MustCompile(`(?:PREFIX|HEAD|MIDDLE|TAIL)=([0-9A-F]{12})`)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				assert.Equal(t, "/v1beta/models/"+tt.endpoint+":generateContent", r.URL.Path)
				assert.Equal(t, "selected-key", r.Header.Get("x-goog-api-key"))
				data, err := io.ReadAll(r.Body)
				if !assert.NoError(t, err) {
					return
				}
				config := gjson.GetBytes(data, "generationConfig")
				assert.EqualValues(t, tt.limit, config.Get("maxOutputTokens").Int())
				if tt.thinking != "" {
					assert.JSONEq(t, tt.thinking, config.Get("thinkingConfig").Raw)
				} else {
					assert.False(t, config.Get("thinkingConfig").Exists())
				}
				system := gjson.GetBytes(data, "systemInstruction.parts.0.text").String()
				user := gjson.GetBytes(data, "contents.0.parts.0.text").String()
				found := codes.FindAllStringSubmatch(system+user, -1)
				if !assert.Len(t, found, 4) {
					return
				}
				input := 512
				if len(data) > 8192 {
					input = 8192
				}
				fmt.Fprintf(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"%s %s %s %s","thoughtSignature":"sig"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":%d,"candidatesTokenCount":36,"thoughtsTokenCount":%d}}`, found[0][1], found[1][1], found[2][1], found[3][1], input, tt.thoughts)
			}))
			defer server.Close()
			ch := &model.Channel{Id: 7, Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeGemini, Key: "selected-key", BaseURL: &server.URL,
				ModelMapping: common.GetPointer(fmt.Sprintf(`{"alias":"%s"}`, tt.upstream))}
			p := model.ChannelCapability{ChannelID: 7, Model: "alias", UpstreamModel: tt.upstream, Protocol: "gemini"}
			for i, target := range []int{512, 8192} {
				sample, err := prepareCapabilitySample(t.Context(), ch, p, target)
				require.NoError(t, err)
				assert.EqualValues(t, i, requests.Load())
				assert.Equal(t, tt.endpoint, sample.UpstreamModel)
				assert.Equal(t, target+target/4+tt.limit, sample.ReservedTokens)
				assert.Equal(t, capabilitySampleResult{Status: "ok", InputTokens: target, Tokens: target + 36 + tt.thoughts, Instruction: true, Head: true, Middle: true, Tail: true}, sample.Run())
			}
			assert.EqualValues(t, 2, requests.Load())
		})
	}
}

func TestCapabilityGeminiRejectsNonTextAndUnsafeOverrides(t *testing.T) {
	ch := &model.Channel{Id: 1, Type: constant.ChannelTypeGemini, Key: "test", Status: common.ChannelStatusEnabled, BaseURL: common.GetPointer("http://127.0.0.1:1")}
	for _, name := range []string{"gemini-2.5-flash-image", "gemini-3-pro-image-preview", "gemini-2.5-pro-preview-tts", "gemini-2.5-flash-native-audio-latest", "veo-3.1-generate-preview", "nano-banana-pro-preview", "deep-research-pro-preview-12-2025"} {
		ch.ModelMapping = common.GetPointer(fmt.Sprintf(`{"alias":"%s"}`, name))
		p := model.ChannelCapability{ChannelID: 1, Protocol: "gemini", Model: "alias", UpstreamModel: name}
		_, err := prepareCapabilitySample(t.Context(), ch, p, 512)
		assert.Error(t, err, name)
	}
	ch.ModelMapping = nil
	p := model.ChannelCapability{ChannelID: 1, Protocol: "gemini", Model: "gemini-2.5-pro", UpstreamModel: "gemini-2.5-pro"}
	for _, override := range []string{
		`{"generationConfig":{"maxOutputTokens":4096}}`,
		`{"generationConfig":{"maxOutputTokens":256,"thinkingConfig":{"thinkingBudget":8192}}}`,
		`{"generationConfig":{"maxOutputTokens":256,"candidateCount":2,"thinkingConfig":{"thinkingBudget":128}}}`,
		`{"generationConfig":{"maxOutputTokens":256,"thinkingConfig":{"thinkingBudget":-1}}}`,
		`{"generationConfig":{"maxOutputTokens":256,"thinkingConfig":{"thinkingLevel":"high"}}}`,
	} {
		ch.ParamOverride = &override
		_, err := prepareCapabilitySample(t.Context(), ch, p, 512)
		assert.Error(t, err, override)
	}
}

func TestCapabilitySampleBypassCannotEnableUnsafeDispatch(t *testing.T) {
	// A pass-through body has a valid max_tokens even on channels that
	// discard it, create additional jobs, or override the cap through a URL.
	p := model.ChannelCapability{ChannelID: 1, Model: "gpt-4o", Protocol: "chat"}
	for _, tt := range []struct {
		kind     int
		base     string
		settings string
	}{
		{constant.ChannelTypeCoze, "http://127.0.0.1:1", ""},
		{constant.ChannelTypeCodex, "http://127.0.0.1:1", ""},
		{-1, "", ""},
		{constant.ChannelTypeCustom, "http://127.0.0.1:1/v1/responses", ""},
		{constant.ChannelTypeCustom, "http://127.0.0.1:1/v1/chat/completions?max_tokens=9999", ""},
		{constant.ChannelTypeAdvancedCustom, "http://127.0.0.1:1", `{"advanced_custom":{"advanced_routes":[{"incoming_path":"/v1/chat/completions","upstream_path":"/v1/images/generations"}]}}`},
	} {
		ch := &model.Channel{Id: 1, Type: tt.kind, Key: "test", Status: common.ChannelStatusEnabled, BaseURL: &tt.base,
			Setting: common.GetPointer(`{"pass_through_body_enabled":true}`), OtherSettings: tt.settings}
		_, err := prepareCapabilitySample(context.Background(), ch, p, 512)
		assert.Error(t, err)
	}
	ch := &model.Channel{Id: 1, Type: constant.ChannelTypeGemini, Key: "test", Status: common.ChannelStatusEnabled, BaseURL: common.GetPointer("http://127.0.0.1:1")}
	p.Model, p.Protocol = "gemini-embedding-001", "gemini"
	_, err := prepareCapabilitySample(t.Context(), ch, p, 512)
	assert.Error(t, err, "a text-shaped request must never dispatch to embedContent")
	ch.Type = constant.ChannelTypeSiliconFlow
	ch.Setting = common.GetPointer(`{"pass_through_body_enabled":true}`)
	p.Model = "text-model"
	_, err = prepareCapabilitySample(t.Context(), ch, p, 512)
	assert.Error(t, err, "a Gemini generationConfig cannot bound a Chat Completions dispatch")
}

func TestCapabilitySampleRejectsGeminiEndpointOverrides(t *testing.T) {
	settings := model_setting.GetGeminiSettings()
	versions := settings.VersionSettings
	t.Cleanup(func() { settings.VersionSettings = versions })
	settings.VersionSettings = map[string]string{"default": "v1beta/models/text:generateContent?maxOutputTokens=9999&path="}
	ch := &model.Channel{Id: 1, Type: constant.ChannelTypeGemini, Status: common.ChannelStatusEnabled, Key: "test", BaseURL: common.GetPointer("http://127.0.0.1:1")}
	p := model.ChannelCapability{ChannelID: 1, Protocol: "gemini", Model: "text-model"}
	_, err := prepareCapabilitySample(t.Context(), ch, p, 512)
	assert.Error(t, err, "a version setting cannot override the synthetic cap in the final URL")

	settings.VersionSettings = map[string]string{"default": "v1beta"}
	ch.Type = constant.ChannelTypeAdvancedCustom
	ch.Setting = common.GetPointer(`{"pass_through_body_enabled":true}`)
	ch.OtherSettings = `{"advanced_custom":{"advanced_routes":[{"incoming_path":"/v1beta/models/{model}:generateContent","upstream_path":"/v1beta/models/gemini-2.5-flash-image:generateContent"}]}}`
	_, err = prepareCapabilitySample(t.Context(), ch, p, 512)
	assert.Error(t, err, "a custom route to an image endpoint cannot be treated as a text model")
}

func TestCapabilitySampleReservesPromptAdditionsAndRejectsOversize(t *testing.T) {
	ch := &model.Channel{Id: 1, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Key: "test", BaseURL: common.GetPointer("http://127.0.0.1:1"),
		ParamOverride: common.GetPointer(`{"operations":[{"mode":"set","path":"temperature","value":0}]}`)}
	p := model.ChannelCapability{ChannelID: 1, Model: "gpt-4o", Protocol: "chat"}
	prompt := strings.Repeat("a", 4096)
	ch.Setting = common.GetPointer(fmt.Sprintf(`{"system_prompt":"%s","system_prompt_override":true}`, prompt))
	sample, err := prepareCapabilitySample(t.Context(), ch, p, 512)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, sample.ReservedTokens, 512+128+len(prompt), "reserve channel additions before dispatch")
	ch.Setting = common.GetPointer(fmt.Sprintf(`{"system_prompt":"%s","system_prompt_override":true}`, strings.Repeat("b", 1<<17)))
	_, err = prepareCapabilitySample(t.Context(), ch, p, 512)
	assert.Error(t, err)
	ch.Setting = nil
	ch.Key = strings.Repeat("K", 1024)
	ch.HeaderOverride = common.GetPointer(fmt.Sprintf(`{"X-Api-Key":"%s"}`, strings.Repeat("{api_key}", 128)))
	_, err = prepareCapabilitySample(t.Context(), ch, p, 512)
	assert.Error(t, err, "credential expansion must also be bounded before dispatch")
}

func TestCapabilitySampleHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.(http.Flusher).Flush()
		cancel()
		<-r.Context().Done()
	}))
	defer server.Close()
	ch := &model.Channel{Id: 1, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Key: "test", BaseURL: &server.URL}
	p := model.ChannelCapability{ChannelID: 1, Model: "gpt-4o", Protocol: "chat"}
	first, err := prepareCapabilitySample(ctx, ch, p, 512)
	require.NoError(t, err)
	second, err := prepareCapabilitySample(ctx, ch, p, 1024)
	require.NoError(t, err)
	assert.Equal(t, "error", first.Run().Status)
	assert.Equal(t, "error", second.Run().Status)
	assert.EqualValues(t, 1, requests.Load(), "cancellation stops the active read and prevents the next dispatch")
}

func TestCapabilitySampleRejectsUnexpectedResponse(t *testing.T) {
	for _, tt := range []struct{ kind, contentType, length, body, want string }{
		{"stream", "text/event-stream; charset=utf-8", "", `{"choices":[{"message":{"content":"hello"},"finish_reason":"stop"}]}`, "error"},
		{"oversized", "application/json", "", `{"padding":"` + strings.Repeat("a", 1<<18) + `"}`, "error"},
		{"oversized whitespace", "application/json", "", strings.Repeat(" ", 1<<18), "error"},
		{"empty", "application/json", "", " ", "upstream_error"},
		{"unexpected EOF", "application/json", "100", `{"choices":[`, "upstream_error"},
		{"error envelope", "application/json", "", `{"error":{"message":"unsupported parameter"}}`, "error"},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tt.contentType)
				if tt.length != "" {
					w.Header().Set("Content-Length", tt.length)
				}
				w.(http.Flusher).Flush()
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()
			ch := &model.Channel{Id: 1, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Key: "test", BaseURL: &server.URL}
			p := model.ChannelCapability{ChannelID: 1, Model: "gpt-4o", Protocol: "chat"}
			sample, err := prepareCapabilitySample(t.Context(), ch, p, 512)
			require.NoError(t, err)
			assert.Equal(t, tt.want, sample.Run().Status)
		})
	}
}

func TestCapabilitySampleIgnoresNonAnswerMarkers(t *testing.T) {
	markers := capabilityMarkers{prefix: "SECRET", head: "HEAD", middle: "MIDDLE", tail: "TAIL"}
	for protocol, response := range map[string]string{
		"chat":      `{"choices":[{"message":{"content":"HEAD TAIL","reasoning_content":"SECRET MIDDLE"},"finish_reason":"stop"}]}`,
		"claude":    `{"content":[{"type":"thinking","thinking":"SECRET MIDDLE"},{"type":"text","text":"HEAD TAIL"}],"stop_reason":"end_turn"}`,
		"gemini":    `{"candidates":[{"content":{"parts":[{"thought":true,"text":"SECRET MIDDLE"},{"text":"HEAD TAIL"}]},"finishReason":"STOP"}]}`,
		"responses": `{"status":"completed","output":[{"type":"reasoning","content":"SECRET MIDDLE"},{"type":"message","content":[{"type":"output_text","text":"HEAD TAIL"}]}]}`,
	} {
		result := markers.evaluate(protocol, []byte(response), 128)
		assert.Equal(t, capabilitySampleResult{Status: "ok", Head: true, Tail: true}, result, protocol)
	}
	for _, tt := range []struct{ protocol, response string }{
		{"chat", `{"choices":[{"message":{"content":"HEAD"},"finish_reason":"length"}]}`},
		{"chat", `{"choices":[{"message":{"content":"SECRET HEAD MIDDLE TAIL"}}]}`},
		{"chat", `{"choices":[{"message":{"content":"failure"},"finish_reason":"length"}],"usage":{"total_tokens":300}}`},
		{"chat", `{"choices":[{"message":{"content":"SECRET HEAD MIDDLE TAIL","role":"user"},"finish_reason":"stop"}]}`},
		{"chat", `{"choices":[{"message":{"content":"SECRET HEAD MIDDLE TAIL"},"finish_reason":"stop"},{}]}`},
		{"claude", `{"content":[{"type":"text","text":"SECRET HEAD"}],"stop_reason":"refusal"}`},
		{"responses", `{"output":[{"type":"message","content":[{"type":"output_text","text":"HEAD TAIL"}]}]}`},
		{"gemini", `{"candidates":[{"content":{"parts":[{"text":"SECRET HEAD MIDDLE TAIL"}]}}]}`},
		{"chat", `{"error":{"message":"SECRET HEAD"}}`},
		{"chat", "not-json"},
	} {
		result := markers.evaluate(tt.protocol, []byte(tt.response), 128)
		assert.Equal(t, "error", result.Status, tt.response)
		assert.False(t, result.Instruction || result.Head || result.Middle || result.Tail, tt.response)
	}
}

func TestCapabilitySamplePassThroughAndContextError(t *testing.T) {
	for _, tt := range []struct {
		status        int
		message, want string
	}{
		{http.StatusBadRequest, "context_length_exceeded", "overflow"},
		{http.StatusTooManyRequests, "context_length_exceeded", "rate_limited"},
		{http.StatusBadRequest, "max_tokens must be positive", "error"},
	} {
		t.Run(tt.want, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.NotContains(t, string(raw), "injected")
				assert.Contains(t, string(raw), "PREFIX=")
				assert.EqualValues(t, 128, gjson.GetBytes(raw, "max_tokens").Int())
				w.WriteHeader(tt.status)
				fmt.Fprintf(w, `{"error":{"message":"%s"}}`, tt.message)
			}))
			defer server.Close()
			ch := &model.Channel{Id: 1, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Key: "test", BaseURL: &server.URL,
				Setting: common.GetPointer(`{"pass_through_body_enabled":true,"system_prompt_override":true,"system_prompt":"injected"}`)}
			profile := model.ChannelCapability{ChannelID: 1, Model: "gpt-4o", Protocol: "chat"}
			sample, err := prepareCapabilitySample(context.Background(), ch, profile, 1024)
			require.NoError(t, err)
			assert.Equal(t, tt.want, sample.Run().Status)
		})
	}
}

func TestCapabilitySampleIgnoresContradictoryTotals(t *testing.T) {
	markers := capabilityMarkers{prefix: "SECRET", head: "HEAD", middle: "MIDDLE", tail: "TAIL"}
	result := markers.evaluate("chat", []byte(`{"choices":[{"message":{"content":"SECRET HEAD MIDDLE TAIL"},"finish_reason":"stop"}],"usage":{"prompt_tokens":512,"total_tokens":300}}`), 128)
	assert.Equal(t, 512, result.InputTokens)
	assert.Zero(t, result.Tokens, "a total below the input cannot release the unused probe reservation")
}

func TestCapabilitySampleRejectsImpossibleUsage(t *testing.T) {
	markers := capabilityMarkers{prefix: "SECRET", head: "HEAD", middle: "MIDDLE", tail: "TAIL"}
	for _, usage := range []string{
		`{"input_tokens":512,"total_tokens":99000000}`,
		`{"input_tokens":1500000,"cache_read_input_tokens":1500000,"output_tokens":24}`,
		`{"input_tokens":18446744073709551615,"output_tokens":24}`,
	} {
		data := fmt.Sprintf(`{"content":[{"type":"text","text":"SECRET HEAD MIDDLE TAIL"}],"stop_reason":"end_turn","usage":%s}`, usage)
		assert.Equal(t, capabilitySampleResult{Status: "error"}, markers.evaluate("claude", []byte(data), 128))
	}
}

func TestCapabilitySamplePreservesThrottleWithBrokenResponseBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, "request throttled")
	}))
	defer server.Close()
	ch := &model.Channel{Id: 1, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Key: "test", BaseURL: &server.URL}
	p := model.ChannelCapability{ChannelID: 1, Model: "gpt-4o", Protocol: "chat"}
	sample, err := prepareCapabilitySample(t.Context(), ch, p, 512)
	require.NoError(t, err)
	assert.Equal(t, "rate_limited", sample.Run().Status)
}

func TestCapabilitySampleClassifiesProviderFailures(t *testing.T) {
	for _, tt := range []struct {
		name       string
		status     int
		body, want string
	}{
		{"explicit endpoint", 400, `{"error":{"code":"unsupported_endpoint","message":"The /v1/responses endpoint is not supported."}}`, "protocol_unsupported"},
		{"explicit protocol", 422, `{"code":"protocol_not_supported","message":"Unsupported protocol"}`, "protocol_unsupported"},
		{"route missing", 404, `{"error":{"type":"invalid_request_error","message":"Invalid URL (POST /v1/responses)"}}`, "protocol_unsupported"},
		{"other route", 404, `{"error":{"type":"invalid_request_error","message":"Invalid URL (POST /v1/messages)"}}`, "error"},
		{"wrong method", 405, `{"error":{"message":"Method not allowed"}}`, "error"},
		{"ordinary missing", 404, `{"error":{"code":"not_found","message":"Not Found"}}`, "error"},
		{"plain text", 404, "Unsupported endpoint: /v1/responses", "error"},
		{"missing code", 400, `{"error":{"message":"Unsupported protocol"}}`, "error"},
		{"missing message", 400, `{"error":{"code":"unsupported_protocol"}}`, "error"},
		{"invalid body", 400, `{"error":{"code":"unsupported_protocol","message":"Unsupported protocol"}}x`, "error"},
		{"unsupported parameter", 400, `{"error":{"type":"invalid_request_error","code":"unsupported_parameter","param":"temperature","message":"temperature is not supported on the /v1/responses endpoint"}}`, "error"},
		{"restricted key", 400, `{"error":{"code":"unsupported_endpoint","message":"This endpoint is not supported for this API key"}}`, "error"},
		{"model missing", 404, `{"error":{"code":"model_not_found","message":"The model does not exist or you do not have access to it."}}`, "model_unavailable"},
		{"gemini model", 404, `{"error":{"code":404,"status":"NOT_FOUND","message":"models/fake is not found for API version v1beta, or is not supported for generateContent."}}`, "model_unavailable"},
		{"bad credentials", 401, "Unauthorized", "auth_error"},
		{"denied endpoint", 403, `{"error":{"code":"unsupported_endpoint","message":"Unsupported endpoint"}}`, "auth_error"},
		{"timeout", 408, "Request Timeout", "timeout"},
		{"gateway timeout", 504, "Gateway Timeout", "timeout"},
		{"upstream", 503, `{"error":{"code":"unsupported_endpoint","message":"Unsupported endpoint"}}`, "upstream_error"},
		{"throttle above context", 400, `{"error":{"code":"rate_limit_exceeded","message":"Input tokens exceed the current quota"}}`, "rate_limited"},
		{"model access above context", 400, `{"error":{"code":"permission_denied","message":"Insufficient permission for maximum context length"}}`, "auth_error"},
		{"unrelated metadata", 400, `{"error":{"message":"invalid parameter","details":{"example":"context_length_exceeded"}}}`, "error"},
		{"structured overflow code", 400, `{"error":{"code":"context_length_exceeded","message":"Too long"}}`, "overflow"},
		{"request parameter cap", 400, `{"error":{"type":"invalid_request_error","param":"max_output_tokens","message":"max_output_tokens exceeds the maximum context length"}}`, "error"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()
			ch := &model.Channel{Id: 1, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Key: "test", BaseURL: &server.URL}
			p := model.ChannelCapability{ChannelID: 1, Model: "gpt-4o", Protocol: "responses"}
			sample, err := prepareCapabilitySample(t.Context(), ch, p, 512)
			require.NoError(t, err)
			assert.Zero(t, requests.Load())
			result := sample.Run()
			assert.Equal(t, capabilitySampleResult{Status: tt.want}, result)
			assert.Equal(t, result, sample.Run())
			assert.EqualValues(t, 1, requests.Load())
		})
	}
}
