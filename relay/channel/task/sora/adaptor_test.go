package sora

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSoraBuildRequestBodyReturnsReplayablePassThroughBody(t *testing.T) {
	payload := []byte("opaque-sora-request-body")
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/octet-stream")
	defer common.CleanupBodyStorage(c)

	info := &relaycommon.RelayInfo{}
	body, err := (&TaskAdaptor{}).BuildRequestBody(c, info)
	require.NoError(t, err)
	replayable, ok := body.(common.ReplayableBody)
	require.True(t, ok)

	sent, err := io.ReadAll(body)
	require.NoError(t, err)
	assert.Equal(t, payload, sent)
	assert.EqualValues(t, len(payload), replayable.Size())

	replayBody, err := replayable.NewReader()
	require.NoError(t, err)
	replay, err := io.ReadAll(replayBody)
	require.NoError(t, err)
	require.NoError(t, replayBody.Close())
	assert.Equal(t, payload, replay)
}

func TestSoraMultipartRetryPreservesClientRequestAndSendsEachBoundary(t *testing.T) {
	var input bytes.Buffer
	writer := multipart.NewWriter(&input)
	require.NoError(t, writer.WriteField("model", "alias"))
	require.NoError(t, writer.WriteField("prompt", "quiet pond"))
	part, err := writer.CreateFormFile("input_reference", "pond.png")
	require.NoError(t, err)
	_, err = part.Write([]byte("pond image bytes"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", &input)
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	defer common.CleanupBodyStorage(c)
	service.InitHttpClient()
	received := make(chan *http.Request, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, readErr := io.ReadAll(r.Body)
		assert.NoError(t, readErr)
		request := r.Clone(r.Context())
		request.Body = io.NopCloser(bytes.NewReader(data))
		received <- request
	}))
	defer upstream.Close()
	for _, model := range []string{"sora-2", "sora-2-pro"} {
		adaptor := &TaskAdaptor{}
		info := &relaycommon.RelayInfo{
			ChannelMeta:   &relaycommon.ChannelMeta{ChannelBaseUrl: upstream.URL, UpstreamModelName: model, HeadersOverride: map[string]any{"*": true}},
			TaskRelayInfo: &relaycommon.TaskRelayInfo{},
		}
		adaptor.Init(info)
		body, err := adaptor.BuildRequestBody(c, info)
		require.NoError(t, err)
		resp, err := adaptor.DoRequest(c, info, body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		assert.Equal(t, writer.FormDataContentType(), c.GetHeader("Content-Type"))
		out := <-received
		require.NoError(t, out.ParseMultipartForm(1024))
		require.Equal(t, []string{model}, out.PostForm["model"])
		assert.Equal(t, "quiet pond", out.PostFormValue("prompt"))
		file, header, err := out.FormFile("input_reference")
		require.NoError(t, err)
		assert.Equal(t, "pond.png", header.Filename)
		data, err := io.ReadAll(file)
		require.NoError(t, err)
		require.NoError(t, file.Close())
		require.NoError(t, out.MultipartForm.RemoveAll())
		assert.Equal(t, "pond image bytes", string(data))
	}
}

func TestSoraMalformedMultipartDoesNotBypassModelMapping(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString("truncated"))
	c.Request.Header.Set("Content-Type", "multipart/form-data; boundary=client")
	defer common.CleanupBodyStorage(c)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "mapped"}}
	body, err := (&TaskAdaptor{}).BuildRequestBody(c, info)
	require.Error(t, err)
	assert.Nil(t, body)
}
