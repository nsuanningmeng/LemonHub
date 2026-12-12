package advancedcustom

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPlaygroundResolvesChatRouteWithoutChangingRequestPath(t *testing.T) {
	info := advancedCustomRelayInfo(&dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{
		{IncomingPath: "/v1/chat/completions", UpstreamPath: "https://upstream.example/chat"},
	}})
	info.RequestURLPath = "/pg/chat/completions?client=1"
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", info.RequestURLPath, nil)
	adaptor := &Adaptor{}
	require.NoError(t, adaptor.resolve(c, info))
	assert.Equal(t, "/pg/chat/completions", c.Request.URL.Path)
	url, err := (&Adaptor{}).GetRequestURL(info)
	require.NoError(t, err)
	assert.Equal(t, "https://upstream.example/chat", url)
}
