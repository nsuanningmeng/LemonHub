package toolcompat

import (
	"errors"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

var ErrInvalidCall = errors.New("upstream returned an invalid function call")
var ErrRequiredCall = errors.New("upstream did not return a required function call")

func (p *Policy) failure(reason string) {
	if p.OnObservation != nil {
		p.OnObservation(reason)
	}
	if p.OnFailure != nil {
		p.OnFailure()
	}
}

func (p *Policy) InvalidCall() error {
	p.failure("invalid_call")
	return ErrInvalidCall
}

func (p *Policy) ValidCall() {
	p.validCall = true
}

// A valid tool can precede another malformed call or a failed stream. Publish
// a success only after the handler has joined its scanner and finished delivery.
func (p *Policy) CommitObservation() {
	if p.validCall && p.OnObservation != nil {
		p.validCall = false
		p.OnObservation("")
	}
}

// CheckArguments sees the final assembled arguments, never a partial SSE delta.
// Inspect the original object so integer IDs never round-trip through float64.
func (p *Policy) CheckArguments(name, args string) error {
	if len(args) > MaxCallBytes {
		return ErrResponseTooLarge
	}
	if common.UnmarshalJsonStr(args, &struct{}{}) != nil || !p.validArguments(name, gjson.Parse(args)) {
		p.failure("invalid_arguments")
		return ErrInvalidCall
	}
	return nil
}

func (p *Policy) validArguments(name string, args gjson.Result) bool {
	if !args.IsObject() || CheckResponseValues(args) != nil || !unambiguousArguments(args, 0) {
		return false
	}
	schema := p.parameters[name]
	if len(schema) == 0 {
		return true
	}
	if len(schema) > MaxCallBytes {
		return false
	}
	remaining := 4 * MaxCallBytes
	return matchesParameters(args, gjson.ParseBytes(schema), &remaining)
}

// Check common, unambiguous constraints across Chat and Gemini schemas.
// No external reference resolution, regular expressions or recursive schemas.
// Bound total scans even for many array elements sharing a large item schema.
func matchesParameters(value, schema gjson.Result, remaining *int) bool {
	*remaining -= len(schema.Raw) + len(value.Raw)
	if *remaining < 0 {
		return false
	}
	if value.Type == gjson.Null && schema.Get("nullable").Bool() {
		return true
	}
	if enum := schema.Get("enum"); enum.IsArray() && value.Type == gjson.String {
		match := false
		enum.ForEach(func(_, v gjson.Result) bool {
			match = v.Type == gjson.String && v.Str == value.Str
			return !match
		})
		if !match {
			return false
		}
	}
	switch strings.ToLower(schema.Get("type").Str) {
	case "object":
		if !value.IsObject() {
			return false
		}
	case "array":
		if !value.IsArray() {
			return false
		}
	case "string":
		return value.Type == gjson.String
	case "integer":
		return value.Type == gjson.Number && !math.IsInf(value.Num, 0) && value.Num == math.Trunc(value.Num)
	case "number":
		return value.Type == gjson.Number && !math.IsInf(value.Num, 0)
	case "boolean":
		return value.Type == gjson.True || value.Type == gjson.False
	case "null":
		return value.Type == gjson.Null
	}
	valid := true
	if value.IsArray() {
		if items := schema.Get("items"); items.IsObject() {
			value.ForEach(func(_, item gjson.Result) bool {
				valid = matchesParameters(item, items, remaining)
				return valid
			})
		}
	}
	if value.IsObject() {
		fields := value.Map()
		schema.Get("required").ForEach(func(_, field gjson.Result) bool {
			_, valid = fields[field.Str]
			return valid
		})
		if !valid {
			return false
		}
		schema.Get("properties").ForEach(func(key, property gjson.Result) bool {
			if field, ok := fields[key.Str]; ok {
				valid = matchesParameters(field, property, remaining)
				delete(fields, key.Str)
			}
			return valid
		})
		if len(fields) > 0 && schema.Get("additionalProperties").Type == gjson.False && !schema.Get("patternProperties").Exists() {
			return false
		}
	}
	return valid
}
