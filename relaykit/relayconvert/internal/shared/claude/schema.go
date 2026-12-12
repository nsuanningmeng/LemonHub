package claude

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/shared/toolpolicy"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// FunctionParametersToInputSchema returns function parameters as a Claude
// input_schema, adding type and properties when they are missing or null.
// Otherwise the client's bytes are kept, so the properties keep their order.
// ok is false when parameters are not a JSON object; the result is then an
// empty object schema.
func FunctionParametersToInputSchema(parameters json.RawMessage) (schema json.RawMessage, ok bool) {
	empty := json.RawMessage(`{"type":"object","properties":{}}`)
	switch kitutil.GetJsonType(parameters) {
	case "unknown", "null":
		return empty, true
	case "object":
	default:
		return empty, false
	}
	var fields struct {
		Type       json.RawMessage `json:"type"`
		Properties json.RawMessage `json:"properties"`
	}
	if err := kitutil.Unmarshal(parameters, &fields); err != nil {
		return empty, false
	}
	schema = parameters
	var err error
	if len(fields.Type) == 0 || kitutil.GetJsonType(fields.Type) == "null" {
		if schema, err = sjson.SetRawBytes(schema, "type", []byte(`"object"`)); err != nil {
			return empty, false
		}
	}
	if len(fields.Properties) == 0 || kitutil.GetJsonType(fields.Properties) == "null" {
		if schema, err = sjson.SetRawBytes(schema, "properties", []byte(`{}`)); err != nil {
			return empty, false
		}
	}
	return schema, true
}

// FunctionTool converts both Chat and Responses declarations. A strict schema
// must never be weakened to fit a target that rejects top-level combinations.
func FunctionTool(info convmeta.Meta, source types.RelayFormat, function dto.FunctionRequest) (*dto.Tool, error) {
	schema, ok := FunctionParametersToInputSchema(function.Parameters)
	if !ok && function.Strict != nil && *function.Strict {
		return nil, toolpolicy.Invalid("tools.input_schema")
	}
	root := gjson.ParseBytes(schema)
	if root.Get("oneOf").Exists() || root.Get("anyOf").Exists() || root.Get("allOf").Exists() {
		if function.Strict != nil && *function.Strict {
			return nil, toolpolicy.Invalid("tools.input_schema")
		}
		merged, err := flattenObjectBranches(schema, root)
		if err != nil {
			return nil, toolpolicy.Invalid("tools.input_schema")
		}
		schema = merged
		convmeta.ReportConversionDiagnostic(info, convmeta.ConversionDiagnostic{
			Code: convmeta.DiagnosticClaudeSchemaFlattened, Source: source, Target: types.RelayFormatClaude, Field: "tools.input_schema",
		})
	}
	return &dto.Tool{Name: function.Name, Description: function.Description, InputSchema: schema, Strict: function.Strict}, nil
}

// Keep property order, nested constraints and numeric literals intact. Each
// branch is visited once, including schemas with many variants of the same key.
type objectProperties struct {
	names    []string
	variants map[string][]json.RawMessage
	seen     map[[2]string]bool
}

func newObjectProperties() *objectProperties {
	return &objectProperties{variants: make(map[string][]json.RawMessage), seen: make(map[[2]string]bool)}
}

func (p *objectProperties) include(name string, raw json.RawMessage) {
	identity := [2]string{name, string(raw)}
	if p.seen[identity] {
		return
	}
	if _, exists := p.variants[name]; !exists {
		p.names = append(p.names, name)
	}
	p.seen[identity] = true
	p.variants[name] = append(p.variants[name], raw)
}

func (p *objectProperties) add(object gjson.Result) bool {
	if !object.IsObject() {
		return false
	}
	if kind := object.Get("type"); kind.Exists() && kind.String() != "object" {
		return false
	}
	properties := object.Get("properties")
	if !properties.Exists() {
		return true
	}
	if !properties.IsObject() {
		return false
	}
	valid := true
	properties.ForEach(func(key, value gjson.Result) bool {
		name := key.String()
		// Compact raw JSON without converting integers through float64.
		raw, err := kitutil.Marshal(json.RawMessage(value.Raw))
		if err != nil {
			valid = false
			return false
		}
		p.include(name, raw)
		return true
	})
	return valid
}

