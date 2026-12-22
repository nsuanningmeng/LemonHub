package toolcompat

import (
	"errors"
	"math"
	"strconv"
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
	err := checkArguments(p.parameters[name], args)
	if err == ErrInvalidCall {
		p.failure("invalid_arguments")
	}
	return err
}

func checkArguments(schema []byte, args string) error {
	if len(args) > MaxCallBytes {
		return ErrResponseTooLarge
	}
	if common.UnmarshalJsonStr(args, &struct{}{}) != nil || !validArguments(schema, gjson.Parse(args)) {
		return ErrInvalidCall
	}
	return nil
}

func validArguments(schema []byte, args gjson.Result) bool {
	if !args.IsObject() || CheckResponseValues(args) != nil || !unambiguousArguments(args, 0) {
		return false
	}
	if len(schema) == 0 {
		return true
	}
	if len(schema) > MaxCallBytes {
		return false
	}
	remaining := 4 * MaxCallBytes
	return matchesParameters(args, gjson.ParseBytes(schema), &remaining)
}

type argumentNumber struct {
	digits   string
	exponent int64
}

// EquivalentFunctionArguments compares complete JSON inputs across streaming
// frames. Validate both encodings before mapping keys, even when only the final
// snapshot will be checked against the declared parameter schema.
func EquivalentFunctionArguments(before, after string) bool {
	return checkArguments(nil, before) == nil && checkArguments(nil, after) == nil &&
		argumentValueMatches(gjson.Parse(before), gjson.Parse(after), false)
}

// SearchArgumentsMatch compares bounded, duplicate-free object snapshots.
// A provider can add fields and finish a string in an in-progress item.
// Completed inputs must agree on every value, including exact numeric IDs.
func SearchArgumentsMatch(before, after string, partial bool) bool {
	left, right := gjson.Parse(before), gjson.Parse(after)
	if !left.IsObject() || !right.IsObject() {
		return false
	}
	return argumentValueMatches(left, right, partial)
}

func argumentValueMatches(before, after gjson.Result, partial bool) bool {
	if before.Type != after.Type {
		return false
	}
	if before.Raw == after.Raw {
		return true
	}
	switch before.Type {
	case gjson.String:
		return before.Str == after.Str || partial && strings.HasPrefix(after.Str, before.Str)
	case gjson.Number:
		n := parameterNumber(before)
		return n.digits != "" && n == parameterNumber(after)
	case gjson.JSON:
		if before.IsArray() && after.IsArray() {
			left, right := before.Array(), after.Array()
			if len(left) != len(right) {
				return false
			}
			for i := range left {
				if !argumentValueMatches(left[i], right[i], false) {
					return false
				}
			}
			return true
		}
		if !before.IsObject() || !after.IsObject() {
			return false
		}
		left, right := before.Map(), after.Map()
		if !partial && len(left) != len(right) {
			return false
		}
		for key, value := range left {
			next, ok := right[key]
			if !ok || !argumentValueMatches(value, next, partial) {
				return false
			}
		}
		return true
	}
	return false
}

// Compare the original JSON digits. A float64 can round a fraction to an
// integer or equate two different IDs. Never expand a supplied exponent.
func parameterNumber(value gjson.Result) argumentNumber {
	if value.Type != gjson.Number || math.IsInf(value.Num, 0) {
		return argumentNumber{}
	}
	digits := strings.TrimPrefix(value.Raw, "-")
	var exponent int64
	if i := strings.IndexAny(digits, "eE"); i >= 0 {
		var err error
		exponent, err = strconv.ParseInt(digits[i+1:], 10, 32)
		if err != nil {
			return argumentNumber{}
		}
		digits = digits[:i]
	}
	if whole, fraction, ok := strings.Cut(digits, "."); ok {
		exponent -= int64(len(fraction))
		digits = whole + fraction
	}
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return argumentNumber{digits: "0"}
	}
	significant := strings.TrimRight(digits, "0")
	exponent += int64(len(digits) - len(significant))
	if strings.HasPrefix(value.Raw, "-") {
		significant = "-" + significant
	}
	return argumentNumber{digits: significant, exponent: exponent}
}

func matchesParameterType(value gjson.Result, number argumentNumber, kind string) bool {
	switch strings.ToLower(kind) {
	case "object":
		return value.IsObject()
	case "array":
		return value.IsArray()
	case "string":
		return value.Type == gjson.String
	case "integer":
		return number.digits != "" && number.exponent >= 0
	case "number":
		return number.digits != ""
	case "boolean":
		return value.Type == gjson.True || value.Type == gjson.False
	case "null":
		return value.Type == gjson.Null
	default:
		return true
	}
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
	number := parameterNumber(value)
	kind := schema.Get("type")
	if kind.IsArray() {
		match := false
		kind.ForEach(func(_, option gjson.Result) bool {
			match = matchesParameterType(value, number, option.Str)
			return !match
		})
		if !match {
			return false
		}
	} else if !matchesParameterType(value, number, kind.Str) {
		return false
	}
	if enum := schema.Get("enum"); enum.IsArray() {
		match := false
		enum.ForEach(func(_, v gjson.Result) bool {
			if value.Type != v.Type {
				return true
			}
			switch value.Type {
			case gjson.Number:
				match = number.digits != "" && number == parameterNumber(v)
			case gjson.String:
				match = v.Str == value.Str
			default:
				// JSON null and booleans have distinct types. Deep equality
				// for object and array enums is left to the application.
				match = true
			}
			return !match
		})
		if !match {
			return false
		}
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
