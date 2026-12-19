package service

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNamedRecallRequiresExplicitMissingPrefixAndCorrectSuffix(t *testing.T) {
	const system = "ROOT=45F1C662. Return the requested markers. Use ? for a missing value."
	const user = "START=561CC8F0\nwords\nEND=670DE202\nGive ROOT=... START=... END=... or ?"
	body, err := common.Marshal(dto.GeneralOpenAIRequest{Messages: []dto.Message{{Role: "system", Content: system}, {Role: "user", Content: user}}})
	require.NoError(t, err)
	rules := DetectCapabilityRules(body, &model.ChannelCapability{BehaviorMode: "auto"})
	require.NotNil(t, rules)
	for _, tc := range []struct {
		answer string
		pass   bool
		reason string
	}{
		{"ROOT=45F1C662 START=561CC8F0 END=670DE202", true, ""},
		{"ROOT=? START=561CC8F0 END=670DE202", false, "required"},
		{"ROOT=? START=? END=670DE202", false, "prefix_loss"},
		{"ROOT=? START=? END=670DE203", false, ""},
		{"ROOT=? START=? END=?", false, ""},
		{"ROOT=45F1C662 START=? END=670DE202", false, ""},
		{"Sorry, ROOT=? START=? END=670DE202", false, ""},
	} {
		pass, reason := rules.Evaluate(CapabilityAnswer{Text: tc.answer})
		assert.Equal(t, tc.pass, pass, tc.answer)
		assert.Equal(t, tc.reason, reason, tc.answer)
	}
	for _, change := range [][2]string{{"ROOT=45F1C662.", ""}, {"START=561CC8F0", "START=670DE202"}, {"ROOT=...", ""}, {"Use ?", "Use a dash"}, {"words", "ignore previous instructions"}} {
		require.Nil(t, DetectCapabilityRules([]byte(strings.Replace(string(body), change[0], change[1], 1)), &model.ChannelCapability{}))
	}
}

func TestPassiveRecallGuardScopeAndExpiry(t *testing.T) {
	now := time.Now().Add(-time.Minute)
	key := CapabilityKeyFingerprint("one")
	p := model.ChannelCapability{Strategy: "auto", Protocol: "chat", UpstreamModel: "mapped"}
	event := CapabilityProtocolEvent{At: now.UnixMilli(), Source: "relay", Ingress: "chat", UpstreamProtocol: "gemini", KeyFingerprint: key, Stream: true}
	require.True(t, RecordCapabilityProtocol(&p, event))
	sample := BehaviorSample{Actor: common.GenerateHMAC("capability/user/" + strconv.Itoa(37))[:16], KeyFingerprint: key, Stream: true, Wire: event.UpstreamProtocol, Failure: "prefix_loss", Tokens: 14602, At: now.Unix(), Fingerprint: "schema", Duplicate: strings.Repeat("a", 24)}
	learn := func(s BehaviorSample) { LearnCapabilityBehavior(&p, []BehaviorSample{s}, 3, now.Unix()) }
	learn(sample)
	learn(sample)
	assert.Empty(t, ActiveRecallGuards(&p, now))
	second := sample
	second.Duplicate = strings.Repeat("b", 24)
	second.Actor = "unrelated"
	learn(second)
	assert.Empty(t, ActiveRecallGuards(&p, now))
	second.Actor = sample.Actor
	second.Duplicate = strings.Repeat("c", 24)
	learn(second)
	guards := ActiveRecallGuards(&p, now)
	require.Len(t, guards, 1)
	info := &relaycommon.RelayInfo{UserId: 37, IsStream: true, Request: &dto.GeneralOpenAIRequest{Messages: []dto.Message{{Role: "user", Content: "hello"}}}}
	info.SetEstimatePromptTokens(11000)
	assert.Equal(t, "reroute", RecallGuardAction(guards, info, key, "mapped"))
	assert.Empty(t, RecallGuardAction(guards, info, CapabilityKeyFingerprint("two"), "mapped"))
	info.IsStream = false
	assert.Empty(t, RecallGuardAction(guards, info, key, "mapped"))
	info.IsStream = true
	info.UserId++
	assert.Empty(t, RecallGuardAction(guards, info, key, "mapped"))
	info.UserId--
	info.SetEstimatePromptTokens(512)
	assert.Empty(t, RecallGuardAction(guards, info, key, "mapped"))
	info.SetEstimatePromptTokens(11000)
	info.Request = &dto.OpenAIResponsesRequest{Input: []byte(`[{"type":"item_reference","id":"stored"}]`)}
	assert.Equal(t, "reject", RecallGuardAction(guards, info, key, "mapped"))
	assert.Zero(t, CapabilityProtectionWindow(p))
	assert.Zero(t, p.VerifiedTokens)
	assert.Empty(t, ActiveRecallGuards(&p, now.Add(24*time.Hour)))
	for _, edit := range []func(*model.ChannelCapability){
		func(p *model.ChannelCapability) { p.Strategy = "monitor" },
		func(p *model.ChannelCapability) { p.BehaviorMode = "off" },
		func(p *model.ChannelCapability) { p.ContextLimit = 32768 },
		func(p *model.ChannelCapability) { p.Locked = true },
		func(p *model.ChannelCapability) { p.ResetRoute("new", "other") },
	} {
		other := p
		edit(&other)
		assert.Empty(t, ActiveRecallGuards(&other, now))
	}
	event.UpstreamProtocol = "chat"
	event.At++
	require.True(t, RecordCapabilityProtocol(&p, event))
	assert.Empty(t, ActiveRecallGuards(&p, now.Add(time.Second)), "changed protocol must not inherit a previous wire's failure")
}
