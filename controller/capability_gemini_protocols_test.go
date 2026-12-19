package controller

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Drive the client protocol through the selected channel and the production
// conversion pipeline, including provider usage and downstream stream handling.
func (f capabilityFixture) relayGeminiProtocol(t *testing.T, format types.RelayFormat, path string, payload gin.H) *httptest.ResponseRecorder {
	t.Helper()
	return f.relayGeminiStatus(t, format, path, payload, http.StatusOK)
}

func (f capabilityFixture) relayGeminiStatus(t *testing.T, format types.RelayFormat, path string, payload gin.H, status int) *httptest.ResponseRecorder {
	t.Helper()
	body, err := common.Marshal(payload)
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	defer common.CleanupBodyStorage(c)
	user, err := model.GetUserCache(f.user.Id)
	require.NoError(t, err)
	user.WriteContext(c)
	f.token.Group = f.channel.Group
	require.NoError(t, middleware.SetupContextForToken(c, &f.token))
	common.SetContextKey(c, constant.ContextKeyUsingGroup, f.channel.Group)
	common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, &f.channel, f.channel.Models))
	Relay(c, format)
	require.Equal(t, status, rec.Code, "%s: %s", path, rec.Body.String())
	return rec
}

func TestCapabilityGeminiLearnsEachClientProtocolOnFirstRequest(t *testing.T) {
	const name = "gemini-2.5-flash"
	const instruction = "Always respond in JSON."
	routes := []struct {
		protocol                 string
		format                   types.RelayFormat
		path, textPath, terminal string
	}{
		{"gemini", types.RelayFormatGemini, "/v1beta/models/" + name + ":generateContent", "candidates.0.content.parts.0.text", "STOP"},
		{"claude", types.RelayFormatClaude, "/v1/messages", "content.0.text", "event: message_stop"},
		{"chat", types.RelayFormatOpenAI, "/v1/chat/completions", "choices.0.message.content", "data: [DONE]"},
		{"responses", types.RelayFormatOpenAIResponses, "/v1/responses", "output.0.content.0.text", "event: response.completed"},
	}
	var calls atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		if !assert.Less(t, i, 2*len(routes), "only client traffic may reach this provider") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		route := routes[i%len(routes)]
		stream := i >= len(routes)
		action := "generateContent"
		if stream {
			action = "streamGenerateContent"
			assert.Equal(t, "sse", r.URL.Query().Get("alt"))
		}
		assert.True(t, strings.HasSuffix(r.URL.Path, "/models/"+name+":"+action), r.URL.Path)
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		marker := fmt.Sprintf("sample_%d", i)
		assert.Equal(t, instruction, gjson.GetBytes(raw, "systemInstruction.parts.0.text").String(), route.protocol)
		assert.Equal(t, marker, gjson.GetBytes(raw, "contents.0.parts.0.text").String(), route.protocol)
		assert.False(t, gjson.GetBytes(raw, "messages").Exists())

		// Isolate a single instruction miss to the Chat stream. Other clients
		// of this same model must retain their independent successful histories.
		answer := fmt.Sprintf(`{"value":"%s"}`, marker)
		if stream && route.protocol == "chat" {
			answer = marker
		}
		text, err := common.Marshal(answer)
		assert.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "data: "+`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":%s}]}}]}`+"\n\ndata: ", text)
			text = []byte(`""`)
		}
		_, _ = fmt.Fprintf(w, `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":%s}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":%d,"candidatesTokenCount":8,"totalTokenCount":%d}}`+"\n\n", text, 64+i, 72+i)
	})
	// This fixture already owns the isolated database and local HTTP server.
	// Replace its original binding before any capability discovery runs.
	f.channel.Type, f.channel.Models, f.channel.OpenAIOrganization = constant.ChannelTypeGemini, name, nil
	require.NoError(t, model.DB.Model(&f.channel).Select("Type", "Models", "OpenAIOrganization").Updates(f.channel).Error)
	require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", f.channel.Id).Update("model", name).Error)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gemini-2.5-flash":1}`))
	constant.CountToken = true
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 10
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	ctx := context.Background()
	for wave := range 2 {
		stream := wave == 1
		stop := sync.OnceFunc(StartChannelCapabilities())
		t.Cleanup(stop)
		if !stream {
			policies, err := model.ListCapabilityPolicies(ctx)
			require.NoError(t, err)
			require.Len(t, policies, 1)
			require.Equal(t, "gemini", policies[0].Protocol)
			assert.Zero(t, calls.Load())
		}
		for j, route := range routes {
			i := wave*len(routes) + j
			marker := fmt.Sprintf("sample_%d", i)
			path := route.path
			payload := gin.H{"model": name, "stream": stream}
			user := gin.H{"role": "user", "content": marker}
			switch route.format {
			case types.RelayFormatGemini:
				if stream {
					path = "/v1beta/models/" + name + ":streamGenerateContent?alt=sse"
				}
				payload = gin.H{
					"systemInstruction": gin.H{"parts": []gin.H{{"text": instruction}}},
					"contents":          []gin.H{{"role": "user", "parts": []gin.H{{"text": marker}}}},
					"generationConfig":  gin.H{"maxOutputTokens": 128},
				}
			case types.RelayFormatClaude:
				payload["system"], payload["messages"], payload["max_tokens"] = instruction, []gin.H{user}, 128
			case types.RelayFormatOpenAI:
				payload["messages"] = []gin.H{{"role": "system", "content": instruction}, user}
				if stream {
					payload["stream_options"] = gin.H{"include_usage": true}
				}
			case types.RelayFormatOpenAIResponses:
				payload["instructions"], payload["input"] = instruction, marker
			}
			rec := f.relayGeminiProtocol(t, route.format, path, payload)
			require.EqualValues(t, i+1, calls.Load(), route.protocol)
			if stream {
				assert.True(t, rec.Flushed, route.protocol)
				assert.Contains(t, rec.Header().Get("Content-Type"), "text/event-stream")
				assert.Contains(t, rec.Body.String(), marker, route.protocol)
				assert.Contains(t, rec.Body.String(), route.terminal, route.protocol)
			} else {
				assert.Equal(t, fmt.Sprintf(`{"value":"%s"}`, marker), gjson.GetBytes(rec.Body.Bytes(), route.textPath).String(), route.protocol)
			}
		}
		stop()
		policies, err := model.ListCapabilityPolicies(ctx)
		require.NoError(t, err)
		require.Len(t, policies, len(routes), "each protocol's first observation must create or reuse its own registration")
		byProtocol := map[string]model.ChannelCapability{}
		for _, p := range policies {
			byProtocol[p.Protocol] = p
		}
		for j, route := range routes {
			p, ok := byProtocol[route.protocol]
			require.True(t, ok, route.protocol)
			assert.Equal(t, f.channel.Id, p.ChannelID)
			assert.Equal(t, name, p.Model)
			assert.True(t, p.GeminiDefault)
			assert.Equal(t, "auto", p.Strategy)
			assert.Equal(t, "auto", p.BehaviorMode)
			assert.Equal(t, route.protocol == "gemini", p.AutoProbe, route.protocol)
			assert.Zero(t, p.ProbeCount)
			assert.Equal(t, 64+wave*len(routes)+j, p.ObservedTokens, route.protocol)
			assert.EqualValues(t, wave+1, p.Samples, route.protocol)
			saved, err := model.GetCapability(p.ID)
			require.NoError(t, err)
			proof := service.CapabilityProtocolCandidates(saved, nil, time.Now())
			require.Len(t, proof, 1, route.protocol)
			assert.Equal(t, route.protocol, proof[0].Ingress)
			assert.Equal(t, "gemini", proof[0].UpstreamProtocol)
			assert.Equal(t, "relay", proof[0].Source)
			summary := service.CapabilityBehaviorSummary(&saved)
			assert.Equal(t, wave+1, summary.Samples, route.protocol)
			assert.Zero(t, summary.Skipped, route.protocol)
			if stream && route.protocol == "chat" {
				assert.Equal(t, 1, summary.Failures)
				assert.Equal(t, 1, summary.Reasons["json"])
			} else {
				assert.Zero(t, summary.Failures, route.protocol)
			}
			assert.NotContains(t, saved.BehaviorData, "sample_")
		}
		assert.EqualValues(t, (wave+1)*len(routes), calls.Load(), "registration and worker drain must not call upstream")
	}
}
