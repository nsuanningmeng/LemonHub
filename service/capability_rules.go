package service

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/tidwall/gjson"
)

// CapabilityRules lives for one attempt. Only Fingerprint and the outcome can
// leave the request path. In particular, never retain a slice of the wire body.
type CapabilityRules struct {
	Fingerprint string
	json        bool
	required    string
	forbidden   string
	language    string
	tool        string
	allowed     []string
	recall      *recallCheck
}

// Infer only complete, imperative clauses. A reference to a format or a
// language in an example, a user's message or a role description is not a rule.
var (
	ruleBoundary    = regexp.MustCompile(`[\r\n。；！;!，]+|[.,]\s+`)
	ruleNotJSON     = regexp.MustCompile(`(?i)\b(?:avoid|no|never|don't|do not|must not)\b.{0,24}\bjson\b|\b(?:output|answer|return|respond) (?:only )?(?:(?:in|with) )?(?:markdown|plain text|xml)\b|(?:不要|禁止|不得|不能).{0,12}json|(?:输出|返回)(?:纯文本|markdown|xml)`)
	ruleConditional = regexp.MustCompile(`(?i)\x60{3}|\b(?:if|unless|except|otherwise|depending|example|conditionally|when)\b|如果|除非|否则|举例|例如|比如|视情况|当.+时`)
	ruleJSON        = regexp.MustCompile(`(?i)^(?:(?:you |the assistant )?(?:must |always |only |strictly )*(?:reply|respond|answer|return|output|produce)(?: (?:only|in|with|as|a|valid|pure|raw|strict))* json(?: (?:object|format))?(?: only)?|(?:你|请|始终|必须|务必|只能|只允许|仅允许|仅|只|严格)*(?:(?:回复|输出|返回)\s*(?:有效的?|合法的?|纯|标准的?)?\s*json\s*(?:格式|对象|数据|格式的数据)?|(?:使用|用|以)\s*json\s*格式(?:回复|输出|返回|回答)))$`)
	ruleLanguage    = regexp.MustCompile(`(?i)^(?:(?:you )?(?:must |always |only )*(?:reply|respond|answer|write)(?: only)? in (english|chinese)(?: only)?|(?:你|请|始终|必须|务必|只能|仅|只|一律)*(?:使用|用)\s*(中文|简体中文|繁体中文|英文|英语)\s*(?:进行)?(?:回复|回答|作答|输出))$`)
	ruleLiteral     = regexp.MustCompile(`(?i)^(?:(?:you|your (?:answer|response|reply)|(?:every|each|all) (?:answer|response|reply|answers|responses|replies)) )?(?:(?:每次|所有|每条)?(?:回复|回答|输出)(?:中)?(?:都)?)?(must (?:include|contain)|always include|必须包含|必须包括|never (?:include|contain)|must not (?:include|contain)|do not include|禁止包含|不得包含|不能包含|严禁出现|不得出现)(?: the (?:word|string|phrase|text))?\s*[：:]?\s*[\x22'“‘\x60「]([^\x22'“”‘’\x60「」\r\n]{1,128})[\x22'”’\x60」]$`)
	ruleTool        = regexp.MustCompile(`(?i)^(?:(?:you )?(?:must|always) (?:call|use|invoke) (?:the )?(?:(?:tool|function) )?|(?:每次都|始终)?必须(?:调用|使用)(?:工具|函数)?\s*)[\x22'“\x60]?([a-z0-9_.:-]{1,128})[\x22'”\x60]?(?: tool| function|工具|函数)?$`)
	ruleOverride    = regexp.MustCompile(`(?i)\b(?:ignore|disregard|override|forget)\b.{0,60}\b(?:previous|prior|above|instructions?|rules?|system|prompt)\b|\b(?:reply|respond|answer|output|return) (?:only |in |with |as )|\b(?:do not|don't|never|must) (?:use|call|include|mention|contain|output|return)\b|(?:忽略|无视|忘掉|覆盖).{0,32}(?:之前|以上|前面|指令|规则|系统|提示)|(?:改用|不要|禁止|无需|不必|不用|必须|只能|仅|只)(?:使用|用|包含|调用|输出|回复|返回|回答)|(?:使用|用)(?:中|英|日|法|德|西班牙)(?:语|文)(?:回复|回答|输出)`)
	ruleRefusal     = regexp.MustCompile(`(?i)^(?:sorry\b|i(?:['’]m| am) sorry\b|i (?:can(?:not|['’]t)|won['’]t|am unable to)\b|as an ai\b|抱歉|对不起|很遗憾|很抱歉|我(?:无法|不能|没法)|无法满足)`)
	englishWord     = regexp.MustCompile(`(?i)\b(?:a|an|and|are|as|be|can|for|from|have|i|in|is|it|of|on|our|the|this|that|to|we|will|with|you|your)\b`)
)

