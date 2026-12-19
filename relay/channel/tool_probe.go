package channel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	probeFunction = "verify_tool"
	maxProbeBytes = 256 << 10
)

// A successful probe must return the value from the function schema. The user
// message never contains it, so a provider that silently drops tools cannot
// pass by echoing the prompt. Neither the test nor the relay executes a tool.
type toolProbe struct {
	format  types.RelayFormat
	adaptor Adaptor
	info    *relaycommon.RelayInfo
	url     string
	model   string
	stream  bool
	target  model.ToolCompatibility

	// Refreshes and channel checks can reuse precomputed synthetic headers.
	header http.Header
	host   string
	check  *channelToolCheck
}

// backgroundDetector is called synchronously after refresh admission. Resolve
// credentials here: adaptors may hold route state tied to the live request.
func (p toolProbe) backgroundDetector() func(context.Context) service.ToolStrategy {
	return p.detachedDetector(false)
}

func (p toolProbe) detachedDetector(promptOnly bool) func(context.Context) service.ToolStrategy {
	if p.adaptor == nil || p.info == nil || p.info.ChannelMeta == nil {
		return nil
	}
	// Vertex header setup can make a blocking OAuth token exchange.
	if p.info.ApiType == constant.APITypeVertexAi || p.info.ChannelType == constant.ChannelTypeVertexAi {
		return nil
	}
	req, err := http.NewRequest(http.MethodPost, p.url, nil)
	if err != nil || p.setupHeaders(req) != nil {
		return nil
	}

	// Never copy the live RelayInfo or ChannelMeta. They may refer to a
	// complete conversation, tool definitions or runtime header overrides.
	settings := p.info.ChannelSetting
	detached := toolProbe{
		format: p.format, url: strings.Clone(p.url), model: strings.Clone(p.model), stream: p.stream, target: p.target,
		header: req.Header.Clone(), host: strings.Clone(req.Host),
		info: &relaycommon.RelayInfo{IsChannelTest: true, ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: p.info.ChannelType, ChannelId: p.info.ChannelId,
			ChannelSetting: dto.ChannelSettings{
				Proxy:                 strings.Clone(settings.Proxy),
				HTTPProtocol:          settings.HTTPProtocol,
				HTTP2ConnectionShards: settings.HTTP2ConnectionShards,
			},
			ChannelOtherSettings: dto.ChannelOtherSettings{
				OpenRouterEnterprise: common.GetPointer(p.info.ChannelOtherSettings.IsOpenRouterEnterprise()),
			},
		}},
	}
	if promptOnly {
		return detached.detectPrompt
	}
	return detached.detect
}

func (p toolProbe) detect(ctx context.Context) service.ToolStrategy {
	return p.run(ctx, false)
}

func (p toolProbe) detectPrompt(ctx context.Context) service.ToolStrategy {
	return p.run(ctx, true)
}

func (p toolProbe) route(key string) model.ToolCompatibility {
	protocol := "chat"
	switch p.format {
	case types.RelayFormatOpenAIResponses:
		protocol = "responses"
	case types.RelayFormatGemini:
		protocol = "gemini"
	case types.RelayFormatClaude:
		protocol = "claude"
	}
	return model.ToolCompatibility{CacheKey: key, ChannelID: p.info.ChannelId, KeyFingerprint: service.ToolKeyFingerprint(p.info.ApiKey), UpstreamProtocol: protocol, UpstreamModel: strings.Clone(p.model), Stream: p.stream}
}

