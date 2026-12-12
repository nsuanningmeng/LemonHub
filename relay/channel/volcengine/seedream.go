package volcengine

import (
	"errors"
	"mime/multipart"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/tidwall/gjson"
)

// Decomposition can return up to 100 images, including failed entries. A
// single-image reservation cannot safely represent either multi-image mode.
var errMultiImageMode = errors.New("layer_decomposition and sequential_image_generation are not supported by Seedream 5.5")

func unsupportedImageOption(key, value string) bool {
	switch strings.ToLower(key) {
	case "layer_decomposition":
		return value != "false"
	case "sequential_image_generation":
		return value != "disabled" && value != `"disabled"`
	case "layer_decomposition_options", "sequential_image_generation_options":
		return true
	}
	return false
}

// ValidateSeedream55Input catches unsupported modes before conversion can
// silently discard unknown fields and turn them into a single-image request.
func ValidateSeedream55Input(req *dto.ImageRequest, form *multipart.Form) error {
	for key, value := range req.Extra {
		if unsupportedImageOption(key, string(value)) {
			return errMultiImageMode
		}
	}
	if form == nil {
		return nil
	}
	for key, values := range form.Value {
		for _, value := range values {
			if unsupportedImageOption(key, value) {
				return errMultiImageMode
			}
		}
	}
	for key := range form.File {
		if unsupportedImageOption(key, "") {
			return errMultiImageMode
		}
	}
	return nil
}

// ValidateSeedream55Output checks the effective JSON after channel overrides.
// Inspect each occurrence so a duplicate key cannot hide a multi-image mode.
func ValidateSeedream55Output(body gjson.Result) error {
	var unsupported bool
	body.ForEach(func(key, value gjson.Result) bool {
		unsupported = unsupportedImageOption(key.Str, value.Raw)
		return !unsupported
	})
	if unsupported {
		return errMultiImageMode
	}
	background := body.Get("background")
	if background.Exists() && background.Str != "auto" && background.Str != "opaque" && background.Str != "transparent" {
		return errors.New("background must be auto, opaque or transparent")
	}
	format := body.Get("output_format")
	if format.Exists() && format.Str != "png" && format.Str != "jpeg" {
		return errors.New("output_format must be png or jpeg")
	}
	if background.Str == "transparent" && format.Str == "jpeg" {
		return errors.New("transparent background requires PNG output")
	}
	return nil
}
