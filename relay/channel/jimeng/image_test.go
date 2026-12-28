package jimeng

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

func TestJimengImageCountDoesNotDoubleBillFormats(t *testing.T) {
	for _, tc := range []struct {
		data string
		want float64
	}{
		{`{"image_urls":["https://test/1"," "]}`, 1},
		{`{"image_urls":["https://test/1"],"binary_data_base64":["img"]}`, 1},
		{`{"binary_data_base64":["img","","img2"]}`, 2},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{}
		info.PriceData.UsePrice = true
		info.PriceData.AddOtherRatio("n", 4)
		_, err := jimengImageHandler(c, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":10000,"data":` + tc.data + `}`))}, info)
		require.Nil(t, err)
		assert.Equal(t, tc.want, info.PriceData.OtherRatios()["n"])
	}
}

func TestJimengNoDeliverableImageReturnsErrorBeforeWriting(t *testing.T) {
	for _, body := range []string{
		`{"code":10000,"data":{}}`,
		`{"code":10000,"data":{"image_urls":[" "],"binary_data_base64":[""," "]}}`,
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{}
		info.PriceData.UsePrice = true
		info.PriceData.AddOtherRatio("n", 2)
		usage, err := jimengImageHandler(c, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, info)
		require.NotNil(t, err)
		assert.Equal(t, types.ErrorCodeBadResponseBody, err.GetErrorCode())
		assert.Nil(t, usage)
		assert.False(t, c.Writer.Written())
	}
}