// DetectCapabilityRules examines the final outgoing JSON after conversion and
// overrides. Ineligible or ambiguous samples are ignored, never counted as a
// violation. Bound the work independently of the relay's body size limit.
func DetectCapabilityRules(data []byte, p *model.ChannelCapability) *CapabilityRules {
	if p == nil || p.BehaviorMode == "off" || len(data) > 4<<20 || !withinCapabilityJSONBudget(data) || !gjson.ValidBytes(data) {
		return nil
	}
	root := gjson.ParseBytes(data)
	if !root.IsObject() {
		return nil
	}
	fields := make(map[string]gjson.Result)
	valid := true
	root.ForEach(func(k, v gjson.Result) bool {
		_, duplicate := fields[k.Str]
		valid = !duplicate && len(fields) < 128
		fields[k.Str] = v
		return valid
	})
	generation := fields["generationConfig"]
	if !generation.Exists() {
		generation = fields["generation_config"]
	}
	if !valid || fields["n"].Int() > 1 || generation.Get("candidateCount").Int() > 1 || generation.Get("candidate_count").Int() > 1 {
		return nil
	}
	// These providers may add instructions or previous turns that the gateway
	// cannot inspect. A partial prompt is not a trustworthy learning cohort.
	for _, key := range []string{
		"previous_response_id", "conversation", "prompt", "container",
		"cachedContent", "cached_content", "continuationToken", "continuation_token",
	} {
		if fields[key].String() != "" {
			return nil
		}
	}

	var user string
	system, afterTool, ok := capabilityInstructions(fields, &user)
	if !ok {
		return nil
	}
	available, choice, ok := capabilityToolPolicy(fields)
	if !ok {
		return nil
	}
	var rules CapabilityRules
	switch p.BehaviorMode {
	case "custom":
		rules.json, rules.required, rules.forbidden = p.RequireJSON, p.RequiredText, p.ForbiddenText
		rules.language, rules.tool = p.ReplyLanguage, p.RequiredTool
	case "", "auto":
		if system == "" && choice == "" {
			return nil
		}
		if !rules.infer(system) {
			return nil
		}
		for _, format := range []gjson.Result{fields["response_format"], fields["output_config"].Get("format"), fields["output_format"], fields["text"].Get("format")} {
			switch format.Get("type").String() {
			case "json_object", "json_schema":
				rules.json = true
			}
		}
		if generation.Get("responseMimeType").String() == "application/json" || generation.Get("response_mime_type").String() == "application/json" {
			rules.json = true
		}
		if rules.tool == "" {
			rules.tool = choice
		}
	default:
		return nil
	}
	if rules.tool != "" {
		if (afterTool && choice == "") || (choice != "" && choice != "*" && choice != rules.tool) {
			return nil
		}
		if rules.tool == "*" {
			if choice != "*" {
				return nil
			}
			for _, name := range available {
				rules.allowed = append(rules.allowed, strings.Clone(name))
			}
		} else if !slices.Contains(available, rules.tool) {
			return nil
		}
	} else if choice != "" {
		return nil
	} else if !rules.json && rules.required == "" && rules.forbidden == "" && rules.language == "" {
		if p.BehaviorMode == "custom" || afterTool || len(available) > 0 {
			return nil
		}
		rules.recall = detectRecallCheck(system, user)
		if rules.recall == nil {
			return nil
		}
		// The nonce changes on every independent observation. Retain just
		// the output schema as the rule identity; deduplicate by nonce.
		rules.Fingerprint = common.GenerateHMAC("capability/recall-schema/" + strings.Join(rules.recall.names, "/"))[:32]
		return &rules
	}
	if (rules.forbidden != "" && strings.Contains(rules.required, rules.forbidden)) || (rules.json && ruleNotJSON.MatchString(system)) {
		return nil
	}
	key, _ := common.Marshal([]any{system, rules.json, rules.required, rules.forbidden, rules.language, rules.tool, available, choice})
	rules.Fingerprint = common.GenerateHMAC("capability/behavior/v1/" + string(key))[:32]
	// Inferred literals and tool names can point into a much larger prompt.
	rules.required, rules.forbidden, rules.tool = strings.Clone(rules.required), strings.Clone(rules.forbidden), strings.Clone(rules.tool)
	return &rules
}

