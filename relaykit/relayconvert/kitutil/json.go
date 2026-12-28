// Package kitutil holds the dependency-free helpers shared by the conversion
// kit packages (dto, types, relayconvert). It moved out of the host's common
// package as part of the relaykit extraction; common re-exports these for
// host code.
package kitutil

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unsafe"
)

func Unmarshal(data []byte, v any) error {
	return json.Unmarshal(data, v)
}

// UnmarshalWithNumber keeps arbitrary function arguments and tool results
// lossless across protocols, including numeric IDs outside float64 precision.
func UnmarshalWithNumber(data []byte, v any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(v); err != nil {
		return err
	}
	if len(bytes.Trim(data[decoder.InputOffset():], " \n\r\t")) != 0 {
		return errors.New("unexpected trailing JSON value")
	}
	return nil
}

func UnmarshalJsonStr(data string, v any) error {
	return json.Unmarshal(StringToByteSlice(data), v)
}

func DecodeJson(reader io.Reader, v any) error {
	return json.NewDecoder(reader).Decode(v)
}

// DecodeToolArguments returns a complete JSON object, preserving the original
// digits of numeric IDs and nested values when forwarded to another provider.
func DecodeToolArguments(arguments string) map[string]any {
	data := StringToByteSlice(arguments)
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil || object == nil || len(bytes.TrimSpace(data[decoder.InputOffset():])) != 0 {
		return map[string]any{}
	}
	return object
}

func Marshal(v any) ([]byte, error) {
	return json.Marshal(v)
}

func GetJsonType(data json.RawMessage) string {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return "unknown"
	}
	firstChar := trimmed[0]
	switch firstChar {
	case '{':
		return "object"
	case '[':
		return "array"
	case '"':
		return "string"
	case 't', 'f':
		return "boolean"
	case 'n':
		return "null"
	default:
		return "number"
	}
}

// JsonRawMessageToString returns JSON strings as their decoded value and other JSON values as raw text.
func JsonRawMessageToString(data json.RawMessage) string {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] != '"' {
		return string(trimmed)
	}
	var value string
	if err := Unmarshal(trimmed, &value); err != nil {
		return string(trimmed)
	}
	return value
}

// ObjectMember returns a member of a JSON object exactly as written, or nil
// when the member is missing or null or data is not an object. A decoded map
// encoded again would sort the keys of nested objects, such as the property
// order of a schema.
func ObjectMember(data []byte, key string) json.RawMessage {
	var members map[string]json.RawMessage
	if err := Unmarshal(data, &members); err != nil {
		return nil
	}
	member := members[key]
	if GetJsonType(member) == "null" {
		return nil
	}
	return member
}

func StringToByteSlice(s string) []byte {
	tmp1 := (*[2]uintptr)(unsafe.Pointer(&s))
	tmp2 := [3]uintptr{tmp1[0], tmp1[1], tmp1[1]}
	return *(*[]byte)(unsafe.Pointer(&tmp2))
}

func Any2Type[T any](data any) (T, error) {
	var zero T
	bytes, err := json.Marshal(data)
	if err != nil {
		return zero, err
	}
	var res T
	err = json.Unmarshal(bytes, &res)
	if err != nil {
		return zero, err
	}
	return res, nil
}
