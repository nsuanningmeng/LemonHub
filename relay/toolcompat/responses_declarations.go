package toolcompat

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unsafe"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/tidwall/gjson"
)

var ErrUnsupportedAdditionalTools = errors.New("this channel cannot preserve Responses additional_tools during protocol conversion")

// Responses namespaces are part of a tool's identity. In particular, an
// unqualified function named exec cannot authorize a custom functions.exec.
type ResponseTool struct {
	Type, Namespace, Name string
}

type ResponseDeclarations struct {
	clients            map[ResponseTool][]byte
	loaded             map[ResponseTool]string // dynamic tool -> client search call ID
	deferred           map[string]bool
	searchDeclared     bool
	hasSearchCatalog   bool
	clientSearchSchema []byte
	implicitFunctions  map[string]bool
	hosted             map[string]bool
	inherited, invalid bool
	restricted         bool
	count              int
	Required, Parallel bool
	singleClientCall   bool
	WebSearchTool      string
}

// Borrow the wire only during the scan. Clone names and schemas so the
// result cannot pin an entire disk-backed multimodal conversation.
func responseJSON(data []byte) gjson.Result {
	return gjson.Parse(unsafe.String(unsafe.SliceData(data), len(data)))
}

// Duplicate decision fields are ambiguous across JSON decoders. Inspect
// only the requested keys without materializing a long conversation.
func responseFields(obj gjson.Result, fields map[string]*gjson.Result) bool {
	valid := true
	obj.ForEach(func(key, value gjson.Result) bool {
		field := fields[key.Str]
		if field == nil {
			return true
		}
		if field.Exists() {
			valid = false
			return false
		}
		*field = value
		return true
	})
	return valid
}

// Only a provider reference can supply an implicit tool catalog. An empty
// object or a scalar such as false must not grant access to arbitrary calls.
func inheritsResponseTools(previous string, conversation, prompt gjson.Result) bool {
	if strings.TrimSpace(previous) != "" || strings.TrimSpace(conversation.Str) != "" {
		return true
	}
	for _, ref := range []gjson.Result{conversation, prompt} {
		var id gjson.Result
		if ref.IsObject() && responseFields(ref, map[string]*gjson.Result{"id": &id}) && strings.TrimSpace(id.Str) != "" {
			return true
		}
	}
	return false
}

func ResponsesRequestTools(req *dto.OpenAIResponsesRequest) *ResponseDeclarations {
	inherited := inheritsResponseTools(req.PreviousResponseID, responseJSON(req.Conversation), responseJSON(req.Prompt))
	return responseDeclarations(responseJSON(req.Tools), responseJSON(req.Input), responseJSON(req.ToolChoice), responseJSON(req.ParallelToolCalls), inherited)
}

func ResponsesWireTools(data []byte) *ResponseDeclarations {
	var tools, input, choice, parallel gjson.Result
	var previous, conversation, prompt gjson.Result
	valid := responseFields(responseJSON(data), map[string]*gjson.Result{
		"tools": &tools, "input": &input, "tool_choice": &choice, "parallel_tool_calls": &parallel,
		"previous_response_id": &previous, "conversation": &conversation, "prompt": &prompt,
	})
	if !valid {
		return &ResponseDeclarations{}
	}
	return responseDeclarations(tools, input, choice, parallel, inheritsResponseTools(previous.Str, conversation, prompt))
}

// HasAdditionalTools reports a scoped catalog whose position would be
// lost when converting to a protocol with only top-level tools.
func HasAdditionalTools(input []byte) bool {
	return additionalTools(responseJSON(input), nil)
}

// Only direct developer items declare additional_tools. For a conversion
// probe (no visitor), also protect the catalog supplied by a client search.
// Loading those definitions requires a separate check of the call/result pair.
func additionalTools(input gjson.Result, visit func(gjson.Result) bool) bool {
	if !input.IsArray() || !strings.Contains(input.Raw, "additional_tools") && !strings.Contains(input.Raw, `\u`) &&
		(visit != nil || !strings.Contains(input.Raw, "tool_search_output")) {
		return false
	}
	found := false
	input.ForEach(func(_, item gjson.Result) bool {
		if !item.IsObject() {
			return true
		}
		itemType := item.Get("type").Str
		if visit == nil && itemType == "tool_search_output" && item.Get("execution").Str == "client" &&
			item.Get("status").Str == "completed" && strings.TrimSpace(item.Get("call_id").Str) != "" &&
			item.Get("tools").IsArray() && item.Get("tools.0").Exists() {
			found = true
			return false
		}
		if itemType != "additional_tools" {
			return true
		}
		var kind, role, tools gjson.Result
		valid := responseFields(item, map[string]*gjson.Result{"type": &kind, "role": &role, "tools": &tools})
		if !valid || role.Str != "developer" || !tools.IsArray() || !tools.Get("0").Exists() {
			return true
		}
		found = true
		return visit != nil && visit(tools)
	})
	return found
}

