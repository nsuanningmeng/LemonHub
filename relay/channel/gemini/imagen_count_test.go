package gemini

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImagenUsesOnlyDeliveredImages(t *testing.T) {
	const body = `{"predictions":[{"bytesBase64Encoded":"first"},{"raiFilteredReason":"blocked"},{"bytesBase64Encoded":"second"},{"bytesBase64Encoded":" "}]}`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{}
	info.PriceData.UsePrice = true
	info.PriceData.AddOtherRatio("n", 4)
	usage, err := GeminiImageHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, err)
	assert.Equal(t, 516, usage.TotalTokens)
	assert.Equal(t, 2.0, info.PriceData.OtherRatios()["n"])
}

func TestImagenNoDeliverableImageReturnsErrorBeforeWriting(t *testing.T) {
	for _, body := range []string{
		`{"predictions":[]}`,
		`{"predictions":[{"raiFilteredReason":"blocked","bytesBase64Encoded":"blocked-image"},{"bytesBase64Encoded":" "}]}`,
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{}
		info.PriceData.UsePrice = true
		info.PriceData.AddOtherRatio("n", 2)
		usage, err := GeminiImageHandler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))})
		require.NotNil(t, err)
		assert.Equal(t, types.ErrorCodeBadResponseBody, err.GetErrorCode())
		assert.Nil(t, usage)
		assert.False(t, c.Writer.Written())
	}
}
