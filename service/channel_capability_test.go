package service

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapabilityObservationRequiresIndependentEvidence(t *testing.T) {
	p := model.ChannelCapability{ConfigVersion: 2, VerifiedTokens: 64000, State: "normal"}
	obs := CapabilityObservation{Version: 2, At: 100000, UserID: 1, Estimated: 60000, Reported: 32000}
	ApplyCapabilityObservation(&p, obs, 3)
	obs.At++
	ApplyCapabilityObservation(&p, obs, 3)
	assert.Equal(t, 1, p.Consecutive, "the same user cannot trigger a paid probe by immediately repeating input")
	assert.Equal(t, "suspect", p.State)
	ApplyCapabilityObservation(&p, CapabilityObservation{Version: 2, At: obs.At, UserID: 2, Estimated: 500, Reported: 500}, 3)
	assert.Equal(t, 1, p.Consecutive, "short requests do not verify large contexts")
	obs.UserID = 2
	ApplyCapabilityObservation(&p, obs, 3)
	obs.UserID = 3
	ApplyCapabilityObservation(&p, obs, 3)
	require.Equal(t, "pending", p.State)
	assert.Equal(t, 64000, p.VerifiedTokens)
	assert.EqualValues(t, 5, p.Samples)
	assert.EqualValues(t, 4, p.Anomalies)
	previous := p
	obs.Version = 1
	ApplyCapabilityObservation(&p, obs, 3)
	assert.Equal(t, previous, p, "ignore a previous route's late observations")
	obs.Version = 2
	obs.Reported = 59900
	ApplyCapabilityObservation(&p, obs, 3)
	assert.Equal(t, "unstable", p.State)
	assert.Zero(t, p.Consecutive)
	p.FailedTokens = 56000
	ApplyCapabilityObservation(&p, obs, 3)
	assert.Equal(t, "recovery", p.State)
	p.Locked = true
	obs.Overflow = true
	ApplyCapabilityObservation(&p, obs, 3)
	assert.Equal(t, "recovery", p.State)
	assert.Zero(t, p.Consecutive)
}

func TestCapabilityUsageRequiresUpstreamCounts(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{CapabilityInput: new(int)}
	usage := &dto.Usage{PromptTokens: 1200, BillingUsage: dto.NewClaudeMessagesBillingUsage(&dto.ClaudeUsage{InputTokens: 1200, CacheReadInputTokens: 5000, CacheCreationInputTokens: 200})}
	captureCapabilityUsage(c, info, usage)
	assert.Equal(t, 6400, *info.CapabilityInput)
	*info.CapabilityInput = 0
	usage.BillingUsage.Estimated = true
	captureCapabilityUsage(c, info, usage)
	assert.Zero(t, *info.CapabilityInput)
	common.SetContextKey(c, constant.ContextKeyLocalCountTokens, true)
	captureCapabilityUsage(c, info, &dto.Usage{PromptTokens: 5000})
	assert.Zero(t, *info.CapabilityInput)
	assert.True(t, IsCapabilityOverflow(400, "context_length_exceeded"))
	assert.False(t, IsCapabilityOverflow(429, "too many input tokens per minute"))
	assert.False(t, IsCapabilityOverflow(400, "too many input tokens per minute"))
	assert.False(t, IsCapabilityOverflow(413, "request body too large"))
	assert.False(t, IsCapabilityOverflow(400, "max_tokens is not supported"))
}

func TestCapabilityRelayOverflowPreservesProviderErrorFields(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		overflow   bool
	}{
		{"input code", `{"error":{"code":"context_length_exceeded","message":"Reduce your prompt"}}`, true},
		{"input error", `{"error":{"type":"invalid_request_error","message":"prompt is too long: 250000 tokens > 200000 maximum"}}`, true},
		{"quota", `{"error":{"code":"rate_limit_exceeded","message":"Input tokens exceed the current quota"}}`, false},
		{"output parameter", `{"error":{"param":"max_output_tokens","message":"max_output_tokens exceeds the maximum context length"}}`, false},
		{"permission", `{"error":{"type":"permission_denied","message":"Input tokens exceed your account's limit"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(tc.body))}
			apiErr := RelayErrorHandler(t.Context(), resp, false)
			require.NotNil(t, apiErr)
			assert.Equal(t, tc.overflow, IsCapabilityRelayOverflow(apiErr))
		})
	}
}

func TestCapabilityOverflowExcludesUnrelatedProviderErrors(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		overflow      bool
	}{
		{"explicit input code", `{"error":{"code":"context_length_exceeded","message":"Check your input."}}`, true},
		{"combined input", "This model's maximum context length is 8192 tokens, however you requested 20000 tokens.", true},
		{"claude", `{"error":{"type":"invalid_request_error","message":"prompt is too long: 210000 tokens > 200000 maximum"}}`, true},
		{"output field only", `{"error":{"type":"invalid_request_error","param":"max_tokens","message":"max_tokens is too large: 100000. This model's maximum context length is 8192 tokens."}}`, false},
		{"invalid output cap", "max_output_tokens must be less than the maximum context length", false},
		{"rate limited", `{"error":{"code":"rate_limit_exceeded","message":"Too many input tokens, please retry later."}}`, false},
		{"reflected user text", `{"error":{"type":"invalid_request_error","message":"Required field missing","input":{"text":"prompt is too long"}}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.overflow, IsCapabilityOverflow(400, tc.message))
		})
	}
}

func TestCapabilityRouteIdentity(t *testing.T) {
	ch := &model.Channel{Id: 3, Type: constant.ChannelTypeOpenAI, Key: "key-one\nkey-two", ChannelInfo: model.ChannelInfo{IsMultiKey: true}}
	original := CapabilityRouteHash(ch, "model")
	ch.Key = "key-two\nkey-one"
	ch.Balance = 5
	assert.Equal(t, original, CapabilityRouteHash(ch, "model"))
	ch.Key = "key-three\nkey-one"
	assert.NotEqual(t, original, CapabilityRouteHash(ch, "model"))
	ch.Key = "key-one\nkey-two"
	ch.ModelMapping = common.GetPointer(`{"model":"another"}`)
	assert.NotEqual(t, original, CapabilityRouteHash(ch, "model"))
}
