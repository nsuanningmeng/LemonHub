package common

import (
	"bytes"
	"unsafe"

	"github.com/tidwall/gjson"
)

// CapabilityResponseHasError checks an already decoded frame whose DTO omits
// the top-level error field. A tool argument named error is ordinary payload.
func CapabilityResponseHasError(data []byte) bool {
	if !bytes.Contains(data, []byte(`"error"`)) {
		return false
	}
	// Borrow the immutable frame for this lookup only. GetBytes would copy
	// the matched value, potentially the entire provider error payload.
	frame := unsafe.String(unsafe.SliceData(data), len(data))
	return gjson.Get(frame, "error").Type != gjson.Null || gjson.Get(frame, "type").Str == "error"
}
