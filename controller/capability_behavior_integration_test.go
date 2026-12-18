package controller

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func (f capabilityFixture) behaviorChat(t *testing.T, system, input string, stream bool) string {
	t.Helper()
	request := gin.H{"model": f.channel.Models, "messages": []gin.H{
		{"role": "system", "content": system},
		{"role": "user", "content": input},
	}}
	if stream {
		request["stream"] = true
		request["stream_options"] = gin.H{"include_usage": true}
	}
	raw, err := common.Marshal(request)
	require.NoError(t, err)
	response, _ := runProtocolConversionRelay(t, f.user, f.token, f.channel, "/v1/chat/completions", string(raw), types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	if stream {
		assert.True(t, response.Flushed)
		assert.Contains(t, response.Header().Get("Content-Type"), "text/event-stream")
	}
	return response.Body.String()
}

func TestCapabilityBehaviorDefaultLearnsFromNormalTrafficOnly(t *testing.T) {
	const system = "Always respond in JSON."
	const badChoice = `{"message":{"role":"assistant","content":"PRIVATE_TEXT"},"finish_reason":"stop"}`
	cases := []struct {
		input, choice string
		tokens        int
	}{
		{"PRIVATE_SUCCESS", `{"message":{"role":"assistant","content":"{\"value\":\"PRIVATE_VALUE\"}"},"finish_reason":"stop"}`, 32},
		{"PRIVATE_FAILURE", badChoice, 32},
		{"PRIVATE_FAILURE", badChoice, 32},
		{"PRIVATE_PARTIAL", `{"message":{"role":"assistant","content":"{\"value\":"},"finish_reason":"length"}`, 32},
		{"PRIVATE_REFUSED", `{"message":{"role":"assistant","refusal":"PRIVATE_REFUSAL","content":null},"finish_reason":"stop"}`, 32},
		{"PRIVATE_LONG" + strings.Repeat(" blue", 8300), badChoice, 8320},
	}
	var calls atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		index := int(calls.Add(1)) - 1
		if !assert.Less(t, index, len(cases), "passive detection must not send probes") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		messages := gjson.GetBytes(body, "messages")
		assert.Len(t, messages.Array(), 2)
		assert.Equal(t, "system", messages.Get("0.role").String())
		assert.Equal(t, system, messages.Get("0.content").String())
		assert.Equal(t, cases[index].input, messages.Get("1.content").String())
		w.Header().Set("Content-Type", "application/json")
		tc := cases[index]
		_, _ = fmt.Fprintf(w, `{"id":"chat","object":"chat.completion","model":"gpt-4o","choices":[%s],"usage":{"prompt_tokens":%d,"completion_tokens":6,"total_tokens":%d}}`, tc.choice, tc.tokens, tc.tokens+6)
	})
	constant.CountToken = true
	stop := sync.OnceFunc(StartChannelCapabilities())
	t.Cleanup(stop)
	id := f.createProfile(t, "chat", "monitor", 0)
	for i, tc := range cases {
		// Replaying the same request after a worker restart must still
		// count as one observation, even across separate database flushes.
		if i == 2 {
			stop()
			stop = sync.OnceFunc(StartChannelCapabilities())
			t.Cleanup(stop)
		}
		reply := f.behaviorChat(t, system, tc.input, false)
		assert.JSONEq(t, tc.choice, gjson.Get(reply, "choices.0").Raw)
	}
	stop()

	require.EqualValues(t, len(cases), calls.Load())
	p, err := model.GetCapability(id)
	require.NoError(t, err)
	summary := service.CapabilityBehaviorSummary(&p)
	assert.Equal(t, "insufficient", summary.State, "one long failure cannot establish degradation")
	assert.EqualValues(t, 3, summary.Samples)
	assert.EqualValues(t, 2, summary.Failures)
	assert.EqualValues(t, 2, summary.Reasons["json"])
	assert.EqualValues(t, 2, summary.Skipped)
	assert.EqualValues(t, 1, summary.Duplicates)
	require.GreaterOrEqual(t, len(summary.Bands), 2)
	assert.EqualValues(t, 2, summary.Bands[0].Samples)
	assert.EqualValues(t, 1, summary.Bands[0].Failures)
	assert.EqualValues(t, 1, summary.Bands[1].Samples)
	assert.EqualValues(t, 1, summary.Bands[1].Failures)
	assert.Equal(t, 8320, p.ObservedTokens)
	assert.Zero(t, p.FailedTokens, "a non-JSON reply alone cannot establish an input limit")
	assert.Zero(t, p.VerifiedTokens)
	assert.Zero(t, p.ProbeTokens)
	assert.False(t, p.BehaviorRetest)
	var logs int64
	require.NoError(t, model.DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&logs).Error)
	assert.EqualValues(t, len(cases), logs, "one charge per client completion")
	listed := string(f.request(t, http.MethodGet, ListChannelCapabilities, 0, nil, true))
	assert.Equal(t, "false", gjson.Get(listed, "data.settings.probes_enabled").Raw)
	assert.Equal(t, "auto", gjson.Get(listed, "data.profiles.0.behavior_mode").String())
	assert.Empty(t, gjson.Get(listed, "data.history").Array())
	assert.EqualValues(t, 3, gjson.Get(listed, "data.profiles.0.behavior.samples").Int())
	assert.EqualValues(t, 2, gjson.Get(listed, "data.profiles.0.behavior.failures").Int())
	assert.False(t, gjson.Get(listed, "data.profiles.0.behavior_data").Exists())
	for _, secret := range []string{system, "PRIVATE_", f.channel.Key} {
		assert.NotContains(t, p.BehaviorData, secret)
		assert.NotContains(t, listed, secret)
	}
}

