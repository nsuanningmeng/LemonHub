package riskengine

import (
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

// omniTurn reads the structured, media-redacted input produced by riskgate.
// Unrecognized or ambiguous requests must use the original review input.
func omniTurn(input string) (string, bool) {
	var source string
	var messages gjson.Result
	gjson.Parse(input).ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "messages", "contents", "input", "prompt":
			if source != "" {
				source = ""
				return false
			}
			source, messages = key.Str, value
		case "system", "systemInstruction", "system_instruction", "instructions", "tools", "tool_choice",
			"toolConfig", "tool_config", "functions", "function_call", "response_format", "generationConfig", "generation_config":
		case "text":
			// Responses output formatting, never a second textual input.
			if value.IsObject() {
				return true
			}
			fallthrough
		default:
			source = ""
			return false
		}
		return true
	})
	if (source == "prompt" || source == "input") && messages.Type == gjson.String {
		return messages.Str, strings.TrimSpace(messages.Str) != ""
	}
	if source == "" || source == "prompt" || !messages.IsArray() {
		return "", false
	}

	var current strings.Builder
	var previous string
	var assistant, previousAssistant gjson.Result
	var boundary, trailingAssistant bool
	ok := true
	messages.ForEach(func(_, item gjson.Result) bool {
		role, content := turnMessage(item, source)
		switch role {
		case "system", "developer":
		case "assistant":
			boundary, trailingAssistant = true, true
			// A separate Responses tool call has no message body.
			if content.IsArray() || content.Str != "" {
				assistant = content
			}
		case "tool", "function":
			trailingAssistant = false
		case "user":
			text, valid := turnText(content, source, false)
			if !valid {
				ok = false
				return false
			}
			trailingAssistant = false
			if text == "" { // A tool result alone still belongs to the preceding request.
				return true
			}
			if boundary {
				// Repeated "continue" turns still refer to the original task.
				if !turnContinuation(current.String()) {
					previous = current.String()
				}
				previousAssistant = assistant
				assistant = gjson.Result{}
				current.Reset()
				boundary = false
			}
			if current.Len() > 0 {
				current.WriteByte('\n')
			}
			current.WriteString(text)
		default:
			ok = false
		}
		return ok
	})
	text := current.String()
	if !ok || trailingAssistant || strings.TrimSpace(text) == "" {
		return "", false
	}
	if turnContinuation(text) {
		// Only read assistant text when this turn actually depends on it.
		reply, _ := turnText(previousAssistant, source, true)
		text = turnTail(previous) + turnTail(reply) + text
	}
	return text, true
}

func turnContinuation(text string) bool {
	text = strings.TrimSpace(text)
	if len(text) == 0 || len(text) > 64 {
		return false
	}
	for line := range strings.SplitSeq(text, "\n") {
		switch strings.ToLower(strings.Trim(strings.TrimSpace(line), "。.!！?？")) {
		case "继续", "继续写", "请继续", "请继续写", "继续吧", "接着写", "接着说", "续写", "继续生成",
			"繼續", "繼續寫", "請繼續", "請繼續寫", "繼續吧", "接著寫", "接著說", "續寫", "繼續生成",
			"continue", "please continue", "continue please", "continue, please", "go on", "keep going":
		default:
			return false
		}
	}
	return true
}

// Limit the history added for continuations before applying the turn cap.
func turnTail(text string) string {
	if len(text) > 128 {
		offset := len(text) - 128
		for !utf8.RuneStart(text[offset]) {
			offset++
		}
		text = text[offset:]
	}
	if text == "" {
		return ""
	}
	return text + "\n"
}

func turnMessage(item gjson.Result, source string) (string, gjson.Result) {
	field := "content"
	if source == "contents" {
		field = "parts"
	}
	var role, kind, content gjson.Result
	valid := item.IsObject()
	item.ForEach(func(k, v gjson.Result) bool {
		switch strings.ToLower(k.Str) {
		case "role":
			valid = k.Str == "role" && !role.Exists() && v.Type == gjson.String
			role = v
		case "type":
			valid = k.Str == "type" && !kind.Exists() && v.Type == gjson.String
			kind = v
		case "content", "parts":
			valid = k.Str == field && !content.Exists()
			content = v
		}
		return valid
	})
	if !valid {
		return "", content
	}
	if source == "contents" {
		if kind.Exists() {
			return "", content
		}
		if !role.Exists() || role.Str == "user" {
			return "user", content
		}
		if role.Str == "model" {
			return "assistant", content
		}
		return "", content
	}
	if source == "input" && !role.Exists() && !content.Exists() {
		switch kind.Str {
		case "function_call_output", "custom_tool_call_output", "computer_call_output":
			return "tool", content
		case "function_call", "custom_tool_call", "computer_call", "reasoning", "web_search_call", "file_search_call":
			return "assistant", content
		}
	}
	if role.Str == "model" || kind.Exists() && kind.Str != "message" {
		return "", content
	}
	return role.Str, content
}

func turnText(content gjson.Result, source string, reply bool) (string, bool) {
	gemini := source == "contents"
	if !gemini && content.Type == gjson.String {
		return content.Str, strings.TrimSpace(content.Str) != ""
	}
	if !content.IsArray() {
		return "", false
	}
	var text strings.Builder
	var tool bool
	valid := true
	content.ForEach(func(_, part gjson.Result) bool {
		if part.Type == gjson.Null { // Media removed by riskgate.
			return true
		}
		value, isTool, known := turnPart(part, source, reply)
		if !known {
			// Omit non-text assistant blocks (thinking, tool use, etc.)
			// from an optional excerpt. Never drop an unknown user block.
			valid = reply
			return valid
		}
		if isTool {
			tool = true
			return true
		}
		if text.Len() > 0 {
			text.WriteByte('\n')
		}
		text.WriteString(value)
		return true
	})
	return text.String(), valid && (tool && text.Len() == 0 || strings.TrimSpace(text.String()) != "")
}

// Reject duplicate or conflicting fields rather than choosing a different
// version of user text from the one the upstream parser might read.
func turnPart(part gjson.Result, source string, reply bool) (text string, tool, known bool) {
	var kind, value gjson.Result
	var response bool
	valid := part.IsObject()
	part.ForEach(func(k, v gjson.Result) bool {
		switch strings.ToLower(k.Str) {
		case "type":
			valid = k.Str == "type" && !kind.Exists() && v.Type == gjson.String
			kind = v
		case "text":
			valid = k.Str == "text" && !value.Exists() && v.Type == gjson.String
			value = v
		case "functionresponse", "function_response":
			valid = source == "contents" && !response && v.IsObject()
			response = true
		case "thought":
			valid = !v.Bool()
		}
		return valid
	})
	if !valid {
		return "", false, false
	}
	if source == "contents" {
		if response {
			return "", true, !value.Exists() && !kind.Exists()
		}
		return value.Str, false, value.Exists() && !kind.Exists()
	}
	if source == "messages" && kind.Str == "tool_result" {
		return "", true, !value.Exists()
	}
	textBlock := kind.Str == "text" || source == "input" && (kind.Str == "input_text" || reply && kind.Str == "output_text")
	return value.Str, false, value.Exists() && textBlock
}
