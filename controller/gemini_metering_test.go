package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestGeminiOutputOverrunIsAuditedWithoutChangingFlatRate(t *testing.T) {
	oldPrice, oldUnit, oldTimeout := ratio_setting.ModelPrice2JSONString(), common.QuotaPerUnit, constant.StreamingTimeout
	t.Cleanup(func() {
		common.QuotaPerUnit, constant.StreamingTimeout = oldUnit, oldTimeout
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrice))
	})
	common.QuotaPerUnit, constant.StreamingTimeout = 500000, 30
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-4o":0.09}`))

	var requests atomic.Int32
	db, caller, key, _ := mediaConversionBillingFixture(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.Contains(t, r.URL.Path, "/models/gemini-4-carbon:streamGenerateContent")
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "768", gjson.GetBytes(body, "generationConfig.maxOutputTokens").Raw)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"candidates":[{"content":{"parts":[{"thought":true,"text":"PRIVATE_THOUGHT"}]}}],"usageMetadata":{"promptTokenCount":44170,"totalTokenCount":44170}}

data: {"candidates":[{"content":{"parts":[{"text":"S=? H=? M=? T=ABCDEF12"}]},"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":652,"thoughtsTokenCount":632,"totalTokenCount":45454}}

`)
	}))
	t.Cleanup(upstream.Close)
	route := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeGemini)
	caller.Quota, key.RemainQuota = 100000, 100000
	route.ModelMapping = common.GetPointer(`{"gpt-4o":"gemini-4-carbon"}`)
	require.NoError(t, model.DB.Save(&route).Error)
	require.NoError(t, model.DB.Save(&caller).Error)
	require.NoError(t, model.DB.Save(&key).Error)

	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"question"}],"stream":true,"stream_options":{"include_usage":true},"max_tokens":768}`
	rec, _ := runProtocolConversionRelay(t, caller, key, route, "/v1/chat/completions", body, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.EqualValues(t, 1, requests.Load())
	assert.Contains(t, rec.Body.String(), `"completion_tokens":1284`)
	assert.Contains(t, rec.Body.String(), `"reasoning_tokens":632`)
	assert.NotContains(t, rec.Body.String(), "gemini_output_tokens")

	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, 44170, logs[0].PromptTokens)
	assert.Equal(t, 1284, logs[0].CompletionTokens)
	assert.Equal(t, 45000, logs[0].Quota)
	assert.True(t, gjson.Get(logs[0].Other, "admin_info.output_limit_exceeded").Bool())
	assert.JSONEq(t, `{"limit":768,"prompt":44170,"tool_prompt":0,"candidates":652,"thoughts":632,"total":45454,"completion":1284,"thoughts_in_candidates":false}`, gjson.Get(logs[0].Other, "admin_info.gemini_output_tokens").Raw)
	assert.NotContains(t, logs[0].Other, "PRIVATE_THOUGHT")
	userLogs, _, err := model.GetUserLogs(caller.Id, model.LogTypeConsume, 0, 0, "", "", 0, 10, "", "", "")
	require.NoError(t, err)
	require.Len(t, userLogs, 1)
	assert.NotContains(t, userLogs[0].Other, "gemini_output_tokens")
	assert.NotContains(t, userLogs[0].Other, "output_limit_exceeded")

	var user model.User
	var token model.Token
	var channel model.Channel
	require.NoError(t, model.DB.First(&user, caller.Id).Error)
	require.NoError(t, model.DB.First(&token, key.Id).Error)
	require.NoError(t, model.DB.First(&channel, route.Id).Error)
	assert.Equal(t, caller.Quota-45000, user.Quota)
	assert.Equal(t, key.RemainQuota-45000, token.RemainQuota)
	assert.EqualValues(t, 45000, token.UsedQuota)
	assert.EqualValues(t, 45000, user.UsedQuota)
	assert.EqualValues(t, 45000, channel.UsedQuota)
}
