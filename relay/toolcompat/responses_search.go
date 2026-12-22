package toolcompat

import (
	"strings"

	"github.com/tidwall/gjson"
)

// A repeated tool definition can differ in serialization, never constraints.
func equivalentSearchSchema(a, b []byte) bool {
	return len(a) <= MaxCallBytes && len(b) <= MaxCallBytes &&
		argumentValueMatches(responseJSON(a), responseJSON(b), false)
}

// IsClientSearchTool identifies a client search or a tool supplied by one.
// Resolve the same implicit namespace used by the argument validator.
func (d *ResponseDeclarations) IsClientSearchTool(key ResponseTool) bool {
	if d == nil {
		return false
	}
	resolved, ok := d.Resolve(key)
	return ok && (resolved.Type == "tool_search" || d.loaded[resolved] != "")
}

// Scan direct input items once for a completed batch. Keep only the IDs of
// the current calls, never the potentially much larger conversation history.
func RepeatsResponsesCall(input []byte, ids map[string]bool) bool {
	history := responseJSON(input)
	if !history.IsArray() || !strings.Contains(history.Raw, "call_id") && !strings.Contains(history.Raw, `\u`) {
		return false
	}
	repeated := false
	history.ForEach(func(_, item gjson.Result) bool {
		kind := item.Get("type").Str
		if kind == "tool_search_output" || strings.HasSuffix(kind, "_call") || strings.HasSuffix(kind, "_call_output") {
			repeated = ids[item.Get("call_id").Str]
		}
		return !repeated
	})
	return repeated
}

// addSearchResults reads only direct items from the input array. A client
// may replay the complete call/result pair without repeating the search
// declaration. A bare result, nested content or provider-side search cannot
// grant a new local tool. Never keep conversation state across requests.
func (d *ResponseDeclarations) addSearchResults(input gjson.Result, remaining int) {
	if !input.IsArray() || !strings.Contains(input.Raw, "tool_search_output") && !strings.Contains(input.Raw, `\u`) {
		return
	}
	schema, declared := d.clients[ResponseTool{Type: "tool_search"}]
	if !declared && d.searchDeclared {
		return
	}
	type search struct {
		id      string
		tools   gjson.Result
		invalid bool
	}
	// Wait for the entire history before adding tools. A second result
	// for the same call, even a later empty one, makes the pair ambiguous.
	calls := make(map[string]*search)
	var results []*search
	ambiguous := false
	input.ForEach(func(_, item gjson.Result) bool {
		kind := item.Get("type").Str
		if kind != "tool_search_call" && kind != "tool_search_output" {
			return true
		}
		var typ, id, execution, status, role, args, tools, name, namespace gjson.Result
		valid := responseFields(item, map[string]*gjson.Result{
			"type": &typ, "call_id": &id, "execution": &execution, "status": &status,
			"role": &role, "arguments": &args, "tools": &tools, "name": &name, "namespace": &namespace,
		})
		if !valid {
			// Different JSON readers may associate this item with
			// different calls, including a previously complete pair.
			ambiguous = true
			return false
		}
		if len(id.Str) > 512 || strings.TrimSpace(id.Str) == "" || strings.HasPrefix(id.Str, EmulatedCallIDPrefix) {
			return true
		}
		call := calls[id.Str]
		if call == nil {
			if len(calls) >= maxNativeTools {
				d.invalid = true
				return false
			}
			call = &search{}
			calls[id.Str] = call
		}
		if execution.Str != "client" || name.Exists() || namespace.Exists() {
			call.invalid = true
			return true
		}
		switch kind {
		case "tool_search_call":
			remaining -= len(args.Raw) + len(schema)
			if remaining < 0 {
				d.invalid = true
				return false
			}
			if call.id != "" || role.Exists() && role.Str != "assistant" ||
				status.Exists() && status.Str != "completed" ||
				len(args.Raw) > MaxCallBytes || !validArguments(schema, args) {
				call.invalid = true
				return true
			}
			call.id = strings.Clone(id.Str)
		case "tool_search_output":
			if call.id == "" || call.tools.Exists() || role.Exists() && role.Str != "tool" ||
				status.Str != "completed" || !tools.IsArray() {
				call.invalid = true
				return true
			}
			call.tools = tools
			results = append(results, call)
		}
		return true
	})
	if d.invalid || ambiguous || len(results) == 0 {
		return
	}
	// Detect ID collisions without retaining every unrelated function
	// from a long history or counting them against the catalog limit.
	input.ForEach(func(_, item gjson.Result) bool {
		if !item.IsObject() {
			return true
		}
		// ForEach on an object decodes every escaped string, including
		// large tool outputs. Only do so for possible duplicate keys.
		var kind, id gjson.Result
		if strings.Count(item.Raw, `"type"`) > 1 || strings.Count(item.Raw, `"call_id"`) > 1 || strings.Contains(item.Raw, `\u`) {
			if !responseFields(item, map[string]*gjson.Result{"type": &kind, "call_id": &id}) {
				ambiguous = true
				return false
			}
		} else {
			kind, id = item.Get("type"), item.Get("call_id")
		}
		if kind.Str != "tool_search_call" && (strings.HasSuffix(kind.Str, "_call") || strings.HasSuffix(kind.Str, "_call_output")) {
			if call := calls[id.Str]; call != nil {
				call.invalid = true
			}
		}
		return true
	})
	if ambiguous {
		return
	}
	for _, call := range results {
		if call.invalid {
			continue
		}
		remaining -= len(call.tools.Raw)
		if remaining < 0 || d.invalid {
			d.invalid = true
			return
		}
		d.add(call.tools, "", call.id)
	}
}
