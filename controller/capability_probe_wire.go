package controller

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/tidwall/gjson"
)

// Check before conversion. Even a small rewrite rule can expand a long input
// many times, replace the synthetic text with media or create a sparse array
// before we get a chance to validate the final request.
func safeCapabilityOverrides(overrides map[string]any) bool {
	if len(overrides) > 16 {
		return false
	}
	for key, value := range overrides {
		if key != "operations" {
			if !capabilityTuningField(key) {
				return false
			}
			continue
		}
		ops, ok := value.([]any)
		if !ok || len(ops) > 16 {
			return false
		}
		for _, raw := range ops {
			op, ok := raw.(map[string]any)
			if !ok || op["conditions"] != nil || op["mode"] != "set" && op["mode"] != "delete" {
				return false
			}
			path, _ := op["path"].(string)
			if !capabilityTuningField(path) {
				return false
			}
		}
	}
	return true
}

func capabilityTuningField(path string) bool {
	switch path {
	case "temperature", "top_p", "top_k", "stop", "stop_sequences", "seed", "reasoning_effort", "store",
		"metadata", "service_tier", "anthropic_version", "anthropic_beta", "safetySettings", "reasoning",
		"n", "best_of", "stream", "max_tokens", "max_completion_tokens", "max_output_tokens",
		"generationConfig", "generationConfig.temperature", "generationConfig.topP", "generationConfig.topK",
		"generationConfig.maxOutputTokens", "generationConfig.stopSequences", "generationConfig.seed",
		"generationConfig.candidateCount", "generationConfig.thinkingConfig":
		return true
	default:
		return false
	}
}

// A channel can replace the output limit or add expensive tools after request
// validation. Only dispatch single, bounded, text-only wire formats we know.
func (m capabilityMarkers) validRequest(data []byte, model, protocol string, outputLimit int, expectedThinking *dto.GeminiThinkingConfig) bool {
	var req map[string]any
	if common.Unmarshal(data, &req) != nil {
		return false
	}
	var capField string
	for key, value := range req {
		switch key {
		case "messages", "instructions", "input", "system", "contents", "systemInstruction":
			if !capabilityTextOnly(value) {
				return false
			}
		case "model":
			if value != model {
				return false
			}
		case "temperature", "top_p", "top_k", "stop", "stop_sequences", "seed", "reasoning_effort", "store", "metadata", "service_tier", "anthropic_version", "anthropic_beta", "safetySettings":
		case "reasoning":
			reasoning, ok := value.(map[string]any)
			if !ok || reasoning["max_tokens"] != nil {
				return false
			}
		case "n", "best_of":
			if value != float64(1) {
				return false
			}
		case "stream":
			if value != false {
				return false
			}
		case "max_tokens", "max_completion_tokens", "max_output_tokens":
			if value != float64(capabilityOutputLimit) || capField != "" {
				return false
			}
			capField = key
		case "generationConfig":
			config, ok := value.(map[string]any)
			if !ok || capField != "" || config["maxOutputTokens"] != float64(outputLimit) {
				return false
			}
			// The channel may have replaced generationConfig after conversion.
			// Reject a missing or altered low-cost thinking policy before spend.
			if expectedThinking != nil {
				thinking, ok := config["thinkingConfig"].(map[string]any)
				if !ok || len(thinking) != 1 {
					return false
				}
				if budget := expectedThinking.ThinkingBudget; budget != nil {
					if thinking["thinkingBudget"] != float64(*budget) {
						return false
					}
				} else if thinking["thinkingLevel"] != expectedThinking.ThinkingLevel {
					return false
				}
			}
			for name, item := range config {
				switch name {
				case "temperature", "topP", "topK", "maxOutputTokens", "stopSequences", "seed":
				case "candidateCount":
					if item != float64(1) {
						return false
					}
				case "thinkingConfig":
					thinking, ok := item.(map[string]any)
					if !ok {
						return false
					}
					for k, v := range thinking {
						switch k {
						case "thinkingLevel":
							if v != "low" && v != "minimal" {
								return false
							}
						case "includeThoughts":
							if v != false {
								return false
							}
						case "thinkingBudget":
							budget, ok := v.(float64)
							if !ok || budget < 0 || budget > capabilityOutputLimit {
								return false
							}
						default:
							return false
						}
					}
				default:
					return false
				}
			}
			capField = key
		default:
			return false
		}
	}
	// A cap is only meaningful on the correct protocol. Check that the
	// system marker survived conversion as an actual privileged instruction.
	wire := gjson.ParseBytes(data)
	var instruction, user string
	switch capField {
	case "max_tokens", "max_completion_tokens":
		if protocol == "claude" && capField == "max_tokens" {
			instruction = wire.Get("system").String()
		} else if protocol != "chat" {
			return false
		}
		for _, msg := range wire.Get("messages").Array() {
			switch msg.Get("role").String() {
			case "system", "developer":
				if protocol == "chat" && strings.Contains(msg.Get("content").String(), m.prefix) {
					instruction = m.prefix
				}
			case "user":
				user = msg.Get("content").String()
			}
		}
	case "max_output_tokens":
		if protocol != "responses" {
			return false
		}
		instruction, user = wire.Get("instructions").String(), wire.Get("input").String()
	case "generationConfig":
		if protocol != "gemini" {
			return false
		}
		instruction, user = wire.Get("systemInstruction").String(), wire.Get("contents").String()
	}
	return strings.Contains(instruction, m.prefix) && strings.Contains(user, m.head) && strings.Contains(user, m.middle) && strings.Contains(user, m.tail)
}

