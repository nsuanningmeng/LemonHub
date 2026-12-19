package common

import (
	"bytes"
	"io"
	"strings"
	"unsafe"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

// NewOutboundJSONBody wraps the already-marshaled upstream request body into a
// BodyStorage. When disk cache is enabled and the payload exceeds the configured
// threshold, the data is written to a temp file and the original []byte can be
// GC'd, significantly reducing the heap residency while waiting for the
// upstream provider to respond (the dominant cost for large base64 payloads).
//
// In memory mode the underlying memoryStorage reuses the same backing array,
// so this is equivalent to bytes.NewReader(data) in terms of memory usage.
//
// The caller MUST invoke closer.Close() once the upstream call has finished
// (typically via defer) to release the disk file / memory accounting.
//
// The returned body has its own cursor, size and replay capability. Request
// construction uses that metadata to populate ContentLength and GetBody. Closing
// the body releases only its cursor; the caller owns the underlying storage
// through the separately returned closer.
func NewOutboundJSONBody(data []byte) (body common.ReplayableBody, closer io.Closer, err error) {
	storage, err := common.CreateBodyStorage(data)
	if err != nil {
		return nil, nil, err
	}
	return common.NewReplayableBodyReader(storage), storage, nil
}

// NewObservedJSONBody lets an enabled capability policy examine the same
// bytes sent to the adapter, after mapping, conversion and parameter overrides.
// Pass an immutable, unpooled buffer. Analysis can retain it after Close,
// including when outbound storage has already copied the payload to disk.
func (info *RelayInfo) NewObservedJSONBody(data []byte) (common.ReplayableBody, io.Closer, error) {
	if info.CapabilityWire != nil {
		info.CapabilityWire(data)
	}
	// Retain only the final function contract before the body is spooled to disk.
	if info.ChannelMeta != nil && info.NativeToolFormat != "" {
		chat, emulated := toolcompat.NativeFunctions(info.NativeToolFormat, data, info.IsStream)
		if chat != nil && (info.NativeToolFormat == info.RelayFormat && len(info.ParamOverride) == 0 || supportsSourceToolCompatibility(info.Request)) {
			// Gemini ANY with one allowed name represents both a forced
			// function and a parallel-capable subset. Retain the source
			// cardinality without changing the Gemini wire request.
			if info.NativeToolFormat == types.RelayFormatGemini && len(chat.Tools) > 0 {
				var single bool
				switch source := info.Request.(type) {
				case *dto.GeneralOpenAIRequest:
					choice, _ := source.ToolChoice.(map[string]any)
					single = choice["type"] == "function"
				case *dto.OpenAIResponsesRequest:
					single = gjson.GetBytes(source.ToolChoice, "type").Str == "function"
				case *dto.ClaudeRequest:
					choice, _ := source.ToolChoice.(map[string]any)
					single = choice["type"] == "tool"
				}
				if single {
					chat.ParallelTooCalls = common.GetPointer(false)
				}
			}
			if !emulated && len(chat.Tools) == 0 {
				emulated = info.hasEmulatedSourceResult()
			}
			info.ToolChatRequest, info.EmulatedToolHistory = chat, emulated
		}
	}
	return NewOutboundJSONBody(data)
}

// Gemini pairs tool results by name. Recover dropped call IDs from the
// original request on turns without new declarations.
func (info *RelayInfo) hasEmulatedSourceResult() bool {
	switch source := info.Request.(type) {
	case *dto.GeneralOpenAIRequest:
		for _, msg := range source.Messages {
			if msg.Role == "tool" && strings.HasPrefix(msg.ToolCallId, toolcompat.EmulatedCallIDPrefix) {
				return true
			}
		}
	case *dto.OpenAIResponsesRequest:
		if info.NativeToolFormat != types.RelayFormatGemini || !bytes.Contains(source.Input, []byte(toolcompat.EmulatedCallIDPrefix)) {
			return false
		}
		// Scan the immutable input in place without retaining the conversation.
		input := unsafe.String(unsafe.SliceData(source.Input), len(source.Input))
		var found bool
		gjson.Parse(input).ForEach(func(_, item gjson.Result) bool {
			found = item.Get("type").Str == "function_call_output" &&
				strings.HasPrefix(item.Get("call_id").Str, toolcompat.EmulatedCallIDPrefix)
			return !found
		})
		return found
	}
	return false
}
