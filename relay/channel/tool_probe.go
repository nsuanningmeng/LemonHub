package channel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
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
		format: p.format, url: strings.Clone(p.url), model: strings.Clone(p.model), stream: p.stream,
		header: req.Header.Clone(), host: strings.Clone(req.Host),
		info: &relaycommon.RelayInfo{IsChannelTest: true, ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: p.info.ChannelType,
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

func (p toolProbe) run(ctx context.Context, promptOnly bool) service.ToolStrategy {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for _, prompt := range []bool{false, true} {
		if ctx.Err() != nil {
			return service.ToolUnknown
		}
		if !prompt && promptOnly {
			continue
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
		policy := &toolcompat.Policy{Allowed: map[string]bool{probeFunction: true}, Repair: !prompt}
		if prompt {
			if err := policy.ApplyPrompt(&probe); err != nil {
				return service.ToolUnknown
			}
		}
		started := time.Now()
		resp, err := p.send(ctx, &probe)
		if err != nil {
			return service.ToolUnknown
		}
		var call dto.ToolCallResponse
		var text string
		var conclusive bool
		if p.check != nil {
			call, text, conclusive = p.readCheckReply(resp, started)
		} else {
			call, text, conclusive = p.readReply(resp)
		}
		if !conclusive {
			return service.ToolUnknown
		}
		if !prompt && call.ID != "" && matchesToolProbe(call, nonce) {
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
	var args map[string]string
	return call.Type == "function" && call.Function.Name == probeFunction &&
		common.UnmarshalJsonStr(call.Function.Arguments, &args) == nil && len(args) == 1 && args["key"] == nonce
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
	if p.check != nil {
		p.info.ToolCheckAttempted = true
	}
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
	var finished bool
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
			return dto.ToolCallResponse{}, "", toolcompat.ClassifyRejection(http.StatusBadRequest, []byte(data)) == toolcompat.RejectFunctions
		}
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