func capabilityTextOnly(value any) bool {
	switch v := value.(type) {
	case string:
		return true
	case []any:
		for _, item := range v {
			if !capabilityTextOnly(item) {
				return false
			}
		}
	case map[string]any:
		for key, item := range v {
			switch key {
			case "role", "text", "content", "parts":
				if !capabilityTextOnly(item) {
					return false
				}
			case "type":
				if item != "text" && item != "input_text" && item != "message" {
					return false
				}
			default:
				return false
			}
		}
	default:
		return false
	}
	return true
}

// Only successful replies and ambiguous client errors require their body.
func capabilityProbeHTTPStatus(status int) string {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "auth_error"
	case http.StatusTooManyRequests:
		return "rate_limited"
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return "timeout"
	case http.StatusOK, http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUnprocessableEntity, http.StatusRequestEntityTooLarge:
		return ""
	default:
		if status >= 500 && status < 600 {
			return "upstream_error"
		}
		return "error"
	}
}

// A protocol rejection can authorize a future, separately funded probe. Only
// a structured provider error about this endpoint is strong enough. In
// particular, 404s are also used for unknown models and inaccessible accounts.
func capabilityProbeHTTPFailure(path string, status int, data []byte) string {
	var detail gjson.Result
	if len(data) <= 8192 && gjson.ValidBytes(data) {
		detail = gjson.ParseBytes(data)
		if nested := detail.Get("error"); nested.Exists() {
			detail = nested
		}
	}
	explicit, invalidRequest, other := false, false, false
	for _, field := range []string{"code", "type", "status"} {
		switch strings.ToLower(detail.Get(field).String()) {
		case "authentication_error", "invalid_api_key", "permission_error", "permission_denied", "unauthorized", "access_denied":
			return "auth_error"
		case "rate_limit_error", "rate_limit_exceeded", "too_many_requests", "resource_exhausted", "insufficient_quota":
			return "rate_limited"
		case "deadline_exceeded", "request_timeout":
			return "timeout"
		case "model_not_found", "model_unavailable", "model_not_available", "unknown_model", "invalid_model", "unsupported_model", "deployment_not_found", "deploymentnotfound":
			return "model_unavailable"
		case "unsupported_endpoint", "endpoint_not_supported", "endpoint_unsupported", "unsupported_protocol", "protocol_not_supported", "protocol_unsupported":
			explicit = true
		case "invalid_request_error":
			invalidRequest = true
		case "":
		default:
			other = true
		}
	}
	message := strings.ToLower(strings.TrimSpace(detail.Get("message").Str))
	if status == http.StatusNotFound && strings.HasPrefix(message, "models/") && strings.Contains(message, " is not found for api version ") {
		return "model_unavailable"
	}
	// Structured quota and permission failures take priority over any
	// incidental mention of a context limit in the provider's description.
	if !explicit && service.IsCapabilityOverflow(status, string(data)) {
		return "overflow"
	}
	if status == http.StatusRequestEntityTooLarge || other || !explicit && !invalidRequest || detail.Get("param").String() != "" || path == "" {
		return "error"
	}
	path = strings.ToLower(path)
	if status == http.StatusNotFound && message == "invalid url (post "+path+")" {
		return "protocol_unsupported"
	}
	// Match the complete explanation. A parameter, credential or model
	// restriction that merely mentions the endpoint must not cause a switch.
	message = strings.TrimSuffix(message, ".")
	message = strings.TrimPrefix(message, "the ")
	for _, subject := range []string{path, path + " endpoint", strings.TrimPrefix(path, "/") + " endpoint"} {
		if message == subject+" is not supported" || message == subject+" not supported" ||
			message == "unsupported endpoint: "+subject || message == "this model does not support "+subject {
			return "protocol_unsupported"
		}
	}
	if explicit {
		message = strings.TrimPrefix(message, "this ")
		switch message {
		case "unsupported endpoint", "endpoint is not supported", "endpoint not supported", "endpoint unsupported",
			"unsupported protocol", "protocol is not supported", "protocol not supported", "protocol unsupported",
			"model does not support this endpoint", "model does not support this protocol":
			return "protocol_unsupported"
		}
	}
	return "error"
}

