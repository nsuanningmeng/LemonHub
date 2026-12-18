package riskgate

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

// Extract from the wire representation before conversion. Keep ordered
// messages, roles, tool schemas, arguments and results. Exclude transport
// settings, credentials, client user IDs and billing parameters.
var contentFields = []string{
	"system", "systemInstruction", "system_instruction", "instructions", "messages", "input", "contents",
	"prompt", "suffix", "context", "tools", "tool_choice", "toolConfig", "tool_config", "functions", "function_call",
	"response_format", "text", "generationConfig", "generation_config", "query", "documents", "requests",
}

func extract(ctx context.Context, body []byte) (string, string, error) {
	if !utf8.Valid(body) {
		return "", "", errors.New("invalid UTF-8")
	}
	var data map[string]json.RawMessage
	if err := common.Unmarshal(body, &data); err != nil {
		return "", "", err
	}
	selected := make(map[string]json.RawMessage)
	gap := ""
	for key, value := range data {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		lower := strings.ToLower(key)
		switch lower {
		case "previous_response_id", "conversation", "prompt_cache_key_reference", "container":
			if string(value) != "null" {
				gap = "external_history"
			}
			continue
		}
		for _, name := range contentFields {
			if !strings.EqualFold(name, key) {
				continue
			}
			parsed := gjson.ParseBytes(value)
			if lower == "prompt" && parsed.IsObject() {
				gap = "external_prompt"
			}
			cleaned, missing := textContent(ctx, parsed, 0)
			if missing {
				gap = "media_or_external_reference"
			}
			selected[key] = json.RawMessage(cleaned)
			break
		}
	}
	if len(selected) == 0 {
		return "", gap, errors.New("no supported input")
	}
	input, err := common.Marshal(selected)
	return string(input), gap, err
}

// Keep adjacent text in a mixed message. Never dereference a remote attachment
// or submit encoded media to an ordinary text moderation endpoint.
func textContent(ctx context.Context, v gjson.Result, depth int) (string, bool) {
	if depth > 96 || ctx.Err() != nil {
		return "null", true
	}
	if v.Type != gjson.JSON {
		return v.Raw, false
	}
	if v.IsObject() {
		switch v.Get("type").Str {
		case "image", "input_image", "image_url", "document", "input_file", "item_reference", "video", "audio", "input_audio":
			return "null", true
		}
	}
	var out strings.Builder
	start := 0
	v.ForEach(func(key, child gjson.Result) bool {
		if ctx.Err() != nil {
			return false
		}
		replacement, missing := "null", true
		switch strings.ToLower(key.Str) {
		case "image_url", "file_id", "file_url", "inlinedata", "inline_data", "filedata", "file_data", "input_audio", "file_data_base64", "image", "audio", "video":
		default:
			replacement, missing = textContent(ctx, child, depth+1)
		}
		if missing {
			pos := child.Index - v.Index
			if pos < start || pos+len(child.Raw) > len(v.Raw) {
				start = -1
				return false
			}
			out.WriteString(v.Raw[start:pos])
			out.WriteString(replacement)
			start = pos + len(child.Raw)
		}
		return true
	})
	if start == 0 {
		return v.Raw, false
	}
	if start < 0 || ctx.Err() != nil {
		return "null", true
	}
	out.WriteString(v.Raw[start:])
	return out.String(), true
}
