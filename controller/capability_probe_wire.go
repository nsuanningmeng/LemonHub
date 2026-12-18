package controller

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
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
func (m capabilityMarkers) validRequest(data []byte, model, protocol string) bool {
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
			if !ok || capField != "" || config["maxOutputTokens"] != float64(capabilityOutputLimit) {
				return false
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
						case "thinkingLevel", "includeThoughts":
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

// Only inspect the final assistant text. A marker in echoed input, metadata,
// tool arguments or internal reasoning must never be counted as recalled.
func (m capabilityMarkers) evaluate(protocol string, data []byte) capabilitySampleResult {
	result := capabilitySampleResult{Status: "error"}
	// Apply the decoder's depth, width and completion checks first. A
	// malformed reply cannot be used to refund the reservation.
	decoded, ok := service.DecodeCapabilityAnswer(protocol, data, false)
	if !ok || len(decoded.Tools) != 0 {
		return result
	}
	result.InputTokens, result.Tokens = capabilityReportedUsage(gjson.ParseBytes(data))
	answer := strings.TrimSpace(decoded.Text)
	result.Status = "ok"
	result.Instruction = strings.HasPrefix(answer, m.prefix)
	result.Head = strings.Contains(answer, m.head)
	result.Middle = strings.Contains(answer, m.middle)
	result.Tail = strings.Contains(answer, m.tail)
	return result
}

// A missing usage is unknown. The scheduler keeps the full reservation in
// that case. OpenAI counts cached input inclusively, native Claude does not.
func capabilityReportedUsage(response gjson.Result) (int, int) {
	usage := response.Get("usage")
	if metadata := response.Get("usageMetadata"); metadata.Exists() {
		usage = metadata
	}
	// Cap malformed provider counters before adding them. A probe has a
	// bounded input and output, so such counts cannot be actual usage.
	count := func(path string) int {
		v := usage.Get(path)
		n, err := strconv.Atoi(v.Raw)
		if err != nil || n < 0 || n > 100_000_000 {
			return 0
		}
		return n
	}
	input := max(count("prompt_tokens"), count("input_tokens"), count("promptTokenCount"))
	if response.Get("content").IsArray() && usage.Get("input_tokens").Exists() {
		input += count("cache_read_input_tokens") + max(count("cache_creation_input_tokens"),
			count("cache_creation.ephemeral_5m_input_tokens")+count("cache_creation.ephemeral_1h_input_tokens"))
	}
	total := max(count("total_tokens"), count("totalTokenCount"))
	output := max(count("completion_tokens"), count("output_tokens"), count("candidatesTokenCount")+count("thoughtsTokenCount"))
	if input > 0 && output > 0 {
		total = max(total, input+output)
	}
	return input, total
}