// Only inspect the final assistant text. A marker in echoed input, metadata,
// tool arguments or internal reasoning must never be counted as recalled.
func (m capabilityMarkers) evaluate(protocol string, data []byte, outputLimit int) capabilitySampleResult {
	result := capabilitySampleResult{Status: "error"}
	// Apply the decoder's depth, width and completion checks first. A
	// malformed reply cannot be used to refund the reservation.
	decoded, ok := service.DecodeCapabilityAnswer(protocol, data, false)
	var envelope gjson.Result
	if !ok {
		var valid bool
		envelope, valid = service.CapabilityResponseObject(string(data))
		if !valid {
			return result
		}
	} else {
		envelope = gjson.ParseBytes(data)
	}
	input, output, total, valid := capabilityReportedUsage(envelope)
	if !valid {
		return result
	}
	// A failed generation still consumes the provider's budget. Preserve
	// credible counters and keep complete marker evidence independent from
	// the cost breaker. Incomplete replies never establish marker evidence.
	result.InputTokens, result.Tokens = input, total
	if ok && len(decoded.Tools) == 0 {
		answer := strings.TrimSpace(decoded.Text)
		result.Status = "ok"
		result.Instruction = strings.HasPrefix(answer, m.prefix)
		result.Head = strings.Contains(answer, m.head)
		result.Middle = strings.Contains(answer, m.middle)
		result.Tail = strings.Contains(answer, m.tail)
	}
	if output > outputLimit {
		result.Status = "output_overrun"
		result.Tokens = max(total, input+output)
		result.ExcessOutput = output - outputLimit
	}
	return result
}

// A missing usage is unknown. The scheduler keeps the full reservation in
// that case. OpenAI counts cached input inclusively, native Claude does not.
func capabilityReportedUsage(response gjson.Result) (int, int, int, bool) {
	usage := response.Get("usage")
	if metadata := response.Get("usageMetadata"); metadata.Exists() {
		usage = metadata
	}
	// The entire synthetic request fits in 2 MiB with room for the short
	// reply. An impossible counter must neither exhaust the daily budget
	// nor authorize a second request. Bound individual and combined counts.
	const maxUsage = 2 << 20
	valid := true
	count := func(path string) int {
		v := usage.Get(path)
		if !v.Exists() {
			return 0
		}
		if v.Type != gjson.Number {
			valid = false
			return 0
		}
		n, err := strconv.Atoi(v.Raw)
		if err != nil || n < 0 || n > maxUsage {
			valid = false
			return 0
		}
		return n
	}
	prompt := count("promptTokenCount")
	toolInput := count("toolUsePromptTokenCount")
	input := max(count("prompt_tokens"), count("input_tokens"), prompt+toolInput)
	if response.Get("content").IsArray() && usage.Get("input_tokens").Exists() {
		input += count("cache_read_input_tokens") + max(count("cache_creation_input_tokens"),
			count("cache_creation.ephemeral_5m_input_tokens")+count("cache_creation.ephemeral_1h_input_tokens"))
	}
	total := max(count("total_tokens"), count("totalTokenCount"))
	candidates, thoughts := count("candidatesTokenCount"), count("thoughtsTokenCount")
	// Some compatible providers include thoughts in candidates. Only trust
	// that interpretation when the complete usage arithmetic supports it.
	gemini := candidates + thoughts
	if prompt > 0 && thoughts > 0 && candidates >= thoughts && prompt+toolInput+candidates == total {
		gemini = candidates
	}
	output := max(count("completion_tokens"), count("output_tokens"), gemini)
	if input > toolInput {
		output = max(output, total-input)
	}
	if input > toolInput && output > 0 {
		total = max(total, input+output)
	} else if total <= max(input, output) {
		// A completed marker reply contains both an input and an output.
		// A conflicting total cannot be used to refund the reservation.
		total = 0
	}
	return input, output, total, valid && input+output <= maxUsage && total <= maxUsage
}
