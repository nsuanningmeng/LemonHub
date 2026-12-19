package channel

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// The test's response is also the probe's evidence. Keep only a bounded,
// complete reply for the ordinary response adaptor and usage accounting.
type channelToolCheck struct {
	fields     map[string]json.RawMessage
	reply      *http.Response
	duration   time.Duration
	firstEvent time.Time
	ttft       time.Duration
}

func doChannelToolCheck(a Adaptor, c *gin.Context, info *relaycommon.RelayInfo, req *http.Request, original *dto.GeneralOpenAIRequest) (*http.Response, error) {
	// Inspect the final test payload, including channel parameter overrides.
	// Don't replace a custom test, an output constraint, or provider tools.
	if req.ContentLength > maxProbeBytes {
		return doRequest(c, req, info)
	}
	reader, err := req.GetBody()
	if err != nil {
		return doRequest(c, req, info)
	}
	data, err := io.ReadAll(io.LimitReader(reader, maxProbeBytes+1))
	reader.Close()
	if err != nil || len(data) > maxProbeBytes {
		return doRequest(c, req, info)
	}
	var chat dto.GeneralOpenAIRequest
	if info.NativeToolFormat != "" {
		wire := gjson.ParseBytes(data)
		if !defaultNativeToolCheck(info.NativeToolFormat, wire) {
			return doRequest(c, req, info)
		}
		chat.Stream = &info.IsStream
		if info.NativeToolFormat != types.RelayFormatGemini {
			chat.Model = wire.Get("model").Str
			if wire.Get("stream").Bool() != info.IsStream {
				return doRequest(c, req, info)
			}
		}
	} else {
		if original == nil || common.Unmarshal(data, &chat) != nil || len(chat.Messages) != 1 ||
			chat.N != nil && *chat.N != 1 || chat.ParallelTooCalls != nil ||
			len(chat.Tools) != 0 || chat.ToolChoice != nil || chat.ResponseFormat != nil ||
			!relaycommon.ChatAllowsToolCompatibility(&chat) || chat.IsStream(req) != info.IsStream {
			return doRequest(c, req, info)
		}
		// Mistral converts even the default greeting to a single text part.
		// Never discard extra parts or message metadata from a custom check.
		if !reflect.DeepEqual(chat.Messages[0], dto.Message{Role: "user", Content: "hi"}) &&
			!reflect.DeepEqual(chat.Messages[0], dto.Message{Role: "user", Content: []any{map[string]any{"type": "text", "text": "hi"}}}) {
			return doRequest(c, req, info)
		}
		// Only raise the built-in short test limit. An explicit channel
		// override (including a zero value) must remain authoritative.
		if len(info.ParamOverride) > 0 && (relaycommon.HasChatOutputLimitOverride(info.ParamOverride) ||
			!reflect.DeepEqual(chat.MaxTokens, original.MaxTokens) ||
			!reflect.DeepEqual(chat.MaxCompletionTokens, original.MaxCompletionTokens)) {
			return doRequest(c, req, info)
		}
	}
	probe, key, err := upstreamToolProbe(a, c, info, req, &chat)
	if err != nil || key == "" {
		return doRequest(c, req, info)
	}
	check := &channelToolCheck{}
	if common.Unmarshal(data, &check.fields) != nil {
		return doRequest(c, req, info)
	}
	// Use the same resolved channel credentials and transport as the test.
	// The synthetic request has its own body, lifetime and idempotency scope.
	probe.check = check
	probe.url = req.URL.String()
	probe.header, probe.host = req.Header.Clone(), req.Host
	probe.header.Del("Idempotency-Key")
	probe.header.Del("X-Idempotency-Key")
	probe.header.Del("Content-Length")
	start := time.Now()
	service.TryChannelToolProbe(req.Context(), info.ChannelId, info.NextToolCheckAt, key, probe.detect)
	info.ToolCheckOverhead = time.Since(start) - check.duration
	info.StartTime = info.StartTime.Add(info.ToolCheckOverhead)
	if check.reply == nil {
		// A busy detector, a fresh strategy, or a failed tool challenge
		// must never substitute for an actual connectivity check.
		return doRequest(c, req, info)
	}

	info.ToolCheckUsed = true
	if check.ttft > 0 {
		// Reading the buffered SSE a second time must not change TTFT.
		info.SetFirstResponseTime()
		info.FirstResponseTime = start.Add(info.ToolCheckOverhead + check.ttft)
	}
	if id := check.reply.Header.Get(common.RequestIdKey); id != "" {
		c.Set(common.UpstreamRequestIdKey, id)
	}
	_ = req.Body.Close()
	return check.reply, nil
}

