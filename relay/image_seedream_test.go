package relay

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestVolcEngineSeedream55TransparentImage(t *testing.T) {
	service.InitHttpClient()
	const model = "doubao-seedream-5-5-261028"
	assert.Contains(t, GetAdaptor(constant.APITypeVolcEngine).GetModelList(), model)
	for _, tc := range []struct {
		name        string
		background  string
		override    map[string]any
		passthrough bool
		valid       bool
	}{
		{"text to transparent image", "transparent", nil, false, true},
		{"automatic background", "auto", nil, true, true},
		{"invalid background", "invalid", nil, true, false},
		{"incompatible mapped format", "transparent", map[string]any{"output_format": "jpeg"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []byte
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/api/v3/images/generations", r.URL.Path)
				got, _ = io.ReadAll(r.Body)
				w.WriteHeader(http.StatusTeapot)
			}))
			defer server.Close()
			raw := []byte(`{"model":"` + model + `","prompt":"a glass cat","background":"` + tc.background + `","size":"1K","output_format":"png"}`)
			c, info := imageOutboundContext(t, raw, constant.ChannelTypeVolcEngine, server.URL, tc.override, tc.passthrough)
			info.OriginModelName = model
			common.SetContextKey(c, constant.ContextKeyOriginalModel, model)
			apiErr := ImageHelper(c, info)
			require.NotNil(t, apiErr)
			if !tc.valid {
				assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
				assert.Empty(t, got)
				return
			}
			require.Equal(t, http.StatusTeapot, apiErr.StatusCode)
			assert.Equal(t, model, gjson.GetBytes(got, "model").String())
			assert.Equal(t, tc.background, gjson.GetBytes(got, "background").String())
			assert.Equal(t, "png", gjson.GetBytes(got, "output_format").String())
		})
	}
}

func TestSeedream55RejectsUnpricedGenerationModes(t *testing.T) {
	service.InitHttpClient()
	const model = "doubao-seedream-5-5-261028"
	for _, tc := range []struct {
		name        string
		options     string
		override    map[string]any
		passthrough bool
	}{
		{"conversion cannot silently discard layers", `,"layer_decomposition":true`, nil, false},
		{"passthrough cannot bypass quantity validation", `,"layer_decomposition":true,"layer_decomposition_options":{"max_images":100}`, nil, true},
		{"channel override cannot enable layers", "", map[string]any{"layer_decomposition": true}, false},
		{"decomposition options after override", "", map[string]any{"layer_decomposition_options": map[string]any{"max_images": 100}}, false},
		{"sequential request", `,"sequential_image_generation":"auto"`, nil, false},
		{"sequential override", "", map[string]any{"sequential_image_generation": "auto"}, true},
		{"sequential options in passthrough", `,"sequential_image_generation_options":{"max_images":15}`, nil, true},
		{"duplicate switch", `,"layer_decomposition":true,"layer_decomposition":false`, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Error("unpriced request reached the provider")
				w.WriteHeader(http.StatusTeapot)
			}))
			defer server.Close()
			raw := []byte(`{"model":"` + model + `","image":"https://example.org/source.png","prompt":"a glass cat"` + tc.options + `}`)
			c, info := imageOutboundContext(t, raw, constant.ChannelTypeVolcEngine, server.URL, tc.override, tc.passthrough)
			info.OriginModelName = model
			common.SetContextKey(c, constant.ContextKeyOriginalModel, model)
			// Deployments often map the public name to an Ark endpoint ID.
			c.Set("model_mapping", `{"`+model+`":"ep-seedream"}`)
			apiErr := ImageHelper(c, info)
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
			assert.Contains(t, apiErr.Error(), "not supported")
		})
	}
}

func TestSeedream55MultipartLayerRequestRejectedBeforeSend(t *testing.T) {
	const model = "doubao-seedream-5-5-261028"
	var input bytes.Buffer
	writer := multipart.NewWriter(&input)
	require.NoError(t, writer.WriteField("model", model))
	require.NoError(t, writer.WriteField("layer_decomposition", "true"))
	require.NoError(t, writer.Close())
	c, info := imageOutboundContext(t, []byte(`{"model":"`+model+`"}`), constant.ChannelTypeVolcEngine, "http://unused.invalid", nil, true)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", &input)
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	info.RelayMode, info.OriginModelName = relayconstant.RelayModeImagesEdits, model
	common.SetContextKey(c, constant.ContextKeyOriginalModel, model)
	apiErr := ImageHelper(c, info)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Contains(t, apiErr.Error(), "layer_decomposition")
}