func responseDeclarations(tools, input, choice, parallel gjson.Result, inherited bool) *ResponseDeclarations {
	d := &ResponseDeclarations{
		Parallel:   parallel.Type == gjson.Null || parallel.Type == gjson.True,
		restricted: choice.Str == "none" || choice.IsObject(),
	}
	if choice.Str == "none" || len(choice.Raw) > 64<<10 || !unambiguousArguments(choice, 0) ||
		choice.Type != gjson.Null && !choice.IsObject() && choice.Str != "auto" && choice.Str != "required" {
		return d
	}
	d.inherited = inherited
	d.Required = choice.Str == "required"
	remaining := maxPromptToolBytes
	add := func(list gjson.Result) bool {
		if !list.IsArray() {
			return true
		}
		remaining -= len(list.Raw)
		if remaining < 0 {
			return false
		}
		d.add(list, "", "")
		return !d.invalid
	}
	if add(tools) {
		additionalTools(input, add)
	}
	if remaining >= 0 && !d.invalid {
		d.addSearchResults(input, remaining)
	}
	if remaining < 0 || d.invalid {
		// Do not authorize a prefix of an oversized catalog.
		return &ResponseDeclarations{Required: d.Required}
	}
	// Codex defaults an omitted namespace to "functions". Determine
	// uniqueness before tool_choice can hide a competing declaration.
	if len(d.implicitFunctions) != 0 {
		for key := range d.clients {
			if key.Namespace != "functions" {
				delete(d.implicitFunctions, key.Name)
			}
		}
	}
	allClients := d.clients
	// Preserve the existence of a client search even if a channel's
	// forced tool_choice selects only a different tool.
	_, clientSearch := allClients[ResponseTool{Type: "tool_search"}]
	d.hasSearchCatalog = clientSearch || len(d.loaded) != 0
	if choice.IsObject() {
		selected := make(map[ResponseTool][]byte)
		hosted := make(map[string]bool)
		selectTool := func(_, tool gjson.Result) bool {
			key := ResponseTool{Type: responseToolType(tool.Get("type").Str), Name: tool.Get("name").Str, Namespace: tool.Get("namespace").Str}
			if nested := tool.Get("function.name").Str; key.Type == "function" && nested != "" {
				if key.Name != "" && key.Name != nested {
					return true
				}
				key.Name = nested
			}
			execution := tool.Get("execution").Str
			if kind := key.Type + "_call"; d.AllowsHostedCall(kind) && execution != "client" {
				hosted[kind] = true
				if key.Type != "tool_search" || execution == "server" {
					return true
				}
			}
			if key.Type == "tool_search" && execution != "" && execution != "client" {
				return true
			}
			if schema, ok := d.clients[key]; ok || d.Inherits() {
				selected[ResponseTool{Type: strings.Clone(key.Type), Name: strings.Clone(key.Name), Namespace: strings.Clone(key.Namespace)}] = schema
			}
			return len(selected) <= maxNativeTools
		}
		if choice.Get("type").Str == "allowed_tools" {
			if nested := choice.Get("allowed_tools"); nested.IsObject() {
				choice = nested
			}
			mode := choice.Get("mode").Str
			if mode != "required" && mode != "auto" {
				return &ResponseDeclarations{}
			}
			d.Required = mode == "required"
			if list := choice.Get("tools"); list.IsArray() {
				list.ForEach(selectTool)
			}
		} else {
			selectTool(gjson.Result{}, choice)
			d.Required, d.Parallel = true, false
		}
		if len(selected) > maxNativeTools {
			return &ResponseDeclarations{}
		}
		d.clients, d.hosted, d.inherited = selected, hosted, false
	}
	// A deferred top-level function may be called in its own namespace.
	// Apply this alias only to a selected definition and never shadow
	// an explicit scope, even one excluded by tool_choice.
	for name := range d.deferred {
		bare := ResponseTool{Type: "function", Name: name}
		scoped := ResponseTool{Type: "function", Name: name, Namespace: name}
		_, explicit := allClients[scoped]
		if schema, ok := d.clients[bare]; ok && !explicit {
			d.clients[scoped], d.loaded[scoped] = schema, d.loaded[bare]
		}
	}
	return d
}