func (p *objectProperties) combine(name, keyword string) (json.RawMessage, error) {
	variants := p.variants[name]
	if len(variants) == 1 {
		return variants[0], nil
	}
	return kitutil.Marshal(map[string][]json.RawMessage{keyword: variants})
}

func (p *objectProperties) encode() ([]byte, error) {
	out := []byte{'{'}
	for i, name := range p.names {
		if i > 0 {
			out = append(out, ',')
		}
		key, err := kitutil.Marshal(name)
		if err != nil {
			return nil, err
		}
		out = append(out, key...)
		out = append(out, ':')
		value, err := p.combine(name, "allOf")
		if err != nil {
			return nil, err
		}
		out = append(out, value...)
	}
	return append(out, '}'), nil
}

func objectBranchRequirements(branch gjson.Result) ([]string, bool) {
	// Branch-local references and conditional constraints cannot be moved
	// into the parent. Reject these instead of silently dropping them.
	valid := true
	branch.ForEach(func(key, value gjson.Result) bool {
		switch key.String() {
		case "type", "properties", "required", "description", "title":
		case "additionalProperties":
			valid = value.Type == gjson.False || value.Type == gjson.True
		default:
			valid = false
		}
		return valid
	})
	if !valid {
		return nil, false
	}
	field := branch.Get("required")
	if !field.Exists() {
		return nil, true
	}
	if !field.IsArray() {
		return nil, false
	}
	seen := make(map[string]bool)
	var names []string
	for _, entry := range field.Array() {
		if entry.Type != gjson.String {
			return nil, false
		}
		name := entry.String()
		if !seen[name] {
			names = append(names, name)
			seen[name] = true
		}
	}
	return names, true
}

func flattenObjectBranches(schema json.RawMessage, root gjson.Result) (json.RawMessage, error) {
	props := newObjectProperties()
	if !props.add(root) {
		return nil, toolpolicy.Invalid("tools.input_schema")
	}
	var required []string
	if field := root.Get("required"); field.Exists() {
		if !field.IsArray() || kitutil.UnmarshalJsonStr(field.Raw, &required) != nil {
			return nil, toolpolicy.Invalid("tools.input_schema")
		}
	}
	requiredSet := make(map[string]bool)
	for _, name := range required {
		requiredSet[name] = true
	}
	for _, keyword := range []string{"oneOf", "anyOf", "allOf"} {
		group := root.Get(keyword)
		if !group.Exists() {
			continue
		}
		if !group.IsArray() {
			return nil, toolpolicy.Invalid("tools.input_schema")
		}
		branches := group.Array()
		if len(branches) == 0 {
			return nil, toolpolicy.Invalid("tools.input_schema")
		}

		// A property is required for anyOf/oneOf only when every branch
		// requires it. allOf includes requirements from every branch.
		counts := make(map[string]int)
		var order []string
		// Alternatives belong to their group only. The root, each group
		// and every allOf branch must all constrain a shared property.
		groupProps := props
		if keyword != "allOf" {
			groupProps = newObjectProperties()
		}
		for _, branch := range branches {
			if !groupProps.add(branch) {
				return nil, toolpolicy.Invalid("tools.input_schema")
			}
			names, ok := objectBranchRequirements(branch)
			if !ok {
				return nil, toolpolicy.Invalid("tools.input_schema")
			}
			for _, name := range names {
				if counts[name] == 0 {
					order = append(order, name)
				}
				counts[name]++
			}
		}
		if groupProps != props {
			for _, name := range groupProps.names {
				value, err := groupProps.combine(name, "anyOf")
				if err != nil {
					return nil, err
				}
				props.include(name, value)
			}
		}
		for _, name := range order {
			if !requiredSet[name] && (keyword == "allOf" || counts[name] == len(branches)) {
				requiredSet[name] = true
				required = append(required, name)
			}
		}
		var err error
		schema, err = sjson.DeleteBytes(schema, keyword)
		if err != nil || gjson.GetBytes(schema, keyword).Exists() {
			return nil, toolpolicy.Invalid("tools.input_schema")
		}
	}
	properties, err := props.encode()
	if err != nil {
		return nil, err
	}
	schema, err = sjson.SetRawBytes(schema, "properties", properties)
	if err != nil {
		return nil, err
	}
	if len(required) == 0 {
		return sjson.DeleteBytes(schema, "required")
	}
	encoded, err := kitutil.Marshal(required)
	if err != nil {
		return nil, err
	}
	return sjson.SetRawBytes(schema, "required", encoded)
}
