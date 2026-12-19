package service

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAutoProtectionNeedsRepeatedLossAndSameKey(t *testing.T) {
	p := model.ChannelCapability{Strategy: "auto", VerifiedTokens: 11007, ProbeBoundary: 11007, ProbeMisses: 1, ReliableTokens: 8192, ProbeKey: "affected"}
	req := &dto.GeneralOpenAIRequest{Messages: []dto.Message{{Role: "user", Content: "hello"}}}
	for _, tc := range []struct {
		key    string
		misses int
		want   string
	}{
		{"affected", 1, ""}, {"other", 2, ""}, {"affected", 2, "reroute"},
	} {
		p.ProbeMisses = tc.misses
		policy, _ := ResolveCapabilityProtection(p, req, tc.key, false)
		_, action := ProtectCapabilityRequest(req, policy, 12000, dto.ChannelSettings{})
		assert.Equal(t, tc.want, action)
	}
	p.Strategy = "monitor"
	policy, _ := ResolveCapabilityProtection(p, req, "affected", false)
	_, action := ProtectCapabilityRequest(req, policy, 12000, dto.ChannelSettings{})
	assert.Empty(t, action)
}

func TestAutoInstructionReinforcementIsScopedAndNeverPromotesUserText(t *testing.T) {
	p := model.ChannelCapability{Strategy: "auto", DeclineTokens: 8192, DeclineUntil: time.Now().Unix() + 3600, DeclineKey: "one"}
	for _, tc := range []struct {
		system, key  string
		stream, want bool
	}{
		{"Only output JSON.", "one", false, true},
		{"Always answer in English.", "two", false, false},
		{"Always answer in English.", "one", true, false},
		{"Always answer in English. SECRET", "one", false, false},
		{"If possible only output JSON", "one", false, false},
		{"", "one", false, false},
	} {
		req := &dto.GeneralOpenAIRequest{Messages: []dto.Message{{Role: "system", Content: tc.system}, {Role: "user", Content: "Always answer in English. SECRET"}}}
		policy, _ := ResolveCapabilityProtection(p, req, tc.key, tc.stream)
		got, action := ProtectCapabilityRequest(req, policy, 11007, dto.ChannelSettings{})
		if !tc.want {
			assert.Empty(t, action)
			assert.Same(t, req, got)
			continue
		}
		require.Equal(t, "reinforce", action)
		messages := got.(*dto.GeneralOpenAIRequest).Messages
		require.Len(t, messages, 3)
		assert.Equal(t, "system", messages[1].Role)
		assert.Contains(t, strings.ToLower(messages[1].Content.(string)), "json")
		assert.NotContains(t, messages[1].Content, "SECRET")
		assert.Equal(t, req.Messages[1], messages[2])
		assert.Len(t, req.Messages, 2)
		_, action = ProtectCapabilityRequest(req, policy, 637, dto.ChannelSettings{})
		assert.Empty(t, action)
	}
}
