package common

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

func Unmarshal(data []byte, v any) error {
	return json.Unmarshal(data, v)
}

func UnmarshalJsonStr(data string, v any) error {
	return json.Unmarshal(StringToByteSlice(data), v)
}

func DecodeJson(reader io.Reader, v any) error {
	return json.NewDecoder(reader).Decode(v)
}

// DecodeJsonBody accepts exactly one JSON value, matching Unmarshal's request
// validation when the body is read from disk instead of a byte slice.
func DecodeJsonBody(reader io.Reader, v any) error {
	decoder := json.NewDecoder(reader)
	if err := decoder.Decode(v); err != nil {
		return err
	}
	var extra struct{}
	if err := decoder.Decode(&extra); err != io.EOF {
		if err != nil {
			return err
		}
		return errors.New("multiple JSON values in request body")
	}
	return nil
}

func Marshal(v any) ([]byte, error) {
	return json.Marshal(v)
}

func IndentJson(data []byte) ([]byte, error) {
	var buffer bytes.Buffer
	if err := json.Indent(&buffer, data, "", "  "); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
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

// UnmarshalUniqueObject rejects ambiguous JSON before a request crosses between
// independent protocol/authorization decoders. The caller must bound body size.
func UnmarshalUniqueObject(data []byte, dest any) error {
	if !utf8.Valid(data) {
		return errors.New("expected UTF-8 JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	first, err := dec.Token()
	if err != nil || first != json.Delim('{') {
		return errors.New("expected JSON object")
	}
	if err := checkJSONContainer(dec, '{', 1); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("expected exactly one JSON object")
	}
	strict := json.NewDecoder(bytes.NewReader(data))
	strict.DisallowUnknownFields()
	return strict.Decode(dest)
}

func checkJSONContainer(dec *json.Decoder, kind json.Delim, depth int) error {
	if depth > 64 {
		return errors.New("JSON exceeds maximum depth")
	}
	var keys map[string]struct{}
	if kind == '{' {
		keys = make(map[string]struct{})
	}
	for dec.More() {
		if keys != nil {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok {
				return errors.New("invalid JSON key")
			}
			// encoding/json also matches Unicode simple-fold aliases of struct
			// fields, including long s and the Kelvin sign.
			name = strings.Map(func(r rune) rune {
				for {
					next := unicode.SimpleFold(r)
					if next <= r {
						return next
					}
					r = next
				}
			}, name)
			if _, duplicate := keys[name]; duplicate {
				return errors.New("duplicate JSON key")
			}
			keys[name] = struct{}{}
		}
		value, err := dec.Token()
		if err != nil {
			return err
		}
		if d, ok := value.(json.Delim); ok {
			if err := checkJSONContainer(dec, d, depth+1); err != nil {
				return err
			}
		}
	}
	_, err := dec.Token()
	return err
}