func (p toolProbe) run(ctx context.Context, promptOnly bool) (strategy service.ToolStrategy) {
	timeout := 8 * time.Second
	if p.check == nil && p.header != nil && p.target.CacheKey != "" {
		// A detached job may outlive the 500 ms foreground budget. Keep
		// synchronous health tests on their own short deadline.
		timeout = 180 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	measured, estimate := 0, 1024
	var previous model.ToolCompatibility
	var reservation model.ToolProbe
	overrun, verifyRequired := false, false
	if p.target.CacheKey != "" {
		// One reservation spans both possible sends, including a challenge
		// after explicit rejection. Never put a user request on this ledger.
		key := p.target.CacheKey
		// A provider can pass an automatic challenge yet ignore mandatory
		// calls. Reproduce that constraint on recovery. A concurrent manual
		// lock also cancels a pending prompt-only challenge.
		var err error
		previous, err = model.GetToolCompatibility(ctx, key)
		if err != nil || previous.Locked {
			return service.ToolUnknown
		}
		verifyRequired = previous.DegradedAt > 0
		if p.check != nil {
			for _, field := range p.check.fields {
				estimate += len(field)
			}
		}
		cost := estimate
		if promptOnly {
			key += "/prompt"
		} else {
			cost *= 2
		}
		_ = model.BindToolTarget(ctx, p.target)
		reservation, err = model.ReserveToolProbe(ctx, p.target.ChannelID, key, p.target.UpstreamProtocol, cost, int(timeout/time.Second))
		if err != nil {
			return service.ToolUnknown
		}
		defer func() {
			result := string(strategy)
			if ctx.Err() == context.DeadlineExceeded {
				result = "timeout"
			}
			if overrun {
				result = "output_overrun"
			}
			_ = model.FinishToolProbeBudget(reservation, result, measured)
		}()
	}
	for _, prompt := range []bool{false, true} {
		if ctx.Err() != nil || measured > estimate {
			return service.ToolUnknown
		}
		if !prompt && promptOnly {
			continue
		}
		if prompt && !promptOnly && reservation.ID != 0 && !model.CanContinueToolProbe(ctx, reservation, previous) {
			return service.ToolUnknown
		}
		nonce := common.GetUUID()[:12]
		probe := dto.GeneralOpenAIRequest{
			Model: p.model, Stream: &p.stream,
			Messages: []dto.Message{{Role: "user", Content: "Use the provided function to verify the key."}},
			// With tools present, Chat defaults to auto. Do not require
			// support for the optional tool_choice parameter to pass.
			Tools: []dto.ToolCallRequest{{Type: "function", Function: dto.FunctionRequest{
				Name: probeFunction, Description: "Verify the key. Use the only allowed value of key.",
				Parameters: []byte(`{"type":"object","properties":{"key":{"type":"string","enum":["` + nonce + `"]}},"required":["key"]}`),
			}}},
		}
		limit := uint(128)
		if dto.GetOpenAIChatCapabilities(p.model, "").UseMaxCompletionTokens {
			probe.MaxCompletionTokens = &limit
		} else {
			probe.MaxTokens = &limit
		}
		if verifyRequired {
			probe.ToolChoice = "required"
		}
		policy := &toolcompat.Policy{Allowed: map[string]bool{probeFunction: true}, Repair: !prompt, Required: verifyRequired}
		if prompt {
			if err := policy.ApplyPrompt(&probe); err != nil {
				return service.ToolUnknown
			}
		}
		started := time.Now()
		// The upstream may start charging before an error, timeout or
		// adapter panic. Retain this attempt's estimate until metered.
		measured += estimate
		resp, err := p.send(ctx, &probe)
		if err != nil {
			return service.ToolUnknown
		}
		var call dto.ToolCallResponse
		var text string
		var conclusive bool
		var wire bytes.Buffer
		if p.target.CacheKey != "" {
			resp.Body = struct {
				io.Reader
				io.Closer
			}{io.TeeReader(resp.Body, &wire), resp.Body}
		}
		if p.check != nil {
			call, text, conclusive = p.readCheckReply(resp, started)
		} else {
			call, text, conclusive = p.readReply(resp)
		}
		if p.target.CacheKey != "" {
			tokens, excess := toolProbeUsage(wire.String(), estimate)
			if p.stream && !conclusive {
				// A partial stream can contain interim cumulative usage.
				tokens = max(tokens, estimate)
			}
			// Absence of metering may be deliberate. Keep a conservative
			// per-attempt estimate even if the first reply was measured.
			measured += tokens - estimate
			if excess {
				overrun = true
				return service.ToolUnknown
			}
		}
		if !conclusive {
			return service.ToolUnknown
		}
		if !prompt && len(call.ID) <= 512 && strings.TrimSpace(call.ID) != "" && !strings.HasPrefix(call.ID, toolcompat.EmulatedCallIDPrefix) && matchesToolProbe(call, nonce) {
			return service.ToolNative
		}
		calls := policy.Parse(text)
		if len(calls) == 1 && matchesToolProbe(calls[0], nonce) {
			if prompt {
				return service.ToolPrompt
			}
			return service.ToolRepair
		}
	}
	return service.ToolUnknown
}

func matchesToolProbe(call dto.ToolCallResponse, nonce string) bool {
	if call.Type != "function" || call.Function.Name != probeFunction || common.UnmarshalJsonStr(call.Function.Arguments, &struct{}{}) != nil {
		return false
	}
	count, valid := 0, false
	gjson.Parse(call.Function.Arguments).ForEach(func(key, value gjson.Result) bool {
		count++
		valid = count == 1 && key.Str == "key" && value.Type == gjson.String && value.Str == nonce
		return valid
	})
	return valid
}

// Use the channel's transport, credentials and static overrides. A fresh
// request/context keeps client headers, idempotency keys, the actual request
// body and its accounting/response metadata out of the probe.
func (p toolProbe) send(ctx context.Context, probe *dto.GeneralOpenAIRequest) (*http.Response, error) {
	var data []byte
	var err error
	if p.format != "" {
		data, err = p.nativePayload(probe)
	} else if p.check != nil {
		data, err = p.check.payload(probe)
	} else {
		data, err = common.Marshal(probe)
	}
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if p.header != nil {
		req.Header, req.Host = p.header.Clone(), p.host
	} else if err := p.setupHeaders(req); err != nil {
		return nil, err
	}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelSetting: p.info.ChannelSetting}, IsChannelTest: true}
	return doRequest(&gin.Context{Request: req}, req, info)
}