func responseToolType(kind string) string {
	switch kind {
	case "computer_use_preview":
		return "computer"
	case "web_search_preview", "web_search_preview_2025_03_11", "web_search_2025_08_26":
		return "web_search"
	}
	return kind
}

func (d *ResponseDeclarations) add(tools gjson.Result, namespace, searchID string) {
	tools.ForEach(func(_, tool gjson.Result) bool {
		if !tool.IsObject() {
			return true
		}
		d.count++
		if d.count > maxNativeTools || namespace == "" && (CheckResponseValues(tool) != nil || !unambiguousArguments(tool, 0)) {
			d.invalid = true
			return false
		}
		key := ResponseTool{Type: responseToolType(tool.Get("type").Str), Namespace: namespace}
		if namespace != "" && key.Type != "function" && key.Type != "custom" {
			return true
		}
		// A client result can load callable definitions, never grant
		// hosted search, shell, or another search capability.
		if searchID != "" && key.Type != "function" && key.Type != "custom" && key.Type != "namespace" {
			return true
		}
		switch key.Type {
		case "function", "custom", "namespace":
			key.Name = tool.Get("name").Str
			if strings.TrimSpace(key.Name) == "" {
				return true
			}
			if key.Type == "namespace" {
				if nested := tool.Get("tools"); namespace == "" && nested.IsArray() {
					d.add(nested, strings.Clone(key.Name), searchID)
				}
				return !d.invalid
			}
		case "tool_search":
			d.searchDeclared = true
			execution := tool.Get("execution")
			if execution.Str == "client" {
				break
			}
			if execution.Exists() && execution.Str != "server" {
				return true
			}
			fallthrough
		case "web_search", "file_search", "image_generation", "code_interpreter", "mcp":
			// Both search variants emit web_search_call, but their prices
			// differ. Preserve the existing preview priority when both exist.
			if key.Type == dto.BuildInToolWebSearch {
				if strings.HasPrefix(tool.Get("type").Str, dto.BuildInToolWebSearchPreview) {
					d.WebSearchTool = dto.BuildInToolWebSearchPreview
				} else if d.WebSearchTool == "" {
					d.WebSearchTool = dto.BuildInToolWebSearch
				}
			}
			if d.hosted == nil {
				d.hosted = make(map[string]bool)
			}
			d.hosted[key.Type+"_call"] = true
			return true
		case "computer", "shell", "local_shell", "apply_patch":
		default:
			return true
		}
		params := tool.Get("parameters")
		if key.Type == "custom" {
			// Free-form input has a format in place of a parameter schema.
			// Keep it for conflict detection only.
			params = tool.Get("format")
		}
		if params.Type != gjson.Null && !params.IsObject() {
			return true
		}
		if d.clients == nil {
			d.clients = make(map[ResponseTool][]byte)
		}
		key.Type, key.Name = strings.Clone(key.Type), strings.Clone(key.Name)
		// A later, weaker definition must not erase an earlier constraint.
		var schema []byte
		if params.IsObject() {
			schema = []byte(params.Raw)
		}
		previous, exists := d.clients[key]
		if exists && !bytes.Equal(previous, schema) && (searchID == "" || !equivalentSearchSchema(previous, schema)) {
			d.invalid = true
			return false
		}
		if searchID != "" {
			if d.loaded == nil {
				d.loaded = make(map[ResponseTool]string)
			}
			d.loaded[key] = searchID
			if namespace == "" && key.Type == "function" && tool.Get("defer_loading").Type == gjson.True {
				if d.deferred == nil {
					d.deferred = make(map[string]bool)
				}
				d.deferred[key.Name] = true
			}
			if exists {
				// Reuse the equivalent latest copy so an unusually large
				// original is scanned at most once across repeated results.
				d.clients[key] = schema
				return true
			}
		}
		if key.Namespace == "functions" {
			if d.implicitFunctions == nil {
				d.implicitFunctions = make(map[string]bool)
			}
			_, repeated := d.implicitFunctions[key.Name]
			d.implicitFunctions[key.Name] = !repeated
		}
		d.clients[key] = schema
		return true
	})
}

func (d *ResponseDeclarations) None() bool {
	return !d.inherited && len(d.hosted) == 0 && len(d.clients) == 0
}

func (d *ResponseDeclarations) HasClients() bool {
	return len(d.clients) > 0
}

func hostedResponseCall(kind string) string {
	switch kind {
	case "web_search_call", "file_search_call", "image_generation_call", "code_interpreter_call", "mcp_call", "tool_search_call":
		return kind
	case "mcp_approval_request":
		return "mcp_call"
	}
	return ""
}