// Retain extensions such as stream_options and provider routing parameters
// exactly as converted. Only the synthetic messages, functions and output
// limit change; a second attempt must not inherit the first attempt's tools.
func (check *channelToolCheck) payload(probe *dto.GeneralOpenAIRequest) ([]byte, error) {
	fields := check.fields
	delete(fields, "tools")
	delete(fields, "tool_choice")
	delete(fields, "max_tokens")
	delete(fields, "max_completion_tokens")
	messages, err := common.Marshal(probe.Messages)
	if err != nil {
		return nil, err
	}
	fields["messages"] = messages
	if len(probe.Tools) > 0 {
		tools, err := common.Marshal(probe.Tools)
		if err != nil {
			return nil, err
		}
		fields["tools"] = tools
		if probe.ToolChoice == "required" {
			fields["tool_choice"] = json.RawMessage(`"required"`)
		}
	}
	if probe.MaxCompletionTokens != nil {
		fields["max_completion_tokens"], err = common.Marshal(probe.MaxCompletionTokens)
	} else {
		fields["max_tokens"], err = common.Marshal(probe.MaxTokens)
	}
	if err != nil {
		return nil, err
	}
	return common.Marshal(fields)
}

func (p toolProbe) readCheckReply(resp *http.Response, started time.Time) (dto.ToolCallResponse, string, bool) {
	var wire bytes.Buffer
	p.check.firstEvent = time.Time{}
	// readReply already caps the wire read at maxProbeBytes + 1 and closes
	// the real body on every branch, including a stream ending in [DONE].
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.TeeReader(resp.Body, &wire), resp.Body}
	call, text, complete := p.readReply(resp)
	if complete && resp.StatusCode == http.StatusOK && wire.Len() <= maxProbeBytes &&
		(text != "" || call.Function.Name != "") {
		resp.Body = io.NopCloser(bytes.NewReader(wire.Bytes()))
		p.check.reply = resp
		p.check.duration = time.Since(started)
		if !p.check.firstEvent.IsZero() {
			p.check.ttft = p.check.firstEvent.Sub(started)
		}
	}
	return call, text, complete
}

// Native checks are admitted only without parameter overrides. Converters
// may still attach built-in tools or metadata instead of the usual greeting.
func defaultNativeToolCheck(format types.RelayFormat, wire gjson.Result) bool {
	for _, key := range []string{"tools", "tool_choice", "toolConfig", "system", "systemInstruction", "instructions", "prompt", "cachedContent", "output_format", "output_config.format", "text.format", "generationConfig.responseSchema", "generationConfig.responseJsonSchema"} {
		if wire.Get(key).Type != gjson.Null {
			return false
		}
	}
	var messages gjson.Result
	switch format {
	case types.RelayFormatGemini:
		if count := wire.Get("generationConfig.candidateCount"); count.Exists() && count.Int() != 1 {
			return false
		}
		messages = wire.Get("contents")
	case types.RelayFormatClaude:
		messages = wire.Get("messages")
	case types.RelayFormatOpenAIResponses:
		messages = wire.Get("input")
	default:
		return false
	}
	if !messages.IsArray() || messages.Get("1").Exists() {
		return false
	}
	var greeting map[string]any
	if common.UnmarshalJsonStr(messages.Get("0").Raw, &greeting) != nil || len(greeting) != 2 || greeting["role"] != "user" {
		return false
	}
	if format == types.RelayFormatGemini {
		return reflect.DeepEqual(greeting["parts"], []any{map[string]any{"text": "hi"}})
	}
	return greeting["content"] == "hi"
}