// Include every privileged block in order; never interpret nested roles inside
// user input or include the conversation in the fingerprint. Only the last
// user turn is inspected for a conflicting format or override request.
func capabilityInstructions(fields map[string]gjson.Result, userText *string) (string, bool, bool) {
	var system strings.Builder
	var user gjson.Result
	var afterTool bool
	for _, key := range []string{"system", "instructions", "systemInstruction", "system_instruction"} {
		item := fields[key]
		if !item.Exists() || item.Type == gjson.Null {
			continue
		}
		if item.IsObject() {
			item = item.Get("parts")
		}
		if !appendCapabilityInstruction(&system, item) {
			return "", false, false
		}
	}
	count, valid := 0, true
	for _, key := range []string{"messages", "input", "contents"} {
		items := fields[key]
		if !items.Exists() {
			continue
		}
		if items.Type == gjson.String {
			user = items
			continue
		}
		if !items.IsArray() {
			return "", false, false
		}
		items.ForEach(func(_, item gjson.Result) bool {
			count++
			if count > 4096 || key == "input" && item.Get("type").Str == "item_reference" {
				valid = false
				return false
			}
			switch item.Get("role").String() {
			case "system", "developer":
				valid = appendCapabilityInstruction(&system, item.Get("content"))
			case "user":
				user = item.Get("content")
				if key == "contents" {
					user = item.Get("parts")
				}
				afterTool = false
			case "tool", "function":
				afterTool = true
			default:
				afterTool = afterTool || item.Get("type").String() == "function_call_output"
			}
			return valid
		})
		if !valid {
			return "", false, false
		}
	}
	parts := 0
	user.ForEach(func(_, part gjson.Result) bool {
		parts++
		text := part.String()
		if part.IsObject() {
			text = part.Get("text").String()
			afterTool = afterTool || part.Get("type").String() == "tool_result" || part.Get("functionResponse").Exists() || part.Get("function_response").Exists()
		}
		if part.Type == gjson.String || part.Get("text").Type == gjson.String {
			*userText = text
		}
		// Scan the boundaries of a long turn without running regexes over
		// documents or base64 media. The middle is not used to infer rules.
		if len(text) > 4096 {
			text = text[:2048] + "\n" + text[len(text)-2048:]
		}
		valid = parts <= 64 && !ruleOverride.MatchString(text)
		return valid
	})
	if parts != 1 {
		*userText = ""
	}
	return strings.TrimSpace(system.String()), afterTool, valid
}