func TestCapabilityBehaviorStreamCustomRulesAndHistoryReset(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 10
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	parts := map[string][]string{
		"valid":   {`{"value":"REQUI`, `RED_MARK"}`},
		"missing": {`{"value":"PRIVATE_STREAM_OUTPUT"}`},
		"invalid": {"REQUIRED_MARK plain text"},
		"off":     {"no marker here"},
	}
	var requests atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.True(t, gjson.GetBytes(body, "stream").Bool())
		assert.NotContains(t, string(body), "REQUIRED_MARK", "custom checks cannot inject instructions")
		input := gjson.GetBytes(body, "messages.1.content").String()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, part := range parts[input] {
			raw, err := common.Marshal(part)
			assert.NoError(t, err)
			_, _ = fmt.Fprintf(w, "data: "+`{"id":"chat","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"content":%s},"finish_reason":null}]}`+"\n\n", raw)
		}
		_, _ = io.WriteString(w, "data: "+`{"id":"chat","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		_, _ = io.WriteString(w, "data: "+`{"id":"chat","choices":[],"usage":{"prompt_tokens":40,"completion_tokens":8,"total_tokens":48}}`+"\n\ndata: [DONE]\n\n")
	})
	constant.CountToken = true
	stop := sync.OnceFunc(StartChannelCapabilities())
	t.Cleanup(stop)
	id := f.createProfile(t, "chat", "monitor", 0)
	policy := gin.H{"strategy": "monitor", "probe_target": 4096, "behavior_mode": "custom", "require_json": true, "required_text": "REQUIRED_MARK"}
	f.request(t, http.MethodPut, UpdateChannelCapability, id, policy, true)
	for _, input := range []string{"valid", "missing", "invalid"} {
		output := f.behaviorChat(t, "Answer briefly.", input, true)
		assert.Equal(t, 1, strings.Count(output, "data: [DONE]"))
		for _, part := range parts[input] {
			raw, err := common.Marshal(part)
			require.NoError(t, err)
			assert.Contains(t, output, string(raw))
		}
	}
	stop()
	p, err := model.GetCapability(id)
	require.NoError(t, err)
	summary := service.CapabilityBehaviorSummary(&p)
	assert.EqualValues(t, 3, summary.Samples, "evaluate the complete answer once per stream")
	assert.EqualValues(t, 2, summary.Failures)
	assert.EqualValues(t, 1, summary.Reasons["required"])
	assert.EqualValues(t, 1, summary.Reasons["json"])
	assert.NotContains(t, p.BehaviorData, "PRIVATE_STREAM_OUTPUT")
	assert.NotContains(t, p.BehaviorData, "REQUIRED_MARK")
	assert.Equal(t, 40, p.ObservedTokens)

	stop = sync.OnceFunc(StartChannelCapabilities())
	t.Cleanup(stop)
	policy["required_text"] = "NEW_MARK"
	f.request(t, http.MethodPut, UpdateChannelCapability, id, policy, true)
	edited, err := model.GetCapability(id)
	require.NoError(t, err)
	assert.Zero(t, service.CapabilityBehaviorSummary(&edited).Samples, "new rules cannot inherit previous scores")
	assert.Equal(t, p.Samples, edited.Samples, "ordinary usage history survives rule changes")
	f.request(t, http.MethodPut, UpdateChannelCapability, id, gin.H{"strategy": "monitor", "probe_target": 4096, "behavior_mode": "off"}, true)
	assert.Contains(t, f.behaviorChat(t, "Always respond in JSON.", "off", true), "no marker here")
	stop()
	disabled, err := model.GetCapability(id)
	require.NoError(t, err)
	assert.Zero(t, service.CapabilityBehaviorSummary(&disabled).Samples)
	assert.Equal(t, p.Samples+1, disabled.Samples)
	assert.EqualValues(t, 4, requests.Load())
}
