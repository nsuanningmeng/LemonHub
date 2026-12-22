package service

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInvalidInlineMediaConversionIsClientError(t *testing.T) {
	const image = "data:image/png;base64,private-data!"
	for _, target := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatGemini} {
		var chat dto.GeneralOpenAIRequest
		require.NoError(t, common.UnmarshalJsonStr(`{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"`+image+`"}}]}]}`, &chat))
		inputs := map[string]any{
			"chat":      &chat,
			"responses": &dto.OpenAIResponsesRequest{Model: "m", Input: []byte(`[{"role":"user","content":[{"type":"input_image","image_url":"` + image + `"}]}]`)},
		}
		if target == types.RelayFormatGemini {
			inputs["markdown"] = &dto.GeneralOpenAIRequest{Model: "m", Messages: []dto.Message{{Role: "user", Content: "![image](" + image + ")"}}}
		}
		for name, request := range inputs {
			t.Run(string(target)+"/"+name, func(t *testing.T) {
				_, err := ConvertRequest(nil, nil, target, request)
				var apiErr *types.NewAPIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
				assert.True(t, types.IsSkipRetryError(apiErr))
				assert.NotContains(t, err.Error(), "private-data")
			})
		}
	}
}