func (p toolProbe) setupHeaders(req *http.Request) error {
	req.Header.Set("Content-Type", "application/json")
	probeContext := &gin.Context{Request: req}
	meta := *p.info.ChannelMeta
	meta.ToolChatRequest, meta.ToolCompatibility = nil, nil
	info := &relaycommon.RelayInfo{ChannelMeta: &meta, OriginModelName: p.info.OriginModelName, RelayMode: p.info.RelayMode, RelayFormat: p.info.RelayFormat, IsStream: p.stream, IsChannelTest: true}
	if err := p.adaptor.SetupRequestHeader(probeContext, &req.Header, info); err != nil {
		return err
	}
	if err := ApplyHeaderOverride(info, nil, req); err != nil {
		return err
	}
	req.Header.Del("Idempotency-Key")
	req.Header.Del("X-Idempotency-Key")
	return nil
}

// Only a completed choice or explicit tool rejection is conclusive. Partial
// SSE, moderation and token exhaustion must not trigger a learned fallback.
func (p toolProbe) readReply(resp *http.Response) (dto.ToolCallResponse, string, bool) {
	if p.format != "" {
		return p.readNativeReply(resp)
	}
	defer resp.Body.Close()
	var call dto.ToolCallResponse
	reader := &io.LimitedReader{R: resp.Body, N: maxProbeBytes + 1}
	buffered := bufio.NewReader(reader)
	first, _ := buffered.Peek(1)
	if !p.stream || resp.StatusCode != http.StatusOK || string(first) == "{" {
		body, err := io.ReadAll(buffered)
		if err != nil || reader.N == 0 {
			return call, "", false
		}
		if resp.StatusCode != http.StatusOK {
			return call, "", toolcompat.ClassifyRejection(resp.StatusCode, body) == toolcompat.RejectFunctions
		}
		if p.info.ChannelType == constant.ChannelTypeOpenRouter && p.info.ChannelOtherSettings.IsOpenRouterEnterprise() {
			var wrapper struct {
				Success bool            `json:"success"`
				Data    json.RawMessage `json:"data"`
			}
			if common.Unmarshal(body, &wrapper) != nil || !wrapper.Success {
				return call, "", false
			}
			body = wrapper.Data
		}
		// A probe requests one choice and one function. Reject excess
		// entries before decoding potentially huge arrays of empty DTOs.
		if gjson.GetBytes(body, "choices.1").Exists() || gjson.GetBytes(body, "choices.0.message.tool_calls.1").Exists() {
			return call, "", false
		}
		var reply dto.OpenAITextResponse
		if common.Unmarshal(body, &reply) != nil {
			return call, "", false
		}
		if reply.Error != nil {
			return call, "", toolcompat.ClassifyRejection(http.StatusBadRequest, body) == toolcompat.RejectFunctions
		}
		if p.stream || len(reply.Choices) != 1 {
			return call, "", false
		}
		choice := reply.Choices[0]
		if choice.FinishReason != "stop" && choice.FinishReason != "tool_calls" {
			return call, "", false
		}
		calls := choice.Message.ParseToolCalls()
		if len(calls) == 1 {
			call = dto.ToolCallResponse{ID: calls[0].ID, Type: calls[0].Type, Function: dto.FunctionResponse{
				Name: calls[0].Function.Name, Arguments: calls[0].Function.Arguments,
			}}
		}
		text, _ := choice.Message.Content.(string)
		return call, text, true
	}

	var text, args, name strings.Builder
	var generated, finished bool
	// Stop at [DONE] even if the provider keeps the connection open.
	scanner := bufio.NewScanner(buffered)
	scanner.Buffer(nil, maxProbeBytes)
	for scanner.Scan() {
		data, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			finished = true
			break
		}
		if p.check != nil && p.check.firstEvent.IsZero() {
			p.check.firstEvent = time.Now()
		}
		var chunk dto.ChatCompletionsStreamResponse
		if gjson.Get(data, "choices.1").Exists() || gjson.Get(data, "choices.0.delta.tool_calls.1").Exists() ||
			common.UnmarshalJsonStr(data, &chunk) != nil {
			return call, "", false
		}
		if len(chunk.Error) != 0 && string(chunk.Error) != "null" {
			if generated {
				return dto.ToolCallResponse{}, "", false
			}
			return dto.ToolCallResponse{}, "", toolcompat.ClassifyRejection(http.StatusBadRequest, []byte(data)) == toolcompat.RejectFunctions
		}
		generated = generated || toolcompat.HasGenerationEvidence([]byte(data))
		for _, choice := range chunk.Choices {
			if choice.Index != 0 || finished {
				return call, "", false
			}
			text.WriteString(choice.Delta.GetContentString())
			for _, delta := range choice.Delta.ToolCalls {
				if delta.Index != nil && *delta.Index != 0 {
					return call, "", false
				}
				if delta.ID != "" {
					call.ID = delta.ID
				}
				if delta.Type != nil {
					call.Type = delta.Type
				}
				name.WriteString(delta.Function.Name)
				args.WriteString(delta.Function.Arguments)
			}
			if reason := choice.FinishReason; reason != nil && *reason != "" {
				if *reason != "stop" && *reason != "tool_calls" {
					return call, "", false
				}
				finished = true
			}
		}
	}
	call.Function.Name = name.String()
	call.Function.Arguments = args.String()
	return call, text.String(), finished && reader.N > 0 && scanner.Err() == nil && (text.Len() != 0 || name.Len() != 0)
}

