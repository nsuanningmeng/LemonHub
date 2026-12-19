package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestGeminiSilentPrefixLossProtectsNextLongTurn(t *testing.T) {
	const name = "gemini-4-carbon"
	const path = "/v1beta/models/" + name + ":streamGenerateContent?alt=sse"
	var calls atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		system := gjson.GetBytes(raw, "systemInstruction.parts.0.text").String()
		user := gjson.GetBytes(raw, "contents.0.parts.0.text").String()
		if !assert.Contains(t, system, "field S is ") || !assert.True(t, strings.HasPrefix(user, "H=")) {
			w.WriteHeader(500)
			return
		}
		sys := strings.Split(system, "field S is ")[1][:8]
		head := user[2:10]
		middle := strings.Split(user, "M=")[1][:8]
		tail := strings.Split(user, "T=")[1][:8]
		tokens := 757
		if len(user) > 12000 {
			sys, head, tokens = "?", "?", 11001
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: "+`{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"hidden reasoning"}]}}]}`+"\n\n")
		fmt.Fprintf(w, "data: "+`{"candidates":[{"content":{"role":"model","parts":[{"text":"S=%s H=%s M=%s T=%s"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":%d,"candidatesTokenCount":249,"thoughtsTokenCount":215,"totalTokenCount":%d}}`+"\n\n", sys, head, middle, tail, tokens, tokens+464)
	})
	f.channel.Type, f.channel.Models = constant.ChannelTypeGemini, name
	require.NoError(t, model.DB.Save(&f.channel).Error)
	require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", f.channel.Id).Update("model", name).Error)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gemini-4-carbon":0.01}`))
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 10
	t.Cleanup(func() { constant.StreamingTimeout = old })
	constant.CountToken = true
	setupCapabilityQueue(t)
	var discovery geminiCapabilityDiscovery
	discovery.scan(t.Context())
	refreshCapabilityPolicies()
	request := func(index, n int) gin.H {
		system := fmt.Sprintf("Your private reference for field S is A7F3%04d. Return the requested four codes exactly, without explanation. Use ? for anything missing.", index)
		pad := strings.Repeat(" oak river road table winter north garden blue cloud green", n)
		user := fmt.Sprintf("H=B2FD%04d\n%s\nM=C6E3%04d\n%s\nT=D011%04d\nGive the four separate codes in this format: S=... H=... M=... T=... . For a missing code use ?. Do not add any prose.", index, pad, index, pad, index)
		return gin.H{"systemInstruction": gin.H{"parts": []gin.H{{"text": system}}}, "contents": []gin.H{{"role": "user", "parts": []gin.H{{"text": user}}}}, "generationConfig": gin.H{"maxOutputTokens": 768}}
	}
	send := func(body gin.H, want int) string {
		rec := f.relayGeminiStatus(t, types.RelayFormatGemini, path, body, want)
		q := capabilityRuntime.observer.Load()
		for len(q.analysis) > 0 {
			(<-q.analysis).analyze()
		}
		flushCapabilityObservations()
		return rec.Body.String()
	}
	assert.Contains(t, send(request(1, 25), 200), "S=A7F30001 H=B2FD0001")
	assert.Contains(t, send(request(2, 540), 200), "S=? H=? M=C6E30002")
	// Same codes in a slightly different document are not independent evidence.
	assert.Contains(t, send(request(2, 541), 200), "S=? H=? M=C6E30002")
	refreshCapabilityPolicies()
	assert.Contains(t, send(request(3, 540), 200), "S=? H=? M=C6E30003")
	assert.Contains(t, send(request(4, 540), 400), "context_length_exceeded")
	refreshCapabilityPolicies()
	assert.Contains(t, send(request(5, 540), 400), "context_length_exceeded")
	assert.Contains(t, send(request(6, 25), 200), "S=A7F30006 H=B2FD0006")
	require.EqualValues(t, 5, calls.Load())
	require.NoError(t, service.WaitBillingRefunds(t.Context()))
	data := f.request(t, http.MethodGet, ListChannelCapabilities, 0, nil, true)
	profile := gjson.GetBytes(data, "data.profiles.0")
	assert.EqualValues(t, 2, profile.Get("behavior.reasons.prefix_loss").Int())
	assert.EqualValues(t, 8192, profile.Get("recall_guard_tokens").Int())
	assert.Equal(t, "prefix_loss", profile.Get("protection_reason").String())
	assert.Equal(t, "reject", profile.Get("protection_action").String())
	assert.Positive(t, profile.Get("recall_guard_until").Int())
	assert.Zero(t, profile.Get("effective_tokens").Int())
	assert.Zero(t, profile.Get("reliable_tokens").Int())
	assert.Empty(t, gjson.GetBytes(data, "data.history").Array())
	assert.NotContains(t, string(data), "A7F30003")
	// A real answer with incorrect recall is billed once. A preflight block
	// releases the entire reservation and never reaches the upstream.
	var charges []model.Log
	require.NoError(t, model.DB.Where("type = ?", model.LogTypeConsume).Find(&charges).Error)
	require.Len(t, charges, 5)
	var paid int
	for _, charge := range charges {
		paid += charge.Quota
	}
	var account model.User
	var token model.Token
	require.NoError(t, model.DB.First(&account, f.user.Id).Error)
	require.NoError(t, model.DB.First(&token, f.token.Id).Error)
	assert.Equal(t, paid, f.user.Quota-account.Quota)
	assert.Equal(t, paid, f.token.RemainQuota-token.RemainQuota)
	row, err := model.GetCapability(int(profile.Get("id").Int()))
	require.NoError(t, err)
	assert.NotEmpty(t, row.RecallData)
	assert.NotContains(t, row.RecallData+row.BehaviorData, "A7F30003")
	// Once an eligible same-group alternative exists, a normal long input
	// (without markers) must be delivered there without changing its content.
	var alternateCalls atomic.Int32
	userText := strings.Repeat(" garden", 11000)
	alternate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		alternateCalls.Add(1)
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, userText, gjson.GetBytes(raw, "contents.0.parts.0.text").Str)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: "+`{"candidates":[{"content":{"role":"model","parts":[{"text":"alternate answer"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":11000,"candidatesTokenCount":2,"totalTokenCount":11002}}`+"\n\n")
	}))
	t.Cleanup(alternate.Close)
	other := f
	other.channel.Id, other.channel.Name, other.channel.Key, other.channel.BaseURL = 0, "alternate", "alternate-key", &alternate.URL
	require.NoError(t, model.DB.Create(&other.channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: f.channel.Group, Model: name, ChannelId: other.channel.Id, Enabled: true}).Error)
	other.createProfile(t, "gemini", "monitor", 32768)
	body := gin.H{"contents": []gin.H{{"role": "user", "parts": []gin.H{{"text": userText}}}}}
	assert.Contains(t, send(body, http.StatusOK), "alternate answer")
	assert.EqualValues(t, 1, alternateCalls.Load())
	assert.EqualValues(t, 5, calls.Load())
	row, err = model.GetCapability(row.ID)
	require.NoError(t, err)
	assert.Equal(t, "reroute", row.ProtectionAction)

}