func (d *ResponseDeclarations) AllowsHostedCall(kind string) bool {
	key := hostedResponseCall(kind)
	return key != "" && (d.hosted[key] || d.Inherits())
}

// Providers may supply hosted tools implicitly on automatic turns. An
// explicit prohibition, forced choice or allowlist still limits what can run.
func (d *ResponseDeclarations) ForbidsHostedCall(kind string) bool {
	return d.restricted && hostedResponseCall(kind) != "" && !d.AllowsHostedCall(kind)
}

func (d *ResponseDeclarations) Inherits() bool {
	return d.inherited && !d.HasClients()
}

// A channel override must not invent a search result or a new meaning for
// a bare name. Both requests must select the same definition and source.
func (d *ResponseDeclarations) LimitClientTools(req *dto.OpenAIResponsesRequest) {
	if len(d.implicitFunctions) == 0 && !d.hasSearchCatalog {
		return
	}
	original := ResponsesRequestTools(req)
	// A search may start a new sequence of client-side actions. Keep
	// both sides' selection and cardinality constraints on these turns.
	if d.hasSearchCatalog {
		d.Parallel = d.Parallel && original.Parallel
		d.Required = d.Required || original.Required
		if original.restricted {
			d.restricted, d.inherited = true, false
			for kind := range d.hosted {
				if !original.AllowsHostedCall(kind) {
					delete(d.hosted, kind)
				}
			}
			for key := range d.clients {
				if _, ok := original.clients[key]; !ok {
					delete(d.clients, key)
				}
			}
		}
	}
	// Channel overrides can relax parallel_tool_calls or replace a
	// forced choice. Neither should multiply a client's implicit call.
	d.singleClientCall = !original.Parallel
	for key, schema := range d.clients {
		if key.Type == "tool_search" {
			source, ok := original.clients[key]
			if !ok {
				delete(d.clients, key)
				d.inherited = false
			} else if !bytes.Equal(source, schema) {
				// A channel may narrow the schema, but the client must
				// still be able to execute the returned search.
				d.clientSearchSchema = source
			}
			continue
		}
		implicit := key.Namespace == "functions" && d.implicitFunctions[key.Name]
		searchID := d.loaded[key]
		if !implicit && searchID == "" {
			continue
		}
		source, ok := original.clients[key]
		if ok && !bytes.Equal(source, schema) {
			if searchID != "" {
				ok = equivalentSearchSchema(source, schema)
			} else {
				// Marshaling a request compacts raw JSON and escapes HTML.
				before, err := common.Marshal(json.RawMessage(source))
				after, wireErr := common.Marshal(json.RawMessage(schema))
				ok = err == nil && wireErr == nil && bytes.Equal(before, after)
			}
		}
		if searchID != "" && (!ok || searchID != original.loaded[key]) {
			delete(d.clients, key)
			d.inherited = false
		}
		if implicit && (!ok || !original.implicitFunctions[key.Name]) {
			delete(d.implicitFunctions, key.Name)
		}
	}
}

// AllowsParallel also applies the original client limit to calls whose
// identity depends on an implicit scope.
func (d *ResponseDeclarations) AllowsParallel(key ResponseTool, implicit bool) bool {
	if !d.Parallel || !d.singleClientCall {
		return d.Parallel
	}
	resolved, ok := d.Resolve(key)
	return ok && !implicit && resolved == key
}

// Resolve returns the declared identity for validation only. Preserve the
// wire name verbatim, including dots, and never infer a non-default scope.
func (d *ResponseDeclarations) Resolve(key ResponseTool) (ResponseTool, bool) {
	if _, ok := d.clients[key]; ok || d.Inherits() {
		return key, true
	}
	if key.Namespace != "" || !d.implicitFunctions[key.Name] {
		return key, false
	}
	key.Namespace = "functions"
	_, ok := d.clients[key]
	return key, ok
}

func (d *ResponseDeclarations) Allows(key ResponseTool) bool {
	_, ok := d.Resolve(key)
	return ok
}

func (d *ResponseDeclarations) CheckArguments(key ResponseTool, args string) error {
	key, ok := d.Resolve(key)
	if !ok {
		return ErrToolChoiceViolation
	}
	switch key.Type {
	case "tool_search":
		if len(d.clientSearchSchema) > 0 {
			if err := checkArguments(d.clientSearchSchema, args); err != nil {
				return err
			}
		}
	case "computer", "shell", "local_shell", "apply_patch":
		// These use their own action or operation fields.
		return nil
	case "custom":
		if args == "" {
			return ErrInvalidCall
		}
		return nil
	}
	return checkArguments(d.clients[key], args)
}
