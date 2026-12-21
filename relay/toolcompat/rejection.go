package toolcompat

import (
	"bytes"
	"net/http"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

const (
	MaxRejectionBytes = 32 << 10

	// Require the rejected capability and the rejection to be adjacent.
	// "Temperature is unsupported when using tools" describes temperature.
	toolOption = `(?:tool[ _-]choice|parallel[ _-]tool[ _-]calls|tool[ _-]?config|function[ _-]?calling[ _-]?config|disable[ _-]parallel[ _-]tool[ _-]use)`
	toolField  = `(?:` + toolOption + `|tool[ _-](?:calls?|calling|use)|function[ _-]calling|function[ _-]?declarations|tools?)`
	rejection  = `(?:not (?:yet )?(?:support(?:ed)?|allowed|permitted)|unsupported|doesn't support|unknown parameter|unrecognized)`
	separator  = `[\s:='"\x60()]+`
	// A word boundary alone cannot distinguish 工具 from 工具名称.
	chineseField = `(?:工具(?:调用)?|` + toolField + `)(?:功能|参数)?`
	chineseEnd   = `(?:$|[\s,.!?;:，。！？；：'"\x60()（）])`
)

var (
	requiredCallFailure = regexp.MustCompile(`^upstream did not return a (?:required|valid) function call(?: \(request id: [0-9]{23}[a-zA-Z0-9]{16}\))?$`)
	toolFieldPath       = regexp.MustCompile(`(?:tools|tool_choice|parallel_tool_calls|tool_?config|function_?calling_?config|function_?declarations)(?:\[|\.\w)|\btool (?:names?|types?|parameters?|arguments?|descriptions?)\b`)
	toolOptionField     = regexp.MustCompile(toolOption)
	toolRejection       = regexp.MustCompile(
		`\b` + toolField + separator + `(?:(?:is|are)` + separator + `)?` + rejection + `\b|` +
			`\b` + rejection + separator + `(?:(?:parameter|argument|field)` + separator + `)?` + toolField + `\b|` +
			`不支持\s*` + chineseField + chineseEnd + `|` + chineseField + `\s*不支持` + chineseEnd)
)

type Rejection int

const (
	NoRejection Rejection = iota
	RejectFunctions
	RejectOptions
)

// HasGenerationEvidence guards retries of bounded upstream error envelopes.
// Some gateways attach a 4xx error to a completion or to a metered turn.
// In either case the caller cannot assume another generation is free.
func HasGenerationEvidence(body []byte) bool {
	body = bytes.TrimSpace(body)
	if bytes.HasPrefix(body, []byte("data:")) || bytes.HasPrefix(body, []byte("event:")) ||
		bytes.Contains(body, []byte("\ndata:")) || bytes.Contains(body, []byte("\nevent:")) {
		return true
	}
	if len(body) == 0 || body[0] != '{' {
		return false
	}
	root := gjson.ParseBytes(body)
	for _, item := range []gjson.Result{root, root.Get("response"), root.Get("data"), root.Get("message")} {
		if !item.IsObject() {
			continue
		}
		// A proxy may return a single Responses event as JSON with an
		// HTTP error. The generated item is outside response.output.
		switch item.Get("type").Str {
		case "response.output_item.added", "response.output_item.done":
			if item.Get("item").IsObject() {
				return true
			}
		}
		for _, field := range []string{"choices.0", "candidates.0", "content.0", "output.0", "output_text", "content_block", "delta"} {
			if item.Get(field).Type != gjson.Null {
				return true
			}
		}
		for _, field := range []string{"usage", "usageMetadata", "usage_metadata"} {
			usage := item.Get(field)
			if !usage.IsObject() {
				continue
			}
			if usage.Get("completion_tokens_details.reasoning_tokens").Float() > 0 || usage.Get("output_tokens_details.reasoning_tokens").Float() > 0 {
				return true
			}
			charged := false
			usage.ForEach(func(key, value gjson.Result) bool {
				charged = strings.Contains(strings.ToLower(key.Str), "token") && value.Float() > 0
				return !charged
			})
			if charged {
				return true
			}
		}
	}
	return false
}

// ClassifyRejection only accepts explicit provider capability failures. A bad
// schema, an expired credential or a temporary outage applies to this request
// alone and must not affect the next caller's strategy.
func ClassifyRejection(status int, body []byte) Rejection {
	if len(body) > MaxRejectionBytes || status != http.StatusBadRequest && status != http.StatusUnprocessableEntity {
		return NoRejection
	}
	body = bytes.TrimSpace(body)
	if len(body) == 0 || body[0] == '[' || HasGenerationEvidence(body) {
		return NoRejection
	}
	var message, param, code string
	if body[0] == '{' {
		// Validate the entire object with the depth-limited JSON scanner. Do
		// not search truncated JSON or nested validation inputs as prose.
		if common.Unmarshal(body, &struct{}{}) != nil {
			return NoRejection
		}
		envelope := gjson.ParseBytes(body)
		if unrelatedFailure(envelope, false) {
			return NoRejection
		}
		switch field := envelope.Get("error"); {
		case field.IsObject():
			if unrelatedFailure(field, false) {
				return NoRejection
			}
			envelope = field
			message = field.Get("message").Str
		case field.Type == gjson.String:
			message = field.Str
		default:
			message = envelope.Get("message").Str + " " + envelope.Get("detail").Str
		}
		param = strings.ToLower(envelope.Get("param").Str)
		switch param {
		case "", "tools", "tool_choice", "parallel_tool_calls", "messages", "toolconfig", "tool_config", "functioncallingconfig", "function_calling_config", "disable_parallel_tool_use":
		default:
			return NoRejection
		}
		code = strings.ToLower(envelope.Get("code").Str)
	} else {
		message = string(body)
	}
	message = strings.ToLower(message)
	if strings.Contains(message, "schema") || toolFieldPath.MatchString(message) {
		return NoRejection
	}
	if code == "unsupported_parameter" || code == "unknown_parameter" {
		switch param {
		case "tool_choice", "parallel_tool_calls", "toolconfig", "tool_config", "functioncallingconfig", "function_calling_config", "disable_parallel_tool_use":
			return RejectOptions
		case "tools":
			return RejectFunctions
		}
	}
	match := toolRejection.FindString(message)
	if match == "" {
		return NoRejection
	}
	if toolOptionField.MatchString(match) || toolOptionField.MatchString(param) {
		return RejectOptions
	}
	return RejectFunctions
}

// Some providers wrap authentication, quota or overload errors inside HTTP
// 200/400 or SSE data frames. These are inconclusive for tool support.
func unrelatedFailure(field gjson.Result, allowGatewayError bool) bool {
	for _, key := range []string{"type", "code", "status", "status_code"} {
		value := field.Get(key)
		if code := value.Int(); code > 400 && code != 422 && !(allowGatewayError && code == http.StatusBadGateway) {
			return true
		}
		switch strings.ToLower(value.Str) {
		case "rate_limit_error", "rate_limit_exceeded", "too_many_requests", "insufficient_quota",
			"invalid_api_key", "authentication_error", "unauthorized", "permission_error",
			"permission_denied", "access_denied", "server_is_overloaded", "overloaded_error":
			return true
		}
	}
	return false
}

// RequiredCallError accepts both gateway versions, including the gateway's
// optional request ID suffix. Only match an error envelope, never assistant
// text, a truncated frame or an unrelated auth, quota or overload failure.
func RequiredCallError(body []byte, errorEvent bool) bool {
	if len(body) > MaxRejectionBytes || common.Unmarshal(body, &struct{}{}) != nil {
		return false
	}
	root := gjson.ParseBytes(body)
	if unrelatedFailure(root, true) {
		return false
	}
	field := root.Get("error")
	if field.IsObject() {
		return !unrelatedFailure(field, true) && requiredCallFailure.MatchString(field.Get("message").Str)
	}
	return (errorEvent || root.Get("type").Str == "error") && requiredCallFailure.MatchString(root.Get("message").Str)
}