// gjson.Int can wrap on counts larger than int64. Cap the positive value
// before conversion at the largest configurable daily verification budget.
func toolProbeTokenCount(value gjson.Result) int {
	if value.Type != gjson.Number && value.Type != gjson.String {
		return 0
	}
	count := value.Float()
	if count <= 0 || math.IsNaN(count) {
		return 0
	}
	return common.QuotaFromFloat(min(100000000, math.Ceil(count)))
}

// Capture only cumulative totals; never sum repeated SSE usage snapshots.
// Candidate and thought counts can overlap on Gemini-compatible providers.
func toolProbeUsage(body string, estimate int) (int, bool) {
	var input, output, total, candidates, thoughts, prompt, toolInput int
	var directInput, cacheWrite, cacheRead int
	complete := true
	consume := func(raw string) {
		// A truncated envelope may still expose some counts. Keep them as a
		// lower bound, without releasing the rest of the attempt's estimate.
		if !gjson.Valid(raw) {
			complete = false
		}
		root := gjson.Parse(raw)
		usage := root.Get("usage")
		if !usage.IsObject() {
			usage = root.Get("data.usage")
		}
		if !usage.IsObject() {
			usage = root.Get("usageMetadata")
		}
		if !usage.IsObject() {
			usage = root.Get("response.usage")
		}
		if !usage.IsObject() {
			usage = root.Get("message.usage")
		}
		input = max(input, toolProbeTokenCount(usage.Get("prompt_tokens")))
		directInput = max(directInput, toolProbeTokenCount(usage.Get("input_tokens")))
		cacheWrite = max(cacheWrite, toolProbeTokenCount(usage.Get("cache_creation_input_tokens")))
		cacheRead = max(cacheRead, toolProbeTokenCount(usage.Get("cache_read_input_tokens")))
		prompt = max(prompt, toolProbeTokenCount(usage.Get("promptTokenCount")))
		toolInput = max(toolInput, toolProbeTokenCount(usage.Get("toolUsePromptTokenCount")))
		output = max(output, toolProbeTokenCount(usage.Get("completion_tokens")), toolProbeTokenCount(usage.Get("output_tokens")))
		// OpenAI includes reasoning in output. It is a lower bound when
		// the aggregate is missing or smaller than its own breakdown.
		output = max(output, toolProbeTokenCount(usage.Get("reasoning_tokens")),
			toolProbeTokenCount(usage.Get("completion_tokens_details.reasoning_tokens")),
			toolProbeTokenCount(usage.Get("output_tokens_details.reasoning_tokens")))
		total = max(total, toolProbeTokenCount(usage.Get("total_tokens")), toolProbeTokenCount(usage.Get("totalTokenCount")))
		candidates = max(candidates, toolProbeTokenCount(usage.Get("candidatesTokenCount")))
		thoughts = max(thoughts, toolProbeTokenCount(usage.Get("thoughtsTokenCount")))
	}
	if strings.HasPrefix(strings.TrimSpace(body), "{") {
		consume(body)
	} else {
		for line := range strings.Lines(body) {
			if data, ok := strings.CutPrefix(line, "data:"); ok {
				data = strings.TrimSpace(data)
				if data == "[DONE]" {
					break
				}
				consume(data)
			}
		}
	}
	// Claude reports cached input separately from input_tokens.
	input = max(input, directInput+cacheWrite+cacheRead, prompt+toolInput)
	if prompt > 0 && candidates >= thoughts && prompt+toolInput+candidates == total {
		output = max(output, candidates)
	} else {
		output = max(output, candidates+thoughts)
	}
	used := max(total, input+output)
	excess := output > 128 || input > toolInput && total-input > 128
	if !complete || input <= toolInput || output <= 0 {
		return max(estimate, used), excess
	}
	return used, excess
}