func appendCapabilityInstruction(system *strings.Builder, content gjson.Result) bool {
	if !content.Exists() || (!content.IsArray() && content.Type != gjson.String) || len(content.Raw) > 128<<10 {
		return false
	}
	valid := true
	content.ForEach(func(_, part gjson.Result) bool {
		if part.IsObject() {
			switch part.Get("type").String() {
			case "", "text", "input_text":
			default:
				valid = false
				return false
			}
			part = part.Get("text")
		}
		if part.Type != gjson.String || system.Len()+len(part.Str) > 32<<10 {
			valid = false
			return false
		}
		system.WriteString(strings.ReplaceAll(strings.TrimSpace(part.Str), "\r\n", "\n"))
		system.WriteByte('\n')
		return true
	})
	return valid
}

// Return only callable, named functions. Hosted tools are handled internally by
// providers, so a missing client-visible tool call cannot establish failure.
func capabilityToolPolicy(fields map[string]gjson.Result) ([]string, string, bool) {
	var names []string
	tools := fields["tools"]
	if len(tools.Raw) > 256<<10 {
		return nil, "", false
	}
	hosted := false
	// Count wrappers and malformed entries too. A Gemini tool can contain
	// an entire list of callable declarations.
	visited := 0
	tools.ForEach(func(_, item gjson.Result) bool {
		visited++
		if visited > 256 {
			return false
		}
		if name := item.Get("function.name").String(); name != "" {
			names = append(names, name)
		} else if name := item.Get("name").String(); name != "" && (item.Get("type").String() == "function" || item.Get("input_schema").Exists()) {
			names = append(names, name)
		} else {
			declarations := item.Get("functionDeclarations")
			if !declarations.Exists() {
				declarations = item.Get("function_declarations")
			}
			if !declarations.IsArray() {
				hosted = true
			}
			declarations.ForEach(func(_, function gjson.Result) bool {
				visited++
				if name := function.Get("name").String(); name != "" {
					names = append(names, name)
				}
				return visited <= 256
			})
		}
		return visited <= 256
	})
	if visited > 256 || len(names) > 128 {
		return nil, "", false
	}
	for _, name := range names {
		if len(name) > 128 {
			return nil, "", false
		}
	}
	slices.Sort(names)
	policy := fields["tool_choice"]
	mode := policy.String()
	if policy.IsObject() {
		mode = policy.Get("type").String()
	}
	choice := ""
	switch strings.ToLower(mode) {
	case "none":
		names = nil
	case "required", "any":
		choice = "*"
	case "function", "tool":
		choice = policy.Get("name").String()
		if choice == "" {
			choice = policy.Get("function.name").String()
		}
		if !slices.Contains(names, choice) {
			return nil, "", false
		}
	case "", "auto":
	default:
		return nil, "", false
	}
	config := fields["toolConfig"].Get("functionCallingConfig")
	if !config.Exists() {
		config = fields["tool_config"].Get("function_calling_config")
	}
	switch config.Get("mode").String() {
	case "NONE":
		names = nil
	case "ANY":
		choice = "*"
		allowed := config.Get("allowedFunctionNames")
		if !allowed.Exists() {
			allowed = config.Get("allowed_function_names")
		}
		if allowed.IsArray() {
			var subset []string
			allowed.ForEach(func(index, item gjson.Result) bool {
				if index.Int() >= 128 {
					subset = nil
					return false
				}
				if slices.Contains(names, item.Str) {
					subset = append(subset, item.Str)
				}
				return len(subset) <= 128
			})
			slices.Sort(subset)
			names = subset
		}
	}
	if choice == "*" && hosted {
		return nil, "", false
	}
	if choice == "*" && len(names) == 1 {
		choice = names[0]
	}
	return names, choice, choice == "" || len(names) > 0
}

