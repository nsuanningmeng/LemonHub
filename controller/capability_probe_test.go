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
	for _, tt := range []struct{ kind, contentType, padding string }{
		{"stream", "text/event-stream; charset=utf-8", ""},
		{"oversized", "application/json", strings.Repeat("a", 1<<18)},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tt.contentType)
				fmt.Fprintf(w, `{"choices":[{"message":{"content":"hello"},"finish_reason":"stop"}],"padding":"%s"}`, tt.padding)
			}))
			defer server.Close()
			ch := &model.Channel{Id: 1, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Key: "test", BaseURL: &server.URL}
			p := model.ChannelCapability{ChannelID: 1, Model: "gpt-4o", Protocol: "chat"}
			sample, err := prepareCapabilitySample(t.Context(), ch, p, 512)
			require.NoError(t, err)
			assert.Equal(t, "error", sample.Run().Status)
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
		result := markers.evaluate(protocol, []byte(response))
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
		result := markers.evaluate(tt.protocol, []byte(tt.response))
		assert.Equal(t, capabilitySampleResult{Status: "error"}, result, tt.response)
	}
}

func TestCapabilitySamplePassThroughAndContextError(t *testing.T) {
	for _, tt := range []struct {
		status        int
		message, want string
	}{
		{http.StatusBadRequest, "context_length_exceeded", "overflow"},
		{http.StatusTooManyRequests, "context_length_exceeded", "error"},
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
