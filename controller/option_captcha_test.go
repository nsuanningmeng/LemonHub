package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGetOptionsIncludesOnlyPublicTurnstileSiteKey(t *testing.T) {
	previous := common.OptionMap
	t.Cleanup(func() { common.OptionMap = previous })
	common.OptionMap = map[string]string{
		"TurnstileSiteKey":   "public-site",
		"TurnstileSecretKey": "private-turnstile",
		"GeetestCaptchaKey":  "private-geetest",
		"OtherSiteKey":       "private-unrelated",
	}
	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	GetOptions(c)
	var body struct{ Data []model.Option }
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
	options := map[string]string{}
	for _, opt := range body.Data {
		options[opt.Key] = opt.Value
	}
	require.NotContains(t, response.Body.String(), "private-")
	require.Equal(t, "public-site", options["TurnstileSiteKey"])
}