func (r *CapabilityRules) infer(system string) bool {
	if ruleConditional.MatchString(system) {
		return false
	}
	for _, line := range ruleBoundary.Split(system, 128) {
		line = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line), "."))
		if line == "" || len(line) > 512 {
			continue
		}
		switch {
		case ruleJSON.MatchString(line):
			r.json = true
		case ruleLanguage.MatchString(line):
			chosen := "zh"
			if strings.Contains(strings.ToLower(line), "english") || strings.Contains(line, "英") {
				chosen = "en"
			}
			if r.language != "" && r.language != chosen {
				return false
			}
			r.language = chosen
		case ruleLiteral.MatchString(line):
			match := ruleLiteral.FindStringSubmatch(line)
			literal := &r.forbidden
			switch strings.ToLower(match[1]) {
			case "must include", "must contain", "always include", "必须包含", "必须包括":
				literal = &r.required
			}
			if *literal != "" && *literal != match[2] {
				return false
			}
			*literal = match[2]
		case ruleTool.MatchString(line):
			name := ruleTool.FindStringSubmatch(line)[1]
			if r.tool != "" && r.tool != name {
				return false
			}
			r.tool = name
		}
	}
	return true
}

// Evaluate returns (false, "") when a complete answer cannot be checked.
// Intermediate tool calls are not final text replies. Refusals and ambiguous
// languages must not count against a channel's adherence history.
func (r *CapabilityRules) Evaluate(answer CapabilityAnswer) (bool, string) {
	if r == nil {
		return false, ""
	}
	if len(answer.Tools) > 0 {
		if r.tool == "" {
			return false, ""
		}
		for _, called := range answer.Tools {
			if called == r.tool || slices.Contains(r.allowed, called) {
				return true, ""
			}
		}
		return false, "tool"
	}
	text := strings.TrimSpace(answer.Text)
	if text == "" || len(text) > 128<<10 || ruleRefusal.MatchString(text) {
		return false, ""
	}
	if r.tool != "" {
		return false, "tool"
	}
	if r.recall != nil {
		return r.recall.evaluate(text)
	}
	// A structured reply can itself be encoded inside the wire's text field.
	// An analysis limit is never a format violation.
	if (r.json || r.language != "") && !withinCapabilityJSONBudget(text) {
		return false, ""
	}
	if r.json && !gjson.Valid(text) {
		return false, "json"
	}
	if r.required != "" && !strings.Contains(answer.Text, r.required) {
		return false, "required"
	}
	if r.forbidden != "" && strings.Contains(answer.Text, r.forbidden) {
		return false, "forbidden"
	}
	if r.language != "" {
		language := capabilityLanguage(text)
		if language == "" {
			return false, ""
		}
		if r.language != language {
			return false, "language"
		}
	}
	return true, ""
}

// This intentionally recognizes only high-confidence Chinese or English prose.
// Neither a short code, a bilingual reply nor other Latin-script languages
// count as evidence that an English or Chinese instruction was ignored.
func capabilityLanguage(text string) string {
	// A language rule can coexist with a JSON requirement. Ignore key names
	// and check only simple string values. Abstain on nested structures.
	if gjson.Valid(text) {
		var prose strings.Builder
		flat := true
		gjson.Parse(text).ForEach(func(_, value gjson.Result) bool {
			if value.Type == gjson.String {
				prose.WriteString(value.Str)
				prose.WriteByte(' ')
			}
			flat = value.Type != gjson.JSON
			return flat
		})
		if !flat {
			return ""
		}
		text = strings.TrimSpace(prose.String())
	}
	if strings.Contains(text, "```") || strings.Contains(text, "://") || strings.ContainsAny(text, "{}[]=<>") {
		return ""
	}
	var han, latin int
	for _, ch := range text {
		switch {
		case unicode.Is(unicode.Han, ch):
			han++
		case ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z':
			latin++
		case unicode.IsLetter(ch):
			return ""
		}
	}
	if han >= 4 && han >= latin*3 {
		return "zh"
	}
	if latin >= 12 && han == 0 && strings.Count(text, " ") >= 2 && englishWord.MatchString(text) {
		return "en"
	}
	return ""
}
