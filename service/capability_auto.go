package service

import (
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// A passing sample is a lower bound. It is not by itself a reason to reject
// longer traffic. Only confirmed failures above a good control set a ceiling.
func CapabilityProtectionWindow(p model.ChannelCapability) int {
	if p.Strategy == "monitor" {
		return 0
	}
	if p.ContextLimit > 0 {
		return p.ContextLimit
	}
	if p.Strategy != "auto" {
		return p.VerifiedTokens
	}
	if p.ProbeMisses >= 2 && p.ReliableTokens > 0 && p.ProbeBoundary > p.ReliableTokens {
		return p.ReliableTokens
	}
	return 0
}

// Resolve before any request mutation. Use an attempt-local value, never
// publish a derived reminder or a selected key to the shared snapshot.
func ResolveCapabilityProtection(p model.ChannelCapability, req dto.Request, key string, stream bool) (model.ChannelCapability, string) {
	if p.Strategy != "auto" {
		if p.Strategy == "monitor" && p.ReinforceAt == 0 {
			return p, "monitor"
		}
		return p, "manual"
	}
	reason := "unconfirmed"
	limit := CapabilityProtectionWindow(p)
	if p.ContextLimit > 0 {
		reason = "manual"
	} else if p.ProbeKey != key {
		limit, reason = 0, "unverified_key"
	} else if limit > 0 {
		reason = "confirmed_loss"
	}
	p.ContextLimit, p.VerifiedTokens, p.Strategy = limit, 0, "reroute"
	if p.Reminder != "" || p.ReinforceAt > 0 || p.BehaviorMode == "off" {
		return p, reason
	}
	// A user-authored prompt can never cause us to place their text into a
	// higher-privilege role. Only repeat a fixed, public instruction when the
	// entire original privileged field matches one unambiguous constraint.
	threshold := 0
	if p.DeclineTokens > 0 && p.DeclineUntil > time.Now().Unix() && p.DeclineKey == key && p.DeclineStream == stream {
		threshold = p.DeclineTokens
		if limit == 0 {
			reason = "instruction_decline"
		}
	} else if p.ProbeMisses >= 2 && p.ProbeKey == key && p.ProbeBoundary > 0 && p.ReliableTokens > 0 {
		threshold = max(1024, min(p.ProbeBoundary, p.ReliableTokens)*3/4)
	}
	if threshold > 0 {
		p.Reminder = publicInstructionReminder(req, p.UpstreamModel)
		if p.Reminder != "" {
			p.ReinforceAt = threshold
		}
	}
	return p, reason
}

// Chat can place the reminder just before the final user turn. Other formats
// have one privileged field. Appending there keeps it out of user content,
// even on a converter which gathers all system messages at the beginning.
func publicInstructionReminder(req dto.Request, upstream string) string {
	var text string
	switch r := req.(type) {
	case *dto.GeneralOpenAIRequest:
		if r == nil || len(r.Messages) < 2 || len(r.Messages) > maxCapabilityMessages {
			return ""
		}
		role := (&dto.GeneralOpenAIRequest{Model: upstream}).GetSystemRoleName()
		if r.Messages[0].Role != role {
			return ""
		}
		for _, m := range r.Messages[1:] {
			if m.Role == "system" || m.Role == "developer" {
				return ""
			}
		}
		text, _ = r.Messages[0].Content.(string)
	case *dto.ClaudeRequest:
		if r == nil {
			return ""
		}
		text, _ = r.System.(string)
	case *dto.GeminiChatRequest:
		if r == nil || r.SystemInstructions == nil || len(r.SystemInstructions.Parts) != 1 || !plainGeminiPart(r.SystemInstructions.Parts[0]) {
			return ""
		}
		text = r.SystemInstructions.Parts[0].Text
	case *dto.OpenAIResponsesRequest:
		if r == nil || len(r.Instructions) > 512 || common.GetJsonType(r.Input) != "string" || common.Unmarshal(r.Instructions, &text) != nil {
			return ""
		}
	default:
		return ""
	}
	if len(text) > 128 {
		return ""
	}
	switch strings.ToLower(strings.TrimRight(strings.TrimSpace(text), ".。")) {
	case "only output json", "output only json", "return only json", "只输出 json", "只输出json", "仅输出json":
		return "Return only valid JSON."
	case "always answer in english", "always reply in english", "始终用英文回答":
		return "Respond in English only."
	case "always answer in chinese", "always reply in chinese", "始终用中文回答", "始终使用中文回复":
		return "请始终使用中文回答。"
	}
	return ""
}
