package openai

import (
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Provider-supplied labels can themselves contain arbitrary text or secrets.
func responseToolLabel(value string, allowed ...string) string {
	if value == "" {
		return "missing"
	}
	if i := slices.Index(allowed, value); i >= 0 {
		return allowed[i]
	}
	return "other"
}

// Prefer the actual item rejected by the validator. A decoder error or
// upstream failure may have no decoded item, so inspect only its wire shape.
func (t *responseTools) diagnosticItem(root gjson.Result, event string) dto.ResponsesOutput {
	if t != nil && t.failureItem != nil {
		return *t.failureItem
	}
	item := root.Get("item")
	if !item.IsObject() {
		output := "output"
		if event != "json" {
			output = "response.output"
		}
		root.Get(output).ForEach(func(_, candidate gjson.Result) bool {
			if strings.HasSuffix(candidate.Get("type").Str, "_call") {
				item = candidate
				return false
			}
			return true
		})
	}
	if !item.IsObject() && t != nil {
		// Parallel argument streams can interleave. Match the validator's
		// slot even if another tool was added more recently.
		var target *responseNativeCall
		if strings.HasSuffix(event, ".delta") || strings.HasSuffix(event, "_arguments.done") || event == "response.custom_tool_call_input.done" {
			ref := dto.ResponsesOutput{ID: root.Get("item_id").Str, CallId: root.Get("call_id").Str}
			var index *int
			if raw := root.Get("output_index"); raw.Exists() && common.UnmarshalJsonStr(raw.Raw, &index) != nil {
				return dto.ResponsesOutput{}
			}
			if ref.ID == "" && ref.CallId == "" && index == nil {
				return dto.ResponsesOutput{}
			}
			target = t.native[t.callSlot(index, &ref)]
			if target == nil {
				return dto.ResponsesOutput{}
			}
		}
		for i := len(t.held) - 1; i >= 0; i-- {
			held := &t.held[i].event
			if held.Item == nil || !responsesClientCall(held.Item) {
				continue
			}
			if target == nil || t.native[t.callSlot(held.OutputIndex, held.Item)] == target {
				return *held.Item
			}
		}
	}
	return dto.ResponsesOutput{
		Type: item.Get("type").Str, Status: item.Get("status").Str, Execution: item.Get("execution").Str,
		CallId: item.Get("call_id").Str, Name: item.Get("name").Str,
		Arguments: common.StringToByteSlice(item.Get("arguments").Raw), Input: common.StringToByteSlice(item.Get("input").Raw),
	}
}

func (t *responseTools) diagnoseToolFailure(c *gin.Context, source, data string, stream bool) {
	t.recordToolFailure(c, source, data, stream, false)
}

func (t *responseTools) diagnoseUpstreamStreamError(c *gin.Context, data string, errorEvent bool) {
	t.recordToolFailure(c, "upstream_error", data, true, errorEvent)
}

// Called on errors only. Neither the provider's text nor a serialized tool
// item, tool name, call ID or argument value may enter either log sink.
func (t *responseTools) recordToolFailure(c *gin.Context, source, data string, stream, errorEvent bool) {
	if !common.GetEnvOrDefaultBool("RESPONSES_TOOL_DIAGNOSTICS", false) {
		return
	}
	if t == nil && source != "tool_choice" && source != "tool_lifecycle" {
		return
	}
	origin, reason := "local_validation", source
	if strings.HasPrefix(source, "upstream_") {
		origin = "upstream"
	} else if t != nil && t.failureDetail != "" {
		reason = t.failureDetail
	}
	root := gjson.Parse(data)
	response := root
	event := "json"
	if stream {
		response = root.Get("response")
		event = responseToolLabel(root.Get("type").Str, "response.created", "response.in_progress",
			"response.output_item.added", "response.output_item.done",
			"response.tool_search_call_arguments.delta", "response.tool_search_call_arguments.done",
			"response.function_call_arguments.delta", "response.function_call_arguments.done",
			"response.custom_tool_call_input.delta", "response.custom_tool_call_input.done",
			"response.completed", "response.done", "response.incomplete", "response.canceled",
			"response.cancelled", "response.failed", "response.error", "error")
		if data == "" {
			event = "stream_end"
		}
	}
	item := t.diagnosticItem(root, event)
	kind := responseToolLabel(item.Type, "tool_search_call", "function_call", "custom_tool_call",
		"computer_call", "shell_call", "local_shell_call", "apply_patch_call", "web_search_call", "file_search_call")
	if strings.HasPrefix(event, "response.tool_search_call_arguments.") {
		kind = "tool_search_call"
	}
	var field string
	args := item.Arguments
	missing := []string{}
	switch {
	case strings.HasSuffix(event, ".delta"):
		field, args = "delta", common.StringToByteSlice(root.Get("delta").Raw)
	case strings.HasSuffix(event, "_arguments.done"):
		field, args = "arguments", common.StringToByteSlice(root.Get("arguments").Raw)
	case event == "response.custom_tool_call_input.done":
		field, args = "input", common.StringToByteSlice(root.Get("input").Raw)
	case responsesClientCall(&item):
		if strings.TrimSpace(item.CallId) == "" {
			missing = append(missing, "call_id")
		}
		if kind == "tool_search_call" && item.Execution == "" {
			missing = append(missing, "execution")
		}
		if (kind == "function_call" || kind == "custom_tool_call") && item.Name == "" {
			missing = append(missing, "name")
		}
		switch kind {
		case "tool_search_call", "function_call":
			field = "arguments"
		case "custom_tool_call":
			field, args = "input", item.Input
		}
	}
	if field != "" && (len(args) == 0 || string(args) == "null") {
		missing = append(missing, field)
	}
	diagnostic := map[string]any{
		"request_id": c.GetString(common.RequestIdKey), "origin": origin, "reason": reason,
		"event_type": event, "tool_type": kind, "arguments_type": common.GetJsonType(args),
		"execution":      responseToolLabel(item.Execution, "client", "server"),
		"status":         responseToolLabel(item.Status, "in_progress", "completed", "incomplete", "failed", "cancelled", "canceled"),
		"missing_fields": missing,
	}
	status := strings.ToLower(strings.TrimSpace(response.Get("status").Str))
	diagnostic["response_status"] = responseToolLabel(status, "queued", "in_progress", "completed", "incomplete", "failed", "cancelled", "canceled")
	if source == "upstream_error" {
		// Follow responsesStreamTerminal's precedence. The SSE event field
		// can signal an error even when the JSON claims completion.
		switch {
		case errorEvent:
			diagnostic["terminal_failure"] = "sse_error_event"
		case stream && ClassifyOpenAIEmbeddedError(root.Get("error").Value()) != nil:
			diagnostic["terminal_failure"] = "event_error"
		case ClassifyOpenAIEmbeddedError(response.Get("error").Value()) != nil:
			diagnostic["terminal_failure"] = "response_error"
		case status == "failed":
			diagnostic["terminal_failure"] = "failed_status"
		case event == "error" || event == "response.error" || event == "response.failed":
			diagnostic["terminal_failure"] = "failure_event"
		case event == "response.completed" || event == "response.done":
			diagnostic["terminal_failure"] = "completed_status_conflict"
		}
	}
	c.Set(service.ResponseToolDiagnosticKey, diagnostic)
	if raw, err := common.Marshal(diagnostic); err == nil {
		logger.LogWarn(c, "response_tool_diagnostic "+string(raw))
	}
}
