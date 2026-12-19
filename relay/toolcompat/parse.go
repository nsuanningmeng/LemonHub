package toolcompat

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/tidwall/gjson"
)

const (
	MaxCallBytes = 1 << 20
	maxCalls     = 128
	// Recognize synthetic results even if the client changes streaming
	// mode or the original channel strategy has expired between turns.
	EmulatedCallIDPrefix = "call_lh_"
)

// PossiblePrefix allows ordinary text to stream immediately. Bound the scan
// for leading whitespace even when a model emits one space per chunk.
func (p *Policy) PossiblePrefix(text string) bool {
	if p.NativeOnly || len(p.Allowed) == 0 || len(text) > MaxCallBytes {
		return false
	}
	if len(text) >= 256 && strings.TrimLeft(text[:256], " \t\r\n") == "" {
		return false
	}
	head := strings.TrimLeft(text, " \t\r\n")
	if strings.HasPrefix("<tool_calls>", head) || strings.HasPrefix(head, "<tool_calls>") {
		return true
	}
	return p.Repair && (strings.HasPrefix("<tool_call>", head) || strings.HasPrefix(head, "<tool_call>") || strings.HasPrefix(head, "{"))
}

// Parse recognizes only complete tool-only replies. A malformed or forbidden
// call invalidates the whole batch, so the client never executes a subset.
func (p *Policy) Parse(text string) []dto.ToolCallResponse {
	if !p.PossiblePrefix(text) {
		return nil
	}
	text = strings.TrimSpace(text)
	single := false
	switch {
	case strings.HasPrefix(text, "<tool_calls>") && strings.HasSuffix(text, "</tool_calls>"):
		text = text[len("<tool_calls>") : len(text)-len("</tool_calls>")]
	case p.Repair && strings.HasPrefix(text, "<tool_call>") && strings.HasSuffix(text, "</tool_call>"):
		single = true
		text = text[len("<tool_call>") : len(text)-len("</tool_call>")]
	case p.Repair && strings.HasPrefix(text, "{"):
		single = true
	default:
		return nil
	}

	// Validate before reading fields with gjson. Empty structs let the JSON
	// decoder skip values with bounded nesting, without copying argument bytes.
	var items []gjson.Result
	if single {
		if common.UnmarshalJsonStr(text, &struct{}{}) != nil {
			return nil
		}
		items = []gjson.Result{gjson.Parse(text)}
	} else {
		var batch []struct{}
		if common.UnmarshalJsonStr(text, &batch) != nil || len(batch) == 0 || len(batch) > maxCalls || !p.Parallel && len(batch) > 1 {
			return nil
		}
		items = gjson.Parse(text).Array()
	}

	calls := make([]dto.ToolCallResponse, len(items))
	for i, item := range items {
		if !item.IsObject() {
			return nil
		}
		// Require exactly one name and one argument object. In particular,
		// JSON describing an example with additional fields is ordinary text.
		var name, args gjson.Result
		var function, parameters bool
		fields := 0
		item.ForEach(func(key, value gjson.Result) bool {
			fields++
			switch key.Str {
			case "name", "function":
				name, function = value, key.Str == "function"
			case "arguments", "parameters":
				args, parameters = value, key.Str == "parameters"
			}
			return fields <= 2
		})
		if fields != 2 || function != parameters || function && !p.Repair || name.Type != gjson.String || !p.Allowed[name.Str] {
			return nil
		}
		if p.Repair && args.Type == gjson.String {
			if common.UnmarshalJsonStr(args.Str, &struct{}{}) != nil {
				return nil
			}
			args = gjson.Parse(args.Str)
		}
		if !args.IsObject() || !unambiguousArguments(args, 0) {
			return nil
		}
		calls[i] = dto.ToolCallResponse{
			ID:       EmulatedCallIDPrefix + common.GetUUID()[:24],
			Type:     "function",
			Function: dto.FunctionResponse{Name: name.Str, Arguments: args.Raw},
		}
	}
	return calls
}

// Duplicate keys can give downstream JSON decoders different instructions.
// Bound recursion when inspecting nested argument objects and arrays.
func unambiguousArguments(value gjson.Result, depth int) bool {
	if value.Type != gjson.JSON {
		return true
	}
	if depth >= 64 {
		return false
	}
	seen := make(map[string]bool)
	valid := true
	value.ForEach(func(key, child gjson.Result) bool {
		if key.Type == gjson.String {
			if seen[key.Str] {
				valid = false
				return false
			}
			seen[key.Str] = true
		}
		valid = unambiguousArguments(child, depth+1)
		return valid
	})
	return valid
}
