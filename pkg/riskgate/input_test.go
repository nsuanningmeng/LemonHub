package riskgate

import (
	"crypto/sha256"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestStructuredReviewIncludesHistoryToolsAndMessages(t *testing.T) {
	for name, body := range map[string]string{
		"openai":    `{"messages":[{"role":"system","content":"rule"},{"role":"assistant","tool_calls":[{"arguments":"{}"}]},{"role":"tool","content":"log"},{"role":"user","content":"继续"}],"tools":[{"name":"lookup"}]}`,
		"responses": `{"instructions":"rule","input":[{"type":"function_call_output","output":"log"},{"role":"user","content":"继续"}]}`,
		"claude":    `{"system":[{"text":"rule"}],"messages":[{"role":"user","content":[{"type":"tool_result","content":"log"},{"type":"text","text":"继续"}]}]}`,
		"gemini":    `{"systemInstruction":{"parts":[{"text":"rule"}]},"contents":[{"parts":[{"functionResponse":{"name":"lookup","response":{"text":"log"}}},{"text":"继续"}]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			input, gap, err := extract(t.Context(), []byte(body))
			require.NoError(t, err)
			assert.Empty(t, gap)
			assert.JSONEq(t, body, input)
		})
	}
}
func TestUnverifiedHistoryAndMediaCannotBecomeFullCoverage(t *testing.T) {
	for _, body := range []string{
		`{"previous_response_id":"prior","input":"continue"}`,
		`{"system":"allowed","messages":[{"content":[{"type":"image_url","image_url":{"url":"https://example.invalid/secret"}}]}]}`,
		`{"tools":[],"contents":[{"parts":[{"inlineData":{"data":"secret"}}]}]}`,
	} {
		input, gap, err := extract(t.Context(), []byte(body))
		require.NoError(t, err)
		assert.NotEmpty(t, gap)
		assert.NotContains(t, input, "secret")
	}
}
func TestRiskErrorPriorityAndSafeSubstitution(t *testing.T) {
	cfg := riskcfg.Default()
	e := riskcfg.Event{Rules: cfg.Policies[0], ChannelID: 7, Direction: "explicit", RequestID: "req-7"}
	assert.Equal(t, 403, blockTemplate(e, cfg).Status)
	e.Rules.Error = riskcfg.Template{Status: 409}
	assert.Equal(t, 409, blockTemplate(e, cfg).Status)
	e.Rules.Directions[0].Error = riskcfg.Template{Status: 422}
	assert.Equal(t, 422, blockTemplate(e, cfg).Status)
	cfg.ChannelErrors["7"] = riskcfg.Template{Status: 451, Message: "{category} {request_id}"}
	assert.Equal(t, "露骨色情生成 req-7", blockTemplate(e, cfg).Message)
}

func TestMixedMessagesRetainTextOnBothSidesOfUnsupportedMedia(t *testing.T) {
	input, gap, err := extract(t.Context(), []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"first"},{"type":"image_url","image_url":"secret"},{"type":"text","text":"last"}]}]}`))
	require.NoError(t, err)
	assert.Equal(t, "media_or_external_reference", gap)
	assert.JSONEq(t, `{"messages":[{"role":"user","content":[{"type":"text","text":"first"},null,{"type":"text","text":"last"}]}]}`, input)
}

func TestCacheCannotReuseAcrossAuthorizationAndContextChanges(t *testing.T) {
	p := passCache{entries: make(map[cacheKey]time.Time)}
	k := cacheKey{site: 1, user: 2, policy: "test", version: 1, exemption: 0, epoch: 0, digest: sha256.Sum256([]byte("old context"))}
	p.save(k)
	assert.True(t, p.hit(k))
	variants := []cacheKey{k, k, k, k, k, k, k}
	variants[0].site++
	variants[1].user++
	variants[2].version++
	variants[3].exemption++
	variants[4].epoch++
	variants[5].digest = sha256.Sum256([]byte("new context"))
	variants[6].policy = "other"
	for _, v := range variants {
		assert.False(t, p.hit(v))
	}
}
