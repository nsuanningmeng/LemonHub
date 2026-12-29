package sora

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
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

func TestSoraDefaultsMatchReservedSeconds(t *testing.T) {
	previous := constant.TaskPricePatches
	constant.TaskPricePatches = []string{"per-call"}
	t.Cleanup(func() { constant.TaskPricePatches = previous })
	for _, tc := range []struct{ name, model, origin, action, seconds, duration, want string }{
		{"official default", "sora-2", "sora-2", "", "", "", "4"},
		{"mapped default", "sora-2-pro", "mapped-model", "", "", "", "4"},
		{"other provider default", "sora-v3-pro", "sora-v3-pro", "", "", "", ""},
		{"explicit seconds", "sora-2", "sora-2", "", "8", "", "8"},
		{"duration already present", "sora-2", "sora-2", "", "", "12", ""},
		{"per call", "sora-2", "per-call", "", "", "", ""},
		{"remix", "sora-2", "sora-2", constant.TaskActionRemix, "", "", ""},
	} {
		for _, multipartBody := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/multipart=%v", tc.name, multipartBody), func(t *testing.T) {
				payload := map[string]string{"model": tc.origin, "prompt": "pond"}
				if tc.seconds != "" {
					payload["seconds"] = tc.seconds
				}
				if tc.duration != "" {
					payload["duration"] = tc.duration
				}
				var buf bytes.Buffer
				contentType := "application/json"
				if multipartBody {
					writer := multipart.NewWriter(&buf)
					for key, value := range payload {
						require.NoError(t, writer.WriteField(key, value))
					}
					require.NoError(t, writer.Close())
					contentType = writer.FormDataContentType()
				} else {
					b, err := common.Marshal(payload)
					require.NoError(t, err)
					buf.Write(b)
				}
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", &buf)
				c.Request.Header.Set("Content-Type", contentType)
				defer common.CleanupBodyStorage(c)
				info := &relaycommon.RelayInfo{OriginModelName: tc.origin, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: tc.model}}
				info.TaskRelayInfo = &relaycommon.TaskRelayInfo{Action: tc.action}
				adaptor := &TaskAdaptor{}
				c.Set("task_request", relaycommon.TaskSubmitReq{Model: tc.origin, Seconds: tc.seconds})
				info.PriceData.ReplaceOtherRatios(adaptor.EstimateBilling(c, info))
				body, err := adaptor.BuildRequestBody(c, info)
				require.NoError(t, err)
				if multipartBody {
					req := httptest.NewRequest(http.MethodPost, "/v1/videos", body)
					req.Header.Set("Content-Type", adaptor.multipartContentType)
					require.NoError(t, req.ParseMultipartForm(1024))
					defer req.MultipartForm.RemoveAll()
					assert.Equal(t, tc.want, req.PostFormValue("seconds"))
					assert.Equal(t, tc.duration, req.PostFormValue("duration"))
				} else {
					b, err := io.ReadAll(body)
					require.NoError(t, err)
					var sent map[string]string
					require.NoError(t, common.Unmarshal(b, &sent))
					assert.Equal(t, tc.want, sent["seconds"])
					assert.Equal(t, tc.duration, sent["duration"])
				}
			})
		}
	}
}
